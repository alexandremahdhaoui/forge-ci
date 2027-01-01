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
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

const (
	ToolReconcile = "reconcile"
	ToolDeclare   = "declare"
	ToolRun       = "run"
	ToolGet       = "get"
	ToolPut       = "put"
	ToolEvaluate  = "evaluate"
	ToolPoll      = "poll"

	KindRevision = "revision"

	ToolPublish = "publish"
	KindRun     = "run"
	KindOwned   = "owned"

	OwnedKey = "resources"
)

var ErrEngine = errors.New("engine is not declared")

type StageReport struct {
	Name    string        `json:"name"`
	Runs    []citypes.Run `json:"runs"`
	Advance bool          `json:"advance"`
	Reason  string        `json:"reason"`

	Reused int `json:"reused,omitempty"`

	Released []citypes.ArtifactOutput `json:"released,omitempty"`
}

type Report struct {
	Revision citypes.Revision `json:"revision"`

	Version string `json:"version,omitempty"`

	Actions []string      `json:"actions"`
	Stages  []StageReport `json:"stages"`

	Minted bool `json:"minted"`

	Released []citypes.ArtifactOutput `json:"released,omitempty"`

	Planned bool `json:"planned,omitempty"`

	Superseded bool `json:"superseded,omitempty"`

	NothingNew bool `json:"nothingNew,omitempty"`

	Skipped bool   `json:"skipped,omitempty"`
	Reason  string `json:"reason,omitempty"`

	Evaluation string `json:"evaluation,omitempty"`

	Reconciliation string `json:"reconciliation,omitempty"`

	Waiting string `json:"waiting,omitempty"`
}

const (
	EvaluationSkip    = "skip"
	EvaluationProceed = "proceed"
)

const (
	ReconciliationSuperseded = "superseded"
	ReconciliationConverged  = "converged"
)

func (r Report) Advanced() bool {
	for _, s := range r.Stages {
		if !s.Advance {
			return false
		}
	}

	return true
}

type Options struct {
	DryRun bool
	Force  bool

	Phase string

	Stage    string
	Substage string

	Revision string
}

const (
	PhaseAll           = ""
	PhaseSelfReconcile = "self-reconcile"
	PhaseEvaluate      = "evaluate"
	PhaseStages        = "stages"
)

var Phases = []string{PhaseSelfReconcile, PhaseEvaluate, PhaseStages}

type Reconciler interface {
	Bootstrap(ctx context.Context, p config.Pipeline, root string, opts Options) (Report, error)
	Apply(ctx context.Context, p config.Pipeline, root string, opts Options) (Report, error)
	Status(ctx context.Context, p config.Pipeline, root string) (Report, error)
	Poll(ctx context.Context, p config.Pipeline, root string) (citypes.TriggerOutput, error)
	Abandon(ctx context.Context, p config.Pipeline, root, tag string) (string, error)
}

type Controller struct {
	caller engineadapter.Caller
	git    gitadapter.Git
	fs     fsadapter.FS
	now    func() time.Time

	state   sync.Mutex
	records sync.Mutex
}

var _ Reconciler = (*Controller)(nil)

func New(caller engineadapter.Caller, git gitadapter.Git, now func() time.Time) (*Controller, error) {
	if now == nil {
		return nil, errors.New(
			"building the reconcile controller: it was handed no clock, " +
				"and every revision, run and release records its time through one")
	}

	return &Controller{caller: caller, git: git, fs: fsadapter.New(), now: now}, nil
}

func (c *Controller) Apply(
	ctx context.Context, p config.Pipeline, root string, opts Options,
) (Report, error) {
	index := newIndex(p, root)

	phase := opts.Phase

	var actions []string

	if phase == PhaseAll || phase == PhaseSelfReconcile {
		return c.applyFrom(ctx, p, index, root, opts, phase)
	}

	return c.applyPhases(ctx, p, index, root, opts, actions)
}

