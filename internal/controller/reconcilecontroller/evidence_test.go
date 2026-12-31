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
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const keptTool = "tools/golden-rust/tool"

func pipelineWithACanary() config.Pipeline {
	canary := substage("canary", []string{"build"})
	canary.Uses = []string{"build/default"}

	lint := substage("lint", []string{"build"})
	lint.Uses = []string{}

	return pipeline(stage("test", lint), stage("build", substage("default", []string{"build"})), stage("try", canary), releaseStage())
}

func builds(t *testing.T, f *fakeEngines, root, content string) {
	t.Helper()

	file := filepath.Join(root, citypes.ArtifactDir, filepath.FromSlash(keptTool))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))

	f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{
		Artifacts: []forge.Artifact{{Name: "tool", Type: "binary", Location: "forge-ci-artifact://" + keptTool}},
	}}
}

func (f *fakeEngines) stagesThatRan() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	stages := make([]string, 0, len(f.runInputs))
	for _, input := range f.runInputs {
		stages = append(stages, input.Stage)
	}

	f.runInputs = nil

	return stages
}

func releaseThatIsGivenUp(t *testing.T, f *fakeEngines, p config.Pipeline, root string) {
	t.Helper()

	f.failOn[publishCall] = errBoom

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
	require.ErrorIs(t, err, errBoom)
	require.Equal(t, []string{"test", "build", "try"}, f.stagesThatRan())
	delete(f.failOn, publishCall)

	git := gitAt(t, "abc123", "v0.1.9")
	git.EXPECT().Committer(mock.Anything, root).Return("Ada <ada@example.com>", nil).Once()

	_, err = reconcile(t, f.caller(), git, clock()).Abandon(t.Context(), p, root, "v0.1.10")
	require.NoError(t, err)
}

func TestANewNumberBuildsAgainAndAStageThatUsesTheFilesRunsAgainOnlyForOtherFiles(t *testing.T) {
	for name, one := range map[string]struct {
		content string
		again   []string
	}{
		"the program names its version":         {content: "a program of v0.1.11", again: []string{"build", "try"}},
		"the program is the same byte for byte": {content: "a program of v0.1.10", again: []string{"build"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeEngines(t)
			p, root := pipelineWithACanary(), t.TempDir()

			builds(t, f, root, "a program of v0.1.10")
			releaseThatIsGivenUp(t, f, p, root)
			f.onRun = func() { builds(t, f, root, one.content) }

			report, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
			require.NoError(t, err)
			require.Equal(t, "v0.1.11", report.Version)
			require.Equal(t, one.again, f.stagesThatRan())
			require.Len(t, f.published, 1)
			require.Equal(t, "v0.1.11", f.published[0].Version)
		})
	}
}

func TestAFileWithoutADigestCountsForItsVersion(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineWithACanary()
	f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{
		Artifacts: []forge.Artifact{{Name: "tool", Type: "container", Location: "registry.example/tool:abc123"}},
	}}

	releaseThatIsGivenUp(t, f, p, "/work")

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, []string{"build", "try"}, f.stagesThatRan())
}

func TestEachStageThatPublishesPublishesAgainUnderANewNumber(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	p.Stages[1].Substages = append(p.Stages[1].Substages, substage("announce", []string{"build"}))
	p.Stages[2].Substages[0].Gates = []string{"approve"}
	f.gateStatus = citypes.StatusFailed

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, []string{"build", "release"}, f.stagesThatRan())
	require.Len(t, f.published, 2)
	require.Contains(t, f.store["release/latest"], `"state": "started"`)

	git := gitAt(t, "abc123", "v0.1.10")
	git.EXPECT().Committer(mock.Anything, "/work").Return("Ada <ada@example.com>", nil).Once()

	_, err = reconcile(t, f.caller(), git, clock()).Abandon(t.Context(), p, "/work", "v0.1.10")
	require.NoError(t, err)

	f.gateStatus, f.published = citypes.StatusPassed, nil

	_, err = reconcile(t, f.caller(), withoutTheTag(gitAt(t, "abc123", "v0.1.10"), "v0.1.10", "v0.1.9"), clock()).
		Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, []string{"release"}, f.stagesThatRan(), "the announcement names the new number, and the test stage counts for the revision")
	require.Len(t, f.published, 2, "the image and the files go out again")

	for _, input := range f.published {
		require.Equal(t, "v0.1.11", input.Version)
	}

	require.Contains(t, f.store["release/latest"], `"state": "finished"`)
}

