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

package reconcilecontroller_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

type jobs struct {
	t        *testing.T
	engines  *fakeEngines
	pipeline config.Pipeline
	revision string
	state    map[string]string
}

func evaluated(t *testing.T, p config.Pipeline) *jobs {
	t.Helper()

	engines := newFakeEngines(t)
	report, err := reconcile(t, engines.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, t.TempDir(), reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	return &jobs{t: t, engines: engines, pipeline: p, revision: report.Revision.ID, state: maps.Clone(engines.store)}
}

func (j *jobs) run(root, stage string) error {
	j.t.Helper()

	_, err := reconcile(j.t, j.engines.caller(), gitAt(j.t, "abc123", "v0.1.9"), clock()).
		Apply(context.Background(), j.pipeline, root, reconcilecontroller.Options{
			Phase: reconcilecontroller.PhaseStages, Stage: stage, Revision: j.revision,
		})

	return err
}

func (j *jobs) runsInTheState() []string {
	var runs []string

	for key := range j.engines.store {
		if strings.HasPrefix(key, "run/") {
			runs = append(runs, strings.TrimPrefix(key, "run/"+j.revision+"/"))
		}
	}

	slices.Sort(runs)

	return runs
}

func (j *jobs) handsOver(from, to, stage string) string {
	j.t.Helper()

	directory := filepath.Join(citypes.RecordDir, j.revision, stage)
	require.NoError(j.t, os.CopyFS(filepath.Join(to, directory), os.DirFS(filepath.Join(from, directory))))

	return filepath.Join(to, directory, "default.json")
}

func threeStages() config.Pipeline {
	return pipeline(stage("test", substage("default", []string{"build"})), stage("build", substage("default", []string{"build"})), releaseStage())
}

func TestOnlyTheStageThatPublishesWritesTheStateAndItWritesTheRecordsOfAllStages(t *testing.T) {
	ci := evaluated(t, threeStages())
	test, build, release := t.TempDir(), t.TempDir(), t.TempDir()

	require.NoError(t, ci.run(test, "test"))
	ci.handsOver(test, build, "test")
	require.NoError(t, ci.run(build, "build"))
	require.Equal(t, ci.state, ci.engines.store, "a job without a token leaves the state as it was")

	ci.handsOver(test, release, "test")
	ci.handsOver(build, release, "build")
	require.NoError(t, ci.run(release, "release"))
	require.Equal(t, []string{"build/default", "release/publish", "test/default"}, ci.runsInTheState())
}

func TestAStageWithoutTheRecordOfTheStageBeforeItIsRefused(t *testing.T) {
	ci := evaluated(t, threeStages())

	require.NoError(t, ci.run(t.TempDir(), "test"))
	require.ErrorIs(t, ci.run(t.TempDir(), "build"), reconcilecontroller.ErrStageOutOfOrder)
}

func TestARecordThatNamesAnotherStageOrRevisionOrAChangedLockIsRefusedAndNothingReachesTheState(t *testing.T) {
	for name, change := range map[string]func(record map[string]any){
		"another stage":    func(record map[string]any) { record["run"].(map[string]any)["stage"] = "build" },
		"another substage": func(record map[string]any) { record["run"].(map[string]any)["substage"] = "unit" },
		"another revision": func(record map[string]any) { record["run"].(map[string]any)["revision"] = "other" },
		"a lock with a path outside of the revision": func(record map[string]any) {
			record["dependencyLocks"] = []any{map[string]any{"revision": record["run"].(map[string]any)["revision"], "path": "../other/go.sum", "sha256": hashOf("a"), "lockfile": "a"}}
		},
		"a lock with a wrong checksum": func(record map[string]any) {
			record["dependencyLocks"] = []any{map[string]any{"revision": record["run"].(map[string]any)["revision"], "path": "go.sum", "sha256": hashOf("b"), "lockfile": "a"}}
		},
		"a lock of another revision": func(record map[string]any) {
			record["dependencyLocks"] = []any{map[string]any{"revision": "other", "path": "go.sum", "sha256": hashOf("a"), "lockfile": "a"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ci := evaluated(t, pipeline(stage("test", substage("default", []string{"build"})), releaseStage()))
			test, release := t.TempDir(), t.TempDir()
			require.NoError(t, ci.run(test, "test"))

			file := ci.handsOver(test, release, "test")
			payload, err := os.ReadFile(file)
			require.NoError(t, err)

			var record map[string]any
			require.NoError(t, json.Unmarshal(payload, &record))
			change(record)

			payload, err = json.Marshal(record)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, payload, 0o600))

			require.ErrorIs(t, ci.run(release, "release"), reconcilecontroller.ErrRecord)
			require.Equal(t, ci.state, ci.engines.store)
			require.Empty(t, ci.engines.published)
		})
	}
}