func (c *Controller) applyFrom(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	root string,
	opts Options,
	phase string,
) (Report, error) {
	actions, changed, published, err := c.reconcileResources(ctx, p, index, root, false, opts)
	if err != nil {
		return Report{}, err
	}

	if opts.DryRun {
		return Report{Actions: actions, Planned: true}, nil
	}

	if changed && published {
		return Report{Actions: actions, Superseded: true, Reconciliation: ReconciliationSuperseded}, nil
	}

	if changed {
		actions = append(actions,
			"reconcile changed resources nothing publishes, so no push will re-fire this pipeline; continuing on the converged state")
	}

	if phase == PhaseSelfReconcile {
		return Report{Actions: actions, Reconciliation: ReconciliationConverged}, nil
	}

	return c.applyPhases(ctx, p, index, root, opts, actions)
}

func (c *Controller) applyPhases(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	root string,
	opts Options,
	actions []string,
) (Report, error) {
	var err error

	phase := opts.Phase

	var (
		revision citypes.Revision
		pinned   releaseDecision
	)

	if opts.Revision != "" {
		revision, pinned, err = c.pinnedRevision(ctx, index, opts.Revision)
	} else {
		revision, index.files, err = c.resolveRevision(ctx, p, root)
	}

	if err != nil {
		return Report{}, err
	}

	var (
		onDisk     = revision.ID
		decides    = phase == PhaseAll || phase == PhaseEvaluate
		publishing = publishingStage(p, index, opts.Stage)
		unfinished *releaseProgress
	)

	if decides && publishing != "" {
		if unfinished, err = c.unfinishedRelease(ctx, p, index, root, revision); err != nil {
			return Report{}, err
		}
	}

	if unfinished != nil {
		revision = unfinished.Decision.Revision
	}

	if opts.Revision != "" || (phase == PhaseAll && revision.ID != onDisk) {
		if index.files, err = c.refuseAnotherWorkspace(ctx, p, index, root, revision); err != nil {
			if unfinished != nil {
				err = fmt.Errorf("%w: %s\n%w", ErrUnfinishedRelease, unfinished.Decision.Tag, err)
			}

			return Report{}, err
		}
	}

	var decision releaseDecision

	if decides {
		switch {
		case unfinished != nil:
			decision = unfinished.Decision
		case opts.Stage == "" || publishing != "":
			decision, err = c.decideRelease(ctx, p, index, root, revision)
			if err != nil {
				return Report{}, err
			}
		}

		if publishing != "" && !decision.Skip {
			if err := c.refuseUncommittedWork(ctx, p, index, root, revision, publishing); err != nil {
				return Report{}, err
			}
		}

		if phase == PhaseEvaluate {
			decision.Revision = revision

			if err := c.recordEvaluation(ctx, index, revision.ID, decision); err != nil {
				return Report{}, err
			}
		}
	} else if opts.Revision != "" {
		decision = pinned
	} else {
		decision, err = c.readEvaluation(ctx, index, revision.ID)
		if err != nil {
			return Report{}, err
		}
	}

	report := Report{Revision: revision, Version: decision.Version, Actions: actions}

	if decision.Skip {
		report.Skipped = true
		report.Reason = decision.Reason
		report.Evaluation = EvaluationSkip
		report.Released = []citypes.ArtifactOutput{{URL: decision.URL, Reason: decision.Reason}}

		return report, nil
	}

	if index.secretNames, err = c.secretNamesOf(ctx, index, phase, revision.ID); err != nil {
		return Report{}, err
	}

	if phase == PhaseEvaluate || phase == PhaseAll {
		if err := c.mint(ctx, index, root, revision); err != nil {
			return Report{}, err
		}

		report.Minted = true
	}

	if phase == PhaseEvaluate {
		report.Evaluation = EvaluationProceed

		if decision.Reason != "" {
			report.Actions = append(report.Actions, decision.Reason)
		}

		return report, nil
	}

	if opts.Stage != "" {
		return c.applyNamedStage(ctx, p, index, root, revision, decision, opts, report)
	}

	for _, stage := range p.Stages {
		var carried map[string][]forge.Artifact

		if hasArtifactEngine(index, stage) {
			carried, err = c.carryForward(ctx, p, index, revision, decision.versionOfTheRuns(), root, stagesBefore(p, stage.Name), usesOf(index, stage), true)
			if err != nil {
				return Report{}, fmt.Errorf("carrying what the stages before %q built: %w", stage.Name, err)
			}
		}

		stageReport, err := c.applyStage(ctx, p, index, stage, revision, decision, root, carried)
		if err != nil {
			return Report{}, err
		}

		report.Stages = append(report.Stages, stageReport)
		report.Released = append(report.Released, stageReport.Released...)

		if !stageReport.Advance {
			break
		}
	}

	total, reused := 0, 0
	for _, s := range report.Stages {
		total += len(s.Runs)
		reused += s.Reused
	}

	report.NothingNew = total > 0 && reused == total

	if publishing != "" {
		report.Waiting, err = c.finishRelease(ctx, p, index, revision)
	}

	return report, err
}

