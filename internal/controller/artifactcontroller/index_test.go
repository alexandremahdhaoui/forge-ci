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

package artifactcontroller_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

func upload(path, name, os, arch string) artifactcontroller.Upload {
	return artifactcontroller.Upload{
		Path: path, Asset: artifactcontroller.AssetName(name, os, arch), Name: name, OS: os, Arch: arch,
	}
}

func TestBuildIndexGroupsUploadsByTheirRecordedPlatform(t *testing.T) {
	t.Parallel()

	raw, err := artifactcontroller.BuildIndex(
		"abc123def456", "2026-08-26T00:00:00Z",
		registrytypes.Release{Tag: "dist-abc123def456"},
		[]artifactcontroller.UploadDigest{
			{Upload: upload("/w/m/build/dist/alpha_linux_amd64", "alpha", "linux", "amd64"), Digest: "aa", Size: 10},
			{Upload: upload("/w/m/build/dist/alpha_linux_arm64", "alpha", "linux", "arm64"), Digest: "bb", Size: 11},
			{Upload: upload("/w/m/build/dist/beta-tool_linux_amd64", "beta-tool", "linux", "amd64"), Digest: "cc", Size: 12},
			{Upload: artifactcontroller.Upload{Path: "/w/m/build/bin/plain", Asset: "plain"}, Digest: "dd", Size: 13},
		}, nil)
	require.NoError(t, err)

	var index registrytypes.Index
	require.NoError(t, json.Unmarshal(raw, &index))

	assert.Equal(t, "abc123def456", index.Revision)
	assert.Equal(t, "dist-abc123def456", index.Release.Tag)
	require.Len(t, index.Tools, 2)

	alpha := index.Tools[0]
	assert.Equal(t, "alpha", alpha.Name)
	assert.Equal(t, "sha256:aa", alpha.Platforms["linux/amd64"].Digest)
	assert.Equal(t, "alpha_linux_amd64", alpha.Platforms["linux/amd64"].Asset)
	assert.Equal(t, "sha256:bb", alpha.Platforms["linux/arm64"].Digest)

	assert.Equal(t, "beta-tool", index.Tools[1].Name)
}

func TestBuildIndexRefusesAmbiguityAndClaims(t *testing.T) {
	t.Parallel()

	_, err := artifactcontroller.BuildIndex("abc", "",
		registrytypes.Release{},
		[]artifactcontroller.UploadDigest{
			{Upload: upload("x_linux_amd64", "x", "linux", "amd64"), Digest: "aa"},
			{Upload: upload("sub/x_linux_amd64", "x", "linux", "amd64"), Digest: "bb"},
		}, nil)
	require.ErrorContains(t, err, "two binaries for linux/amd64")

	_, err = artifactcontroller.BuildIndex("abc", "",
		registrytypes.Release{},
		[]artifactcontroller.UploadDigest{{Upload: upload("x_linux_amd64", "x", "linux", "amd64")}}, nil)
	require.ErrorContains(t, err, "no digest")

	_, err = artifactcontroller.BuildIndex("", "", registrytypes.Release{}, nil, nil)
	require.ErrorIs(t, err, artifactcontroller.ErrRevision)

	_, err = artifactcontroller.BuildIndex("abc", "", registrytypes.Release{}, nil, []registrytypes.Engine{
		{Name: "x", Address: "github.com/o/a/cmd/x"},
		{Name: "x", Address: "github.com/o/b/cmd/x"},
	})
	require.ErrorContains(t, err, "two engines have the name x: github.com/o/a/cmd/x and github.com/o/b/cmd/x")
}
