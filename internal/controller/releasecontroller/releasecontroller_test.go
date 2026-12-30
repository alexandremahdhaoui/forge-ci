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

package releasecontroller_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/gitadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/githubadaptermock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

const (
	dir  = "a-repo"
	repo = "o/r"
	tag  = "v0.2.0"
	sha  = "abc123"
)

func command(git gitadapter.Git, api githubadapter.API) *releasecontroller.Controller {
	silent := func(string, ...any) {}

	return releasecontroller.New(git, api, draftcontroller.New(api, time.Sleep, silent))
}

func aPushedTag(t *testing.T) *gitadaptermock.MockGit {
	t.Helper()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return(sha, true, nil).Once()

	return git
}

func unpublished(t *testing.T, drafts ...githubadapter.Release) *githubadaptermock.MockAPI {
	t.Helper()

	api := unsignedReleases(t)
	api.EXPECT().ReleaseByTag(context.Background(), repo, tag).
		Return(githubadapter.Release{}, false, nil).Once()
	api.EXPECT().Releases(context.Background(), repo).Return(drafts, nil).Once()

	return api
}

func TestARepeatedCommandPublishesTheDraftOfTheRunThatFailedInItsLastStep(t *testing.T) {
	t.Parallel()

	first := unpublished(t)
	first.EXPECT().CreateDraftRelease(context.Background(), repo, tag).
		Return(githubadapter.Release{ID: 7, TagName: tag, Draft: true}, nil).Once()
	first.EXPECT().PublishRelease(context.Background(), repo, int64(7)).
		Return(githubadapter.Release{}, errBoom).Once()

	_, err := command(aPushedTag(t), first).Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)

	second := unpublished(t,
		githubadapter.Release{ID: 6, TagName: "v0.1.0", Draft: true},
		githubadapter.Release{ID: 7, TagName: tag, Draft: true})
	second.EXPECT().Assets(context.Background(), repo, int64(7)).Return(nil, nil).Once()
	second.EXPECT().PublishRelease(context.Background(), repo, int64(7)).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, nil).Once()

	report, err := command(aPushedTag(t), second).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.True(t, report.Published)
	assert.Equal(t, "http://releases/1", report.URL)
}

func noTag(t *testing.T) *gitadaptermock.MockGit {
	t.Helper()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("", false, nil).Once()

	return git
}

func TestADraftWithFilesStopsTheCommandBeforeItWritesTheTag(t *testing.T) {
	t.Parallel()

	api := unpublished(t, githubadapter.Release{ID: 7, TagName: tag, Draft: true})
	api.EXPECT().Assets(context.Background(), repo, int64(7)).
		Return([]githubadapter.Asset{{ID: 1, Name: "forge_linux_amd64"}, {ID: 2, Name: "index.json"}}, nil).Once()

	report, err := command(noTag(t), api).Publish(context.Background(), dir, repo, tag, sha)
	require.EqualError(t, err, "publishing v0.2.0: the draft 7 of the release v0.2.0 in o/r holds 2 files, and this run attaches none. "+
		"Let the pipeline that made the draft finish the release")
	assert.Empty(t, report)
}

func TestTwoDraftsOfOneReleaseStopTheCommandBeforeItWritesTheTag(t *testing.T) {
	t.Parallel()

	api := unpublished(t,
		githubadapter.Release{ID: 7, TagName: tag, Draft: true},
		githubadapter.Release{ID: 8, TagName: tag, Draft: true})

	report, err := command(noTag(t), api).Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorContains(t, err, "o/r has 2 drafts of the release v0.2.0")
	assert.Empty(t, report)
}

func TestItTagsAndPublishes(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("", false, nil).Once()
	git.EXPECT().Tag(context.Background(), dir, tag, sha).Return(nil).Once()

	api := unpublished(t)
	api.EXPECT().CreateDraftRelease(context.Background(), repo, tag).
		Return(githubadapter.Release{ID: 7, Draft: true}, nil).Once()
	api.EXPECT().PublishRelease(context.Background(), repo, int64(7)).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, nil).Once()

	report, err := command(git, api).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.True(t, report.Tagged)
	assert.True(t, report.Published)
	assert.Equal(t, "http://releases/1", report.URL)
}

