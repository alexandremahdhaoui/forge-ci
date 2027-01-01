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

package pipelinecontroller_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/pipelinecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/reconcilecontrollermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var (
	errBoom = errors.New("boom")
	nothing = reconcilecontroller.Options{}
)

const minimal = `
name: demo
managers:
  - alias: local
    engine: "forge://x/cmd/m@v0.1.0"
engines:
  - alias: here
    type: compute
    engine: "forge://x/cmd/c@v0.1.0"
    manager: local
  - alias: st
    type: state
    engine: "forge://x/cmd/s@v0.1.0"
    manager: local
state: st
targets:
  - alias: build
    binary: forge
    args:
      - test-all
stages:
  - name: build
    substages:
      - name: default
        engine: here
        targets:
          - build
`

type mark struct {
	wasSet bool
	err    error
	calls  int
}

func (m *mark) Set() (bool, error) {
	m.calls++

	return m.wasSet, m.err
}

func written(t *testing.T, body string) pipelinecontroller.Input {
	t.Helper()

	path := filepath.Join(t.TempDir(), "forge-ci.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return pipelinecontroller.Input{Config: path}
}

func with(t *testing.T) (*pipelinecontroller.Controller, *reconcilecontrollermock.MockReconciler, *mark) {
	t.Helper()

	reconciler, applying := reconcilecontrollermock.NewMockReconciler(t), &mark{}

	return pipelinecontroller.New(pipelinecontroller.Parts{
		Files: fsadapter.New(), Mark: applying, Reconcile: reconciler,
	}), reconciler, applying
}

func passingReport() reconcilecontroller.Report {
	return reconcilecontroller.Report{
		Revision: citypes.Revision{ID: "rev123", Repos: map[string]string{"repo-a": "abcdef0123456789"}},
		Actions:  []string{"created directory /tmp/state"},
		Stages: []reconcilecontroller.StageReport{{
			Name:    "build",
			Advance: true,
			Reason:  "all good",
			Runs: []citypes.Run{{
				Substage: "default",
				Status:   citypes.StatusPassed,
				Gates:    []citypes.GateResult{{Alias: "approve", Status: citypes.StatusPassed, Message: "approved"}},
				Forge: &citypes.ForgeResult{TestReports: []forge.TestReport{{
					Stage: "unit", Status: "passed",
					TestStats: forge.TestStats{Total: 37},
					Coverage:  forge.Coverage{Percentage: 96.4},
				}}},
			}},
		}},
	}
}

func blockedReport() reconcilecontroller.Report {
	r := passingReport()
	r.Stages[0].Advance = false
	r.Stages[0].Reason = "a gate is not satisfied"
	r.Stages[0].Runs[0].Status = citypes.StatusFailed
	r.Stages[0].Runs[0].Message = "two tests failed"
	r.Stages[0].Runs[0].Output = "first line\nsecond line\n"

	return r
}

func TestValidateCountsThePartsAndNamesTheStages(t *testing.T) {
	pipeline, _, _ := with(t)

	text, err := pipeline.Validate(t.Context(), written(t, minimal).Config)
	require.NoError(t, err)
	require.Equal(t, "demo: 0 repos, 2 engines, 1 stages\n  1. build (1 substages)\n", text)
}

func TestEveryReportOfAnApplyIsPrintedComplete(t *testing.T) {
	waiting, released := passingReport(), passingReport()
	waiting.Waiting = "newer commits that wait for the next run: 2 (golden-go 2)"
	waiting.NothingNew = true
	waiting.Actions = nil
	waiting.Stages[0].Runs = nil
	waiting.Revision.Repos = nil
	released.Stages = nil
	released.Revision.Repos = nil
	released.Actions = nil
	released.Released = []citypes.ArtifactOutput{{URL: "http://releases/1", Tagged: []string{"repo-a", "repo-b"}}}

	for name, one := range map[string]struct {
		report reconcilecontroller.Report
		text   string
	}{
		"a green run": {passingReport(), "revision rev123\n  repo-a abcdef012345\n  created directory /tmp/state\n" +
			"stage build: all good\n  default passed\n    gate approve passed approved\n    forge unit passed 37 tests 96.4% coverage\n"},
		"commits that wait": {waiting, "revision rev123\n" +
			"nothing new: revision rev123 already ran green; every run below was reused from the recorded state\n" +
			"stage build: all good\nnewer commits that wait for the next run: 2 (golden-go 2)\n"},
		"a release": {released, "revision rev123\nreleased http://releases/1 (tagged repo-a, repo-b)\n"},
		"a superseded run": {
			reconcilecontroller.Report{Superseded: true, Actions: []string{"converged file notify.yaml", "pushed repo-a\nto main"}},
			"reconcile changed this pipeline's own resources and settled them\nthis run is superseded by the run those changes trigger\n" +
				"  converged file notify.yaml\n  pushed repo-a\n  to main\nself-reconcile: superseded\n",
		},
		"a converged self reconcile": {
			reconcilecontroller.Report{Reconciliation: reconcilecontroller.ReconciliationConverged, Actions: []string{"kept file notify.yaml"}},
			"  kept file notify.yaml\nself-reconcile: converged\n",
		},
		"a plan": {
			reconcilecontroller.Report{Planned: true, Actions: []string{"would converge file notify.yaml"}},
			"this is a plan, nothing was written\n  would converge file notify.yaml\n",
		},
		"an empty plan": {
			reconcilecontroller.Report{Planned: true},
			"this is a plan, nothing was written\n  everything already matches what is declared\n",
		},
		"a skipped evaluation": {
			reconcilecontroller.Report{
				Revision: citypes.Revision{ID: "abc"}, Skipped: true, Reason: "Nothing to release.",
				Actions: []string{"kept file notify.yaml"}, Evaluation: reconcilecontroller.EvaluationSkip,
			},
			"revision abc\nskipped: Nothing to release.\n  kept file notify.yaml\nevaluate: skip\n",
		},
		"an evaluation": {
			reconcilecontroller.Report{
				Revision: citypes.Revision{ID: "abc"}, Actions: []string{"kept file notify.yaml"}, Evaluation: reconcilecontroller.EvaluationProceed,
			},
			"revision abc\n  kept file notify.yaml\nevaluate: proceed\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			pipeline, reconciler, applying := with(t)
			reconciler.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, nothing).Return(one.report, nil).Once()

			text, err := pipeline.Apply(t.Context(), written(t, minimal), nothing)
			require.NoError(t, err)
			require.Equal(t, one.text, text)
			require.Equal(t, 1, applying.calls)
		})
	}
}

