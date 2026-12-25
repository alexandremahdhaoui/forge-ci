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

package reconcilecontroller_test

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/require"
)

func needing(name string, needs ...string) config.Substage {
	sub := substage(name, []string{"build"})
	sub.Needs = needs

	return sub
}

func TestASubstageRunsAfterWhatItNeeds(t *testing.T) {
	f := newFakeEngines(t)
	p := pipeline(stage("release",
		substage("artifacts", []string{"build"}),
		needing("container", "artifacts"),
		needing("revision", "container"),
	))

	report, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
		Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.True(t, report.Stages[0].Advance)
	require.Len(t, report.Stages[0].Runs, 3)

	require.Equal(t, 1, f.peak, "each substage waited for the one it needs")
	require.Equal(t, 3, f.counted(call{uriCompute, "run"}))
}

func TestSubstagesWithNoNeedsStillRunTogether(t *testing.T) {
	f := newFakeEngines(t)
	f.together = 3
	p := pipeline(stage("test",
		substage("unit", []string{"build"}),
		substage("lint", []string{"build"}),
		substage("gates", []string{"build"}),
	))

	_, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
		Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err)
	require.Equal(t, 3, f.peak, "no need declared: one wave of everything")
}

func TestASubstageWhoseNeedFailedIsNotRun(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["release/artifacts"] = citypes.RunOutput{Status: citypes.StatusFailed, Message: "boom"}

	p := pipeline(stage("release",
		substage("artifacts", []string{"build"}),
		needing("container", "artifacts"),
	))

	report, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
		Apply(context.Background(), p, "/work", plain)
	require.NoError(t, err, "a failing substage is a report, never an error")
	require.False(t, report.Stages[0].Advance)
	require.Len(t, report.Stages[0].Runs, 2)

	held := report.Stages[0].Runs[1]
	require.Equal(t, "container", held.Substage)
	require.Equal(t, citypes.StatusFailed, held.Status)
	require.Contains(t, held.Message, `needs "artifacts", which did not pass`)
	require.Equal(t, 1, f.counted(call{uriCompute, "run"}), "the held substage never ran")
}

func TestAReusedRecordWhoseFilesAreGoneRunsAgain(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["build/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
			{Name: "tool", Type: "binary", Location: "build/bin/tool_linux_amd64"},
		}},
	}

	p := pipeline(stage("build", substage("default", []string{"build"})))

	apply := func() reconcilecontroller.Report {
		report, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
			Apply(context.Background(), p, "/work", plain)
		require.NoError(t, err)

		return report
	}

	apply()
	require.Equal(t, 1, f.counted(call{uriCompute, "run"}))

	second := apply()
	require.Equal(t, 1, second.Stages[0].Reused)
	require.Equal(t, 1, f.counted(call{uriCompute, "run"}))

	f.missing = map[string]bool{"build/bin/tool_linux_amd64": true}

	third := apply()
	require.Equal(t, 0, third.Stages[0].Reused)
	require.Equal(t, 2, f.counted(call{uriCompute, "run"}), "the build ran again for the files")
	require.True(t, third.Stages[0].Advance)
}

func TestARecordThatBuiltNothingIsReusedAnywhere(t *testing.T) {
	f := newFakeEngines(t)
	f.missing = map[string]bool{"anything": true}

	p := pipeline(stage("test", substage("lint", []string{"build"})))

	apply := func() reconcilecontroller.Report {
		report, err := reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
			Apply(context.Background(), p, "/work", plain)
		require.NoError(t, err)

		return report
	}

	apply()
	second := apply()
	require.Equal(t, 1, second.Stages[0].Reused)
	require.Equal(t, 1, f.counted(call{uriCompute, "run"}))
	require.Equal(t, 0, f.counted(call{uriCompute, "get"}), "nothing to ask for")
}
