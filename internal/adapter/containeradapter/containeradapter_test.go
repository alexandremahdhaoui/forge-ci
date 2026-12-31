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

package containeradapter_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
)

func written(t *testing.T, arches ...string) string {
	t.Helper()

	idx := v1.ImageIndex(empty.Index)
	idx = mutate.IndexMediaType(idx, types.OCIImageIndex)

	for _, arch := range arches {
		cf, err := empty.Image.ConfigFile()
		require.NoError(t, err)

		cf = cf.DeepCopy()
		cf.OS, cf.Architecture = "linux", arch
		cf.Config.Labels = map[string]string{"built.by": "the build stage"}

		img, err := mutate.ConfigFile(empty.Image, cf)
		require.NoError(t, err)

		idx = mutate.AppendManifests(idx, mutate.IndexAddendum{
			Add:        img,
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: arch}},
		})
	}

	dir := filepath.Join(t.TempDir(), "toolchain.oci")
	require.NoError(t, os.MkdirAll(dir, 0o750))

	_, err := layout.Write(dir, idx)
	require.NoError(t, err)

	return dir
}

func localRegistry(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)

	return strings.TrimPrefix(srv.URL, "http://")
}

func TestEveryTagPointsAtTheSameIndex(t *testing.T) {
	t.Parallel()

	host := localRegistry(t)
	path := written(t, "amd64", "arm64")

	refs := []string{host + "/forge:v0.50.0", host + "/forge:latest"}
	require.NoError(t, (&containeradapter.Remote{}).Push(t.Context(), path, containeradapter.Target{Repository: host + "/forge", Tags: refs}))

	digests := map[string]bool{}

	for _, ref := range refs {
		parsed, err := name.ParseReference(ref)
		require.NoError(t, err)

		idx, err := remote.Index(parsed)
		require.NoError(t, err)

		manifest, err := idx.IndexManifest()
		require.NoError(t, err)
		require.Len(t, manifest.Manifests, 2, "%s carries both architectures", ref)

		d, err := idx.Digest()
		require.NoError(t, err)

		digests[d.String()] = true
	}

	require.Len(t, digests, 1, "the version tag and the moving tag are one index, not two builds")
}

func TestTheLabelsReachEveryArchitectureAndTheLabelsOfTheBuildSurvive(t *testing.T) {
	t.Parallel()

	path := written(t, "amd64", "arm64")
	require.NoError(t, (&containeradapter.Remote{}).Label(path, map[string]string{
		"org.opencontainers.image.revision": "abc123def456",
	}))

	idx, err := layout.ImageIndexFromPath(path)
	require.NoError(t, err)

	manifest, err := idx.IndexManifest()
	require.NoError(t, err)

	digest, err := idx.Digest()
	require.NoError(t, err)

	list, err := idx.RawManifest()
	require.NoError(t, err)

	want := []containeradapter.Part{{Digest: digest.String(), Content: list}}

	for _, platform := range manifest.Manifests {
		content, err := os.ReadFile(filepath.Join(path, "blobs", "sha256", platform.Digest.Hex))
		require.NoError(t, err)

		want = append(want, containeradapter.Part{Digest: platform.Digest.String(), Content: content})
	}

	parts, err := (&containeradapter.Remote{}).Parts(path)
	require.NoError(t, err)
	require.Equal(t, want, parts)

	for i, arch := range []string{"amd64", "arm64"} {
		assert.Equal(t, arch, manifest.Manifests[i].Platform.Architecture)

		img, err := idx.Image(manifest.Manifests[i].Digest)
		require.NoError(t, err)

		cf, err := img.ConfigFile()
		require.NoError(t, err)

		assert.Equal(t, arch, cf.Architecture)
		assert.Equal(t, "abc123def456", cf.Config.Labels["org.opencontainers.image.revision"])
		assert.Equal(t, "the build stage", cf.Config.Labels["built.by"])
	}
}

