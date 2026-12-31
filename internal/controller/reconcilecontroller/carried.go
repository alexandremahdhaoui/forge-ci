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

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

func (c *Controller) carryForward(
	ctx context.Context,
	p config.Pipeline,
	index engineIndex,
	revision citypes.Revision,
	version string,
	root string,
	before []config.Stage,
	uses []string,
	inPlace bool,
) (map[string][]forge.Artifact, error) {
	stages := make([]StageReport, 0, len(before))

	for _, stage := range before {
		report := StageReport{Name: stage.Name}

		for _, sub := range stage.Substages {
			if uses != nil && !named(uses, stage.Name+"/"+sub.Name) {
				continue
			}

			run, err := c.runToReadFrom(ctx, p, index, stage, sub, revision.ID, version)
			if err != nil {
				return nil, err
			}

			if run == nil {
				continue
			}

			report.Runs = append(report.Runs, run.Run)
		}

		if len(report.Runs) > 0 {
			stages = append(stages, report)
		}
	}

	carried := map[string][]forge.Artifact{}

	for _, stage := range stages {
		for _, run := range stage.Runs {
			files, err := c.restoreArtifacts(ctx, index, revision.ID, root, []StageReport{{Name: stage.Name, Runs: []citypes.Run{run}}}, inPlace)
			if err != nil {
				return nil, err
			}

			carried[stage.Name+"/"+run.Substage] = files
		}
	}

	return carried, nil
}

func usesOf(index engineIndex, stage config.Stage) []string {
	out := []string{}
	readsOnlyWhatItLists := hasArtifactEngine(index, stage)

	for _, sub := range stage.Substages {
		if sub.Uses == nil && !readsOnlyWhatItLists {
			return nil
		}

		out = append(out, sub.Uses...)
	}

	return out
}

func named(list []string, name string) bool {
	for _, n := range list {
		if n == name {
			return true
		}
	}

	return false
}
