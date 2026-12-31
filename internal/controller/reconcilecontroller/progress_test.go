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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var publishCall = call{uriRelease, reconcilecontroller.ToolPublish}

func pipelineThatPublishesTwice() config.Pipeline {
	p := releasingPipeline()
	p.Stages = append(p.Stages, config.Stage{Name: "images", Promotion: "all-pass", Substages: []config.Substage{
		{Name: "publish", Engine: "gh"},
	}})

	return p
}

func inPhase(phase string) reconcilecontroller.Options {
	return reconcilecontroller.Options{Phase: phase}
}

func startedAndStopped(t *testing.T, f *fakeEngines, p config.Pipeline) (id, version string) {
	t.Helper()

	f.failOn[publishCall] = errBoom

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.ErrorIs(t, err, errBoom)
	require.ErrorContains(t, err, "forge-ci release --abandon v0.1.10")

	delete(f.failOn, publishCall)
	require.Contains(t, f.store["release/latest"], `"state": "started"`)

	for key := range f.store {
		if found, isRevision := strings.CutPrefix(key, "revision/"); isRevision {
			id = found
		}
	}

	require.NotEmpty(t, id)

	return id, "v0.1.10"
}

func withNewerCommits(git *gitadaptermock.MockGit, count int) *gitadaptermock.MockGit {
	git.EXPECT().CommitsSince(mock.Anything, "/work/golden-rust", "abc123").Return(count, nil).Maybe()

	return git
}

func TestAReleaseThatWentThroughIsFinished(t *testing.T) {
	f := newFakeEngines(t)

	report, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), pipelineThatPublishesTwice(), "/work", plain)
	require.NoError(t, err)
	require.Len(t, f.published, 2)
	require.Empty(t, report.Waiting)
	require.Contains(t, f.store["release/latest"], `"state": "finished"`)
}

func TestAReleaseStaysStartedUntilTheLastStageThatPublishesPassed(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.NotContains(t, f.store, "release/latest", "nothing is public yet")

	root := t.TempDir()

	for _, stage := range p.Stages {
		opts := inPhase(reconcilecontroller.PhaseStages)
		opts.Stage, opts.Revision = stage.Name, evaluate.Revision.ID

		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, opts)
		require.NoError(t, err)

		if stage.Name == "release" {
			require.Contains(t, f.store["release/latest"], `"state": "started"`)
		}
	}

	require.Contains(t, f.store["release/latest"], `"state": "finished"`)
}

