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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

type ending struct {
	stdout string
	stderr string
	code   int
}

func endingOf(t *testing.T, directory string, words ...string) ending {
	t.Helper()

	var stdout, stderr strings.Builder

	command := exec.CommandContext(t.Context(), filepath.Join(binDir, "forge-ci"), words...)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"FORGE_CI_IN_APPLY=", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@example.com",
	)
	command.Stdout, command.Stderr = &stdout, &stderr

	if err := startBetweenTurnsOfThePlayedServers(command.Run); err != nil {
		var ended *exec.ExitError
		require.ErrorAs(t, err, &ended)
	}

	return ending{stdout: stdout.String(), stderr: stderr.String(), code: command.ProcessState.ExitCode()}
}

func onlyThePipelineFile(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "forge-ci.yaml"), []byte(pipelineYAML(root, filepath.Join(root, "state"))), 0o600))

	return root
}

func TestWrongWordsAreRefusedWithTheRightFormAndTheExitCodeOne(t *testing.T) {
	root := onlyThePipelineFile(t)

	const usage = "usage: forge-ci <bootstrap|apply|status|poll|graph|validate|release|verify|verify-key> [flags]"

	for name, wrong := range map[string]struct {
		words []string
		says  string
	}{
		"no command":                          {nil, usage},
		"an unknown command":                  {[]string{"build"}, `unknown subcommand "build"`},
		"an unknown flag":                     {[]string{"validate", "--colour"}, "flag provided but not defined: -colour"},
		"a flag of another command":           {[]string{"status", "--force"}, "flag provided but not defined: -force"},
		"a word without a use":                {[]string{"validate", "forge-ci.yaml"}, `validate does not know the word "forge-ci.yaml"`},
		"an unknown phase":                    {[]string{"apply", "--phase", "deploy"}, `--phase "deploy" is not one of self-reconcile, evaluate, stages`},
		"an old name of the phase evaluate":   {[]string{"apply", "--phase", "intent"}, `--phase "intent" is not one of self-reconcile, evaluate, stages`},
		"an old name of the phase reconcile":  {[]string{"apply", "--phase", "reconcile"}, `--phase "reconcile" is not one of self-reconcile, evaluate, stages`},
		"a stage in the phase evaluate":       {[]string{"apply", "--phase", "evaluate", "--stage", "build"}, "--stage works alone or with --phase stages"},
		"a substage without its stage":        {[]string{"apply", "--substage", "default"}, "--substage needs --stage"},
		"a revision without the phase stages": {[]string{"apply", "--revision", "abc"}, "--revision needs --phase stages"},
		"verify without the list of digests":  {[]string{"verify", "a.tar"}, "usage: forge-ci verify --digests FILE PATH [PATH...]"},
		"verify-key without a public key":     {[]string{"verify-key", "--secret", "KEY", "--signature", "a.sig"}, "usage: forge-ci verify-key --secret NAME --signature FILE <--registry|--public-keys FILE>"},
		"verify-key with two public keys":     {[]string{"verify-key", "--secret", "KEY", "--signature", "a.sig", "--registry", "--public-keys", "a.pem"}, "usage: forge-ci verify-key --secret NAME --signature FILE <--registry|--public-keys FILE>"},
		"abandon together with publish":       {[]string{"release", "--abandon", "v1.0.0", "--tag", "v1.0.0"}, "--abandon gives a release up, and --repo, --tag and --sha publish one"},
		"publish with a pipeline file":        {[]string{"release", "--tag", "v1.0.0", "--config", "forge-ci.yaml"}, "--config and --root need --abandon"},
	} {
		t.Run(name, func(t *testing.T) {
			ended := endingOf(t, root, wrong.words...)
			assert.Equal(t, 1, ended.code, "%+v", ended)
			assert.Contains(t, ended.stderr, "forge-ci: ")
			assert.Contains(t, ended.stderr, wrong.says)
		})
	}
}

func TestACommandWithoutItsPipelineFileNamesTheFileAndPrintsNoReport(t *testing.T) {
	for _, words := range [][]string{
		{"validate"}, {"bootstrap"}, {"apply"}, {"status"}, {"graph"}, {"poll"}, {"release", "--abandon", "v1.0.0"},
	} {
		ended := endingOf(t, t.TempDir(), append(words, "--config", "other.yaml")...)
		assert.Equal(t, 1, ended.code, "%v: %+v", words, ended)
		assert.Contains(t, ended.stderr, "forge-ci: reading other.yaml: ", words)
		assert.Empty(t, ended.stdout, words)
	}
}

