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
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

type watchedRegistry struct {
	next      http.Handler
	mutex     sync.Mutex
	manifests []string
	broken    string
}

func (w *watchedRegistry) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	w.mutex.Lock()
	_, manifest, isManifest := strings.Cut(request.URL.Path, "/manifests/")
	isWrite := isManifest && request.Method == http.MethodPut
	fails := isWrite && w.broken != "" && strings.Contains(request.URL.Path, w.broken)

	if isWrite && !fails {
		w.manifests = append(w.manifests, manifest)
	}
	w.mutex.Unlock()

	if fails {
		http.Error(response, "broken by the test", http.StatusForbidden)

		return
	}

	w.next.ServeHTTP(response, request)
}

func (w *watchedRegistry) written() []string {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	return slices.Clone(w.manifests)
}

func (w *watchedRegistry) breaks(part string) {
	w.mutex.Lock()
	defer w.mutex.Unlock()

	w.broken = part
}

type imageRelease struct {
	t        *testing.T
	in       citypes.ArtifactInput
	layout   string
	image    string
	root     string
	key      registrytest.Key
	registry *watchedRegistry
}

func (r imageRelease) knows(publicKeys string) {
	r.t.Helper()
	require.NoError(r.t, os.WriteFile(filepath.Join(r.root, "public-keys.pem"), []byte(publicKeys), 0o600))
}

func (r imageRelease) signature(digest string) string {
	return filepath.Join(r.root, citypes.ImageDir, strings.Replace(digest, ":", "-", 1)+".sig")
}

func (r imageRelease) signs(digests []string, key registrytest.Key) {
	r.t.Helper()

	for _, digest := range digests {
		statement := fmt.Appendf(nil, citypes.ImageStatement, r.image, digest)
		require.NoError(r.t, os.WriteFile(r.signature(digest), key.Sign(r.t, statement), 0o600))
	}
}

func imageOfTheBuild(t *testing.T) imageRelease {
	t.Helper()

	watched := &watchedRegistry{next: registry.New()}
	server := httptest.NewServer(watched)
	t.Cleanup(server.Close)

	root := t.TempDir()
	directory := filepath.Join(root, "toolchain.oci")
	repository := strings.TrimPrefix(server.URL, "http://") + "/owner/forge"

	index, err := random.Index(64, 1, 2)
	require.NoError(t, err)
	_, err = layout.Write(directory, index)
	require.NoError(t, err)

	in := input(
		map[string]any{"image": repository, "movingTags": []any{"latest"}, "publicKeys": "./public-keys.pem", "root": root},
		image("toolchain", "file://"+directory),
	)

	release := imageRelease{t: t, in: in, layout: directory, image: repository, root: root, key: registrytest.NewEd25519Key(t), registry: watched}
	release.knows(release.key.PublicPEM)

	return release
}

func (r imageRelease) publish() (citypes.ArtifactOutput, error) {
	return controller().Publish(r.t.Context(), r.in)
}

func (r imageRelease) builds() []string {
	r.t.Helper()

	out, err := r.publish()
	require.NoError(r.t, err)
	require.False(r.t, out.Published)
	require.Empty(r.t, out.URL)

	index, err := layout.ImageIndexFromPath(r.layout)
	require.NoError(r.t, err)
	list, err := index.IndexManifest()
	require.NoError(r.t, err)

	digests, files := []string{r.digest()}, []string{citypes.ImageListFile}
	for _, platform := range list.Manifests {
		digests = append(digests, platform.Digest.String())
		files = append(files, citypes.ImageDir+"/sha256-"+platform.Digest.Hex+".json")
	}

	require.Equal(r.t, files, out.Unsigned)
	require.Len(r.t, digests, 3, "the list of the image and each platform")

	return digests
}

func (r imageRelease) digest() string {
	r.t.Helper()

	index, err := layout.ImageIndexFromPath(r.layout)
	require.NoError(r.t, err)
	digest, err := index.Digest()
	require.NoError(r.t, err)

	return digest.String()
}

func (r imageRelease) pulled(tag string) (v1.ImageIndex, error) {
	r.t.Helper()

	reference, err := name.ParseReference(r.image + tag)
	require.NoError(r.t, err)

	return remote.Index(reference)
}

func TestTheDigestOfAnImageNeverChangesAfterTheBuild(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	digests := release.builds()
	built := release.digest()
	require.Empty(t, release.registry.written(), "the stage build publishes nothing")
	release.signs(digests, release.key)

	out, err := release.publish()
	require.NoError(t, err)
	require.True(t, out.Published)
	require.Equal(t, release.image+":v0.50.0", out.URL)
	require.Equal(t, []string{release.image + ":v0.50.0", release.image + ":latest"}, out.Tagged)

	for _, tag := range []string{":v0.50.0", ":latest"} {
		index, err := release.pulled(tag)
		require.NoError(t, err)

		digest, err := index.Digest()
		require.NoError(t, err)
		require.Equal(t, built, digest.String())
	}
}

func TestTheBuildWritesTheLabelsIntoEachPlatform(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.builds()

	index, err := layout.ImageIndexFromPath(release.layout)
	require.NoError(t, err)
	manifest, err := index.IndexManifest()
	require.NoError(t, err)

	for _, platform := range manifest.Manifests {
		image, err := index.Image(platform.Digest)
		require.NoError(t, err)
		config, err := image.ConfigFile()
		require.NoError(t, err)
		require.Equal(t, "v0.50.0", config.Config.Labels["org.opencontainers.image.version"])
		require.Equal(t, "abc123def456", config.Config.Labels["org.opencontainers.image.revision"])
	}
}

func TestASecondBuildWritesTheSameDigests(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	first := release.builds()
	require.NoError(t, os.RemoveAll(filepath.Join(release.root, citypes.ImageDir)))

	require.Equal(t, first, release.builds())
}

func TestTheSigningStepGetsTheContentOfTheListAndOfEachPlatform(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)

	for i, want := range release.builds() {
		file := citypes.ImageListFile
		if i > 0 {
			file = citypes.ImageDir + "/" + strings.Replace(want, ":", "-", 1) + ".json"
		}

		content, err := os.ReadFile(filepath.Join(release.root, file))
		require.NoError(t, err)

		digest, _, err := v1.SHA256(bytes.NewReader(content))
		require.NoError(t, err)
		require.Equal(t, want, digest.String())
	}
}

func TestTheStatementOfASignatureHasTheFormOfCosign(t *testing.T) {
	t.Parallel()

	require.JSONEq(t, `{
		"critical": {
			"identity": {"docker-reference": "ghcr.io/owner/forge"},
			"image": {"docker-manifest-digest": "sha256:aa"},
			"type": "cosign container image signature"
		},
		"optional": {}
	}`, fmt.Sprintf(citypes.ImageStatement, "ghcr.io/owner/forge", "sha256:aa"))
}

func TestTwoImagesForOneTagAreRefused(t *testing.T) {
	t.Parallel()

	release := imageOfTheBuild(t)
	release.in.Artifacts = append(release.in.Artifacts, image("other", "file:///w/other.oci"))

	_, err := release.publish()
	require.ErrorContains(t, err, "one tag names one image, and the build has 2: "+release.layout+", /w/other.oci")
}
