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
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/githubadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/allowlisttest"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

var filesOfTheWorkspace = map[string]string{
	"m/forge.yaml":                           "factory:\n  module: github.com/o/m\nbuild:\n  - src: ./cmd/tool\n  - src: ./cmd/without-program\n",
	"m/cmd/tool/forge-dev.yaml":              "kind: builder\n",
	"m/cmd/without-program/forge-dev.yaml":   "kind: mcp-server\n",
	"elsewhere/forge.yaml":                   "factory:\n  module: github.com/o/elsewhere\nbuild:\n  - src: ./cmd/elsewhere\n",
	"elsewhere/cmd/elsewhere/forge-dev.yaml": "kind: builder\n",
}

func signedReleaseRoot(t *testing.T, key registrytest.Key) (string, citypes.ArtifactInput) {
	t.Helper()

	root, in := releaseRoot(t, true)
	in.Version = "v0.60.0"
	in.Spec["signingKeyEnv"] = "TEST_REGISTRY_KEY"
	t.Setenv("TEST_REGISTRY_KEY", key.Private)

	for name, content := range filesOfTheWorkspace {
		file := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	}

	previous := publicKeysOfForge
	publicKeysOfForge = func() ([]ed25519.PublicKey, error) { return engineregistry.ParsePublicKeys([]byte(key.PublicPEM)) }
	t.Cleanup(func() { publicKeysOfForge = previous })

	return root, in
}

func TestASignedReleaseIsReadByForgeWithEveryEngineOfItsRepositories(t *testing.T) {
	key := registrytest.NewKey(t)
	root, in := signedReleaseRoot(t, key)
	dir := root + "/m"

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.60.0").Return("", false, nil).Once()
	git.EXPECT().Tag(mock.Anything, dir, "v0.60.0", "sha-m").Return(nil).Once()

	mirror := t.TempDir()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.60.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().IsPrivate(mock.Anything, "o/r").Return(false, nil).Once()
	api.EXPECT().IsPrivate(mock.Anything, "o/m").Return(false, nil).Once()
	api.EXPECT().CreateDraftRelease(mock.Anything, "o/r", "v0.60.0").Return(githubadapter.Release{ID: 9, UploadURL: "http://up"}, nil).Once()
	api.EXPECT().UploadAsset(mock.Anything, "http://up", mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _, file, name string) error {
			content, err := os.ReadFile(file)
			require.NoError(t, err)

			return os.WriteFile(filepath.Join(mirror, name), content, 0o600)
		}).Times(3)
	api.EXPECT().PublishRelease(mock.Anything, "o/r", int64(9)).Return(githubadapter.Release{ID: 9}, nil).Once()

	_, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.NoError(t, err)

	allowlisttest.Allow(t, "github.com/o")

	reader := engineregistry.Reader{Address: "github.com/o/r", Cache: t.TempDir(), Store: t.TempDir(), Mirror: mirror, Keys: key.PublicKeys}
	index, err := reader.Read(t.Context(), "v0.60.0")
	require.NoError(t, err)
	require.Len(t, index.Tools, 2, "an engine of a repository outside of the release stays out")

	tool, err := engineregistry.Find(index, "tool")
	require.NoError(t, err)
	require.Equal(t, "github.com/o/m/cmd/tool", tool.Address)

	program, released, err := reader.Program(t.Context(), index, tool, "linux/amd64")
	require.NoError(t, err)
	require.True(t, released)

	content, err := os.ReadFile(program)
	require.NoError(t, err)
	require.Equal(t, "bytes", string(content))

	compiled, err := engineregistry.Find(index, "without-program")
	require.NoError(t, err)
	require.Empty(t, compiled.Platforms)
}

