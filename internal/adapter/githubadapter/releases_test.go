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

package githubadapter_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestItUploadsToTheHostTheReleaseNamesAndNeverToTheAPIBase(t *testing.T) {
	t.Parallel()

	var (
		gotPath string
		gotBody []byte
		gotType string
	)

	uploads := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.String()
		gotType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)

		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"a-tool_linux_amd64"}`))
	}))
	defer uploads.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/repos/o/r/releases", r.URL.Path)

		var in map[string]any

		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		assert.Equal(t, "v0.2.0", in["tag_name"])
		assert.Equal(t, true, in["generate_release_notes"])
		assert.Equal(t, true, in["draft"], "the first write of a release is a draft nobody can consume")

		_, _ = fmt.Fprintf(w, `{"html_url":"http://releases/1","upload_url":"%s/assets{?name,label}"}`, uploads.URL)
	}))
	defer api.Close()

	client := githubadapter.New(api.Client(), api.URL, "pat")

	release, err := client.CreateDraftRelease(context.Background(), "o/r", "v0.2.0")
	require.NoError(t, err)
	require.Equal(t, "http://releases/1", release.HTMLURL)

	file := filepath.Join(t.TempDir(), "a-tool_linux_amd64")
	require.NoError(t, os.WriteFile(file, []byte("payload"), 0o600))

	require.NoError(t, client.UploadAsset(context.Background(), release.UploadURL, file, ""))

	assert.Equal(t, "/assets?name=a-tool_linux_amd64", gotPath,
		"the RFC 6570 template is trimmed at the brace and the name is the file's own, or GitHub attaches an asset nobody can find by name")
	assert.Equal(t, "application/octet-stream", gotType)
	assert.Equal(t, "payload", string(gotBody))
}

func TestAFileWhoseNameGitHubChangesIsRefusedWithBothNames(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"name":"my.tool"}`))
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "tool")
	require.NoError(t, os.WriteFile(file, []byte("payload"), 0o600))

	err := githubadapter.New(srv.Client(), srv.URL, "pat").UploadAsset(t.Context(), srv.URL, file, "my tool")
	require.ErrorContains(t, err, `GitHub changed the name "my tool" to "my.tool"`)
	require.False(t, githubadapter.MayPass(err))
}

func TestOnlyAnAnswerThatBreaksOnTheWayGetsANewTry(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		answer  string
		breaks  bool
		mayPass bool
	}{
		"the connection breaks before the answer": {breaks: true, mayPass: true},
		"the connection breaks inside the answer": {answer: `{"name":`, breaks: true, mayPass: true},
		"a complete answer is no JSON":            {answer: `{"name":`},
		"a complete answer is empty":              {},
	} {
		for _, http2 := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, HTTP 2 is %t", name, http2), func(t *testing.T) {
				t.Parallel()

				srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http2, r.ProtoMajor == 2)

					_, _ = io.Copy(io.Discard, r.Body)

					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(test.answer))

					if test.breaks {
						_ = http.NewResponseController(w).Flush()
						panic(http.ErrAbortHandler)
					}
				}))
				srv.EnableHTTP2 = http2
				srv.StartTLS()
				t.Cleanup(srv.Close)

				file := filepath.Join(t.TempDir(), "tool")
				require.NoError(t, os.WriteFile(file, []byte("payload"), 0o600))

				err := githubadapter.New(srv.Client(), srv.URL, "pat").UploadAsset(t.Context(), srv.URL, file, "tool")
				require.Error(t, err)
				require.Equal(t, test.mayPass, githubadapter.MayPass(err), "%v", err)
			})
		}
	}
}

