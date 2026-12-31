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

package fsadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

type FS interface {
	ReadFile(path string) ([]byte, error)
	ReadFileInside(directory, path string) ([]byte, error)
	WriteFile(path string, data []byte) error
	MkdirAll(path string) error
	Mode(path string) (mode os.FileMode, err error)
	Chmod(path string, mode os.FileMode) error
	Exists(path string) (bool, error)
	IsDir(path string) (bool, error)
	List(dir string) ([]string, error)
	Walk(dir string) ([]string, error)
	Remove(path string) error
	Digest(path string) (string, int64, error)
}

type OS struct{}

var _ FS = OS{}

func New() OS {
	return OS{}
}

func (OS) ReadFile(path string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	return data, nil
}

func (OS) ReadFileInside(directory, path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Clean(directory))
	if err != nil {
		return nil, fmt.Errorf("opening the directory %s: %w", directory, err)
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s inside of %s: %w", path, directory, err)
	}

	return data, nil
}

func (OS) WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("creating directory for %s: %w", path, err)
	}

	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	return nil
}

func (OS) MkdirAll(path string) error {
	if err := os.MkdirAll(path, 0o750); err != nil {
		return fmt.Errorf("creating %s: %w", path, err)
	}

	return nil
}

func (OS) Mode(path string) (os.FileMode, error) {
	info, err := os.Stat(filepath.Clean(path))
	if err != nil {
		return 0, fmt.Errorf("reading the mode of %s: %w", path, err)
	}

	return info.Mode().Perm(), nil
}

func (OS) Chmod(path string, mode os.FileMode) error {
	if err := os.Chmod(filepath.Clean(path), mode); err != nil {
		return fmt.Errorf("setting the mode of %s: %w", path, err)
	}

	return nil
}

func (OS) Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}

	if os.IsNotExist(err) {
		return false, nil
	}

	return false, fmt.Errorf("inspecting %s: %w", path, err)
}

func (OS) IsDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err == nil {
		return info.IsDir(), nil
	}

	if os.IsNotExist(err) {
		return false, nil
	}

	return false, fmt.Errorf("inspecting %s: %w", path, err)
}

func (OS) List(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}

		names = append(names, e.Name())
	}

	sort.Strings(names)

	return names, nil
}

func (OS) Walk(dir string) ([]string, error) {
	var names []string

	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}

			return err
		}

		if d.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}

		names = append(names, filepath.ToSlash(rel))

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking %s: %w", dir, err)
	}

	sort.Strings(names)

	return names, nil
}

func (OS) Remove(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("removing %s: %w", path, err)
	}

	return nil
}

func (OS) Digest(path string) (string, int64, error) {
	return Digest(path)
}

func Digest(path string) (string, int64, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "", 0, fmt.Errorf("digesting %s: %w", path, err)
	}

	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}
