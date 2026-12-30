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
	"path/filepath"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

var ErrUncommittedWork = errors.New("a release needs committed files")

func publishingStage(p config.Pipeline, index engineIndex, only string) string {
	for _, stage := range p.Stages {
		if (only == "" || only == stage.Name) && hasArtifactEngine(index, stage) {
			return stage.Name
		}
	}

	return ""
}

func (c *Controller) refuseUncommittedWork(
	ctx context.Context, p config.Pipeline, index engineIndex, root string, revision citypes.Revision, publishing string,
) error {
	if len(revision.Dirty) == 0 {
		return nil
	}

	record, err := factoryadapter.Read(c.fs, root)
	if err != nil {
		return err
	}

	var text strings.Builder

	fmt.Fprintf(&text, "stage %q publishes, and git does not hold these files of revision %s:\n", publishing, revision.ID)

	for _, repo := range revision.Dirty {
		files, err := c.git.ChangedFiles(ctx, filepath.Join(root, repo), record.WrittenByTheFactory[repo]...)
		if err != nil {
			return fmt.Errorf("reading the changed files of %s: %w", repo, err)
		}

		fmt.Fprintf(&text, "  %s: %s\n", repo, strings.Join(files, ", "))
	}

	text.WriteString("commit them. forge-factory excuses only a file that no person changed: " +
		"to let it write such a file again, put the content of git back and run forge-factory sync")

	if first := p.Stages[0]; !hasArtifactEngine(index, first) {
		fmt.Fprintf(&text, "\nto test this work without a release, run: forge-ci apply --stage %s", first.Name)
	}

	return fmt.Errorf("%w: %s", ErrUncommittedWork, text.String())
}