func TestAReleaseThatCannotSignWritesNothing(t *testing.T) {
	key := registrytest.NewKey(t)

	for name, broken := range map[string]struct {
		change func(t *testing.T, root string)
		want   string
	}{
		"the secret is missing": {
			change: func(t *testing.T, _ string) { t.Setenv("TEST_REGISTRY_KEY", "") },
			want:   "the variable TEST_REGISTRY_KEY is empty, so nothing can sign the registry of engines",
		},
		"forge does not know the key": {
			change: func(t *testing.T, _ string) { t.Setenv("TEST_REGISTRY_KEY", registrytest.NewKey(t).Private) },
			want:   "this program does not know the public half of the private key",
		},
		"forge knows no key at all": {
			change: func(*testing.T, string) {
				publicKeysOfForge = func() ([]ed25519.PublicKey, error) { return nil, engineregistry.ErrNoKey }
			},
			want: "Add the public key to pkg/engineregistry/public-keys.pem of forge",
		},
		"an engine has a broken declaration": {
			change: func(t *testing.T, root string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, "m/cmd/tool/forge-dev.yaml"), []byte("kind: ["), 0o600))
			},
			want: "listing the engines of m",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, in := signedReleaseRoot(t, key)
			broken.change(t, root)

			_, err := publish(t.Context(), artifactcontroller.New(), gitadaptermock.NewMockGit(t), githubadaptermock.NewMockAPI(t), in)
			require.ErrorContains(t, err, broken.want)
			require.NotContains(t, err.Error(), "PRIVATE KEY")
		})
	}
}

func TestAPublicReleaseNeverNamesAnEngineOfAPrivateRepository(t *testing.T) {
	root, in := signedReleaseRoot(t, registrytest.NewKey(t))
	dir := root + "/m"

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.60.0").Return("", false, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.60.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().IsPrivate(mock.Anything, "o/r").Return(false, nil).Once()
	api.EXPECT().IsPrivate(mock.Anything, "o/m").Return(true, nil).Once()

	_, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.ErrorContains(t, err, "the repository of the engine tool is private")
}

func TestWithoutASigningKeyInTheSpecTheIndexNamesNoAddress(t *testing.T) {
	root, in := signedReleaseRoot(t, registrytest.NewKey(t))
	delete(in.Spec, "signingKeyEnv")

	sign, err := signingOf(in.Spec, root, in.Repos)
	require.NoError(t, err)
	require.Empty(t, sign)
}

func TestTheToolchainNeverReleasesWithoutASigningKeyInTheSpec(t *testing.T) {
	_, in := signedReleaseRoot(t, registrytest.NewKey(t))
	in.Spec["repo"] = "alexandremahdhaoui/forge-self-factory"
	delete(in.Spec, "signingKeyEnv")

	_, err := publish(t.Context(), artifactcontroller.New(), gitadaptermock.NewMockGit(t), githubadaptermock.NewMockAPI(t), in)
	require.ErrorContains(t, err, "forge reads the registry of engines from alexandremahdhaoui/forge-self-factory, and spec.signingKeyEnv is missing")
}

func TestASigningKeyThatIsNoTextIsRefused(t *testing.T) {
	root, in := signedReleaseRoot(t, registrytest.NewKey(t))

	for _, value := range []any{5, true, []any{"TEST_REGISTRY_KEY"}, "", nil} {
		in.Spec["signingKeyEnv"] = value

		_, err := signingOf(in.Spec, root, in.Repos)
		require.ErrorContains(t, err, "spec.signingKeyEnv must be the name of an environment variable")
	}
}

func TestTheProgramsThatTheReleaseStartsNeverSeeTheKey(t *testing.T) {
	root, in := signedReleaseRoot(t, registrytest.NewKey(t))

	_, err := signingOf(in.Spec, root, in.Repos)
	require.NoError(t, err)

	_, present := os.LookupEnv("TEST_REGISTRY_KEY")
	require.False(t, present)
}

func TestAProgramOfAnotherRepositoryNeverGetsTheAddressOfAnEngine(t *testing.T) {
	root, in := signedReleaseRoot(t, registrytest.NewKey(t))
	program := filepath.Join("other", "build", "dist", "without-program_linux_amd64")
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, program)), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, program), []byte("stranger"), 0o600))

	in.Artifacts = append(in.Artifacts, forge.Artifact{Name: "without-program", Type: "binary", OS: "linux", Arch: "amd64", Location: program})

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, mock.Anything).Return(false, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.60.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().IsPrivate(mock.Anything, mock.Anything).Return(false, nil).Times(2)

	_, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.ErrorContains(t, err, "the program without-program comes from the repository other, and the engine github.com/o/m/cmd/without-program stands in m")
}
