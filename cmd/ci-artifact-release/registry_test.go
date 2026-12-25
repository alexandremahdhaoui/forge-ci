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
	"crypto/x509"
	"encoding/pem"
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

const (
	home    = "alexandremahdhaoui/forge-self-factory"
	version = "v0.99.0"
)

var filesOfTheWorkspace = map[string]string{
	"m/forge.yaml":                           "factory:\n  module: github.com/o/m\nbuild:\n  - src: ./cmd/tool\n  - src: ./cmd/without-program\n",
	"m/cmd/tool/forge-dev.yaml":              "kind: builder\n",
	"m/cmd/without-program/forge-dev.yaml":   "kind: mcp-server\n",
	"elsewhere/forge.yaml":                   "factory:\n  module: github.com/o/elsewhere\nbuild:\n  - src: ./cmd/elsewhere\n",
	"elsewhere/cmd/elsewhere/forge-dev.yaml": "kind: builder\n",
}

type toolchainRelease struct {
	t    *testing.T
	root string
	in   citypes.ArtifactInput
	git  *gitadaptermock.MockGit
	api  *githubadaptermock.MockAPI
}

func releaseOfTheToolchain(t *testing.T, keys ...registrytest.Key) toolchainRelease {
	t.Helper()

	root, in := releaseRoot(t, true)
	in.Version = version
	in.Spec["repo"] = home

	for name, content := range filesOfTheWorkspace {
		file := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	}

	var known string
	for _, key := range keys {
		known += key.PublicPEM
	}

	previous := publicKeysOfForge
	publicKeysOfForge = func() ([]ed25519.PublicKey, error) { return engineregistry.ParsePublicKeys([]byte(known)) }
	t.Cleanup(func() { publicKeysOfForge = previous })

	return toolchainRelease{t: t, root: root, in: in, git: gitadaptermock.NewMockGit(t), api: githubadaptermock.NewMockAPI(t)}
}

func (r toolchainRelease) readsGitHub(newestFirst ...githubadapter.Release) toolchainRelease {
	r.git.EXPECT().HasRemote(mock.Anything, r.root+"/m").Return(true, nil).Maybe()
	r.git.EXPECT().RemoteTagAt(mock.Anything, r.root+"/m", version).Return("", false, nil).Maybe()
	r.api.EXPECT().ReleaseByTag(mock.Anything, home, version).Return(githubadapter.Release{}, false, nil).Maybe()
	r.api.EXPECT().Releases(mock.Anything, home).Return(newestFirst, nil).Maybe()
	r.api.EXPECT().IsPrivate(mock.Anything, home).Return(false, nil).Maybe()
	r.api.EXPECT().IsPrivate(mock.Anything, "o/m").Return(false, nil).Maybe()

	return r
}

func (r toolchainRelease) publish() (citypes.ArtifactOutput, error) {
	return publish(r.t.Context(), artifactcontroller.New(), r.git, r.api, r.in)
}

func (r toolchainRelease) writesTheRegistry() string {
	r.t.Helper()

	out, err := r.publish()
	require.NoError(r.t, err)
	require.False(r.t, out.Published)
	require.Empty(r.t, out.URL)
	require.Contains(r.t, out.Reason, "waits for its signature")

	return filepath.Join(r.root, citypes.RegistryFile)
}

func sign(t *testing.T, file string, key registrytest.Key) {
	t.Helper()

	index, err := os.ReadFile(file)
	require.NoError(t, err)

	block, _ := pem.Decode([]byte(key.Private))
	private, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file+".sig", ed25519.Sign(private.(ed25519.PrivateKey), index), 0o600))
}

var releaseBefore = unsigned(engineregistry.LastReleaseWithoutRegistry)

func unsigned(tag string) githubadapter.Release {
	return githubadapter.Release{TagName: tag, Assets: []githubadapter.Asset{{Name: "index.json"}}}
}

func signed(tag string) githubadapter.Release {
	return githubadapter.Release{TagName: tag, Assets: []githubadapter.Asset{{Name: "index.json"}, {Name: "index.json.sig"}}}
}

func TestAReleaseOfTheToolchainWritesTheRegistryThenPublishesItWithItsSignature(t *testing.T) {
	key := registrytest.NewKey(t)
	release := releaseOfTheToolchain(t, key).readsGitHub(releaseBefore)
	sign(t, release.writesTheRegistry(), key)

	mirror := t.TempDir()
	release.git.EXPECT().Tag(mock.Anything, release.root+"/m", version, "sha-m").Return(nil).Once()
	release.api.EXPECT().CreateDraftRelease(mock.Anything, home, version).Return(githubadapter.Release{ID: 9, UploadURL: "http://up"}, nil).Once()
	release.api.EXPECT().UploadAsset(mock.Anything, "http://up", mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _, file, name string) error {
			content, err := os.ReadFile(file)
			require.NoError(t, err)

			return os.WriteFile(filepath.Join(mirror, name), content, 0o600)
		}).Times(3)
	release.api.EXPECT().PublishRelease(mock.Anything, home, int64(9)).Return(githubadapter.Release{ID: 9}, nil).Once()

	out, err := release.publish()
	require.NoError(t, err)
	require.True(t, out.Published)

	allowlisttest.Allow(t, "github.com/o")

	reader := engineregistry.Reader{Address: engineregistry.Toolchain, Cache: t.TempDir(), Store: t.TempDir(), Mirror: mirror, Keys: key.PublicKeys}
	index, err := reader.Read(t.Context(), version)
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

