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
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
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

func TestUncommittedWorkIsNoMistakeWhenNothingGetsReleased(t *testing.T) {
	f := newFakeEngines(t)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, mock.Anything).Return("abc", nil).Maybe()
	git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("wt1", nil).Maybe()
	git.EXPECT().LatestTag(mock.Anything, mock.Anything, mock.Anything).Return("v0.2.4", nil).Maybe()
	git.EXPECT().SubjectsSince(mock.Anything, mock.Anything, "v0.2.4").Return([]string{}, nil).Once()

	report, err := reconcile(t, f.caller(), git, clock()).
		Apply(context.Background(), releasingPipeline(), "/work", reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)
	require.True(t, report.Skipped)
}
