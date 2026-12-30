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
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAStageHidesTheSecretOfAnEngineThatItDoesNotUse(t *testing.T) {
	root, statePath := bareWorkspace(t, "true")
	config := filepath.Join(root, "forge-ci.yaml")

	pipeline := strings.Replace(pipelineYAML(root, statePath), "  - alias: all-pass\n", `  - alias: publish
    type: artifact
    engine: "forge://github.com/alexandremahdhaoui/forge-ci/cmd/ci-artifact-release"
    manager: local
    spec:
      tokenEnv: DEPLOY_PAT
  - alias: all-pass
`, 1)
	pipeline = strings.Replace(pipeline, `    binary: forge
    args: [test-all]
`, `    binary: sh
    args: ["-c", "echo first $DEPLOY_PAT last"]
`, 1)
	require.NoError(t, os.WriteFile(config, []byte(pipeline), 0o600))
	t.Setenv("DEPLOY_PAT", "a-value-that-nobody-may-see")

	apply := func(phase ...string) (string, error) {
		return run(t, root, "forge-ci", append([]string{"apply", "--config", config, "--root", "."}, phase...)...)
	}

	out, err := apply("--phase", "self-reconcile")
	require.NoError(t, err, out)
	out, err = apply("--phase", "evaluate")
	require.NoError(t, err, out)
	out, err = apply("--phase", "stages", "--stage", "build")
	require.NoError(t, err, out)

	require.Contains(t, out, "first ")
	require.NotContains(t, out, "a-value-that-nobody-may-see")

	records := 0

	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		content, err := os.ReadFile(path)
		require.NotContains(t, string(content), "a-value-that-nobody-may-see", path)

		if strings.HasSuffix(path, ".json") && strings.Contains(string(content), "first ") {
			records++
		}

		return err
	}))
	require.Equal(t, 1, records, "the record of the run holds the output")
}
