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
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestARerunOfAReleasedRevisionReusesItsVersionAndProceeds(t *testing.T) {
	f := newFakeEngines(t)
	c := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock())
	p := releasingPipeline()

	first, err := c.Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, "v0.1.10", first.Version)
	require.Len(t, f.published, 1)

	second, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.10"), clock()).
		Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.False(t, second.Skipped, "a rerun finishes what the last run started")
	require.Equal(t, "v0.1.10", second.Version, "the recorded number, never a bump")
	require.Len(t, f.published, 1, "a publish that passed for this revision is not repeated")
}

func TestAnUnchangedReleaseSetConvergesWithoutTheEngine(t *testing.T) {
	f := newFakeEngines(t)

	p := releasingPipeline()
	p.Repos = append(p.Repos, config.Repo{Name: "golden-go", URL: "https://example.com/golden-go"})
	ignoreRepos(&p, "golden-go")

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.Len(t, f.published, 1)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/work/golden-go").Return("def456", nil).Maybe()
	git.EXPECT().HeadSHA(mock.Anything, mock.Anything).Return("abc123", nil).Maybe()
	git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("", nil).Maybe()
	git.EXPECT().LatestTag(mock.Anything, mock.Anything, mock.Anything).Return("v0.1.10", nil).Maybe()
	git.EXPECT().TreeHash(mock.Anything, mock.Anything).Return("tree", nil).Maybe()

	second, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.True(t, second.Skipped)
	require.Contains(t, second.Reason, "holds the same code as v0.1.10")
	require.Len(t, f.published, 1)
}

func TestAnIgnoredOnlyRangeSkipsBeforeAnyBuild(t *testing.T) {
	f := newFakeEngines(t)

	git := gitAt(t, "abc123", "v0.2.4")
	git.EXPECT().SubjectsSince(mock.Anything, mock.Anything, "v0.2.4").
		Return([]string{"docs: how to open the door", "chore: tidy"}, nil).Maybe()

	p := releasingPipeline()
	p.Versioning.Strategy = config.StrategySemantic
	p.Versioning.Semantic = config.Semantic{Patch: []string{"fix:"}, Ignore: []string{"docs:", "chore:"}}

	report, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.True(t, report.Skipped)
	require.Equal(t, `Nothing to release. 2 commits since v0.2.4, and each one is a kind that never releases. Example: "docs: how to open the door" in golden-rust.`, report.Reason)
	require.Empty(t, report.Stages)
	require.Empty(t, f.published)

	for _, call := range f.calls {
		require.NotEqual(t, "run", call.Tool, "a skipped run builds nothing")
	}
}

func TestAnUnclaimedSubjectFailsBeforeAnyBuild(t *testing.T) {
	f := newFakeEngines(t)

	git := gitAt(t, "abc123", "v0.2.4")
	git.EXPECT().SubjectsSince(mock.Anything, mock.Anything, "v0.2.4").
		Return([]string{"yolo pushed from the train", "fix: fine"}, nil).Maybe()

	p := releasingPipeline()
	p.Versioning.Strategy = config.StrategySemantic
	p.Versioning.Semantic = config.Semantic{Patch: []string{"fix:"}, Unmatched: config.UnmatchedError}

	_, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, "/work", plain)
	require.ErrorIs(t, err, reconcilecontroller.ErrUnclaimedSubject)
	require.Contains(t, err.Error(), "yolo pushed from the train")
	require.Empty(t, f.published)

	for _, call := range f.calls {
		require.NotEqual(t, "run", call.Tool, "a refused run builds nothing")
	}
}

func TestAnOlderUnclaimedSubjectScoresPatchOnceANewerCommitFollowsTheRule(t *testing.T) {
	f := newFakeEngines(t)

	git := gitAt(t, "abc123", "v0.2.4")
	git.EXPECT().SubjectsSince(mock.Anything, mock.Anything, "v0.2.4").
		Return([]string{"docs: explain", "yolo pushed from the train"}, nil).Maybe()

	p := releasingPipeline()
	p.Versioning.Strategy = config.StrategySemantic
	p.Versioning.Semantic = config.Semantic{
		Patch: []string{"fix:"}, Ignore: []string{"docs:"}, Unmatched: config.UnmatchedError,
	}

	report, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.False(t, report.Skipped, "the older commit is a patch, not nothing")
	require.Equal(t, "v0.2.5", report.Version)
	require.Len(t, f.published, 1)
}