func TestUploadRefusesAReleaseThatAnsweredNoURL(t *testing.T) {
	t.Parallel()

	err := githubadapter.New(nil, "http://unused", "pat").
		UploadAsset(context.Background(), "", "unused", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no upload URL")
}

func TestIsPrivateReadsTheVisibilityAndRefusesAnAnswerWithoutIt(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/private":
			_, _ = w.Write([]byte(`{"private":true}`))
		case "/repos/o/public":
			_, _ = w.Write([]byte(`{"private":false}`))
		case "/repos/o/silent":
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := githubadapter.New(srv.Client(), srv.URL, "pat")

	private, err := client.IsPrivate(t.Context(), "o/private")
	require.NoError(t, err)
	assert.True(t, private)

	private, err = client.IsPrivate(t.Context(), "o/public")
	require.NoError(t, err)
	assert.False(t, private)

	_, err = client.IsPrivate(t.Context(), "o/silent")
	require.ErrorContains(t, err, "the answer does not say it")

	_, err = client.IsPrivate(t.Context(), "o/absent")
	require.ErrorIs(t, err, githubadapter.ErrNotFound)
}

func TestTheReleasesNameTheirTagsAndTheirFiles(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/repos/o/r/releases?per_page=100&page=1", r.URL.String())
		_, _ = w.Write([]byte(`[{"tag_name":"v0.2.0","draft":true},{"tag_name":"v0.1.0","assets":[{"name":"index.json"},{"name":"index.json.sig"}]}]`))
	}))
	defer srv.Close()

	releases, err := githubadapter.New(srv.Client(), srv.URL, "pat").Releases(t.Context(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, []githubadapter.Release{
		{TagName: "v0.2.0", Draft: true},
		{TagName: "v0.1.0", Assets: []githubadapter.Asset{{Name: "index.json"}, {Name: "index.json.sig"}}},
	}, releases)
}

func TestTheFilesOfAReleaseComeFromEveryPageWithStateSizeAndDigest(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/repos/o/r/releases/7/assets", r.URL.Path)

		switch r.URL.Query().Get("page") {
		case "1":
			_ = json.NewEncoder(w).Encode(make([]githubadapter.Asset, 100))
		case "2":
			_, _ = w.Write([]byte(`[{"id":5,"name":"half","state":"starter","size":0,"digest":null},{"id":6,"name":"whole","state":"uploaded","size":3,"digest":"sha256:ab"}]`))
		default:
			t.Errorf("no further page is expected: %s", r.URL)
		}
	}))
	defer srv.Close()

	assets, err := githubadapter.New(srv.Client(), srv.URL, "pat").Assets(t.Context(), "o/r", 7)
	require.NoError(t, err)
	require.Len(t, assets, 102)
	assert.Equal(t, []githubadapter.Asset{
		{ID: 5, Name: "half", State: "starter"},
		{ID: 6, Name: "whole", State: githubadapter.StateUploaded, Size: 3, Digest: "sha256:ab"},
	}, assets[100:])
}

func TestDeletingAFileThatIsGoneAlreadyIsNoError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)

		switch r.URL.Path {
		case "/repos/o/r/releases/assets/1":
			w.WriteHeader(http.StatusNoContent)
		case "/repos/o/r/releases/assets/2":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()

	client := githubadapter.New(srv.Client(), srv.URL, "pat")
	require.NoError(t, client.DeleteAsset(t.Context(), "o/r", 1))
	require.NoError(t, client.DeleteAsset(t.Context(), "o/r", 2))
	require.ErrorContains(t, client.DeleteAsset(t.Context(), "o/r", 3), "deleting the file 3 of a draft in \"o/r\": status 403")
}

func TestOnlyABrokenServerAndABrokenConnectionMayPass(t *testing.T) {
	t.Parallel()

	for _, passing := range []error{
		&githubadapter.StatusError{Status: 500},
		&githubadapter.StatusError{Status: 599},
		fmt.Errorf("attaching: %w", &url.Error{Op: "Post", Err: io.EOF}),
		&net.OpError{Op: "read", Err: syscall.ECONNRESET},
	} {
		assert.True(t, githubadapter.MayPass(passing), "%v", passing)
	}

	for _, lasting := range []error{
		nil,
		os.ErrNotExist,
		githubadapter.ErrNotFound,
		&githubadapter.StatusError{Status: 499},
		&githubadapter.StatusError{Status: 600},
		&url.Error{Op: "Post", Err: context.Canceled},
		&url.Error{Op: "Post", Err: context.DeadlineExceeded},
	} {
		assert.False(t, githubadapter.MayPass(lasting), "%v", lasting)
	}
}

func TestReleaseByTagAnswersAbsentRatherThanFailingBecauseAFirstPublishHasNoRelease(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, found, err := githubadapter.New(srv.Client(), srv.URL, "pat").
		ReleaseByTag(context.Background(), "o/r", "v0.2.0")
	require.NoError(t, err)
	assert.False(t, found)
}
