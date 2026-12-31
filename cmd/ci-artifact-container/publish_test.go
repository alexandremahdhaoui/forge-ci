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

package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/containercontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

func imageOf(t *testing.T, build string) forge.Artifact {
	t.Helper()

	config, err := empty.Image.ConfigFile()
	require.NoError(t, err)

	config = config.DeepCopy()
	config.OS, config.Architecture = "linux", "amd64"
	config.Config.Labels = map[string]string{"build": build}

	image, err := mutate.ConfigFile(empty.Image, config)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "image.oci")
	_, err = layout.Write(path, mutate.AppendManifests(empty.Index, mutate.IndexAddendum{
		Add:        image,
		Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}},
	}))
	require.NoError(t, err)

	return forge.Artifact{Name: "image", Type: forge.TypeContainer, Location: "file://" + path}
}

func emptyRegistry(t *testing.T) (*containeradapter.Remote, func(artifacts ...forge.Artifact) error, string) {
	t.Helper()

	server := httptest.NewServer(registry.New())
	t.Cleanup(server.Close)

	remote, image := &containeradapter.Remote{}, strings.TrimPrefix(server.URL, "http://")+"/owner/forge"

	return remote, func(artifacts ...forge.Artifact) error {
		_, err := publish(t.Context(), containercontroller.New(), remote, citypes.ArtifactInput{
			Revision: "abc123", Version: "v0.50.0", Artifacts: artifacts,
			Spec: map[string]any{"image": image, "movingTags": []any{"latest"}},
		})

		return err
	}, image
}

func TestAPublicImageNeverGetsOtherContent(t *testing.T) {
	remote, publishes, image := emptyRegistry(t)
	require.NoError(t, publishes(imageOf(t, "the first build")))

	first, err := remote.Digest(t.Context(), image+":v0.50.0")
	require.NoError(t, err)

	require.NoError(t, publishes(imageOf(t, "the first build")), "the same bytes complete a release that stopped")

	err = publishes(imageOf(t, "the second build"))
	require.ErrorIs(t, err, errPublicImage)
	require.ErrorContains(t, err, image+":v0.50.0 has the digest "+first)

	for _, tag := range []string{":v0.50.0", ":latest"} {
		held, err := remote.Digest(t.Context(), image+tag)
		require.NoError(t, err)
		require.Equal(t, first, held)
	}
}

func TestTwoImagesNeverShareOneVersion(t *testing.T) {
	remote, publishes, image := emptyRegistry(t)

	require.ErrorIs(t, publishes(imageOf(t, "one"), imageOf(t, "two")), errPublicImage)

	held, err := remote.Held(t.Context(), image+":v0.50.0")
	require.NoError(t, err)
	require.Empty(t, held, "nothing was pushed")
}
