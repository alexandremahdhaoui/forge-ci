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

package workflowcontroller_test

import (
	"maps"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/fsadaptermock"
	"github.com/stretchr/testify/require"
)

func TestASecretThatTheListSecretsDoesNotHoldIsRefusedWithTheLinesToWrite(t *testing.T) {
	t.Parallel()

	for place, use := range map[string]map[string]any{
		`workflow "release"`: {"workflows": []any{
			map[string]any{"name": "release", "kind": "release", "secret": "DEPLOY_PAT"},
		}},
		"runner":   {"runner": map[string]any{"name": "ci-runner", "secret": "DEPLOY_PAT"}},
		"tokenEnv": {"tokenEnv": "DEPLOY_PAT"},
	} {
		t.Run(place, func(t *testing.T) {
			t.Parallel()

			spec := specMap(t)
			maps.Copy(spec, use)

			_, err := workflowcontroller.ParseSpec(spec)
			require.ErrorContains(t, err, place+` names the secret "DEPLOY_PAT", and the list secrets does not declare it`)
			require.ErrorContains(t, err, "secrets:\n  - name: DEPLOY_PAT\n    fromEnv: DEPLOY_PAT")

			spec["secrets"] = []any{map[string]any{"name": "S"}, map[string]any{"name": "DEPLOY_PAT", "fromEnv": "DEPLOY_PAT"}}
			_, err = workflowcontroller.ParseSpec(spec)
			require.NoError(t, err)
		})
	}
}

func TestTheTokenThatGitHubGivesToEachJobNeedsNoDeclaration(t *testing.T) {
	t.Parallel()

	spec := specMap(t)
	spec["tokenEnv"] = "GITHUB_TOKEN"

	_, err := workflowcontroller.ParseSpec(spec)
	require.NoError(t, err)
}

func TestTheEngineReportsEachDeclaredSecretAndTheVariableOfItsToken(t *testing.T) {
	t.Parallel()

	spec := specMap(t)
	spec["tokenEnv"] = "DEPLOY_PAT"
	spec["secrets"] = []any{
		map[string]any{"name": "S"}, map[string]any{"name": "DEPLOY_PAT", "fromEnv": "LOCAL_PAT"},
	}

	out, err := workflow(t, unusedAPI(t), fsadaptermock.NewMockFS(t), time.Now, time.Sleep).Declare(spec, "", nil, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"DEPLOY_PAT", "S", "DEPLOY_PAT", "LOCAL_PAT"}, out.SecretNames)
}
