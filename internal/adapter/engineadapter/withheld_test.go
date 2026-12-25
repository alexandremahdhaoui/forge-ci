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

package engineadapter

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlyTheEngineWhoseInputNamesAWithheldVariableGetsIt(t *testing.T) {
	t.Setenv("TEST_REGISTRY_KEY", "the private key")

	caller := NewMCPCaller("dev", io.Discard)
	require.NoError(t, caller.Withhold("TEST_REGISTRY_KEY"))

	_, present := os.LookupEnv("TEST_REGISTRY_KEY")
	require.False(t, present, "git and every other child of forge-ci start without the key")

	container, err := caller.environmentFor(map[string]any{"spec": map[string]any{"image": "ghcr.io/x/y"}})
	require.NoError(t, err)
	require.NotContains(t, container, "TEST_REGISTRY_KEY=the private key")

	for _, input := range []map[string]any{
		{"spec": map[string]any{"signingKeyEnv": "TEST_REGISTRY_KEY"}},
		{"resources": []any{map[string]any{"spec": map[string]any{"fromEnv": "TEST_REGISTRY_KEY"}}}},
	} {
		environment, err := caller.environmentFor(input)
		require.NoError(t, err)
		require.Contains(t, environment, "TEST_REGISTRY_KEY=the private key")
	}
}
