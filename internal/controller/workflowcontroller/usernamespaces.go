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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const optionsForUserNamespaces = "--security-opt seccomp=unconfined --security-opt apparmor=runc --security-opt systempaths=unconfined"

const operators = "()[],.!<>=&|*"

var (
	tokenOfAnExpression = regexp.MustCompile(`\s+|'(?:[^']|'')*'|[()\[\],.!<>=&|*]|[^\s'()\[\],.!<>=&|*]+`)
	nameOrNumber        = regexp.MustCompile(`^[-+]?\w[\w-]*$`)
	number              = regexp.MustCompile(`^[-+]?\d`)

	namesWithoutAKey = []string{
		"env", "github", "inputs", "job", "matrix", "needs", "runner", "steps", "strategy", "vars",
		"false", "infinity", "nan", "null", "true",
	}
)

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
		if strings.ContainsAny(file.Content, "\u0085\u2028\u2029") {
			return fmt.Errorf("container.allowUserNamespaces is set, and the workflow %q contains the character U+0085, U+2028 or U+2029: "+
				"not every YAML reader ends a line there, so a secret could stay hidden", file.Name)
		}

		var workflow map[string]any
		if err := yaml.UnmarshalStrict([]byte(file.Content), &workflow); err != nil {
			return fmt.Errorf("reading the rendered workflow %q: %w", file.Name, err)
		}

		jobs, _ := workflow["jobs"].(map[string]any)

		for name, content := range jobs {
			known[name] = true

			if !slices.Contains(s.Container.AllowUserNamespaces, name) {
				continue
			}

			job, _ := content.(map[string]any)

			if reason := whyTheJobMayHoldAKey(workflow, job); reason != "" {
				return fmt.Errorf("container.allowUserNamespaces names the job %q of the workflow %q, and this job %s: "+
					"a container that is less closed must not hold a key", name, file.Name, reason)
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

func whyTheJobMayHoldAKey(workflow, job map[string]any) string {
	sharedByEveryJob := maps.Clone(workflow)
	delete(sharedByEveryJob, "jobs")

	for _, text := range slices.Concat(textsOf(sharedByEveryJob), textsOf(job)) {
		if reason := keyInTheText(text); reason != "" {
			return reason
		}
	}

	if _, calls := job["uses"]; calls {
		return "calls another workflow"
	}

	permissions, stated := job["permissions"]
	if !stated {
		permissions = workflow["permissions"]
	}

	if !onlyReads(permissions) {
		return "gets a token that can write"
	}

	return ""
}

func onlyReads(permissions any) bool {
	rights, stated := permissions.(map[string]any)
	if !stated {
		return false
	}

	for _, right := range rights {
		if right != "read" && right != "none" {
			return false
		}
	}

	return true
}

func textsOf(node any) []string {
	var texts []string

	switch value := node.(type) {
	case string:
		texts = append(texts, value)
	case []any:
		for _, entry := range value {
			texts = append(texts, textsOf(entry)...)
		}
	case map[string]any:
		for key, entry := range value {
			texts = append(append(texts, key), textsOf(entry)...)
		}
	}

	return texts
}

func keyInTheText(text string) string {
	for {
		_, rest, found := strings.Cut(text, "${{")
		if !found {
			return ""
		}

		end := endOfTheExpression(rest)
		if end < 0 {
			return cannotRead(rest)
		}

		if reason := keyInTheExpression(rest[:end]); reason != "" {
			return reason
		}

		text = rest[end+len("}}"):]
	}
}

func endOfTheExpression(text string) int {
	quoted := false

	for i := range len(text) {
		switch {
		case text[i] == '\'':
			quoted = !quoted
		case !quoted && strings.HasPrefix(text[i:], "}}"):
			return i
		}
	}

	return -1
}

func keyInTheExpression(expression string) string {
	tokens := tokenOfAnExpression.FindAllString(expression, -1)
	if strings.Join(tokens, "") != expression {
		return cannotRead(expression)
	}

	tokens = slices.DeleteFunc(tokens, func(token string) bool { return strings.TrimSpace(token) == "" })

	for i, token := range tokens {
		isAProperty := i > 0 && tokens[i-1] == "."
		isAFunction := i+1 < len(tokens) && tokens[i+1] == "("

		switch {
		case strings.EqualFold(token, "secrets") && !isAProperty:
			return "gets a secret"
		case !nameOrNumber.MatchString(token):
			if !strings.HasPrefix(token, "'") && !strings.Contains(operators, token) {
				return cannotRead(expression)
			}
		case !isAProperty && !isAFunction && !number.MatchString(token) &&
			!slices.Contains(namesWithoutAKey, strings.ToLower(token)):
			return cannotRead(expression)
		}
	}

	return ""
}

func cannotRead(expression string) string {
	return fmt.Sprintf("contains an expression that forge-ci cannot read, %q", expression)
}
