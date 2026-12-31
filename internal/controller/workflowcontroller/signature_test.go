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
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

type renderedStep struct {
	Name string            `json:"name"`
	Uses string            `json:"uses"`
	With map[string]any    `json:"with"`
	Run  string            `json:"run"`
	Env  map[string]string `json:"env"`
}

type renderedJob struct {
	Permissions map[string]string `json:"permissions"`
	Env         map[string]string `json:"env"`
	Steps       []renderedStep    `json:"steps"`
}

func (j renderedJob) step(t *testing.T, name string) (int, renderedStep) {
	t.Helper()

	for i, step := range j.Steps {
		if step.Name == name {
			return i, step
		}
	}

	require.Failf(t, "missing step", "%s", name)

	return 0, renderedStep{}
}

func signedSpec() workflowcontroller.Spec {
	spec := phasedSpec()
	spec.Carry.Compression = workflowcontroller.CompressionNone
	spec.Workflows[0].Signature = workflowcontroller.SignatureSpec{Stage: "build", RegistrySigningKeySecret: "SIGNING_KEY"}

	return spec
}

func renderedJobs(t *testing.T, spec workflowcontroller.Spec) map[string]renderedJob {
	t.Helper()

	var workflow struct {
		Jobs map[string]renderedJob `json:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(renderCI(t, spec)), &workflow))

	return workflow.Jobs
}

func TestOnlyTheSigningStepOfTheBuildJobGetsTheKeyAndItRunsOnlyOpenssl(t *testing.T) {
	t.Parallel()

	text := renderCI(t, signedSpec())
	require.Equal(t, 1, strings.Count(text, "secrets.SIGNING_KEY"))
	require.NotContains(t, text, "\n  sign:\n")

	job := renderedJobs(t, signedSpec())["build"]
	require.Empty(t, job.Permissions)
	require.Empty(t, job.Env)

	at, step := job.step(t, "Sign what this job built")
	require.Equal(t, "${{ secrets.SIGNING_KEY }}", step.Env["SIGNING_KEY"])
	require.Regexp(t, `^docker://alpine/openssl:[0-9.]+@sha256:[0-9a-f]{64}$`, step.Uses)
	require.Equal(t, map[string]any{"entrypoint": "/bin/sh", "args": `-c "eval \"$SCRIPT\""`}, step.With)

	for _, variable := range []string{"LD_PRELOAD", "LD_LIBRARY_PATH"} {
		value, given := step.Env[variable]
		require.True(t, given, "the build cannot set %s for the signing step", variable)
		require.Empty(t, value)
	}

	build, _ := job.step(t, "Run stage build")
	stop, _ := job.step(t, "Stop all processes of the build")
	pack, _ := job.step(t, "Pack what this job built")
	upload, _ := job.step(t, "Keep what this job built for the jobs after it")
	require.IsIncreasing(t, []int{build, stop, pack, at, upload})
}

func TestTheBuildRunsWithoutRootRights(t *testing.T) {
	t.Parallel()

	job := renderedJobs(t, signedSpec())["build"]
	prepare, _ := job.step(t, "Prepare an unprivileged user for the build")
	build, step := job.step(t, "Run stage build")
	require.Less(t, prepare, build)

	for _, name := range []string{"Run stage build", "Pack what this job built"} {
		_, step = job.step(t, name)
		require.True(t, strings.HasPrefix(step.Run, "setpriv --reuid=65534 --regid=65534 --clear-groups --no-new-privs "), step.Run)
	}
}

func packStepOfTheBuild(t *testing.T) renderedStep {
	t.Helper()

	_, step := renderedJobs(t, signedSpec())["build"].step(t, "Pack what this job built")
	require.Equal(t, 1, strings.Count(step.Run, "rm "))
	require.Contains(t, step.Run, " rm -rf "+homeOfTheBuild+"/.cache\n")
	require.NotContains(t, step.Run, "$HOME")

	return step
}

func TestTheCachesOfTheBuildAreGoneBeforeTheArchiveNeedsTheirDiskSpace(t *testing.T) {
	t.Parallel()

	job := buildJob{t: t, directory: t.TempDir()}
	job.writes(".forge-ci/pack-mark", "")
	job.writes(".forge-ci/artifacts/program", "x")
	job.writes("home/.cache/modules/package/file.go", "x")
	job.writes("home/.cache/closed/file", "x")
	job.writes("home/go/bin/forge-ci", "x")
	require.NoError(t, os.Chmod(filepath.Join(job.directory, "home/.cache/modules/package"), 0o500))
	require.NoError(t, os.Chmod(filepath.Join(job.directory, "home/.cache/closed"), 0o000))

	step := packStepOfTheBuild(t)
	require.Less(t, strings.Index(step.Run, " rm -rf "), strings.Index(step.Run, "\ntar -cf "))

	job.runs(step)
	require.NoDirExists(t, filepath.Join(job.directory, "home/.cache"))
	require.FileExists(t, filepath.Join(job.directory, "home/go/bin/forge-ci"))
	require.FileExists(t, filepath.Join(job.directory, ".forge-ci/carried/built-build.tar"))
}

func TestALinkOfTheBuildNeverLetsThePackStepDeleteAnotherDirectory(t *testing.T) {
	t.Parallel()

	for link, target := range map[string]string{"home": "other", "home/.cache": "../other/.cache"} {
		job := buildJob{t: t, directory: t.TempDir()}
		job.writes("other/.cache/file", "x")
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(job.directory, link)), 0o750))
		require.NoError(t, os.Symlink(target, filepath.Join(job.directory, link)))

		output, err := job.tries(packStepOfTheBuild(t))
		require.Error(t, err)
		require.Contains(t, output, "Packing failed: the cache of the build is outside of")
		require.FileExists(t, filepath.Join(job.directory, "other/.cache/file"))
		require.NoFileExists(t, filepath.Join(job.directory, ".forge-ci/carried/built-build.tar"))
	}
}

