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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"sigs.k8s.io/yaml"
)

const (
	GeneratedPath = ".forge/factory-generated.json"
	LocksPath     = ".forge/dependency-locks.json"

	factoryFile     = "forge-factory.yaml"
	sourceDirectory = "workspace"
)

var copiesAtTheRoot = []string{"forge-ci.yaml", factoryFile}

type Record struct {
	WrittenByTheFactory map[string][]string
	OfUnknownOrigin     map[string]string
}

type Show func(ctx context.Context, dir, revision, file string) (content string, found bool, err error)

type recordedFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	GitSHA256 string `json:"gitSha256"`
}

type reader struct {
	fs   fsadapter.FS
	show Show
	root string
}

func Read(ctx context.Context, fs fsadapter.FS, show Show, root string, members []string) (Record, error) {
	r := reader{fs: fs, show: show, root: root}

	files, err := r.recordedFiles()
	if err != nil {
		return Record{}, err
	}

	record := Record{WrittenByTheFactory: map[string][]string{}, OfUnknownOrigin: map[string]string{}}

	for name, file := range files {
		if strings.HasPrefix(name, ".") {
			continue
		}

		digest, err := r.digestOf(name)
		if err != nil {
			return Record{}, err
		}

		if digest == "" {
			continue
		}

		member, rest, inMember := strings.Cut(name, "/")

		var committed string
		if inMember {
			if committed, err = r.digestInGit(ctx, member, rest); err != nil {
				return Record{}, err
			}
		}

		isTheContentOfGit := digest == committed
		isTheLastContentOfTheFactory := digest == file.SHA256 && committed == file.GitSHA256

		switch {
		case !isTheContentOfGit && !isTheLastContentOfTheFactory:
			record.OfUnknownOrigin[name] = digest
		case inMember:
			record.WrittenByTheFactory[member] = append(record.WrittenByTheFactory[member], rest)
		}
	}

	for _, excused := range record.WrittenByTheFactory {
		slices.Sort(excused)
	}

	return record, r.addTheChangedCopies(ctx, members, record.OfUnknownOrigin)
}

func (r reader) recordedFiles() (map[string]recordedFile, error) {
	var generated struct {
		Files []recordedFile `json:"files"`
	}

	if err := r.readJSON(GeneratedPath, &generated); err != nil {
		return nil, err
	}

	var locks struct {
		Locks []recordedFile `json:"locks"`
	}

	if err := r.readJSON(LocksPath, &locks); err != nil {
		return nil, err
	}

	files := map[string]recordedFile{}
	for _, file := range append(generated.Files, locks.Locks...) {
		files[path.Clean(file.Path)] = file
	}

	return files, nil
}

func (r reader) clonedMembers() ([]string, error) {
	target := filepath.Join(r.root, factoryFile)

	exists, err := r.fs.Exists(target)
	if err != nil || !exists {
		return nil, err
	}

	raw, err := r.fs.ReadFile(target)
	if err != nil {
		return nil, err
	}

	var factory struct {
		Repos []struct {
			Name string `json:"name"`
		} `json:"repos"`
	}

	if err := yaml.Unmarshal(raw, &factory); err != nil {
		return nil, fmt.Errorf("reading the members in %s: %w", factoryFile, err)
	}

	var cloned []string

	for _, repo := range factory.Repos {
		exists, err := r.fs.Exists(filepath.Join(r.root, repo.Name, ".git"))
		if err != nil {
			return nil, err
		}

		if exists {
			cloned = append(cloned, repo.Name)
		}
	}

	return cloned, nil
}

func (r reader) addTheChangedCopies(ctx context.Context, repos []string, changed map[string]string) error {
	ofAFactory, err := r.fs.Exists(filepath.Join(r.root, filepath.FromSlash(GeneratedPath)))
	if err != nil {
		return err
	}

	cloned, err := r.clonedMembers()
	if err != nil {
		return err
	}

	members := slices.Concat(repos, cloned)

	for _, name := range copiesAtTheRoot {
		digest, err := r.digestOf(name)
		if err != nil {
			return err
		}

		if digest == "" {
			continue
		}

		var sources []string

		for _, member := range members {
			committed, err := r.digestInGit(ctx, member, sourceDirectory+"/"+name)
			if err != nil {
				return err
			}

			if committed != "" {
				sources = append(sources, committed)
			}
		}

		needsASource := ofAFactory || len(sources) > 0

		if needsASource && !slices.Contains(sources, digest) {
			changed[name] = digest
		}
	}

	return nil
}

func (r reader) digestInGit(ctx context.Context, member, file string) (string, error) {
	content, found, err := r.show(ctx, filepath.Join(r.root, member), "HEAD", file)
	if err != nil {
		return "", fmt.Errorf("comparing %s/%s with git: %w", member, file, err)
	}

	if !found {
		return "", nil
	}

	return digest([]byte(content)), nil
}

func (r reader) readJSON(name string, into any) error {
	target := filepath.Join(r.root, filepath.FromSlash(name))

	exists, err := r.fs.Exists(target)
	if err != nil || !exists {
		return err
	}

	raw, err := r.fs.ReadFile(target)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("reading the record %s of forge-factory: %w", name, err)
	}

	return nil
}

func (r reader) digestOf(name string) (string, error) {
	target := filepath.Join(r.root, filepath.FromSlash(name))

	exists, err := r.fs.Exists(target)
	if err != nil || !exists {
		return "", err
	}

	raw, err := r.fs.ReadFile(target)
	if err != nil {
		return "", err
	}

	return digest(raw), nil
}

func digest(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}