func releaseHome(p config.Pipeline, index engineIndex, root string) (string, bool) {
	engine, ok := firstArtifactEngine(p, index)
	if !ok {
		return "", false
	}

	if repo, _ := engine.Spec["repo"].(string); repo != "" {
		return filepath.Join(root, path.Base(repo)), true
	}

	return root, true
}

func firstArtifactEngine(p config.Pipeline, index engineIndex) (config.Engine, bool) {
	for _, stage := range p.Stages {
		for _, sub := range stage.Substages {
			engine, err := index.require(sub.Engine, config.PortArtifact)
			if err != nil {
				continue
			}

			return engine, true
		}
	}

	return config.Engine{}, false
}

type commitScan struct {
	Level    artifactcontroller.Level
	Count    int
	Deciding string
	Ignored  string
	Semantic bool
}

func (c *Controller) bumpLevel(
	ctx context.Context,
	p config.Pipeline,
	root string,
	previous string,
	set []string,
) (commitScan, error) {
	switch p.Versioning.Strategy {
	case config.StrategyMinor:
		return commitScan{Level: artifactcontroller.LevelMinor}, nil

	case config.StrategySemantic:
		tag := artifactcontroller.TagName(p.Versioning.TagPrefix, previous)
		vocab := p.Versioning.Semantic
		prefix := p.Versioning.CommitPrefix()

		scan := commitScan{Semantic: true}

		scoring := vocab
		if scoring.Unmatched == config.UnmatchedError {
			scoring.Unmatched = "patch"
		}

		for _, name := range set {
			got, err := c.git.SubjectsSince(ctx, filepath.Join(root, name), tag)
			if err != nil {
				return commitScan{}, fmt.Errorf("reading what changed in %q: %w", name, err)
			}

			if vocab.Unmatched == config.UnmatchedError && len(got) > 0 {
				if unclaimed := artifactcontroller.Unclaimed(vocab, prefix, got[:1]); len(unclaimed) > 0 {
					return commitScan{}, fmt.Errorf(
						"%w: the newest commit in %s, %q, starts with no known release kind. Use one of: %s. Push a commit with a known kind on top; older commits are not held to the rule",
						ErrUnclaimedSubject, name, unclaimed[0], strings.Join(knownKinds(vocab, prefix), ", "))
				}
			}

			for _, subject := range got {
				scan.Count++

				level := artifactcontroller.Classify(scoring, prefix, subject)
				where := fmt.Sprintf("%q in %s", subject, name)

				if level == artifactcontroller.LevelNone && scan.Ignored == "" {
					scan.Ignored = where
				}

				if level > scan.Level {
					scan.Level, scan.Deciding = level, where
				}
			}
		}

		return scan, nil

	default:
		return commitScan{Level: artifactcontroller.LevelPatch}, nil
	}
}

func knownKinds(vocab config.Semantic, prefix string) []string {
	out := []string{}

	for _, tokens := range [][]string{vocab.Major, vocab.Minor, vocab.Patch, vocab.Ignore} {
		out = append(out, tokens...)
	}

	if prefix != "" {
		out = append(out, prefix)
	}

	return out
}

