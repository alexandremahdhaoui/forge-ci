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

package licenseadapter

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alexandremahdhaoui/forge/pkg/licenseheader"
)

type Licenses interface {
	Copyright(repository string) (string, error)
}

type Reader struct {
	log func(format string, args ...any)
}

func New(log func(format string, args ...any)) Reader {
	return Reader{log: log}
}

func refuseAFileThatNobodyCanRead(path string) error {
	info, err := os.Lstat(path)

	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return errors.New("the license is not a regular file, so nobody can use it")
	}

	_, err = os.ReadFile(filepath.Clean(path))

	return err
}

func (r Reader) Copyright(repository string) (string, error) {
	directory, err := filepath.Abs(repository)
	if err != nil {
		return "", fmt.Errorf("finding the directory %s: %w", repository, err)
	}

	top, err := licenseheader.RepositoryAbove(directory)
	if err != nil {
		return "", fmt.Errorf("finding the repository of %s: %w", directory, err)
	}

	if top != directory {
		r.log("%s is not the top directory of a repository, so the generated files get no license header", directory)

		return "", nil
	}

	file := filepath.Join(directory, "LICENSE")
	if err := refuseAFileThatNobodyCanRead(file); err != nil {
		return "", fmt.Errorf("reading %s: %w", file, err)
	}

	license, err := licenseheader.LicenseAbove(directory)
	if err != nil {
		return "", fmt.Errorf("reading the license of %s: %w", directory, err)
	}

	if license.Copyright == "" {
		r.log("%s", cmp.Or(license.Note, license.Path+
			" is not the text of the Apache License 2.0, so the generated files get no license header"))
	}

	return license.Copyright, nil
}
