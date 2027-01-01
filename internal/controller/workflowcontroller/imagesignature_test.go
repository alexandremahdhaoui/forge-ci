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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/pipelinecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/driver/clidriver"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

const (
	builtImage            = "ghcr.io/o/toolchain"
	imageDirectory        = ".forge-ci/artifacts/images/"
	signedImagesDirectory = ".forge-ci/signed/build/images/"
	listOfTheImage        = imageDirectory + "index.json"
	keysForImages         = "./factory/image-keys.pem"
)

func specWithAnImage() workflowcontroller.Spec {
	spec := signedSpec()
	spec.Workflows[0].Signature.ImageSigningKeySecret = "IMAGE_KEY"
	spec.Stages[1].Substages = append(spec.Stages[1].Substages, citypes.DeclaredSubstage{Name: "image", Needs: []string{"default"}, Image: builtImage, PublicKeys: keysForImages})
	spec.Stages[2].Substages = append(spec.Stages[2].Substages, citypes.DeclaredSubstage{Name: "image", Uses: []string{"build/default"}, Image: builtImage, PublicKeys: keysForImages})

	return spec
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func imageList(platforms ...string) string {
	entries := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		entries = append(entries, `{"mediaType":"application/vnd.oci.image.manifest.v1+json","size":2,"digest":"sha256:`+platform+`",`+
			`"platform":{"architecture":"arm64","os":"linux","variant":"v8"},"artifactType":"application/vnd.oci.image.config.v1+json"}`)
	}

	return `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[` + strings.Join(entries, ",") + `]}`
}

func imagePlatform(name string) string {
	layer := `{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","size":3,"digest":"sha256:` + digestOf("layer of "+name) + `"}`

	return `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","size":2,"digest":"sha256:` + digestOf("config of "+name) + `"},` +
		`"layers":[` + layer + `,` + layer + `]}`
}

func (j buildJob) writesPlatform(content string) string {
	j.t.Helper()

	digest := digestOf(content)
	j.writes(imageDirectory+"sha256-"+digest+".json", content)

	return digest
}

func finishedImage(t *testing.T) (buildJob, []string) {
	t.Helper()

	job := finishedBuildOf(t, specWithAnImage())
	platforms := []string{job.writesPlatform(imagePlatform("amd64")), job.writesPlatform(imagePlatform("arm64"))}
	list := imageList(platforms...)
	job.writes(listOfTheImage, list)

	return job, append(platforms, digestOf(list))
}

func (j buildJob) refusesTheImage(want string) {
	j.t.Helper()

	output, err := j.signs(registrytest.NewKey(j.t).Private, "IMAGE_SIGNING_KEY="+registrytest.NewEd25519Key(j.t).Private)
	require.Error(j.t, err)
	require.Contains(j.t, output, "Signing failed: "+want)

	signed, err := os.ReadDir(filepath.Join(j.directory, ".forge-ci/signed/build"))
	require.NoError(j.t, err)
	require.Empty(j.t, signed, "a refused image leaves no signature")
}

