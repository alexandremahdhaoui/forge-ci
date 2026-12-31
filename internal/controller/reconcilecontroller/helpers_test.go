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
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/engineadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	uriManager   = "forge://x/cmd/ci-manager-local@v1"
	uriCompute   = "forge://x/cmd/ci-compute-local@v1"
	uriState     = "forge://x/cmd/ci-state-git@v1"
	uriGate      = "forge://x/cmd/ci-gate-manual@v1"
	uriPromotion = "forge://x/cmd/ci-promotion-all@v1"
	uriTrigger   = "forge://x/cmd/ci-trigger-watch@v1"
	uriRelease   = "forge://x/cmd/ci-artifact-release@v1"
)

type call struct {
	URI  string
	Tool string
}

type fakeEngines struct {
	t     *testing.T
	mu    sync.Mutex
	store map[string]string

	puts  []string
	calls []call
	live  int
	peak  int

	together int

	published []citypes.ArtifactInput

	restored []string
	copied   bool

	missing map[string]bool

	index      string
	runOutputs map[string]citypes.RunOutput
	runInputs  []citypes.RunInput
	onRun      func()
	onPublish  func()
	gateStatus citypes.Status
	promote    *citypes.PromotionOutput
	failOn     map[call]error

	declared     []citypes.Resource
	stages       []citypes.DeclaredStage
	realized     []string
	bootstrapped bool

	reconcileChanged bool

	reconcilePublished bool

	secretsOfTheEngines  []string
	secretsOfTheManagers []string

	waitsForASignature bool
}

var plain = reconcilecontroller.Options{}

func newFakeEngines(t *testing.T) *fakeEngines {
	return &fakeEngines{
		t: t,
		store: map[string]string{
			reconcilecontroller.KindOwned + "/" + reconcilecontroller.SecretNamesKey: "[]",
		},
		runOutputs: map[string]citypes.RunOutput{},
		gateStatus: citypes.StatusPassed,
		failOn:     map[call]error{},

		secretsOfTheEngines:  []string{},
		secretsOfTheManagers: []string{},
	}
}

func reconcile(
	t *testing.T, caller engineadapter.Caller, git gitadapter.Git, now func() time.Time,
) *reconcilecontroller.Controller {
	t.Helper()

	c, err := reconcilecontroller.New(caller, git, now)
	require.NoError(t, err)

	return c
}

