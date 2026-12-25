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
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

type renderedJob struct {
	If          string            `json:"if"`
	Needs       []string          `json:"needs"`
	Container   any               `json:"container"`
	Permissions map[string]string `json:"permissions"`
	Steps       []struct {
		Name string            `json:"name"`
		Uses string            `json:"uses"`
		With map[string]any    `json:"with"`
		Run  string            `json:"run"`
		Env  map[string]string `json:"env"`
	} `json:"steps"`
}

func renderedJobs(t *testing.T, jobs, compression, stage string) (map[string]renderedJob, string) {
	t.Helper()

	spec := phasedSpec()
	spec.Jobs = jobs
	spec.Carry.Compression = compression
	spec.Workflows[0].Signature = workflowcontroller.SignatureSpec{Stage: stage, Secret: "SIGNING_KEY"}

	text := renderCI(t, spec)

	var workflow struct {
		Jobs map[string]renderedJob `json:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(text), &workflow))

	return workflow.Jobs, text
}

func TestOnlyTheJobThatSignsNamesTheKeyAndItStartsNoProgramOfARepository(t *testing.T) {
	t.Parallel()

	for _, jobs := range []string{workflowcontroller.JobsPerStage, workflowcontroller.JobsPerSubstage} {
		rendered, text := renderedJobs(t, jobs, "", "build")

		before, after, _ := strings.Cut(text, "\n  sign:\n")
		signature, after, _ := strings.Cut(after, "\n  publish")
		require.NotContains(t, before, "SIGNING_KEY")
		require.NotContains(t, after, "SIGNING_KEY")
		require.Equal(t, 1, strings.Count(signature, "secrets."))

		job := rendered["sign"]
		require.Nil(t, job.Container)
		require.Empty(t, job.Permissions)
		require.Len(t, job.Steps, 3)
		require.Equal(t, "needs.evaluate.outputs.outcome == 'proceed'", job.If, "a run that skips never touches the key")
		require.Contains(t, job.Steps[0].Uses, "actions/download-artifact@")
		require.Equal(t, "built-${{ github.run_id }}-"+job.Needs[1], job.Steps[0].With["pattern"], "no star, so the job takes only the archive of its own stage and run")
		require.Equal(t, "${{ needs.evaluate.outputs.revision }}", job.Steps[1].Env["REVISION"])
		require.Contains(t, job.Steps[1].Run, "openssl pkeyutl -sign")
		require.Contains(t, job.Steps[2].Uses, "actions/upload-artifact@")

		for _, program := range []string{"forge", "go ", "git "} {
			require.NotContains(t, job.Steps[1].Run, program)
		}

		for id, later := range rendered {
			if strings.HasPrefix(id, "publish") {
				require.Contains(t, later.Needs, "sign")
			}
		}
	}
}

func TestASignatureForAStageThatNothingFollowsIsRefused(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"publish", "bild"} {
		spec := phasedSpec()
		spec.Workflows[0].Signature = workflowcontroller.SignatureSpec{Stage: stage, Secret: "SIGNING_KEY"}

		_, err := workflowcontroller.RenderAll(spec)
		require.ErrorContains(t, err, `signature names the stage "`+stage+`", and the pipeline has no such stage in front of another stage`)
	}
}

type signer struct {
	t         *testing.T
	directory string
	script    string
	extension string
}

func newSigner(t *testing.T, compression, extension string) signer {
	t.Helper()

	jobs, _ := renderedJobs(t, workflowcontroller.JobsPerStage, compression, "build")

	return signer{t: t, directory: t.TempDir(), script: jobs["sign"].Steps[1].Run, extension: extension}
}

func (s signer) carries(registry string) signer { return s.carriesAs("build", registry) }

func (s signer) carriesAs(job, registry string) signer {
	s.t.Helper()

	source := s.t.TempDir()
	require.NoError(s.t, os.MkdirAll(filepath.Join(source, "registry"), 0o750))
	require.NoError(s.t, os.WriteFile(filepath.Join(source, "registry", "index.json"), []byte(registry), 0o600))

	output, err := exec.Command("tar", "-caf", filepath.Join(s.directory, "built-"+job+s.extension), "-C", source, "registry/index.json").CombinedOutput()
	require.NoError(s.t, err, string(output))

	return s
}

func (s signer) run(key string) (output, signed string, err error) {
	s.t.Helper()

	result := filepath.Join(s.t.TempDir(), "output")

	cmd := exec.Command("bash", "-e", "-c", s.script)
	cmd.Dir = s.directory
	cmd.Env = append(os.Environ(), "SIGNING_KEY="+key, "REVISION=abc", "GITHUB_OUTPUT="+result)

	text, err := cmd.CombinedOutput()
	answer, _ := os.ReadFile(result)

	return string(text), strings.TrimSpace(string(answer)), err
}

func TestTheJobSignsTheRegistrySoThatForgeOpensIt(t *testing.T) {
	t.Parallel()

	for compression, extension := range map[string]string{"": ".tar.gz", workflowcontroller.CompressionNone: ".tar"} {
		key := registrytest.NewKey(t)
		registry := `{"revision":"abc"}`
		job := newSigner(t, compression, extension).carries(registry)

		output, signed, err := job.run(key.Private)
		require.NoError(t, err, output)
		require.Equal(t, "signed=true", signed)

		carried := t.TempDir()
		text, err := exec.Command("tar", "-xf", filepath.Join(job.directory, "built-sign"+extension), "-C", carried).CombinedOutput()
		require.NoError(t, err, string(text))

		signature, err := os.ReadFile(filepath.Join(carried, "registry", "index.json.sig"))
		require.NoError(t, err)

		index, err := engineregistry.Open([]byte(registry), signature, key.PublicKeys)
		require.NoError(t, err)
		require.Equal(t, "abc", index.Revision)

		for _, file := range filesBelow(t, job.directory) {
			content, err := os.ReadFile(file)
			require.NoError(t, err)
			require.NotContains(t, string(content), "PRIVATE KEY", file)
		}
	}
}

func filesBelow(t *testing.T, directory string) []string {
	t.Helper()

	var files []string

	require.NoError(t, filepath.WalkDir(directory, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}

		return err
	}))

	return files
}

func TestTheJobRefusesAMissingAndABrokenKeyByNameAndNeverPrintsIt(t *testing.T) {
	t.Parallel()

	for key, want := range map[string]string{
		"": "The secret SIGNING_KEY is missing, so nothing can sign the registry of engines. Store the private key as the secret SIGNING_KEY of o/r.",
		"-----BEGIN PRIVATE KEY-----\nU0VDUkVU\n-----END PRIVATE KEY-----": "The secret SIGNING_KEY holds no private Ed25519 key",
	} {
		job := newSigner(t, "", ".tar.gz").carries(`{"revision":"abc"}`)

		output, signed, err := job.run(key)
		require.Error(t, err)
		require.Contains(t, output, want)
		require.NotContains(t, output, "U0VDUkVU")
		require.Empty(t, signed)
		require.NoFileExists(t, filepath.Join(job.directory, "built-sign.tar.gz"))
	}
}

func TestTheJobSignsOnlyTheRegistryOfItsOwnStageAndItsOwnRevision(t *testing.T) {
	t.Parallel()

	key := registrytest.NewKey(t).Private

	output, signed, err := newSigner(t, "", ".tar.gz").carries(`{"revision":"another"}`).run(key)
	require.Error(t, err)
	require.Contains(t, output, "The registry belongs to another revision than abc")
	require.Empty(t, signed)

	output, signed, err = newSigner(t, "", ".tar.gz").carriesAs("build-evil", `{"revision":"abc"}`).run(key)
	require.NoError(t, err, output)
	require.Equal(t, "signed=false", signed)
}

func TestTheJobPassesWhenNoRegistryWaitsForASignature(t *testing.T) {
	t.Parallel()

	output, signed, err := newSigner(t, "", ".tar.gz").run("")
	require.NoError(t, err, output)
	require.Equal(t, "signed=false", signed)
}
