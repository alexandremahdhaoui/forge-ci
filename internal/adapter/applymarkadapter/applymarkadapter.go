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

package applymarkadapter

import (
	"fmt"
	"os"
)

const Variable = "FORGE_CI_IN_APPLY"

type Mark interface {
	Set() (wasSet bool, err error)
}

type Environment struct{}

var _ Mark = Environment{}

func New() Environment { return Environment{} }

func (Environment) Set() (bool, error) {
	wasSet := os.Getenv(Variable) != ""

	if err := os.Setenv(Variable, "1"); err != nil {
		return false, fmt.Errorf("marking the apply in progress: %w", err)
	}

	return wasSet, nil
}
