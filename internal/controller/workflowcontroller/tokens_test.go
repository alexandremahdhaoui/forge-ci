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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

type jobWithRights struct {
	Permissions map[string]string `json:"permissions"`

	text string
}

func pipelineWithTokens() workflowcontroller.Spec {
	spec := phasedSpec()
	spec.Stages = []citypes.DeclaredStage{
		{Name: "test", Substages: []citypes.DeclaredSubstage{{Name: "unit"}}},
		{Name: "build", Substages: []citypes.DeclaredSubstage{{Name: "programs"}}},
		{Name: "index", Publishes: true, Substages: []citypes.DeclaredSubstage{{Name: "registry", Uses: []string{"build/programs"}}}},
		{Name: "release", Publishes: true, Substages: []citypes.DeclaredSubstage{{Name: "github", Uses: []string{"build/programs", "index/registry"}}}},
	}
	spec.Repos = []citypes.DeclaredRepo{{Name: "tool"}}
	spec.Workspace.ToolchainScript = "go install ./cmd/..."

	caches := append(workflowcontroller.DefaultCaches(), workflowcontroller.CacheSpec{
		Name: "toolchain", Paths: []string{"~/go/bin"}, Key: workflowcontroller.CacheKeyRepos,
	})
	spec.Caches = &caches

	spec.Workflows[0].Token = true
	spec.Workflows[0].Packages = true
	spec.Workflows[0].ReportFailure = true
	spec.Workflows[0].Signature = workflowcontroller.SignatureSpec{Stage: "index", Secret: "SIGNING_KEY"}

	return spec
}

