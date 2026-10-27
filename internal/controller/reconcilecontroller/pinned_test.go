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

	stages, err := moved.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Revision: evaluate.Revision.ID,
	})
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

func TestADecisionWithNoRevisionStillResolvesLocally(t *testing.T) {
	f := newFakeEngines(t)
	p := releasingPipeline()
	c := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock())

	evaluate, err := c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseEvaluate,
	})
	require.NoError(t, err)

	f.stripEvaluationRevision(t, evaluate.Revision.ID)

	stages, err := c.Apply(context.Background(), p, "/work", reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Revision: evaluate.Revision.ID,
	})
	require.NoError(t, err)
	require.Equal(t, evaluate.Revision.ID, stages.Revision.ID)
}
