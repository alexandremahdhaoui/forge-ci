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

package workflowcontroller_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
)

const reportStep = "Report the result of this run"

func reportingSpec(jobs string) workflowcontroller.Spec {
	spec := phasedSpec()
	spec.Jobs = jobs
	spec.Workflows[0].ReportFailure = true

	return spec
}

func reportJob(t *testing.T, ci string) string {
	t.Helper()

	start := strings.Index(ci, "\n  report:\n")
	require.GreaterOrEqual(t, start, 0, "the workflow must render a report job")

	return ci[start:]
}

func TestAPhasedWorkflowThatReportsFailureRendersExactlyOneReportJobThatWaitsOnEveryOtherJob(t *testing.T) {
	t.Parallel()

	ci := renderCI(t, reportingSpec(workflowcontroller.JobsPerStage))

	assert.Equal(t, 1, strings.Count(ci, "\n  report:\n"))
	assert.Equal(t, 1, strings.Count(ci, "- name: "+reportStep+"\n"))
	assert.NotContains(t, ci, "if: failure()")

	job := reportJob(t, ci)
	assert.Contains(t, job, "    needs:\n      - self-reconcile\n      - evaluate\n      - check\n      - build\n      - publish\n    if: always()\n")
	assert.NotContains(t, job, "container:", "the report job must see a job that died in its image, so it runs in none")
	assert.NotContains(t, job, "Check out the workspace", "the report job must see a job that died in its checkout, so it checks out nothing")
}

func TestAWorkflowWithJobsPerSubstageStillRendersExactlyOneReportJob(t *testing.T) {
	t.Parallel()

	ci := renderCI(t, reportingSpec(workflowcontroller.JobsPerSubstage))

	assert.Equal(t, 1, strings.Count(ci, "\n  report:\n"))
	assert.Equal(t, 1, strings.Count(ci, "- name: "+reportStep+"\n"))
	assert.Contains(t, reportJob(t, ci),
		"    needs:\n      - self-reconcile\n      - evaluate\n      - check-default\n      - build-default\n      - publish-default\n      - publish-dist\n    if: always()\n")
}

func TestAWorkflowThatDoesNotReportFailureRendersNoReportJob(t *testing.T) {
	t.Parallel()

	for _, jobs := range []string{workflowcontroller.JobsWhole, workflowcontroller.JobsPerStage, workflowcontroller.JobsPerSubstage} {
		spec := reportingSpec(jobs)
		spec.Workflows[0].ReportFailure = false

		ci := renderCI(t, spec)

		assert.NotContainsf(t, ci, "\n  report:\n", "jobs %s", jobs)
		assert.NotContainsf(t, ci, reportStep, "jobs %s", jobs)
		assert.NotContainsf(t, ci, "issues: write", "jobs %s", jobs)
	}
}

func TestAJobThatTakesTheNameOfTheReportJobIsRefusedByName(t *testing.T) {
	t.Parallel()

	whole := reportingSpec(workflowcontroller.JobsWhole)
	whole.Workflows[0].Job = "report"

	_, err := workflowcontroller.RenderAll(whole)
	require.ErrorContains(t, err, `a job takes the name "report"`)

	staged := reportingSpec(workflowcontroller.JobsPerStage)
	staged.Stages[0].Name = "report"

	_, err = workflowcontroller.RenderAll(staged)
	require.ErrorContains(t, err, `a job takes the name "report"`)
}

func runReport(t *testing.T, jobs, results, outcomes, openIssues string) string {
	t.Helper()

	block := runBlock(t, renderCI(t, reportingSpec(jobs)), reportStep)
	require.NotEmpty(t, block, "the report job must carry a run block")

	bin := t.TempDir()
	log := filepath.Join(bin, "curl.log")
	fakeCurl := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CURL_LOG\"\ncase \"$*\" in *state=open*) cat \"$OPEN_ISSUES\" ;; esac\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte(fakeCurl), 0o700))

	cmd := exec.Command("sh", "-e", "-c", block)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CURL_LOG="+log,
		"OPEN_ISSUES="+openIssues,
		"RESULTS="+results,
		"OUTCOMES="+outcomes,
		"TITLE=ci is failing",
		"TOKEN=t",
		"GITHUB_API_URL=https://api.example",
		"GITHUB_SERVER_URL=https://example",
		"GITHUB_REPOSITORY=o/r",
		"GITHUB_RUN_ID=77",
	)

	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "the report step must succeed: %s", out)

	calls, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return ""
	}

	require.NoError(t, err)

	return string(calls)
}