func jobsOf(t *testing.T, spec workflowcontroller.Spec) map[string]jobWithRights {
	t.Helper()

	text := renderCI(t, spec)

	var workflow struct {
		Permissions map[string]string        `json:"permissions"`
		Jobs        map[string]jobWithRights `json:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(text), &workflow))
	require.NotNil(t, workflow.Permissions)
	require.Empty(t, workflow.Permissions, "a job that names no right gets none")

	_, body, _ := strings.Cut(text, "\njobs:")

	for id, one := range workflow.Jobs {
		_, after, found := strings.Cut(body, "\n  "+id+":\n")
		require.True(t, found, id)

		for other := range workflow.Jobs {
			after, _, _ = strings.Cut(after, "\n  "+other+":\n")
		}

		one.text = after
		workflow.Jobs[id] = one
	}

	return workflow.Jobs
}

func TestOnlyTheFixedJobsAndAStageThatPublishesHoldATokenOrARight(t *testing.T) {
	t.Parallel()

	publishes := map[string]string{"contents": "write", "packages": "write"}

	for granularity, stages := range map[string][]string{
		workflowcontroller.JobsPerStage:    {"test", "build", "index", "release"},
		workflowcontroller.JobsPerSubstage: {"test-unit", "build-programs", "index-registry", "release-github"},
	} {
		spec := pipelineWithTokens()
		spec.Jobs = granularity
		jobs := jobsOf(t, spec)

		rights := map[string]map[string]string{
			"self-reconcile": {"contents": "write"}, "evaluate": {"contents": "write"},
			stages[0]: {}, stages[1]: {}, stages[2]: publishes, "sign": {}, stages[3]: publishes,
			"report": {"issues": "write"},
		}
		require.Len(t, jobs, len(rights))

		for name, want := range rights {
			require.NotNil(t, jobs[name].Permissions, name)
			require.Equal(t, want, jobs[name].Permissions, name)
		}

		for _, name := range stages[:2] {
			for _, forbidden := range []string{"secrets.", "github.token", "x-access-token", "TOKEN"} {
				require.NotContains(t, jobs[name].text, forbidden, name)
			}
		}

		for _, name := range append([]string{"self-reconcile", "evaluate"}, stages[2:]...) {
			require.Contains(t, jobs[name].text, "FORGE_CI_GITHUB_TOKEN: ${{ secrets.FORGE_CI_GITHUB_TOKEN }}", name)
		}
	}
}

func TestAJobWithATokenAndAJobWhoseFilesReachTheReleaseNeverTouchACache(t *testing.T) {
	t.Parallel()

	jobs := jobsOf(t, pipelineWithTokens())
	require.Contains(t, jobs["test"].text, "actions/cache/restore@")
	require.Contains(t, jobs["test"].text, "actions/cache/save@")

	for name, one := range jobs {
		if name != "test" {
			require.NotContains(t, one.text, "actions/cache", name)
		}
	}

	spec := pipelineWithTokens()
	spec.Stages[1].Substages[0].Uses = []string{"test/unit"}

	for name, one := range jobsOf(t, spec) {
		require.NotContains(t, one.text, "actions/cache", "%s: the files of test reach the release through build", name)
	}
}

func TestAWorkflowWithAWholeJobTouchesNoCacheBecauseItHoldsAToken(t *testing.T) {
	t.Parallel()

	files, err := workflowcontroller.RenderAll(registerSpec())
	require.NoError(t, err)

	for _, file := range files {
		require.NotContains(t, file.Content, "actions/cache", file.Name)
	}
}

func TestAStageReadsOnlyTheFilesItNamesAndTheRecordsOfAllStagesBeforeIt(t *testing.T) {
	t.Parallel()

	jobs := jobsOf(t, pipelineWithTokens())

	for name, want := range map[string]struct{ files, records []string }{
		"test":    {},
		"build":   {records: []string{"test"}},
		"index":   {files: []string{"build"}, records: []string{"test", "build"}},
		"release": {files: []string{"build", "index", "sign"}, records: []string{"test", "build", "index"}},
	} {
		text := jobs[name].text
		require.Equal(t, len(want.files), strings.Count(text, "pattern: built-"), name)
		require.Equal(t, len(want.records)+1, strings.Count(text, "name: record-"), name)

		for _, file := range want.files {
			require.Contains(t, text, "pattern: built-${{ github.run_id }}-"+file+"\n", name)
		}

		for _, record := range want.records {
			require.Contains(t, text, "name: record-${{ github.run_id }}-"+record+
				"\n          path: .forge-ci/records/${{ needs.evaluate.outputs.revision }}/"+record+"\n", name)
		}
	}
}

func TestAPushOfTheCheckoutNeedsAWholeJob(t *testing.T) {
	t.Parallel()

	spec := pipelineWithTokens()
	spec.Workflows[0].Push = true

	_, err := workflowcontroller.RenderAll(spec)
	require.ErrorContains(t, err, `workflow "ci": push needs jobs: whole`)
}

func shellIn(t *testing.T) func(directory, script string) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_COUNT", "0")

	return func(directory, script string) string {
		t.Helper()

		command := exec.Command("sh", "-ec", script)
		command.Dir = directory
		output, err := command.CombinedOutput()
		require.NoError(t, err, string(output))

		return strings.TrimSpace(string(output))
	}
}

func TestAJobWithoutATokenClonesThePrivateMembersFromTheFilesOfTheJobEvaluate(t *testing.T) {
	text, run := renderCI(t, pipelineWithTokens()), shellIn(t)
	evaluate, test := t.TempDir(), t.TempDir()

	run(evaluate, `
for member in tool tool-extra; do
  git init -q -b main $member
  git -C $member -c user.name=a -c user.email=a@example.org commit -q --allow-empty -m "$member"
  git -C $member tag v1.0.0
  git -C $member remote add origin git@github.com:o/$member.git
done
git config --global url."https://x-access-token:HIDDEN@github.com/".insteadOf "git@github.com:"
mkdir no-repository
`)
	run(evaluate, runBlock(t, text, "Pack the private members for the jobs without a token"))
	run(evaluate, `rm "$GIT_CONFIG_GLOBAL"`)

	archive, err := os.ReadFile(filepath.Join(evaluate, ".forge-ci", "members.tar"))
	require.NoError(t, err)
	require.NotContains(t, string(archive), "HIDDEN")
	require.NoError(t, os.MkdirAll(filepath.Join(test, ".forge-ci"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(test, ".forge-ci", "members.tar"), archive, 0o600))

	run(test, runBlock(t, text, "Read every member without a token"))
	run(test, "git clone -q git@github.com:o/tool.git && git clone -q https://github.com/o/tool-extra")

	require.Equal(t, "tool\nv1.0.0", run(filepath.Join(test, "tool"), "git log --format=%s && git tag"))
	require.Equal(t, "tool-extra", run(filepath.Join(test, "tool-extra"), "git log --format=%s"))
	require.Equal(t, "git@github.com:o/tool.git", run(filepath.Join(test, "tool"), "git config --get remote.origin.url"))
	require.Equal(t, "https://github.com/other/public.git", run(test, "git ls-remote --get-url git@github.com:other/public.git"))
}

func TestAJobWithoutATokenReadsAPublicWorkspaceFromGitHub(t *testing.T) {
	run := shellIn(t)

	require.Equal(t, "https://github.com/o/tool.git",
		run(t.TempDir(), runBlock(t, renderCI(t, pipelineWithTokens()), "Read every member without a token")+"\ngit ls-remote --get-url git@github.com:o/tool.git"))
}