func TestAnEmptyLayoutIsRefused(t *testing.T) {
	t.Parallel()

	for _, err := range useOf(t, written(t)) {
		require.ErrorIs(t, err, containeradapter.ErrEmptyLayout)
	}
}

func TestALayoutThatIsNotThereIsNamedInTheError(t *testing.T) {
	t.Parallel()

	for _, err := range useOf(t, "/nowhere/toolchain.oci") {
		require.ErrorContains(t, err, "/nowhere/toolchain.oci")
	}
}

func useOf(t *testing.T, path string) []error {
	t.Helper()

	remote := &containeradapter.Remote{}
	_, err := remote.Parts(path)

	return []error{err, remote.Label(path, nil), remote.Push(t.Context(), path, containeradapter.Target{Repository: localRegistry(t) + "/forge"})}
}

func imageWith(t *testing.T, change func(image v1.Image, subject v1.Descriptor) v1.ImageIndex) string {
	t.Helper()

	layer, err := random.Layer(64, types.OCILayer)
	require.NoError(t, err)
	image, err := mutate.AppendLayers(mutate.ConfigMediaType(mutate.MediaType(empty.Image, types.OCIManifestSchema1), types.OCIConfigJSON), layer)
	require.NoError(t, err)

	subject := v1.Descriptor{MediaType: types.OCIManifestSchema1, Size: 2, Digest: v1.Hash{Algorithm: "sha256", Hex: strings.Repeat("e", 64)}}
	path := filepath.Join(t.TempDir(), "toolchain.oci")
	_, err = layout.Write(path, change(image, subject))
	require.NoError(t, err)

	return path
}

func listOf(entry mutate.IndexAddendum) v1.ImageIndex {
	return mutate.AppendManifests(mutate.IndexMediaType(empty.Index, types.OCIImageIndex), entry)
}