func TestALaterJobVerifiesTheSignatureBeforeItUnpacksAFile(t *testing.T) {
	t.Parallel()

	job := renderedJobs(t, signedSpec())["publish"]
	verify, step := job.step(t, "Verify the signature of build")
	unpack, _ := job.step(t, "Unpack it")
	publish, _ := job.step(t, "Run stage publish")
	require.IsIncreasing(t, []int{verify, unpack, publish})
	require.Equal(t, "forge-ci verify --digests .forge-ci/signed/build/SHA256SUMS .forge-ci/carried/built-build.tar "+
		".forge-ci/records/${{ needs.evaluate.outputs.revision }}/build", step.Run)
}

func TestTheSignatureRefusesAPipelineThatPublishesUnsignedFiles(t *testing.T) {
	t.Parallel()

	for want, change := range map[string]func(spec *workflowcontroller.Spec){
		`stage "bild" not found`:                                    func(spec *workflowcontroller.Spec) { spec.Workflows[0].Signature.Stage = "bild" },
		`no stage after "publish" uses the signed files`:            func(spec *workflowcontroller.Spec) { spec.Workflows[0].Signature.Stage = "publish" },
		"signature requires container":                              func(spec *workflowcontroller.Spec) { spec.Container = workflowcontroller.ContainerSpec{} },
		`stage "build" signs its files and must not use files from`: func(spec *workflowcontroller.Spec) { spec.Stages[1].Substages[0].Uses = []string{"check/default"} },
		`stage "publish" publishes unsigned files from check/default, only stage "build" is signed`: func(spec *workflowcontroller.Spec) {
			spec.Stages[2].Substages[0].Uses = []string{"check/default"}
		},
	} {
		spec := signedSpec()
		change(&spec)

		_, err := workflowcontroller.RenderAll(spec)
		require.ErrorContains(t, err, want)
	}
}

type buildJob struct {
	t         *testing.T
	directory string
	script    string
}

func finishedBuild(t *testing.T) buildJob {
	t.Helper()

	return finishedBuildOf(t, signedSpec())
}

func finishedBuildOf(t *testing.T, spec workflowcontroller.Spec) buildJob {
	t.Helper()

	_, step := renderedJobs(t, spec)["build"].step(t, "Sign what this job built")
	job := buildJob{t: t, directory: t.TempDir(), script: strings.ReplaceAll(step.Env["SCRIPT"], "${{ needs.evaluate.outputs.revision }}", "abc")}

	job.writes(".forge-ci/carried/built-build.tar", "the programs")
	job.writes(".forge-ci/records/abc/build/programs.json", "{}")
	job.writes(".forge-ci/artifacts/registry/index.json", `{"revision":"abc"}`)

	return job
}

