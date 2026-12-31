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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/githubadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func releaseRoot(t *testing.T, withAsset bool) (string, citypes.ArtifactInput) {
	t.Helper()

	root := t.TempDir()
	rel := filepath.Join("m", "build", "dist", "tool_linux_amd64")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "m", "build", "dist"), 0o750))

	if withAsset {
		require.NoError(t, os.WriteFile(filepath.Join(root, rel), []byte("bytes"), 0o600))
	}

	return root, citypes.ArtifactInput{
		Revision:  "abc123",
		Version:   "v0.2.0",
		Repos:     map[string]string{"m": "sha-m"},
		Artifacts: []forge.Artifact{{Name: "tool", Type: "binary", OS: "linux", Arch: "amd64", Location: rel}},
		Spec:      map[string]any{"repo": "o/r", "root": root},
	}
}

func TestTheWritesHappenInAnOrderACrashCannotHalve(t *testing.T) {
	root, in := releaseRoot(t, true)
	dir := root + "/m"

	var order []string

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("", false, nil).Once()
	git.EXPECT().Tag(mock.Anything, dir, "v0.2.0", "sha-m").
		Run(func(context.Context, string, string, string) { order = append(order, "tag") }).Return(nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().Releases(mock.Anything, "o/r").Return(nil, nil).Once()
	api.EXPECT().CreateDraftRelease(mock.Anything, "o/r", "v0.2.0").
		Run(func(context.Context, string, string) { order = append(order, "draft") }).
		Return(githubadapter.Release{ID: 9, Draft: true, UploadURL: "http://up/{?name}"}, nil).Once()
	api.EXPECT().UploadAsset(mock.Anything, "http://up/{?name}", mock.Anything, mock.Anything).
		Run(func(context.Context, string, string, string) { order = append(order, "upload") }).Return(nil).Times(2)
	api.EXPECT().PublishRelease(mock.Anything, "o/r", int64(9)).
		Run(func(context.Context, string, int64) { order = append(order, "publish") }).
		Return(githubadapter.Release{ID: 9, HTMLURL: "http://rel/v0.2.0"}, nil).Once()

	out, err := publish(context.Background(), artifactcontroller.New(), git, api, in)
	require.NoError(t, err)
	require.True(t, out.Published)
	require.Equal(t, "http://rel/v0.2.0", out.URL)
	require.Equal(t, []string{"m"}, out.Tagged)
	require.Contains(t, out.Index, `"tool"`, "the staged index comes back so the core can record it")
	require.Equal(t, []string{"draft", "upload", "upload", "tag", "publish"}, order)
}

func TestARepeatedReleaseCompletesAndPublishesTheDraftOfTheStoppedRun(t *testing.T) {
	root, in := releaseRoot(t, true)
	dir := root + "/m"

	digest, size, err := fsadapter.Digest(filepath.Join(root, in.Artifacts[0].Location))
	require.NoError(t, err)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("sha-m", true, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().Releases(mock.Anything, "o/r").
		Return([]githubadapter.Release{{ID: 9, TagName: "v0.2.0", Draft: true, UploadURL: "http://up"}}, nil).Once()
	api.EXPECT().Assets(mock.Anything, "o/r", int64(9)).Return([]githubadapter.Asset{
		{ID: 90, Name: "tool_linux_amd64", State: githubadapter.StateUploaded, Size: size, Digest: "sha256:" + digest},
		{ID: 91, Name: "index.json", State: githubadapter.StateUploaded, Size: 1, Digest: "sha256:before"},
	}, nil).Once()
	api.EXPECT().DeleteAsset(mock.Anything, "o/r", int64(91)).Return(nil).Once()
	api.EXPECT().UploadAsset(mock.Anything, "http://up", mock.Anything, "index.json").Return(nil).Once()
	api.EXPECT().PublishRelease(mock.Anything, "o/r", int64(9)).
		Return(githubadapter.Release{ID: 9, HTMLURL: "http://rel/v0.2.0"}, nil).Once()

	out, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.NoError(t, err)
	require.True(t, out.Published)
	require.Empty(t, out.Tagged, "the stopped run pushed the tag already")
}

func TestTwoDraftsOfOneVersionTagNothingAndPublishNothing(t *testing.T) {
	root, in := releaseRoot(t, true)
	dir := root + "/m"

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("", false, nil).Once()

	draft := githubadapter.Release{ID: 9, TagName: "v0.2.0", Draft: true}

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().Releases(mock.Anything, "o/r").Return([]githubadapter.Release{draft, draft}, nil).Once()

	_, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.ErrorContains(t, err, "releasing v0.2.0: o/r has 2 drafts of the release v0.2.0")
}

func TestAMissingAssetTagsNothing(t *testing.T) {
	root, in := releaseRoot(t, false)
	dir := root + "/m"

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("", false, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{}, false, nil).Once()

	_, err := publish(context.Background(), artifactcontroller.New(), git, api, in)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool_linux_amd64")
}

func TestAFileThatThePublicReleaseDoesNotHoldGetsItsNameInTheLog(t *testing.T) {
	root, in := releaseRoot(t, false)
	dir := root + "/m"

	var written bytes.Buffer

	log.SetOutput(&written)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("sha-m", true, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").
		Return(githubadapter.Release{
			HTMLURL: "http://rel/v0.2.0", TagName: "v0.2.0",
			Assets: []githubadapter.Asset{{Name: "index.json", Digest: "sha256:" + digestOf("the index")}},
		}, true, nil).Once()

	out, err := publish(context.Background(), artifactcontroller.New(), git, api, in)
	require.NoError(t, err)
	require.False(t, out.Published)
	require.Equal(t, "http://rel/v0.2.0", out.URL)
	require.Contains(t, out.Reason, "converged")
	require.Contains(t, written.String(), "the public release v0.2.0 does not hold the file tool_linux_amd64")
}

func TestAPublicFileThatIsNotOnThisDiskStopsTheComparisonWithItsName(t *testing.T) {
	root, in := releaseRoot(t, false)
	dir := root + "/m"

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("sha-m", true, nil).Once()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{
		Assets: []githubadapter.Asset{{Name: "tool_linux_amd64", Digest: "sha256:" + digestOf("bytes")}},
	}, true, nil).Once()

	_, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
	require.ErrorContains(t, err, "tool_linux_amd64")
}

func TestAPublicReleaseNeverGetsAnotherFile(t *testing.T) {
	for name, one := range map[string]struct {
		holds   string
		refuses bool
	}{
		"the same bytes": {holds: "bytes"},
		"other bytes":    {holds: "the bytes of the first build", refuses: true},
	} {
		t.Run(name, func(t *testing.T) {
			root, in := releaseRoot(t, true)
			dir := root + "/m"
			held, built := digestOf(one.holds), digestOf("bytes")

			git := gitadaptermock.NewMockGit(t)
			git.EXPECT().HasRemote(mock.Anything, dir).Return(true, nil).Once()
			git.EXPECT().RemoteTagAt(mock.Anything, dir, "v0.2.0").Return("sha-m", true, nil).Once()

			api := githubadaptermock.NewMockAPI(t)
			api.EXPECT().ReleaseByTag(mock.Anything, "o/r", "v0.2.0").Return(githubadapter.Release{
				HTMLURL: "http://rel/v0.2.0",
				Assets: []githubadapter.Asset{
					{Name: "tool_linux_amd64", Digest: "sha256:" + held},
					{Name: "index.json", Digest: "sha256:" + digestOf("an index with the time of the first run")},
				},
			}, true, nil).Once()

			out, err := publish(t.Context(), artifactcontroller.New(), git, api, in)
			if !one.refuses {
				require.NoError(t, err)
				require.Contains(t, out.Reason, "converged")

				return
			}

			require.ErrorIs(t, err, errPublicRelease)
			require.ErrorContains(t, err, "tool_linux_amd64: the release holds the digest "+held+", this run built "+built)
			require.NotContains(t, err.Error(), "index.json")
		})
	}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}
