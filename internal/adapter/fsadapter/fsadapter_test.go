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

package fsadapter_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/stretchr/testify/require"
)

func TestWriteCreatesTheParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deep", "nested", "f.txt")

	require.NoError(t, fsadapter.New().WriteFile(path, []byte("hi")))

	body, err := fsadapter.New().ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "hi", string(body))
}

func TestModeReturnsThePermissionBitsAndNoFileTypeBits(t *testing.T) {
	dir := t.TempDir()

	file := filepath.Join(dir, "talosconfig")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	require.NoError(t, os.Chmod(file, 0o600))

	mode, err := fsadapter.New().Mode(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), mode)

	sub := filepath.Join(dir, "recovery")
	require.NoError(t, os.Mkdir(sub, 0o700))
	require.NoError(t, os.Chmod(sub, 0o700))

	mode, err = fsadapter.New().Mode(sub)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), mode, "a directory answers 0700 without its directory bit")
}

func TestModeOfAMissingFileNamesIt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")

	_, err := fsadapter.New().Mode(missing)
	require.Error(t, err)
	require.Contains(t, err.Error(), missing)
}

func TestReadingAMissingFileNamesIt(t *testing.T) {
	_, err := fsadapter.New().ReadFile("/nope/f.txt")
	require.Error(t, err)
	require.Contains(t, err.Error(), "reading /nope/f.txt")
}

func TestExistsIsTrueFalseAndErrorInTheRightCases(t *testing.T) {
	fs := fsadapter.New()
	dir := t.TempDir()

	ok, err := fs.Exists(dir)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = fs.Exists(filepath.Join(dir, "missing"))
	require.NoError(t, err)
	require.False(t, ok)

	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))

	_, err = fs.Exists(filepath.Join(blocker, "child", "grandchild"))
	require.Error(t, err)
}

func TestListIsSortedAndEmptyForAMissingDirectory(t *testing.T) {
	fs := fsadapter.New()
	dir := t.TempDir()

	for _, name := range []string{"c", "a", "b"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}

	names, err := fs.List(dir)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, names)

	names, err = fs.List(filepath.Join(dir, "missing"))
	require.NoError(t, err)
	require.Empty(t, names)
}

func TestListReportsARealFailure(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	_, err := fsadapter.New().List(file)
	require.Error(t, err)
	require.Contains(t, err.Error(), "listing "+file)
}

func TestMkdirAllAndRemove(t *testing.T) {
	fs := fsadapter.New()
	dir := filepath.Join(t.TempDir(), "a", "b")

	require.NoError(t, fs.MkdirAll(dir))
	require.DirExists(t, dir)

	require.NoError(t, fs.Remove(dir))
	require.NoDirExists(t, dir)
}

func TestMkdirAllNamesWhatItCouldNotCreate(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	err := fsadapter.New().MkdirAll(filepath.Join(blocker, "child"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "creating ")
}

func TestWriteNamesWhatItCouldNotWrite(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))

	err := fsadapter.New().WriteFile(filepath.Join(blocker, "child", "f.txt"), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "creating directory for ")
}

func TestWalkReturnsRelativePathsRecursively(t *testing.T) {
	dir := t.TempDir()
	fs := fsadapter.New()
	require.NoError(t, fs.WriteFile(dir+"/a/b/one.json", []byte("{}")))
	require.NoError(t, fs.WriteFile(dir+"/a/two.json", []byte("{}")))

	names, err := fs.Walk(dir)
	require.NoError(t, err)
	require.Equal(t, []string{"a/b/one.json", "a/two.json"}, names)
}

func TestReadFileInsideNeverLeavesTheDirectory(t *testing.T) {
	parent := t.TempDir()
	directory := filepath.Join(parent, "workspace")
	fs := fsadapter.New()
	require.NoError(t, fs.WriteFile(filepath.Join(parent, "outside"), []byte("outside")))
	require.NoError(t, fs.WriteFile(filepath.Join(directory, "inside"), []byte("inside")))
	require.NoError(t, os.Symlink("inside", filepath.Join(directory, "link")))
	require.NoError(t, os.Symlink("../outside", filepath.Join(directory, "link-to-a-file-outside")))
	require.NoError(t, os.Symlink("..", filepath.Join(directory, "link-to-a-directory-outside")))

	for _, path := range []string{"inside", "./inside", "link"} {
		content, err := fs.ReadFileInside(directory, path)
		require.NoError(t, err, path)
		require.Equal(t, "inside", string(content))
	}

	for _, path := range []string{
		"../outside", filepath.Join(parent, "outside"), "link-to-a-file-outside", "link-to-a-directory-outside/outside", "nowhere",
	} {
		_, err := fs.ReadFileInside(directory, path)
		require.ErrorContains(t, err, "reading "+path+" inside of "+directory)
	}

	_, err := fs.ReadFileInside(filepath.Join(parent, "nowhere"), "inside")
	require.ErrorContains(t, err, "opening the directory")
}

func TestWalkOfAMissingDirectoryIsEmpty(t *testing.T) {
	names, err := fsadapter.New().Walk(t.TempDir() + "/absent")
	require.NoError(t, err)
	require.Empty(t, names)
}