func TestABlockedApplyAnswersItsReportAndTheReasonWithoutTheOutputThatTheLogHoldsAlready(t *testing.T) {
	pipeline, reconciler, _ := with(t)
	reconciler.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, nothing).Return(blockedReport(), nil).Once()

	text, err := pipeline.Apply(t.Context(), written(t, minimal), nothing)
	require.ErrorIs(t, err, pipelinecontroller.ErrBlocked)
	require.EqualError(t, err, "the pipeline did not advance: a gate is not satisfied")
	require.Contains(t, text, "  default failed (two tests failed)\n")
	require.NotContains(t, text, "first line")
}

func TestStatusAndBootstrapOfABlockedPipelineAreNoErrorAndShowTheOutputOfTheFailedRun(t *testing.T) {
	pipeline, reconciler, applying := with(t)
	reconciler.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(blockedReport(), nil).Once()
	reconciler.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Force: true}).Return(blockedReport(), nil).Once()

	status, err := pipeline.Status(t.Context(), written(t, minimal))
	require.NoError(t, err)
	require.Contains(t, status, "  default failed (two tests failed)\n    | first line\n    | second line\n")

	bootstrap, err := pipeline.Bootstrap(t.Context(), written(t, minimal), reconcilecontroller.Options{Force: true})
	require.NoError(t, err)
	require.Equal(t, status, bootstrap)
	require.Zero(t, applying.calls, "only an apply marks the programs that it starts")
}

func TestAPassingRunDoesNotShowItsOutput(t *testing.T) {
	report := passingReport()
	report.Stages[0].Runs[0].Output = "lots of noise\n"

	pipeline, reconciler, _ := with(t)
	reconciler.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(report, nil).Once()

	text, err := pipeline.Status(t.Context(), written(t, minimal))
	require.NoError(t, err)
	require.NotContains(t, text, "lots of noise")
}

func TestPollSaysWhetherSomethingMoved(t *testing.T) {
	for want, moved := range map[string]citypes.TriggerOutput{
		"nothing moved\n": {},
		"changed: on-change: the watched repos moved\n": {Changed: true, Reason: "on-change: the watched repos moved"},
	} {
		pipeline, reconciler, _ := with(t)
		reconciler.EXPECT().Poll(mock.Anything, mock.Anything, mock.Anything).Return(moved, nil).Once()

		text, err := pipeline.Poll(t.Context(), written(t, minimal))
		require.NoError(t, err)
		require.Equal(t, want, text)
	}
}