func TestARunAfterANewCommitCompletesTheStartedReleaseFirstAndNamesTheCommitsThatWait(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, version := startedAndStopped(t, f, p)

	evaluate, err := reconcile(t, f.caller(), withNewerCommits(gitAt(t, "def456", "v0.1.9"), 3), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.Equal(t, id, evaluate.Revision.ID)
	require.Equal(t, map[string]string{"golden-rust": "abc123"}, evaluate.Revision.Repos)
	require.Equal(t, version, evaluate.Version)
	require.Contains(t, strings.Join(evaluate.Actions, "\n"), "Release v0.1.10 started at")

	for _, stage := range p.Stages {
		opts := inPhase(reconcilecontroller.PhaseStages)
		opts.Stage, opts.Revision = stage.Name, id

		report, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, t.TempDir(), opts)
		require.NoError(t, err)

		if stage.Name == "images" {
			require.Equal(t, "newer commits that wait for the next run: golden-rust 3, together 3. "+
				"A new run on GitHub releases them. On your machine run git switch - in each member, then run: forge-ci apply", report.Waiting)
		}
	}

	require.Contains(t, f.store["release/latest"], `"state": "finished"`)

	next, err := reconcile(t, f.caller(), gitAt(t, "def456", version), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.NotEqual(t, id, next.Revision.ID)
	require.Equal(t, "v0.1.11", next.Version)
}

func TestAStopAfterTheTagsIsCompletedUnderTheSameVersion(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, version := startedAndStopped(t, f, p)

	report, err := reconcile(t, f.caller(), gitAt(t, "abc123", version), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, id, report.Revision.ID)
	require.Equal(t, version, report.Version)
	require.Len(t, f.published, 2)
	require.Equal(t, version, f.published[0].Version)
	require.Contains(t, f.store["release/latest"], `"state": "finished"`)
}

func TestOneProcessWithNewerCommitsNamesTheCheckoutThatCompletesTheStartedRelease(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, _ := startedAndStopped(t, f, p)

	_, err := reconcile(t, f.caller(), withNewerCommits(gitAt(t, "def456", "v0.1.9"), 1), clock()).
		Apply(t.Context(), p, "/work", plain)
	require.ErrorIs(t, err, reconcilecontroller.ErrUnfinishedRelease)
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
	require.ErrorContains(t, err, "forge-factory checkout "+id)
	require.ErrorContains(t, err, "forge-ci release --abandon v0.1.10")
	require.Empty(t, f.published)
}

func TestAPersonTestsNewWorkWhileAReleaseIsNotFinished(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, _ := startedAndStopped(t, f, p)

	report, err := reconcile(t, f.caller(), gitAt(t, "def456", "v0.1.9"), clock()).
		Apply(t.Context(), p, t.TempDir(), reconcilecontroller.Options{Stage: "build"})
	require.NoError(t, err)
	require.NotEqual(t, id, report.Revision.ID)
}

func TestTheNumberOfAnAbandonedReleaseIsNeverUsedAgain(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, version := startedAndStopped(t, f, p)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)

	git := gitAt(t, "abc123", "v0.1.9")
	git.EXPECT().Committer(mock.Anything, "/work").Return("Ada <ada@example.com>", nil).Once()

	text, err := reconcile(t, f.caller(), git, clock()).Abandon(t.Context(), p, "/work", version)
	require.NoError(t, err)
	require.Equal(t, "Ada <ada@example.com> gave release v0.1.10 up. forge-ci never uses this number again", text)
	require.Contains(t, f.store["release/by-tag/v0.1.10"], `"by": "Ada \u003cada@example.com\u003e"`)
	require.Contains(t, f.store["release/by-tag/v0.1.10"], `"at": "2026-`)

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Abandon(t.Context(), p, "/work", version)
	require.ErrorIs(t, err, reconcilecontroller.ErrAbandonedRelease)

	stale := inPhase(reconcilecontroller.PhaseStages)
	stale.Stage, stale.Revision = "release", id

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, t.TempDir(), stale)
	require.ErrorIs(t, err, reconcilecontroller.ErrAbandonedRelease)

	for _, sha := range []string{"abc123", "def456"} {
		report, err := reconcile(t, f.caller(), gitAt(t, sha, "v0.1.9"), clock()).
			Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
		require.NoError(t, err)
		require.Equal(t, "v0.1.11", report.Version)
	}
}

func TestOnlyAReleaseThatStartedAndDidNotFinishCanBeGivenUp(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Abandon(t.Context(), p, "/work", "v0.1.10")
	require.ErrorIs(t, err, reconcilecontroller.ErrNoSuchRelease)

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.10"), clock()).Abandon(t.Context(), p, "/work", "v0.1.10")
	require.ErrorIs(t, err, reconcilecontroller.ErrFinishedRelease)

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.10"), clock()).Abandon(t.Context(), p, "/work", "v0.9.0")
	require.ErrorIs(t, err, reconcilecontroller.ErrNoSuchRelease)
}

func workspaceOfAFactory(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "factory-generated.json"),
		[]byte(`{"version":1,"members":["a-tool","golden-rust"],"files":[]}`), 0o600))

	return root
}

func TestAReleaseTagsNoMemberThatThePipelineDoesNotList(t *testing.T) {
	f := newFakeEngines(t)

	report, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), releasingPipeline(), workspaceOfAFactory(t), plain)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a-tool": "abc123", "golden-rust": "abc123"}, report.Revision.Repos)
	require.Len(t, f.published, 1)
	require.Equal(t, map[string]string{"golden-rust": "abc123"}, f.published[0].Repos)
}

func TestACommitInAnyMemberIsAnotherRevisionThatAStageRefuses(t *testing.T) {
	f := newFakeEngines(t)
	root := workspaceOfAFactory(t)

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), releasingPipeline(), root, inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, filepath.Join(root, "a-tool")).Return("def456", nil).Once()
	git.EXPECT().HeadSHA(mock.Anything, filepath.Join(root, "golden-rust")).Return("abc123", nil).Once()
	git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("", nil).Twice()

	opts := inPhase(reconcilecontroller.PhaseStages)
	opts.Stage, opts.Revision = "build", evaluate.Revision.ID

	_, err = reconcile(t, f.caller(), git, clock()).Apply(t.Context(), releasingPipeline(), root, opts)
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
	require.ErrorContains(t, err, "a-tool: the revision holds abc123, the disk holds def456")
	require.Empty(t, f.runInputs)
}

