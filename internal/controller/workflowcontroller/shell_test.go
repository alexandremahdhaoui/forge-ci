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

package workflowcontroller_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const homeOfTheBuild = "/tmp/home-of-the-build"

func scriptWithItsHomeAt(home, script string) (string, error) {
	if strings.Contains(strings.ReplaceAll(script, homeOfTheBuild, ""), "/tmp/") {
		return "", fmt.Errorf("the script names a real directory below /tmp: %s", script)
	}

	return strings.ReplaceAll(script, homeOfTheBuild, home), nil
}

func shell(home, directory, script string, variables ...string) (string, error) {
	script, err := scriptWithItsHomeAt(home, script)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(home, 0o750); err != nil {
		return "", err
	}

	command := exec.Command("sh", "-e", "-c", script)
	command.Dir = directory
	command.Env = append(append(os.Environ(),
		"HOME="+home,
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"),
		"GIT_CONFIG_COUNT=0",
	), variables...)

	output, err := command.CombinedOutput()

	return string(output), err
}

func TestAScriptThatNamesARealDirectoryBelowTmpNeverStarts(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()

	_, err := shell(t.TempDir(), directory, "touch started; ls /tmp/another-directory")
	require.ErrorContains(t, err, "the script names a real directory below /tmp")
	require.NoFileExists(t, filepath.Join(directory, "started"))
}

func TestAScriptSeesATemporaryDirectoryInPlaceOfTheHomeOfTheBuild(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	output, err := shell(home, t.TempDir(), "echo "+homeOfTheBuild+"/.cache $HOME")
	require.NoError(t, err, output)
	require.Equal(t, home+"/.cache "+home+"\n", output)
}