func (j buildJob) signedImages() []string {
	j.t.Helper()

	entries, err := os.ReadDir(filepath.Join(j.directory, signedImagesDirectory))
	require.NoError(j.t, err)

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

func signatureFiles(digests []string) []string {
	names := make([]string, 0, len(digests))
	for _, digest := range digests {
		names = append(names, "sha256-"+digest+".sig")
	}

	return names
}

func TestTheSigningStepSignsTheListAndEachPlatformWithTheKeyForImages(t *testing.T) {
	t.Parallel()

	programs, images := registrytest.NewKey(t), registrytest.NewEd25519Key(t)
	job, digests := finishedImage(t)

	output, err := job.signs(programs.Private, "IMAGE_SIGNING_KEY="+images.Private)
	require.NoError(t, err, output)
	require.ElementsMatch(t, signatureFiles(digests), job.signedImages())

	_, unpack := renderedJobs(t, specWithAnImage())["publish"].step(t, "Unpack it")
	require.NoError(t, os.Remove(filepath.Join(job.directory, ".forge-ci/carried/built-build.tar")))
	job.runs(unpack)

	for _, digest := range digests {
		signature, err := os.ReadFile(filepath.Join(job.directory, imageDirectory, "sha256-"+digest+".sig"))
		require.NoError(t, err)

		statement := fmt.Appendf(nil, citypes.ImageStatement, builtImage, "sha256:"+digest)
		require.True(t, images.PublicKeys.Verify(statement, signature))
		require.False(t, programs.PublicKeys.Verify(statement, signature))
	}
}

func TestTheBuildNeverChoosesTheTextThatTheSigningStepSigns(t *testing.T) {
	t.Parallel()

	other := "sha256-" + digestOf("another image") + ".json"
	key := registrytest.NewEd25519Key(t)
	job, digests := finishedImage(t)

	for name, content := range map[string]string{
		other:                              fmt.Sprintf(citypes.ImageStatement, builtImage, "sha256:"+digestOf("another image")),
		"SHA256SUMS.json":                  digestOf("a bad program") + "  .forge-ci/carried/built-build.tar\n",
		"a\n::warning::written by us.json": "{}",
	} {
		job.writes(imageDirectory+name, content)
	}

	output, err := job.signs(registrytest.NewKey(t).Private, "IMAGE_SIGNING_KEY="+key.Private)
	require.NoError(t, err, output)
	require.NotContains(t, output, "::warning::")
	require.ElementsMatch(t, signatureFiles(digests), job.signedImages())

	signature, err := os.ReadFile(filepath.Join(job.directory, signedImagesDirectory, "sha256-"+digests[0]+".sig"))
	require.NoError(t, err)
	require.True(t, key.PublicKeys.Verify(fmt.Appendf(nil, citypes.ImageStatement, builtImage, "sha256:"+digests[0]), signature))
}

func TestOnlyTheSigningStepGetsTheKeyForImages(t *testing.T) {
	t.Parallel()

	require.Equal(t, 1, strings.Count(renderCI(t, specWithAnImage()), "secrets.IMAGE_KEY"))

	_, step := renderedJobs(t, specWithAnImage())["build"].step(t, "Sign what this job built")
	require.Equal(t, "${{ secrets.IMAGE_KEY }}", step.Env["IMAGE_SIGNING_KEY"])
}

func TestAnImageWithoutARightKeyStopsTheSigningStepWithTheNameOfTheKey(t *testing.T) {
	t.Parallel()

	for name, wrong := range map[string]struct {
		key  string
		want string
	}{
		"an empty secret": {
			want: "Signing failed: secret IMAGE_KEY of o/r is missing",
		},
		"no private key": {
			key:  "secret text",
			want: "Signing failed: secret IMAGE_KEY of o/r is not a private key in PEM format",
		},
		"a key that podman cannot read": {
			key:  registrytest.NewKey(t).Private,
			want: "Signing failed: secret IMAGE_KEY of o/r is not an Ed25519 key, and podman reads no other kind",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			job, _ := finishedImage(t)
			output, err := job.signs(registrytest.NewKey(t).Private, "IMAGE_SIGNING_KEY="+wrong.key)
			require.Error(t, err)
			require.Contains(t, output, wrong.want)
			require.NotContains(t, output, "secret text")
		})
	}
}

func TestTheSigningStepRefusesAListThatForgeCINeverWrites(t *testing.T) {
	t.Parallel()

	platform := digestOf(imagePlatform("amd64"))
	list := imageList(platform)
	evil := `{"digest":"sha256:` + digestOf("evil") + `"}`

	const form = " has a form that forge-ci never writes"

	for name, wrong := range map[string]struct{ list, want string }{
		"no platform":                  {imageList(), form},
		"a digest in annotations":      {strings.TrimSuffix(list, "}") + `,"annotations":` + evil + `}`, " has the unknown key annotations"},
		"a subject":                    {strings.TrimSuffix(list, "}") + `,"subject":` + evil + `}`, " has the unknown key subject"},
		"a second key config":          {strings.TrimSuffix(list, "}") + `,"config":` + evil + `}`, form},
		"a key with an escape":         {strings.TrimSuffix(list, "}") + `,"\u0073ubject":` + evil + `}`, form},
		"a list inside of the list":    {strings.Replace(list, "image.manifest.v1", "image.index.v1", 1), form},
		"a second line":                {list + "\n" + imageList(digestOf("evil")), form},
		"a digest after the zero byte": {list + "\x00" + evil, form},
		"spaces":                       {strings.ReplaceAll(list, ",", ", "), form},
		"an unknown platform":          {imageList(digestOf("evil")), "sha256-" + digestOf("evil") + ".json is missing or is no regular file"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			job := finishedBuildOf(t, specWithAnImage())
			require.Equal(t, platform, job.writesPlatform(imagePlatform("amd64")))
			job.writes(listOfTheImage, wrong.list)

			if strings.HasPrefix(wrong.want, " ") {
				wrong.want = listOfTheImage + wrong.want
			} else {
				wrong.want = imageDirectory + wrong.want
			}

			job.refusesTheImage(wrong.want)
		})
	}
}

