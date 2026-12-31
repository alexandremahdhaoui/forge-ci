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
	"errors"
	"fmt"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

var ErrRevisionMismatch = errors.New("the recorded decision is for another revision")

func (c *Controller) pinnedRevision(
	ctx context.Context, index engineIndex, id string,
) (citypes.Revision, releaseDecision, error) {
	decision, err := c.readEvaluation(ctx, index, id)
	if err != nil {
		return citypes.Revision{}, releaseDecision{}, err
	}

	if decision.Revision.ID != id {
		return citypes.Revision{}, releaseDecision{}, fmt.Errorf(
			"%w: asked for %s, the record answers for %s", ErrRevisionMismatch, id, orNothing(decision.Revision.ID))
	}

	return decision.Revision, decision, nil
}
