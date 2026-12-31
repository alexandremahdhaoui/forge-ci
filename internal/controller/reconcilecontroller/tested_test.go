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

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestAStageRefusesAMemberThatGotACommitAfterTheEvaluation(t *testing.T) {
	f := newFakeEngines(t)

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
		Apply(context.Background(), releasingPipeline(), "/work", reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	_, err = reconcile(t, f.caller(), gitAt(t, "def456"), clock()).
		Apply(context.Background(), releasingPipeline(), t.TempDir(), reconcilecontroller.Options{
			Phase: reconcilecontroller.PhaseStages, Stage: "build", Revision: evaluate.Revision.ID,
		})
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
	require.ErrorContains(t, err, "golden-rust: the revision holds abc123, the disk holds def456")
	require.ErrorContains(t, err, "forge-factory checkout "+evaluate.Revision.ID)
	require.Empty(t, f.runInputs, "no target runs on another commit")
}

func TestAStageRefusesALockFileThatChangedAfterTheEvaluation(t *testing.T) {
	f := newFakeEngines(t)
	p := lockingPipeline()
	root := aRootWithALockManifest(t, manifestLocking(hashOf("some-crate 1.2.3\n")), "some-crate 1.2.3\n")

	git := gitAt(t, "abc")
	git.EXPECT().WorktreeHash(mock.Anything, filepath.Join(root, "golden-rust"), "Cargo.lock").Return("", nil).Maybe()

	evaluate, err := reconcile(t, f.caller(), git, clock()).
		Apply(context.Background(), p, root, reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)
	require.Contains(t, f.store["dependency-lock/"+evaluate.Revision.ID+"/"+lockedFile], "some-crate 1.2.3",
		"evaluate keeps the lock file for the jobs after it")

	require.NoError(t, os.WriteFile(filepath.Join(root, lockedFile), []byte("some-crate 1.2.4\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "dependency-locks.json"),
		[]byte(manifestLocking(hashOf("some-crate 1.2.4\n"))), 0o600))

	_, err = reconcile(t, f.caller(), git, clock()).Apply(context.Background(), p, root, reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Stage: p.Stages[0].Name, Revision: evaluate.Revision.ID,
	})
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
	require.ErrorContains(t, err, lockedFile)
	require.Empty(t, f.runInputs)
}

func TestARunThatChangesALockFileDoesNotPass(t *testing.T) {
	f := newFakeEngines(t)
	root := aRootWithALockManifest(t, manifestLocking(hashOf("some-crate 1.2.3\n")), "some-crate 1.2.3\n")

	git := gitAt(t, "abc")
	git.EXPECT().WorktreeHash(mock.Anything, filepath.Join(root, "golden-rust"), "Cargo.lock").Return("", nil).Maybe()

	f.onRun = func() {
		require.NoError(t, os.WriteFile(filepath.Join(root, lockedFile), []byte("some-crate 1.2.4\n"), 0o600))
	}

	report, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), lockingPipeline(), root, plain)
	require.NoError(t, err)
	require.False(t, report.Advanced())
	require.Contains(t, f.store["run/"+report.Revision.ID+"/build/default"], lockedFile+" changed from "+hashOf("some-crate 1.2.3\n"))
}

func TestARevisionThatWasReleasedInPartGetsFinishedUnderItsOwnIDWhenALockFileChanged(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()

	apply := func(lockfile, lastTag, phase string) (reconcilecontroller.Report, error) {
		root := aRootWithALockManifest(t, manifestLocking(hashOf(lockfile)), lockfile)
		git := gitAt(t, "abc", lastTag)
		git.EXPECT().WorktreeHash(mock.Anything, filepath.Join(root, "golden-rust"), "Cargo.lock").Return("", nil).Maybe()

		return reconcile(t, f.caller(), git, clock()).
			Apply(context.Background(), p, root, reconcilecontroller.Options{Phase: phase})
	}

	first, err := apply("some-crate 1.2.3\n", "v0.1.9", reconcilecontroller.PhaseEvaluate)
	require.NoError(t, err)
	require.NotEmpty(t, first.Version)

	f.failOn[publishCall] = errBoom
	_, err = apply("some-crate 1.2.3\n", "v0.1.9", reconcilecontroller.PhaseAll)
	require.ErrorIs(t, err, errBoom)
	delete(f.failOn, publishCall)

	second, err := apply("some-crate 1.2.4\n", first.Version, reconcilecontroller.PhaseEvaluate)
	require.NoError(t, err)
	require.False(t, second.Skipped, second.Reason)
	require.Equal(t, first.Revision.ID, second.Revision.ID)
	require.Equal(t, first.Version, second.Version)

	_, err = apply("some-crate 1.2.4\n", first.Version, reconcilecontroller.PhaseAll)
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace, "one process cannot finish the revision with other lock files")
	require.ErrorContains(t, err, "forge-factory checkout "+first.Revision.ID)
}
