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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactdircontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var ErrFilesOfAnotherVersion = errors.New("the built files belong to another version")

type recordedRun struct {
	citypes.Run

	Version string            `json:"version,omitempty"`
	Used    map[string]string `json:"used,omitempty"`
	Built   map[string]string `json:"built,omitempty"`
}

func (r recordedRun) passed() bool {
	return r.Status == citypes.StatusPassed && allGatesPassed(r.Run)
}

func (c *Controller) getRun(ctx context.Context, index engineIndex, key string) (*recordedRun, error) {
	c.records.Lock()
	run, known := index.records[key]
	c.records.Unlock()

	if known {
		return &run, nil
	}

	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindRun, Key: key, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, nil
	}

	if err := json.Unmarshal([]byte(out.Payload), &run); err != nil {
		return nil, fmt.Errorf("reading run %q: %w", key, err)
	}

	c.remember(index, run)

	return &run, nil
}

func (c *Controller) remember(index engineIndex, run recordedRun) {
	c.records.Lock()
	defer c.records.Unlock()

	index.records[runKey(run.Revision, run.Stage, run.Substage)] = run
}

func (c *Controller) keepRun(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage,
	run citypes.Run, version, root string,
) error {
	recorded := recordedRun{Run: run, Version: version}

	var err error

	if recorded.Used, err = c.filesUsedBy(ctx, p, index, stage, sub, run.Revision); err != nil {
		return err
	}

	if run.Status == citypes.StatusPassed {
		if recorded.Built, err = c.digestsOf(root, version, run.Forge); err != nil {
			return err
		}
	}

	c.remember(index, recorded)

	return c.keepRecord(ctx, index, record{Run: recorded})
}

func (c *Controller) keepHeld(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage,
	held citypes.Run, version, root string,
) error {
	before, err := c.runThatPassedBefore(ctx, p, index, stage, sub, held.Revision, version)
	if err != nil {
		return err
	}

	switch {
	case before == nil:
		return c.keepRun(ctx, p, index, stage, sub, held, version, root)
	case index.recordRoot != "":
		return c.writeRecord(index.recordRoot, record{Run: *before})
	default:
		return nil
	}
}

func (c *Controller) runThatPassedBefore(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage, revision, version string,
) (*recordedRun, error) {
	run, err := c.runThatCounts(ctx, p, index, stage, sub, revision, version)
	if err != nil {
		return nil, err
	}

	if run != nil && run.passed() {
		return run, nil
	}

	run, err = c.getRun(ctx, index, runKey(revision, stage.Name, sub.Name))
	if err != nil || run == nil {
		return nil, err
	}

	isAPublicPart := isArtifactEngine(index, sub.Engine) && run.Status == citypes.StatusPassed && run.Version == version
	if !isAPublicPart {
		return nil, nil
	}

	return run, nil
}

func (c *Controller) runThatCounts(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage, revision, version string,
) (*recordedRun, error) {
	run, err := c.getRun(ctx, index, runKey(revision, stage.Name, sub.Name))
	if err != nil || run == nil {
		return nil, err
	}

	belongsToItsVersion := len(run.Built) > 0 || isArtifactEngine(index, sub.Engine) || publishes(p, index, stage)
	if belongsToItsVersion && run.Version != version {
		return nil, nil
	}

	used, err := c.filesUsedBy(ctx, p, index, stage, sub, revision)
	if err != nil || !maps.Equal(run.Used, used) {
		return nil, err
	}

	return run, nil
}

func (c *Controller) runToReadFrom(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage, revision, version string,
) (*recordedRun, error) {
	recorded, err := c.getRun(ctx, index, runKey(revision, stage.Name, sub.Name))
	if err != nil || recorded == nil {
		return nil, err
	}

	run, err := c.runThatCounts(ctx, p, index, stage, sub, revision, version)
	if err != nil || run != nil {
		return run, err
	}

	name := stage.Name + "/" + sub.Name

	if recorded.Version != version {
		return nil, fmt.Errorf("%w: %s built them for %s, and this run releases %s. run the stage %s again first",
			ErrFilesOfAnotherVersion, name, cmp.Or(recorded.Version, "no release"), cmp.Or(version, "nothing"), stage.Name)
	}

	return nil, fmt.Errorf("%w: %s used other files than the stages before it built. run the stage %s again first",
		ErrStageOutOfOrder, name, stage.Name)
}