func TestItPublishesATagThatAlreadyExists(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return(sha, true, nil).Once()

	api := unpublished(t)
	api.EXPECT().CreateDraftRelease(context.Background(), repo, tag).
		Return(githubadapter.Release{ID: 7, Draft: true}, nil).Once()
	api.EXPECT().PublishRelease(context.Background(), repo, int64(7)).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, nil).Once()

	report, err := command(git, api).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.False(t, report.Tagged)
	assert.True(t, report.Published)
}

func TestALocalOnlyTagIsFinishedNotRefused(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("", false, nil).Once()
	git.EXPECT().Tag(context.Background(), dir, tag, sha).Return(nil).Once()

	api := unsignedReleases(t)
	api.EXPECT().ReleaseByTag(context.Background(), repo, tag).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, true, nil).Once()

	report, err := command(git, api).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.True(t, report.Tagged)
	assert.False(t, report.Published)
}

func TestItIsQuietWhenBothHalvesAlreadyExist(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return(sha, true, nil).Once()

	api := unsignedReleases(t)
	api.EXPECT().ReleaseByTag(context.Background(), repo, tag).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, true, nil).Once()

	report, err := command(git, api).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.False(t, report.Tagged)
	assert.False(t, report.Published)
	assert.Equal(t, "http://releases/1", report.URL)
}

func TestItRefusesToRepointATag(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("999999", true, nil).Once()

	_, err := command(git, unsignedReleases(t)).
		Publish(context.Background(), dir, repo, tag, sha)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "999999")
	assert.Contains(t, err.Error(), sha)
	assert.Contains(t, err.Error(), "never moved")
}

func TestAnUnreadableRemoteIsNeverAbsent(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("", false, errBoom).Once()

	_, err := command(git, unsignedReleases(t)).
		Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)
}

func TestACheckoutWithNoOriginStillTags(t *testing.T) {
	t.Parallel()

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(false, nil).Once()
	git.EXPECT().Tag(context.Background(), dir, tag, sha).Return(nil).Once()

	api := unsignedReleases(t)
	api.EXPECT().ReleaseByTag(context.Background(), repo, tag).
		Return(githubadapter.Release{HTMLURL: "http://releases/1"}, true, nil).Once()

	report, err := command(git, api).Publish(context.Background(), dir, repo, tag, sha)
	require.NoError(t, err)
	assert.True(t, report.Tagged)
}

func TestItRefusesWithoutARepoTagOrSHA(t *testing.T) {
	t.Parallel()

	c := command(gitadaptermock.NewMockGit(t), unsignedReleases(t))

	_, err := c.Publish(context.Background(), dir, "  ", tag, sha)
	require.ErrorIs(t, err, releasecontroller.ErrRepo)

	_, err = c.Publish(context.Background(), dir, repo, "  ", sha)
	require.ErrorIs(t, err, releasecontroller.ErrTag)

	_, err = c.Publish(context.Background(), dir, repo, tag, "  ")
	require.ErrorIs(t, err, releasecontroller.ErrSHA)
}

func pipelineOf(released string) []byte {
	return []byte(strings.ReplaceAll(`
name: demo
managers:
  - alias: local
    engine: forge://x/cmd/m
engines:
  - alias: st
    type: state
    engine: forge://x/cmd/s
    manager: local
  - alias: actions
    type: compute
    engine: forge://x/cmd/c
    manager: local
    spec:
      repo: o/pipeline
      workflows:
        - name: ci
          signature:
            stage: index
            secret: KEY
  - alias: publish
    type: artifact
    engine: forge://x/cmd/r
    manager: local
    spec:
      repo: RELEASED
state: st
targets:
  - alias: build
    binary: forge
stages:
  - name: build
    substages:
      - name: default
        engine: actions
        targets:
          - build
  - name: index
    substages:
      - name: registry
        engine: publish
        uses:
          - build/default
  - name: release
    substages:
      - name: default
        engine: publish
        uses:
          - build/default
`, "RELEASED", released))
}

func holding(t *testing.T, repo string, files map[string][]byte, err error) *githubadaptermock.MockAPI {
	t.Helper()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().FilesNamed(context.Background(), repo, sha, "forge-ci.yaml").Return(files, err).Maybe()
	api.EXPECT().FilesNamed(context.Background(), repo, "HEAD", "forge-ci.yaml").Return(files, err).Maybe()

	return api
}

