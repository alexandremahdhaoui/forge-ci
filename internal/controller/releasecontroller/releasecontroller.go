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

// Package releasecontroller tags one commit and publishes its release,
// idempotently.
//
// This is the operator's escape hatch, not the pipeline's release stage. The
// pipeline releases a whole revision through the artifact port; this
// publishes one tag somebody named by hand, which is what the generated
// release workflow does when it is dispatched.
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

// Report is what the run did, in the two halves it can do independently.
type Report struct {
	Tagged    bool
	Published bool
	URL       string
	Reason    string
}

type Controller struct {
	git gitadapter.Git
	api githubadapter.API
}

func New(git gitadapter.Git, api githubadapter.API) *Controller {
	return &Controller{git: git, api: api}
}

// Publish tags sha and releases it, skipping whichever half already exists.
//
// Both halves are separately idempotent because they fail separately: a run
// that tagged and then lost the network leaves the tag behind, and the
// re-run has to finish the job rather than refuse it. A tag already pointing
// somewhere else is the one case that refuses, because moving it changes
// what a consumer already pinned.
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

	// The remote is the authority on what was already published: a fresh
	// checkout carries no tags, so the local list answers "absent" for a tag
	// the remote holds, and re-creating it gets the push rejected. A remote
	// that cannot be read is an error, never "absent".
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

	if !onRemote {
		// Tag decides on the union of local and remote: a leftover local tag
		// at this commit is an interrupted run whose push this finishes, and
		// one at another commit is refused there.
		if err := c.git.Tag(ctx, dir, tag, sha); err != nil {
			return out, fmt.Errorf("publishing %s: %w", tag, err)
		}

		out.Tagged = true
	}

	existing, found, err := c.api.ReleaseByTag(ctx, repo, tag)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	if found {
		out.URL = existing.HTMLURL
		out.Reason = "a release already exists for this tag"

		return out, nil
	}

	// Draft then publish, the same two writes the pipeline's release makes:
	// there is nothing to attach here, but one order for both means one
	// fake and one set of expectations to reason about.
	draft, err := c.api.CreateDraftRelease(ctx, repo, tag)
	if err != nil {
		return out, fmt.Errorf("publishing %s: %w", tag, err)
	}

	release, err := c.api.PublishRelease(ctx, repo, draft.ID)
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
