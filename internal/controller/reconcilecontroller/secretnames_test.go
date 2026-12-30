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

func enginesWithADeclaredSecret(t *testing.T) *fakeEngines {
	f := newFakeEngines(t)
	f.declared = []citypes.Resource{{Kind: "file", Name: "ci.yaml", Spec: map[string]any{"content": "text"}}}
	f.secretsOfTheEngines = []string{"LOCAL_PAT", "DEPLOY_PAT"}
	f.secretsOfTheManagers = []string{"PUBLISH_PAT", "DEPLOY_PAT"}

	return f
}

func TestTheEngineOfARunGetsTheNamesOfTheDeclaredSecrets(t *testing.T) {
	f := enginesWithADeclaredSecret(t)

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(),
		pipeline(stage("build", substage("default", []string{"build"}))), "/work", plain)
	require.NoError(t, err)
	require.Len(t, f.runInputs, 1)
	require.Equal(t, []string{"DEPLOY_PAT", "LOCAL_PAT", "PUBLISH_PAT"}, f.runInputs[0].SecretNames)
}

func TestAStageReadsTheNamesOfTheReconcileStepAndAsksNoEngineForItsResources(t *testing.T) {
	f := enginesWithADeclaredSecret(t)
	p := pipeline(stage("build", substage("default", []string{"build"})))
	root := t.TempDir()
	apply := func(opts reconcilecontroller.Options) error {
		_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), p, root, opts)

		return err
	}

	require.NoError(t, apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseSelfReconcile}))
	require.NoError(t, apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate}))

	for _, engine := range p.Engines {
		f.failOn[call{engine.Engine, "declare"}] = errBoom
	}

	require.NoError(t, apply(reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"}))
	require.Len(t, f.runInputs, 1)
	require.Equal(t, []string{"DEPLOY_PAT", "LOCAL_PAT", "PUBLISH_PAT"}, f.runInputs[0].SecretNames)
}

func TestAStageWithoutTheNamesOfTheReconcileStepIsRefused(t *testing.T) {
	f := newFakeEngines(t)
	delete(f.store, reconcilecontroller.KindOwned+"/"+reconcilecontroller.SecretNamesKey)

	p := pipeline(stage("build", substage("default", []string{"build"})))
	root := t.TempDir()

	_, err := reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), p, root,
		reconcilecontroller.Options{Phase: reconcilecontroller.PhaseEvaluate})
	require.NoError(t, err)

	_, err = reconcile(t, f.caller(), gitAt(t, "abc"), clock()).Apply(context.Background(), p, root,
		reconcilecontroller.Options{Phase: reconcilecontroller.PhaseStages, Stage: "build"})
	require.ErrorIs(t, err, reconcilecontroller.ErrNoSecretNames)
	require.Empty(t, f.runInputs)
}
