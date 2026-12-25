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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

var ErrRecord = errors.New("the record of an earlier job does not fit to this run")

type record struct {
	Run             citypes.Run            `json:"run"`
	DependencyLocks []dependencyLockRecord `json:"dependencyLocks,omitempty"`
}

func recordFile(root, revision, stage, substage string) string {
	return filepath.Join(root, filepath.FromSlash(citypes.RecordDir), revision, stage, substage+".json")
}

func (c *Controller) keepRecord(ctx context.Context, index engineIndex, kept record) error {
	if index.recordRoot != "" {
		if err := c.writeRecord(index.recordRoot, kept); err != nil {
			return err
		}
	}

	if index.withoutState {
		return nil
	}

	return c.putRecord(ctx, index, kept)
}

func (c *Controller) writeRecord(root string, kept record) error {
	payload, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the record of %s/%s: %w", kept.Run.Stage, kept.Run.Substage, err)
	}

	file := recordFile(root, kept.Run.Revision, kept.Run.Stage, kept.Run.Substage)
	if err := c.fs.WriteFile(file, payload); err != nil {
		return fmt.Errorf("keeping the record of %s/%s: %w", kept.Run.Stage, kept.Run.Substage, err)
	}

	return nil
}

func (c *Controller) putRecord(ctx context.Context, index engineIndex, kept record) error {
	for _, lock := range kept.DependencyLocks {
		if err := c.putJSON(ctx, index, KindDependencyLock, lock.Revision+"/"+lock.Path, lock); err != nil {
			return err
		}
	}

	return c.putJSON(ctx, index, KindRun, runKey(kept.Run.Revision, kept.Run.Stage, kept.Run.Substage), kept.Run)
}

func (c *Controller) recordsOf(root, revision string, stages []config.Stage) ([]record, error) {
	var records []record

	for _, stage := range stages {
		for _, sub := range stage.Substages {
			file := recordFile(root, revision, stage.Name, sub.Name)

			exists, err := c.fs.Exists(file)
			if err != nil {
				return nil, fmt.Errorf("looking for the record of %s/%s: %w", stage.Name, sub.Name, err)
			}

			if !exists {
				continue
			}

			payload, err := c.fs.ReadFile(file)
			if err != nil {
				return nil, fmt.Errorf("reading the record of %s/%s: %w", stage.Name, sub.Name, err)
			}

			var kept record
			if err := json.Unmarshal(payload, &kept); err != nil {
				return nil, fmt.Errorf("reading the record of %s/%s: %w", stage.Name, sub.Name, err)
			}

			if err := kept.fits(revision, stage.Name, sub.Name); err != nil {
				return nil, fmt.Errorf("reading %s: %w", file, err)
			}

			records = append(records, kept)
		}
	}

	return records, nil
}

func (r record) fits(revision, stage, substage string) error {
	if r.Run.Revision != revision || r.Run.Stage != stage || r.Run.Substage != substage {
		return fmt.Errorf("%w: it names %s/%s of the revision %s, and the file belongs to %s/%s of the revision %s",
			ErrRecord, r.Run.Stage, r.Run.Substage, r.Run.Revision, stage, substage, revision)
	}

	for _, lock := range r.DependencyLocks {
		sum := sha256.Sum256([]byte(lock.Lockfile))

		if lock.Revision != revision || !filepath.IsLocal(lock.Path) || path.Clean(lock.Path) != lock.Path || hex.EncodeToString(sum[:]) != lock.SHA256 {
			return fmt.Errorf("%w: its dependency lock %q of the revision %s has a wrong path, revision or checksum", ErrRecord, lock.Path, lock.Revision)
		}
	}

	return nil
}
