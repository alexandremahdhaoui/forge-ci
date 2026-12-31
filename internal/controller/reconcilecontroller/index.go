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

package reconcilecontroller

import (
	"fmt"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

type engineIndex struct {
	engines    map[string]config.Engine
	managers   map[string]config.Manager
	targetsBy  map[string]config.Target
	stateAlias string
	stateURI   string
	stateSpec  map[string]any

	secretNames []string
	files       map[string]string

	recordRoot   string
	records      map[string]recordedRun
	withoutState bool
}

func newIndex(p config.Pipeline, root string) engineIndex {
	idx := engineIndex{
		engines:   map[string]config.Engine{},
		managers:  map[string]config.Manager{},
		targetsBy: map[string]config.Target{},
		records:   map[string]recordedRun{},
	}

	for _, e := range p.Engines {
		e.Spec = orEmpty(e.Spec)
		idx.engines[e.Alias] = e
	}

	for _, m := range p.Managers {
		m.Spec = orEmpty(m.Spec)
		idx.managers[m.Alias] = m
	}

	for _, t := range p.Targets {
		idx.targetsBy[t.Alias] = t
	}

	if state, ok := idx.engines[p.State]; ok {
		idx.stateAlias = state.Alias
		idx.stateURI = state.Engine
		idx.stateSpec = state.Spec
	}

	idx.stateSpec = orEmpty(idx.stateSpec)

	if _, ok := idx.stateSpec["root"]; !ok && root != "" {
		idx.stateSpec["root"] = root
	}

	return idx
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}

	return m
}

func (i engineIndex) require(alias string, want config.Port) (config.Engine, error) {
	engine, ok := i.engines[alias]
	if !ok {
		return config.Engine{}, fmt.Errorf("%q: %w", alias, ErrEngine)
	}

	if engine.Type != want {
		return config.Engine{}, fmt.Errorf("%q is a %s engine, want %s", alias, engine.Type, want)
	}

	return engine, nil
}

func (i engineIndex) manager(alias string) (config.Manager, error) {
	manager, ok := i.managers[alias]
	if !ok {
		return config.Manager{}, fmt.Errorf("manager %q: %w", alias, ErrEngine)
	}

	return manager, nil
}

func (i engineIndex) targets(_ config.Pipeline, aliases []string) []citypes.Target {
	out := make([]citypes.Target, 0, len(aliases))

	for _, alias := range aliases {
		t, ok := i.targetsBy[alias]
		if !ok {
			continue
		}

		out = append(out, citypes.Target{
			Alias:  t.Alias,
			Binary: t.Binary,
			Args:   t.Args,
			In:     t.In,
		})
	}

	return out
}
