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
	"fmt"
	"os"
)

const (
	Redacted      = "[redacted]"
	SigningKeyEnv = "signingKeyEnv"
)

type Secret string

func (Secret) String() string { return Redacted }

func (Secret) GoString() string { return Redacted }

func SecretFromEnv(variable string) Secret { return Secret(os.Getenv(variable)) }

func TakeSecretFromEnv(variable string) (Secret, error) {
	secret := SecretFromEnv(variable)

	if err := os.Unsetenv(variable); err != nil {
		return "", fmt.Errorf("removing the variable %s from the environment: %w", variable, err)
	}

	return secret, nil
}
