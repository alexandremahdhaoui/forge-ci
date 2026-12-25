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

	return registry{file: filepath.Join(root, filepath.FromSlash(citypes.RegistryFile)), known: known.For(version), engines: engines}, err
}

type signatureRule struct{ file, lastWithout, source string }

var signatureRules = []signatureRule{
	{engineregistry.SignatureFile, engineregistry.LastReleaseWithoutRegistry, "LastReleaseWithoutRegistry in pkg/engineregistry/reader.go"},
	{engineregistry.SignatureFileMLDSA65, engineregistry.LastReleaseWithOneSignature, "LastReleaseWithOneSignature in pkg/engineregistry/keys.go"},
}

func refuseAnUnsignedReleaseBefore(ctx context.Context, api githubadapter.API, home string, known engineregistry.Keys) error {
	releases, err := api.Releases(ctx, home)
	if err != nil {
		return err
	}

	for _, rule := range signatureRules {
		if err := rule.refuseAReleaseWithout(releases, known); err != nil {
			return err
		}
	}

	return nil
}

func (s signatureRule) refuseAReleaseWithout(releases []githubadapter.Release, known engineregistry.Keys) error {
	at := slices.IndexFunc(releases, func(release githubadapter.Release) bool {
		return !release.Draft && engineregistry.HasRegistry(release.TagName) &&
			slices.Contains(known.For(release.TagName).SignatureFiles(), s.file) && !s.isSigned(release)
	})
	if at < 0 {
		return nil
	}

	unsigned := releases[at].TagName
	repair := fmt.Sprintf("Write %s to %s of forge", unsigned, s.source)

	if slices.ContainsFunc(releases, s.isSigned) {
		repair = fmt.Sprintf("Delete the release %s on GitHub, because a signed release exists already and must keep its registry", unsigned)
	}

	return fmt.Errorf("the release %s has no file %s, and forge refuses the engines of every release after %s without it. %s",
		unsigned, s.file, s.lastWithout, repair)
}

func (s signatureRule) isSigned(release githubadapter.Release) bool {
	return !release.Draft && slices.ContainsFunc(release.Assets, func(asset githubadapter.Asset) bool { return asset.Name == s.file })
}

func (r registry) fileOf(name string) string { return filepath.Join(filepath.Dir(r.file), name) }

func (r registry) hasSignatures() bool {
	return !slices.ContainsFunc(r.known.SignatureFiles(), func(name string) bool {
		_, err := os.Stat(r.fileOf(name))

		return err != nil
	})
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (r registry) waitForSignature(out citypes.ArtifactOutput, build func(createdAt string) ([]byte, error)) (citypes.ArtifactOutput, error) {
	index, err := build(now())
	if err != nil {
		return out, fmt.Errorf("writing the registry: %w", err)
	}

	out.Index = string(index)
	out.Reason = fmt.Sprintf("%s has no signature yet, missing %s", r.file, strings.Join(r.known.SignatureFiles(), " and "))

	return out, r.write(index)
}

func (r registry) signed(revision string, build func(createdAt string) ([]byte, error)) (map[string][]byte, error) {
	files := map[string][]byte{}

	for _, name := range append(r.known.SignatureFiles(), engineregistry.IndexFile) {
		content, err := os.ReadFile(r.fileOf(name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}

		if err != nil {
			return nil, fmt.Errorf("reading the signed registry: %w", err)
		}

		files[name] = content
	}

	index := files[engineregistry.IndexFile]

	if err := r.check(index, files); err != nil {
		return nil, err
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
		return nil, fmt.Errorf("the signed registry %s does not name exactly the programs and the engines of this release, so somebody changed one of them after the signature", r.file)
	}

	return files, nil
}

func (r registry) check(index []byte, signatures map[string][]byte) error {
	if _, err := engineregistry.Open(index, signatures, r.known); err != nil {
		return fmt.Errorf("%w. The private key in the secret fits no public key in pkg/engineregistry/public-keys.pem of forge", err)
	}

	if _, err := engineregistry.Open(index, signatures, r.known.Newest()); err != nil {
		return fmt.Errorf("an old key signed the registry: %w. The newest public key of each kind stands first in pkg/engineregistry/public-keys.pem of forge, and the secret must hold its private key", err)
	}

	return nil
}

func (r registry) write(index []byte) error {
	for _, rule := range signatureRules {
		if err := os.RemoveAll(r.fileOf(rule.file)); err != nil {
			return fmt.Errorf("removing the signature of another registry: %w", err)
		}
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