type command func(context.Context, *pipelinecontroller.Controller, pipelinecontroller.Input) (string, error)

var commandsWithAPipelineFile = map[string]command{
	"validate": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Validate(ctx, in.Config)
	},
	"bootstrap": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Bootstrap(ctx, in, nothing)
	},
	"apply": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Apply(ctx, in, nothing)
	},
	"status": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Status(ctx, in)
	},
	"graph": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Graph(ctx, in)
	},
	"poll": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Poll(ctx, in)
	},
	"abandon": func(ctx context.Context, c *pipelinecontroller.Controller, in pipelinecontroller.Input) (string, error) {
		return c.Release(ctx, pipelinecontroller.Release{Input: in, Abandon: "v1.0.0"})
	},
}

func TestEveryCommandNamesThePipelineFileThatItRefuses(t *testing.T) {
	wrongState := written(t, strings.Replace(minimal, "state: st", "state: here", 1))
	twoStates := written(t, minimal+"\nstate: here\n")

	for name, run := range commandsWithAPipelineFile {
		t.Run(name, func(t *testing.T) {
			pipeline, _, _ := with(t)

			_, err := run(t.Context(), pipeline, pipelinecontroller.Input{Config: "/nope/forge-ci.yaml"})
			require.ErrorContains(t, err, "reading /nope/forge-ci.yaml: ")

			_, err = run(t.Context(), pipeline, wrongState)
			require.ErrorContains(t, err, "validating "+wrongState.Config+": ")
			require.ErrorContains(t, err, "want state")

			_, err = run(t.Context(), pipeline, twoStates)
			require.ErrorContains(t, err, `duplicate key "state"`)
		})
	}
}

func TestEveryCommandPassesTheAbsoluteRootAndTheErrorOn(t *testing.T) {
	input := written(t, minimal)
	directory := filepath.Dir(input.Config)
	t.Chdir(directory)

	for given, want := range map[pipelinecontroller.Input]string{
		input:                                directory,
		{Config: "forge-ci.yaml"}:            directory,
		{Config: "forge-ci.yaml", Root: "."}: directory,
		{Config: "forge-ci.yaml", Root: "./below"}:    filepath.Join(directory, "below"),
		{Config: "forge-ci.yaml", Root: "/elsewhere"}: "/elsewhere",
	} {
		for name, run := range commandsWithAPipelineFile {
			if name == "validate" {
				continue
			}

			pipeline, reconciler, _ := with(t)
			expect := reconciler.EXPECT()

			switch name {
			case "bootstrap":
				expect.Bootstrap(mock.Anything, mock.Anything, want, nothing).Return(reconcilecontroller.Report{}, errBoom).Once()
			case "apply":
				expect.Apply(mock.Anything, mock.Anything, want, nothing).Return(reconcilecontroller.Report{}, errBoom).Once()
			case "poll":
				expect.Poll(mock.Anything, mock.Anything, want).Return(citypes.TriggerOutput{}, errBoom).Once()
			case "abandon":
				expect.Abandon(mock.Anything, mock.Anything, want, "v1.0.0").Return("", errBoom).Once()
			default:
				expect.Status(mock.Anything, mock.Anything, want).Return(reconcilecontroller.Report{}, errBoom).Once()
			}

			text, err := run(t.Context(), pipeline, given)
			require.ErrorIs(t, err, errBoom, "%s %v", name, given)
			require.Empty(t, text)
		}
	}
}

func TestApplyRefusesToRunInsideOfApply(t *testing.T) {
	pipeline, _, applying := with(t)
	applying.wasSet = true

	_, err := pipeline.Apply(t.Context(), written(t, minimal), nothing)
	require.ErrorIs(t, err, pipelinecontroller.ErrRecurse)
	require.ErrorContains(t, err, "the loop calling itself")

	applying.wasSet, applying.err = false, errBoom

	_, err = pipeline.Apply(t.Context(), written(t, minimal), nothing)
	require.ErrorIs(t, err, errBoom)
}

