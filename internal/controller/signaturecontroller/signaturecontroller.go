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
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
)

var (
	ErrSignature = errors.New("bad signature, only the first key in pkg/engineregistry/public-keys.pem of forge may sign")
	ErrDigests   = errors.New("digest mismatch")
)

type Verifier interface {
	Verify(digests string, paths []string) error
	VerifyRegistryKey(secret, signature string) error
	VerifyImageKey(secret, signature, publicKeys string) error
}

type Controller struct {
	fs   fsadapter.FS
	keys func() (engineregistry.Keys, error)
}

var _ Verifier = (*Controller)(nil)

func New(fs fsadapter.FS, keys func() (engineregistry.Keys, error)) *Controller {
	return &Controller{fs: fs, keys: keys}
}

func (c *Controller) Verify(digests string, paths []string) error {
	signed, err := c.fs.ReadFile(digests)
	if err != nil {
		return fmt.Errorf("verifying %s: %w", digests, err)
	}

	signature, err := c.fs.ReadFile(digests + ".sig")
	if err != nil {
		return fmt.Errorf("verifying %s: %w", digests, err)
	}

	known, err := c.keys()
	if err != nil {
		return fmt.Errorf("verifying %s: %w", digests, err)
	}

	if !known.SigningKey().Verify(signed, signature) {
		return fmt.Errorf("verifying %s: %w", digests, ErrSignature)
	}

	found, err := c.digestsOf(paths)
	if err != nil {
		return fmt.Errorf("verifying %s: %w", digests, err)
	}

	if different := differences(strings.SplitAfter(string(signed), "\n"), found); len(different) > 0 {
		return fmt.Errorf("verifying %s: %w: %s", digests, ErrDigests, strings.Join(different, ", "))
	}

	return nil
}

func (c *Controller) digestsOf(paths []string) ([]string, error) {
	var files []string

	for _, given := range paths {
		isDirectory, err := c.fs.IsDir(given)
		if err != nil {
			return nil, err
		}

		if !isDirectory {
			files = append(files, given)

			continue
		}

		below, err := c.fs.Walk(given)
		if err != nil {
			return nil, err
		}

		for _, file := range below {
			files = append(files, path.Join(given, file))
		}
	}

	slices.Sort(files)

	lines := make([]string, 0, len(files)+1)

	for _, file := range files {
		digest, _, err := c.fs.Digest(file)
		if err != nil {
			return nil, err
		}

		lines = append(lines, digest+"  "+file+"\n")
	}

	return append(lines, ""), nil
}

func differences(signed, found []string) []string {
	if slices.Equal(signed, found) {
		return nil
	}

	var files []string

	for _, line := range slices.Concat(signed, found) {
		if slices.Contains(signed, line) && slices.Contains(found, line) {
			continue
		}

		_, file, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if !slices.Contains(files, file) {
			files = append(files, file)
		}
	}

	if len(files) == 0 {
		return []string{"wrong order"}
	}

	return files
}
