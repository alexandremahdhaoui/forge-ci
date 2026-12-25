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

package artifactcontroller

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

type UploadDigest struct {
	Upload
	Digest string
	Size   int64
}

func repositoryOf(pathInTheWorkspace string) string {
	repository, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(pathInTheWorkspace)), "/")

	return repository
}

func BuildIndex(
	revision, createdAt string, release registrytypes.Release, files []UploadDigest, engines []registrytypes.Engine,
) ([]byte, error) {
	if strings.TrimSpace(revision) == "" {
		return nil, ErrRevision
	}

	byName := map[string]registrytypes.Tool{}
	repositories := map[string]string{}

	for _, engine := range engines {
		repositories[engine.Name] = repositoryOf(engine.Directory)

		if other, dup := byName[engine.Name]; dup {
			return nil, fmt.Errorf("two engines have the name %s: %s and %s. A short name has one engine", engine.Name, other.Address, engine.Address)
		}

		byName[engine.Name] = registrytypes.Tool{
			Name: engine.Name, Address: engine.Address, Kind: engine.Kind, Platforms: map[string]registrytypes.Platform{},
		}
	}

	for _, file := range files {
		if file.Name == "" || file.OS == "" || file.Arch == "" {
			continue
		}

		if file.Digest == "" {
			return nil, fmt.Errorf("upload %s carries no digest; the index never claims a byte nobody hashed", file.Path)
		}

		platform := file.OS + "/" + file.Arch

		tool, ok := byName[file.Name]
		if !ok {
			tool = registrytypes.Tool{Name: file.Name, Platforms: map[string]registrytypes.Platform{}}
			byName[file.Name] = tool
		}

		if repository, isEngine := repositories[file.Name]; isEngine && repository != file.Repo {
			return nil, fmt.Errorf("the program %s comes from the repository %s, and the engine %s stands in %s. A program and an engine with one name need one repository",
				file.Name, file.Repo, tool.Address, repository)
		}

		if _, dup := tool.Platforms[platform]; dup {
			return nil, fmt.Errorf("tool %s carries two binaries for %s; a distribution is unambiguous", file.Name, platform)
		}

		tool.Platforms[platform] = registrytypes.Platform{
			Digest: "sha256:" + file.Digest,
			Size:   file.Size,
			Asset:  file.Asset,
		}
	}

	index := registrytypes.Index{Revision: revision, CreatedAt: createdAt, Release: release, Tools: make([]registrytypes.Tool, 0, len(byName))}
	for _, tool := range byName {
		index.Tools = append(index.Tools, tool)
	}

	slices.SortFunc(index.Tools, func(left, right registrytypes.Tool) int { return strings.Compare(left.Name, right.Name) })

	raw, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding the distribution index: %w", err)
	}

	return append(raw, '\n'), nil
}
