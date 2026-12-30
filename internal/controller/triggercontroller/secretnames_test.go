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

package triggercontroller_test

import (
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/triggercontroller"
	"github.com/stretchr/testify/require"
)

func TestTheTriggerReportsItsSecretAndTheVariableThatHoldsIt(t *testing.T) {
	t.Parallel()

	spec := declareSpec()
	spec["notify"].(map[string]any)["fromEnv"] = "LOCAL_PAT"

	out, err := triggercontroller.New(gitadapter.New(nil)).Declare(spec)
	require.NoError(t, err)
	require.Equal(t, []string{"A_TOKEN", "LOCAL_PAT"}, out.SecretNames)
}
