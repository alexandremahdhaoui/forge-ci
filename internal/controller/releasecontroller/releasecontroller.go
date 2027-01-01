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

package releasecontroller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

const newestCommit = "HEAD"

var (
	ErrRepo = errors.New("a release needs the repo to publish it in")
	ErrTag  = errors.New("a release needs the tag to publish")
	ErrSHA  = errors.New("a release needs the commit its tag points at")

	ErrSigned     = errors.New("the pipeline signs the registry of engines for every release of this repository, so only the pipeline releases it")
	ErrUndeclared = errors.New("nothing says whether the releases of this repository need a signature")
)

type Report struct {
	Tagged    bool
	Published bool
	URL       string
	Reason    string
}

type Publisher interface {
	Publish(ctx context.Context, dir, repo, tag, sha string) (Report, error)
}

type Controller struct {
	git    gitadapter.Git
	api    githubadapter.API
	drafts *draftcontroller.Controller
}

var _ Publisher = (*Controller)(nil)

func New(git gitadapter.Git, api githubadapter.API, drafts *draftcontroller.Controller) *Controller {
	return &Controller{git: git, api: api, drafts: drafts}
}

func (c *Controller) Publish(ctx context.Context, dir, repo, tag, sha string) (Report, error) {
	switch {
	case strings.TrimSpace(repo) == "":
		return Report{}, ErrRepo
	case strings.TrimSpace(tag) == "":
		return Report{}, ErrTag
	case strings.TrimSpace(sha) == "":
		return Report{}, ErrSHA
	}

	for _, commit := range []string{sha, newestCommit} {
		if err := c.refuseASignedRelease(ctx, repo, commit); err != nil {
			return Report{}, fmt.Errorf("publishing %s in %s: %w", tag, repo, err)
		}
	}

	out := Report{}

	hasRemote, err := c.git.HasRemote(ctx, dir)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	onRemote := false
	if hasRemote {
		at, found, err := c.git.RemoteTagAt(ctx, dir, tag)
		if err != nil {
			return out, fmt.Errorf("publishing %s: %w", tag, err)
		}

		if found && at != sha {
			return out, fmt.Errorf(
				"publishing %s: it already points at %s, not %s, and a tag is never moved", tag, at, sha)
		}

		onRemote = found
	}

	existing, found, err := c.api.ReleaseByTag(ctx, repo, tag)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	draft := draftcontroller.Draft{}
	if !found {
		if draft, err = c.drafts.Open(ctx, repo, tag, nil); err != nil {
			return out, fmt.Errorf("publishing %s: %w", tag, err)
		}
	}

	if !onRemote {
		if err := c.git.Tag(ctx, dir, tag, sha); err != nil {
			return out, fmt.Errorf("publishing %s: %w", tag, err)
		}

		out.Tagged = true
	}

	if found {
		out.URL = existing.HTMLURL
		out.Reason = "a release already exists for this tag"

		return out, nil
	}

	unpublished, err := c.drafts.Fill(ctx, repo, draft, nil)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	release, err := c.api.PublishRelease(ctx, repo, unpublished.ID)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	out.Published = true
	out.URL = release.HTMLURL
	out.Reason = "published"

	return out, nil
}

func (c *Controller) refuseASignedRelease(ctx context.Context, repo, sha string) error {
	declarations, err := c.api.FilesNamed(ctx, repo, sha, config.FileName)
	if err != nil {
		return fmt.Errorf("reading whether its releases need a signature: %w", err)
	}

	if len(declarations) == 0 {
		return fmt.Errorf("%w: %s holds no %s at the commit %s", ErrUndeclared, repo, config.FileName, sha)
	}

	for _, path := range slices.Sorted(maps.Keys(declarations)) {
		pipeline, err := config.Parse(declarations[path])
		if err != nil {
			return fmt.Errorf("reading whether its releases need a signature: %s at the commit %s: %w", path, sha, err)
		}

		if slices.ContainsFunc(pipeline.SignedReleases(), func(signed string) bool { return strings.EqualFold(signed, repo) }) {
			return fmt.Errorf("%w: %s at the commit %s declares the signature", ErrSigned, path, sha)
		}
	}

	return nil
}