func (j buildJob) writes(name, content string) {
	j.t.Helper()

	file := filepath.Join(j.directory, name)
	require.NoError(j.t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(j.t, os.WriteFile(file, []byte(content), 0o600))
}

func (j buildJob) signs(key string, variables ...string) (string, error) {
	j.t.Helper()

	home := j.t.TempDir()

	script, err := scriptWithItsHomeAt(home, j.script)
	require.NoError(j.t, err)

	return shell(home, j.directory, `eval "$SCRIPT"`, append(variables, "SIGNING_KEY="+key, "SCRIPT="+script)...)
}

func TestTheSignatureProvesTheFilesTheRecordAndTheRegistry(t *testing.T) {
	t.Run("ML-DSA-65", func(t *testing.T) { provesEveryFile(t, registrytest.NewKey(t)) })
	t.Run("Ed25519", func(t *testing.T) { provesEveryFile(t, registrytest.NewEd25519Key(t)) })
}

func provesEveryFile(t *testing.T, key registrytest.Key) {
	t.Helper()

	job := finishedBuild(t)

	output, err := job.signs(key.Private)
	require.NoError(t, err, output)

	registry, err := os.ReadFile(filepath.Join(job.directory, ".forge-ci/artifacts/registry/index.json"))
	require.NoError(t, err)
	signature, err := os.ReadFile(filepath.Join(job.directory, ".forge-ci/signed/build/index.json.sig"))
	require.NoError(t, err)

	index, err := engineregistry.Open(registry, signature, key.PublicKeys)
	require.NoError(t, err)
	require.Equal(t, "abc", index.Revision)

	for _, file := range filesBelow(t, job.directory) {
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NotContains(t, string(content), "PRIVATE KEY", file)
	}

	t.Chdir(job.directory)

	verify := func() error {
		return signaturecontroller.New(fsadapter.New(), func() (engineregistry.Keys, error) { return key.PublicKeys, nil }).
			Verify(".forge-ci/signed/build/SHA256SUMS", []string{".forge-ci/carried/built-build.tar", ".forge-ci/records/abc/build"})
	}
	require.NoError(t, verify())

	job.writes(".forge-ci/records/abc/build/programs.json", `{"another":"record"}`)
	require.ErrorIs(t, verify(), signaturecontroller.ErrDigests)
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

func TestAMissingOrBrokenKeyFailsWithItsNameAndNeverAppearsInTheLog(t *testing.T) {
	t.Parallel()

	for key, want := range map[string]string{
		"": "Signing failed: secret SIGNING_KEY of o/r is missing",
		"-----BEGIN PRIVATE KEY-----\nU0VDUkVU\n-----END PRIVATE KEY-----": "Signing failed: secret SIGNING_KEY of o/r is not a private key in PEM format",
	} {
		output, err := finishedBuild(t).signs(key)
		require.Error(t, err)
		require.Contains(t, output, want)
		require.NotContains(t, output, "U0VDUkVU")
	}
}

func (j buildJob) runs(step renderedStep) {
	j.t.Helper()

	output, err := j.tries(step)
	require.NoError(j.t, err, output)
}

func (j buildJob) tries(step renderedStep) (string, error) {
	j.t.Helper()

	script := regexp.MustCompile(`(?m)^setpriv .* sh -e <<'COMMAND'$`).ReplaceAllString(step.Run, "sh -e <<'COMMAND'")

	return shell(filepath.Join(j.directory, "home"), j.directory, script, "GITHUB_OUTPUT="+filepath.Join(j.directory, "output"))
}

func (j buildJob) packed(archive string) []string {
	j.t.Helper()

	file, err := os.Open(filepath.Join(j.directory, ".forge-ci/carried", archive))
	require.NoError(j.t, err)

	defer func() { _ = file.Close() }()

	var names []string

	reader := tar.NewReader(file)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return names
		}

		require.NoError(j.t, err)

		names = append(names, header.Name)
	}
}

func TestAFileNameOfTheBuildIsNeverAnOptionOfTar(t *testing.T) {
	t.Parallel()

	jobs := renderedJobs(t, signedSpec())
	at := func(date time.Time, job buildJob, name string) {
		job.writes(".forge-ci/artifacts/"+name, "x")
		require.NoError(t, os.Chtimes(filepath.Join(job.directory, ".forge-ci/artifacts", name), date, date))
	}
	step := func(id, name string) renderedStep {
		_, found := jobs[id].step(t, name)

		return found
	}

	for _, id := range []string{"check", "build"} {
		job := buildJob{t: t, directory: t.TempDir()}
		job.writes("token", "SECRET")
		job.runs(step(id, "Mark what was here before this job ran"))

		option := "--add-file=" + filepath.Join(job.directory, "token")
		twoLines := "two\n" + option
		at(time.Now().Add(time.Hour), job, option)
		at(time.Now().Add(time.Hour), job, twoLines)
		job.runs(step(id, "Pack what this job built"))
		require.ElementsMatch(t, []string{option, twoLines}, job.packed("built-"+id+".tar"), id)

		if id == "check" {
			continue
		}

		job.runs(step("publish", "Unpack it"))
		job.runs(step("publish", "Mark what was here before this job ran"))
		at(time.Now().Add(time.Hour), job, "new")
		job.runs(step("publish", "Pack what this job built"))
		require.Equal(t, []string{"new"}, job.packed("built-publish.tar"))
	}
}

func TestABuildWithoutAFileFailsBeforeTheSignature(t *testing.T) {
	t.Parallel()

	job := finishedBuild(t)
	require.NoError(t, os.Remove(filepath.Join(job.directory, ".forge-ci/carried/built-build.tar")))

	_, err := job.signs(registrytest.NewKey(t).Private)
	require.Error(t, err)
	require.NoDirExists(t, filepath.Join(job.directory, ".forge-ci/signed/build/SHA256SUMS.sig"))
}
