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

package factoryadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
)

const (
	GeneratedPath = ".forge/factory-generated.json"
	LocksPath     = ".forge/dependency-locks.json"
)

type Record struct {
	WrittenByTheFactory map[string][]string
}

type recordedFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

func Read(fs fsadapter.FS, root string) (Record, error) {
	var generated struct {
		Files []recordedFile `json:"files"`
	}

	if err := readJSON(fs, root, GeneratedPath, &generated); err != nil {
		return Record{}, err
	}

	var locks struct {
		Locks []recordedFile `json:"locks"`
	}

	if err := readJSON(fs, root, LocksPath, &locks); err != nil {
		return Record{}, err
	}

	record := Record{WrittenByTheFactory: map[string][]string{}}

	for _, file := range append(generated.Files, locks.Locks...) {
		repo, rest, inRepo := strings.Cut(path.Clean(file.Path), "/")
		if !inRepo || strings.HasPrefix(repo, ".") || file.SHA256 == "" {
			continue
		}

		digest, err := digestOf(fs, root, file.Path)
		if err != nil {
			return Record{}, err
		}

		if digest == file.SHA256 {
			record.WrittenByTheFactory[repo] = append(record.WrittenByTheFactory[repo], rest)
		}
	}

	for _, files := range record.WrittenByTheFactory {
		sort.Strings(files)
	}

	return record, nil
}

func readJSON(fs fsadapter.FS, root, name string, into any) error {
	target := filepath.Join(root, filepath.FromSlash(name))

	exists, err := fs.Exists(target)
	if err != nil || !exists {
		return err
	}

	raw, err := fs.ReadFile(target)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("reading the record %s of forge-factory: %w", name, err)
	}

	return nil
}

func digestOf(fs fsadapter.FS, root, name string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(name))

	exists, err := fs.Exists(target)
	if err != nil || !exists {
		return "", err
	}

	raw, err := fs.ReadFile(target)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:]), nil
}
