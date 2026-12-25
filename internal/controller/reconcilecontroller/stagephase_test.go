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
	"github.com/stretchr/testify/require"
)

func TestOneJobPerStageReachesTheRelease(t *testing.T) {
	f := newFakeEngines(t)
	p := pipeline(
		stage("check", substage("default", []string{"build"})),
		stage("build", substage("default", []string{"build"})),
		releaseStage(),
	)

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, root, opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"})
	require.ErrorIs(t, err, reconcilecontroller.ErrStageOutOfOrder)
	require.Contains(t, err.Error(), `stage "check" before "build"`)

	check, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "check"})
	require.NoError(t, err)
	require.Len(t, check.Stages, 1)
	require.Equal(t, "check", check.Stages[0].Name)
	require.True(t, check.Stages[0].Advance)
	require.False(t, check.Minted, "the evaluate job minted; a stage job never does")

	build, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"})
	require.NoError(t, err)
	require.Len(t, build.Stages, 1)
	require.False(t, build.Minted, "no stage mints; the run had one identity before any of them ran")
	require.Empty(t, build.Released, "this stage builds; the one after it publishes")
	require.Empty(t, f.published)

	release, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "release"})
	require.NoError(t, err)
	require.Len(t, release.Released, 1)
	require.Len(t, f.published, 1)
	require.Equal(t, "v0.1.10", f.published[0].Version)

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "deploy"})
	require.ErrorIs(t, err, reconcilecontroller.ErrUnknownStage)
}

func TestOneJobPerSubstageAndTheNextStageAsksThePromotion(t *testing.T) {
	f := newFakeEngines(t)
	p := pipeline(
		stage("build", substage("default", []string{"build"}), substage("dist", []string{"build"})),
		releaseStage(),
	)

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, root, opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	one, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build", Substage: "default"})
	require.NoError(t, err)
	require.Len(t, one.Stages[0].Runs, 1)
	require.Equal(t, "default", one.Stages[0].Runs[0].Substage)
	require.True(t, one.Advanced(), "a passed substage is a green job")
	require.False(t, one.Minted, "a substage job never mints")

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "release"})
	require.ErrorIs(t, err, reconcilecontroller.ErrStageOutOfOrder)
	require.ErrorIs(t, err, reconcilecontroller.ErrStageIncomplete)
	require.Contains(t, err.Error(), `substage "dist"`)

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build", Substage: "dist"})
	require.NoError(t, err)

	release, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "release"})
	require.NoError(t, err)
	require.Len(t, release.Released, 1)
	require.Equal(t, 2, f.counted(call{uriCompute, "run"}), "asking the promotion runs nothing")

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build", Substage: "nope"})
	require.ErrorIs(t, err, reconcilecontroller.ErrUnknownStage)
}

func TestAFailedSubstageJobBlocksTheStageAfterIt(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["build/default"] = citypes.RunOutput{Status: citypes.StatusFailed, Message: "boom"}

	p := pipeline(
		stage("build", substage("default", []string{"build"})),
		stage("publish", substage("default", []string{"build"})),
	)

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123"), clock()).
			Apply(context.Background(), p, root, opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	red, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build", Substage: "default"})
	require.NoError(t, err, "a failing build is a report, never an error")
	require.False(t, red.Advanced())
	require.Contains(t, red.Stages[0].Reason, "did not pass")

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "publish"})
	require.ErrorIs(t, err, reconcilecontroller.ErrStageOutOfOrder)
	require.Contains(t, err.Error(), `stage "build" before "publish"`)
}