func (c *Controller) filesUsedBy(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage, revision string,
) (map[string]string, error) {
	readsEachFile := sub.Uses == nil && !isArtifactEngine(index, sub.Engine)

	var sources [][2]string

	for _, before := range stagesBefore(p, stage.Name) {
		for _, one := range before.Substages {
			if readsEachFile || named(sub.Uses, before.Name+"/"+one.Name) {
				sources = append(sources, [2]string{before.Name, one.Name})
			}
		}
	}

	for _, needed := range sub.Needs {
		sources = append(sources, [2]string{stage.Name, needed})
	}

	used := map[string]string{}

	for _, source := range sources {
		run, err := c.getRun(ctx, index, runKey(revision, source[0], source[1]))
		if err != nil {
			return nil, err
		}

		if run == nil {
			continue
		}

		for location, digest := range run.Built {
			used[source[0]+"/"+source[1]+" "+location] = digest
		}
	}

	return used, nil
}

func (c *Controller) digestsOf(root, version string, result *citypes.ForgeResult) (map[string]string, error) {
	if result == nil {
		return nil, nil
	}

	digests := make(map[string]string, len(result.Artifacts))

	for _, artifact := range result.Artifacts {
		digest, err := c.digestOnDisk(root, artifact)
		if err != nil {
			return nil, fmt.Errorf("reading the digest of %s: %w", artifact.Location, err)
		}

		digests[artifact.Location] = cmp.Or(digest, artifact.Digest, "no digest, built for "+cmp.Or(version, "no release"))
	}

	return digests, nil
}

func (c *Controller) digestOnDisk(root string, artifact forge.Artifact) (string, error) {
	kept, isKept := strings.CutPrefix(artifact.Location, artifactdircontroller.ArtifactScheme)
	path := filepath.Join(root, filepath.FromSlash(citypes.ArtifactDir), filepath.FromSlash(kept))

	if !isKept {
		plain, isFile := strings.CutPrefix(artifact.Location, "file://")
		if plain == "" || (!isFile && strings.Contains(plain, ":")) {
			return "", nil
		}

		if path = filepath.FromSlash(plain); !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
	}

	exists, err := c.fs.Exists(path)
	if err != nil || !exists {
		return "", err
	}

	isDirectory, err := c.fs.IsDir(path)
	if err != nil {
		return "", err
	}

	switch {
	case artifact.Location == citypes.RegistryFile:
		return c.digestWithoutItsTime(path)
	case !isDirectory:
		digest, _, err := c.fs.Digest(path)

		return digest, err
	case !isKept && artifact.Type != forge.TypeContainer:
		return "", nil
	}

	files, err := c.fs.Walk(path)
	if err != nil {
		return "", err
	}

	sum := sha256.New()

	for _, file := range files {
		digest, _, err := c.fs.Digest(filepath.Join(path, filepath.FromSlash(file)))
		if err != nil {
			return "", err
		}

		_, _ = fmt.Fprintf(sum, "%s %s\n", digest, file)
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

func (c *Controller) digestWithoutItsTime(registry string) (string, error) {
	content, err := c.fs.ReadFile(registry)
	if err != nil {
		return "", err
	}

	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(content, &fields); err != nil {
		return "", fmt.Errorf("reading the registry of engines: %w", err)
	}

	delete(fields, "createdAt")

	withoutItsTime, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("reading the registry of engines: %w", err)
	}

	sum := sha256.Sum256(withoutItsTime)

	return hex.EncodeToString(sum[:]), nil
}
