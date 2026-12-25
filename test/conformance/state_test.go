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
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge/pkg/enginestart"
	"github.com/stretchr/testify/require"
)

const (
	vectorPath = "../../.forge/spec-cache/revision/cases.json"

	stateEngine = "forge://github.com/alexandremahdhaoui/forge-ci/cmd/ci-state-git"
)

type op struct {
	Tool      string         `json:"tool"`
	In        map[string]any `json:"in"`
	Want      map[string]any `json:"want"`
	WantError string         `json:"wantError"`
}

type transportCase struct {
	Case string `json:"case"`
	Why  string `json:"why"`
	Ops  []op   `json:"ops"`
}

type vectors struct {
	Transport []transportCase `json:"transport"`
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "forge-ci-conformance")
	if err != nil {
		panic(err)
	}

	build := exec.Command("go", "build", "-o", dir, "./cmd/...")
	build.Dir = repoRoot()
	build.Stderr = os.Stderr

	if err := build.Run(); err != nil {
		panic(err)
	}

	if err := os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		panic(err)
	}

	code := m.Run()

	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func repoRoot() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}

	return filepath.Dir(filepath.Dir(wd))
}

func load(t *testing.T) vectors {
	t.Helper()

	raw, err := os.ReadFile(vectorPath)
	require.NoError(t, err, "run the resolve-spec build stage first")

	var v vectors
	require.NoError(t, json.Unmarshal(raw, &v))
	require.NotEmpty(t, v.Transport, "the contract has no transport vectors")

	return v
}

func TestEveryStateEngineSatisfiesTheTransportContract(t *testing.T) {
	program, err := exec.LookPath("ci-state-git")
	require.NoError(t, err)

	caller := engineadapter.NewMCPCaller("conformance", os.Stderr)
	caller.Resolve = func(string, string) (enginestart.Program, error) { return enginestart.Program{Path: program}, nil }

	for _, c := range load(t).Transport {
		t.Run(c.Case, func(t *testing.T) {
			store := t.TempDir()

			for i, o := range c.Ops {
				spec := map[string]any{"path": store}
				in := map[string]any{"spec": spec}

				for k, v := range o.In {
					// A vector's spec merges over the harness's rather than
					// replacing it: the store path is the harness's to name,
					// and what a vector declares - extra kinds, say - rides
					// alongside it.
					if k == "spec" {
						if extra, ok := v.(map[string]any); ok {
							for ek, ev := range extra {
								spec[ek] = ev
							}

							continue
						}
					}

					in[k] = v
				}

				var got map[string]any

				err := caller.Call(context.Background(), stateEngine, o.Tool, in, &got)

				if o.WantError != "" {
					require.Error(t, err, "op %d: %s", i, c.Why)
					require.Contains(t, err.Error(), o.WantError, "op %d", i)

					continue
				}

				require.NoError(t, err, "op %d: %s", i, c.Why)

				for key, want := range o.Want {
					require.EqualValues(t, want, got[key],
						"op %d wanted %s to be %v: %s", i, key, want, c.Why)
				}
			}
		})
	}
}
