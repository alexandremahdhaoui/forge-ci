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
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
	"github.com/stretchr/testify/require"
)

// The engine reads every asset off disk itself, and its working directory is
// nobody's to promise. While the root is absolute the joins mean one place.
// The moment it is relative they mean whatever directory the process is in,
// and the release fails on a file that is sitting on disk - at the last step,
// after the build and publish stages passed and the tags are already cut.
//
// `forge-ci apply --root .` is the form the operator runbook prints, so this
// was reachable by following the documentation.
func TestAssetsResolveAbsolutelyWhateverTheRootLooksLike(t *testing.T) {
	root := t.TempDir()

	member := filepath.Join(root, "forge-ci", "build", "bin")
	require.NoError(t, os.MkdirAll(member, 0o750))

	binary := filepath.Join(member, "ci-artifact-release_linux_amd64")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o600))

	// The release directory a sibling of the member, which is the shape
	// that makes a relative join resolve into the wrong tree.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "forge-self-factory"), 0o750))

	upload := artifactcontroller.Upload{
		Path:  filepath.Join("forge-ci", "build", "bin", "ci-artifact-release_linux_amd64"),
		Asset: "ci-artifact-release_linux_amd64", Name: "ci-artifact-release", OS: "linux", Arch: "amd64",
	}

	cwd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(root))

	t.Cleanup(func() { _ = os.Chdir(cwd) })

	for name, given := range map[string]string{
		"an absolute root": root,
		"a dot root":       ".",
		"a trailing slash": root + "/",
	} {
		t.Run(name, func(t *testing.T) {
			assets, _, err := stageAssets(given, []artifactcontroller.Upload{upload}, "abc", registrytypes.Release{}, signing{})
			require.NoError(t, err)
			require.NotEmpty(t, assets)

			for _, a := range assets {
				require.True(t, filepath.IsAbs(a.Path),
					"the working directory is nobody's to promise, so %q resolves against the wrong tree", a.Path)
				require.FileExists(t, a.Path)
			}

			require.Equal(t, "ci-artifact-release_linux_amd64", assets[0].Name,
				"the asset travels under the name the plan composed")
		})
	}
}

func TestAnAbsoluteUploadIgnoresTheRoot(t *testing.T) {
	// An artifact record may already carry an absolute path. The root says
	// nothing about it and must not be prepended.
	dir := t.TempDir()
	binary := filepath.Join(dir, "already-absolute")
	require.NoError(t, os.WriteFile(binary, []byte("x"), 0o600))

	require.Equal(t, binary, resolveUpload("/somewhere/else", binary))
}

// The prefix reached the engine on the wire and was dropped at the boundary,
// so a factory that set one would have tagged every member with the bare
// version and collided with the other factory's line. A wire field nobody
// maps is a field that does nothing, and nothing in the type system says so.
func TestEveryWireFieldReachesTheController(t *testing.T) {
	in := ArtifactInput{
		Revision:  "abc123",
		Version:   "v0.50.0",
		TagPrefix: "forge",
		Repos:     map[string]string{"golden-go": "def456"},
		Spec:      map[string]any{"root": "."},
	}

	artifacts, err := toArtifacts(in.Artifacts)
	require.NoError(t, err)

	mapped := citypes.ArtifactInput{
		Revision:  in.Revision,
		Version:   in.Version,
		TagPrefix: in.TagPrefix,
		Repos:     in.Repos,
		Artifacts: artifacts,
		Spec:      in.Spec,
	}

	plan, err := artifactcontroller.New().Plan(mapped)
	require.NoError(t, err)
	require.Equal(t, "forge-v0.50.0", plan.TagName,
		"the prefix must survive the wire boundary, or a factory that sets one tags the bare version")
}
