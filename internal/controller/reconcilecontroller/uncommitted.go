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
	"slices"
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

func repoNames(p config.Pipeline) []string {
	names := make([]string, 0, len(p.Repos))
	for _, repo := range p.Repos {
		names = append(names, repo.Name)
	}

	slices.Sort(names)

	return names
}

func holderOf(file string) string {
	holder, _, _ := strings.Cut(file, "/")

	return holder
}

func unknownFiles(record factoryadapter.Record, repos []string) map[string]string {
	unknown := map[string]string{}

	for file, digest := range record.OfUnknownOrigin {
		if holder := holderOf(file); holder == file || slices.Contains(repos, holder) {
			unknown[file] = digest
		}
	}

	return unknown
}

func (c *Controller) refuseUncommittedWork(
	ctx context.Context, p config.Pipeline, index engineIndex, root string, revision citypes.Revision, publishing string,
) error {
	if len(revision.Dirty) == 0 {
		return nil
	}

	names := repoNames(p)

	record, err := factoryadapter.Read(ctx, c.fs, c.git.Show, root, names)
	if err != nil {
		return err
	}

	unknown := unknownFiles(record, names)

	var text strings.Builder

	fmt.Fprintf(&text, "stage %q publishes, and git does not hold these files of revision %s:\n", publishing, revision.ID)

	for _, holder := range revision.Dirty {
		if _, atTheRoot := unknown[holder]; atTheRoot {
			fmt.Fprintf(&text, "  %s at the root of the workspace\n", holder)

			continue
		}

		files, err := c.git.ChangedFiles(ctx, filepath.Join(root, holder), record.WrittenByTheFactory[holder]...)
		if err != nil {
			return fmt.Errorf("reading the changed files of %s: %w", holder, err)
		}

		for file := range unknown {
			if inHolder, found := strings.CutPrefix(file, holder+"/"); found && !slices.Contains(files, inHolder) {
				files = append(files, inHolder)
			}
		}

		slices.Sort(files)
		fmt.Fprintf(&text, "  %s: %s\n", holder, strings.Join(files, ", "))
	}

	text.WriteString("commit them. forge-factory excuses only a file that no person changed. " +
		"To let it write such a file again, put the content of git back and run forge-factory sync. " +
		"When git does not hold the file at all, delete it and run the same command. " +
		"Change forge-ci.yaml and forge-factory.yaml in the directory workspace of the factory repository, commit them there and copy them to the root. " +
		"When no repository holds such a file in its directory workspace, add it to the factory repository")

	if first := p.Stages[0]; !hasArtifactEngine(index, first) {
		fmt.Fprintf(&text, "\nto test this work without a release, run: forge-ci apply --stage %s", first.Name)
	}

	return fmt.Errorf("%w: %s", ErrUncommittedWork, text.String())
}
