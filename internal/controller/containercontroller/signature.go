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

package containercontroller

import (
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
)

const signatureSuffix = ".sig"

var (
	ErrNoPublicKeys = errors.New("spec.publicKeys is missing. An image always needs a signature, and spec.publicKeys names the file with the public key that checks it. " +
		"The command openssl genpkey -algorithm ed25519 creates a private key, and openssl pkey -pubout prints its public key. " +
		"Store the private key as a secret, write the name of the secret to signature.imageSigningKeySecret of the workflow, and commit the public key as a file of the workspace")
	ErrSignature = errors.New("bad signature")
)

type publicKeys struct {
	file string
	keys engineregistry.Keys
}

func (c *Controller) publicKeys(root string, spec map[string]any) (publicKeys, error) {
	file, _ := spec["publicKeys"].(string)
	if file == "" {
		return publicKeys{}, ErrNoPublicKeys
	}

	text, err := c.files.ReadFileInside(root, file)
	if err != nil {
		return publicKeys{}, fmt.Errorf("spec.publicKeys: %w", err)
	}

	known, err := engineregistry.ParsePublicKeys(text)

	switch {
	case errors.Is(err, engineregistry.ErrNoKey):
		return publicKeys{}, fmt.Errorf("spec.publicKeys: %s is empty", file)
	case err != nil:
		return publicKeys{}, fmt.Errorf("spec.publicKeys: %s: %w", file, err)
	}

	readable := slices.DeleteFunc(known, func(key crypto.PublicKey) bool {
		_, isEd25519 := key.(ed25519.PublicKey)

		return !isEd25519
	})
	if len(readable) == 0 {
		return publicKeys{}, fmt.Errorf("spec.publicKeys: %s holds no Ed25519 key, and podman reads no other kind", file)
	}

	return publicKeys{file: file, keys: readable}, nil
}

func (c *Controller) signatureFiles(root string) ([]string, error) {
	files, err := c.files.Walk(filepath.Join(root, citypes.ImageDir))
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(files, func(file string) bool { return path.Ext(file) != signatureSuffix }), nil
}

func (c *Controller) signatures(root, repository string, parts []containeradapter.Part, unused []string, known publicKeys) ([]containeradapter.Signature, error) {
	signatures := make([]containeradapter.Signature, 0, len(parts))

	for _, part := range parts {
		digest := part.Digest
		file := containeradapter.FileName(digest) + signatureSuffix

		at := slices.Index(unused, file)
		if at < 0 {
			return nil, nil
		}

		unused = slices.Delete(unused, at, at+1)

		signature, err := c.files.ReadFile(filepath.Join(root, citypes.ImageDir, file))
		if err != nil {
			return nil, err
		}

		statement := fmt.Appendf(nil, citypes.ImageStatement, repository, digest)
		if !known.keys.Verify(statement, signature) {
			return nil, fmt.Errorf("%w: %s fits no Ed25519 key of %s for the repository %s", ErrSignature, file, known.file, repository)
		}

		signatures = append(signatures, containeradapter.Signature{Digest: digest, Statement: statement, Signature: signature})
	}

	if len(unused) > 0 {
		return nil, fmt.Errorf("%w: %s belongs to no part of this image, so the list in %s did not name exactly this image", ErrSignature, unused[0], citypes.ImageListFile)
	}

	return signatures, nil
}
