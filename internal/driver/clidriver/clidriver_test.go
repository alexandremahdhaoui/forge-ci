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

package clidriver_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/driver/clidriver"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/clidrivermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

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
    args: [test-all]
stages:
  - name: build
    substages:
      - name: default
        engine: here
        targets: [build]
`

func write(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "forge-ci.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	return path
}

func passingReport() reconcilecontroller.Report {
	return reconcilecontroller.Report{
		Revision: citypes.Revision{ID: "rev123", Repos: map[string]string{"golden-rust": "abcdef0123456789"}},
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

	return r
}

func TestValidateReportsTheShape(t *testing.T) {
	var out bytes.Buffer

	err := clidriver.New(&out, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"validate", "--config", write(t, minimal)})
	require.NoError(t, err)
	require.Contains(t, out.String(), "demo: 0 repos, 2 engines, 1 stages")
	require.Contains(t, out.String(), "1. build (1 substages)")
}

func TestApplyRendersTheWholeReport(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(passingReport(), nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.NoError(t, err)

	text := out.String()
	require.Contains(t, text, "revision rev123")
	require.Contains(t, text, "golden-rust abcdef012345")
	require.Contains(t, text, "created directory /tmp/state")
	require.Contains(t, text, "stage build: all good")
	require.Contains(t, text, "default passed")
	require.Contains(t, text, "gate approve passed approved")
	require.Contains(t, text, "forge unit passed 37 tests 96.4% coverage")
}

func TestASupersededApplyReportsLoudlyAndDoesNotFail(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(reconcilecontroller.Report{
		Superseded: true,
		Actions: []string{
			"converged file golden-go/.github/workflows/notify.yaml",
			"committed and pushed golden-go @ 3f1c9a2b4d5e to main",
		},
	}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.NoError(t, err)

	text := out.String()
	require.Contains(t, text, "reconcile changed this pipeline's own resources and settled them")
	require.Contains(t, text, "superseded by the run those changes trigger")
	require.Contains(t, text, "converged file golden-go/.github/workflows/notify.yaml")
	require.Contains(t, text, "committed and pushed golden-go @ 3f1c9a2b4d5e to main")
	require.NotContains(t, text, "revision ",
		"no revision was resolved, so printing an empty one would read as a bug")
	require.True(t, strings.HasSuffix(text, "self-reconcile: superseded\n"),
		"the last line is the word a rendered workflow reads to stop the jobs after the reconcile; got %q", text)
}

func TestAConvergedSelfReconcilePhaseEndsOnItsWord(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(reconcilecontroller.Report{
		Reconciliation: reconcilecontroller.ReconciliationConverged,
		Actions:        []string{"kept file golden-go/.github/workflows/notify.yaml"},
	}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "self-reconcile"})
	require.NoError(t, err)

	text := out.String()
	require.Contains(t, text, "kept file golden-go/.github/workflows/notify.yaml")
	require.True(t, strings.HasSuffix(text, "self-reconcile: converged\n"), "got %q", text)
	require.NotContains(t, text, "superseded")
	require.NotContains(t, text, "revision ")
}

func TestADryRunSaysItIsAPlanAndPrintsNoRevision(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{DryRun: true}).
		Return(reconcilecontroller.Report{
			Planned: true,
			Actions: []string{"would converge file golden-go/.github/workflows/notify.yaml"},
		}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--dry-run"})
	require.NoError(t, err)

	text := out.String()
	require.Contains(t, text, "this is a plan, nothing was written")
	require.Contains(t, text, "would converge file golden-go/.github/workflows/notify.yaml")
	require.NotContains(t, text, "revision ")
	require.NotContains(t, text, "stage ")
}

func TestAnEmptyPlanSaysEverythingAlreadyMatches(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(reconcilecontroller.Report{Planned: true}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"bootstrap", "--config", write(t, minimal), "--dry-run"})
	require.NoError(t, err)
	require.Contains(t, out.String(), "everything already matches what is declared")
}

func TestForceReachesTheReconcile(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Force: true}).
		Return(passingReport(), nil).Once()

	require.NoError(t, clidriver.New(&out, r).Run(context.Background(),
		[]string{"bootstrap", "--config", write(t, minimal), "--force"}))
}

func TestApplyFailsWhenThePipelineDidNotAdvance(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(blockedReport(), nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.ErrorIs(t, err, clidriver.ErrBlocked)
	require.Contains(t, err.Error(), "a gate is not satisfied")
	require.Contains(t, out.String(), "default failed (two tests failed)")
}

func TestStatusNeverFailsOnABlockedPipeline(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(blockedReport(), nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"status", "--config", write(t, minimal)})
	require.NoError(t, err)
}

func TestBootstrapNeverFailsOnABlockedPipeline(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(blockedReport(), nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"bootstrap", "--config", write(t, minimal)})
	require.NoError(t, err)
}

func TestPollSaysWhenNothingMoved(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Poll(mock.Anything, mock.Anything, mock.Anything).Return(citypes.TriggerOutput{}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"poll", "--config", write(t, minimal)})
	require.NoError(t, err)
	require.Equal(t, "nothing moved\n", out.String())
}

func TestPollSaysWhatMoved(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Poll(mock.Anything, mock.Anything, mock.Anything).
		Return(citypes.TriggerOutput{Changed: true, Reason: "on-change: the watched repos moved"}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"poll", "--config", write(t, minimal)})
	require.NoError(t, err)
	require.Contains(t, out.String(), "changed: on-change: the watched repos moved")
}

func TestEveryVerbPropagatesAnError(t *testing.T) {
	for _, verb := range []string{"bootstrap", "apply", "status", "poll"} {
		t.Run(verb, func(t *testing.T) {
			r := clidrivermock.NewMockReconciler(t)

			switch verb {
			case "bootstrap":
				r.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Return(reconcilecontroller.Report{}, errBoom).Once()
			case "apply":
				r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Return(reconcilecontroller.Report{}, errBoom).Once()
			case "status":
				r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).
					Return(reconcilecontroller.Report{}, errBoom).Once()
			case "poll":
				r.EXPECT().Poll(mock.Anything, mock.Anything, mock.Anything).
					Return(citypes.TriggerOutput{}, errBoom).Once()
			}

			err := clidriver.New(&bytes.Buffer{}, r).
				Run(context.Background(), []string{verb, "--config", write(t, minimal)})
			require.ErrorIs(t, err, errBoom)
		})
	}
}

func TestTheRootDefaultsToThePipelineDirectory(t *testing.T) {
	path := write(t, minimal)

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, filepath.Dir(path), mock.Anything).Return(passingReport(), nil).Once()

	require.NoError(t, clidriver.New(&bytes.Buffer{}, r).
		Run(context.Background(), []string{"apply", "--config", path}))
}

func TestAnExplicitRootWins(t *testing.T) {
	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, "/elsewhere", mock.Anything).Return(passingReport(), nil).Once()

	require.NoError(t, clidriver.New(&bytes.Buffer{}, r).
		Run(context.Background(), []string{"apply", "--config", write(t, minimal), "--root", "/elsewhere"}))
}

func TestValidateNamesTheFileItRejected(t *testing.T) {
	path := write(t, strings.Replace(minimal, "state: st", "state: here", 1))

	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"validate", "--config", path})
	require.Error(t, err)
	require.Contains(t, err.Error(), path)
	require.Contains(t, err.Error(), "want state")
}

func TestDuplicateKeyIsRejected(t *testing.T) {
	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"validate", "--config", write(t, minimal+"\nstate: here\n")})
	require.Error(t, err)
	require.Contains(t, err.Error(), `duplicate key "state"`)
}

func TestMissingFileIsNotAValidationError(t *testing.T) {
	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"validate", "--config", "/nope/forge-ci.yaml"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "reading /nope/forge-ci.yaml")
}

func TestNoArgsIsUsage(t *testing.T) {
	require.ErrorIs(t,
		clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).Run(context.Background(), nil),
		clidriver.ErrUsage)
}

func TestUnknownSubcommandIsUsage(t *testing.T) {
	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"deploy", "--config", write(t, minimal)})
	require.ErrorIs(t, err, clidriver.ErrUsage)
	require.Contains(t, err.Error(), "deploy")
}

func TestABadFlagIsReported(t *testing.T) {
	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		Run(context.Background(), []string{"apply", "--nope"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "parsing flags")
}

func TestAFailingWriterIsReported(t *testing.T) {
	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(passingReport(), nil).Once()

	err := clidriver.New(brokenWriter{}, r).
		Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "writing report")
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errBoom }

func TestApplyRefusesToRunInsideApply(t *testing.T) {
	err := clidriver.New(&bytes.Buffer{}, clidrivermock.NewMockReconciler(t)).
		AlreadyApplying(true).
		Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.ErrorIs(t, err, clidriver.ErrRecurse)
	require.Contains(t, err.Error(), "the loop calling itself")
}

func TestTheOtherVerbsStillWorkInsideApply(t *testing.T) {
	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Bootstrap(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(passingReport(), nil).Once()

	require.NoError(t, clidriver.New(&bytes.Buffer{}, r).
		AlreadyApplying(true).
		Run(context.Background(), []string{"bootstrap", "--config", write(t, minimal)}))
}

func TestAnApplyNamesAFailedRunAndDoesNotRepeatTheOutputThatTheLogHoldsAlready(t *testing.T) {
	var out bytes.Buffer

	report := blockedReport()
	report.Stages[0].Runs[0].Message = "target exited 1"
	report.Stages[0].Runs[0].Output = "two tests failed\nsecond line\n"

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(report, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"apply", "--config", write(t, minimal)})
	require.ErrorIs(t, err, clidriver.ErrBlocked)
	require.Contains(t, out.String(), "failed (target exited 1)")
	require.NotContains(t, out.String(), "two tests failed")
}

func TestTheStatusPrintsTheKeptOutputOfAFailedRun(t *testing.T) {
	var out bytes.Buffer

	report := blockedReport()
	report.Stages[0].Runs[0].Output = "two tests failed\nsecond line\n"

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(report, nil).Once()

	require.NoError(t, clidriver.New(&out, r).
		Run(context.Background(), []string{"status", "--config", write(t, minimal)}))
	require.Contains(t, out.String(), "    | two tests failed")
	require.Contains(t, out.String(), "    | second line")
}

func TestAPassingRunDoesNotPrintItsOutput(t *testing.T) {
	var out bytes.Buffer

	report := passingReport()
	report.Stages[0].Runs[0].Output = "lots of noise\n"

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(report, nil).Once()

	require.NoError(t, clidriver.New(&out, r).
		Run(context.Background(), []string{"apply", "--config", write(t, minimal)}))
	require.NotContains(t, out.String(), "lots of noise")
}

func TestGraphRendersMermaidFromLiveState(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(passingReport(), nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(), []string{"graph", "--config", write(t, minimal)})
	require.NoError(t, err)

	text := out.String()
	require.True(t, strings.HasPrefix(text, "flowchart LR\n"))
	require.Contains(t, text, `revision["revision rev123<br/>golden-rust abcdef012345"]`)
	require.Contains(t, text, `subgraph s0["build"]`)
	require.Contains(t, text, ":::passed")
	require.Contains(t, text, `done(["released"])`)
	require.Contains(t, text, "classDef passed")
}

func TestGraphShowsAFailureInRed(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(blockedReport(), nil).Once()

	require.NoError(t, clidriver.New(&out, r).
		Run(context.Background(), []string{"graph", "--config", write(t, minimal)}))
	require.Contains(t, out.String(), ":::failed")
}

func TestGraphMarksUnrunSubstagesPending(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).
		Return(reconcilecontroller.Report{}, nil).Once()

	require.NoError(t, clidriver.New(&out, r).
		Run(context.Background(), []string{"graph", "--config", write(t, minimal)}))

	text := out.String()
	require.Contains(t, text, ":::pending")
	require.Contains(t, text, "revision none")
	require.Contains(t, text, `trigger["manual"]`)
}

func TestGraphShowsGatesAndEngines(t *testing.T) {
	var out bytes.Buffer

	withGate := strings.Replace(minimal, `        targets: [build]`,
		`        targets: [build]
        gates: [approve]`, 1)
	withGate = strings.Replace(withGate, `  - alias: st`,
		`  - alias: approve
    type: gate
    engine: "forge://x/cmd/g@v0.1.0"
    manager: local
  - alias: st`, 1)

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).Return(passingReport(), nil).Once()

	require.NoError(t, clidriver.New(&out, r).
		Run(context.Background(), []string{"graph", "--config", write(t, withGate)}))

	text := out.String()
	require.Contains(t, text, "gate approve")
	require.Contains(t, text, `subgraph engines["engines and managers"]`)
	require.Contains(t, text, "<i>compute</i>")
}

func TestGraphPropagatesAnError(t *testing.T) {
	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Status(mock.Anything, mock.Anything, mock.Anything).
		Return(reconcilecontroller.Report{}, errBoom).Once()

	err := clidriver.New(&bytes.Buffer{}, r).
		Run(context.Background(), []string{"graph", "--config", write(t, minimal)})
	require.ErrorIs(t, err, errBoom)
}

func TestTheRootReachesTheEnginesAbsolute(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "forge-ci.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(minimal), 0o600))

	cwd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))

	t.Cleanup(func() { _ = os.Chdir(cwd) })

	for name, args := range map[string][]string{
		"a dot root":      {"apply", "--config", "forge-ci.yaml", "--root", "."},
		"a relative root": {"apply", "--config", "forge-ci.yaml", "--root", "./"},
		"no root at all":  {"apply", "--config", "forge-ci.yaml"},
		"an absolute root": {
			"apply", "--config", "forge-ci.yaml", "--root", dir,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var seen string

			r := clidrivermock.NewMockReconciler(t)
			r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				RunAndReturn(func(
					_ context.Context, _ config.Pipeline, root string, _ reconcilecontroller.Options,
				) (reconcilecontroller.Report, error) {
					seen = root

					return passingReport(), nil
				}).Once()

			var out bytes.Buffer

			require.NoError(t, clidriver.New(&out, r).Run(context.Background(), args))
			require.True(t, filepath.IsAbs(seen),
				"engines join paths against this from a working directory nobody promises; got %q", seen)
		})
	}
}

func TestASkippedApplyReportsTheReasonAndTheWord(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Phase: "evaluate"}).
		Return(reconcilecontroller.Report{
			Revision:   citypes.Revision{ID: "abc123def456"},
			Version:    "v0.5.6",
			Skipped:    true,
			Reason:     "Nothing to release. No repo in the release set has a new commit since v0.5.6.",
			Evaluation: reconcilecontroller.EvaluationSkip,
		}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "evaluate"})
	require.NoError(t, err)
	require.Contains(t, out.String(), "skipped: Nothing to release. No repo in the release set has a new commit since v0.5.6.")
	require.True(t, strings.HasSuffix(out.String(), "evaluate: skip\n"), out.String())

	out.Reset()
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Phase: "evaluate"}).
		Return(reconcilecontroller.Report{
			Revision:   citypes.Revision{ID: "abc123def456"},
			Version:    "v0.5.7",
			Evaluation: reconcilecontroller.EvaluationProceed,
		}, nil).Once()

	err = clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "evaluate"})
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(out.String(), "evaluate: proceed\n"), out.String())
}

func TestAnUnknownPhaseIsRefused(t *testing.T) {
	var out bytes.Buffer

	err := clidriver.New(&out, clidrivermock.NewMockReconciler(t)).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "deploy"})
	require.ErrorIs(t, err, clidriver.ErrUsage)
	require.Contains(t, err.Error(), "self-reconcile, evaluate, stages")
}

func TestARetiredPhaseNameStillReachesItsPhase(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Phase: "self-reconcile"}).
		Return(reconcilecontroller.Report{}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "reconcile"})
	require.NoError(t, err)
}

func TestOneStageRunsWithoutAPhase(t *testing.T) {
	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{Stage: "build"}).
		Return(reconcilecontroller.Report{Revision: citypes.Revision{ID: "abc"}}, nil).Once()

	require.NoError(t, clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--stage", "build"}))
}

func TestTheStageFlagsNeedEachOther(t *testing.T) {
	for name, args := range map[string][]string{
		"stage on another phase":   {"--phase", "evaluate", "--stage", "build"},
		"substage without a stage": {"--phase", "stages", "--substage", "default"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer

			err := clidriver.New(&out, clidrivermock.NewMockReconciler(t)).Run(context.Background(),
				append([]string{"apply", "--config", write(t, minimal)}, args...))
			require.ErrorIs(t, err, clidriver.ErrUsage)
		})
	}

	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{
		Phase: "stages", Stage: "build", Substage: "default",
	}).Return(reconcilecontroller.Report{Revision: citypes.Revision{ID: "abc"}}, nil).Once()

	err := clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "stages", "--stage", "build", "--substage", "default"})
	require.NoError(t, err)
}

func TestTheRevisionFlagBelongsToThePhasesAfterTheEvaluation(t *testing.T) {
	for name, args := range map[string][]string{
		"a whole apply":  {"--revision", "abc123"},
		"the reconcile":  {"--phase", "self-reconcile", "--revision", "abc123"},
		"the evaluation": {"--phase", "evaluate", "--revision", "abc123"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer

			err := clidriver.New(&out, clidrivermock.NewMockReconciler(t)).Run(context.Background(),
				append([]string{"apply", "--config", write(t, minimal)}, args...))
			require.ErrorIs(t, err, clidriver.ErrUsage)
		})
	}

	var out bytes.Buffer

	r := clidrivermock.NewMockReconciler(t)
	r.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything, reconcilecontroller.Options{
		Phase: "stages", Revision: "abc123",
	}).Return(reconcilecontroller.Report{Revision: citypes.Revision{ID: "abc123"}}, nil).Once()

	require.NoError(t, clidriver.New(&out, r).Run(context.Background(),
		[]string{"apply", "--config", write(t, minimal), "--phase", "stages", "--revision", "abc123"}))
}

type verifier struct {
	digests string
	paths   []string
	key     []string
	err     error
}

func (v *verifier) VerifyRegistryKey(secret, signature string) error {
	v.key = []string{secret, signature}

	return v.err
}

func (v *verifier) VerifyImageKey(secret, signature, publicKeys string) error {
	v.key = []string{secret, signature, publicKeys}

	return v.err
}

func TestVerifyKeyComparesOneSecretWithOneKindOfPublicKey(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	checks := &verifier{}
	verifyKey := func(args ...string) error {
		return clidriver.New(&out, nil).WithVerifier(checks).Run(context.Background(), append([]string{"verify-key"}, args...))
	}

	require.NoError(t, verifyKey("--secret", "KEY", "--signature", "key.sig", "--registry"))
	require.Equal(t, []string{"KEY", "key.sig"}, checks.key)
	require.Equal(t, "the private key in the secret KEY belongs to its public key\n", out.String())

	require.NoError(t, verifyKey("--secret", "KEY", "--signature", "key.sig", "--public-keys", "image-keys.pem"))
	require.Equal(t, []string{"KEY", "key.sig", "image-keys.pem"}, checks.key)

	for _, args := range [][]string{
		{"--signature", "key.sig", "--registry"},
		{"--secret", "KEY", "--registry"},
		{"--secret", "KEY", "--signature", "key.sig"},
		{"--secret", "KEY", "--signature", "key.sig", "--registry", "--public-keys", "image-keys.pem"},
		{"--secret", "KEY", "--signature", "key.sig", "--registry", "image-keys.pem"},
	} {
		require.ErrorContains(t, verifyKey(args...), "usage: forge-ci verify-key")
	}

	checks.err = errors.New("wrong private key")
	require.ErrorIs(t, verifyKey("--secret", "KEY", "--signature", "key.sig", "--registry"), checks.err)
	require.ErrorIs(t, clidriver.New(&out, nil).Run(context.Background(), []string{"verify-key", "--secret", "KEY", "--signature", "key.sig", "--registry"}), clidriver.ErrNoVerify)
}

func (v *verifier) Verify(digests string, paths []string) error {
	v.digests, v.paths = digests, paths

	return v.err
}

func TestVerifyNeedsNoPipelineAndReportsWhatItVerified(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	checks := &verifier{}
	require.NoError(t, clidriver.New(&out, nil).WithVerifier(checks).Run(context.Background(), []string{"verify", "--digests", "SHA256SUMS", "a.tar", "records"}))
	require.Equal(t, "SHA256SUMS", checks.digests)
	require.Equal(t, []string{"a.tar", "records"}, checks.paths)
	require.Equal(t, "verified a.tar, records\n", out.String())

	checks.err = errors.New("bad signature")
	require.ErrorIs(t, clidriver.New(&out, nil).WithVerifier(checks).Run(context.Background(), []string{"verify", "--digests", "SHA256SUMS", "a.tar"}), checks.err)
	require.ErrorContains(t, clidriver.New(&out, nil).WithVerifier(checks).Run(context.Background(), []string{"verify", "a.tar"}), "usage: forge-ci verify")
	require.ErrorIs(t, clidriver.New(&out, nil).Run(context.Background(), []string{"verify", "--digests", "SHA256SUMS", "a.tar"}), clidriver.ErrNoVerify)
}
