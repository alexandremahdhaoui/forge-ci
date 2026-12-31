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

package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

const github = "github.com/"

var publicKeysOfForge = engineregistry.PublicKeys

type registry struct {
	file    string
	known   engineregistry.Keys
	engines []registrytypes.Engine
}

func isToolchain(home string) bool { return github+home == engineregistry.Toolchain }

func registryOf(root, version string, repos map[string]string) (registry, error) {
	if !engineregistry.HasRegistry(version) {
		return registry{}, fmt.Errorf("forge never asks the release %s for a registry, because LastReleaseWithoutRegistry in pkg/engineregistry/reader.go of forge is %s. "+
			"Write the newest release without a signature there", version, engineregistry.LastReleaseWithoutRegistry)
	}

	known, err := publicKeysOfForge()
	if err != nil {
		return registry{}, fmt.Errorf("signing the registry of engines: %w. Add the public key to pkg/engineregistry/public-keys.pem of forge", err)
	}

	engines, err := engineregistry.EnginesOfMembers(slices.Sorted(maps.Keys(repos)), func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	})

	return registry{file: filepath.Join(root, filepath.FromSlash(citypes.RegistryFile)), known: known, engines: engines}, err
}

func refuseAnUnsignedReleaseBefore(ctx context.Context, api githubadapter.API, home string) error {
	releases, err := api.Releases(ctx, home)
	if err != nil {
		return err
	}

	isUnsigned := func(release githubadapter.Release) bool {
		return !release.Draft && engineregistry.HasRegistry(release.TagName) && !isSigned(release)
	}

	at := slices.IndexFunc(releases, isUnsigned)
	if at < 0 {
		return nil
	}

	unsigned := releases[at].TagName
	repair := fmt.Sprintf("Write %s to LastReleaseWithoutRegistry in pkg/engineregistry/reader.go of forge", unsigned)

	if slices.ContainsFunc(releases, isSigned) {
		repair = fmt.Sprintf("Delete the release %s on GitHub, because a signed release exists already and must keep its registry", unsigned)
	}

	return fmt.Errorf("the release %s has no file %s, and forge refuses the engines of every release after %s without it. %s",
		unsigned, engineregistry.SignatureFile, engineregistry.LastReleaseWithoutRegistry, repair)
}

func isSigned(release githubadapter.Release) bool {
	return !release.Draft && slices.ContainsFunc(release.Assets, func(asset githubadapter.Asset) bool { return asset.Name == engineregistry.SignatureFile })
}

func (r registry) signatureFile() string {
	return filepath.Join(filepath.Dir(r.file), engineregistry.SignatureFile)
}

func (r registry) hasSignature() bool {
	_, err := os.Stat(r.signatureFile())

	return err == nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (r registry) waitForSignature(out citypes.ArtifactOutput, build func(createdAt string) ([]byte, error)) (citypes.ArtifactOutput, error) {
	index, err := build(now())
	if err != nil {
		return out, fmt.Errorf("writing the registry: %w", err)
	}

	out.Unsigned = []string{citypes.RegistryFile}
	out.Reason = fmt.Sprintf("%s has no signature yet, missing %s", r.file, engineregistry.SignatureFile)

	return out, r.write(index)
}

func (r registry) signed(revision string, build func(createdAt string) ([]byte, error)) (map[string][]byte, error) {
	index, errOfIndex := os.ReadFile(r.file)
	signature, errOfSignature := os.ReadFile(r.signatureFile())

	if err := errors.Join(errOfIndex, errOfSignature); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading the signed registry: %w", err)
	}

	if !r.known.Verify(index, signature) {
		return nil, fmt.Errorf("bad signature: %s fits no public key in pkg/engineregistry/public-keys.pem of forge", r.signatureFile())
	}

	if !r.known.SigningKey().Verify(index, signature) {
		return nil, fmt.Errorf("old key: %s fits a public key in pkg/engineregistry/public-keys.pem of forge, but only the first key of this file may sign a release", r.signatureFile())
	}

	var written registrytypes.Index
	if err := json.Unmarshal(index, &written); err != nil {
		return nil, fmt.Errorf("parsing the signed registry: %w", err)
	}

	if written.Revision != revision {
		return nil, nil
	}

	expected, err := build(written.CreatedAt)
	if err != nil {
		return nil, err
	}

	if !bytes.Equal(expected, index) {
		return nil, fmt.Errorf("the signed registry %s does not fit this release: %w", r.file, firstDifference(written, expected))
	}

	return map[string][]byte{engineregistry.IndexFile: index, engineregistry.SignatureFile: signature}, nil
}

func firstDifference(signed registrytypes.Index, expected []byte) error {
	var release registrytypes.Index
	if err := json.Unmarshal(expected, &release); err != nil {
		return fmt.Errorf("parsing the registry of this release: %w", err)
	}

	differences := factoryadapter.Differences("%s: the signed registry holds %s, this release holds %s", entriesOf(signed), entriesOf(release))
	if len(differences) == 0 {
		return errors.New("both hold the same entries, and only the form of the file differs")
	}

	return fmt.Errorf("%s. Number of differences: %d", differences[0], len(differences))
}

func entriesOf(index registrytypes.Index) map[string]string {
	entries := map[string]string{"release": index.Release.Repo + " " + index.Release.Tag}

	for _, tool := range index.Tools {
		entries["tool "+tool.Name] = cmp.Or(strings.TrimSpace(tool.Kind+" "+tool.Address), "a program")

		for platform, file := range tool.Platforms {
			entries["tool "+tool.Name+" for "+platform] = fmt.Sprintf("%s with %d bytes and the digest %s", file.Asset, file.Size, file.Digest)
		}
	}

	return entries
}

func (r registry) write(index []byte) error {
	if err := os.RemoveAll(r.signatureFile()); err != nil {
		return fmt.Errorf("removing the signature of another registry: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(r.file), 0o750); err != nil {
		return fmt.Errorf("creating the directory of the registry: %w", err)
	}

	if err := os.WriteFile(r.file, index, 0o600); err != nil {
		return fmt.Errorf("writing the registry: %w", err)
	}

	return nil
}

func refusePrivateRepositories(ctx context.Context, api githubadapter.API, home string, engines []registrytypes.Engine) error {
	private, err := api.IsPrivate(ctx, home)
	if err != nil || private {
		return err
	}

	checked := map[string]bool{}

	for _, engine := range engines {
		repo, err := repositoryOf(engine.Address)
		if err != nil {
			return err
		}

		if checked[repo] {
			continue
		}

		checked[repo] = true

		private, err := api.IsPrivate(ctx, repo)
		if err != nil {
			return err
		}

		if private {
			return fmt.Errorf("the repository of the engine %s is private, and the public repository %s would show its name", engine.Name, home)
		}
	}

	return nil
}

func repositoryOf(address string) (string, error) {
	parts := strings.SplitN(strings.TrimPrefix(address, github), "/", 3)
	if !strings.HasPrefix(address, github) || len(parts) < 3 {
		return "", fmt.Errorf("the engine %s stands on no repository of GitHub, so nothing proves that its name is public", address)
	}

	return parts[0] + "/" + parts[1], nil
}