func TestTheSigningStepRefusesAPlatformThatForgeCINeverWrites(t *testing.T) {
	t.Parallel()

	good := imagePlatform("amd64")

	for name, wrong := range map[string]struct{ content, want string }{
		"a subject":          {strings.TrimSuffix(good, "}") + `,"subject":{"digest":"sha256:` + digestOf("evil") + `"}}`, "unknown key subject"},
		"an annotation":      {strings.TrimSuffix(good, "}") + `,"annotations":{"a":"b"}}`, "unknown key annotations"},
		"another layer type": {strings.Replace(good, "layer.v1.tar", "layer.nondistributable.v1.tar", 1), "form that forge-ci never writes"},
		"a list":             {imageList(digestOf("evil")), "form that forge-ci never writes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			job := finishedBuildOf(t, specWithAnImage())
			digest := job.writesPlatform(wrong.content)
			job.writes(listOfTheImage, imageList(digest))
			job.refusesTheImage(imageDirectory + "sha256-" + digest + ".json has")

			output, err := job.signs(registrytest.NewKey(t).Private, "IMAGE_SIGNING_KEY="+registrytest.NewEd25519Key(t).Private)
			require.Error(t, err)
			require.Contains(t, output, wrong.want)
		})
	}
}

func TestTheSigningStepRefusesAPlatformWithAnotherContent(t *testing.T) {
	t.Parallel()

	job, digests := finishedImage(t)
	file := imageDirectory + "sha256-" + digests[1] + ".json"
	job.writes(file, imagePlatform("another image"))
	job.refusesTheImage(file + " changed after the build")
}

func TestTheSigningStepFollowsNoLinkOfTheBuild(t *testing.T) {
	t.Parallel()

	job, digests := finishedImage(t)
	file := imageDirectory + "sha256-" + digests[0] + ".json"
	require.NoError(t, os.Rename(filepath.Join(job.directory, file), filepath.Join(job.directory, "elsewhere")))
	require.NoError(t, os.Symlink(filepath.Join(job.directory, "elsewhere"), filepath.Join(job.directory, file)))
	job.refusesTheImage(file + " is missing or is no regular file")
}

func TestABuildWithoutAnImageNeedsNoKeyForImages(t *testing.T) {
	t.Parallel()

	job := finishedBuild(t)
	job.writes(listOfTheImage, imageList(digestOf("an image that the pipeline does not name")))

	output, err := job.signs(registrytest.NewKey(t).Private)
	require.NoError(t, err, output)
	require.NoDirExists(t, filepath.Join(job.directory, signedImagesDirectory))

	_, unpack := renderedJobs(t, signedSpec())["publish"].step(t, "Unpack it")
	require.NoError(t, os.Remove(filepath.Join(job.directory, ".forge-ci/carried/built-build.tar")))
	job.runs(unpack)
}

func TestAJobThatWritesNoImageListSaysThatItSignsNoImage(t *testing.T) {
	t.Parallel()

	output, err := finishedBuildOf(t, specWithAnImage()).
		signs(registrytest.NewKey(t).Private, "IMAGE_SIGNING_KEY="+registrytest.NewEd25519Key(t).Private)
	require.NoError(t, err, output)
	require.Contains(t, output, "This job wrote no "+listOfTheImage+", so it signs no image")
}

func TestOneKeyNeverSignsTheRegistryAndTheImages(t *testing.T) {
	t.Parallel()

	key := registrytest.NewEd25519Key(t).Private

	for name, sameKey := range map[string]string{
		"the same text":           key,
		"one more line end":       key + "\n",
		"a line before the key":   "the key for images\n" + key,
		"line ends as on Windows": strings.ReplaceAll(key, "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			job, _ := finishedImage(t)

			output, err := job.signs(key, "IMAGE_SIGNING_KEY="+sameKey)
			require.Error(t, err)
			require.Contains(t, output, "Signing failed: the secrets SIGNING_KEY and IMAGE_KEY of o/r hold the same key")
			require.NotContains(t, output, "PRIVATE KEY")
			require.NoDirExists(t, filepath.Join(job.directory, signedImagesDirectory))
		})
	}
}