func TestASubjectIsRefusedBeforeEachUse(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(image v1.Image, subject v1.Descriptor) v1.ImageIndex{
		"in the list": func(image v1.Image, subject v1.Descriptor) v1.ImageIndex {
			return mutate.Subject(listOf(mutate.IndexAddendum{Add: image}), subject).(v1.ImageIndex)
		},
		"in a platform": func(image v1.Image, subject v1.Descriptor) v1.ImageIndex {
			return listOf(mutate.IndexAddendum{Add: mutate.Subject(image, subject).(v1.Image)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, err := range useOf(t, imageWith(t, change)) {
				require.ErrorIs(t, err, containeradapter.ErrForm)
				require.ErrorContains(t, err, "has the key subject")
			}
		})
	}
}

func TestOnlyWhatForgeCIWritesItselfReachesTheRegistry(t *testing.T) {
	t.Parallel()

	digests := map[string]string{"digest": "sha256:" + strings.Repeat("e", 64)}

	for name, change := range map[string]func(image v1.Image, subject v1.Descriptor) v1.ImageIndex{
		"annotations of the list": func(image v1.Image, _ v1.Descriptor) v1.ImageIndex {
			return mutate.Annotations(listOf(mutate.IndexAddendum{Add: image}), digests).(v1.ImageIndex)
		},
		"annotations of an entry": func(image v1.Image, _ v1.Descriptor) v1.ImageIndex {
			return listOf(mutate.IndexAddendum{Add: image, Descriptor: v1.Descriptor{Annotations: digests}})
		},
		"annotations of a platform": func(image v1.Image, _ v1.Descriptor) v1.ImageIndex {
			return listOf(mutate.IndexAddendum{Add: mutate.Annotations(image, digests).(v1.Image)})
		},
		"urls of an entry": func(image v1.Image, _ v1.Descriptor) v1.ImageIndex {
			return listOf(mutate.IndexAddendum{Add: image, Descriptor: v1.Descriptor{URLs: []string{"https://example.org"}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := imageWith(t, change)
			adapter := &containeradapter.Remote{}
			target := containeradapter.Target{Repository: localRegistry(t) + "/forge"}

			require.ErrorIs(t, adapter.Push(t.Context(), path, target), containeradapter.ErrForm)
			require.ErrorContains(t, adapter.Push(t.Context(), path, target), "unknown key "+strings.Fields(name)[0])

			require.NoError(t, adapter.Label(path, nil))
			require.NoError(t, adapter.Push(t.Context(), path, target), "forge-ci writes the list and each platform again without the key")
		})
	}
}

func TestABrokenLayoutIsNeverLabelled(t *testing.T) {
	t.Parallel()

	path := written(t, "amd64")
	index, err := layout.ImageIndexFromPath(path)
	require.NoError(t, err)
	list, err := index.IndexManifest()
	require.NoError(t, err)
	image, err := index.Image(list.Manifests[0].Digest)
	require.NoError(t, err)
	config, err := image.ConfigName()
	require.NoError(t, err)

	require.NoError(t, os.Remove(filepath.Join(path, "blobs", config.Algorithm, config.Hex)))
	require.ErrorContains(t, (&containeradapter.Remote{}).Label(path, nil), "labelling the image at "+path)
}

func TestALayoutWithoutTheFileOfAPlatformIsRefused(t *testing.T) {
	t.Parallel()

	path := written(t, "amd64")
	require.NoError(t, os.RemoveAll(filepath.Join(path, "blobs")))

	for _, err := range useOf(t, path) {
		require.ErrorContains(t, err, "reading the image layout at "+path)
	}
}

func TestACancelledUploadEndsAtOnceWhenTheRegistryNeverAnswers(t *testing.T) {
	t.Parallel()

	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	accepted, done := make(chan net.Conn), make(chan error, 1)

	t.Cleanup(func() { _ = silent.Close() })

	go func() {
		connection, err := silent.Accept()
		if err == nil {
			accepted <- connection
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	path := written(t, "amd64")

	go func() {
		done <- (&containeradapter.Remote{}).Push(ctx, path, containeradapter.Target{Repository: silent.Addr().String() + "/forge"})
	}()

	connection := <-accepted
	defer func() { _ = connection.Close() }()

	select {
	case err := <-done:
		require.FailNow(t, "the upload ended before the cancel", "%v", err)
	case <-time.After(200 * time.Millisecond):
	}

	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the upload still waits after the cancel")
	}
}

func TestDigestRefusesATagItCannotReadNamingIt(t *testing.T) {
	t.Parallel()

	_, err := (&containeradapter.Remote{}).Digest(t.Context(), "NOT A TAG")
	require.Error(t, err)
	require.Contains(t, err.Error(), "NOT A TAG")
}

func TestAReferenceItCannotReadIsNamedInTheError(t *testing.T) {
	t.Parallel()

	for want, target := range map[string]containeradapter.Target{
		`reading the repository "NOT A REPOSITORY"`: {Repository: "NOT A REPOSITORY"},
		`reading the tag "NOT A TAG"`:               {Repository: "example.invalid/forge", Tags: []string{"NOT A TAG"}},
	} {
		require.ErrorContains(t, (&containeradapter.Remote{}).Push(t.Context(), written(t, "amd64"), target), want)
	}
}

func TestOnlyAMissingTagReadsAsEmpty(t *testing.T) {
	t.Parallel()

	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(refuses.Close)

	held, err := (&containeradapter.Remote{}).Held(t.Context(), localRegistry(t)+"/forge:v0.50.0")
	require.NoError(t, err)
	require.Empty(t, held)

	_, err = (&containeradapter.Remote{}).Held(t.Context(), strings.TrimPrefix(refuses.URL, "http://")+"/forge:v0.50.0")
	require.ErrorContains(t, err, "the registry answered with the status 403, and only the status 404 says that the tag is free")
}