func TestTheFlagsOfAnApplyNeedEachOther(t *testing.T) {
	for says, options := range map[string]reconcilecontroller.Options{
		`--phase "deploy" is not one of self-reconcile, evaluate, stages`: {Phase: "deploy"},
		"--stage works alone or with --phase stages":                      {Phase: "evaluate", Stage: "build"},
		"--substage needs --stage":                                        {Phase: "stages", Substage: "default"},
		"--revision needs --phase stages; every other phase":              {Revision: "abc"},
	} {
		pipeline, _, _ := with(t)

		_, err := pipeline.Apply(t.Context(), written(t, minimal), options)
		require.ErrorIs(t, err, pipelinecontroller.ErrFlags)
		require.ErrorContains(t, err, says)
	}

	for _, phase := range []string{"self-reconcile", "evaluate"} {
		pipeline, _, _ := with(t)

		_, err := pipeline.Apply(t.Context(), written(t, minimal), reconcilecontroller.Options{Phase: phase, Revision: "abc"})
		require.ErrorIs(t, err, pipelinecontroller.ErrFlags)
	}

	for _, options := range []reconcilecontroller.Options{
		{Stage: "build"},
		{Stage: "build", Substage: "default"},
		{Phase: "self-reconcile"},
		{Phase: "evaluate"},
		{Phase: "stages", Stage: "build", Substage: "default", Revision: "abc"},
		{DryRun: true},
	} {
		pipeline, reconciler, _ := with(t)
		reconciler.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, options).Return(passingReport(), nil).Once()

		_, err := pipeline.Apply(t.Context(), written(t, minimal), options)
		require.NoError(t, err)
	}
}

type publisher struct {
	token  []string
	called []string
	err    error
}

func (p *publisher) Publish(_ context.Context, directory, repo, tag, sha string) (releasecontroller.Report, error) {
	p.called = []string{directory, repo, tag, sha}

	return releasecontroller.Report{Reason: "published", URL: "http://releases/1"}, p.err
}

func TestAReleaseNeedsNoPipelineFileAndReportsItsAddress(t *testing.T) {
	github := &publisher{}
	pipeline := pipelinecontroller.New(pipelinecontroller.Parts{
		Publisher: func(tokenEnv, apiBaseURL string) releasecontroller.Publisher {
			github.token = []string{tokenEnv, apiBaseURL}

			return github
		},
	})

	release := pipelinecontroller.Release{
		Repository: "o/r", Tag: "v0.2.0", Commit: "abc", Directory: "a-repo", TokenEnv: "A_TOKEN", APIBaseURL: "http://fake",
	}

	text, err := pipeline.Release(t.Context(), release)
	require.NoError(t, err)
	require.Equal(t, "v0.2.0: published http://releases/1\n", text)
	require.Equal(t, []string{"a-repo", "o/r", "v0.2.0", "abc"}, github.called)
	require.Equal(t, []string{"A_TOKEN", "http://fake"}, github.token)

	github.err = errBoom
	_, err = pipeline.Release(t.Context(), release)
	require.ErrorIs(t, err, errBoom)
}

func TestAPersonGivesAReleaseUpByItsTag(t *testing.T) {
	input := written(t, minimal)
	t.Chdir(filepath.Dir(input.Config))

	pipeline, reconciler, _ := with(t)
	reconciler.EXPECT().Abandon(mock.Anything, mock.Anything, filepath.Dir(input.Config), "v0.73.0").
		Return("Ada gave release v0.73.0 up", nil).Twice()

	for _, release := range []pipelinecontroller.Release{{Abandon: "v0.73.0", Input: input}, {Abandon: "v0.73.0"}} {
		text, err := pipeline.Release(t.Context(), release)
		require.NoError(t, err)
		require.Equal(t, "Ada gave release v0.73.0 up\n", text)
	}
}

func TestTheFlagsThatGiveAReleaseUpAndThatPublishOneDoNotMix(t *testing.T) {
	for _, release := range []pipelinecontroller.Release{
		{Abandon: "v0.73.0", Repository: "o/r"},
		{Abandon: "v0.73.0", Tag: "v0.73.0"},
		{Abandon: "v0.73.0", Commit: "abc"},
		{Tag: "v0.73.0", Input: pipelinecontroller.Input{Config: "forge-ci.yaml"}},
		{Tag: "v0.73.0", Input: pipelinecontroller.Input{Root: "a-directory"}},
	} {
		pipeline, _, _ := with(t)

		_, err := pipeline.Release(t.Context(), release)
		require.ErrorIs(t, err, pipelinecontroller.ErrFlags)
	}
}

type signatures struct {
	called []string
	err    error
}

func (s *signatures) Verify(digests string, paths []string) error {
	s.called = append([]string{"Verify", digests}, paths...)

	return s.err
}

func (s *signatures) VerifyRegistryKey(secret, signature string) error {
	s.called = []string{"VerifyRegistryKey", secret, signature}

	return s.err
}

