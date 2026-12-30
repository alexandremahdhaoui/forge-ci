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

package citypes_test

import (
	"encoding/base64"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/stretchr/testify/require"
)

func TestADeclaredSecretIsHiddenWhateverItsNameEndsWith(t *testing.T) {
	environment := []string{"DEPLOY_PAT=first-secret", "PATH=/usr/local/bin"}

	hidden := citypes.HideSecretsOf(environment, "DEPLOY_PAT").Replace("first-secret in /usr/local/bin")
	require.Equal(t, "[redacted] in /usr/local/bin", hidden)
	require.Equal(t, "first-secret", citypes.HideSecretsOf(environment).Replace("first-secret"))
}

func TestTheBase64FormOfAValueWithALineEndIsHidden(t *testing.T) {
	hide := citypes.HideSecretsOf([]string{"A_TOKEN=a-secret\n"})

	for _, value := range []string{"a-secret", "a-secret\n"} {
		encoded := base64.StdEncoding.EncodeToString([]byte(value))
		require.NotContains(t, hide.Replace(encoded), "YS1zZWNy")
	}
}
