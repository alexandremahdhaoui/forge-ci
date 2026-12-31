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

package statecontroller

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const (
	KindRevision = "revision"
	KindRun      = "run"
	KindOwned    = "owned"
	KindRelease  = "release"
)

var (
	ErrNoBranch = errors.New("the state repo has a remote, and its commit stands on no branch that the remote names")

	ErrPath  = errors.New("the state engine needs spec.path naming the state repo")
	ErrKind  = errors.New("unknown state kind")
	ErrKinds = errors.New("spec.kinds must be kebab-case names")
	ErrLFS   = errors.New("spec.lfs must name declared kinds")
)

var kinds = map[string]string{
	KindRevision: "revisions",
	KindRun:      "runs",
	KindOwned:    "owned",
	KindRelease:  "releases",

	citypes.KindDependencyLock: "dependency-lock",
}

var kindPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func kindsFor(spec map[string]any) (map[string]string, error) {
	extras, ok := spec["kinds"]
	if !ok {
		return kinds, nil
	}

	list, ok := extras.([]any)
	if !ok {
		return nil, ErrKinds
	}

	merged := make(map[string]string, len(kinds)+len(list))
	for k, v := range kinds {
		merged[k] = v
	}

	for _, e := range list {
		name, ok := e.(string)
		if !ok || !kindPattern.MatchString(name) {
			return nil, fmt.Errorf("adding kind %v: %w", e, ErrKinds)
		}

		if _, exists := merged[name]; !exists {
			merged[name] = name
		}
	}

	return merged, nil
}

func lfsFor(spec map[string]any) (map[string]bool, error) {
	raw, ok := spec["lfs"]
	if !ok {
		return nil, nil
	}

	list, ok := raw.([]any)
	if !ok {
		return nil, ErrLFS
	}

	known, err := kindsFor(spec)
	if err != nil {
		return nil, err
	}

	out := make(map[string]bool, len(list))

	for _, e := range list {
		name, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("reading lfs entry %v: %w", e, ErrLFS)
		}

		if _, declared := known[name]; !declared {
			return nil, fmt.Errorf("lfs names %q, which no kind declares: %w", name, ErrLFS)
		}

		out[name] = true
	}

	return out, nil
}

type Controller struct {
	fs  fsadapter.FS
	git gitadapter.Git
}

func New(fs fsadapter.FS, git gitadapter.Git) *Controller {
	return &Controller{fs: fs, git: git}
}

func (c *Controller) Declare(spec map[string]any) (citypes.DeclareOutput, error) {
	root, err := rootOf(spec)
	if err != nil {
		return citypes.DeclareOutput{}, err
	}

	if _, err := kindsFor(spec); err != nil {
		return citypes.DeclareOutput{}, err
	}

	return citypes.DeclareOutput{Resources: []citypes.Resource{{Kind: "directory", Name: root}}}, nil
}

func (c *Controller) Get(ctx context.Context, in citypes.StateGetInput) (citypes.StateGetOutput, error) {
	target, err := c.pathFor(in.Spec, in.Kind, in.Key)
	if err != nil {
		return citypes.StateGetOutput{}, err
	}

	exists, err := c.fs.Exists(target)
	if err != nil {
		return citypes.StateGetOutput{}, fmt.Errorf("reading %s %q: %w", in.Kind, in.Key, err)
	}

	if !exists {
		return citypes.StateGetOutput{Found: false}, nil
	}

	payload, err := c.fs.ReadFile(target)
	if err != nil {
		return citypes.StateGetOutput{}, fmt.Errorf("reading %s %q: %w", in.Kind, in.Key, err)
	}

	return citypes.StateGetOutput{Found: true, Payload: string(payload)}, nil
}

func (c *Controller) Put(ctx context.Context, in citypes.StatePutInput) (citypes.StateGetOutput, error) {
	root, err := rootOf(in.Spec)
	if err != nil {
		return citypes.StateGetOutput{}, err
	}

	target, err := c.pathFor(in.Spec, in.Kind, in.Key)
	if err != nil {
		return citypes.StateGetOutput{}, err
	}

	if err := c.fs.WriteFile(target, []byte(in.Payload)); err != nil {
		return citypes.StateGetOutput{}, fmt.Errorf("writing %s %q: %w", in.Kind, in.Key, err)
	}

	lfs, err := lfsFor(in.Spec)
	if err != nil {
		return citypes.StateGetOutput{}, fmt.Errorf("writing %s %q: %w", in.Kind, in.Key, err)
	}

	targets := []string{target}

	if lfs[in.Kind] {
		known, err := kindsFor(in.Spec)
		if err != nil {
			return citypes.StateGetOutput{}, err
		}

		attrs, err := c.ensureLFSAttributes(root, known[in.Kind])
		if err != nil {
			return citypes.StateGetOutput{}, fmt.Errorf("writing %s %q: %w", in.Kind, in.Key, err)
		}

		targets = append(targets, attrs)
	}

	committed, err := c.commit(ctx, root, targets, in.Kind, in.Key, lfs[in.Kind])
	if err != nil {
		return citypes.StateGetOutput{}, err
	}

	if committed {
		if err := c.push(ctx, root); err != nil {
			return citypes.StateGetOutput{}, fmt.Errorf("recording %s %q: %w", in.Kind, in.Key, err)
		}
	}

	return citypes.StateGetOutput{Found: true, Payload: in.Payload}, nil
}

