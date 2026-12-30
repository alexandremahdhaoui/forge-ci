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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const SecretNamesKey = "secret-names"

var ErrNoSecretNames = errors.New(
	"the state holds no names of the declared secrets, so a run could print a secret; run the phase " +
		PhaseSelfReconcile + " first")

func (c *Controller) writeSecretNames(ctx context.Context, index engineIndex, names []string) error {
	slices.Sort(names)

	return c.putJSON(ctx, index, KindOwned, SecretNamesKey, slices.Compact(names))
}

func (c *Controller) readSecretNames(ctx context.Context, index engineIndex) ([]string, error) {
	var out citypes.StateGetOutput

	if err := c.callState(ctx, index, ToolGet, citypes.StateGetInput{
		Kind: KindOwned, Key: SecretNamesKey, Spec: index.stateSpec,
	}, &out); err != nil {
		return nil, err
	}

	if !out.Found {
		return nil, ErrNoSecretNames
	}

	var names []string
	if err := json.Unmarshal([]byte(out.Payload), &names); err != nil {
		return nil, fmt.Errorf("reading the names of the declared secrets: %w", err)
	}

	return names, nil
}