func TestAnEngineLearnsWhichStagePublishesAndWhatEachSubstageReads(t *testing.T) {
	builder := substage("default", []string{"build"})
	builder.Uses = []string{}

	release := releaseStage()
	release.Substages = append(release.Substages, substage("announce", []string{"build"}))

	p := pipeline(stage("test", substage("default", []string{"build"})), stage("build", builder), release)

	engines := newFakeEngines(t)
	_, err := reconcile(t, engines.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, t.TempDir(), reconcilecontroller.Options{Phase: reconcilecontroller.PhaseSelfReconcile})
	require.NoError(t, err)

	stages := engines.stages
	require.Len(t, stages, 3)
	require.Equal(t, []bool{false, false, true}, []bool{stages[0].Publishes, stages[1].Publishes, stages[2].Publishes})
	require.Empty(t, stages[0].Substages[0].Uses)
	require.Empty(t, stages[1].Substages[0].Uses, "an empty list reads nothing")
	require.Equal(t, []string{"build/default"}, stages[2].Substages[0].Uses)
	require.Empty(t, stages[2].Substages[1].Uses, "no list reads nothing beside an artifact engine")
}

func TestAnEngineLearnsTheRepositoryOfTheImageFromThePipeline(t *testing.T) {
	p := pipeline(stage("build", substage("default", []string{"build"})), releaseStage())
	for i := range p.Engines {
		p.Engines[i].Spec = map[string]any{"image": " ghcr.io/owner/forge "}
	}

	engines := newFakeEngines(t)
	_, err := reconcile(t, engines.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, t.TempDir(), reconcilecontroller.Options{Phase: reconcilecontroller.PhaseSelfReconcile})
	require.NoError(t, err)

	require.Empty(t, engines.stages[0].Substages[0].Image, "only an artifact engine publishes an image")
	require.Equal(t, "ghcr.io/owner/forge", engines.stages[1].Substages[0].Image)
}

func builtTool() citypes.RunOutput {
	return citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
		{Name: "tool", Type: "binary", OS: "linux", Arch: "amd64", Location: "forge-ci-artifact://rev/golden-rust/tool"},
	}}}
}

func TestAStageThatPublishesNeverCopiesAFileOfAnotherJobIntoItsWorkspace(t *testing.T) {
	ci := evaluated(t, threeStages())
	ci.engines.runOutputs["build/default"] = builtTool()
	test, build, release := t.TempDir(), t.TempDir(), t.TempDir()

	require.NoError(t, ci.run(test, "test"))
	ci.handsOver(test, build, "test")
	require.NoError(t, ci.run(build, "build"))

	ci.handsOver(test, release, "test")
	ci.handsOver(build, release, "build")
	ci.engines.restored, ci.engines.copied = nil, false
	require.NoError(t, ci.run(release, "release"))
	require.NotEmpty(t, ci.engines.restored)
	require.False(t, ci.engines.copied)
}

