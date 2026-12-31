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

			require.Contains(t, f.store["release/latest"], `"state": ""`, "the start of the release is taken back")

			for key := range f.store {
				if key != "release/latest" {
					require.NotContains(t, key, "release/", "nothing records a release that nobody published")
				}
			}

			f.waitsForASignature = false
			report, err := reconcile(t, f.caller(), gitAt(t, "def456", "v0.1.9"), clock()).Apply(t.Context(), p, t.TempDir(), plain)
			require.NoError(t, err)
			require.Equal(t, "def456", report.Revision.Repos["golden-rust"], "the next run releases the commit with the repair")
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

func TestANewRegistryCountsAsTheSameOnlyWhenNothingButItsTimeDiffers(t *testing.T) {
	const first = `{"revision":"abc123","createdAt":"2026-01-01T00:00:00Z","tools":[]}`

	for name, one := range map[string]struct {
		second string
		again  []string
	}{
		"another time": {
			second: `{"revision":"abc123","createdAt":"2026-01-02T00:00:00Z","tools":[]}`,
			again:  []string{"thank"},
		},
		"another program": {
			second: `{"revision":"abc123","createdAt":"2026-01-01T00:00:00Z","tools":[{"name":"another"}]}`,
			again:  []string{"announce", "thank"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeEngines(t)
			completesWithRegistries(t, f, first, one.second)

			var ran []string
			for _, input := range f.runInputs {
				ran = append(ran, input.Substage)
			}

			require.Equal(t, one.again, ran)
			require.Len(t, f.published, 1, "the second run writes the registry again and publishes no file again")
			require.Contains(t, f.store["release/latest"], `"state": "finished"`)
		})
	}
}

func completesWithRegistries(t *testing.T, f *fakeEngines, registries ...string) {
	t.Helper()

	root := t.TempDir()
	p := signingPipeline()
	approved := needing("thank", "announce")
	approved.Gates = []string{"approve"}
	p.Stages[2].Substages = append(p.Stages[2].Substages, needing("announce", "publish"), approved)
	f.gateStatus = citypes.StatusFailed

	file := filepath.Join(root, citypes.RegistryFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))

	apply := func(phase, stage string) {
		_, err := reconcile(t, f.caller(), gitAt(t, "abc123", "v0.1.9"), clock()).
			Apply(t.Context(), p, root, reconcilecontroller.Options{Phase: phase, Stage: stage})
		require.NoError(t, err)
	}

	for _, registry := range registries {
		f.runInputs, f.published = nil, nil

		apply(reconcilecontroller.PhaseEvaluate, "")
		apply(reconcilecontroller.PhaseStages, "build")

		require.NoError(t, os.RemoveAll(file))

		f.waitsForASignature = true
		f.onPublish = func() { require.NoError(t, os.WriteFile(file, []byte(registry), 0o600)) }
		apply(reconcilecontroller.PhaseStages, "index")

		f.waitsForASignature, f.onPublish = false, nil
		apply(reconcilecontroller.PhaseStages, "release")

		f.gateStatus = citypes.StatusPassed
	}
}
