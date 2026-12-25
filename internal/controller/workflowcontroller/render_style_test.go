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
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
)

var listInBrackets = regexp.MustCompile(`(?m)^ *(- )?["\w-]+: *\[.+\] *$`)

func TestNoRenderedWorkflowHoldsAListInBrackets(t *testing.T) {
	t.Parallel()

	phased := phasedSpec()
	phased.Workflows[0].ReportFailure = true

	for _, spec := range []workflowcontroller.Spec{registerSpec(), phased} {
		files, err := workflowcontroller.RenderAll(spec)
		require.NoError(t, err)

		for _, f := range files {
			assert.Empty(t, listInBrackets.FindAllString(f.Content, -1), f.Name)
		}
	}
}

func TestTheCheckoutGivesTheTokenToTheHTTPSAddressesOfTheOwnerOnly(t *testing.T) {
	ci := renderCI(t, phasedSpec())

	var script []string

	for _, line := range strings.Split(runBlock(t, ci, "Check out the workspace around this repo"), "\n") {
		if strings.Contains(line, "git config --global") {
			script = append(script, strings.ReplaceAll(line, "${{ secrets.FORGE_CI_GITHUB_TOKEN }}", "TOKEN"))
		}
	}

	require.NotEmpty(t, script)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	require.NoError(t, os.Unsetenv("GIT_CONFIG_GLOBAL"))

	out, err := exec.CommandContext(t.Context(), "sh", "-ec", strings.Join(script, "\n")).CombinedOutput()
	require.NoError(t, err, string(out))

	for address, want := range map[string]string{
		"https://github.com/o/private":   "https://x-access-token:TOKEN@github.com/o/private",
		"git@github.com:o/private.git":   "https://x-access-token:TOKEN@github.com/o/private.git",
		"https://github.com/other/thing": "https://github.com/other/thing",
		"https://github.com/o-evil/x":    "https://github.com/o-evil/x",
	} {
		got, err := exec.CommandContext(t.Context(), "git", "ls-remote", "--get-url", address).Output()
		require.NoError(t, err)
		assert.Equal(t, want, strings.TrimSpace(string(got)))
	}
}
