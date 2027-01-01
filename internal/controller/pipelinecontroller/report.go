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

package pipelinecontroller

import (
	"fmt"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

func describe(p config.Pipeline) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s: %d repos, %d engines, %d stages\n",
		p.Name, len(p.Repos), len(p.Engines), len(p.Stages))

	for i, s := range p.Stages {
		fmt.Fprintf(&b, "  %d. %s (%d substages)\n", i+1, s.Name, len(s.Substages))
	}

	return b.String()
}

func render(report reconcilecontroller.Report, outputIsInTheLog bool) string {
	var b strings.Builder

	if report.Planned {
		b.WriteString("this is a plan, nothing was written\n")

		if len(report.Actions) == 0 {
			b.WriteString("  everything already matches what is declared\n")
		}

		writeActions(&b, report.Actions)

		return b.String()
	}

	if report.Superseded {
		b.WriteString("reconcile changed this pipeline's own resources and settled them\n")
		b.WriteString("this run is superseded by the run those changes trigger\n")
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseSelfReconcile, reconcilecontroller.ReconciliationSuperseded)

		return b.String()
	}

	if report.Reconciliation != "" {
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseSelfReconcile, report.Reconciliation)

		return b.String()
	}

	fmt.Fprintf(&b, "revision %s\n", report.Revision.ID)

	if report.Skipped {
		fmt.Fprintf(&b, "skipped: %s\n", report.Reason)
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseEvaluate, report.Evaluation)

		return b.String()
	}

	if report.Evaluation != "" {
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseEvaluate, report.Evaluation)

		return b.String()
	}

	if report.NothingNew {
		fmt.Fprintf(&b, "nothing new: revision %s already ran green; every run below was reused from the recorded state\n",
			report.Revision.ID)
	}

	for name, sha := range report.Revision.Repos {
		fmt.Fprintf(&b, "  %s %s\n", name, short(sha))
	}

	for _, action := range report.Actions {
		fmt.Fprintf(&b, "  %s\n", action)
	}

	for _, stage := range report.Stages {
		fmt.Fprintf(&b, "stage %s: %s\n", stage.Name, stage.Reason)

		for _, run := range stage.Runs {
			fmt.Fprintf(&b, "  %s %s", run.Substage, run.Status)

			if run.Message != "" {
				fmt.Fprintf(&b, " (%s)", run.Message)
			}

			fmt.Fprintln(&b)

			if !outputIsInTheLog && run.Status == citypes.StatusFailed && run.Output != "" {
				for _, line := range strings.Split(strings.TrimRight(run.Output, "\n"), "\n") {
					fmt.Fprintf(&b, "    | %s\n", line)
				}
			}

			for _, gate := range run.Gates {
				fmt.Fprintf(&b, "    gate %s %s %s\n", gate.Alias, gate.Status, gate.Message)
			}

			if run.Forge != nil {
				for _, tr := range run.Forge.TestReports {
					fmt.Fprintf(&b, "    forge %s %s %d tests %.1f%% coverage\n",
						tr.Stage, tr.Status, tr.TestStats.Total, tr.Coverage.Percentage)
				}
			}
		}
	}

	for _, released := range report.Released {
		fmt.Fprintf(&b, "released %s", released.URL)

		if len(released.Tagged) > 0 {
			fmt.Fprintf(&b, " (tagged %s)", strings.Join(released.Tagged, ", "))
		}

		fmt.Fprintln(&b)
	}

	if report.Waiting != "" {
		fmt.Fprintln(&b, report.Waiting)
	}

	return b.String()
}

func writeActions(b *strings.Builder, actions []string) {
	for _, action := range actions {
		for _, line := range strings.Split(strings.TrimRight(action, "\n"), "\n") {
			fmt.Fprintf(b, "  %s\n", line)
		}
	}
}

func blockedReason(report reconcilecontroller.Report) string {
	for _, stage := range report.Stages {
		if !stage.Advance {
			return stage.Reason
		}
	}

	return "no stage advanced"
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}

	return sha
}
