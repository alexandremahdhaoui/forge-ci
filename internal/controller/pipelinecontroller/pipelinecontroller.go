// Copyright 2026 Alexandre Mahdhaoui
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pipelinecontroller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/applymarkadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

var (
	ErrBlocked = errors.New("the pipeline did not advance")
	ErrRecurse = errors.New("apply cannot run inside apply")
	ErrFlags   = errors.New("wrong flags")
)

type Input struct {
	Config string
	Root   string
}

type Release struct {
	Input

	Repository string
	Tag        string
	Commit     string
	Directory  string
	TokenEnv   string
	APIBaseURL string
	Abandon    string
}

type PrivateKey struct {
	Secret     string
	Signature  string
	IsRegistry bool
	PublicKeys string
}

type Pipeline interface {
	Validate(ctx context.Context, file string) (string, error)
	Bootstrap(ctx context.Context, input Input, options reconcilecontroller.Options) (string, error)
	Apply(ctx context.Context, input Input, options reconcilecontroller.Options) (string, error)
	Status(ctx context.Context, input Input) (string, error)
	Graph(ctx context.Context, input Input) (string, error)
	Poll(ctx context.Context, input Input) (string, error)
	Release(ctx context.Context, release Release) (string, error)
	Verify(ctx context.Context, digests string, paths []string) (string, error)
	VerifyKey(ctx context.Context, key PrivateKey) (string, error)
}

type Parts struct {
	Files      fsadapter.FS
	Mark       applymarkadapter.Mark
	Reconcile  reconcilecontroller.Reconciler
	Publisher  func(tokenEnv, apiBaseURL string) releasecontroller.Publisher
	Signatures signaturecontroller.Verifier
}

type Controller struct{ parts Parts }

var _ Pipeline = (*Controller)(nil)

func New(parts Parts) *Controller { return &Controller{parts: parts} }

func (c *Controller) read(file string) (config.Pipeline, error) {
	raw, err := c.parts.Files.ReadFile(file)
	if err != nil {
		return config.Pipeline{}, err
	}

	pipeline, err := config.Parse(raw)
	if err != nil {
		return config.Pipeline{}, fmt.Errorf("validating %s: %w", file, err)
	}

	return pipeline, nil
}

func (c *Controller) open(input Input) (config.Pipeline, string, error) {
	pipeline, err := c.read(input.Config)
	if err != nil {
		return config.Pipeline{}, "", err
	}

	root := cmp.Or(input.Root, filepath.Dir(input.Config))

	absolute, err := filepath.Abs(root)
	if err != nil {
		return config.Pipeline{}, "", fmt.Errorf("resolving %s: %w", root, err)
	}

	return pipeline, absolute, nil
}

func (c *Controller) Validate(_ context.Context, file string) (string, error) {
	pipeline, err := c.read(file)
	if err != nil {
		return "", err
	}

	return describe(pipeline), nil
}

func (c *Controller) Bootstrap(ctx context.Context, input Input, options reconcilecontroller.Options) (string, error) {
	pipeline, root, err := c.open(input)
	if err != nil {
		return "", err
	}

	report, err := c.parts.Reconcile.Bootstrap(ctx, pipeline, root, options)
	if err != nil {
		return "", err
	}

	return render(report, false), nil
}

func refuseFlagsOfAnotherPhase(options reconcilecontroller.Options) error {
	isStages := options.Phase == reconcilecontroller.PhaseStages

	switch {
	case options.Phase != "" && !slices.Contains(reconcilecontroller.Phases, options.Phase):
		return fmt.Errorf("%w: --phase %q is not one of %s",
			ErrFlags, options.Phase, strings.Join(reconcilecontroller.Phases, ", "))
	case options.Stage != "" && options.Phase != "" && !isStages:
		return fmt.Errorf("%w: --stage works alone or with --phase %s", ErrFlags, reconcilecontroller.PhaseStages)
	case options.Substage != "" && options.Stage == "":
		return fmt.Errorf("%w: --substage needs --stage", ErrFlags)
	case options.Revision != "" && !isStages:
		return fmt.Errorf("%w: --revision needs --phase %s; every other phase resolves its own",
			ErrFlags, reconcilecontroller.PhaseStages)
	}

	return nil
}