func TestAStageNeverReadsTheFilesOfAnotherNumber(t *testing.T) {
	f := newFakeEngines(t)
	p, root := pipelineWithACanary(), t.TempDir()

	builds(t, f, root, "a program of v0.1.10")
	releaseThatIsGivenUp(t, f, p, root)

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, root, inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)

	opts := inPhase(reconcilecontroller.PhaseStages)
	opts.Stage, opts.Revision = "release", evaluate.Revision.ID

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, opts)
	require.ErrorIs(t, err, reconcilecontroller.ErrFilesOfAnotherVersion)
	require.ErrorContains(t, err, "build/default built them for v0.1.10, and this run releases v0.1.11")
	require.Empty(t, f.published)
}

func (f *fakeEngines) losesTheTool(t *testing.T, root, nextContent string) {
	t.Helper()

	f.missing = map[string]bool{"forge-ci-artifact://" + keptTool: true}
	f.onRun = func() {
		builds(t, f, root, nextContent)
		f.missing = nil
	}
}

func pipelineThatStopsAt(t *testing.T, f *fakeEngines, at int, root string) config.Pipeline {
	t.Helper()

	p := pipelineThatPublishesTwice()
	p.Stages[at].Substages[0].Gates = []string{"approve"}
	f.gateStatus, f.index = citypes.StatusFailed, "the index of the release"

	builds(t, f, root, "the first build")

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
	require.NoError(t, err)
	require.Contains(t, f.store["release/latest"], `"state": "started"`)

	f.gateStatus, f.index, f.published = citypes.StatusPassed, "", nil

	return p
}

func TestARebuiltFileThatDiffersFromAPublicOneStopsTheRunBeforeItPublishesAnything(t *testing.T) {
	for name, stoppedAt := range map[string]int{
		"the run before stopped in the stage that published the file": 1,
		"the run before stopped in a later stage":                     2,
	} {
		t.Run(name, func(t *testing.T) {
			f, root := newFakeEngines(t), t.TempDir()
			p := pipelineThatStopsAt(t, f, stoppedAt, root)
			f.losesTheTool(t, root, "the second build")

			_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
			require.ErrorIs(t, err, reconcilecontroller.ErrPublicVersion)
			require.ErrorContains(t, err, "build/default forge-ci-artifact://"+keptTool+
				": release v0.1.10 holds the digest "+hashOf("the first build")+", this run built "+hashOf("the second build"))
			require.ErrorContains(t, err, "forge-ci release --abandon v0.1.10")
			require.Empty(t, f.published)
			require.Contains(t, f.store["release/latest"], `"state": "started"`)
		})
	}
}

func TestARebuiltFileWithTheSameBytesCompletesTheReleaseAndKeepsItsIndex(t *testing.T) {
	f, root := newFakeEngines(t), t.TempDir()
	p := pipelineThatStopsAt(t, f, 2, root)
	f.losesTheTool(t, root, "the first build")

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
	require.NoError(t, err)
	require.Len(t, f.published, 1, "only the stage that did not pass publishes again")
	require.Contains(t, f.store["release/latest"], `"state": "finished"`)
	require.Contains(t, f.store["release/by-tag/v0.1.10"], "the index of the release")
}

