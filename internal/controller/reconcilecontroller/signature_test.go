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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

func signingPipeline() config.Pipeline {
	index := releaseStage()
	index.Name = "index"

	return pipeline(stage("build", substage("default", []string{"build"})), index, releaseStage())
}

func TestARegistryWithoutASignatureStopsTheLastStageThatPublishes(t *testing.T) {
	for name, p := range map[string]config.Pipeline{
		"with a stage for the registry":    signingPipeline(),
		"without a stage for the registry": releasingPipeline(),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeEngines(t)
			f.waitsForASignature = true

			_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), p, t.TempDir(), plain)
			require.ErrorIs(t, err, reconcilecontroller.ErrUnsigned)
			require.ErrorContains(t, err, `stage "release" substage "publish"`)
			require.ErrorContains(t, err, "the registry waits for its signature")

			for key := range f.store {
				require.NotContains(t, key, "release/", "nothing records a release that nobody published")
			}
		})
	}
}

func TestTheStageAfterTheSignaturePublishes(t *testing.T) {
	f := newFakeEngines(t)
	root := t.TempDir()

	apply := func(phase, stage string) (reconcilecontroller.Report, error) {
		return reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(t.Context(), signingPipeline(), root, reconcilecontroller.Options{Phase: phase, Stage: stage})
	}

	_, err := apply(reconcilecontroller.PhaseEvaluate, "")
	require.NoError(t, err)
	_, err = apply(reconcilecontroller.PhaseStages, "build")
	require.NoError(t, err)

	f.waitsForASignature = true
	index, err := apply(reconcilecontroller.PhaseStages, "index")
	require.NoError(t, err)
	require.True(t, index.Stages[0].Advance)

	f.waitsForASignature = false
	release, err := apply(reconcilecontroller.PhaseStages, "release")
	require.NoError(t, err)
	require.True(t, release.Released[0].Published)
}

func TestARunOnAMachineWithoutTheRegistryWritesItAgain(t *testing.T) {
	f := newFakeEngines(t)
	f.waitsForASignature = true
	root := t.TempDir()

	apply := func() {
		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(t.Context(), signingPipeline(), root, reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "index"})
		require.NoError(t, err)
	}

	for _, options := range []reconcilecontroller.Options{
		{Phase: reconcilecontroller.PhaseEvaluate},
		{Phase: reconcilecontroller.PhaseStages, Stage: "build"},
	} {
		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).Apply(t.Context(), signingPipeline(), root, options)
		require.NoError(t, err)
	}

	apply()
	require.Len(t, f.published, 1)

	apply()
	require.Len(t, f.published, 2, "the record alone brings no registry to this machine")

	file := filepath.Join(root, citypes.RegistryFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0o600))

	apply()
	require.Len(t, f.published, 2)
}
