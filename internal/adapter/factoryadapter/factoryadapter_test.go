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

package factoryadapter_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, root, name, content string) string {
	t.Helper()

	target := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
	require.NoError(t, os.WriteFile(target, []byte(content), 0o600))

	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func workspace(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	generated := write(t, root, "one/generated.go", "package one")
	lock := write(t, root, "one/go.sum", "the lines of the lock")
	mod := write(t, root, "two/go.mod", "module two")
	cargo := write(t, root, "Cargo.lock", "a lock of the workspace")

	write(t, root, factoryadapter.GeneratedPath, fmt.Sprintf(`{"version": 1, "files": [
		{"path": "one/generated.go", "sha256": %q},
		{"path": "one/go.mod", "versions": {"a/module": "v1.0.0"}},
		{"path": "one/go.sum"}
	]}`, generated))
	write(t, root, factoryadapter.LocksPath, fmt.Sprintf(`{"version": 1, "locks": [
		{"path": "Cargo.lock", "sha256": %q},
		{"path": "one/go.sum", "sha256": %q},
		{"path": "two/go.mod", "sha256": %q}
	]}`, cargo, lock, mod))
	write(t, root, "one/go.mod", "module one")

	return root
}

func TestOnlyAFileWithTheRecordedDigestCountsAsWrittenByTheFactory(t *testing.T) {
	t.Parallel()

	root := workspace(t)

	record, err := factoryadapter.Read(fsadapter.New(), root)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"one": {"generated.go", "go.sum"}, "two": {"go.mod"}}, record.WrittenByTheFactory)

	write(t, root, "one/go.sum", "a line of a person")
	require.NoError(t, os.Remove(filepath.Join(root, "two", "go.mod")))

	record, err = factoryadapter.Read(fsadapter.New(), root)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"one": {"generated.go"}}, record.WrittenByTheFactory)
}

func TestAWorkspaceWithoutAFactoryHasAnEmptyRecord(t *testing.T) {
	t.Parallel()

	record, err := factoryadapter.Read(fsadapter.New(), t.TempDir())
	require.NoError(t, err)
	require.Empty(t, record.WrittenByTheFactory)
}

func TestARecordThatNobodyCanReadIsAnErrorWithItsName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{factoryadapter.GeneratedPath, factoryadapter.LocksPath} {
		for _, content := range []string{"no json", `{"files": ["one/go.sum"], "locks": ["one/go.sum"]}`} {
			root := t.TempDir()
			write(t, root, name, content)

			_, err := factoryadapter.Read(fsadapter.New(), root)
			require.ErrorContains(t, err, "reading the record "+name+" of forge-factory")
		}
	}
}