func (f *fakeEngines) caller() *engineadaptermock.MockCaller {
	m := engineadaptermock.NewMockCaller(f.t)
	m.EXPECT().
		Call(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(f.dispatch).Maybe()

	return m
}

func (f *fakeEngines) dispatch(_ context.Context, uri, tool string, in, out any) error {
	f.mu.Lock()
	f.calls = append(f.calls, call{uri, tool})
	err, failing := f.failOn[call{uri, tool}]
	f.mu.Unlock()

	if failing {
		return err
	}

	if uri == uriCompute && tool == "run" {
		f.enter()
		defer f.leave()
	}

	switch {
	case tool == "declare":
		var input citypes.DeclareInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		f.stages = input.Stages
		declared := append([]citypes.Resource{}, f.declared...)
		f.mu.Unlock()

		return assign(out, citypes.DeclareOutput{Resources: declared, SecretNames: f.secretsOfTheEngines})
	case tool == "reconcile":
		var input citypes.ReconcileInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		f.bootstrapped = f.bootstrapped || input.Bootstrap
		f.mu.Unlock()

		owned := make([]citypes.Ownership, 0, len(input.Resources))
		for _, r := range input.Resources {
			owned = append(owned, citypes.Ownership{Resource: r.ID(), Manager: input.Manager})

			f.mu.Lock()
			f.realized = append(f.realized, r.ID())
			f.mu.Unlock()
		}

		return assign(out, citypes.ReconcileOutput{
			Owned: owned, Actions: []string{"reconciled"}, Changed: f.reconcileChanged,
			Published: f.reconcilePublished, SecretNames: f.secretsOfTheManagers,
		})
	case uri == uriState && tool == "get":
		var input citypes.StateGetInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		payload, ok := f.store[input.Kind+"/"+input.Key]
		f.mu.Unlock()

		return assign(out, citypes.StateGetOutput{Found: ok, Payload: payload})
	case uri == uriState && tool == "put":
		var input citypes.StatePutInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		f.store[input.Kind+"/"+input.Key] = input.Payload
		f.puts = append(f.puts, input.Kind)
		f.mu.Unlock()

		return nil
	case uri == uriCompute && tool == "run":
		var input citypes.RunInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		f.runInputs = append(f.runInputs, input)
		f.mu.Unlock()

		if f.onRun != nil {
			f.onRun()
		}

		result, ok := f.runOutputs[input.Stage+"/"+input.Substage]
		if !ok {
			result = citypes.RunOutput{Status: citypes.StatusPassed}
		}

		return assign(out, result)
	case uri == uriCompute && tool == "put":
		var input citypes.ArtifactPutInput
		require.NoError(f.t, remarshal(in, &input))

		return assign(out, citypes.ArtifactPutOutput{Artifacts: input.Artifacts})
	case uri == uriCompute && tool == "get":
		var input citypes.ArtifactGetInput
		require.NoError(f.t, remarshal(in, &input))

		found := make([]forge.Artifact, 0, len(input.Artifacts))

		f.mu.Lock()
		f.copied = f.copied || !input.InPlace
		for _, a := range input.Artifacts {
			f.restored = append(f.restored, a.Location)

			if !f.missing[a.Location] {
				found = append(found, a)
			}
		}
		f.mu.Unlock()

		return assign(out, citypes.ArtifactGetOutput{Artifacts: found})
	case uri == uriRelease && tool == "publish":
		var input citypes.ArtifactInput
		require.NoError(f.t, remarshal(in, &input))

		f.mu.Lock()
		f.published = append(f.published, input)
		f.mu.Unlock()

		if f.onPublish != nil {
			f.onPublish()
		}

		if f.waitsForASignature {
			return assign(out, citypes.ArtifactOutput{Reason: "the registry waits for its signature", Unsigned: []string{citypes.RegistryFile}})
		}

		return assign(out, citypes.ArtifactOutput{
			Published: true,
			URL:       "https://example.com/releases/" + input.Version,
			Tagged:    []string{"golden-rust"},
			Index:     f.index,
		})
	case uri == uriTrigger && tool == "poll":
		var input struct {
			Spec map[string]any `json:"spec"`
		}
		require.NoError(f.t, remarshal(in, &input))

		previous, _ := input.Spec["previous"].(string)

		return assign(out, citypes.TriggerOutput{
			Fingerprint: "fp1",
			Changed:     previous != "fp1",
			Reason:      "the watched repos moved",
		})
	case uri == uriGate && tool == "evaluate":
		return assign(out, citypes.GateResult{Status: f.gateStatus})
	case uri == uriPromotion && tool == "evaluate":
		if f.promote != nil {
			return assign(out, *f.promote)
		}

		var input citypes.PromotionInput
		require.NoError(f.t, remarshal(in, &input))

		for _, r := range input.Runs {
			if r.Status != citypes.StatusPassed {
				return assign(out, citypes.PromotionOutput{Advance: false, Reason: "a substage failed"})
			}

			for _, g := range r.Gates {
				if g.Status != citypes.StatusPassed {
					return assign(out, citypes.PromotionOutput{Advance: false, Reason: "a gate is not satisfied"})
				}
			}
		}

		return assign(out, citypes.PromotionOutput{Advance: true, Reason: "all good"})
	}

	f.t.Fatalf("the fake engines received an unexpected call: %s %s", uri, tool)

	return nil
}

func (f *fakeEngines) enter() {
	f.mu.Lock()
	f.live++

	if f.live > f.peak {
		f.peak = f.live
	}

	f.mu.Unlock()

	time.Sleep(20 * time.Millisecond)

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && f.reached() < f.together; {
		time.Sleep(time.Millisecond)
	}
}

func (f *fakeEngines) reached() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.peak
}

func (f *fakeEngines) leave() {
	f.mu.Lock()
	f.live--
	f.mu.Unlock()
}

