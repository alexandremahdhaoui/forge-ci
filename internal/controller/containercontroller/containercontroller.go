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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var (
	ErrVersion       = errors.New("the version is not a semver tag")
	ErrRevision      = errors.New("a release needs the revision it publishes")
	ErrDirty         = errors.New("a dirty revision was never proven and must not be released")
	ErrImage         = errors.New("spec.image is required and names where the image is published")
	ErrNoImages      = errors.New("no container artifact was built")
	ErrSeveralImages = errors.New("one tag names one image")
	ErrLocation      = errors.New("a container artifact must carry a local layout path")
	ErrPublicImage   = errors.New("a public version never changes, so nothing was pushed")
)

type Plan struct {
	Image  string
	Tags   []string
	Layout string
	Labels map[string]string
}

type Controller struct {
	registry containeradapter.Registry
	files    fsadapter.FS
}

func New(registry containeradapter.Registry, files fsadapter.FS) *Controller {
	return &Controller{registry: registry, files: files}
}

func (c *Controller) Declare(_ map[string]any) (citypes.DeclareOutput, error) {
	return citypes.DeclareOutput{Resources: []citypes.Resource{}}, nil
}

func (c *Controller) Plan(in citypes.ArtifactInput) (Plan, error) {
	if strings.TrimSpace(in.Revision) == "" {
		return Plan{}, ErrRevision
	}

	if strings.HasSuffix(in.Revision, citypes.DirtySuffix) {
		return Plan{}, fmt.Errorf("%w: %s", ErrDirty, in.Revision)
	}

	if !citypes.SemverTag.MatchString(in.Version) {
		return Plan{}, fmt.Errorf("%w: %q", ErrVersion, in.Version)
	}

	image, _ := in.Spec["image"].(string)

	image = strings.TrimSpace(image)
	if image == "" {
		return Plan{}, ErrImage
	}

	if withoutRegistry := image[strings.LastIndex(image, "/")+1:]; strings.ContainsAny(withoutRegistry, ":@") {
		return Plan{}, fmt.Errorf("%w: %q already carries a tag or a digest, and the tag is the version",
			ErrImage, image)
	}

	layout, err := layoutOf(in.Artifacts)
	if err != nil {
		return Plan{}, err
	}

	return Plan{
		Image:  image,
		Tags:   tagsFor(image, in.TagPrefix, in.Version, in.Spec),
		Layout: layout,
		Labels: labelsFor(in),
	}, nil
}

func tagsFor(image, prefix, version string, spec map[string]any) []string {
	tag := version
	if prefix != "" {
		tag = prefix + "-" + version
	}

	out := []string{image + ":" + tag}

	moving, _ := spec["movingTags"].([]any)

	for _, entry := range moving {
		name, _ := entry.(string)
		name = strings.TrimSpace(name)

		if reference := image + ":" + name; name != "" && !slices.Contains(out, reference) {
			out = append(out, reference)
		}
	}

	return out
}

func labelsFor(in citypes.ArtifactInput) map[string]string {
	out := map[string]string{
		"org.opencontainers.image.version":  in.Version,
		"org.opencontainers.image.revision": in.Revision,
	}

	declared, _ := in.Spec["labels"].(map[string]any)
	for name, value := range declared {
		if text, ok := value.(string); ok {
			out[name] = text
		}
	}

	return out
}

func layoutOf(artifacts []forge.Artifact) (string, error) {
	var layouts []string

	for _, artifact := range artifacts {
		if artifact.Type != forge.TypeContainer {
			continue
		}

		path, isLocal := strings.CutPrefix(artifact.Location, "file://")
		if !isLocal {
			return "", fmt.Errorf("%w: %q carries %q", ErrLocation, artifact.Name, artifact.Location)
		}

		if path != "" && !slices.Contains(layouts, path) {
			layouts = append(layouts, path)
		}
	}

	switch len(layouts) {
	case 0:
		return "", ErrNoImages
	case 1:
		return layouts[0], nil
	default:
		return "", fmt.Errorf("%w, and the build has %d: %s", ErrSeveralImages, len(layouts), strings.Join(layouts, ", "))
	}
}
