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

package clidriver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/pipelinecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

const DefaultTokenEnv = "GITHUB_TOKEN"

var ErrUsage = errors.New(
	"usage: forge-ci <bootstrap|apply|status|poll|graph|validate|release|verify|verify-key> [flags]")

type Driver struct {
	out      io.Writer
	pipeline pipelinecontroller.Pipeline
}

func New(out io.Writer, pipeline pipelinecontroller.Pipeline) *Driver {
	return &Driver{out: out, pipeline: pipeline}
}

func (d *Driver) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return ErrUsage
	}

	name := args[0]

	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(d.out)

	call := d.command(ctx, name, flags)
	if call == nil {
		return fmt.Errorf("unknown subcommand %q: %w", name, ErrUsage)
	}

	if err := flags.Parse(args[1:]); err != nil {
		return fmt.Errorf("parsing flags: %w", err)
	}

	if name != "verify" && flags.NArg() > 0 {
		return fmt.Errorf("%s does not know the word %q: %w", name, flags.Arg(0), ErrUsage)
	}

	text, err := call()
	if _, failed := io.WriteString(d.out, text); failed != nil {
		return fmt.Errorf("writing report: %w", failed)
	}

	return err
}

func (d *Driver) command(ctx context.Context, name string, flags *flag.FlagSet) func() (string, error) {
	switch name {
	case "validate":
		file := configFlag(flags)

		return func() (string, error) { return d.pipeline.Validate(ctx, *file) }
	case "bootstrap":
		input, options := inputFlags(flags), writeFlags(flags)

		return func() (string, error) { return d.pipeline.Bootstrap(ctx, input(), *options) }
	case "apply":
		input, options := inputFlags(flags), phaseFlags(flags, writeFlags(flags))

		return func() (string, error) { return d.pipeline.Apply(ctx, input(), *options) }
	case "status":
		input := inputFlags(flags)

		return func() (string, error) { return d.pipeline.Status(ctx, input()) }
	case "graph":
		input := inputFlags(flags)

		return func() (string, error) { return d.pipeline.Graph(ctx, input()) }
	case "poll":
		input := inputFlags(flags)

		return func() (string, error) { return d.pipeline.Poll(ctx, input()) }
	case "release":
		release := releaseFlags(flags)

		return func() (string, error) { return d.pipeline.Release(ctx, *release) }
	case "verify":
		digests := flags.String("digests", "",
			"signed SHA256SUMS file, the signature is in the same directory with the suffix .sig")

		return func() (string, error) { return d.pipeline.Verify(ctx, *digests, flags.Args()) }
	case "verify-key":
		key := keyFlags(flags)

		return func() (string, error) { return d.pipeline.VerifyKey(ctx, *key) }
	}

	return nil
}

func configFlag(flags *flag.FlagSet) *string {
	return flags.String("config", config.FileName, "path to the forge-ci file")
}

func inputFlags(flags *flag.FlagSet) func() pipelinecontroller.Input {
	file := configFlag(flags)
	root := flags.String("root", "", "directory holding the repos, defaults to the pipeline file's parent")

	return func() pipelinecontroller.Input { return pipelinecontroller.Input{Config: *file, Root: *root} }
}

func writeFlags(flags *flag.FlagSet) *reconcilecontroller.Options {
	options := &reconcilecontroller.Options{}

	flags.BoolVar(&options.DryRun, "dry-run", false, "say what would change and write nothing, anywhere")
	flags.BoolVar(&options.Force, "force", false,
		"rewrite a resource that exists and cannot be compared, which today means one thing: a secret")

	return options
}

func phaseFlags(flags *flag.FlagSet, options *reconcilecontroller.Options) *reconcilecontroller.Options {
	flags.StringVar(&options.Phase, "phase", "",
		"run one part of the apply: self-reconcile, evaluate or stages. Empty runs the whole loop")
	flags.StringVar(&options.Stage, "stage", "",
		"run this one stage, after the stage before it has a green record. "+
			"Without --phase it also reconciles, and it accepts uncommitted work when the stage publishes nothing")
	flags.StringVar(&options.Substage, "substage", "",
		"with --stage: run this one substage and its gates, and decide nothing for the stage")
	flags.StringVar(&options.Revision, "revision", "",
		"the revision this run is bound to, as the evaluate phase reported it")

	return options
}

func releaseFlags(flags *flag.FlagSet) *pipelinecontroller.Release {
	release := &pipelinecontroller.Release{}

	flags.StringVar(&release.Repository, "repo", "", "owner/name of the repo to publish the release in")
	flags.StringVar(&release.Tag, "tag", "", "the tag to publish")
	flags.StringVar(&release.Commit, "sha", "", "the commit the tag points at")
	flags.StringVar(&release.Directory, "dir", ".", "checkout the tag is written in")
	flags.StringVar(&release.Abandon, "abandon", "",
		"give up the release with this tag. It started and can never finish, and nobody uses its number again")
	flags.StringVar(&release.Config, "config", "",
		"with --abandon: path to the forge-ci file, defaults to "+config.FileName)
	flags.StringVar(&release.Root, "root", "",
		"with --abandon: directory holding the repos, defaults to the pipeline file's parent")
	flags.StringVar(&release.TokenEnv, "token-env", DefaultTokenEnv, "environment variable holding the GitHub token")
	flags.StringVar(&release.APIBaseURL, "api-base-url", "",
		"GitHub API base; empty means the public API, a fake in tests, a mirror in an airgap")

	return release
}

func keyFlags(flags *flag.FlagSet) *pipelinecontroller.PrivateKey {
	key := &pipelinecontroller.PrivateKey{}

	flags.StringVar(&key.Secret, "secret", "", "name of the secret with the private key, for the messages")
	flags.StringVar(&key.Signature, "signature", "", "file with the signature of the test text that the private key made")
	flags.BoolVar(&key.IsRegistry, "registry", false,
		"compare with the public key for the registry of engines, which forge-ci contains")
	flags.StringVar(&key.PublicKeys, "public-keys", "", "compare with the Ed25519 public keys for images in this file")

	return key
}