func (f *fakeEngines) countedPut(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for _, got := range f.puts {
		if got == kind {
			n++
		}
	}

	return n
}

func (f *fakeEngines) counted(c call) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for _, got := range f.calls {
		if got == c {
			n++
		}
	}

	return n
}

func assign(out any, value any) error {
	if out == nil {
		return nil
	}

	return remarshal(value, out)
}

func remarshal(from, into any) error {
	raw, err := json.Marshal(from)
	if err != nil {
		return err
	}

	return json.Unmarshal(raw, into)
}

func clock() func() time.Time {
	var mu sync.Mutex

	n := 0

	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()

		n++

		return time.Date(2026, 8, 19, 0, 0, n, 0, time.UTC)
	}
}

func pipeline(stages ...config.Stage) config.Pipeline {
	return config.Pipeline{
		Name:  "demo",
		Repos: []config.Repo{{Name: "golden-rust", URL: "git@example.com:golden-rust.git"}},
		Managers: []config.Manager{
			{Alias: "local", Engine: uriManager, Spec: map[string]any{"statePath": "/tmp/m.json"}},
		},
		Engines: []config.Engine{
			{Alias: "here", Type: config.PortCompute, Engine: uriCompute, Manager: "local"},
			{
				Alias: "st", Type: config.PortState, Engine: uriState, Manager: "local",
				Spec: map[string]any{"path": "/tmp/state"},
			},
			{Alias: "approve", Type: config.PortGate, Engine: uriGate, Manager: "local"},
			{Alias: "all-pass", Type: config.PortPromotion, Engine: uriPromotion, Manager: "local"},
			{Alias: "gh", Type: config.PortArtifact, Engine: uriRelease, Manager: "local"},
		},
		State: "st",
		Targets: []config.Target{
			{Alias: "build", Binary: "forge", Args: []string{"test-all"}, In: []string{"golden-rust"}},
			{Alias: "self", Binary: "forge-ci", Args: []string{"apply"}},
		},
		Stages: stages,
	}
}

func stage(name string, subs ...config.Substage) config.Stage {
	return config.Stage{Name: name, Promotion: "all-pass", Substages: subs}
}

func releaseStage() config.Stage {
	return config.Stage{Name: "release", Promotion: "all-pass", Substages: []config.Substage{
		{Name: "publish", Engine: "gh", Uses: []string{"build/default"}},
	}}
}

func releasingPipeline(subs ...config.Substage) config.Pipeline {
	if len(subs) == 0 {
		subs = []config.Substage{substage("default", []string{"build"})}
	}

	return pipeline(stage("build", subs...), releaseStage())
}

func substage(name string, targets []string, gates ...string) config.Substage {
	return config.Substage{
		Name: name, Engine: "here", Targets: targets, Gates: gates,
	}
}

func mockAny() any { return mock.Anything }

func (f *fakeEngines) rekeyEvaluation(t *testing.T, from, to string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	payload, ok := f.store["owned/evaluate-"+from]
	if !ok {
		t.Fatalf("no evaluation recorded for %s", from)
	}

	f.store["owned/evaluate-"+to] = payload
}

func (f *fakeEngines) stripEvaluationRevision(t *testing.T, revision string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	key := "owned/evaluate-" + revision

	payload, ok := f.store[key]
	if !ok {
		t.Fatalf("no evaluation recorded for %s", revision)
	}

	var record map[string]any
	if err := json.Unmarshal([]byte(payload), &record); err != nil {
		t.Fatalf("reading the evaluation for %s: %v", revision, err)
	}

	delete(record, "revision")

	stripped, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("rewriting the evaluation for %s: %v", revision, err)
	}

	f.store[key] = string(stripped)
}

func ignoreRepos(p *config.Pipeline, names ...string) {
	list := make([]any, 0, len(names))
	for _, name := range names {
		list = append(list, name)
	}

	for i, e := range p.Engines {
		if e.Type != config.PortArtifact {
			continue
		}

		if p.Engines[i].Spec == nil {
			p.Engines[i].Spec = map[string]any{}
		}

		p.Engines[i].Spec["ignoreRepos"] = list
	}
}
