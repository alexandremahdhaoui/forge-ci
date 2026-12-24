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
	"encoding/json"
	"reflect"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-revision-spec/pkg/revisiontypes"
)

func toWire(revision citypes.Revision) revisiontypes.Revision {
	wire := revisiontypes.Revision{Id: revision.ID, CreatedAt: revision.CreatedAt}

	if len(revision.Repos) > 0 {
		repos := make(map[string]string, len(revision.Repos))
		for name, sha := range revision.Repos {
			repos[name] = sha
		}

		wire.Repos = &repos
	}

	if len(revision.Dirty) > 0 {
		dirty := append([]string{}, revision.Dirty...)
		wire.Dirty = &dirty
	}

	return wire
}

func sameBeyondItsTimestamp(payload string, revision citypes.Revision) (bool, error) {
	var recorded revisiontypes.Revision
	if err := json.Unmarshal([]byte(payload), &recorded); err != nil {
		return false, err
	}

	minted := toWire(revision)
	recorded.CreatedAt = minted.CreatedAt

	return reflect.DeepEqual(recorded, minted), nil
}
