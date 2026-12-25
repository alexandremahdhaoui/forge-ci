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

package githubadapter

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path"
)

func (c *Client) FilesNamed(ctx context.Context, repo, commit, name string) (map[string][]byte, error) {
	var listed struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}

	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/git/trees/%s?recursive=1", repo, url.PathEscape(commit)), nil, &listed); err != nil {
		return nil, fmt.Errorf("listing the files of %q at the commit %s: %w", repo, commit, err)
	}

	if listed.Truncated {
		return nil, fmt.Errorf("listing the files of %q at the commit %s: GitHub returned only a part of the list", repo, commit)
	}

	files := map[string][]byte{}

	for _, file := range listed.Tree {
		if file.Type != "blob" || path.Base(file.Path) != name {
			continue
		}

		var blob struct {
			Content []byte `json:"content"`
		}

		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/git/blobs/%s", repo, file.SHA), nil, &blob); err != nil {
			return nil, fmt.Errorf("reading %s of %q at the commit %s: %w", file.Path, repo, commit, err)
		}

		files[file.Path] = blob.Content
	}

	return files, nil
}
