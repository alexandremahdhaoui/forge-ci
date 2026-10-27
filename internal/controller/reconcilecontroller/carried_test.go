package reconcilecontroller_test

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/require"
)

func TestAStageJobReadsWhatTheStageBeforeItBuilt(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["build/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
			{Name: "tool", Type: "binary", Location: "build/bin/tool_linux_amd64"},
		}},
	}

	p := pipeline(
		stage("build", substage("default", []string{"build"})),
		stage("package", substage("default", []string{"build"})),
	)

	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, "/work", opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"})
	require.NoError(t, err)
	require.Empty(t, f.restored, "the first stage has nothing before it to read")

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "package"})
	require.NoError(t, err)
	require.Equal(t, []string{"build/bin/tool_linux_amd64"}, f.restored,
		"the package stage reads what the build stage made")
}

func TestASubstageJobCarriesWhatTheStagesBeforeItBuilt(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["build/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
			{Name: "tool", Type: "binary", Location: "build/bin/tool_linux_amd64"},
		}},
	}

	p := pipeline(
		stage("build", substage("default", []string{"build"})),
		stage("package", substage("default", []string{"build"})),
	)

	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, "/work", opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"})
	require.NoError(t, err)

	_, err = apply(reconcilecontroller.Options{
		Phase: reconcilecontroller.PhaseStages, Stage: "package", Substage: "default",
	})
	require.NoError(t, err)
	require.NotEmpty(t, f.restored, "a substage job runs targets, so it reads")
}

func TestASubstageCarriesOnlyWhatItUses(t *testing.T) {
	f := newFakeEngines(t)
	f.runOutputs["build/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
			{Name: "tool", Type: "binary", Location: "build/bin/tool_linux_amd64"},
		}},
	}
	f.runOutputs["docs/default"] = citypes.RunOutput{
		Status: citypes.StatusPassed,
		Forge: &citypes.ForgeResult{Artifacts: []forge.Artifact{
			{Name: "site", Type: "binary", Location: "docs/build/site_linux_amd64"},
		}},
	}

	packager := substage("default", []string{"build"})
	packager.Uses = []string{"build/default"}

	p := pipeline(
		stage("build", substage("default", []string{"build"})),
		stage("docs", substage("default", []string{"build"})),
		stage("package", packager),
	)

	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, "/work", opts)
	}

	_, err := apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	for _, name := range []string{"build", "docs"} {
		_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: name})
		require.NoError(t, err)
	}

	f.restored = nil

	_, err = apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "package"})
	require.NoError(t, err)
	require.Equal(t, []string{"build/bin/tool_linux_amd64"}, f.restored,
		"the package stage reads what it named and nothing the docs stage made")
}
