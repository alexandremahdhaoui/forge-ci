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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReleaseTagsTheGivenCommitOfTheGivenDirectoryAndPublishesOnTheGivenServer(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "token-under-test")

	root, statePath := bareWorkspace(t, "true")
	repo := filepath.Join(root, "demo-repo")
	first := strings.TrimSpace(mustRun(t, repo, "git", "rev-parse", "HEAD"))
	mustRun(t, repo, "git", "commit", "--allow-empty", "-m", "second")

	github := newReleaseFake(t)

	var tokens []string

	files := http.NewServeMux()
	files.HandleFunc("GET /repos/o/demo-repo/git/trees/{commit}", func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"tree": [{"path": "forge-ci.yaml", "type": "blob", "sha": "1"}]}`))
	})
	files.HandleFunc("GET /repos/o/demo-repo/git/blobs/1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string][]byte{"content": []byte(pipelineYAML(root, statePath))})
	})
	files.Handle("/", github.server.Config.Handler)

	server := httptest.NewServer(files)
	t.Cleanup(server.Close)

	released := endingOf(t, root, "release", "--repo", "o/demo-repo", "--tag", "v1.0.0", "--sha", first,
		"--dir", "demo-repo", "--api-base-url", server.URL)
	require.Equal(t, 0, released.code, "%+v", released)
	assert.Equal(t, "v1.0.0: published "+github.server.URL+"/releases/v1.0.0\n", released.stdout)
	assert.Equal(t, map[string]string{"o/demo-repo": "v1.0.0"}, github.releases)
	assert.Equal(t, first, strings.TrimSpace(mustRun(t, repo, "git", "rev-list", "-n", "1", "v1.0.0")))
	assert.Equal(t, []string{"Bearer token-under-test", "Bearer token-under-test"}, tokens)
}

func TestADryRunPrintsAPlanAndWritesNothing(t *testing.T) {
	root, statePath := bareWorkspace(t, "true")

	for _, command := range []string{"bootstrap", "apply"} {
		planned := endingOf(t, root, command, "--dry-run")
		require.Equal(t, 0, planned.code, "%+v", planned)
		assert.True(t, strings.HasPrefix(planned.stdout, "this is a plan, nothing was written\n"), planned.stdout)
		assert.Contains(t, planned.stdout, statePath)
		assert.NoDirExists(t, statePath)
	}
}

func TestOnlyABootstrapWithForceWritesASecretAgain(t *testing.T) {
	fake, server := newGHFake(t)
	t.Setenv("GITHUB_TOKEN", "pat-under-test")
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "pat-under-test")
	t.Setenv("FORGE_CI_DISPATCH_TOKEN", "dispatch-pat-under-test")

	root, statePath := bareWorkspace(t, "true")
	require.NoError(t, os.WriteFile(filepath.Join(root, "forge-ci.yaml"), []byte(githubPipelineYAML(root, statePath, server.URL)), 0o600))

	mustRun(t, root, "forge-ci", "bootstrap")

	once := len(fake.secrets)
	require.NotZero(t, once)

	mustRun(t, root, "forge-ci", "bootstrap")
	assert.Len(t, fake.secrets, once)

	mustRun(t, root, "forge-ci", "bootstrap", "--force")
	assert.Len(t, fake.secrets, 2*once)

	assert.Contains(t, mustRun(t, root, "forge-ci", "apply", "--force"), "alone: only a bootstrap writes it")
	assert.Len(t, fake.secrets, 2*once)
}

func TestTheRootIsTheDirectoryOfTheRepositoriesAndOfARelativeState(t *testing.T) {
	root, _ := bareWorkspace(t, "true")
	require.NoError(t, os.Mkdir(filepath.Join(root, "pipeline"), 0o750))
	require.NoError(t, os.Remove(filepath.Join(root, "forge-ci.yaml")))
	require.NoError(t, os.WriteFile(filepath.Join(root, "pipeline", "forge-ci.yaml"), []byte(pipelineYAML(root, "state")), 0o600))

	for _, command := range []string{"apply", "status", "graph"} {
		without := endingOf(t, root, command, "--config", "pipeline/forge-ci.yaml")
		assert.Equal(t, 1, without.code, "%s: %+v", command, without)
		assert.Contains(t, without.stderr, filepath.Join(root, "pipeline", "demo-repo"), command)
	}

	require.NoError(t, os.RemoveAll(filepath.Join(root, "pipeline", "state")))

	for _, one := range [][]string{
		{"bootstrap", "created directory"}, {"apply", "default passed"}, {"status", "default passed"}, {"graph", ":::passed"}, {"poll", "changed: "},
	} {
		with := endingOf(t, root, one[0], "--config", "pipeline/forge-ci.yaml", "--root", ".")
		assert.Equal(t, 0, with.code, "%s: %+v", one[0], with)
		assert.Contains(t, with.stdout, one[1], one[0])
		assert.NoDirExists(t, filepath.Join(root, "pipeline", "state"), one[0])
	}
}
