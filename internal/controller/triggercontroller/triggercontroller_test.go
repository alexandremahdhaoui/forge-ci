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

package triggercontroller_test

import (
	"context"
	"errors"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/triggercontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

func TestFirstLookAlwaysCountsAsChanged(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Once()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Once()

	out, err := triggercontroller.New(git).Poll(context.Background(), map[string]any{
		"watch": []any{"/repo"},
	})
	require.NoError(t, err)
	require.True(t, out.Changed)
	require.Equal(t, "first look at the watched repos", out.Reason)
	require.NotEmpty(t, out.Fingerprint)
}

func TestTheSameStateIsNotAChange(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Twice()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Twice()

	c := triggercontroller.New(git)

	first, err := c.Poll(context.Background(), map[string]any{"watch": []any{"/repo"}})
	require.NoError(t, err)

	second, err := c.Poll(context.Background(), map[string]any{
		"watch": []any{"/repo"}, "previous": first.Fingerprint,
	})
	require.NoError(t, err)
	require.False(t, second.Changed)
	require.Equal(t, first.Fingerprint, second.Fingerprint)
}

func TestANewCommitIsAChange(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Once()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Once()

	c := triggercontroller.New(git)

	first, err := c.Poll(context.Background(), map[string]any{"watch": []any{"/repo"}})
	require.NoError(t, err)

	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("def", nil).Once()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Once()

	second, err := c.Poll(context.Background(), map[string]any{
		"watch": []any{"/repo"}, "previous": first.Fingerprint,
	})
	require.NoError(t, err)
	require.True(t, second.Changed)
	require.Equal(t, "the watched repos moved", second.Reason)
}

func TestAnUncommittedEditIsAChange(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Twice()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Once()

	c := triggercontroller.New(git)

	first, err := c.Poll(context.Background(), map[string]any{"watch": []any{"/repo"}})
	require.NoError(t, err)

	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("wt1", nil).Once()

	second, err := c.Poll(context.Background(), map[string]any{
		"watch": []any{"/repo"}, "previous": first.Fingerprint,
	})
	require.NoError(t, err)
	require.True(t, second.Changed)
}

func TestTheFingerprintIsOrderIndependent(t *testing.T) {
	build := func(order []any) string {
		git := gitadaptermock.NewMockGit(t)
		git.EXPECT().HeadSHA(mock.Anything, mock.Anything).Return("abc", nil).Times(2)
		git.EXPECT().WorktreeHash(mock.Anything, mock.Anything).Return("", nil).Times(2)

		out, err := triggercontroller.New(git).Poll(context.Background(), map[string]any{"watch": order})
		require.NoError(t, err)

		return out.Fingerprint
	}

	require.Equal(t, build([]any{"/a", "/b"}), build([]any{"/b", "/a"}))
}

func TestWatchIsRequired(t *testing.T) {
	c := triggercontroller.New(gitadaptermock.NewMockGit(t))

	for _, spec := range []map[string]any{
		{},
		{"watch": []any{}},
		{"watch": []any{"  "}},
		{"watch": "not-a-list"},
	} {
		_, err := c.Poll(context.Background(), spec)
		require.ErrorIs(t, err, triggercontroller.ErrWatch)
	}
}

func TestATypedStringSliceIsAccepted(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Once()
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil).Once()

	out, err := triggercontroller.New(git).Poll(context.Background(), map[string]any{
		"watch": []string{"/repo"},
	})
	require.NoError(t, err)
	require.True(t, out.Changed)
}

func TestGitFailuresNameTheDirectory(t *testing.T) {
	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("", errBoom).Once()

	_, err := triggercontroller.New(git).Poll(context.Background(), map[string]any{"watch": []any{"/repo"}})
	require.ErrorIs(t, err, errBoom)
	require.Contains(t, err.Error(), "watching /repo")

	git2 := gitadaptermock.NewMockGit(t)
	git2.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil).Once()
	git2.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", errBoom).Once()

	_, err = triggercontroller.New(git2).Poll(context.Background(), map[string]any{"watch": []any{"/repo"}})
	require.ErrorIs(t, err, errBoom)
}

func TestTriggerDeclaresNoResources(t *testing.T) {
	out, err := triggercontroller.New(nil).Declare(nil)
	require.NoError(t, err)
	require.Empty(t, out.Resources)
}
