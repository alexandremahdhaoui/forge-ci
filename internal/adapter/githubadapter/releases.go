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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	StateUploaded = "uploaded"

	entriesOfAPage = 100
)

type Release struct {
	ID        int64   `json:"id"`
	TagName   string  `json:"tag_name"`
	Assets    []Asset `json:"assets"`
	Draft     bool    `json:"draft"`
	HTMLURL   string  `json:"html_url"`
	UploadURL string  `json:"upload_url"`
}

type Asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func everyPage[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	all := []T{}

	for page := 1; ; page++ {
		var held []T
		if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s?per_page=%d&page=%d", path, entriesOfAPage, page), nil, &held); err != nil {
			return nil, err
		}

		all = append(all, held...)

		if len(held) < entriesOfAPage {
			return all, nil
		}
	}
}

func (c *Client) Releases(ctx context.Context, repo string) ([]Release, error) {
	newestFirst, err := everyPage[Release](ctx, c, "/repos/"+repo+"/releases")
	if err != nil {
		return nil, fmt.Errorf("reading the releases of %q: %w", repo, err)
	}

	return newestFirst, nil
}

func (c *Client) Assets(ctx context.Context, repo string, release int64) ([]Asset, error) {
	assets, err := everyPage[Asset](ctx, c, fmt.Sprintf("/repos/%s/releases/%d/assets", repo, release))
	if err != nil {
		return nil, fmt.Errorf("reading the files of release %d in %q: %w", release, repo, err)
	}

	return assets, nil
}

func (c *Client) DeleteAsset(ctx context.Context, repo string, id int64) error {
	err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/repos/%s/releases/assets/%d", repo, id), nil, nil)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("deleting the file %d of a draft in %q: %w", id, repo, err)
	}

	return nil
}

func (c *Client) ReleaseByTag(ctx context.Context, repo, tag string) (Release, bool, error) {
	var out Release

	err := c.do(ctx, http.MethodGet,
		fmt.Sprintf("/repos/%s/releases/tags/%s", repo, url.PathEscape(tag)), nil, &out)
	if errors.Is(err, ErrNotFound) {
		return Release{}, false, nil
	}

	if err != nil {
		return Release{}, false, fmt.Errorf("reading release %q in %q: %w", tag, repo, err)
	}

	return out, true, nil
}

func (c *Client) CreateDraftRelease(ctx context.Context, repo, tag string) (Release, error) {
	in := map[string]any{"tag_name": tag, "draft": true, "generate_release_notes": true}

	var out Release

	if err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/releases", in, &out); err != nil {
		return Release{}, fmt.Errorf("creating draft release %q in %q: %w", tag, repo, err)
	}

	return out, nil
}

func (c *Client) PublishRelease(ctx context.Context, repo string, id int64) (Release, error) {
	in := map[string]any{"draft": false}

	var out Release

	if err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/releases/%d", repo, id), in, &out); err != nil {
		return Release{}, fmt.Errorf("publishing release %d in %q: %w", id, repo, err)
	}

	return out, nil
}

func (c *Client) UploadAsset(ctx context.Context, uploadURL, file, name string) error {
	if i := strings.Index(uploadURL, "{"); i >= 0 {
		uploadURL = uploadURL[:i]
	}

	if uploadURL == "" {
		return errors.New("attaching an asset: the release answered no upload URL")
	}

	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return fmt.Errorf("attaching %s: %w", file, err)
	}

	if name == "" {
		name = filepath.Base(file)
	}

	target := uploadURL + "?name=" + url.QueryEscape(name)

	var stored Asset

	if err := c.send(ctx, http.MethodPost, target, "application/octet-stream", data, &stored); err != nil {
		return fmt.Errorf("attaching %s: %w", file, err)
	}

	if stored.Name != name {
		return fmt.Errorf("attaching %s: GitHub changed the name %q to %q, so nobody finds the file under its name. Give the file a name that GitHub keeps, and remove the changed file from the draft",
			file, name, stored.Name)
	}

	return nil
}