func (c *Controller) recordEvaluation(
	ctx context.Context, index engineIndex, revision string, decision releaseDecision,
) error {
	recorded, err := c.readEvaluation(ctx, index, revision)
	if errors.Is(err, ErrNoEvaluation) {
		return c.writeEvaluation(ctx, index, revision, decision)
	}

	if err != nil {
		return err
	}

	if reflect.DeepEqual(asRecorded(recorded), asRecorded(decision)) {
		return nil
	}

	return c.writeEvaluation(ctx, index, revision, decision)
}

func asRecorded(d releaseDecision) releaseDecision {
	d.Revision.CreatedAt = time.Time{}
	d.Revision.Repos = nilWhenEmpty(d.Revision.Repos)
	d.Repos = nilWhenEmpty(d.Repos)
	d.Trees = nilWhenEmpty(d.Trees)

	if len(d.Revision.Dirty) == 0 {
		d.Revision.Dirty = nil
	}

	return d
}

func nilWhenEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return m
}

func (c *Controller) applyStage(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried map[string][]forge.Artifact,
) (StageReport, error) {
	report := StageReport{Name: stage.Name, Runs: make([]citypes.Run, len(stage.Substages))}

	at := make(map[string]int, len(stage.Substages))
	for i, sub := range stage.Substages {
		at[sub.Name] = i
	}

	waves, err := substageWaves(stage)
	if err != nil {
		return StageReport{}, err
	}

	failures := make([]error, len(stage.Substages))
	reused := make([]bool, len(stage.Substages))
	published := make([]citypes.ArtifactOutput, len(stage.Substages))
	advanced := make(map[string]bool, len(stage.Substages))

	for _, wave := range waves {
		var wg sync.WaitGroup

		for _, name := range wave {
			i := at[name]
			sub := stage.Substages[i]

			if held := heldBy(sub, advanced); held != "" {
				report.Runs[i] = citypes.Run{
					Revision: revision.ID, Stage: stage.Name, Substage: sub.Name, Engine: sub.Engine,
					Status: citypes.StatusFailed, StartedAt: c.now(),
					Message: fmt.Sprintf("not run: needs %q, which did not pass", held),
				}

				if err := c.keepHeld(ctx, p, index, stage, sub, report.Runs[i], decision.versionOfTheRuns(), root); err != nil {
					return StageReport{}, err
				}

				continue
			}

			siblings := make([]citypes.Run, 0, len(sub.Needs))
			for _, needed := range sub.Needs {
				siblings = append(siblings, report.Runs[at[needed]])
			}

			wg.Add(1)

			go func() {
				defer wg.Done()

				run, wasReused, out, err := c.applyAfter(ctx, p, index, stage, sub, revision, decision, root, carried, siblings)
				report.Runs[i] = run
				reused[i] = wasReused
				published[i] = out
				failures[i] = err
			}()
		}

		wg.Wait()

		for _, err := range failures {
			if err != nil {
				return StageReport{}, err
			}
		}

		for _, name := range wave {
			run := report.Runs[at[name]]
			advanced[name] = run.Status == citypes.StatusPassed && allGatesPassed(run)
		}
	}

	for _, r := range reused {
		if r {
			report.Reused++
		}
	}

	for _, out := range published {
		if out.Published || out.URL != "" {
			report.Released = append(report.Released, out)
		}
	}

	advance, reason, err := c.promote(ctx, index, stage, report.Runs)
	if err != nil {
		return StageReport{}, err
	}

	report.Advance = advance
	report.Reason = reason

	return report, nil
}

func substageWaves(stage config.Stage) ([][]string, error) {
	names := stage.SubstageNames()
	needs := stage.SubstageNeeds()

	if len(needs) == 0 {
		return [][]string{names}, nil
	}

	waves, err := citypes.Waves(names, needs)
	if err != nil {
		return nil, fmt.Errorf("stage %q: %w", stage.Name, err)
	}

	return waves, nil
}

func heldBy(sub config.Substage, advanced map[string]bool) string {
	for _, n := range sub.Needs {
		if !advanced[n] {
			return n
		}
	}

	return ""
}

