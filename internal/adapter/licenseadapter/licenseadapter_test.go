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

package licenseadapter_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/licenseadapter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ownLicense(t *testing.T) string {
	t.Helper()

	text, err := os.ReadFile("../../../LICENSE")
	require.NoError(t, err)

	return string(text)
}

func repository(t *testing.T, directory string, license string) string {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Join(directory, ".git"), 0o750))

	if license != "" {
		require.NoError(t, os.WriteFile(filepath.Join(directory, "LICENSE"), []byte(license), 0o600))
	}

	return directory
}

func TestTheCopyrightLineComesFromTheLicenseOfTheRepository(t *testing.T) {
	t.Parallel()

	text := strings.Replace(ownLicense(t), "Copyright 2026 Alexandre Mahdhaoui", "Copyright 2019-2024 Another Holder", 1)

	copyright, err := licenseadapter.New(func(format string, args ...any) {
		t.Errorf("no line belongs into the log: "+format, args...)
	}).Copyright(repository(t, t.TempDir(), text))
	require.NoError(t, err)
	assert.Equal(t, "Copyright 2019-2024 Another Holder", copyright)
}

func TestALicenseThatNobodyCanReadIsNoMissingLicense(t *testing.T) {
	t.Parallel()

	correct := filepath.Join(repository(t, t.TempDir(), ownLicense(t)), "LICENSE")

	for name, place := range map[string]func(path string) error{
		"a directory":              func(path string) error { return os.Mkdir(path, 0o750) },
		"a link to a correct text": func(path string) error { return os.Symlink(correct, path) },
		"a link to nothing":        func(path string) error { return os.Symlink("nothing", path) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			directory := repository(t, t.TempDir(), "")
			file := filepath.Join(directory, "LICENSE")
			require.NoError(t, place(file))

			_, err := licenseadapter.New(func(format string, args ...any) {
				t.Errorf("no line belongs into the log: "+format, args...)
			}).Copyright(directory)
			require.EqualError(t, err, "reading "+file+": the license is not a regular file, so nobody can use it")
		})
	}
}

func TestARepositoryWithoutAUsableLicenseGetsNoCopyrightLineAndOneLineInTheLog(t *testing.T) {
	t.Parallel()

	outer := repository(t, t.TempDir(), ownLicense(t))
	noRepository := filepath.Join(outer, "a")
	require.NoError(t, os.MkdirAll(noRepository, 0o750))

	for name, c := range map[string]struct{ directory, reason string }{
		"without a license": {repository(t, t.TempDir(), ""), "LICENSE is missing"},
		"with a license that names nobody": {
			repository(t, t.TempDir(), strings.Replace(ownLicense(t), "2026 Alexandre Mahdhaoui", "[yyyy] [name of copyright owner]", 1)),
			"names no copyright holder",
		},
		"with another license":                    {repository(t, t.TempDir(), "MIT License\n\nCopyright 2020 Someone\n"), "is not the text of the Apache License 2.0"},
		"below the repository of another license": {noRepository, "is not the top directory of a repository"},
		"that does not exist":                     {filepath.Join(outer, "b"), "is not the top directory of a repository"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var lines []string

			copyright, err := licenseadapter.New(func(format string, args ...any) {
				lines = append(lines, fmt.Sprintf(format, args...))
			}).Copyright(c.directory)
			require.NoError(t, err)
			assert.Empty(t, copyright)
			require.Len(t, lines, 1)
			assert.Contains(t, lines[0], c.directory)
			assert.Contains(t, lines[0], c.reason)
			assert.Contains(t, lines[0], "so the generated files get no license header")
		})
	}
}
