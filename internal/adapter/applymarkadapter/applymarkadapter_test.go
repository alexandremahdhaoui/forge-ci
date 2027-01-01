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

package applymarkadapter_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/applymarkadapter"
)

func TestEveryProgramThatAnApplyStartsSeesTheMark(t *testing.T) {
	t.Setenv(applymarkadapter.Variable, "")

	wasSet, err := applymarkadapter.New().Set()
	require.NoError(t, err)
	require.False(t, wasSet)
	require.Equal(t, "1", os.Getenv("FORGE_CI_IN_APPLY"))

	wasSet, err = applymarkadapter.New().Set()
	require.NoError(t, err)
	require.True(t, wasSet)
}