func TestAFileThatStaysInItsMemberCountsForItsDigest(t *testing.T) {
	for scheme, kind := range map[string]forge.ArtifactType{"": "registry", "file://": forge.TypeBinary} {
		t.Run("location "+scheme+"path", func(t *testing.T) {
			f, root := newFakeEngines(t), t.TempDir()
			p := pipelineWithACanary()

			file := filepath.Join(root, "golden-rust", "tool")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
			require.NoError(t, os.WriteFile(file, []byte("the same bytes"), 0o600))

			location := "golden-rust/tool"
			if scheme != "" {
				location = scheme + file
			}

			f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{
				Artifacts: []forge.Artifact{{Name: "tool", Type: kind, Location: location}},
			}}

			releaseThatIsGivenUp(t, f, p, root)

			_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
			require.NoError(t, err)
			require.Equal(t, []string{"build"}, f.stagesThatRan())
		})
	}
}

func TestEachArtifactEngineOfAStageGetsOnlyTheFilesThatItUses(t *testing.T) {
	f := newFakeEngines(t)

	publishing := config.Stage{Name: "release", Promotion: "all-pass"}

	for _, image := range []string{"one", "two"} {
		f.runOutputs["build/"+image] = citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{
			Artifacts: []forge.Artifact{{Name: image, Type: forge.TypeContainer, Location: "registry.example/" + image + ":abc123"}},
		}}
		publishing.Substages = append(publishing.Substages, config.Substage{Name: image, Engine: "gh", Uses: []string{"build/" + image}})
	}

	p := pipeline(stage("build", substage("one", []string{"build"}), substage("two", []string{"build"})), publishing)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Len(t, f.published, 2)

	var names []string

	for _, input := range f.published {
		require.Len(t, input.Artifacts, 1)
		names = append(names, input.Artifacts[0].Name)
	}

	require.ElementsMatch(t, []string{"one", "two"}, names)
}

func TestAPublicPartKeepsItsRecordWhenASubstageBeforeItFails(t *testing.T) {
	f, root := newFakeEngines(t), t.TempDir()
	p := pipeline(
		stage("build", substage("default", []string{"build"}), config.Substage{Name: "publish", Engine: "gh", Needs: []string{"default"}}),
		stage("images", substage("announce", []string{"build"}, "approve"), config.Substage{Name: "publish", Engine: "gh", Uses: []string{}}),
	)
	f.gateStatus = citypes.StatusFailed

	apply := func() (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
	}

	builds(t, f, root, "the first build")

	report, err := apply()
	require.NoError(t, err)
	require.Contains(t, f.store["release/latest"], `"state": "started"`)

	f.published = nil
	f.missing = map[string]bool{"forge-ci-artifact://" + keptTool: true}
	f.onRun = func() { f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusFailed} }

	stopped, err := apply()
	require.NoError(t, err)
	require.False(t, stopped.Advanced())

	var kept struct {
		Status citypes.Status `json:"status"`
	}

	require.NoError(t, json.Unmarshal([]byte(f.store["run/"+report.Revision.ID+"/build/publish"]), &kept))
	require.Equal(t, citypes.StatusPassed, kept.Status)

	f.losesTheTool(t, root, "the second build")

	_, err = apply()
	require.ErrorIs(t, err, reconcilecontroller.ErrPublicVersion)
	require.Empty(t, f.published)
}

func TestAnImageOutsideOfTheWorkspaceCountsForItsDigestAndAPlainDirectoryForItsVersion(t *testing.T) {
	for kind, again := range map[forge.ArtifactType][]string{
		forge.TypeContainer: {"build"},
		forge.TypeGenerated: {"build", "try"},
	} {
		t.Run(string(kind), func(t *testing.T) {
			f, root, outside := newFakeEngines(t), t.TempDir(), t.TempDir()
			p := pipelineWithACanary()

			require.NoError(t, os.WriteFile(filepath.Join(outside, "index.json"), []byte("the same bytes"), 0o600))
			f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusPassed, Forge: &citypes.ForgeResult{
				Artifacts: []forge.Artifact{{Name: "tool", Type: kind, Location: "file://" + outside}},
			}}

			releaseThatIsGivenUp(t, f, p, root)

			_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, plain)
			require.NoError(t, err)
			require.Equal(t, again, f.stagesThatRan())
		})
	}
}
