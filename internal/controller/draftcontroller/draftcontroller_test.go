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

package draftcontroller_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
)

const (
	repo = "o/r"
	tag  = "v0.2.0"
)

type answer func(g *fakeGitHub, w http.ResponseWriter, release *githubadapter.Release, name string, content []byte)

type fakeGitHub struct {
	t          *testing.T
	mu         sync.Mutex
	server     *httptest.Server
	releases   []*githubadapter.Release
	nextID     int64
	answers    []answer
	lists      []int
	hideAssets int
	created    int
	uploaded   []string
	deleted    []string
}

func newFakeGitHub(t *testing.T, releases ...*githubadapter.Release) *fakeGitHub {
	t.Helper()

	g := &fakeGitHub{t: t, releases: releases, nextID: 1000}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/releases", g.listReleases)
	mux.HandleFunc("POST /repos/o/r/releases", g.createRelease)
	mux.HandleFunc("GET /repos/o/r/releases/{id}/assets", g.listAssets)
	mux.HandleFunc("DELETE /repos/o/r/releases/assets/{id}", g.deleteAsset)
	mux.HandleFunc("POST /upload/{id}", g.upload)

	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(g.server.Close)

	for _, release := range releases {
		release.UploadURL = g.uploadURL(release.ID)
	}

	return g
}

func (g *fakeGitHub) uploadURL(id int64) string {
	return fmt.Sprintf("%s/upload/%d{?name,label}", g.server.URL, id)
}

func (g *fakeGitHub) release(r *http.Request) *githubadapter.Release {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	assert.NoError(g.t, err)

	at := slices.IndexFunc(g.releases, func(release *githubadapter.Release) bool { return release.ID == id })
	if !assert.GreaterOrEqual(g.t, at, 0, "the release %d does not exist", id) {
		return &githubadapter.Release{}
	}

	return g.releases[at]
}

func writePage[T any](g *fakeGitHub, w http.ResponseWriter, r *http.Request, all []T) {
	size, err := strconv.Atoi(r.URL.Query().Get("per_page"))
	assert.NoError(g.t, err)

	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	assert.NoError(g.t, err)

	from := min((page-1)*size, len(all))
	_ = json.NewEncoder(w).Encode(all[from:min(from+size, len(all))])
}

func (g *fakeGitHub) listReleases(w http.ResponseWriter, r *http.Request) {
	writePage(g, w, r, g.releases)
}

func (g *fakeGitHub) listAssets(w http.ResponseWriter, r *http.Request) {
	if len(g.lists) > 0 {
		status := g.lists[0]
		g.lists = g.lists[1:]
		w.WriteHeader(status)

		return
	}

	if g.hideAssets > 0 {
		g.hideAssets--
		_, _ = w.Write([]byte("[]"))

		return
	}

	writePage(g, w, r, g.release(r).Assets)
}

func (g *fakeGitHub) createRelease(w http.ResponseWriter, _ *http.Request) {
	g.created++
	g.nextID++
	release := &githubadapter.Release{ID: g.nextID, TagName: tag, Draft: true, UploadURL: g.uploadURL(g.nextID)}
	g.releases = append(g.releases, release)
	_ = json.NewEncoder(w).Encode(release)
}

func (g *fakeGitHub) deleteAsset(w http.ResponseWriter, r *http.Request) {
	for _, release := range g.releases {
		for at, asset := range release.Assets {
			if strconv.FormatInt(asset.ID, 10) != r.PathValue("id") {
				continue
			}

			assert.True(g.t, release.Draft, "a published release never loses a file")

			g.deleted = append(g.deleted, asset.Name)
			release.Assets = slices.Delete(release.Assets, at, at+1)

			w.WriteHeader(http.StatusNoContent)

			return
		}
	}

	w.WriteHeader(http.StatusNotFound)
}

func (g *fakeGitHub) upload(w http.ResponseWriter, r *http.Request) {
	release := g.release(r)
	assert.True(g.t, release.Draft, "a published release never gets a file")

	content, err := io.ReadAll(r.Body)
	assert.NoError(g.t, err)

	name := r.URL.Query().Get("name")
	g.uploaded = append(g.uploaded, name)

	next := accept
	if len(g.answers) > 0 {
		next = g.answers[0]
		g.answers = g.answers[1:]
	}

	next(g, w, release, name, content)
}

func (g *fakeGitHub) store(release *githubadapter.Release, name, state string, content []byte) {
	g.nextID++
	release.Assets = append(release.Assets, asset(g.nextID, name, state, content))
}

