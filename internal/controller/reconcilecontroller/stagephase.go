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
	"errors"
	"fmt"
	"slices"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var (
	ErrUnknownStage    = errors.New("the pipeline declares no such stage")
	ErrStageOutOfOrder = errors.New("the stage before this one has no green record; run it first")
	ErrStageIncomplete = errors.New("a substage of this stage has no run record; run it first")
)

func (c *Controller) applyNamedStage(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	root string,
	revision citypes.Revision,
	decision releaseDecision,
	opts Options,
	report Report,
) (Report, error) {
	at := -1

	for i, stage := range p.Stages {
		if stage.Name == opts.Stage {
			at = i
		}
	}

	if at < 0 {
		return Report{}, fmt.Errorf("%w: %q", ErrUnknownStage, opts.Stage)
	}

	stage := p.Stages[at]

	index.withoutState = !publishes(p, index, stage)

	index, err := c.withRecords(ctx, index, root, revision.ID, p.Stages[:at+1])
	if err != nil {
		return Report{}, err
	}

	if at > 0 {
		before := p.Stages[at-1]

		rec, err := c.promoteRecorded(ctx, p, index, before, revision, decision.versionOfTheRuns())

		if errors.Is(err, ErrStageIncomplete) {
			return Report{}, fmt.Errorf("%w: stage %q before %q: %w",
				ErrStageOutOfOrder, before.Name, stage.Name, err)
		}

		if err != nil {
			return Report{}, fmt.Errorf("asking whether stage %q advanced: %w", before.Name, err)
		}

		if !rec.Advance {
			return Report{}, fmt.Errorf("%w: stage %q before %q: %s",
				ErrStageOutOfOrder, before.Name, stage.Name, rec.Reason)
		}
	}

	var carried map[string][]forge.Artifact

	if at > 0 {
		carried, err = c.carryForward(ctx, p, index, revision, decision.versionOfTheRuns(), root, p.Stages[:at], usesOf(index, stage), hasArtifactEngine(index, stage))
		if err != nil {
			return Report{}, fmt.Errorf("carrying what the stages before %q built: %w", stage.Name, err)
		}
	}

	var stageReport StageReport

	switch {
	case opts.Substage != "":
		stageReport, err = c.applyOneSubstage(ctx, p, index, stage, opts.Substage, revision, decision, root, carried)
	default:
		stageReport, err = c.applyStage(ctx, p, index, stage, revision, decision, root, carried)
	}

	if err != nil {
		return Report{}, err
	}

	report.Stages = []StageReport{stageReport}
	report.Released = append(report.Released, stageReport.Released...)

	if publishes(p, index, stage) {
		report.Waiting, err = c.finishRelease(ctx, p, index, revision)
	}

	return report, err
}

func (c *Controller) withRecords(ctx context.Context, index engineIndex, root, revision string, stages []config.Stage) (engineIndex, error) {
	records, err := c.recordsOf(root, revision, stages)
	if err != nil {
		return engineIndex{}, err
	}

	index.recordRoot = root
	index.records = map[string]recordedRun{}

	for _, kept := range records {
		c.remember(index, kept.Run)

		if index.withoutState {
			continue
		}

		if err := c.putRecord(ctx, index, kept); err != nil {
			return engineIndex{}, fmt.Errorf("writing the record of %s/%s to the state: %w", kept.Run.Stage, kept.Run.Substage, err)
		}
	}

	return index, nil
}

func (c *Controller) applyOneSubstage(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	name string,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried map[string][]forge.Artifact,
) (StageReport, error) {
	for _, sub := range stage.Substages {
		if sub.Name != name {
			continue
		}

		var siblings []citypes.Run

		for _, needed := range stage.Substages {
			if !slices.Contains(sub.Needs, needed.Name) {
				continue
			}

			run, err := c.runToReadFrom(ctx, p, index, stage, needed, revision.ID, decision.versionOfTheRuns())
			if err != nil {
				return StageReport{}, err
			}

			if run != nil {
				siblings = append(siblings, run.Run)
			}
		}

		run, reused, out, err := c.applyAfter(ctx, p, index, stage, sub, revision, decision, root, carried, siblings)
		if err != nil {
			return StageReport{}, err
		}

		report := StageReport{Name: stage.Name, Runs: []citypes.Run{run}}

		if reused {
			report.Reused = 1
		}

		if out.Published || out.URL != "" {
			report.Released = []citypes.ArtifactOutput{out}
		}

		if run.Status == citypes.StatusPassed && allGatesPassed(run) {
			report.Advance = true
			report.Reason = fmt.Sprintf("substage %q of stage %q passed", name, stage.Name)
		} else {
			report.Reason = fmt.Sprintf("substage %q of stage %q did not pass", name, stage.Name)
		}

		return report, nil
	}

	return StageReport{}, fmt.Errorf("%w: substage %q of stage %q", ErrUnknownStage, name, stage.Name)
}

func (c *Controller) promoteRecorded(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	revision citypes.Revision,
	version string,
) (StageReport, error) {
	report := StageReport{Name: stage.Name, Runs: make([]citypes.Run, 0, len(stage.Substages))}

	for _, sub := range stage.Substages {
		run, err := c.runThatCounts(ctx, p, index, stage, sub, revision.ID, version)
		if err != nil {
			return StageReport{}, err
		}

		if run == nil {
			return StageReport{}, fmt.Errorf("%w: substage %q of stage %q", ErrStageIncomplete, sub.Name, stage.Name)
		}

		report.Runs = append(report.Runs, run.Run)
		report.Reused++
	}

	advance, reason, err := c.promote(ctx, index, stage, report.Runs)
	if err != nil {
		return StageReport{}, err
	}

	report.Advance = advance
	report.Reason = reason

	return report, nil
}
