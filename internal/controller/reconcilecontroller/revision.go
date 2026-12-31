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

package reconcilecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

const filesKey = "files-"

var (
	ErrAnotherWorkspace = errors.New("the workspace on this disk is not the revision that this run tests")
	ErrNoFiles          = errors.New("the state holds no digests of the files of this revision, so run the phase " + PhaseEvaluate + " first")
)

type dependencyLockRecord struct {
	Revision  string `json:"revision"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256,omitempty"`
	GitSHA256 string `json:"gitSha256,omitempty"`
	Lockfile  string `json:"lockfile"`
}

func revisionID(pipeline string, repos, worktrees, files map[string]string) string {
	parts := []string{pipeline}

	for _, name := range slices.Sorted(maps.Keys(repos)) {
		parts = append(parts, name+"="+repos[name]+"+"+worktrees[name])
	}

	for _, path := range slices.Sorted(maps.Keys(files)) {
		parts = append(parts, "file "+path+"="+files[path])
	}

	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))

	return hex.EncodeToString(sum[:])[:12]
}

func (c *Controller) resolveRevision(
	ctx context.Context, p config.Pipeline, root string,
) (citypes.Revision, map[string]string, error) {
	revision := citypes.Revision{CreatedAt: c.now(), Repos: map[string]string{}}
	worktrees := map[string]string{}

	record, err := factoryadapter.Read(ctx, c.fs, c.git.Show, root, repoNames(p))
	if err != nil {
		return citypes.Revision{}, nil, err
	}

	for _, member := range record.Members {
		dir := filepath.Join(root, member)

		sha, err := c.git.HeadSHA(ctx, dir)
		if err != nil {
			return citypes.Revision{}, nil, fmt.Errorf("resolving the revision of %s: %w", member, err)
		}

		worktree, err := c.git.WorktreeHash(ctx, dir, record.WrittenByTheFactory[member]...)
		if err != nil {
			return citypes.Revision{}, nil, fmt.Errorf("resolving the revision of %s: %w", member, err)
		}

		revision.Repos[member] = sha
		worktrees[member] = worktree

		if worktree != "" {
			revision.Dirty = append(revision.Dirty, member)
		}
	}

	for file := range record.OfUnknownOrigin {
		revision.Dirty = append(revision.Dirty, holderOf(file))
	}

	slices.Sort(revision.Dirty)
	revision.Dirty = slices.Compact(revision.Dirty)

	revision.ID = revisionID(p.Name, revision.Repos, worktrees, record.Files)
	if len(revision.Dirty) > 0 {
		revision.ID += citypes.DirtySuffix
	}

	return revision, record.Files, nil
}

func (c *Controller) mint(
	ctx context.Context, index engineIndex, root string, revision citypes.Revision,
) error {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindRevision, Key: revision.ID, Spec: index.stateSpec,
	}, &out); err != nil {
		return err
	}

	if out.Found {
		same, err := sameBeyondItsTimestamp(out.Payload, revision)
		if err != nil {
			return fmt.Errorf("reading revision %q: %w", revision.ID, err)
		}

		if same {
			return nil
		}
	}

	if err := c.putLocks(ctx, index, root, revision.ID); err != nil {
		return err
	}

	if err := c.putJSON(ctx, index, KindOwned, filesKey+revision.ID, index.files); err != nil {
		return err
	}

	return c.putJSON(ctx, index, KindRevision, revision.ID, toWire(revision))
}

func (c *Controller) putLocks(ctx context.Context, index engineIndex, root, revision string) error {
	recorded, err := factoryadapter.ReadLocks(c.fs, root)
	if err != nil {
		return err
	}

	for _, lock := range recorded {
		ofUnknownOrigin := lock.SHA256 == ""

		if !ofUnknownOrigin && lock.Digest != lock.SHA256 {
			return fmt.Errorf("recording dependency lock %s: the file changed since the lock resolved it "+
				"(manifest says %s, the file hashes to %s). run forge-factory lock", lock.Path, lock.SHA256, lock.Digest)
		}

		if lock.Digest == "" {
			continue
		}

		if err := c.putJSON(ctx, index, citypes.KindDependencyLock, revision+"/"+lock.Path, dependencyLockRecord{
			Revision: revision, Path: lock.Path, SHA256: lock.SHA256, GitSHA256: lock.GitSHA256, Lockfile: lock.Content,
		}); err != nil {
			return err
		}
	}

	return nil
}

func (c *Controller) filesOf(ctx context.Context, index engineIndex, revision string) (map[string]string, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindOwned, Key: filesKey + revision, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, fmt.Errorf("reading the files of revision %s: %w", revision, ErrNoFiles)
	}

	files := map[string]string{}
	if err := json.Unmarshal([]byte(out.Payload), &files); err != nil {
		return nil, fmt.Errorf("reading the files of revision %s: %w", revision, err)
	}

	return files, nil
}

func (c *Controller) refuseAnotherWorkspace(
	ctx context.Context, p config.Pipeline, index engineIndex, root string, wanted citypes.Revision,
) (map[string]string, error) {
	onDisk, files, err := c.resolveRevision(ctx, p, root)
	if err != nil {
		return nil, err
	}

	if onDisk.ID == wanted.ID {
		return files, nil
	}

	wantedFiles, err := c.filesOf(ctx, index, wanted.ID)
	if err != nil {
		return nil, err
	}

	lines := factoryadapter.Differences("%s: the revision holds %s, the disk holds %s", wanted.Repos, onDisk.Repos)
	lines = append(lines, factoryadapter.Differences("%s: the revision holds the digest %s, the disk holds %s", wantedFiles, files)...)

	for _, holder := range onDisk.Dirty {
		if !slices.Contains(wanted.Dirty, holder) {
			lines = append(lines, holder+": the disk holds changes that git does not hold")
		}
	}

	wayOut := "run: forge-factory checkout " + wanted.ID

	latest, err := c.readProgress(ctx, index)
	if err != nil {
		return nil, err
	}

	if latest != nil && latest.State == releaseStarted && latest.Decision.Revision.ID == wanted.ID {
		wayOut += "\nwhen the same files differ after this checkout, another forge-factory than the one of the revision wrote them. " +
			howToGiveUp(latest.Decision.Tag)
	}

	return nil, fmt.Errorf("%w. the revision is %s, and the disk holds %s\n  %s\n%s",
		ErrAnotherWorkspace, wanted.ID, onDisk.ID, strings.Join(lines, "\n  "), wayOut)
}

func orNothing(value string) string {
	if value == "" {
		return "nothing"
	}

	return value
}
