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
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func gitWithUncommittedWork(t *testing.T) *gitadaptermock.MockGit {
	t.Helper()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, mock.Anything).Return("abc", nil).Maybe()
	git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("wt1", nil).Maybe()
	git.EXPECT().LatestTag(mock.Anything, mock.Anything, mock.Anything).Return("", nil).Maybe()
	git.EXPECT().TreeHash(mock.Anything, mock.Anything).Return("tree", nil).Maybe()
	git.EXPECT().ChangedFiles(mock.Anything, "/work/golden-rust").Return([]string{"go.mod", "go.sum"}, nil).Maybe()

	return git
}

func TestAPipelineThatReleasesRefusesUncommittedWorkAtItsStart(t *testing.T) {
	for name, opts := range map[string]reconcilecontroller.Options{
		"the evaluate phase": {Phase: reconcilecontroller.PhaseEvaluate},
		"a complete run":     {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeEngines(t)

			_, err := reconcile(t, f.caller(), gitWithUncommittedWork(t), clock()).
				Apply(context.Background(), releasingPipeline(), "/work", opts)
			require.ErrorIs(t, err, reconcilecontroller.ErrUncommittedWork)
			require.ErrorContains(t, err, `stage "release" publishes`)
			require.ErrorContains(t, err, "golden-rust: go.mod, go.sum")
			require.ErrorContains(t, err, "forge-ci apply --stage build")
			require.Empty(t, f.runInputs, "the run stops before its first stage")
			require.Zero(t, f.countedPut("revision"))
		})
	}
}

func TestAPersonCanTestUncommittedWorkInAStageThatPublishesNothing(t *testing.T) {
	f := newFakeEngines(t)

	report, err := reconcile(t, f.caller(), gitWithUncommittedWork(t), clock()).
		Apply(context.Background(), releasingPipeline(), t.TempDir(), reconcilecontroller.Options{Stage: "build"})
	require.NoError(t, err)
	require.Equal(t, []string{"golden-rust"}, report.Revision.Dirty)
	require.Len(t, f.runInputs, 1)
	require.Empty(t, f.published)
}

func TestAReleaseNamesAFileOfUnknownOriginAlsoWhenGitIgnoresItOrItStandsAtTheRoot(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "golden-rust"), 0o750))

	for name, content := range map[string]string{
		".forge/dependency-locks.json": `{"version":1,"locks":[{"path":"Cargo.lock"},{"path":"golden-rust/go.mod"},{"path":"another-member/go.mod"}]}`,
		"Cargo.lock":                   "a version of a person\n",
		"golden-rust/go.mod":           "module ignored\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(content), 0o600))
	}

	git := gitAt(t, "abc")
	git.EXPECT().ChangedFiles(mock.Anything, filepath.Join(root, "golden-rust")).Return([]string{}, nil).Once()

	f := newFakeEngines(t)

	_, err := reconcile(t, f.caller(), git, clock()).
		Apply(context.Background(), releasingPipeline(), root, reconcilecontroller.Options{})
	require.ErrorIs(t, err, reconcilecontroller.ErrUncommittedWork)
	require.ErrorContains(t, err, "\n  Cargo.lock at the root of the workspace\n  golden-rust: go.mod\n")
	require.Empty(t, f.runInputs)
}

func TestAnotherContentOfAFileAtTheRootIsAnotherRevision(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "dependency-locks.json"),
		[]byte(`{"version":1,"locks":[{"path":"Cargo.lock"}]}`), 0o600))

	ids := map[string]bool{}

	for _, content := range []string{"one\n", "two\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "Cargo.lock"), []byte(content), 0o600))

		report, err := reconcile(t, newFakeEngines(t).caller(), gitAt(t, "abc"), clock()).
			Apply(context.Background(), releasingPipeline(), root, reconcilecontroller.Options{Stage: "build"})
		require.NoError(t, err)
		require.Equal(t, []string{"Cargo.lock"}, report.Revision.Dirty)

		ids[report.Revision.ID] = true
	}

	require.Len(t, ids, 2)
}

func TestUncommittedWorkIsNoMistakeWhenNothingGetsReleased(t *testing.T) {
	f := newFakeEngines(t)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, mock.Anything).Return("abc", nil).Maybe()
	git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("wt1", nil).Maybe()
	git.EXPECT().LatestTag(mock.Anything, mock.Anything, mock.Anything).Return("v0.2.4", nil).Maybe()
	git.EXPECT().SubjectsSince(mock.Anything, mock.Anything, "v0.2.4").Return([]string{}, nil).Once()

	p := releasingPipeline()
	p.Versioning.Strategy = config.StrategySemantic

	report, err := reconcile(t, f.caller(), git, clock()).
		Apply(context.Background(), p, "/work", reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)
	require.True(t, report.Skipped)
}