func TestASignatureThatProvesNothingPublishesNothing(t *testing.T) {
	newest, old := registrytest.NewKey(t), registrytest.NewKey(t)

	for name, broken := range map[string]struct {
		change func(t *testing.T, root, registry string)
		want   string
	}{
		"a wrong key": {
			change: func(t *testing.T, _, registry string) { sign(t, registry, registrytest.NewKey(t)) },
			want:   "The private key in the secret fits no public key in pkg/engineregistry/public-keys.pem of forge",
		},
		"an old key": {
			change: func(t *testing.T, _, registry string) { sign(t, registry, old) },
			want:   "an old key signed the registry. The newest public key stands first",
		},
		"a program that changed after the signature": {
			change: func(t *testing.T, root, registry string) {
				sign(t, registry, newest)
				require.NoError(t, os.WriteFile(filepath.Join(root, "m/build/dist/tool_linux_amd64"), []byte("other"), 0o600))
			},
			want: "somebody changed one of them after the signature",
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := releaseOfTheToolchain(t, newest, old).readsGitHub(releaseBefore)
			broken.change(t, release.root, release.writesTheRegistry())

			_, err := release.publish()
			require.ErrorContains(t, err, broken.want)
		})
	}
}

func TestASignedRegistryOfAnotherRevisionGetsReplacedAndNeverPublished(t *testing.T) {
	key := registrytest.NewKey(t)
	release := releaseOfTheToolchain(t, key).readsGitHub(releaseBefore)
	registry := release.writesTheRegistry()
	sign(t, registry, key)

	release.in.Revision = "another"
	release.writesTheRegistry()
	require.NoFileExists(t, registry+".sig")
}

func TestAReleaseThatNoForgeCouldReadWritesNothing(t *testing.T) {
	key := registrytest.NewKey(t)

	for name, broken := range map[string]struct {
		change   func(t *testing.T, release *toolchainRelease)
		releases []githubadapter.Release
		want     string
	}{
		"a version for which forge asks no registry": {
			change: func(_ *testing.T, release *toolchainRelease) {
				release.in.Version = engineregistry.LastReleaseWithoutRegistry
			},
			want: "forge never asks the release " + engineregistry.LastReleaseWithoutRegistry + " for a registry",
		},
		"a release without a signature came after the last expected one": {
			change:   func(*testing.T, *toolchainRelease) {},
			releases: []githubadapter.Release{unsigned("v0.98.0"), releaseBefore},
			want:     "Write v0.98.0 to LastReleaseWithoutRegistry in pkg/engineregistry/reader.go of forge",
		},
		"a release without a signature came after a signed one": {
			change:   func(*testing.T, *toolchainRelease) {},
			releases: []githubadapter.Release{unsigned("v0.98.0"), signed("v0.97.0"), releaseBefore},
			want:     "Delete the release v0.98.0 on GitHub, because a signed release exists already and must keep its registry",
		},
		"a release without a signature stands before a signed one": {
			change:   func(*testing.T, *toolchainRelease) {},
			releases: []githubadapter.Release{signed("v0.98.0"), unsigned("v0.97.0"), releaseBefore},
			want:     "Delete the release v0.97.0 on GitHub",
		},
		"forge knows no key at all": {
			change: func(*testing.T, *toolchainRelease) {
				publicKeysOfForge = func() ([]ed25519.PublicKey, error) { return nil, engineregistry.ErrNoKey }
			},
			want: "Add the public key to pkg/engineregistry/public-keys.pem of forge",
		},
		"an engine has a broken declaration": {
			change: func(t *testing.T, release *toolchainRelease) {
				require.NoError(t, os.WriteFile(filepath.Join(release.root, "m/cmd/tool/forge-dev.yaml"), []byte("kind: ["), 0o600))
			},
			want: "listing the engines of m",
		},
		"a program comes from another repository than its engine": {
			change: func(t *testing.T, release *toolchainRelease) {
				program := filepath.Join("other", "without-program_linux_amd64")
				require.NoError(t, os.MkdirAll(filepath.Join(release.root, "other"), 0o750))
				require.NoError(t, os.WriteFile(filepath.Join(release.root, program), []byte("stranger"), 0o600))
				release.in.Artifacts = append(release.in.Artifacts, forge.Artifact{Name: "without-program", Type: "binary", OS: "linux", Arch: "amd64", Location: program})
			},
			want: "the program without-program comes from the repository other, and the engine github.com/o/m/cmd/without-program stands in m",
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := releaseOfTheToolchain(t, key).readsGitHub(broken.releases...)
			broken.change(t, &release)

			_, err := release.publish()
			require.ErrorContains(t, err, broken.want)
			require.NoFileExists(t, filepath.Join(release.root, citypes.RegistryFile))
		})
	}
}

func TestAReleaseAfterASignedReleaseGoesOn(t *testing.T) {
	draft := unsigned("v0.98.1")
	draft.Draft = true

	releaseOfTheToolchain(t, registrytest.NewKey(t)).readsGitHub(draft, signed("v0.98.0"), releaseBefore).writesTheRegistry()
}

func TestASignedDraftIsNoReleaseThatMustKeepItsRegistry(t *testing.T) {
	draft := signed("v0.98.1")
	draft.Draft = true

	require.ErrorContains(t,
		refuseAnUnsignedReleaseBefore(t.Context(), releaseOfTheToolchain(t).readsGitHub(draft, unsigned("v0.98.0"), releaseBefore).api, home),
		"Write v0.98.0 to LastReleaseWithoutRegistry")
}

func TestAPublicReleaseNeverNamesAnEngineOfAPrivateRepository(t *testing.T) {
	release := releaseOfTheToolchain(t, registrytest.NewKey(t))
	release.api.EXPECT().IsPrivate(mock.Anything, "o/m").Return(true, nil).Once()
	release.readsGitHub(releaseBefore)

	_, err := release.publish()
	require.ErrorContains(t, err, "the repository of the engine tool is private")
	require.NoFileExists(t, filepath.Join(release.root, citypes.RegistryFile))
}
