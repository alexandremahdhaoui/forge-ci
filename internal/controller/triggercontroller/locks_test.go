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
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/triggercontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestAnotherLockFileOfTheWorkspaceIsAChange(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir(".forge", 0o750))

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HeadSHA(mock.Anything, "/repo").Return("abc", nil)
	git.EXPECT().WorktreeHash(mock.Anything, "/repo").Return("", nil)

	poll := func(lockfile, previous string) (string, bool) {
		require.NoError(t, os.WriteFile("Cargo.lock", []byte(lockfile), 0o600))
		require.NoError(t, os.WriteFile(".forge/dependency-locks.json", fmt.Appendf(nil,
			`{"version":1,"locks":[{"path":"Cargo.lock","sha256":"%x"}]}`, sha256.Sum256([]byte(lockfile))), 0o600))

		out, err := triggercontroller.New(git).Poll(t.Context(), map[string]any{
			"watch": []any{"/repo"}, "previous": previous,
		})
		require.NoError(t, err)

		return out.Fingerprint, out.Changed
	}

	first, _ := poll("some-crate 1.2.3", "")
	_, changed := poll("some-crate 1.2.3", first)
	require.False(t, changed)

	_, changed = poll("some-crate 1.2.4", first)
	require.True(t, changed)
}