func (c *Controller) Apply(ctx context.Context, input Input, options reconcilecontroller.Options) (string, error) {
	if err := refuseFlagsOfAnotherPhase(options); err != nil {
		return "", err
	}

	pipeline, root, err := c.open(input)
	if err != nil {
		return "", err
	}

	isInsideAnApply, err := c.parts.Mark.Set()
	if err != nil {
		return "", err
	}

	if isInsideAnApply {
		return "", fmt.Errorf(
			"%w: a stage ran forge-ci apply. every apply already reconciles the pipeline's own "+
				"resources before its first stage, so a stage that applies is the loop calling itself", ErrRecurse)
	}

	report, err := c.parts.Reconcile.Apply(ctx, pipeline, root, options)
	if err != nil {
		return "", err
	}

	text := render(report, true)
	if !report.Advanced() {
		return text, fmt.Errorf("%w: %s", ErrBlocked, blockedReason(report))
	}

	return text, nil
}

func (c *Controller) status(ctx context.Context, input Input) (config.Pipeline, reconcilecontroller.Report, error) {
	pipeline, root, err := c.open(input)
	if err != nil {
		return config.Pipeline{}, reconcilecontroller.Report{}, err
	}

	report, err := c.parts.Reconcile.Status(ctx, pipeline, root)

	return pipeline, report, err
}

func (c *Controller) Status(ctx context.Context, input Input) (string, error) {
	_, report, err := c.status(ctx, input)
	if err != nil {
		return "", err
	}

	return render(report, false), nil
}

func (c *Controller) Graph(ctx context.Context, input Input) (string, error) {
	pipeline, report, err := c.status(ctx, input)
	if err != nil {
		return "", err
	}

	return mermaid(pipeline, report), nil
}

func (c *Controller) Poll(ctx context.Context, input Input) (string, error) {
	pipeline, root, err := c.open(input)
	if err != nil {
		return "", err
	}

	moved, err := c.parts.Reconcile.Poll(ctx, pipeline, root)
	if err != nil {
		return "", err
	}

	if !moved.Changed {
		return "nothing moved\n", nil
	}

	return "changed: " + moved.Reason + "\n", nil
}

func (c *Controller) Release(ctx context.Context, release Release) (string, error) {
	publishes := release.Repository != "" || release.Tag != "" || release.Commit != ""

	switch {
	case release.Abandon != "" && publishes:
		return "", fmt.Errorf("%w: --abandon gives a release up, and --repo, --tag and --sha publish one", ErrFlags)
	case release.Abandon != "":
		return c.abandon(ctx, release)
	case release.Config != "" || release.Root != "":
		return "", fmt.Errorf("%w: --config and --root need --abandon", ErrFlags)
	}

	report, err := c.parts.Publisher(release.TokenEnv, release.APIBaseURL).
		Publish(ctx, release.Directory, release.Repository, release.Tag, release.Commit)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s: %s %s\n", release.Tag, report.Reason, report.URL), nil
}

func (c *Controller) abandon(ctx context.Context, release Release) (string, error) {
	pipeline, root, err := c.open(Input{Config: cmp.Or(release.Config, config.FileName), Root: release.Root})
	if err != nil {
		return "", err
	}

	line, err := c.parts.Reconcile.Abandon(ctx, pipeline, root, release.Abandon)
	if err != nil {
		return "", err
	}

	return line + "\n", nil
}

func (c *Controller) Verify(_ context.Context, digests string, paths []string) (string, error) {
	if digests == "" || len(paths) == 0 {
		return "", errors.New("usage: forge-ci verify --digests FILE PATH [PATH...]")
	}

	if err := c.parts.Signatures.Verify(digests, paths); err != nil {
		return "", err
	}

	return "verified " + strings.Join(paths, ", ") + "\n", nil
}

func (c *Controller) VerifyKey(_ context.Context, key PrivateKey) (string, error) {
	if key.Secret == "" || key.Signature == "" || key.IsRegistry == (key.PublicKeys != "") {
		return "", errors.New("usage: forge-ci verify-key --secret NAME --signature FILE <--registry|--public-keys FILE>")
	}

	if err := c.verifyKey(key); err != nil {
		return "", err
	}

	return "the private key in the secret " + key.Secret + " belongs to its public key\n", nil
}

func (c *Controller) verifyKey(key PrivateKey) error {
	if key.IsRegistry {
		return c.parts.Signatures.VerifyRegistryKey(key.Secret, key.Signature)
	}

	return c.parts.Signatures.VerifyImageKey(key.Secret, key.Signature, key.PublicKeys)
}
