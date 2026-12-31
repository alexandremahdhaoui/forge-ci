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

package containercontroller_test

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/containercontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

func (r imageRelease) refuses(message string) {
	r.t.Helper()

	out, err := r.publish()
	require.ErrorContains(r.t, err, message)
	require.False(r.t, out.Published)
	require.Empty(r.t, r.registry.written(), "a refused image never reaches the registry")
}

func (r imageRelease) waits() {
	r.t.Helper()

	out, err := r.publish()
	require.NoError(r.t, err)
	require.False(r.t, out.Published)
	require.Len(r.t, out.Unsigned, 3)
	require.Contains(r.t, out.Reason, "has no signature yet")
	require.Empty(r.t, r.registry.written(), "an image without a signature never reaches the registry")
}

func TestAnImageWithoutEachSignatureIsNotPublished(t *testing.T) {
	t.Parallel()

	for _, missing := range []int{0, 1, 2} {
		release := imageOfTheBuild(t)
		digests := release.builds()
		release.signs(digests, release.key)
		require.NoError(t, os.Remove(release.signature(digests[missing])))

		fileOfAPerson := filepath.Join(release.root, citypes.ImageDir, "notes.txt")
		require.NoError(t, os.WriteFile(fileOfAPerson, []byte("keep"), 0o600))

		release.waits()
		require.FileExists(t, fileOfAPerson, "forge-ci deletes only the signature files")

		for _, digest := range digests {
			require.NoFileExists(t, release.signature(digest))
		}
	}
}

func TestAListInsideOfTheListIsRefused(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)

	outer, err := random.Index(64, 1, 1)
	require.NoError(t, err)
	inner, err := random.Index(64, 1, 2)
	require.NoError(t, err)
	_, err = layout.Write(release.layout, mutate.AppendManifests(outer, mutate.IndexAddendum{Add: inner}))
	require.NoError(t, err)

	release.refuses("an entry of the image list is no image, and nothing would sign its content")
}

func TestAPlatformThatChangedUnderItsOldNameIsRefused(t *testing.T) {
	t.Parallel()

	for _, isSigned := range []bool{false, true} {
		release := imageOfTheBuild(t)
		digests := release.builds()

		if isSigned {
			release.signs(digests, release.key)
		}

		other, err := random.Image(64, 1)
		require.NoError(t, err)
		manifest, err := other.RawManifest()
		require.NoError(t, err)

		platform := filepath.Join(release.layout, "blobs", "sha256", strings.TrimPrefix(digests[1], "sha256:"))
		require.FileExists(t, platform)
		require.NoError(t, os.WriteFile(platform, manifest, 0o600))

		release.refuses("somebody changed the image after the build: the file " + digests[1])
	}
}

func TestASignatureThatBelongsToNoPartOfTheImageIsRefused(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	other := "sha256:" + strings.Repeat("a", 64)
	release.signs(append(release.builds(), other), release.key)

	release.refuses("bad signature: " + filepath.Base(release.signature(other)) + " belongs to no part of this image")
}

func TestAnImageThatChangedAfterTheSignatureIsNotPublished(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.signs(release.builds(), release.key)

	other, err := random.Index(64, 1, 2)
	require.NoError(t, err)
	_, err = layout.Write(release.layout, other)
	require.NoError(t, err)

	release.waits()
}

func TestTheSignaturesOfAnOlderBuildNeverStopANewBuild(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	old := release.builds()
	release.signs(old, release.key)

	fileOfAPerson := filepath.Join(release.root, citypes.ImageDir, "notes.txt")
	require.NoError(t, os.WriteFile(fileOfAPerson, []byte("keep"), 0o600))

	other, err := random.Index(64, 1, 2)
	require.NoError(t, err)
	_, err = layout.Write(release.layout, mutate.Annotations(other, map[string]string{"from": "the base image"}).(v1.ImageIndex))
	require.NoError(t, err)

	digests := release.builds()

	for _, digest := range old {
		require.NoFileExists(t, release.signature(digest))
	}

	require.FileExists(t, fileOfAPerson, "forge-ci deletes only the signature files")

	release.signs(digests, release.key)
	out, err := release.publish()
	require.NoError(t, err)
	require.True(t, out.Published)
}

func TestTheSignatureOfAnotherRepositoryNeverCounts(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.signs(release.builds(), release.key)
	release.in.Spec["image"] = release.image + "-copy"

	release.refuses("fits no Ed25519 key of ./public-keys.pem for the repository " + release.image + "-copy")
}

func TestOnlyTheEd25519KeyOfThePipelineSignsAnImage(t *testing.T) {
	t.Parallel()

	for name, key := range map[string]registrytest.Key{
		"another Ed25519 key":                          registrytest.NewEd25519Key(t),
		"a key that podman cannot read, in both files": registrytest.NewKey(t),
	} {
		t.Run(name, func(t *testing.T) {
			release := imageOfTheBuild(t)
			if strings.Contains(name, "in both files") {
				release.knows(release.key.PublicPEM + key.PublicPEM)
			}

			release.signs(release.builds(), key)
			release.refuses(".sig fits no Ed25519 key of ./public-keys.pem")
		})
	}
}

func TestTheSecondKeyOfTheFileSignsImagesWhenItIsTheEd25519Key(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.knows(registrytest.NewKey(t).PublicPEM + release.key.PublicPEM)
	release.signs(release.builds(), release.key)

	out, err := release.publish()
	require.NoError(t, err)
	require.True(t, out.Published)
}

