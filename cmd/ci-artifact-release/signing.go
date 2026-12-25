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
	"context"
	"crypto/ed25519"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

const github = "github.com/"

var publicKeysOfForge = engineregistry.PublicKeys

type signing struct {
	key     citypes.Secret
	known   []ed25519.PublicKey
	engines []registrytypes.Engine
}

func signingOf(spec map[string]any, root string, repos map[string]string) (signing, error) {
	declared, isDeclared := spec[citypes.SigningKeyEnv]
	if !isDeclared && "github.com/"+fmt.Sprint(spec["repo"]) == engineregistry.Toolchain {
		return signing{}, fmt.Errorf("forge reads the registry of engines from %s, and spec.%s is missing, so nothing would sign the registry", spec["repo"], citypes.SigningKeyEnv)
	}

	if !isDeclared {
		return signing{}, nil
	}

	variable, _ := declared.(string)
	if variable == "" {
		return signing{}, fmt.Errorf("spec.%s must be the name of an environment variable, and not %v", citypes.SigningKeyEnv, declared)
	}

	key, err := citypes.TakeSecretFromEnv(variable)
	if err != nil {
		return signing{}, err
	}

	if key == "" {
		return signing{}, fmt.Errorf("the variable %s is empty, so nothing can sign the registry of engines. "+
			"Store the private key as the secret %s of the repository that releases", variable, variable)
	}

	known, err := publicKeysOfForge()
	if err != nil {
		return signing{}, fmt.Errorf("signing the registry of engines: %w. Add the public key to pkg/engineregistry/public-keys.pem of forge", err)
	}

	if _, err := engineregistry.Sign(nil, string(key), known); err != nil {
		return signing{}, err
	}

	engines, err := engineregistry.EnginesOfMembers(slices.Sorted(maps.Keys(repos)), func(name string) ([]byte, error) {
		return os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	})

	return signing{key: key, known: known, engines: engines}, err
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
