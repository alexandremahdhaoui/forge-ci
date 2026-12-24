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

package docstypes

type Tool struct {
	Name string `json:"name"`
	Does string `json:"does"`
}

type SpecKey struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Means    string `json:"means"`
}

type Example struct {
	Tool  string `json:"tool"`
	Input string `json:"input"`
}

type Engine struct {
	Name    string    `json:"name"`
	Port    string    `json:"port"`
	Tagline string    `json:"tagline"`
	Why     string    `json:"why"`
	Tools   []Tool    `json:"tools"`
	Spec    []SpecKey `json:"spec,omitempty"`
	Example Example   `json:"example"`
	Notes   string    `json:"notes,omitempty"`
	Version string    `json:"version"`
}

type Decision struct {
	Title    string `json:"title"`
	Decided  string `json:"decided"`
	Why      string `json:"why"`
	Costs    string `json:"costs"`
	Reversed bool   `json:"reversed,omitempty"`
}

type Decisions struct {
	Groups []DecisionGroup `json:"groups"`
}

type DecisionGroup struct {
	Name      string     `json:"name"`
	Decisions []Decision `json:"decisions"`
}

type File struct {
	Path    string
	Content string
}