func (c *Controller) applySubstage(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	stage config.Stage,
	sub config.Substage,
	revision citypes.Revision,
	decision releaseDecision,
	root string,
	carried []forge.Artifact,
) (citypes.Run, bool, citypes.ArtifactOutput, error) {
	existing, err := c.runThatCounts(ctx, p, index, stage, sub, revision.ID, decision.versionOfTheRuns())
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, err
	}

	if existing != nil && existing.passed() {
		atHand, err := c.artifactsAtHand(ctx, index, sub, revision.ID, root, &existing.Run)
		if err != nil {
			return citypes.Run{}, false, citypes.ArtifactOutput{}, err
		}

		if atHand {
			if index.recordRoot != "" {
				err = c.writeRecord(index.recordRoot, record{Run: *existing})
			}

			return existing.Run, true, citypes.ArtifactOutput{}, err
		}
	}

	if engine, err := index.require(sub.Engine, config.PortArtifact); err == nil {
		return c.publishSubstage(ctx, p, index, stage, sub, engine, revision, decision, root, carried)
	}

	engine, err := index.require(sub.Engine, config.PortCompute)
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("stage %q substage %q: %w", stage.Name, sub.Name, err)
	}

	started := c.now()

	out, err := c.run(ctx, engine, citypes.RunInput{
		Revision:    revision.ID,
		Version:     decision.Version,
		Stage:       stage.Name,
		Substage:    sub.Name,
		Sync:        sub.Sync,
		Targets:     index.targets(p, sub.Targets),
		Params:      sub.Params,
		Repos:       checkouts(p, root, revision),
		Root:        root,
		SecretNames: index.secretNames,
		Spec:        orEmpty(engine.Spec),
	})
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("stage %q substage %q: %w", stage.Name, sub.Name, err)
	}

	afterTheRun, err := factoryadapter.Read(ctx, c.fs, c.git.Show, root, repoNames(p))
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("stage %q substage %q: %w", stage.Name, sub.Name, err)
	}

	if changed := afterTheRun.ChangesSince(index.files); changed != "" && out.Status == citypes.StatusPassed {
		out.Status = citypes.StatusFailed
		out.Message = "the run changed files that the revision names, so it did not test revision " + revision.ID +
			". run forge-factory lock before forge-ci apply\n" + changed
	}

	if out.Status == citypes.StatusPassed {
		if err := c.putArtifacts(ctx, engine, revision.ID, root, out.Forge); err != nil {
			return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("stage %q substage %q: keeping what it built: %w", stage.Name, sub.Name, err)
		}
	}

	run := citypes.Run{
		Revision:  revision.ID,
		Stage:     stage.Name,
		Substage:  sub.Name,
		Engine:    sub.Engine,
		Status:    out.Status,
		StartedAt: started,
		Duration:  c.now().Sub(started).Seconds(),
		Message:   out.Message,
		Output:    out.Output,
		Forge:     out.Forge,
	}

	gates, err := c.evaluateGates(ctx, index, sub, run)
	if err != nil {
		return citypes.Run{}, false, citypes.ArtifactOutput{}, fmt.Errorf("stage %q substage %q: %w", stage.Name, sub.Name, err)
	}

	run.Gates = gates

	return run, false, citypes.ArtifactOutput{}, c.keepRun(ctx, p, index, stage, sub, run, decision.versionOfTheRuns(), root)
}

func (c *Controller) evaluateGates(
	ctx context.Context,
	index engineIndex,
	sub config.Substage,
	run citypes.Run,
) ([]citypes.GateResult, error) {
	results := make([]citypes.GateResult, 0, len(sub.Gates))

	for _, alias := range sub.Gates {
		engine, err := index.require(alias, config.PortGate)
		if err != nil {
			return nil, err
		}

		var result citypes.GateResult

		if err := c.caller.Call(ctx, engine.Engine, ToolEvaluate,
			citypes.GateInput{Run: run, Spec: orEmpty(engine.Spec)}, &result); err != nil {
			return nil, err
		}

		result.Alias = alias
		results = append(results, result)
	}

	return results, nil
}

