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

package signaturecontroller

import (
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
)

var ErrKeyPair = errors.New("wrong private key")

func (c *Controller) VerifyRegistryKey(secret, keyTest string) error {
	known, err := c.keys()
	if err != nil {
		return fmt.Errorf("verifying the secret %s: %w", secret, err)
	}

	return c.verifyKey(secret, keyTest, known.SigningKey(), "the first key in pkg/engineregistry/public-keys.pem of forge")
}

func (c *Controller) VerifyImageKey(secret, keyTest, publicKeys string) error {
	known, err := ReadImageKeys(c.fs, ".", publicKeys)
	if err != nil {
		return fmt.Errorf("verifying the secret %s: %w", secret, err)
	}

	return c.verifyKey(secret, keyTest, known, "any Ed25519 key in "+publicKeys)
}

func (c *Controller) verifyKey(secret, keyTest string, known engineregistry.Keys, place string) error {
	signature, err := c.fs.ReadFile(keyTest)
	if err != nil {
		return fmt.Errorf("verifying the secret %s: %w", secret, err)
	}

	if !known.Verify([]byte(citypes.KeyTest), signature) {
		return fmt.Errorf("%w: the secret %s holds a private key that does not belong to %s. Store the right private key in the secret or its public key in the file", ErrKeyPair, secret, place)
	}

	return nil
}

func ReadImageKeys(files fsadapter.FS, root, file string) (engineregistry.Keys, error) {
	text, err := files.ReadFileInside(root, file)
	if err != nil {
		return nil, err
	}

	known, err := engineregistry.ParsePublicKeys(text)

	switch {
	case errors.Is(err, engineregistry.ErrNoKey):
		return nil, fmt.Errorf("%s is empty", file)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", file, err)
	}

	readable := slices.DeleteFunc(known, func(key crypto.PublicKey) bool {
		_, isEd25519 := key.(ed25519.PublicKey)

		return !isEd25519
	})
	if len(readable) == 0 {
		return nil, fmt.Errorf("%s holds no Ed25519 key, and podman reads no other kind", file)
	}

	return readable, nil
}
