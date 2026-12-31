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
	"path"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var (
	ErrUnsigned      = errors.New("nothing was published, because a file waits for its signature")
	ErrPublicVersion = errors.New("a public version never changes, and these files differ from the files that it holds")
)

func (c *Controller) publishSubstage(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	sub config.Substage,
	engine config.Engine,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried []forge.Artifact,
) (citypes.Run, bool, citypes.ArtifactOutput, error) {
	where := fmt.Sprintf("stage %q substage %q", stage.Name, sub.Name)
	started := c.now()

	run := citypes.Run{
		Revision:  revision.ID,
		Stage:     stage.Name,
		Substage:  sub.Name,
		Engine:    sub.Engine,
		Status:    citypes.StatusPassed,
		StartedAt: started,
	}

	out, err := c.publish(ctx, p, index, stage, engine, revision, decision, root, carried)
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("%s: %w", where, err)
	}

	run.Duration = c.now().Sub(started).Seconds()
	run.Message = out.Reason

	if out.Reason == "" {
		run.Message = "published " + decision.Version
	}

	if waitsForASignature(out) {
		if !aLaterStageUses(p, stage.Name, sub.Engine) {
			return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf(
				"%s: %w: %s. Give the engine %s a stage before this one, and name that stage in the key signature of the workflow",
				where, ErrUnsigned, out.Reason, sub.Engine)
		}

		run.Forge = &citypes.ForgeResult{}
		for _, file := range out.Unsigned {
			run.Forge.Artifacts = append(run.Forge.Artifacts, forge.Artifact{Name: path.Base(file), Type: "unsigned", Location: file})
		}
	}

	gates, err := c.evaluateGates(ctx, index, sub, run)
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("%s: %w", where, err)
	}

	run.Gates = gates

	return run, false, out, c.keepRun(ctx, p, index, stage, sub, run, decision.versionOfTheRuns(), root)
}

func waitsForASignature(out citypes.ArtifactOutput) bool {
	return len(out.Unsigned) > 0
}

func aLaterStageUses(p config.Pipeline, stage, engine string) bool {
	at := slices.IndexFunc(p.Stages, func(s config.Stage) bool { return s.Name == stage })

	return slices.ContainsFunc(p.Stages[at+1:], func(later config.Stage) bool {
		return slices.ContainsFunc(later.Substages, func(sub config.Substage) bool { return sub.Engine == engine })
	})
}

func (c *Controller) publish(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	engine config.Engine,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried []forge.Artifact,
) (citypes.ArtifactOutput, error) {
	version := decision.Version

	spec := map[string]any{}
	for k, v := range engine.Spec {
		spec[k] = v
	}

	if _, ok := spec["root"]; !ok {
		spec["root"] = root
	}

	in := citypes.ArtifactInput{
		Revision:  revision.ID,
		Version:   version,
		TagPrefix: p.Versioning.TagPrefix,
		Repos:     releaseSet(p, engine, revision),
		Artifacts: carried,
		Spec:      spec,
	}

	if decision.Previous != "" && !index.withoutState {
		previousTag := artifactcontroller.TagName(p.Versioning.TagPrefix, decision.Previous)

		prev, err := c.readRelease(ctx, index, "by-tag/"+previousTag)
		if err != nil {
			return citypes.ArtifactOutput{}, err
		}

		plan, err := artifactcontroller.New().Plan(in)
		if err != nil {
			return citypes.ArtifactOutput{}, err
		}

		same, err := sameBytes(root, plan.Uploads, prev)
		if err != nil {
			return citypes.ArtifactOutput{}, err
		}

		if same {
			rec := *prev
			rec.Revision = revision.ID
			rec.BuiltAs = decision.versionOfTheRuns()
			rec.ReleasedAt = c.now()

			if err := c.putJSON(ctx, index, KindRelease, revision.ID, rec); err != nil {
				return citypes.ArtifactOutput{}, err
			}

			return citypes.ArtifactOutput{
				URL: prev.URL,
				Reason: fmt.Sprintf(
					"every asset is byte for byte what %s shipped; nothing to release", previousTag),
			}, nil
		}
	}

	becomesPublic := publishes(p, index, stage)

	var (
		beforeTheStart releaseProgress
		wayOut         string
	)

	if becomesPublic {
		var err error

		if beforeTheStart, wayOut, err = c.startRelease(ctx, index, revision, decision); err != nil {
			return citypes.ArtifactOutput{}, err
		}

		if err := c.refuseToChangeAPublicVersion(ctx, p, index, revision.ID, decision); err != nil {
			return citypes.ArtifactOutput{}, fmt.Errorf("%w\n%s", err, wayOut)
		}
	}

	var out citypes.ArtifactOutput

	if err := c.caller.Call(ctx, engine.Engine, ToolPublish, in, &out); err != nil {
		if becomesPublic {
			err = fmt.Errorf("%w\n%s", err, wayOut)
		}

		return citypes.ArtifactOutput{}, err
	}

	if becomesPublic && waitsForASignature(out) {
		return out, c.writeProgress(ctx, index, beforeTheStart)
	}

	if out.Published || out.URL != "" {
		home, _ := spec["repo"].(string)
		tag := artifactcontroller.TagName(p.Versioning.TagPrefix, version)
		indexOfTheRelease := out.Index

		recorded, err := c.readRelease(ctx, index, "by-tag/"+tag)
		if err != nil {
			return citypes.ArtifactOutput{}, err
		}

		if indexOfTheRelease == "" && recorded != nil {
			indexOfTheRelease = recorded.Index
		}

		err = c.writeRelease(ctx, index, releaseRecord{
			Revision:   revision.ID,
			Version:    version,
			Tag:        tag,
			Repo:       home,
			Repos:      decision.Repos,
			Trees:      decision.Trees,
			Index:      indexOfTheRelease,
			URL:        out.URL,
			ReleasedAt: c.now(),
		})
		if err != nil {
			return citypes.ArtifactOutput{}, err
		}
	}

	return out, nil
}

