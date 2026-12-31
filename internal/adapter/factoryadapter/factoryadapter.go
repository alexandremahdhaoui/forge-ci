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
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
)

const (
	GeneratedPath = ".forge/factory-generated.json"
	LocksPath     = ".forge/dependency-locks.json"

	factoryFile     = "forge-factory.yaml"
	sourceDirectory = "workspace"
)

var ErrNoMembers = errors.New("the record " + GeneratedPath + " does not name the members of the workspace. run: forge-factory sync")

var (
	copiesAtTheRoot   = []string{"forge-ci.yaml", factoryFile}
	toolsOfTheFactory = []string{".forge/engines.yaml", ".forge/toolchain-image"}
)

type Record struct {
	Members             []string
	WrittenByTheFactory map[string][]string
	OfUnknownOrigin     map[string]string
	Files               map[string]string
}

type Lock struct {
	Path      string
	SHA256    string
	GitSHA256 string
	Digest    string
	Content   string
}

type Show func(ctx context.Context, dir, revision, file string) (content string, found bool, err error)

type recordedFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	GitSHA256 string `json:"gitSha256"`
}

type records struct {
	members   []string
	generated []recordedFile
	locks     []recordedFile
}

type reader struct {
	fs   fsadapter.FS
	show Show
	root string
}

func Read(ctx context.Context, fs fsadapter.FS, show Show, root string, repos []string) (Record, error) {
	r := reader{fs: fs, show: show, root: root}

	recorded, err := r.records()
	if err != nil {
		return Record{}, err
	}

	members := slices.Concat(recorded.members, repos)
	slices.Sort(members)

	record := Record{
		Members:             slices.Compact(members),
		WrittenByTheFactory: map[string][]string{},
		OfUnknownOrigin:     map[string]string{},
		Files:               map[string]string{},
	}

	files := map[string]recordedFile{}
	for _, file := range slices.Concat(recorded.generated, recorded.locks) {
		files[path.Clean(file.Path)] = file
	}

	for name, file := range files {
		if err := r.add(ctx, &record, name, file); err != nil {
			return Record{}, err
		}
	}

	partOfTheID := slices.Clone(toolsOfTheFactory)
	for _, lock := range recorded.locks {
		partOfTheID = append(partOfTheID, path.Clean(lock.Path))
	}

	for _, name := range partOfTheID {
		if err := r.addDigest(record.Files, name); err != nil {
			return Record{}, err
		}
	}

	for _, excused := range record.WrittenByTheFactory {
		slices.Sort(excused)
	}

	ofAFactory := len(recorded.members) > 0

	return record, r.addTheCopies(ctx, record, ofAFactory)
}

func (r reader) add(ctx context.Context, record *Record, name string, file recordedFile) error {
	if strings.HasPrefix(name, ".") {
		return nil
	}

	digest, _, err := r.digestOf(name)
	if err != nil || digest == "" {
		return err
	}

	member, rest, inMember := strings.Cut(name, "/")

	var committed string
	if inMember {
		if committed, err = r.digestInGit(ctx, member, rest); err != nil {
			return err
		}
	} else {
		record.Files[name] = digest
	}

	isTheContentOfGit := digest == committed
	isTheLastContentOfTheFactory := digest == file.SHA256 && committed == file.GitSHA256

	switch {
	case !isTheContentOfGit && !isTheLastContentOfTheFactory:
		record.OfUnknownOrigin[name] = digest
		record.Files[name] = digest
	case inMember:
		record.WrittenByTheFactory[member] = append(record.WrittenByTheFactory[member], rest)
	}

	return nil
}

func (r reader) addDigest(files map[string]string, name string) error {
	digest, _, err := r.digestOf(name)
	if err != nil || digest == "" {
		return err
	}

	files[name] = digest

	return nil
}

func (r reader) addTheCopies(ctx context.Context, record Record, ofAFactory bool) error {
	for _, name := range copiesAtTheRoot {
		digest, _, err := r.digestOf(name)
		if err != nil {
			return err
		}

		if digest == "" {
			continue
		}

		record.Files[name] = digest

		var sources []string

		for _, member := range record.Members {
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
			record.OfUnknownOrigin[name] = digest
		}
	}

	return nil
}

func (r reader) records() (records, error) {
	var generated struct {
		Members []string       `json:"members"`
		Files   []recordedFile `json:"files"`
	}

	recorded, err := r.readJSON(GeneratedPath, &generated)
	if err != nil {
		return records{}, err
	}

	ofAFactory, err := r.fs.Exists(filepath.Join(r.root, factoryFile))
	if err != nil {
		return records{}, err
	}

	if (recorded || ofAFactory) && len(generated.Members) == 0 {
		return records{}, ErrNoMembers
	}

	var locks struct {
		Locks []recordedFile `json:"locks"`
	}

	if _, err := r.readJSON(LocksPath, &locks); err != nil {
		return records{}, err
	}

	return records{members: generated.Members, generated: generated.Files, locks: locks.Locks}, nil
}

func ReadLocks(fs fsadapter.FS, root string) ([]Lock, error) {
	r := reader{fs: fs, root: root}

	var recorded struct {
		Locks []recordedFile `json:"locks"`
	}

	if _, err := r.readJSON(LocksPath, &recorded); err != nil {
		return nil, err
	}

	locks := make([]Lock, 0, len(recorded.Locks))

	for _, file := range recorded.Locks {
		digest, content, err := r.digestOf(file.Path)
		if err != nil {
			return nil, err
		}

		locks = append(locks, Lock{
			Path: file.Path, SHA256: file.SHA256, GitSHA256: file.GitSHA256, Digest: digest, Content: content,
		})
	}

	return locks, nil
}

func (r Record) ChangesSince(before map[string]string) string {
	return strings.Join(Differences("%s changed from %s to %s", before, r.Files), "\n")
}

func Differences(format string, wanted, found map[string]string) []string {
	all := map[string]string{}
	maps.Copy(all, wanted)
	maps.Copy(all, found)

	var lines []string

	for _, name := range slices.Sorted(maps.Keys(all)) {
		if wanted[name] != found[name] {
			lines = append(lines, fmt.Sprintf(format, name, cmp.Or(wanted[name], "nothing"), cmp.Or(found[name], "nothing")))
		}
	}

	return lines
}

func (r reader) digestInGit(ctx context.Context, member, file string) (string, error) {
	content, found, err := r.show(ctx, filepath.Join(r.root, member), "HEAD", file)
	if err != nil {
		return "", fmt.Errorf("comparing %s/%s with git: %w", member, file, err)
	}

	if !found {
		return "", nil
	}

	return digestOf([]byte(content)), nil
}

func (r reader) readJSON(name string, into any) (bool, error) {
	target := filepath.Join(r.root, filepath.FromSlash(name))

	exists, err := r.fs.Exists(target)
	if err != nil || !exists {
		return false, err
	}

	raw, err := r.fs.ReadFile(target)
	if err != nil {
		return false, err
	}

	if err := json.Unmarshal(raw, into); err != nil {
		return false, fmt.Errorf("reading the record %s of forge-factory: %w", name, err)
	}

	return true, nil
}

func (r reader) digestOf(name string) (digest, content string, err error) {
	target := filepath.Join(r.root, filepath.FromSlash(name))

	exists, err := r.fs.Exists(target)
	if err != nil || !exists {
		return "", "", err
	}

	raw, err := r.fs.ReadFile(target)
	if err != nil {
		return "", "", err
	}

	return digestOf(raw), string(raw), nil
}

func digestOf(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}