func withOpenIssue(t *testing.T) string {
	t.Helper()

	path, err := filepath.Abs(filepath.Join("testdata", "open-issues.json"))
	require.NoError(t, err)

	return path
}

func withNoOpenIssue(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "none.json")
	require.NoError(t, os.WriteFile(path, []byte("[]\n"), 0o600))

	return path
}

func TestAFailedRunFilesAnIssueWhenNoOpenIssueCarriesTheTitle(t *testing.T) {
	t.Parallel()

	calls := runReport(t, workflowcontroller.JobsPerStage, "success success failure skipped skipped", "converged proceed", withNoOpenIssue(t))

	lines := strings.Split(strings.TrimSpace(calls), "\n")
	require.Len(t, lines, 2, calls)
	assert.Contains(t, lines[0], "https://api.example/repos/o/r/issues?state=open&per_page=100")
	assert.Contains(t, lines[1],
		`-X POST https://api.example/repos/o/r/issues -d {"title":"ci is failing","body":"https://example/o/r/actions/runs/77 failed. `)
	assert.Contains(t, lines[1], "The next run where every job succeeds closes this issue.")
}

func TestAFailedRunCommentsOnTheOpenIssueThatCarriesTheTitleAndFilesNoSecondIssue(t *testing.T) {
	t.Parallel()

	calls := runReport(t, workflowcontroller.JobsPerStage, "success success failure skipped skipped", "converged proceed", withOpenIssue(t))

	lines := strings.Split(strings.TrimSpace(calls), "\n")
	require.Len(t, lines, 2, calls)
	assert.Contains(t, lines[1],
		`-X POST https://api.example/repos/o/r/issues/12/comments -d {"body":"https://example/o/r/actions/runs/77 failed."}`)
	assert.NotContains(t, calls, `"title":`)
}

func TestARunWhereEveryJobSucceededClosesTheOpenIssueThatCarriesTheTitle(t *testing.T) {
	t.Parallel()

	calls := runReport(t, workflowcontroller.JobsPerStage, "success success success success success", "converged proceed", withOpenIssue(t))

	lines := strings.Split(strings.TrimSpace(calls), "\n")
	require.Len(t, lines, 3, calls)
	assert.Contains(t, lines[1],
		`-X POST https://api.example/repos/o/r/issues/12/comments -d {"body":"https://example/o/r/actions/runs/77 succeeded in every job, so this run closes the issue."}`)
	assert.Contains(t, lines[2],
		`-X PATCH https://api.example/repos/o/r/issues/12 -d {"state":"closed","state_reason":"completed"}`)
}

func TestARunWhereEveryJobSucceededAndNoIssueIsOpenWritesNothing(t *testing.T) {
	t.Parallel()

	calls := runReport(t, workflowcontroller.JobsPerStage, "success success success success success", "converged proceed", withNoOpenIssue(t))

	lines := strings.Split(strings.TrimSpace(calls), "\n")
	require.Len(t, lines, 1, calls)
	assert.Contains(t, lines[0], "state=open")
}

func TestASupersededRunNeitherFilesCommentsNorCloses(t *testing.T) {
	t.Parallel()

	for _, run := range []struct{ results, outcomes string }{
		{"success skipped skipped skipped skipped", "superseded"},
		{"success success skipped skipped skipped", "converged skip"},
		{"success success cancelled skipped skipped", "converged proceed"},
	} {
		assert.Emptyf(t, runReport(t, workflowcontroller.JobsPerStage, run.results, run.outcomes, withOpenIssue(t)),
			"results %s, outcomes %s", run.results, run.outcomes)
	}
}