func TestTheStageThatBuildsRefusesAMissingOrWrongKeyFile(t *testing.T) {
	t.Parallel()

	for want, change := range map[string]func(release imageRelease){
		"spec.publicKeys is missing": func(release imageRelease) { delete(release.in.Spec, "publicKeys") },
		"openssl genpkey -algorithm ed25519": func(release imageRelease) {
			delete(release.in.Spec, "publicKeys")
		},
		"signature.imageSigningKeySecret": func(release imageRelease) { delete(release.in.Spec, "publicKeys") },
		"spec.publicKeys: reading ../public-keys.pem inside of": func(release imageRelease) {
			release.in.Spec["publicKeys"] = "../public-keys.pem"
		},
		"spec.publicKeys: reading /etc/public-keys.pem inside of": func(release imageRelease) {
			release.in.Spec["publicKeys"] = "/etc/public-keys.pem"
		},
		"spec.publicKeys: reading ./link.pem inside of": func(release imageRelease) {
			outside := filepath.Join(release.t.TempDir(), "public-keys.pem")
			require.NoError(release.t, os.WriteFile(outside, []byte(release.key.PublicPEM), 0o600))
			require.NoError(release.t, os.Symlink(outside, filepath.Join(release.root, "link.pem")))
			release.in.Spec["publicKeys"] = "./link.pem"
		},
		"spec.publicKeys: reading ./nowhere.pem inside of": func(release imageRelease) {
			release.in.Spec["publicKeys"] = "./nowhere.pem"
		},
		"spec.publicKeys: ./public-keys.pem is empty": func(release imageRelease) {
			release.knows("")
		},
		"spec.publicKeys: ./public-keys.pem: parsing the public keys": func(release imageRelease) {
			release.knows("no key")
		},
		"spec.publicKeys: ./public-keys.pem holds no Ed25519 key, and podman reads no other kind": func(release imageRelease) {
			release.knows(registrytest.NewKey(release.t).PublicPEM)
		},
	} {
		release := imageOfTheBuild(t)
		change(release)
		release.refuses(want)
	}
}

func TestTheRegistryHoldsOneSignatureForEachDigest(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	digests := release.builds()
	release.signs(digests, release.key)

	_, err := release.publish()
	require.NoError(t, err)

	for _, digest := range digests {
		reference, err := name.ParseReference(release.image + ":" + strings.Replace(digest, ":", "-", 1) + ".sig")
		require.NoError(t, err)

		image, err := remote.Image(reference)
		require.NoError(t, err)
		manifest, err := image.Manifest()
		require.NoError(t, err)
		require.Len(t, manifest.Layers, 1)
		require.Equal(t, "application/vnd.oci.image.manifest.v1+json", string(manifest.MediaType))
		require.Equal(t, "application/vnd.dev.cosign.simplesigning.v1+json", string(manifest.Layers[0].MediaType))

		signature, err := base64.StdEncoding.DecodeString(manifest.Layers[0].Annotations["dev.cosignproject.cosign/signature"])
		require.NoError(t, err)

		layers, err := image.Layers()
		require.NoError(t, err)
		content, err := layers[0].Compressed()
		require.NoError(t, err)
		statement, err := io.ReadAll(content)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf(citypes.ImageStatement, release.image, digest), string(statement))
		require.True(t, release.key.PublicKeys.Verify(statement, signature))
	}
}

func TestTheTagsAppearOnlyAfterAllSignatures(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.signs(release.builds(), release.key)
	built := release.digest()

	_, err := release.publish()
	require.NoError(t, err)

	written := release.registry.written()
	require.Len(t, written, 8, "two platforms, the list, three signatures and two tags")
	require.Equal(t, built, written[2])

	for _, signature := range written[3:6] {
		require.True(t, strings.HasSuffix(signature, ".sig"), signature)
	}

	require.Equal(t, []string{"v0.50.0", "latest"}, written[6:])
}

func TestAPublicImageNeverGetsOtherContent(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.signs(release.builds(), release.key)
	first := release.digest()

	for range 2 {
		out, err := release.publish()
		require.NoError(t, err, "the same bytes complete a release that stopped")
		require.True(t, out.Published)
	}

	other, err := random.Index(64, 1, 2)
	require.NoError(t, err)
	_, err = layout.Write(release.layout, other)
	require.NoError(t, err)
	release.signs(release.builds(), release.key)

	out, err := release.publish()
	require.ErrorIs(t, err, containercontroller.ErrPublicImage)
	require.ErrorContains(t, err, release.image+":v0.50.0 has the digest "+first)
	require.False(t, out.Published)

	for _, tag := range []string{":v0.50.0", ":latest"} {
		pulled, err := release.pulled(tag)
		require.NoError(t, err)
		held, err := pulled.Digest()
		require.NoError(t, err)
		require.Equal(t, first, held.String())
	}
}

func TestAPushThatBreaksLeavesNoTagAndTheNextPushFinishes(t *testing.T) {
	t.Parallel()

	for _, broken := range []string{"/manifests/sha256:", ".sig", "/manifests/v0.50.0"} {
		release := imageOfTheBuild(t)
		release.signs(release.builds(), release.key)
		release.registry.breaks(broken)

		out, err := release.publish()
		require.ErrorContains(t, err, "publishing "+release.image)
		require.False(t, out.Published)

		for _, tag := range []string{":v0.50.0", ":latest"} {
			_, err := release.pulled(tag)
			require.Error(t, err, "%s broke, and the tag %s exists", broken, tag)
		}

		release.registry.breaks("")

		out, err = release.publish()
		require.NoError(t, err)
		require.True(t, out.Published)
	}
}