func (j buildJob) comparesTheKeys(registry, image registrytest.Key) error {
	j.t.Helper()

	j.writes(keysForImages, image.PublicPEM)

	_, step := renderedJobs(j.t, specWithAnImage())["build"].step(j.t, "Compare each private key with its public key")
	pipeline := pipelinecontroller.New(pipelinecontroller.Parts{
		Signatures: signaturecontroller.New(fsadapter.New(), func() (engineregistry.Keys, error) { return registry.PublicKeys, nil }),
	})

	for _, command := range strings.Split(strings.TrimSpace(step.Run), "\n") {
		args := strings.Fields(strings.TrimPrefix(command, "forge-ci "))
		if err := clidriver.New(io.Discard, pipeline).Run(j.t.Context(), args); err != nil {
			return err
		}
	}

	return nil
}

func TestAWrongPairOfKeysStopsTheBuildJobWithTheSecretAndTheFile(t *testing.T) {
	registry, images, another := registrytest.NewKey(t), registrytest.NewEd25519Key(t), registrytest.NewEd25519Key(t)

	job := finishedBuildOf(t, specWithAnImage())
	output, err := job.signs(registry.Private, "IMAGE_SIGNING_KEY="+images.Private)
	require.NoError(t, err, output)

	t.Chdir(job.directory)
	require.NoError(t, job.comparesTheKeys(registry, images))

	err = job.comparesTheKeys(registry, another)
	require.ErrorIs(t, err, signaturecontroller.ErrKeyPair)
	require.ErrorContains(t, err, "the secret IMAGE_KEY ")
	require.ErrorContains(t, err, keysForImages)

	err = job.comparesTheKeys(another, images)
	require.ErrorIs(t, err, signaturecontroller.ErrKeyPair)
	require.ErrorContains(t, err, "the secret SIGNING_KEY ")
	require.ErrorContains(t, err, "pkg/engineregistry/public-keys.pem")
}

func TestTheBuildJobComparesTheKeysBeforeALaterJobGetsAFile(t *testing.T) {
	t.Parallel()

	for want, spec := range map[int]workflowcontroller.Spec{1: signedSpec(), 2: specWithAnImage()} {
		job := renderedJobs(t, spec)["build"]
		sign, _ := job.step(t, "Sign what this job built")
		compare, step := job.step(t, "Compare each private key with its public key")
		keep, _ := job.step(t, "Keep what this job built for the jobs after it")
		require.IsIncreasing(t, []int{sign, compare, keep})
		require.Equal(t, want, strings.Count(step.Run, "forge-ci verify-key "))
	}
}

func TestAPipelineThatCannotSignItsImageIsRefusedBeforeTheFirstJob(t *testing.T) {
	t.Parallel()

	for want, change := range map[string]func(spec workflowcontroller.Spec){
		`signature.imageSigningKeySecret is missing. Stage "build" builds the image ghcr.io/o/toolchain`: func(spec workflowcontroller.Spec) {
			spec.Workflows[0].Signature.ImageSigningKeySecret = ""
		},
		"openssl genpkey -algorithm ed25519 creates the private key": func(spec workflowcontroller.Spec) {
			spec.Workflows[0].Signature.ImageSigningKeySecret = ""
		},
		`stage "build" prepares the images ghcr.io/o/toolchain, ghcr.io/o/other, and one stage can sign only one image`: func(spec workflowcontroller.Spec) {
			spec.Stages[1].Substages[0].Image = "ghcr.io/o/toolchain"
			spec.Stages[1].Substages[1].Image = "ghcr.io/o/other"
			spec.Stages[2].Substages[2].Image = ""
		},
		`stage "publish" publishes the image ghcr.io/o/other, and no substage of the signed stage "build" prepares this image`: func(spec workflowcontroller.Spec) {
			spec.Stages[2].Substages[2].Image = "ghcr.io/o/other"
		},
		`"ghcr.io/o/x'; env; '" in stage "build" is not the repository of an image`: func(spec workflowcontroller.Spec) {
			spec.Stages[1].Substages[1].Image = "ghcr.io/o/x'; env; '"
			spec.Stages[2].Substages[2].Image = "ghcr.io/o/x'; env; '"
		},
		`publicKeys of the image ghcr.io/o/toolchain in stage "build" is "keys.pem; env"`: func(spec workflowcontroller.Spec) {
			spec.Stages[1].Substages[1].PublicKeys = "keys.pem; env"
		},
	} {
		spec := specWithAnImage()
		change(spec)

		_, err := workflowcontroller.RenderAll(spec)
		require.ErrorContains(t, err, want)
	}
}