func TestASupersededOrSkippedRunOfAWholeJobWorkflowNeitherFilesCommentsNorCloses(t *testing.T) {
	t.Parallel()

	for _, outcome := range []string{"superseded", "skip"} {
		assert.Emptyf(t, runReport(t, workflowcontroller.JobsWhole, "success", outcome, withOpenIssue(t)), "outcome %s", outcome)
	}
}

func TestAWholeJobRunThatFinishedGreenClosesTheOpenIssue(t *testing.T) {
	t.Parallel()

	calls := runReport(t, workflowcontroller.JobsWhole, "success", "", withOpenIssue(t))

	lines := strings.Split(strings.TrimSpace(calls), "\n")
	require.Len(t, lines, 3, calls)
	assert.Contains(t, lines[2], `-X PATCH https://api.example/repos/o/r/issues/12 -d {"state":"closed","state_reason":"completed"}`)
}

func TestAWholeJobWorkflowHandsItsPhaseWordToTheReportJob(t *testing.T) {
	t.Parallel()

	ci := renderCI(t, reportingSpec(workflowcontroller.JobsWhole))

	assert.Contains(t, ci, "      - name: Run the command\n        id: phase\n")
	assert.Contains(t, ci, "    outputs:\n      outcome: ${{ steps.phase.outputs.outcome }}\n\n  report:\n")
	assert.Contains(t, ci, "sed -n -e 's/^self-reconcile: //p' -e 's/^evaluate: //p' \"$RUNNER_TEMP/phase.out\" | tail -n 1")
	assert.Contains(t, reportJob(t, ci), "          OUTCOMES: ${{ needs.apply.outputs.outcome }}\n")
}

func TestThePhasedReportJobReadsTheOutcomeOfEveryJobItWaitsOn(t *testing.T) {
	t.Parallel()

	ci := renderCI(t, reportingSpec(workflowcontroller.JobsPerStage))

	assert.Contains(t, reportJob(t, ci), "          OUTCOMES: ${{ needs.self-reconcile.outputs.outcome }} ${{ needs.evaluate.outputs.outcome }} "+
		"${{ needs.check.outputs.outcome }} ${{ needs.build.outputs.outcome }} ${{ needs.publish.outputs.outcome }}\n")
}

func runWholeCommand(t *testing.T, report string, status int) (string, string, error) {
	t.Helper()

	block := runBlock(t, renderCI(t, reportingSpec(workflowcontroller.JobsWhole)), "Run the command")
	require.NotEmpty(t, block, "the whole job must carry a command step")

	bin := t.TempDir()
	reportFile := filepath.Join(bin, "report.txt")
	require.NoError(t, os.WriteFile(reportFile, []byte(report+"\n"), 0o600))

	fakeForgeCI := fmt.Sprintf("#!/bin/sh\ncat %q\nexit %d\n", reportFile, status)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "forge-ci"), []byte(fakeForgeCI), 0o700))

	outputs := filepath.Join(bin, "github-output")

	cmd := exec.Command("sh", "-e", "-c", block)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RUNNER_TEMP="+t.TempDir(),
		"GITHUB_OUTPUT="+outputs,
	)

	out, runErr := cmd.CombinedOutput()

	written, err := os.ReadFile(outputs)
	require.NoError(t, err)

	return string(out), string(written), runErr
}

func TestAWholeJobPublishesTheLastPhaseWordItsApplyPrinted(t *testing.T) {
	t.Parallel()

	for report, want := range map[string]string{
		"reconcile changed this pipeline's own resources\nself-reconcile: superseded": "outcome=superseded\n",
		"revision r1\nskipped: nothing moved\nevaluate: skip":                         "outcome=skip\n",
		"revision r1\nstage build advanced":                                           "outcome=\n",
	} {
		out, written, err := runWholeCommand(t, report, 0)
		require.NoErrorf(t, err, "%s", out)
		assert.Contains(t, out, report)
		assert.Equal(t, want, written)
	}
}

func TestAWholeJobThatFailsStillPrintsItsReportAndFailsWithItsOwnStatus(t *testing.T) {
	t.Parallel()

	out, written, err := runWholeCommand(t, "revision r1\nstage build did not advance", 3)

	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 3, exit.ExitCode())
	assert.Contains(t, out, "stage build did not advance")
	assert.Equal(t, "outcome=\n", written)
}
