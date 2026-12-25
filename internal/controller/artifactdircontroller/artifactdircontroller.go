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

package artifactdircontroller

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

const (
	ArtifactScheme = "forge-ci-artifact://"
	ArtifactDir    = citypes.ArtifactDir
)

var (
	ErrArtifactPath = errors.New("an artifact to put must be a path under the root")
	ErrArtifactURL  = errors.New("an artifact to get must carry a location a put answered")
	ErrArtifactSum  = errors.New("an artifact came back with different bytes")
)

type Controller struct {
	fs fsadapter.FS
}

func New(fs fsadapter.FS) (*Controller, error) {
	if fs == nil {
		return nil, errors.New(
			"building the artifact directory controller: it was handed no file system, " +
				"and every artifact is copied through one")
	}

	return &Controller{fs: fs}, nil
}

func (c *Controller) Put(in citypes.ArtifactPutInput) (citypes.ArtifactPutOutput, error) {
	if strings.TrimSpace(in.Revision) == "" {
		return citypes.ArtifactPutOutput{}, errors.New("putting artifacts: no revision given")
	}

	fs := c.fs

	out := citypes.ArtifactPutOutput{Artifacts: make([]forge.Artifact, 0, len(in.Artifacts))}

	for _, artifact := range in.Artifacts {
		rel, local := localPath(in.Root, artifact.Location)
		if !local {
			out.Artifacts = append(out.Artifacts, artifact)

			continue
		}

		src := filepath.Join(in.Root, rel)
		dst := filepath.Join(in.Root, ArtifactDir, in.Revision, rel)

		dir, err := fs.IsDir(src)
		if err != nil {
			return citypes.ArtifactPutOutput{}, fmt.Errorf("putting %s: %w", rel, err)
		}

		if dir && !treeTravels(artifact) {
			out.Artifacts = append(out.Artifacts, artifact)

			continue
		}

		if dir {
			err = copyTree(fs, src, dst)
		} else {
			err = copyFile(fs, src, dst)
		}

		if err != nil {
			return citypes.ArtifactPutOutput{}, fmt.Errorf("putting %s: %w", rel, err)
		}

		artifact.Location = ArtifactScheme + in.Revision + "/" + filepath.ToSlash(rel)
		out.Artifacts = append(out.Artifacts, artifact)
	}

	return out, nil
}

func (c *Controller) Get(in citypes.ArtifactGetInput) (citypes.ArtifactGetOutput, error) {
	fs := c.fs
	out := citypes.ArtifactGetOutput{Artifacts: make([]forge.Artifact, 0, len(in.Artifacts))}

	for _, artifact := range in.Artifacts {
		rest, ok := strings.CutPrefix(artifact.Location, ArtifactScheme)
		if !ok {
			if !in.InPlace || isRemote(artifact.Location) {
				out.Artifacts = append(out.Artifacts, artifact)
			}

			continue
		}

		rel, ok := strings.CutPrefix(rest, in.Revision+"/")
		if !ok || rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return citypes.ArtifactGetOutput{}, fmt.Errorf("%w: %s is not a file of the revision %s", ErrArtifactURL, artifact.Location, in.Revision)
		}

		src := filepath.Join(in.Root, ArtifactDir, in.Revision, filepath.FromSlash(rel))
		dst := filepath.Join(in.Root, filepath.FromSlash(rel))

		here, err := fs.Exists(src)
		if err != nil {
			return citypes.ArtifactGetOutput{}, fmt.Errorf("getting %s: %w", rel, err)
		}

		if !here {
			continue
		}

		dir, err := fs.IsDir(src)
		if err != nil {
			return citypes.ArtifactGetOutput{}, fmt.Errorf("getting %s: %w", rel, err)
		}

		if in.InPlace {
			artifact.Location = path.Join(ArtifactDir, in.Revision, rel)
			if dir {
				artifact.Location = "file://" + src
			}

			out.Artifacts = append(out.Artifacts, artifact)

			continue
		}

		if dir {
			files, err := fs.Walk(src)
			if err != nil {
				return citypes.ArtifactGetOutput{}, fmt.Errorf("getting %s: %w", rel, err)
			}

			for _, f := range files {
				if err := restoreFile(fs, filepath.Join(src, filepath.FromSlash(f)), filepath.Join(dst, filepath.FromSlash(f))); err != nil {
					return citypes.ArtifactGetOutput{}, fmt.Errorf("getting %s: %w", rel+"/"+f, err)
				}
			}

			artifact.Location = "file://" + dst
			out.Artifacts = append(out.Artifacts, artifact)

			continue
		}

		if err := restoreFile(fs, src, dst); err != nil {
			return citypes.ArtifactGetOutput{}, fmt.Errorf("getting %s: %w", rel, err)
		}

		artifact.Location = filepath.ToSlash(rel)
		out.Artifacts = append(out.Artifacts, artifact)
	}

	return out, nil
}

func isRemote(location string) bool {
	return strings.Contains(location, ":") && !strings.HasPrefix(location, "file://")
}

func treeTravels(artifact forge.Artifact) bool {
	return artifact.Type == forge.TypeContainer
}

func restoreFile(fs fsadapter.FS, src, dst string) error {
	if err := copyFile(fs, src, dst); err != nil {
		return err
	}

	want, _, err := fs.Digest(src)
	if err != nil {
		return err
	}

	got, _, err := fs.Digest(dst)
	if err != nil {
		return err
	}

	if want != got {
		return ErrArtifactSum
	}

	return nil
}

func copyTree(fs fsadapter.FS, src, dst string) error {
	files, err := fs.Walk(src)
	if err != nil {
		return err
	}

	for _, f := range files {
		if err := copyFile(fs, filepath.Join(src, filepath.FromSlash(f)), filepath.Join(dst, filepath.FromSlash(f))); err != nil {
			return err
		}
	}

	return nil
}

func localPath(root, location string) (string, bool) {
	if trimmed, ok := strings.CutPrefix(location, "file://"); ok {
		location = trimmed
	} else if location == "" || strings.Contains(location, ":") {
		return "", false
	}

	if filepath.IsAbs(location) {
		rel, err := filepath.Rel(root, location)
		if err != nil || strings.HasPrefix(rel, "..") {
			return "", false
		}

		return rel, true
	}

	clean := filepath.Clean(location)
	if strings.HasPrefix(clean, "..") {
		return "", false
	}

	return clean, true
}

func copyFile(fs fsadapter.FS, src, dst string) error {
	data, err := fs.ReadFile(src)
	if err != nil {
		return err
	}

	if err := fs.MkdirAll(filepath.Dir(dst)); err != nil {
		return err
	}

	if err := fs.WriteFile(dst, data); err != nil {
		return err
	}

	mode, err := fs.Mode(src)
	if err != nil {
		return err
	}

	return fs.Chmod(dst, mode)
}
