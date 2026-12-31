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
	require.NoError(t, (&containeradapter.Remote{}).Push(t.Context(), path, refs, nil))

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

func TestTheReleaseLabelsReachEveryArchitectureAndTheBuildsSurvive(t *testing.T) {
	t.Parallel()

	host := localRegistry(t)
	path := written(t, "amd64", "arm64")

	ref := host + "/forge:v0.50.0"
	require.NoError(t, (&containeradapter.Remote{}).Push(t.Context(), path, []string{ref}, map[string]string{
		"org.opencontainers.image.revision": "abc123def456",
	}))

	parsed, err := name.ParseReference(ref)
	require.NoError(t, err)

	for _, arch := range []string{"amd64", "arm64"} {
		img, err := remote.Image(parsed,
			remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}))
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

	require.ErrorIs(t,
		(&containeradapter.Remote{}).Push(t.Context(), written(t), []string{localRegistry(t) + "/forge:v0.50.0"}, nil),
		containeradapter.ErrEmptyLayout)
}

func TestALayoutThatIsNotThereIsNamedInTheError(t *testing.T) {
	t.Parallel()

	err := (&containeradapter.Remote{}).Push(t.Context(), "/nowhere/toolchain.oci",
		[]string{localRegistry(t) + "/forge:v0.50.0"}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "/nowhere/toolchain.oci")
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
		done <- (&containeradapter.Remote{}).Push(ctx, path, []string{silent.Addr().String() + "/forge:v0.50.0"}, nil)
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

	err := (&containeradapter.Remote{}).Push(t.Context(), written(t, "amd64"), []string{"NOT A REF"}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "NOT A REF")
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
