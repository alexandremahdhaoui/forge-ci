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

package draftcontroller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
)

const (
	tries     = 5
	firstWait = 2 * time.Second
)

type File struct {
	Path   string
	Name   string
	Digest string
	Size   int64
}

type Draft struct {
	tag     string
	release githubadapter.Release
	exists  bool
	held    []githubadapter.Asset
}

type Controller struct {
	api   githubadapter.API
	sleep func(time.Duration)
	log   func(format string, values ...any)
}

func New(api githubadapter.API, sleep func(time.Duration), log func(format string, values ...any)) *Controller {
	return &Controller{api: api, sleep: sleep, log: log}
}

func (c *Controller) Open(ctx context.Context, repo, tag string, files []File) (Draft, error) {
	releases, err := c.api.Releases(ctx, repo)
	if err != nil {
		return Draft{}, err
	}

	drafts := []githubadapter.Release{}

	for _, release := range releases {
		if release.Draft && release.TagName == tag {
			drafts = append(drafts, release)
		}
	}

	switch len(drafts) {
	case 0:
		return Draft{tag: tag}, nil
	case 1:
		return c.unfinished(ctx, repo, drafts[0], files)
	default:
		return Draft{}, fmt.Errorf("%s has %d drafts of the release %s: %s. Keep the draft with the most files, delete the others on GitHub, and start the run again",
			repo, len(drafts), tag, namesOf(drafts))
	}
}

func (c *Controller) unfinished(ctx context.Context, repo string, release githubadapter.Release, files []File) (Draft, error) {
	held, err := c.api.Assets(ctx, repo, release.ID)
	if err != nil {
		return Draft{}, err
	}

	if len(files) == 0 && len(held) > 0 {
		return Draft{}, fmt.Errorf("the draft %d of the release %s in %s holds %d files, and this run attaches none. Let the pipeline that made the draft finish the release",
			release.ID, release.TagName, repo, len(held))
	}

	finished := 0

	for _, asset := range held {
		at := slices.IndexFunc(files, func(file File) bool { return file.Name == asset.Name })
		if at < 0 {
			return Draft{}, fmt.Errorf("the draft %d of the release %s in %s holds the file %s, which this release does not have. Remove the file from the draft on GitHub, and start the run again",
				release.ID, release.TagName, repo, asset.Name)
		}

		if isTheSame(asset, files[at]) {
			finished++
		}
	}

	c.log("continuing with the unfinished draft %d of the release %s in %s, which holds %d of %d files", release.ID, release.TagName, repo, finished, len(files))

	return Draft{tag: release.TagName, release: release, exists: true, held: held}, nil
}

func (c *Controller) Fill(ctx context.Context, repo string, draft Draft, files []File) (githubadapter.Release, error) {
	if !draft.exists {
		release, err := c.api.CreateDraftRelease(ctx, repo, draft.tag)
		if err != nil {
			return githubadapter.Release{}, err
		}

		draft.release = release
	}

	for _, file := range files {
		if err := c.attach(ctx, repo, draft, file); err != nil {
			return githubadapter.Release{}, err
		}
	}

	return draft.release, nil
}

func (c *Controller) attach(ctx context.Context, repo string, draft Draft, file File) error {
	var err error

	held, wait := draft.held, firstWait

	for try := 1; ; try++ {
		if try > 1 {
			held, err = c.api.Assets(ctx, repo, draft.release.ID)
		}

		if err == nil {
			err = c.put(ctx, repo, draft.release, file, held)
		}

		isHalfOfTheTryBefore := try > 1 && githubadapter.IsNameTaken(err)

		switch {
		case err == nil:
			return nil
		case !githubadapter.MayPass(err) && !isHalfOfTheTryBefore:
			return err
		case try == tries:
			return fmt.Errorf("%w. All %d tries failed, and the next run continues with the draft %d", err, tries, draft.release.ID)
		}

		c.log("try %d of %d for the file %s failed, the next try starts in %s: %v", try, tries, file.Name, wait, err)
		c.sleep(wait)

		wait *= 2
	}
}

func (c *Controller) put(ctx context.Context, repo string, release githubadapter.Release, file File, held []githubadapter.Asset) error {
	at := slices.IndexFunc(held, func(asset githubadapter.Asset) bool { return asset.Name == file.Name })

	if at >= 0 && isTheSame(held[at], file) {
		return nil
	}

	if at >= 0 {
		if err := c.api.DeleteAsset(ctx, repo, held[at].ID); err != nil {
			return err
		}
	}

	return c.api.UploadAsset(ctx, release.UploadURL, file.Path, file.Name)
}

func isTheSame(asset githubadapter.Asset, file File) bool {
	return asset.State == githubadapter.StateUploaded && asset.Size == file.Size && asset.Digest == "sha256:"+file.Digest
}

func namesOf(drafts []githubadapter.Release) string {
	names := []string{}
	for _, draft := range drafts {
		names = append(names, fmt.Sprintf("%d with %d files at %s", draft.ID, len(draft.Assets), draft.HTMLURL))
	}

	return strings.Join(names, ", ")
}
