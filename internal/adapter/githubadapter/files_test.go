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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/stretchr/testify/require"
)

func filesOf(t *testing.T, answers map[string]string) (map[string][]byte, error) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, found := answers[r.URL.String()]
		if !found {
			w.WriteHeader(http.StatusNotFound)
		}

		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)

	return githubadapter.New(srv.Client(), srv.URL, "pat").FilesNamed(t.Context(), "o/r", "abc", "forge-ci.yaml")
}

func TestFilesNamedReadsEveryFileOfThisNameAtTheCommit(t *testing.T) {
	t.Parallel()

	files, err := filesOf(t, map[string]string{
		"/repos/o/r/git/trees/abc?recursive=1": `{"tree":[
			{"path":"workspace","type":"tree","sha":"0"},
			{"path":"workspace/forge-ci.yaml","type":"blob","sha":"1"},
			{"path":"not-forge-ci.yaml","type":"blob","sha":"2"}]}`,
		"/repos/o/r/git/blobs/1": `{"encoding":"base64","content":"bmFt\nZTogYQ==\n"}`,
	})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"workspace/forge-ci.yaml": []byte("name: a")}, files)
}

func TestFilesNamedRefusesWhatGitHubDoesNotAnswerCompletely(t *testing.T) {
	t.Parallel()

	for want, answers := range map[string]map[string]string{
		`listing the files of "o/r" at the commit abc`: {},
		"GitHub returned only a part of the list":      {"/repos/o/r/git/trees/abc?recursive=1": `{"tree":[],"truncated":true}`},
		`reading forge-ci.yaml of "o/r"`:               {"/repos/o/r/git/trees/abc?recursive=1": `{"tree":[{"path":"forge-ci.yaml","type":"blob","sha":"1"}]}`},
	} {
		_, err := filesOf(t, answers)
		require.ErrorContains(t, err, want)
	}
}