func (c *Controller) promote(
	ctx context.Context,
	index engineIndex,
	stage config.Stage,
	runs []citypes.Run,
) (bool, string, error) {
	if stage.Promotion == "" {
		for _, run := range runs {
			if run.Status != citypes.StatusPassed || !allGatesPassed(run) {
				return false, fmt.Sprintf("stage %q is not finished", stage.Name), nil
			}
		}

		return true, fmt.Sprintf("stage %q passed every substage", stage.Name), nil
	}

	engine, err := index.require(stage.Promotion, config.PortPromotion)
	if err != nil {
		return false, "", fmt.Errorf("stage %q: %w", stage.Name, err)
	}

	var out citypes.PromotionOutput

	if err := c.caller.Call(ctx, engine.Engine, ToolEvaluate,
		citypes.PromotionInput{Stage: stage.Name, Runs: runs, Spec: orEmpty(engine.Spec)}, &out); err != nil {
		return false, "", fmt.Errorf("stage %q: %w", stage.Name, err)
	}

	return out.Advance, out.Reason, nil
}

func (c *Controller) reconcileResources(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	root string,
	bootstrap bool,
	opts Options,
) ([]string, bool, bool, error) {
	owned, err := c.readOwnership(ctx, index)
	if err != nil {
		return nil, false, false, err
	}

	byManager := map[string][]citypes.Resource{}
	names := []string{}

	for _, engine := range p.Engines {
		var declared citypes.DeclareOutput

		if err := c.caller.Call(ctx, engine.Engine, ToolDeclare,
			citypes.DeclareInput{
				Spec: orEmpty(engine.Spec), Root: root, Stages: declaredStages(p, index), Repos: declaredRepos(p),
			}, &declared); err != nil {
			return nil, false, false, fmt.Errorf("asking engine %q what it needs: %w", engine.Alias, err)
		}

		if declared.SecretNames == nil {
			return nil, false, false, fmt.Errorf("engine %q %w", engine.Alias, ErrSilentAboutSecrets)
		}

		byManager[engine.Manager] = append(byManager[engine.Manager], declared.Resources...)
		names = append(names, declared.SecretNames...)
	}

	aliases := make([]string, 0, len(byManager))
	for alias := range byManager {
		aliases = append(aliases, alias)
	}

	sort.Strings(aliases)

	actions := []string{}
	changed := false
	published := false
	merged := map[string]citypes.Ownership{}

	for _, o := range owned {
		merged[o.Resource] = o
	}

	for _, alias := range aliases {
		manager, err := index.manager(alias)
		if err != nil {
			return nil, false, false, err
		}

		var out citypes.ReconcileOutput

		spec := orEmpty(manager.Spec)
		spec["root"] = root

		if err := c.caller.Call(ctx, manager.Engine, ToolReconcile, citypes.ReconcileInput{
			Manager:      alias,
			Resources:    byManager[alias],
			Owned:        owned,
			Bootstrap:    bootstrap,
			Spec:         spec,
			DryRun:       opts.DryRun,
			Force:        opts.Force,
			CommitPrefix: p.Versioning.CommitPrefix(),
		}, &out); err != nil {
			return nil, false, false, fmt.Errorf("manager %q: %w", alias, err)
		}

		if out.SecretNames == nil {
			return nil, false, false, fmt.Errorf("manager %q %w", alias, ErrSilentAboutSecrets)
		}

		actions = append(actions, out.Actions...)
		names = append(names, out.SecretNames...)

		if out.Changed {
			changed = true
		}

		if out.Published {
			published = true
		}

		for _, o := range out.Owned {
			merged[o.Resource] = o
		}
	}

	if !opts.DryRun {
		if err := c.writeOwnership(ctx, index, merged); err != nil {
			return nil, false, false, err
		}

		if err := c.writeSecretNames(ctx, index, SecretNamesKey, names); err != nil {
			return nil, false, false, err
		}
	}

	return actions, changed, published, nil
}

