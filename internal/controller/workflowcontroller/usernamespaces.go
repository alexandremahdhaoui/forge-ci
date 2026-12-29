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

package workflowcontroller

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const optionsForUserNamespaces = "--security-opt seccomp=unconfined --security-opt apparmor=runc --security-opt systempaths=unconfined"

var readsASecret = regexp.MustCompile(`(?i)\$\{\{(?:[^}]|\}[^}])*?\bsecrets\b`)

type rights map[string]string

type renderedWorkflow struct {
	Permissions rights                     `json:"permissions"`
	Jobs        map[string]json.RawMessage `json:"jobs"`
}

func writeContainer(b *strings.Builder, spec Spec, job string) {
	if spec.image == "" {
		return
	}

	fmt.Fprintf(b, "    container:\n      image: %s\n", spec.image)

	if slices.Contains(spec.Container.AllowUserNamespaces, job) {
		fmt.Fprintf(b, "      options: %s\n", optionsForUserNamespaces)
	}
}

func (s Spec) checkUserNamespaces(rendered []File) error {
	if len(s.Container.AllowUserNamespaces) == 0 {
		return nil
	}

	known := map[string]bool{}

	for _, file := range rendered {
		var workflow renderedWorkflow
		if err := yaml.Unmarshal([]byte(file.Content), &workflow); err != nil {
			return fmt.Errorf("reading the rendered workflow %q: %w", file.Name, err)
		}

		for name, text := range workflow.Jobs {
			known[name] = true

			if !slices.Contains(s.Container.AllowUserNamespaces, name) {
				continue
			}

			key, err := keyOf(text, workflow.Permissions)
			if err != nil {
				return fmt.Errorf("reading the job %q of the workflow %q: %w", name, file.Name, err)
			}

			if key != "" {
				return fmt.Errorf("container.allowUserNamespaces names the job %q of the workflow %q, and this job gets %s: "+
					"a container that is less closed must not hold one", name, file.Name, key)
			}
		}
	}

	for _, name := range s.Container.AllowUserNamespaces {
		if !known[name] {
			return fmt.Errorf("container.allowUserNamespaces names the job %q, and no such job exists: the jobs are %s",
				name, strings.Join(slices.Sorted(maps.Keys(known)), ", "))
		}
	}

	return nil
}

func keyOf(job json.RawMessage, ofTheWorkflow rights) (string, error) {
	if readsASecret.Match(job) {
		return "a secret", nil
	}

	var own struct {
		Permissions rights `json:"permissions"`
	}

	if err := json.Unmarshal(job, &own); err != nil {
		return "", err
	}

	given := own.Permissions
	if given == nil {
		given = ofTheWorkflow
	}

	if given == nil || slices.Contains(slices.Collect(maps.Values(given)), "write") {
		return "a token that can write", nil
	}

	return "", nil
}
