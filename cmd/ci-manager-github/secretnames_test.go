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

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheManagerReportsTheVariableOfItsToken(t *testing.T) {
	for want, spec := range map[string]Spec{"GITHUB_TOKEN": {}, "PUBLISH_PAT": {"tokenEnv": "PUBLISH_PAT"}} {
		out, err := NewHandlers().Reconcile(t.Context(), ReconcileInput{Manager: "github", Spec: spec, DryRun: true})
		require.NoError(t, err)
		require.Equal(t, []string{want}, out.SecretNames)
	}
}