func TestAnOldCommitWithoutTheSignatureIsRefusedWhenTheNewestCommitDeclaresIt(t *testing.T) {
	t.Parallel()

	api := githubadaptermock.NewMockAPI(t)
	api.EXPECT().FilesNamed(context.Background(), repo, sha, "forge-ci.yaml").
		Return(map[string][]byte{"workspace/forge-ci.yaml": pipelineOf("o/another")}, nil).Once()
	api.EXPECT().FilesNamed(context.Background(), repo, "HEAD", "forge-ci.yaml").
		Return(map[string][]byte{"workspace/forge-ci.yaml": pipelineOf(repo)}, nil).Once()

	_, err := command(gitadaptermock.NewMockGit(t), api).Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, releasecontroller.ErrSigned)
	require.ErrorContains(t, err, "at the commit HEAD declares the signature")
}

func unsignedReleases(t *testing.T) *githubadaptermock.MockAPI {
	t.Helper()

	return holding(t, repo, map[string][]byte{"workspace/forge-ci.yaml": pipelineOf("o/another")}, nil)
}

func TestTheReleasedCommitSaysThatThePipelineSignsAndNothingGetsWritten(t *testing.T) {
	t.Parallel()

	for _, spelled := range []string{repo, "O/R"} {
		api := holding(t, spelled, map[string][]byte{
			"example/forge-ci.yaml":   pipelineOf("o/another"),
			"workspace/forge-ci.yaml": pipelineOf(repo),
		}, nil)

		_, err := command(gitadaptermock.NewMockGit(t), api).Publish(context.Background(), dir, spelled, tag, sha)
		require.ErrorIs(t, err, releasecontroller.ErrSigned)
		require.ErrorContains(t, err, "workspace/forge-ci.yaml at the commit abc123 declares the signature")
	}
}

func TestACommitWithoutAReadableDeclarationIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()

	for want, api := range map[string]*githubadaptermock.MockAPI{
		"o/r holds no forge-ci.yaml at the commit abc123":  holding(t, repo, nil, nil),
		"reading whether its releases need a signature":    holding(t, repo, nil, errBoom),
		"workspace/forge-ci.yaml at the commit abc123: re": holding(t, repo, map[string][]byte{"workspace/forge-ci.yaml": []byte("nam: a")}, nil),
	} {
		_, err := command(gitadaptermock.NewMockGit(t), api).Publish(context.Background(), dir, repo, tag, sha)
		require.ErrorContains(t, err, want)
	}
}

func TestItReportsAFailureFromEitherHalf(t *testing.T) {
	t.Parallel()

	remoteless := gitadaptermock.NewMockGit(t)
	remoteless.EXPECT().HasRemote(context.Background(), dir).Return(false, errBoom).Once()

	_, err := command(remoteless, unsignedReleases(t)).
		Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)

	tagging := gitadaptermock.NewMockGit(t)
	tagging.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	tagging.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return("", false, nil).Once()
	tagging.EXPECT().Tag(context.Background(), dir, tag, sha).Return(errBoom).Once()

	_, err = command(tagging, unpublished(t)).
		Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)

	git := gitadaptermock.NewMockGit(t)
	git.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return(sha, true, nil).Once()

	reader := unsignedReleases(t)
	reader.EXPECT().ReleaseByTag(context.Background(), repo, tag).
		Return(githubadapter.Release{}, false, errBoom).Once()

	_, err = command(git, reader).Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)

	git2 := gitadaptermock.NewMockGit(t)
	git2.EXPECT().HasRemote(context.Background(), dir).Return(true, nil).Once()
	git2.EXPECT().RemoteTagAt(context.Background(), dir, tag).Return(sha, true, nil).Once()

	creator := unpublished(t)
	creator.EXPECT().CreateDraftRelease(context.Background(), repo, tag).
		Return(githubadapter.Release{}, errBoom).Once()

	_, err = command(git2, creator).Publish(context.Background(), dir, repo, tag, sha)
	require.ErrorIs(t, err, errBoom)
}
