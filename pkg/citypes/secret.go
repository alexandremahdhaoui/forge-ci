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

package citypes

import (
	"cmp"
	"encoding/base64"
	"os"
	"slices"
	"strings"
)

const (
	Redacted       = "[redacted]"
	shortestSecret = 8
)

type Secret string

func (Secret) String() string { return Redacted }

func (Secret) GoString() string { return Redacted }

func SecretFromEnv(variable string) Secret { return Secret(os.Getenv(variable)) }

func HideSecretsOf(environment []string, declared ...string) *strings.Replacer {
	var secrets []string

	for _, variable := range environment {
		name, value, _ := strings.Cut(variable, "=")
		value = strings.TrimSpace(value)

		if !slices.Contains(declared, name) && !namesASecret(name) || len(value) < shortestSecret {
			continue
		}

		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(value[:len(value)/3*3])))

		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= shortestSecret {
				secrets = append(secrets, line)
			}
		}
	}

	slices.SortFunc(secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })

	var pairs []string
	for _, secret := range secrets {
		pairs = append(pairs, secret, Redacted)
	}

	return strings.NewReplacer(pairs...)
}

func namesASecret(name string) bool {
	return slices.ContainsFunc([]string{"TOKEN", "SECRET", "PASSWORD", "KEY"}, func(end string) bool {
		return strings.HasSuffix(strings.ToUpper(name), end)
	})
}