func TestValidateCountsThePartsOfThePipelineAndNamesEveryMistake(t *testing.T) {
	root := onlyThePipelineFile(t)

	right := endingOf(t, root, "validate")
	require.Equal(t, 0, right.code, "%+v", right)
	assert.Equal(t, "demo: 1 repos, 4 engines, 1 stages\n  1. build (1 substages)\n", right.stdout)

	pipeline, err := os.ReadFile(filepath.Join(root, "forge-ci.yaml"))
	require.NoError(t, err)

	broken := strings.NewReplacer("state: ci-state", "state: nowhere", "alias: on-change", "alias: On_Change").Replace(string(pipeline))
	require.NoError(t, os.WriteFile(filepath.Join(root, "broken.yaml"), []byte(broken), 0o600))

	wrong := endingOf(t, root, "validate", "--config", "broken.yaml")
	assert.Equal(t, 1, wrong.code)
	assert.Empty(t, wrong.stdout)
	assert.Contains(t, wrong.stderr, `state: "nowhere" is not a declared engine`)
	assert.Contains(t, wrong.stderr, "(On_Change): alias must be lowercase kebab-case")
}

func TestTheGraphShowsTheResultOfTheNewestRevision(t *testing.T) {
	root, _ := workspace(t, "true")

	before := endingOf(t, root, "graph")
	require.Equal(t, 0, before.code, "%+v", before)
	assert.True(t, strings.HasPrefix(before.stdout, "flowchart LR\n"), before.stdout)
	assert.NotContains(t, before.stdout, ":::passed")

	mustRun(t, root, "forge-ci", "apply")

	after := endingOf(t, root, "graph")
	require.Equal(t, 0, after.code, "%+v", after)
	assert.Contains(t, after.stdout, ":::passed")
	assert.NotContains(t, after.stdout, ":::failed")
}

func TestStatusOfAFailedStageShowsItsOutputAndIsNoError(t *testing.T) {
	root, _ := workspace(t, "echo the door is open; exit 1")

	applied := endingOf(t, root, "apply")
	assert.Equal(t, 1, applied.code, "%+v", applied)
	assert.Contains(t, applied.stdout, "default failed")
	assert.NotContains(t, applied.stdout, "    | ", "stderr holds the output of the run already")
	assert.Contains(t, applied.stderr, "forge-ci: the pipeline did not advance: ")

	status := endingOf(t, root, "status")
	assert.Equal(t, 0, status.code, "%+v", status)
	assert.Contains(t, status.stdout, "default failed")
	assert.Contains(t, status.stdout, "    | ")
}

func TestVerifyRefusesAListThatAnotherKeySigned(t *testing.T) {
	root := t.TempDir()
	list := []byte("")

	require.NoError(t, os.WriteFile(filepath.Join(root, "SHA256SUMS"), list, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "SHA256SUMS.sig"), registrytest.NewEd25519Key(t).Sign(t, list), 0o600))

	ended := endingOf(t, root, "verify", "--digests", "SHA256SUMS", ".")
	assert.Equal(t, 1, ended.code)
	assert.Empty(t, ended.stdout)
	assert.Contains(t, ended.stderr, "forge-ci: verifying SHA256SUMS: bad signature")
}

func TestVerifyKeyAcceptsOnlyThePairOfThePublicKey(t *testing.T) {
	root, key := t.TempDir(), registrytest.NewEd25519Key(t)

	require.NoError(t, os.WriteFile(filepath.Join(root, "key.sig"), key.Sign(t, []byte(citypes.KeyTest)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "right.pem"), []byte(key.PublicPEM), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "wrong.pem"), []byte(registrytest.NewEd25519Key(t).PublicPEM), 0o600))

	right := endingOf(t, root, "verify-key", "--secret", "KEY", "--signature", "key.sig", "--public-keys", "right.pem")
	assert.Equal(t, 0, right.code, "%+v", right)
	assert.Equal(t, "the private key in the secret KEY belongs to its public key\n", right.stdout)

	for place, words := range map[string][]string{
		"wrong.pem": {"--public-keys", "wrong.pem"},
		"pkg/engineregistry/public-keys.pem of forge": {"--registry"},
	} {
		wrong := endingOf(t, root, append([]string{"verify-key", "--secret", "KEY", "--signature", "key.sig"}, words...)...)
		assert.Equal(t, 1, wrong.code)
		assert.Empty(t, wrong.stdout)
		assert.Contains(t, wrong.stderr, "forge-ci: wrong private key: the secret KEY holds a private key that does not belong to ")
		assert.Contains(t, wrong.stderr, place)
	}
}

func TestTheVersionStandsInTheAnswer(t *testing.T) {
	ended := endingOf(t, t.TempDir(), "--version")
	assert.Equal(t, 0, ended.code)
	assert.Contains(t, ended.stdout, "forge-ci version test\n")
}
