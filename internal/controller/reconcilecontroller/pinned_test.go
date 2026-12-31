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
	"github.com/stretchr/testify/require"
)

func TestALaterPhaseRunsOnTheRevisionItWasGiven(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()

	evaluate, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
		Apply(context.Background(), p, "/work", reconcilecontroller.Options{
			Phase: reconcilecontroller.PhaseEvaluate,
		})
	require.NoError(t, err)
	require.NotEmpty(t, evaluate.Revision.ID)
	require.True(t, evaluate.Minted)

	moved := reconcile(t, f.caller(), gitAt(t, "def456", "v0.1.9"), clock())

	_, err = moved.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages,
	})
	require.ErrorIs(t, err, reconcilecontroller.ErrNoEvaluation,
		"without the revision, the phase asks for a record this run never wrote")

	bound := reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Revision: evaluate.Revision.ID}

	_, err = moved.Apply(context.Background(), p, "/work", bound)
	require.ErrorIs(t, err, reconcilecontroller.ErrAnotherWorkspace)
	require.Empty(t, f.published)

	stages, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(context.Background(), p, "/work", bound)
	require.NoError(t, err)
	require.Equal(t, evaluate.Revision.ID, stages.Revision.ID)
	require.Equal(t, evaluate.Version, stages.Version)
	require.False(t, stages.Minted, "the evaluate phase minted, before this one ran")
	require.Len(t, stages.Released, 1)
	require.Len(t, f.published, 1)
	require.Equal(t, evaluate.Version, f.published[0].Version)
}

func TestARecordForAnotherRevisionRefuses(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()
	c := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock())

	evaluate, err := c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseEvaluate,
	})
	require.NoError(t, err)

	f.rekeyEvaluation(t, evaluate.Revision.ID, "0000deadbeef")

	_, err = c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Revision: "0000deadbeef",
	})
	require.ErrorIs(t, err, reconcilecontroller.ErrRevisionMismatch)
}

func TestADecisionWithoutARevisionIsRefused(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()
	c := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock())

	evaluate, err := c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseEvaluate,
	})
	require.NoError(t, err)

	f.stripEvaluationRevision(t, evaluate.Revision.ID)

	_, err = c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Revision: evaluate.Revision.ID,
	})
	require.ErrorIs(t, err, reconcilecontroller.ErrRevisionMismatch)
	require.Empty(t, f.runInputs)
}