func (c *Controller) push(ctx context.Context, root string) error {
	if c.git == nil {
		return nil
	}

	has, err := c.git.HasRemote(ctx, root)
	if err != nil {
		return err
	}

	if !has {
		return nil
	}

	branch, err := c.git.Branch(ctx, root)
	if err != nil {
		return err
	}

	if branch == "" {
		return fmt.Errorf("%w: run git -C %s remote set-head origin --auto", ErrNoBranch, root)
	}

	err = c.git.Push(ctx, root, branch)
	if !errors.Is(err, gitadapter.ErrRejected) {
		return err
	}

	if err := c.git.PullRebase(ctx, root, branch); err != nil {
		return err
	}

	return c.git.Push(ctx, root, branch)
}

func (c *Controller) List(ctx context.Context, in citypes.StateGetInput) (citypes.StateListOutput, error) {
	root, err := rootOf(in.Spec)
	if err != nil {
		return citypes.StateListOutput{}, err
	}

	known, err := kindsFor(in.Spec)
	if err != nil {
		return citypes.StateListOutput{}, err
	}

	dir, ok := known[in.Kind]
	if !ok {
		return citypes.StateListOutput{}, fmt.Errorf("listing %q: %w", in.Kind, ErrKind)
	}

	base := filepath.Join(root, dir, filepath.FromSlash(in.Key))

	names, err := c.fs.Walk(base)
	if err != nil {
		return citypes.StateListOutput{}, fmt.Errorf("listing %s: %w", in.Kind, err)
	}

	keys := make([]string, 0, len(names))
	for _, n := range names {
		keys = append(keys, strings.TrimSuffix(n, ".json"))
	}

	return citypes.StateListOutput{Keys: keys}, nil
}

func (c *Controller) ensureLFSAttributes(root, dir string) (string, error) {
	path := filepath.Join(root, ".gitattributes")
	rule := dir + "/** filter=lfs diff=lfs merge=lfs -text"

	existing := ""

	exists, err := c.fs.Exists(path)
	if err != nil {
		return "", err
	}

	if exists {
		raw, err := c.fs.ReadFile(path)
		if err != nil {
			return "", err
		}

		existing = string(raw)
	}

	for _, line := range strings.Split(existing, "\n") {
		if strings.TrimSpace(line) == rule {
			return path, nil
		}
	}

	if existing != "" && !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}

	if err := c.fs.WriteFile(path, []byte(existing+rule+"\n")); err != nil {
		return "", err
	}

	return path, nil
}

func (c *Controller) commit(ctx context.Context, root string, targets []string, kind, key string, lfs bool) (bool, error) {
	if c.git == nil {
		return false, nil
	}

	isRepo, err := c.git.IsRepo(ctx, root)
	if err != nil {
		return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
	}

	if !isRepo {
		if err := c.git.Init(ctx, root); err != nil {
			return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
		}
	}

	if lfs {
		if err := c.git.LFSInstall(ctx, root); err != nil {
			return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
		}
	}

	relTargets := make([]string, 0, len(targets))

	for _, target := range targets {
		relTarget, err := filepath.Rel(root, target)
		if err != nil || strings.HasPrefix(relTarget, "..") {
			return false, fmt.Errorf(
				"recording %s %q: %s is outside the state root %s", kind, key, target, root)
		}

		if err := c.git.Add(ctx, root, relTarget); err != nil {
			return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
		}

		relTargets = append(relTargets, relTarget)
	}

	staged, err := c.git.Staged(ctx, root, relTargets...)
	if err != nil {
		return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
	}

	if !staged {
		return false, nil
	}

	if err := c.git.Commit(ctx, root, fmt.Sprintf("ci: %s %s", kind, key), relTargets...); err != nil {
		return false, fmt.Errorf("recording %s %q: %w", kind, key, err)
	}

	return true, nil
}

func (c *Controller) pathFor(spec map[string]any, kind, key string) (string, error) {
	root, err := rootOf(spec)
	if err != nil {
		return "", err
	}

	known, err := kindsFor(spec)
	if err != nil {
		return "", err
	}

	dir, ok := known[kind]
	if !ok {
		return "", fmt.Errorf("resolving %q: %w", kind, ErrKind)
	}

	if key == "" {
		return "", fmt.Errorf("resolving %s: key is required", kind)
	}

	clean := path.Clean("/" + strings.TrimSpace(key))

	return filepath.Join(root, dir, filepath.FromSlash(clean)+".json"), nil
}

func rootOf(spec map[string]any) (string, error) {
	dir, _ := spec["path"].(string)
	if strings.TrimSpace(dir) == "" {
		return "", ErrPath
	}

	root, _ := spec["root"].(string)
	if root == "" || filepath.IsAbs(dir) {
		return dir, nil
	}

	return filepath.Join(root, dir), nil
}