func TestAPhasedApplyCarriesTheDecisionThroughState(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()

	phase := func(name string) reconcilecontroller.Report {
		t.Helper()

		report, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, "/work", reconcilecontroller.Options{Phase: name})
		require.NoError(t, err)

		return report
	}

	reconciled := phase(reconcilecontroller.PhaseSelfReconcile)
	require.Empty(t, reconciled.Revision.ID, "the reconcile phase resolves no revision")
	require.Equal(t, reconcilecontroller.ReconciliationConverged, reconciled.Reconciliation,
		"no drift: the word that lets the evaluate job run")
	require.False(t, reconciled.Superseded)

	evaluate := phase(reconcilecontroller.PhaseEvaluate)
	require.Equal(t, reconcilecontroller.EvaluationProceed, evaluate.Evaluation)
	require.Equal(t, "v0.1.10", evaluate.Version)
	require.Contains(t, evaluate.Actions, "Release v0.1.10 (patch).")
	require.Empty(t, evaluate.Stages)
	require.True(t, evaluate.Minted, "the run gets its identity here, before any stage runs")

	stages := phase(reconcilecontroller.PhaseStages)
	require.Len(t, stages.Stages, 2)
	require.False(t, stages.Minted, "the evaluate phase minted, before this one ran")
	require.Len(t, stages.Released, 1)
	require.Len(t, f.published, 1)
	require.Equal(t, "v0.1.10", f.published[0].Version)
}

func TestAPhaseWithoutAnEvaluationRefuses(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(context.Background(), p, "/work", reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages})
	require.ErrorIs(t, err, reconcilecontroller.ErrNoEvaluation)
}

func TestIdenticalBytesConvergeOnThePreviousRelease(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join("golden-rust", "build", "dist", "tool_linux_amd64")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "golden-rust", "build", "dist"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, rel), []byte("same bytes"), 0o600))

	digest, _, err := fsadapter.Digest(filepath.Join(root, rel))
	require.NoError(t, err)

	index, err := artifactcontroller.BuildIndex("prev", "", registrytypes.Release{Tag: "v0.1.10"},
		[]artifactcontroller.UploadDigest{{
			Upload: artifactcontroller.Upload{Path: rel, Asset: "tool_linux_amd64", Name: "tool", OS: "linux", Arch: "amd64"},
			Digest: digest, Size: 10,
		}}, nil)
	require.NoError(t, err)

	f := newFakeEngines(t)
	f.index = string(index)
	f.runOutputs["build/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge:  &citypes.ForgeResult{Artifacts: []forge.Artifact{{Name: "tool", Type: "binary", OS: "linux", Arch: "amd64", Location: rel}}},
	}

	p := releasingPipeline()

	first, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(context.Background(), p, root, plain)
	require.NoError(t, err)
	require.Equal(t, "v0.1.10", first.Version)
	require.Len(t, f.published, 1)

	git := gitAt(t, "def456", "v0.1.10")

	second, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, root, plain)
	require.NoError(t, err)
	require.False(t, second.Skipped, "the build runs; only the release converges")
	require.Len(t, second.Released, 1)
	require.False(t, second.Released[0].Published)
	require.Contains(t, second.Released[0].Reason, "byte for byte what v0.1.10 shipped")
	require.Len(t, f.published, 1, "the engine is never called for identical bytes")

	third, err := reconcile(t, f.caller(), gitAt(t, "def456", "v0.1.10"), clock()).
		Apply(context.Background(), p, root, plain)
	require.NoError(t, err)
	require.False(t, third.Skipped, "it proceeds under the recorded number and converges")
	require.Equal(t, "v0.1.10", third.Version)
	require.True(t, third.NothingNew, "the runs of this revision still count")
	require.Len(t, f.published, 1)
}
