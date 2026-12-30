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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const lockedFile = "golden-rust/Cargo.lock"

func lockingPipeline() config.Pipeline {
	p := pipeline(stage("build", substage("default", []string{"build"})))
	p.Engines[1].Spec = map[string]any{"path": "/tmp/state", "kinds": []any{"dependency-lock"}}

	return p
}

func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func aRootWithALockManifest(t *testing.T, manifest, lockfile string) string {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".forge"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".forge", "dependency-locks.json"), []byte(manifest), 0o600))

	if lockfile != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "golden-rust"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(root, lockedFile), []byte(lockfile), 0o600))
	}

	return root
}

func manifestLocking(sha string) string {
	return fmt.Sprintf(`{"version":1,"locks":[{"path":%q,"sha256":%q}]}`, lockedFile, sha)
}

func TestAPassingSubstageRecordsEveryDependencyLockTheManifestNames(t *testing.T) {
	lockfile := "some-crate 1.2.3\n"
	root := aRootWithALockManifest(t, manifestLocking(hashOf(lockfile)), lockfile)
	f := newFakeEngines(t)

	git := gitAt(t, "abc")
	git.EXPECT().WorktreeHash(mock.Anything, filepath.Join(root, "golden-rust"), "Cargo.lock").Return("", nil).Once()

	report, err := reconcile(t, f.caller(), git, clock()).Apply(context.Background(), lockingPipeline(), root, plain)
	require.NoError(t, err)

	var record map[string]string
	require.NoError(t, json.Unmarshal(
		[]byte(f.store["dependency-lock/"+report.Revision.ID+"/"+lockedFile]), &record))
	require.Equal(t, map[string]string{
		"revision": report.Revision.ID, "path": lockedFile, "sha256": hashOf(lockfile), "lockfile": lockfile,
	}, record, "the record carries the exact bytes the revision was proven with")
}

func TestALockfileThatChangedSinceTheLockIsRefusedNamingItAndBothHashes(t *testing.T) {
	root := aRootWithALockManifest(t, manifestLocking(hashOf("what the lock resolved\n")), "what the file holds now\n")
	f := newFakeEngines(t)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), lockingPipeline(), root, plain)
	require.ErrorContains(t, err, fmt.Sprintf(
		"recording dependency lock %s: the file changed since the lock resolved it (manifest says %s, the file hashes to %s)",
		lockedFile, hashOf("what the lock resolved\n"), hashOf("what the file holds now\n")))
	require.Zero(t, f.countedPut("dependency-lock"))
}

func TestAStateDeclaringTheLockKindWithNoManifestRecordsNoLock(t *testing.T) {
	f := newFakeEngines(t)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).
		Apply(context.Background(), lockingPipeline(), t.TempDir(), plain)
	require.NoError(t, err)
	require.Zero(t, f.countedPut("dependency-lock"))
}

func TestAManifestThatIsNotJSONIsReportedAsAnUnreadableLockManifest(t *testing.T) {
	root := aRootWithALockManifest(t, "not json", "")
	f := newFakeEngines(t)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), lockingPipeline(), root, plain)
	require.ErrorContains(t, err, "reading the record .forge/dependency-locks.json of forge-factory")
	require.Empty(t, f.runInputs, "nothing runs before the record can be read")
}

func TestAManifestNamingALockfileThatIsNotThereIsReportedNamingTheLockfile(t *testing.T) {
	root := aRootWithALockManifest(t, manifestLocking(hashOf("anything")), "")
	f := newFakeEngines(t)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), lockingPipeline(), root, plain)
	require.ErrorContains(t, err, "recording dependency lock "+lockedFile)
	require.Zero(t, f.countedPut("dependency-lock"))
}