func (s *signatures) VerifyImageKey(secret, signature, publicKeys string) error {
	s.called = []string{"VerifyImageKey", secret, signature, publicKeys}

	return s.err
}

func TestVerifyReportsWhatItVerified(t *testing.T) {
	keys := &signatures{}
	pipeline := pipelinecontroller.New(pipelinecontroller.Parts{Signatures: keys})

	text, err := pipeline.Verify(t.Context(), "SHA256SUMS", []string{"a.tar", "records"})
	require.NoError(t, err)
	require.Equal(t, "verified a.tar, records\n", text)
	require.Equal(t, []string{"Verify", "SHA256SUMS", "a.tar", "records"}, keys.called)

	for digests, paths := range map[string][]string{"": {"a.tar"}, "SHA256SUMS": nil} {
		_, err = pipeline.Verify(t.Context(), digests, paths)
		require.ErrorContains(t, err, "usage: forge-ci verify --digests")
	}

	keys.err = errBoom
	text, err = pipeline.Verify(t.Context(), "SHA256SUMS", []string{"a.tar"})
	require.ErrorIs(t, err, errBoom)
	require.Empty(t, text)
}

func TestVerifyKeyComparesOneSecretWithOneKindOfPublicKey(t *testing.T) {
	keys := &signatures{}
	pipeline := pipelinecontroller.New(pipelinecontroller.Parts{Signatures: keys})

	registry := pipelinecontroller.PrivateKey{Secret: "KEY", Signature: "key.sig", IsRegistry: true}
	image := pipelinecontroller.PrivateKey{Secret: "KEY", Signature: "key.sig", PublicKeys: "image-keys.pem"}

	text, err := pipeline.VerifyKey(t.Context(), registry)
	require.NoError(t, err)
	require.Equal(t, "the private key in the secret KEY belongs to its public key\n", text)
	require.Equal(t, []string{"VerifyRegistryKey", "KEY", "key.sig"}, keys.called)

	_, err = pipeline.VerifyKey(t.Context(), image)
	require.NoError(t, err)
	require.Equal(t, []string{"VerifyImageKey", "KEY", "key.sig", "image-keys.pem"}, keys.called)

	for _, wrong := range []pipelinecontroller.PrivateKey{
		{Signature: "key.sig", IsRegistry: true},
		{Secret: "KEY", IsRegistry: true},
		{Secret: "KEY", Signature: "key.sig"},
		{Secret: "KEY", Signature: "key.sig", IsRegistry: true, PublicKeys: "image-keys.pem"},
	} {
		_, err = pipeline.VerifyKey(t.Context(), wrong)
		require.ErrorContains(t, err, "usage: forge-ci verify-key")
	}

	keys.err = errBoom
	text, err = pipeline.VerifyKey(t.Context(), registry)
	require.ErrorIs(t, err, errBoom)
	require.Empty(t, text)
}

func TestGraphShowsTheStateOfEverySubstageAndGate(t *testing.T) {
	withGate := strings.Replace(minimal, "        targets:\n          - build\n",
		"        targets:\n          - build\n        gates:\n          - approve\n", 1)
	withGate = strings.Replace(withGate, "  - alias: st\n",
		"  - alias: approve\n    type: gate\n    engine: \"forge://x/cmd/g@v0.1.0\"\n    manager: local\n  - alias: st\n", 1)

	for name, one := range map[string]struct {
		report reconcilecontroller.Report
		shows  []string
	}{
		"green": {passingReport(), []string{
			`revision["revision rev123<br/>repo-a abcdef012345"]`, `subgraph s0["build"]`, `:::passed`,
			`{{"gate approve<br/>passed"}}:::passed`, `done(["released"])`, `classDef passed`,
			`subgraph engines["engines and managers"]`, `<i>compute</i>`, `trigger["manual"]`,
		}},
		"red":          {blockedReport(), []string{`<br/>failed"]:::failed`}},
		"without runs": {reconcilecontroller.Report{}, []string{`revision none`, `<br/>pending"]:::pending`, `{{"gate approve<br/>pending"}}:::pending`}},
	} {
		t.Run(name, func(t *testing.T) {
			pipeline, reconciler, _ := with(t)
			reconciler.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(one.report, nil).Once()

			text, err := pipeline.Graph(t.Context(), written(t, withGate))
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(text, "flowchart LR\n"), text)

			for _, line := range one.shows {
				require.Contains(t, text, line)
			}
		})
	}
}
