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

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, root, opts)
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

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, root, opts)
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

	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(context.Background(), p, root, opts)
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