func TestAnUnfinishedGateKeepsAReleaseStarted(t *testing.T) {
	f := newFakeEngines(t)
	f.gateStatus = citypes.StatusFailed

	p := releasingPipeline()
	p.Stages[1].Substages[0].Gates = []string{"approve"}

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	require.Contains(t, f.store["release/latest"], `"state": "started"`)
}

func withoutTheTag(git *gitadaptermock.MockGit, abandoned, before string) *gitadaptermock.MockGit {
	git.EXPECT().LatestTag(mock.Anything, mock.Anything, mock.Anything, abandoned).Return(before, nil).Maybe()

	return git
}

func givenUp(t *testing.T, f *fakeEngines, p config.Pipeline, newestTag, version string) {
	t.Helper()

	git := gitAt(t, "abc123", newestTag)
	git.EXPECT().Committer(mock.Anything, "/work").Return("Ada <ada@example.com>", nil).Once()

	_, err := reconcile(t, f.caller(), git, clock()).Abandon(t.Context(), p, "/work", version)
	require.NoError(t, err)
}

func TestCommitsUnderAnAbandonedTagGoOutWithTheNextNumber(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	_, version := startedAndStopped(t, f, p)
	givenUp(t, f, p, version, version)

	p.Versioning.Strategy = config.StrategySemantic
	p.Versioning.Semantic = config.Semantic{Minor: []string{"feat:"}, Patch: []string{"fix:"}}

	git := withoutTheTag(gitAt(t, "abc123", version), version, "v0.1.9")
	git.EXPECT().SubjectsSince(mock.Anything, "/work/golden-rust", "v0.1.9").Return([]string{"fix: a door that never closes"}, nil).Once()

	report, err := reconcile(t, f.caller(), git, clock()).Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.False(t, report.Skipped, report.Reason)
	require.Equal(t, "v0.1.11", report.Version)
}

func TestARewrittenHistoryNamesTheWayOut(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	id, version := startedAndStopped(t, f, p)

	git := gitAt(t, "def456", "v0.1.9")
	git.EXPECT().CommitsSince(mock.Anything, "/work/golden-rust", "abc123").Return(0, errBoom).Once()

	report, err := reconcile(t, f.caller(), git, clock()).Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.Equal(t, id, report.Revision.ID)

	reason := strings.Join(report.Actions, "\n")
	require.Contains(t, reason, "git does not find the commit abc123 of golden-rust")
	require.Contains(t, reason, "forge-ci release --abandon "+version)
}

func TestAStageThatAdvancedWithAFailedSubstageFinishesTheRelease(t *testing.T) {
	for _, advances := range []bool{true, false} {
		f := newFakeEngines(t)
		f.runOutputs["release/announce"] = citypes.RunOutput{Status: citypes.StatusFailed}

		p := releasingPipeline()
		p.Stages[1].Substages = append(p.Stages[1].Substages, substage("announce", []string{"build"}), needing("thank", "announce"))

		if advances {
			f.promote = &citypes.PromotionOutput{Advance: true, Reason: "one of three is enough"}
		}

		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
		require.NoError(t, err)

		want := `"state": "started"`
		if advances {
			want = `"state": "finished"`
		}

		require.Contains(t, f.store["release/latest"], want)
	}
}

func TestAnAbandonedReleaseKeepsWhatIsAlreadyPublic(t *testing.T) {
	f := newFakeEngines(t)
	f.gateStatus = citypes.StatusFailed

	p := pipelineThatPublishesTwice()
	p.Stages[2].Substages[0].Gates = []string{"approve"}

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.NoError(t, err)
	givenUp(t, f, p, "v0.1.10", "v0.1.10")

	recorded := f.store["release/by-tag/v0.1.10"]
	require.Contains(t, recorded, `"by": "Ada`)
	require.Contains(t, recorded, `"url": "https://example.com/releases/v0.1.10"`)
	require.Contains(t, recorded, `"golden-rust": "abc123"`)
}

