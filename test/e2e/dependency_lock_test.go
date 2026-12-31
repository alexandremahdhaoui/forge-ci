//go:build e2e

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

package e2e_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func ignoreTheLockFile(t *testing.T, root string) {
	t.Helper()

	repo := filepath.Join(root, "demo-repo")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("/.forge/\n.envrc\n/tmp/\n/go.sum\n"), 0o600))
	mustRun(t, repo, "git", "add", ".gitignore")
	mustRun(t, repo, "git", "commit", "-m", "ignore the lock output")
}

func writeLockFile(t *testing.T, root, content, recordedDigest string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(root, "demo-repo", "go.sum"), []byte(content), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "dependency-locks.json"),
		fmt.Appendf(nil, `{"version":1,"locks":[{"path":"demo-repo/go.sum","sha256":"%s"}]}`, recordedDigest), 0o600))
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func TestAMintRecordsTheDependencyLocksBesideTheRevision(t *testing.T) {
	root, statePath := bareWorkspace(t, "true")
	config := filepath.Join(root, "forge-ci.yaml")
	lockfile := "example.com/some-module v1.2.3 h1:abcdef\n"

	writeLockFile(t, root, lockfile, digestOf(lockfile))
	ignoreTheLockFile(t, root)

	mustRun(t, root, "forge-ci", "bootstrap", "--config", config)
	mustRun(t, root, "forge-ci", "apply", "--config", config)

	revision := revisionID(t, statePath)

	raw, err := os.ReadFile(filepath.Join(statePath,
		"dependency-lock", revision, "demo-repo", "go.sum.json"))
	require.NoError(t, err, "the record must land under the revision's own id")

	var record struct {
		Revision string `json:"revision"`
		Path     string `json:"path"`
		SHA256   string `json:"sha256"`
		Lockfile string `json:"lockfile"`
	}
	require.NoError(t, json.Unmarshal(raw, &record))
	require.Equal(t, revision, record.Revision)
	require.Equal(t, "demo-repo/go.sum", record.Path)
	require.Equal(t, digestOf(lockfile), record.SHA256)
	require.Equal(t, lockfile, record.Lockfile,
		"the record carries the exact bytes the revision was proven with")
}

func TestAChangedLockfileRefusesTheRecord(t *testing.T) {
	root, _ := bareWorkspace(t, "true")
	config := filepath.Join(root, "forge-ci.yaml")

	ignoreTheLockFile(t, root)
	mustRun(t, root, "forge-ci", "bootstrap", "--config", config)
	writeLockFile(t, root, "the bytes that are actually here\n", strings.Repeat("0", 64))

	out, err := run(t, root, "forge-ci", "apply", "--config", config)
	require.Error(t, err, out)
	require.Contains(t, out, "changed since the lock resolved it")
}

func TestAWorkspaceWithoutLockFilesRecordsNoLocks(t *testing.T) {
	root, statePath := bareWorkspace(t, "true")

	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "dependency-locks.json"),
		[]byte(`{"version":1,"locks":[]}`), 0o600))

	mustRun(t, root, "forge-ci", "bootstrap", "--config", filepath.Join(root, "forge-ci.yaml"))
	mustRun(t, root, "forge-ci", "apply", "--config", filepath.Join(root, "forge-ci.yaml"))

	_, err := os.Stat(filepath.Join(statePath, "dependency-lock"))
	require.True(t, os.IsNotExist(err), "no lock file exists, so no record exists")
}
