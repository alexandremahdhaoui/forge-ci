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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

const (
	latestReleaseKey = "latest"

	releaseStarted   = "started"
	releaseFinished  = "finished"
	releaseAbandoned = "abandoned"
)

var (
	ErrUnfinishedRelease = errors.New("a release started and did not finish")
	ErrAbandonedRelease  = errors.New("a person gave this release up, so its number is never used again")
	ErrFinishedRelease   = errors.New("this release is finished, so nobody can give it up")
	ErrNoSuchRelease     = errors.New("no release with this version ever started")
	ErrNumberIsTaken     = errors.New("another revision has this number")
)

type abandonment struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

type releaseProgress struct {
	State      string          `json:"state"`
	Decision   releaseDecision `json:"decision"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
	Newer      map[string]int  `json:"newer,omitempty"`
}

func (p releaseProgress) waiting() string {
	total := 0
	names := make([]string, 0, len(p.Newer))

	for _, repo := range slices.Sorted(maps.Keys(p.Newer)) {
		total += p.Newer[repo]
		names = append(names, fmt.Sprintf("%s %d", repo, p.Newer[repo]))
	}

	if total == 0 {
		return ""
	}

	return fmt.Sprintf("newer commits that wait for the next run: %s, together %d. A new run on GitHub releases them. "+
		"On your machine run git switch - in each member, then run: forge-ci apply", strings.Join(names, ", "), total)
}

func howToGiveUp(tag string) string {
	return fmt.Sprintf("the next run completes release %s first. when it can never finish, give it up with: forge-ci release --abandon %s", tag, tag)
}

func (c *Controller) readProgress(ctx context.Context, index engineIndex) (*releaseProgress, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindRelease, Key: latestReleaseKey, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, nil
	}

	var progress releaseProgress
	if err := json.Unmarshal([]byte(out.Payload), &progress); err != nil {
		return nil, fmt.Errorf("reading the progress of the latest release: %w", err)
	}

	return &progress, nil
}

func (c *Controller) writeProgress(ctx context.Context, index engineIndex, progress releaseProgress) error {
	return c.putJSON(ctx, index, KindRelease, latestReleaseKey, progress)
}

func revisionWithTheNumber(recorded *releaseRecord, latest *releaseProgress, tag string) string {
	switch {
	case recorded != nil:
		return recorded.Revision
	case latest != nil && latest.Decision.Tag == tag:
		return latest.Decision.Revision.ID
	default:
		return ""
	}
}

func (c *Controller) startRelease(
	ctx context.Context, index engineIndex, revision citypes.Revision, decision releaseDecision,
) (before releaseProgress, wayOut string, err error) {
	recorded, err := c.readRelease(ctx, index, "by-tag/"+decision.Tag)
	if err != nil {
		return before, "", err
	}

	if recorded != nil && recorded.Abandoned != nil {
		return before, "", fmt.Errorf("release %s: %w. %s did so at %s", decision.Tag, ErrAbandonedRelease,
			recorded.Abandoned.By, recorded.Abandoned.At.Format(time.RFC3339))
	}

	latest, err := c.readProgress(ctx, index)
	if err != nil {
		return before, "", err
	}

	if other := revisionWithTheNumber(recorded, latest, decision.Tag); other != "" && other != revision.ID {
		return before, "", fmt.Errorf("release %s: %w. revision %s has it, so revision %s publishes nothing. "+
			"when the commits of this revision are not public yet, start a new run from the newest commits, and forge-ci chooses the next number",
			decision.Tag, ErrNumberIsTaken, other, revision.ID)
	}

	if latest != nil {
		before = *latest
		isTheLatest := latest.Decision.Tag == decision.Tag

		switch {
		case isTheLatest && latest.State == releaseStarted:
			return before, howToGiveUp(decision.Tag), nil
		case isTheLatest, recorded != nil:
			return before, fmt.Sprintf("release %s is complete. commit a change and start a new run, and the change goes out with the next number",
				decision.Tag), nil
		case latest.State == releaseStarted:
			return before, "", fmt.Errorf("release %s: %w: %s of revision %s. %s", decision.Tag, ErrUnfinishedRelease,
				latest.Decision.Tag, latest.Decision.Revision.ID, howToGiveUp(latest.Decision.Tag))
		}
	}

	decision.Revision = revision

	return before, howToGiveUp(decision.Tag),
		c.writeProgress(ctx, index, releaseProgress{State: releaseStarted, Decision: decision, StartedAt: c.now()})
}

func (c *Controller) finishRelease(
	ctx context.Context, p config.Pipeline, index engineIndex, revision citypes.Revision,
) (string, error) {
	latest, err := c.readProgress(ctx, index)
	if err != nil || latest == nil || latest.State != releaseStarted || latest.Decision.Revision.ID != revision.ID {
		return "", err
	}

	for _, stage := range p.Stages {
		if !publishes(p, index, stage) {
			continue
		}

		report, err := c.promoteRecorded(ctx, p, index, stage, revision, latest.Decision.versionOfTheRuns())
		if errors.Is(err, ErrStageIncomplete) {
			return "", nil
		}

		if err != nil {
			return "", fmt.Errorf("asking whether stage %q advanced: %w", stage.Name, err)
		}

		if !report.Advance {
			return "", nil
		}
	}

	now := c.now()
	latest.State = releaseFinished
	latest.FinishedAt = &now

	return latest.waiting(), c.writeProgress(ctx, index, *latest)
}

func (c *Controller) unfinishedRelease(
	ctx context.Context, p config.Pipeline, index engineIndex, root string, onDisk citypes.Revision,
) (*releaseProgress, error) {
	latest, err := c.readProgress(ctx, index)
	if err != nil || latest == nil || latest.State != releaseStarted {
		return nil, err
	}

	engine, _ := firstArtifactEngine(p, index)
	set := releaseSet(p, engine, onDisk)
	newer := map[string]int{}

	var lost []string

	for _, repo := range slices.Sorted(maps.Keys(set)) {
		released := latest.Decision.Revision.Repos[repo]
		if released == "" || released == set[repo] {
			continue
		}

		count, err := c.git.CommitsSince(ctx, filepath.Join(root, repo), released)
		if err != nil {
			lost = append(lost, fmt.Sprintf("git does not find the commit %s of %s: %s", released, repo, err))
		}

		if count > 0 {
			newer[repo] = count
		}
	}

	if len(newer) > 0 && !maps.Equal(newer, latest.Newer) {
		latest.Newer = newer

		if err := c.writeProgress(ctx, index, *latest); err != nil {
			return nil, err
		}
	}

	latest.Decision.Reason = fmt.Sprintf("Release %s started at %s and did not finish. This run completes it first, from its own commits.",
		latest.Decision.Tag, latest.StartedAt.Format(time.RFC3339))

	if len(lost) > 0 {
		latest.Decision.Reason += "\n" + strings.Join(lost, "\n") + "\n" + howToGiveUp(latest.Decision.Tag)
	}

	return latest, nil
}

func (c *Controller) Abandon(ctx context.Context, p config.Pipeline, root, tag string) (string, error) {
	index := newIndex(p, root)

	latest, err := c.readProgress(ctx, index)
	if err != nil {
		return "", err
	}

	recorded, err := c.readRelease(ctx, index, "by-tag/"+tag)
	if err != nil {
		return "", err
	}

	isTheLatest := latest != nil && latest.Decision.Tag == tag

	switch {
	case recorded != nil && recorded.Abandoned != nil:
		if !isTheLatest || latest.State != releaseStarted {
			return "", fmt.Errorf("release %s: %w. %s did so at %s", tag, ErrAbandonedRelease,
				recorded.Abandoned.By, recorded.Abandoned.At.Format(time.RFC3339))
		}
	case isTheLatest && latest.State == releaseFinished,
		recorded != nil && (!isTheLatest || recorded.Revision != latest.Decision.Revision.ID):
		return "", fmt.Errorf("release %s: %w", tag, ErrFinishedRelease)
	case !isTheLatest:
		return "", fmt.Errorf("release %s: %w", tag, ErrNoSuchRelease)
	}

	person, err := c.git.Committer(ctx, root)
	if err != nil {
		return "", fmt.Errorf("reading who gives release %s up: %w", tag, err)
	}

	if recorded == nil {
		recorded = &releaseRecord{
			Revision: latest.Decision.Revision.ID, Version: latest.Decision.Version, Tag: tag,
			Repos: latest.Decision.Repos, Trees: latest.Decision.Trees,
		}
	}

	recorded.Abandoned = &abandonment{By: person, At: c.now()}

	if err := c.writeRelease(ctx, index, *recorded); err != nil {
		return "", err
	}

	latest.State = releaseAbandoned

	if err := c.writeProgress(ctx, index, *latest); err != nil {
		return "", err
	}

	return fmt.Sprintf("%s gave release %s up. forge-ci never uses this number again", person, tag), nil
}
