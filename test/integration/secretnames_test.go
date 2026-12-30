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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

func TestEachEngineWithTheKeyTokenEnvReportsItsVariableOverMCP(t *testing.T) {
	specs, err := filepath.Glob(filepath.Join(repoRoot(), "cmd", "*", "spec.yaml"))
	require.NoError(t, err)

	tested := 0

	for _, path := range specs {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)

		var engine struct {
			Name string `json:"name"`
			Port string `json:"port"`
			Spec []struct {
				Key string `json:"key"`
			} `json:"spec"`
		}
		require.NoError(t, yaml.Unmarshal(raw, &engine))

		for _, declared := range engine.Spec {
			if declared.Key != "tokenEnv" {
				continue
			}

			tested++

			t.Run(engine.Name, func(t *testing.T) {
				spec := map[string]any{
					"repo": "o/r", "tokenEnv": "DEPLOY_PAT", "secrets": []any{map[string]any{"name": "DEPLOY_PAT"}},
				}
				tool, input := "declare", any(citypes.DeclareInput{Spec: spec})

				if engine.Port == "manager" {
					tool, input = "reconcile", citypes.ReconcileInput{Manager: "m", Spec: spec, DryRun: true}
				}

				var answer struct {
					SecretNames []string `json:"secretNames"`
				}
				require.NoError(t, caller().Call(t.Context(),
					"forge://github.com/alexandremahdhaoui/forge-ci/cmd/"+engine.Name+"@v0.1.0", tool, input, &answer))
				require.Contains(t, answer.SecretNames, "DEPLOY_PAT")
			})
		}
	}

	require.NotZero(t, tested)
}
