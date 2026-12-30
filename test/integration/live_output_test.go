//go:build integration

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

package integration_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

func TestTheLogHoldsEachLineOfAGreenTargetWithoutItsSecretsOverMCP(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "golden-rust")
	require.NoError(t, os.Mkdir(repo, 0o750))
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "a-secret-value")
	t.Setenv("DEPLOY_PAT", "another-secret-value")

	var log bytes.Buffer

	live := engineadapter.NewMCPCaller("test", &log)
	live.Resolve = caller().Resolve

	var out citypes.RunOutput

	err := live.Call(context.Background(),
		"forge://github.com/alexandremahdhaoui/forge-ci/cmd/ci-compute-local@v0.1.0",
		"run",
		citypes.RunInput{
			Revision: "rev-abc",
			Stage:    "test",
			Substage: "unit",
			Root:     root,
			Targets: []citypes.Target{{
				Alias: "test-all", Binary: "sh",
				Args: []string{"-c", "echo 12 tests passed; echo token $FORGE_CI_GITHUB_TOKEN >&2; echo pat $DEPLOY_PAT"},
				In:   []string{"golden-rust"},
			}},
			Repos:       []citypes.RepoCheckout{{Name: "golden-rust", Path: repo, SHA: "abc"}},
			SecretNames: []string{"DEPLOY_PAT"},
		}, &out)
	require.NoError(t, err)
	require.Equal(t, citypes.StatusPassed, out.Status, out.Output)
	require.Contains(t, log.String(), "golden-rust | 12 tests passed\n")
	require.Contains(t, log.String(), "golden-rust | token [redacted]\n")
	require.NotContains(t, log.String(), "a-secret-value")
	require.Contains(t, out.Output, "token [redacted]\n")
	require.NotContains(t, out.Output, "a-secret-value")
	require.Contains(t, log.String(), "golden-rust | pat [redacted]\n")
	require.Contains(t, out.Output, "pat [redacted]\n")
}

func TestATargetRunsToItsEndAfterTheReaderOfTheLogLeftOverMCP(t *testing.T) {
	root := t.TempDir()

	reader, log, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	defer func() { _ = log.Close() }()

	live := engineadapter.NewMCPCaller("test", log)
	live.Resolve = caller().Resolve

	var out citypes.RunOutput

	err = live.Call(context.Background(),
		"forge://github.com/alexandremahdhaoui/forge-ci/cmd/ci-compute-local@v0.1.0",
		"run",
		citypes.RunInput{
			Revision: "rev-abc",
			Stage:    "test",
			Substage: "unit",
			Root:     root,
			Targets: []citypes.Target{{
				Alias: "test-all", Binary: "sh",
				Args: []string{"-c", "echo one; sleep 1; echo two; touch finished"},
			}},
		}, &out)
	require.NoError(t, err)
	require.Equal(t, citypes.StatusPassed, out.Status, out.Output)
	require.FileExists(t, filepath.Join(root, "finished"))
}