func declaredStages(p config.Pipeline, index engineIndex) []citypes.DeclaredStage {
	out := make([]citypes.DeclaredStage, 0, len(p.Stages))

	var earlier []string

	for _, stage := range p.Stages {
		subs := make([]citypes.DeclaredSubstage, 0, len(stage.Substages))
		names := make([]string, 0, len(stage.Substages))

		for _, sub := range stage.Substages {
			uses := sub.Uses
			if uses == nil && !hasArtifactEngine(index, stage) {
				uses = earlier
			}

			image, publicKeys := imageOf(index, sub)

			subs = append(subs, citypes.DeclaredSubstage{
				Name: sub.Name, DisplayName: sub.DisplayName, Needs: sub.Needs, Uses: uses, Image: image, PublicKeys: publicKeys,
			})
			names = append(names, stage.Name+"/"+sub.Name)
		}

		out = append(out, citypes.DeclaredStage{
			Name: stage.Name, DisplayName: stage.DisplayName, Publishes: publishes(p, index, stage), Substages: subs,
		})
		earlier = append(earlier, names...)
	}

	return out
}

func (c *Controller) readOwnership(ctx context.Context, index engineIndex) ([]citypes.Ownership, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindOwned, Key: OwnedKey, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, nil
	}

	var owned []citypes.Ownership
	if err := json.Unmarshal([]byte(out.Payload), &owned); err != nil {
		return nil, fmt.Errorf("reading the ownership record: %w", err)
	}

	return owned, nil
}

func (c *Controller) writeOwnership(
	ctx context.Context,
	index engineIndex,
	merged map[string]citypes.Ownership,
) error {
	owned := make([]citypes.Ownership, 0, len(merged))
	for _, o := range merged {
		owned = append(owned, o)
	}

	sort.Slice(owned, func(i, j int) bool { return owned[i].Resource < owned[j].Resource })

	return c.putJSON(ctx, index, KindOwned, OwnedKey, owned)
}

func (c *Controller) putJSON(ctx context.Context, index engineIndex, kind, key string, value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding %s %q: %w", kind, key, err)
	}

	return c.callState(ctx, index, ToolPut, citypes.StatePutInput{
		Kind: kind, Key: key, Payload: string(payload), Spec: index.stateSpec,
	}, nil)
}

func (c *Controller) callState(ctx context.Context, index engineIndex, tool string, in, out any) error {
	c.state.Lock()
	defer c.state.Unlock()

	if err := c.caller.Call(ctx, index.stateURI, tool, in, out); err != nil {
		return fmt.Errorf("state engine %q: %w", index.stateAlias, err)
	}

	return nil
}

func (c *Controller) run(ctx context.Context, engine config.Engine, in citypes.RunInput) (citypes.RunOutput, error) {
	var out citypes.RunOutput

	if err := c.caller.Call(ctx, engine.Engine, ToolRun, in, &out); err != nil {
		return citypes.RunOutput{}, err
	}

	return out, nil
}

func allGatesPassed(run citypes.Run) bool {
	for _, gate := range run.Gates {
		if gate.Status != citypes.StatusPassed {
			return false
		}
	}

	return true
}

func runKey(revision, stage, substage string) string {
	return revision + "/" + stage + "/" + substage
}

func checkouts(p config.Pipeline, root string, revision citypes.Revision) []citypes.RepoCheckout {
	out := make([]citypes.RepoCheckout, 0, len(p.Repos))

	for _, repo := range p.Repos {
		out = append(out, citypes.RepoCheckout{
			Name:  repo.Name,
			Path:  filepath.Join(root, repo.Name),
			SHA:   revision.Repos[repo.Name],
			Needs: repo.Needs,
		})
	}

	return out
}

func declaredRepos(p config.Pipeline) []citypes.DeclaredRepo {
	out := make([]citypes.DeclaredRepo, 0, len(p.Repos))

	for _, repo := range p.Repos {
		out = append(out, citypes.DeclaredRepo{Name: repo.Name})
	}

	return out
}