func asset(id int64, name, state string, content []byte) githubadapter.Asset {
	held := githubadapter.Asset{ID: id, Name: name, State: state, Size: int64(len(content))}
	if state == githubadapter.StateUploaded {
		held.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(content))
	}

	return held
}

func accept(g *fakeGitHub, w http.ResponseWriter, release *githubadapter.Release, name string, content []byte) {
	if slices.ContainsFunc(release.Assets, func(asset githubadapter.Asset) bool { return asset.Name == name }) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[{"resource":"ReleaseAsset","code":"already_exists","field":"name"}]}`))

		return
	}

	g.store(release, name, githubadapter.StateUploaded, content)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(release.Assets[len(release.Assets)-1])
}

func status(code int) answer {
	return func(_ *fakeGitHub, w http.ResponseWriter, _ *githubadapter.Release, _ string, _ []byte) {
		w.WriteHeader(code)
	}
}

func breakTheConnection(g *fakeGitHub, w http.ResponseWriter, _ *githubadapter.Release, _ string, _ []byte) {
	connection, _, err := http.NewResponseController(w).Hijack()
	if assert.NoError(g.t, err) {
		_ = connection.Close()
	}
}

func keepHalfAFile(g *fakeGitHub, w http.ResponseWriter, release *githubadapter.Release, name string, _ []byte) {
	g.store(release, name, "starter", nil)
	w.WriteHeader(http.StatusBadGateway)
}

func keepTheWholeFileButSay502(g *fakeGitHub, w http.ResponseWriter, release *githubadapter.Release, name string, content []byte) {
	g.store(release, name, githubadapter.StateUploaded, content)
	w.WriteHeader(http.StatusBadGateway)
}

type run struct {
	t      *testing.T
	github *fakeGitHub
	files  []draftcontroller.File
	waits  []time.Duration
	lines  []string
}

func (r *run) again(ctx context.Context) (githubadapter.Release, error) {
	drafts := draftcontroller.New(
		githubadapter.New(r.github.server.Client(), r.github.server.URL, "pat"),
		func(wait time.Duration) { r.waits = append(r.waits, wait) },
		func(format string, values ...any) { r.lines = append(r.lines, fmt.Sprintf(format, values...)) },
	)

	draft, err := drafts.Open(ctx, repo, tag, r.files)
	if err != nil {
		return githubadapter.Release{}, err
	}

	return drafts.Fill(ctx, repo, draft, r.files)
}

func (r *run) holdsEveryFile(release githubadapter.Release) {
	r.t.Helper()

	at := slices.IndexFunc(r.github.releases, func(held *githubadapter.Release) bool { return held.ID == release.ID })
	require.GreaterOrEqual(r.t, at, 0)

	held := map[string]string{}
	for _, asset := range r.github.releases[at].Assets {
		require.Equal(r.t, githubadapter.StateUploaded, asset.State)
		held[asset.Name] = asset.Digest
	}

	want := map[string]string{}
	for _, file := range r.files {
		want[file.Name] = "sha256:" + file.Digest
	}

	require.Equal(r.t, want, held)
}

func filesOf(t *testing.T, contents map[string]string) []draftcontroller.File {
	t.Helper()

	directory := t.TempDir()

	var files []draftcontroller.File

	for name, content := range contents {
		path := filepath.Join(directory, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

		files = append(files, draftcontroller.File{
			Path: path, Name: name, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), Size: int64(len(content)),
		})
	}

	slices.SortFunc(files, func(left, right draftcontroller.File) int { return compare(left.Name, right.Name) })

	return files
}

func compare(left, right string) int {
	if left < right {
		return -1
	}

	return 1
}

func oneFile(t *testing.T, answers ...answer) *run {
	t.Helper()

	github := newFakeGitHub(t)
	github.answers = answers

	return &run{t: t, github: github, files: filesOf(t, map[string]string{"tool": "bytes"})}
}

func TestAnUploadThatFailsOnceGetsASecondTryAndOneLogLine(t *testing.T) {
	t.Parallel()

	for name, failure := range map[string]struct {
		answer  answer
		deleted []string
		uploads int
	}{
		"status 502":                      {answer: status(http.StatusBadGateway), uploads: 2},
		"status 599":                      {answer: status(599), uploads: 2},
		"a broken connection":             {answer: breakTheConnection, uploads: 2},
		"status 502 and half a file":      {answer: keepHalfAFile, deleted: []string{"tool"}, uploads: 2},
		"status 502 and yet a whole file": {answer: keepTheWholeFileButSay502, uploads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := oneFile(t, failure.answer)

			release, err := r.again(t.Context())
			require.NoError(t, err)
			r.holdsEveryFile(release)
			require.Len(t, r.github.uploaded, failure.uploads)
			require.Equal(t, failure.deleted, r.github.deleted)
			require.Equal(t, []time.Duration{2 * time.Second}, r.waits)
			require.Len(t, r.lines, 1)
			require.Contains(t, r.lines[0], "try 1 of 5 for the file tool failed, the next try starts in 2s: ")
		})
	}
}

func TestAnUploadThatAlwaysFailsStopsAfterFiveTriesWithDoubledWaits(t *testing.T) {
	t.Parallel()

	r := oneFile(t, slices.Repeat([]answer{keepHalfAFile}, 9)...)

	_, err := r.again(t.Context())
	require.ErrorContains(t, err, "status 502")
	require.ErrorContains(t, err, "All 5 tries failed, and the next run continues with the draft 1001")
	require.Len(t, r.github.uploaded, 5)
	require.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}, r.waits)
	require.Len(t, r.lines, 4)
}

func TestAStatusFrom400To499StopsAtOnce(t *testing.T) {
	t.Parallel()

	for _, code := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity, 499} {
		r := oneFile(t, status(code))

		_, err := r.again(t.Context())
		require.Error(t, err)
		require.Len(t, r.github.uploaded, 1)
		require.Empty(t, r.waits)
	}
}

func TestATakenNameOnTheFirstTryStopsAtOnce(t *testing.T) {
	t.Parallel()

	r := oneFile(t)
	r.files = append(r.files, r.files[0])

	_, err := r.again(t.Context())
	require.ErrorContains(t, err, "already_exists")
	require.Empty(t, r.waits)
}

func TestHalfAFileThatGitHubListsTooLateGetsDeletedOnTheNextTry(t *testing.T) {
	t.Parallel()

	r := oneFile(t, keepHalfAFile)
	r.github.hideAssets = 1

	release, err := r.again(t.Context())
	require.NoError(t, err)
	r.holdsEveryFile(release)
	require.Equal(t, []string{"tool"}, r.github.deleted)
	require.Len(t, r.lines, 2)
}

func TestAListOfFilesThatFailsCountsAsAFailedTry(t *testing.T) {
	t.Parallel()

	r := oneFile(t, status(http.StatusBadGateway))
	r.github.lists = []int{http.StatusServiceUnavailable}

	release, err := r.again(t.Context())
	require.NoError(t, err)
	r.holdsEveryFile(release)
	require.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second}, r.waits)
}

func TestACanceledRunGetsNoFurtherTry(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	r := oneFile(t, func(_ *fakeGitHub, w http.ResponseWriter, _ *githubadapter.Release, _ string, _ []byte) {
		cancel()
		w.WriteHeader(http.StatusBadGateway)
	})

	_, err := r.again(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, r.github.uploaded, 1)
}

func TestARepeatedRunContinuesWithItsDraftAndUploadsOnlyMissingOrDifferentFiles(t *testing.T) {
	t.Parallel()

	r := oneFile(t, append([]answer{accept, accept}, slices.Repeat([]answer{keepHalfAFile}, 5)...)...)
	r.files = filesOf(t, map[string]string{"a": "first", "b": "second", "c": "third", "d": "fourth"})

	_, err := r.again(t.Context())
	require.Error(t, err)
	require.Equal(t, []string{"a", "b", "c", "c", "c", "c", "c"}, r.github.uploaded)

	r.github.uploaded, r.github.deleted, r.lines = nil, nil, nil
	r.files = filesOf(t, map[string]string{"a": "first", "b": "SECOND", "c": "third", "d": "fourth"})

	release, err := r.again(t.Context())
	require.NoError(t, err)
	r.holdsEveryFile(release)
	require.Equal(t, 1, r.github.created, "the repeated run makes no second draft")
	require.Equal(t, []string{"b", "c", "d"}, r.github.uploaded)
	require.Equal(t, []string{"b", "c"}, r.github.deleted)
	require.Equal(t, []string{"continuing with the unfinished draft 1001 of the release v0.2.0 in o/r, which holds 1 of 4 files"}, r.lines)
}

func TestAFileStaysOnlyWhenStateSizeAndDigestFit(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		change  func(held *githubadapter.Asset)
		uploads int
	}{
		"nothing differs":    {change: func(*githubadapter.Asset) {}},
		"the state differs":  {change: func(held *githubadapter.Asset) { held.State = "open" }, uploads: 1},
		"the size differs":   {change: func(held *githubadapter.Asset) { held.Size++ }, uploads: 1},
		"the digest differs": {change: func(held *githubadapter.Asset) { held.Digest = "sha256:other" }, uploads: 1},
		"no digest exists":   {change: func(held *githubadapter.Asset) { held.Digest = "" }, uploads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held := asset(70, "tool", githubadapter.StateUploaded, []byte("bytes"))
			test.change(&held)

			r := oneFile(t)
			r.github = newFakeGitHub(t, &githubadapter.Release{ID: 7, TagName: tag, Draft: true, Assets: []githubadapter.Asset{held}})

			release, err := r.again(t.Context())
			require.NoError(t, err)
			r.holdsEveryFile(release)
			require.Len(t, r.github.uploaded, test.uploads)
			require.Len(t, r.github.deleted, test.uploads)
		})
	}
}

func TestADraftWithMoreFilesThanOnePageHoldsAllOfThem(t *testing.T) {
	t.Parallel()

	contents := map[string]string{}
	for at := range 181 {
		contents[fmt.Sprintf("tool-%03d", at)] = strconv.Itoa(at)
	}

	r := oneFile(t)
	r.files = filesOf(t, contents)

	_, err := r.again(t.Context())
	require.NoError(t, err)
	require.Len(t, r.github.uploaded, 181)

	_, err = r.again(t.Context())
	require.NoError(t, err)
	require.Len(t, r.github.uploaded, 181, "the second run uploads nothing")
}

func TestSeveralDraftsOfOneVersionStopTheRunAndNothingChanges(t *testing.T) {
	t.Parallel()

	r := oneFile(t)
	r.github = newFakeGitHub(t,
		&githubadapter.Release{ID: 7, TagName: tag, Draft: true, HTMLURL: "http://releases/seven"},
		&githubadapter.Release{ID: 8, TagName: "v0.1.0", Draft: true, HTMLURL: "http://releases/eight"},
		&githubadapter.Release{ID: 9, TagName: tag, Draft: true, HTMLURL: "http://releases/nine", Assets: []githubadapter.Asset{
			asset(90, "a", githubadapter.StateUploaded, []byte("x")),
			asset(91, "b", githubadapter.StateUploaded, []byte("y")),
		}},
	)

	_, err := r.again(t.Context())
	require.EqualError(t, err, "o/r has 2 drafts of the release v0.2.0: "+
		"7 with 0 files at http://releases/seven, 9 with 2 files at http://releases/nine. "+
		"Keep the draft with the most files, delete the others on GitHub, and start the run again")
	require.Zero(t, r.github.created)
	require.Empty(t, r.github.uploaded)
	require.Empty(t, r.github.deleted)
	require.Len(t, r.github.releases, 3)
}

func TestADraftWithAFileOfNobodyStopsTheRun(t *testing.T) {
	t.Parallel()

	r := oneFile(t)
	r.github = newFakeGitHub(t, &githubadapter.Release{
		ID: 7, TagName: tag, Draft: true, Assets: []githubadapter.Asset{asset(70, "stranger", githubadapter.StateUploaded, []byte("x"))},
	})

	_, err := r.again(t.Context())
	require.ErrorContains(t, err, "the draft 7 of the release v0.2.0 in o/r holds the file stranger, which this release does not have")
	require.Empty(t, r.github.uploaded)
	require.Empty(t, r.github.deleted)
}

func TestOtherReleasesStayAsTheyAre(t *testing.T) {
	t.Parallel()

	r := oneFile(t)
	r.github = newFakeGitHub(t,
		&githubadapter.Release{ID: 7, TagName: "v0.1.0", Draft: true},
		&githubadapter.Release{ID: 8, TagName: tag, Assets: []githubadapter.Asset{asset(80, "tool", "starter", nil)}},
	)

	release, err := r.again(t.Context())
	require.NoError(t, err)
	require.Equal(t, int64(1001), release.ID)
	require.Empty(t, r.github.releases[0].Assets)
	require.Equal(t, []githubadapter.Asset{asset(80, "tool", "starter", nil)}, r.github.releases[1].Assets)
}
