//go:build conformance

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

package conformance_test

import (
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/enginestart"
)

func requireEveryField(t *testing.T, value any) {
	t.Helper()

	given := reflect.ValueOf(value)
	for i := range given.NumField() {
		require.False(t, given.Field(i).IsZero(), "the test gives no %s of %T", given.Type().Field(i).Name, value)
	}
}

func TestTheStateEngineAcceptsEveryFactThatForgeCiTellsAboutAStage(t *testing.T) {
	program, err := exec.LookPath("ci-state-git")
	require.NoError(t, err)

	substage := citypes.DeclaredSubstage{
		Name: "image", DisplayName: "Image", Needs: []string{"default"}, Uses: []string{"build/default"},
		Image: "ghcr.io/o/toolchain", PublicKeys: "./factory/image-keys.pem",
	}
	stage := citypes.DeclaredStage{Name: "release", DisplayName: "Release", Publishes: true, Substages: []citypes.DeclaredSubstage{substage}}
	repo := citypes.DeclaredRepo{Name: "demo-repo"}
	asked := citypes.DeclareInput{
		Spec: map[string]any{"path": t.TempDir()}, Root: t.TempDir(),
		Stages: []citypes.DeclaredStage{stage}, Repos: []citypes.DeclaredRepo{repo},
	}

	for _, value := range []any{substage, stage, repo, asked} {
		requireEveryField(t, value)
	}

	caller := engineadapter.NewMCPCaller("conformance", os.Stderr)
	caller.Resolve = func(string, string) (enginestart.Program, error) { return enginestart.Program{Path: program}, nil }

	var needs citypes.DeclareOutput

	require.NoError(t, caller.Call(t.Context(), stateEngine, "declare", asked, &needs))
	require.NotEmpty(t, needs.Resources)
}