func TestARefusedReleaseNamesTheFilesThatEachSubstageBelowNeedsBuilt(t *testing.T) {
	scan := substage("scan", []string{"build"})
	scan.Needs = []string{"default"}

	for name, wanted := range map[string]struct {
		needs   []string
		message string
	}{
		"a substage without a file": {
			needs:   []string{"scan"},
			message: `stage "build" substage "registry": no program. Files of the substages below needs: scan built none`,
		},
		"a substage with a file and one without": {
			needs:   []string{"default", "scan"},
			message: `stage "build" substage "registry": no program. Files of the substages below needs: default built tool, scan built none`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			registry := config.Substage{Name: "registry", Engine: "gh", Uses: []string{}, Needs: wanted.needs}
			p := pipeline(stage("build", substage("default", []string{"build"}), scan, registry), releaseStage())
			p.Engines[0].Spec = map[string]any{"workflows": []any{map[string]any{"signature": map[string]any{"stage": "build"}}}}

			ci := evaluated(t, p)
			ci.engines.runOutputs["build/default"] = builtTool()
			ci.engines.failOn[call{uriRelease, "publish"}] = errors.New("no program")

			require.EqualError(t, ci.run(t.TempDir(), "build"), wanted.message)
		})
	}
}

func TestTheStageThatTheWorkflowSignsWritesTheRegistryOfItsOwnFilesAndPublishesNothing(t *testing.T) {
	registry := config.Substage{Name: "registry", Engine: "gh", Uses: []string{}, Needs: []string{"default"}}
	p := pipeline(stage("build", substage("default", []string{"build"}), registry), releaseStage())
	p.Engines[0].Spec = map[string]any{"workflows": []any{map[string]any{"signature": map[string]any{"stage": "build"}}}}

	ci := evaluated(t, p)
	ci.engines.runOutputs["build/default"] = builtTool()
	ci.engines.waitsForASignature = true
	build, release := t.TempDir(), t.TempDir()

	require.NoError(t, ci.run(build, "build"))
	require.Equal(t, ci.state, ci.engines.store, "the job that signs has no token and writes no state")
	require.Len(t, ci.engines.published, 1)
	require.Equal(t, "tool", ci.engines.published[0].Artifacts[0].Name)

	ci.handsOver(build, release, "build")
	ci.engines.waitsForASignature = false
	require.NoError(t, ci.run(release, "release"))
	require.Equal(t, ci.engines.published[0].Artifacts, ci.engines.published[1].Artifacts)
	require.Equal(t, []string{"build/default", "build/registry", "release/publish"}, ci.runsInTheState())
}

func builtImageAndItsTool() citypes.RunOutput {
	return citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
		{Name: "tool-of-the-image", Type: "binary", OS: "linux", Arch: "amd64", Location: "forge-ci-artifact://rev/golden-rust/tool-of-the-image"},
		{Name: "image", Type: "container", Location: "forge-ci-artifact://rev/golden-rust/image.oci"},
	}}}
}

func TestTheSignedRegistryNamesExactlyTheFilesThatTheSameEnginePublishesLater(t *testing.T) {
	registry := config.Substage{Name: "registry", Engine: "gh", Uses: []string{}, Needs: []string{"default", "container"}}
	release := releaseStage()
	release.Substages = append(release.Substages, config.Substage{Name: "publish-image", Engine: "images", Uses: []string{"build/container"}, Needs: []string{"publish"}})

	p := pipeline(stage("build", substage("default", []string{"build"}), substage("container", []string{"build"}), registry), release)
	p.Engines[0].Spec = map[string]any{"workflows": []any{map[string]any{"signature": map[string]any{"stage": "build"}}}}
	p.Engines = append(p.Engines, config.Engine{Alias: "images", Type: config.PortArtifact, Engine: uriRelease, Manager: "local"})

	ci := evaluated(t, p)
	ci.engines.runOutputs["build/default"] = builtTool()
	ci.engines.runOutputs["build/container"] = builtImageAndItsTool()
	ci.engines.waitsForASignature = true
	build, publish := t.TempDir(), t.TempDir()

	require.NoError(t, ci.run(build, "build"))

	ci.handsOver(build, publish, "build")
	ci.engines.waitsForASignature = false
	require.NoError(t, ci.run(publish, "release"))

	require.Len(t, ci.engines.published, 3)
	signed, released := ci.engines.published[0].Artifacts, ci.engines.published[1].Artifacts
	require.Len(t, released, 1)
	require.Equal(t, "tool", released[0].Name)
	require.Equal(t, released, signed, "a list with another file fits no release")
}
