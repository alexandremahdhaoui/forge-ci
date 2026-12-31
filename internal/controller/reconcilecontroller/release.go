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

package reconcilecontroller

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

const (
	KindRelease = "release"

	evaluationKeyPrefix = "evaluate-"
)

var ErrUnclaimedSubject = errors.New("cannot decide what to release")

var ErrNoEvaluation = errors.New("no evaluation recorded for this revision; run the evaluate phase first")

type releaseRecord struct {
	Revision   string            `json:"revision"`
	Version    string            `json:"version"`
	Tag        string            `json:"tag"`
	Repo       string            `json:"repo,omitempty"`
	Repos      map[string]string `json:"repos,omitempty"`
	Trees      map[string]string `json:"trees,omitempty"`
	Index      string            `json:"index,omitempty"`
	URL        string            `json:"url,omitempty"`
	ReleasedAt time.Time         `json:"releasedAt"`
	BuiltAs    string            `json:"builtAs,omitempty"`
	Abandoned  *abandonment      `json:"abandoned,omitempty"`
}

type releaseDecision struct {
	Revision citypes.Revision  `json:"revision,omitempty"`
	Version  string            `json:"version,omitempty"`
	Tag      string            `json:"tag,omitempty"`
	Previous string            `json:"previous,omitempty"`
	Skip     bool              `json:"skip,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	URL      string            `json:"url,omitempty"`
	Repos    map[string]string `json:"repos,omitempty"`
	Trees    map[string]string `json:"trees,omitempty"`
	BuiltAs  string            `json:"builtAs,omitempty"`
}

func (d releaseDecision) versionOfTheRuns() string {
	return cmp.Or(d.BuiltAs, d.Version)
}

func (c *Controller) decideRelease(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	root string,
	revision citypes.Revision,
) (releaseDecision, error) {
	home, releases := releaseHome(p, index, root)
	if !releases {
		return releaseDecision{}, nil
	}

	if rec, err := c.readRelease(ctx, index, revision.ID); err != nil {
		return releaseDecision{}, err
	} else if rec != nil && rec.Abandoned == nil {
		return releaseDecision{
			Version: rec.Version, Tag: rec.Tag, URL: rec.URL,
			Reason: fmt.Sprintf(
				"Release %s. This revision was released under it already, so every publish converges.",
				rec.Version),
			Repos: rec.Repos, Trees: rec.Trees, BuiltAs: rec.BuiltAs,
		}, nil
	}

	engine, _ := firstArtifactEngine(p, index)
	set := releaseSet(p, engine, revision)

	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}

	sort.Strings(names)

	previous, prev, err := c.lastReleaseThatStands(ctx, p, index, home)
	if err != nil {
		return releaseDecision{}, fmt.Errorf("reading the last released version: %w", err)
	}

	scan, err := c.bumpLevel(ctx, p, root, previous, names)
	if err != nil {
		return releaseDecision{}, err
	}

	previousTag := artifactcontroller.TagName(p.Versioning.TagPrefix, previous)

	if previous != "" && scan.Level == artifactcontroller.LevelNone {
		return releaseDecision{
			Skip: true, Previous: previous, Reason: nothingReleasable(previousTag, scan),
		}, nil
	}

	trees, err := c.treeHashes(ctx, root, names, p.Versioning.IgnorePaths)
	if err != nil {
		return releaseDecision{}, err
	}

	if previous != "" {
		if prev != nil && len(prev.Repos) > 0 && sameMap(prev.Repos, set) {
			return releaseDecision{
				Version: prev.Version, Tag: prev.Tag, Previous: previous, Skip: true, URL: prev.URL,
				Reason: fmt.Sprintf("Nothing to release. The release set holds the same code as %s.", previousTag),
				Repos:  set, Trees: trees,
			}, nil
		}

		if prev != nil && len(prev.Trees) > 0 && len(p.Versioning.IgnorePaths) > 0 && sameMap(prev.Trees, trees) {
			return releaseDecision{
				Version: prev.Version, Tag: prev.Tag, Previous: previous, Skip: true, URL: prev.URL,
				Reason: fmt.Sprintf("Nothing to release. The release set holds the same code as %s. Only ignored paths changed.", previousTag),
				Repos:  set, Trees: trees,
			}, nil
		}
	}

	next, err := c.nextVersion(ctx, p, index, previous, scan.Level)
	if err != nil {
		return releaseDecision{}, fmt.Errorf("deciding the next version: %w", err)
	}

	return releaseDecision{
		Version: next, Tag: artifactcontroller.TagName(p.Versioning.TagPrefix, next),
		Previous: previous, Repos: set, Trees: trees,
		Reason: releasing(next, previous, scan),
	}, nil
}

func (c *Controller) lastReleaseThatStands(
	ctx context.Context, p config.Pipeline, index engineIndex, home string,
) (string, *releaseRecord, error) {
	var abandoned []string

	for {
		version, err := c.git.LatestTag(ctx, home, p.Versioning.TagPrefix, abandoned...)
		if err != nil || version == "" {
			return "", nil, err
		}

		recorded, err := c.readRelease(ctx, index, "by-tag/"+artifactcontroller.TagName(p.Versioning.TagPrefix, version))
		if err != nil || recorded == nil || recorded.Abandoned == nil {
			return version, recorded, err
		}

		abandoned = append(abandoned, version)
	}
}

func (c *Controller) nextVersion(
	ctx context.Context, p config.Pipeline, index engineIndex, previous string, level artifactcontroller.Level,
) (string, error) {
	next, err := artifactcontroller.Bump(previous, level, p.Versioning.Cap)
	if err != nil {
		return "", err
	}

	recorded, err := c.readRelease(ctx, index, "by-tag/"+artifactcontroller.TagName(p.Versioning.TagPrefix, next))
	if err != nil || recorded == nil || recorded.Abandoned == nil {
		return next, err
	}

	return c.nextVersion(ctx, p, index, next, max(level, artifactcontroller.LevelPatch))
}

func nothingReleasable(previousTag string, scan commitScan) string {
	if scan.Count == 0 {
		return fmt.Sprintf("Nothing to release. No repo in the release set has a new commit since %s.", previousTag)
	}

	if scan.Count == 1 {
		return fmt.Sprintf("Nothing to release. 1 commit since %s, and it is a kind that never releases: %s.",
			previousTag, scan.Ignored)
	}

	return fmt.Sprintf("Nothing to release. %d commits since %s, and each one is a kind that never releases. Example: %s.",
		scan.Count, previousTag, scan.Ignored)
}

func releasing(next, previous string, scan commitScan) string {
	if previous == "" {
		return fmt.Sprintf("Release %s: the first release.", next)
	}

	if scan.Semantic && scan.Deciding != "" {
		return fmt.Sprintf("Release %s (%s): %s.", next, scan.Level, scan.Deciding)
	}

	return fmt.Sprintf("Release %s (%s).", next, scan.Level)
}

func releaseSet(p config.Pipeline, engine config.Engine, revision citypes.Revision) map[string]string {
	ignored := config.IgnoreRepos(engine.Spec)
	set := map[string]string{}

	for _, repo := range p.Repos {
		if sha := revision.Repos[repo.Name]; sha != "" && !slices.Contains(ignored, repo.Name) {
			set[repo.Name] = sha
		}
	}

	return set
}

func (c *Controller) treeHashes(
	ctx context.Context,
	root string,
	names []string,
	ignore []string,
) (map[string]string, error) {
	out := make(map[string]string, len(names))

	for _, name := range names {
		hash, err := c.git.TreeHash(ctx, filepath.Join(root, name), ignore...)
		if err != nil {
			return nil, fmt.Errorf("hashing the tree of %q: %w", name, err)
		}

		out[name] = hash
	}

	return out, nil
}

func sameMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		if b[k] != v {
			return false
		}
	}

	return true
}

func (c *Controller) readRelease(ctx context.Context, index engineIndex, key string) (*releaseRecord, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindRelease, Key: key, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, nil
	}

	var rec releaseRecord
	if err := json.Unmarshal([]byte(out.Payload), &rec); err != nil {
		return nil, fmt.Errorf("reading release %q: %w", key, err)
	}

	return &rec, nil
}

func (c *Controller) writeRelease(ctx context.Context, index engineIndex, rec releaseRecord) error {
	if err := c.putJSON(ctx, index, KindRelease, rec.Revision, rec); err != nil {
		return err
	}

	if rec.Tag == "" {
		return nil
	}

	return c.putJSON(ctx, index, KindRelease, "by-tag/"+rec.Tag, rec)
}

func (c *Controller) readEvaluation(ctx context.Context, index engineIndex, revision string) (releaseDecision, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindOwned, Key: evaluationKeyPrefix + revision, Spec: index.stateSpec,
	}, &out); err != nil {
		return releaseDecision{}, err
	}

	if !out.Found {
		return releaseDecision{}, fmt.Errorf("%w: %s", ErrNoEvaluation, revision)
	}

	var d releaseDecision
	if err := json.Unmarshal([]byte(out.Payload), &d); err != nil {
		return releaseDecision{}, fmt.Errorf("reading the evaluation for %s: %w", revision, err)
	}

	return d, nil
}

func (c *Controller) writeEvaluation(ctx context.Context, index engineIndex, revision string, d releaseDecision) error {
	return c.putJSON(ctx, index, KindOwned, evaluationKeyPrefix+revision, d)
}

func (c *Controller) putArtifacts(
	ctx context.Context,
	engine config.Engine,
	revision string,
	root string,
	result *citypes.ForgeResult,
) error {
	if result == nil || len(result.Artifacts) == 0 {
		return nil
	}

	var out citypes.ArtifactPutOutput

	err := c.caller.Call(ctx, engine.Engine, ToolPut, citypes.ArtifactPutInput{
		Revision: revision, Artifacts: result.Artifacts, Root: root, Spec: orEmpty(engine.Spec),
	}, &out)
	if err != nil {
		return err
	}

	result.Artifacts = out.Artifacts

	return nil
}

func (c *Controller) restoreArtifacts(
	ctx context.Context,
	index engineIndex,
	revision string,
	root string,
	stages []StageReport,
	inPlace bool,
) ([]forge.Artifact, error) {
	out := []forge.Artifact{}

	for _, stage := range stages {
		for _, run := range stage.Runs {
			if run.Forge == nil || len(run.Forge.Artifacts) == 0 {
				continue
			}

			if _, err := index.require(run.Engine, config.PortArtifact); err == nil {
				continue
			}

			engine, err := index.require(run.Engine, config.PortCompute)
			if err != nil {
				return nil, fmt.Errorf("restoring what %s/%s built: %w", stage.Name, run.Substage, err)
			}

			var got citypes.ArtifactGetOutput

			err = c.caller.Call(ctx, engine.Engine, ToolGet, citypes.ArtifactGetInput{
				Revision: revision, Artifacts: run.Forge.Artifacts, Root: root, InPlace: inPlace, Spec: orEmpty(engine.Spec),
			}, &got)
			if err != nil {
				return nil, fmt.Errorf("restoring what %s/%s built: %w", stage.Name, run.Substage, err)
			}

			out = append(out, got.Artifacts...)
		}
	}

	return out, nil
}

func (c *Controller) artifactsAtHand(
	ctx context.Context,
	index engineIndex,
	sub config.Substage,
	revision string,
	root string,
	run *citypes.Run,
) (bool, error) {
	if run.Forge == nil || len(run.Forge.Artifacts) == 0 {
		return true, nil
	}

	engine, err := index.require(sub.Engine, config.PortCompute)
	if err != nil {
		return !slices.ContainsFunc(run.Forge.Artifacts, func(artifact forge.Artifact) bool {
			_, _, err := fsadapter.Digest(filepath.Join(root, artifact.Location))

			return err != nil
		}), nil
	}

	var got citypes.ArtifactGetOutput

	err = c.caller.Call(ctx, engine.Engine, ToolGet, citypes.ArtifactGetInput{
		Revision: revision, Artifacts: run.Forge.Artifacts, Root: root, Spec: orEmpty(engine.Spec),
	}, &got)
	if err != nil {
		return false, fmt.Errorf("asking whether what %s/%s built is at hand: %w", run.Stage, run.Substage, err)
	}

	return len(got.Artifacts) == len(run.Forge.Artifacts), nil
}

func sameBytes(root string, uploads []artifactcontroller.Upload, previous *releaseRecord) (bool, error) {
	if previous == nil || previous.Index == "" || len(uploads) == 0 {
		return false, nil
	}

	var index registrytypes.Index
	if err := json.Unmarshal([]byte(previous.Index), &index); err != nil {
		return false, fmt.Errorf("reading the index %s shipped: %w", previous.Tag, err)
	}

	shipped := map[string]string{}

	for _, tool := range index.Tools {
		for _, platform := range tool.Platforms {
			shipped[platform.Asset] = strings.TrimPrefix(platform.Digest, "sha256:")
		}
	}

	if len(shipped) != len(uploads) {
		return false, nil
	}

	for _, upload := range uploads {
		path := upload.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}

		digest, _, err := fsadapter.Digest(path)
		if err != nil {
			return false, err
		}

		if shipped[upload.Asset] != digest {
			return false, nil
		}
	}

	return true, nil
}