func TestAStartedReleaseWhoseRootFilesAnotherForgeFactoryWroteNamesTheFilesAndTheWayOut(t *testing.T) {
	f, root := newFakeEngines(t), t.TempDir()
	p := pipelineThatPublishesTwice()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))

	written := func(content string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "go.work"), []byte(content), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "factory-generated.json"),
			[]byte(`{"version":1,"members":["golden-rust"],"files":[{"path":"go.work","sha256":"`+hashOf(content)+`"}]}`), 0o600))
	}

	written("the text of the older forge-factory")

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(t.Context(), p, root, inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)

	stages := inPhase(reconcilecontroller.PhaseStages)
	stages.Revision = evaluate.Revision.ID

	refusedAfterAnotherText := func() error {
		written("the text of the newer forge-factory")
		defer written("the text of the older forge-factory")

		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, stages)
		require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
		require.ErrorContains(t, err, "go.work: the revision holds the digest "+hashOf("the text of the older forge-factory"))
		require.ErrorContains(t, err, "forge-factory checkout "+evaluate.Revision.ID)

		return err
	}

	require.NotContains(t, refusedAfterAnotherText().Error(), "--abandon", "nothing is public yet")

	f.failOn[publishCall] = errBoom
	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, root, stages)
	require.ErrorIs(t, err, errBoom)

	require.ErrorContains(t, refusedAfterAnotherText(), "forge-ci release --abandon v0.1.10")
}

func revisionOfAnEvaluation(t *testing.T, f *fakeEngines, p config.Pipeline, sha, newestTag string) string {
	t.Helper()

	report, err := reconcile(t, f.caller(), gitAt(t, sha, newestTag), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)
	require.Equal(t, "v0.1.10", report.Version)

	return report.Revision.ID
}

func TestANumberBelongsToOneRevisionOnly(t *testing.T) {
	for name, stopsAt := range map[string]error{
		"the newer revision released the number":             nil,
		"the newer revision is in the middle of its release": errBoom,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeEngines(t)
			p := pipelineThatPublishesTwice()

			older := revisionOfAnEvaluation(t, f, p, "abc123", "v0.1.9")
			newer := revisionOfAnEvaluation(t, f, p, "def456", "v0.1.9")

			if stopsAt != nil {
				f.failOn[publishCall] = stopsAt
			}

			_, err := reconcile(t, f.caller(), gitAt(t, "def456", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
			require.ErrorIs(t, err, stopsAt)
			delete(f.failOn, publishCall)

			before, calls := f.store["release/latest"], len(f.published)

			again := inPhase(reconcilecontroller.PhaseStages)
			again.Revision = older

			_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", again)
			require.ErrorIs(t, err, reconcilecontroller.ErrNumberIsTaken)
			require.ErrorContains(t, err, "revision "+newer+" has it, so revision "+older+" publishes nothing")
			require.NotContains(t, err.Error(), "--abandon")
			require.Equal(t, before, f.store["release/latest"])
			require.Len(t, f.published, calls)
		})
	}
}

func TestASecondReleaseWaitsUntilTheStartedReleaseIsFinished(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()

	report, err := reconcile(t, f.caller(), gitAt(t, "def456", "v0.2.0"), clock()).
		Apply(t.Context(), p, "/work", inPhase(reconcilecontroller.PhaseEvaluate))
	require.NoError(t, err)

	id, version := revisionOfAnEvaluation(t, f, p, "abc123", "v0.1.9"), "v0.1.10"
	f.failOn[publishCall] = errBoom

	_, err = reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, "/work", plain)
	require.ErrorIs(t, err, errBoom)
	delete(f.failOn, publishCall)

	before := f.store["release/latest"]

	second := inPhase(reconcilecontroller.PhaseStages)
	second.Revision = report.Revision.ID

	_, err = reconcile(t, f.caller(), gitAt(t, "def456", "v0.2.0"), clock()).Apply(t.Context(), p, "/work", second)
	require.ErrorIs(t, err, reconcilecontroller.ErrUnfinishedRelease)
	require.ErrorContains(t, err, version+" of revision "+id)
	require.ErrorContains(t, err, "forge-ci release --abandon "+version)
	require.Equal(t, before, f.store["release/latest"])
	require.Empty(t, f.published)
}

func TestNobodyGivesUpTheFinishedReleaseOfAnotherRevision(t *testing.T) {
	f := newFakeEngines(t)
	p := pipelineThatPublishesTwice()
	_, version := startedAndStopped(t, f, p)

	public := `{"revision": "another revision", "version": "` + version + `", "tag": "` + version + `"}`
	f.store["release/by-tag/"+version] = public

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123", version), clock()).Abandon(t.Context(), p, "/work", version)
	require.ErrorIs(t, err, reconcilecontroller.ErrFinishedRelease)
	require.Equal(t, public, f.store["release/by-tag/"+version])
}