func (c *Controller) refuseToChangeAPublicVersion(
	ctx context.Context, p config.Pipeline, index engineIndex, revision string, decision releaseDecision,
) error {
	var changed []string

	for _, stage := range p.Stages {
		if !publishes(p, index, stage) {
			continue
		}

		for _, sub := range stage.Substages {
			if !isArtifactEngine(index, sub.Engine) {
				continue
			}

			run, err := c.getRun(ctx, index, runKey(revision, stage.Name, sub.Name))
			if err != nil {
				return err
			}

			if run == nil || run.Status != citypes.StatusPassed || run.Version != decision.versionOfTheRuns() {
				continue
			}

			used, err := c.filesUsedBy(ctx, p, index, stage, sub, revision)
			if err != nil {
				return err
			}

			changed = append(changed, factoryadapter.Differences(
				"%s: release "+decision.Tag+" holds the digest %s, this run built %s", run.Used, used)...)
		}
	}

	if len(changed) == 0 {
		return nil
	}

	slices.Sort(changed)

	return fmt.Errorf("%w:\n  %s", ErrPublicVersion, strings.Join(slices.Compact(changed), "\n  "))
}

func stagesBefore(p config.Pipeline, name string) []config.Stage {
	for i, stage := range p.Stages {
		if stage.Name == name {
			return p.Stages[:i]
		}
	}

	return nil
}

func publishes(p config.Pipeline, index engineIndex, stage config.Stage) bool {
	return hasArtifactEngine(index, stage) && !p.Signs(stage.Name)
}

func hasArtifactEngine(index engineIndex, stage config.Stage) bool {
	return slices.ContainsFunc(stage.Substages, func(sub config.Substage) bool { return isArtifactEngine(index, sub.Engine) })
}

func imageOf(index engineIndex, sub config.Substage) (image, publicKeys string) {
	engine, err := index.require(sub.Engine, config.PortArtifact)
	if err != nil {
		return "", ""
	}

	image, _ = engine.Spec["image"].(string)
	publicKeys, _ = engine.Spec["publicKeys"].(string)

	return strings.TrimSpace(image), publicKeys
}

func isArtifactEngine(index engineIndex, alias string) bool {
	_, err := index.require(alias, config.PortArtifact)

	return err == nil
}

func (c *Controller) applyAfter(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	sub config.Substage,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried map[string][]forge.Artifact,
	siblings []citypes.Run,
) (citypes.Run, bool, citypes.ArtifactOutput, error) {
	files, err := c.filesToPublish(ctx, p, index, stage, sub, revision.ID, root, carried, siblings)
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, err
	}

	run, reused, out, err := c.applySubstage(ctx, p, index, stage, sub, revision, decision, root, files)
	if err != nil && isArtifactEngine(index, sub.Engine) && p.Signs(stage.Name) {
		err = fmt.Errorf("%w. Files of the substages below needs: %s", err, filesOf(siblings))
	}

	return run, reused, out, err
}

func filesOf(siblings []citypes.Run) string {
	built := make([]string, 0, len(siblings))

	for _, sibling := range siblings {
		names := []string{"none"}

		if sibling.Forge != nil && len(sibling.Forge.Artifacts) > 0 {
			names = nil

			for _, artifact := range sibling.Forge.Artifacts {
				names = append(names, artifact.Name)
			}
		}

		built = append(built, sibling.Substage+" built "+strings.Join(slices.Compact(names), " "))
	}

	return strings.Join(built, ", ")
}

func (c *Controller) filesToPublish(
	ctx context.Context, p config.Pipeline, index engineIndex, stage config.Stage, sub config.Substage, revision, root string,
	carried map[string][]forge.Artifact, siblings []citypes.Run,
) ([]forge.Artifact, error) {
	if !isArtifactEngine(index, sub.Engine) {
		return nil, nil
	}

	signs := p.Signs(stage.Name)
	published := p.PublishedAfter(stage.Name, sub.Engine)
	staysHome := func(source string) bool { return signs && !slices.Contains(published, source) }

	var files []forge.Artifact

	for _, used := range slices.Compact(slices.Sorted(slices.Values(sub.Uses))) {
		if !staysHome(used) {
			files = append(files, carried[used]...)
		}
	}

	builders := slices.DeleteFunc(slices.Clone(siblings), func(sibling citypes.Run) bool {
		return staysHome(stage.Name + "/" + sibling.Substage)
	})

	built, err := c.restoreArtifacts(ctx, index, revision, root, []StageReport{{Name: stage.Name, Runs: builders}}, true)

	return append(files, built...), err
}
