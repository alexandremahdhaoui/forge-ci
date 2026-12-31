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

package containeradapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

var (
	ErrEmptyLayout = errors.New("the image layout holds no manifest")
	ErrNoImage     = errors.New("an entry of the image list is no image, and nothing would sign its content")
	ErrChanged     = errors.New("somebody changed the image after the build")
	ErrForm        = errors.New("forge-ci never writes an image like this")
)

var (
	listForm     = regexp.MustCompile("^(?:" + citypes.ImageListForm + ")$")
	platformForm = regexp.MustCompile("^(?:" + citypes.ImagePlatformForm + ")$")
	anyKey       = regexp.MustCompile(citypes.ImageKey)
	knownKey     = regexp.MustCompile("^(?:" + citypes.ImageKeys + ")$")
)

type Registry interface {
	Label(path string, labels map[string]string) error
	Parts(path string) ([]Part, error)
	Push(ctx context.Context, path string, target Target) error
	Held(ctx context.Context, tag string) (string, error)
}

type Part struct {
	Digest  string
	Content []byte
}

type Target struct {
	Repository string
	Tags       []string
	Signatures []Signature
}

type Signature struct {
	Digest    string
	Statement []byte
	Signature []byte
}

type Remote struct {
	Token citypes.Secret
}

var _ Registry = (*Remote)(nil)

func (r *Remote) options(ctx context.Context) []remote.Option {
	login := authn.Anonymous
	if r.Token != "" {
		login = authn.FromConfig(authn.AuthConfig{Username: "token", Password: string(r.Token)})
	}

	return []remote.Option{
		remote.WithContext(ctx),
		remote.WithAuth(login),
	}
}

func (r *Remote) Label(path string, labels map[string]string) error {
	index, manifest, err := read(path)
	if err != nil {
		return err
	}

	labelled, err := label(index, manifest, labels)
	if err != nil {
		return fmt.Errorf("labelling the image at %s: %w", path, err)
	}

	if _, err := layout.Write(path, labelled); err != nil {
		return fmt.Errorf("writing the labelled image to %s: %w", path, err)
	}

	return nil
}

func (r *Remote) Parts(path string) ([]Part, error) {
	index, manifest, err := read(path)
	if err != nil {
		return nil, err
	}

	list, err := partOf(index, listForm)
	if err != nil {
		return nil, fmt.Errorf("reading the image list of %s: %w", path, err)
	}

	parts := []Part{list}

	for _, platform := range manifest.Manifests {
		digest := platform.Digest.String()
		if slices.ContainsFunc(parts, func(part Part) bool { return part.Digest == digest }) {
			continue
		}

		image, err := index.Image(platform.Digest)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", digest, err)
		}

		part, err := partOf(image, platformForm)
		if err != nil {
			return nil, fmt.Errorf("reading the platform %s of %s: %w", digest, path, err)
		}

		parts = append(parts, part)
	}

	return parts, nil
}

func partOf(source interface{ RawManifest() ([]byte, error) }, form *regexp.Regexp) (Part, error) {
	content, err := source.RawManifest()
	if err != nil {
		return Part{}, err
	}

	for _, key := range anyKey.FindAllString(string(content), -1) {
		if !knownKey.MatchString(key) {
			return Part{}, fmt.Errorf("%w: unknown key %s", ErrForm, strings.Trim(key, `":`))
		}
	}

	if !form.Match(content) {
		return Part{}, fmt.Errorf("%w: a value or the order of the keys is different", ErrForm)
	}

	digest, _, err := v1.SHA256(bytes.NewReader(content))
	if err != nil {
		return Part{}, err
	}

	return Part{Digest: digest.String(), Content: content}, nil
}

func (r *Remote) Push(ctx context.Context, path string, target Target) error {
	if _, err := r.Parts(path); err != nil {
		return err
	}

	index, _, err := read(path)
	if err != nil {
		return err
	}

	repository, err := name.NewRepository(target.Repository)
	if err != nil {
		return fmt.Errorf("reading the repository %q: %w", target.Repository, err)
	}

	tags := make([]name.Tag, 0, len(target.Tags))

	for _, tag := range target.Tags {
		parsed, err := name.NewTag(tag)
		if err != nil {
			return fmt.Errorf("reading the tag %q: %w", tag, err)
		}

		tags = append(tags, parsed)
	}

	digest, err := index.Digest()
	if err != nil {
		return fmt.Errorf("computing the digest of %s: %w", path, err)
	}

	if err := remote.WriteIndex(repository.Digest(digest.String()), index, r.options(ctx)...); err != nil {
		return fmt.Errorf("pushing the image %s: %w", digest, err)
	}

	for _, signature := range target.Signatures {
		image, err := signature.image()
		if err != nil {
			return fmt.Errorf("building the signature of %s: %w", signature.Digest, err)
		}

		if err := remote.Write(repository.Tag(FileName(signature.Digest)+".sig"), image, r.options(ctx)...); err != nil {
			return fmt.Errorf("pushing the signature of %s: %w", signature.Digest, err)
		}
	}

	for _, tag := range tags {
		if err := remote.Tag(tag, index, r.options(ctx)...); err != nil {
			return fmt.Errorf("pushing the tag %s: %w", tag, err)
		}
	}

	return nil
}

func FileName(digest string) string { return strings.Replace(digest, ":", "-", 1) }

func (s Signature) image() (v1.Image, error) {
	image := mutate.ConfigMediaType(mutate.MediaType(empty.Image, types.OCIManifestSchema1), types.OCIConfigJSON)

	return mutate.Append(image, mutate.Addendum{
		Layer:       static.NewLayer(s.Statement, "application/vnd.dev.cosign.simplesigning.v1+json"),
		Annotations: map[string]string{"dev.cosignproject.cosign/signature": base64.StdEncoding.EncodeToString(s.Signature)},
	})
}

func (r *Remote) Digest(ctx context.Context, tag string) (string, error) {
	parsed, err := name.NewTag(tag)
	if err != nil {
		return "", fmt.Errorf("reading the tag %q: %w", tag, err)
	}

	descriptor, err := remote.Get(parsed, r.options(ctx)...)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", tag, err)
	}

	return descriptor.Digest.String(), nil
}

func (r *Remote) Held(ctx context.Context, tag string) (string, error) {
	digest, err := r.Digest(ctx, tag)

	var answer *transport.Error
	if !errors.As(err, &answer) {
		return digest, err
	}

	if answer.StatusCode == http.StatusNotFound {
		return "", nil
	}

	return "", fmt.Errorf("the registry answered with the status %d, and only the status 404 says that the tag is free: %w", answer.StatusCode, err)
}

func read(path string) (v1.ImageIndex, *v1.IndexManifest, error) {
	index, err := layout.ImageIndexFromPath(path)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the image layout at %s: %w", path, err)
	}

	manifest, err := index.IndexManifest()
	if err != nil {
		return nil, nil, fmt.Errorf("reading the index at %s: %w", path, err)
	}

	if len(manifest.Manifests) == 0 {
		return nil, nil, fmt.Errorf("%w: %s", ErrEmptyLayout, path)
	}

	if manifest.Subject != nil {
		return nil, nil, fmt.Errorf("%w: the image list at %s has the key subject", ErrForm, path)
	}

	for _, platform := range manifest.Manifests {
		if err := lintPlatform(index, platform); err != nil {
			return nil, nil, fmt.Errorf("reading the image layout at %s: %w", path, err)
		}
	}

	return index, manifest, nil
}

func lintPlatform(index v1.ImageIndex, platform v1.Descriptor) error {
	if !platform.MediaType.IsImage() {
		return fmt.Errorf("%w: %s has the type %q", ErrNoImage, platform.Digest, platform.MediaType)
	}

	image, err := index.Image(platform.Digest)
	if err != nil {
		return fmt.Errorf("reading %s: %w", platform.Digest, err)
	}

	content, err := image.Digest()
	if err != nil {
		return fmt.Errorf("computing the digest of %s: %w", platform.Digest, err)
	}

	if content != platform.Digest {
		return fmt.Errorf("%w: the file %s has the digest %s", ErrChanged, platform.Digest, content)
	}

	manifest, err := image.Manifest()
	if err != nil {
		return fmt.Errorf("reading the manifest %s: %w", platform.Digest, err)
	}

	if manifest.Subject != nil {
		return fmt.Errorf("%w: the platform %s has the key subject", ErrForm, platform.Digest)
	}

	return nil
}

type plainImage struct{ v1.Image }

func (p plainImage) Manifest() (*v1.Manifest, error) {
	manifest, err := p.Image.Manifest()
	if err != nil {
		return nil, err
	}

	mediaType, err := p.MediaType()
	if err != nil {
		return nil, err
	}

	layers := make([]v1.Descriptor, 0, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		layers = append(layers, plainDescriptor(layer))
	}

	return &v1.Manifest{SchemaVersion: 2, MediaType: mediaType, Config: plainDescriptor(manifest.Config), Layers: layers}, nil
}

func plainDescriptor(descriptor v1.Descriptor) v1.Descriptor {
	return v1.Descriptor{MediaType: descriptor.MediaType, Size: descriptor.Size, Digest: descriptor.Digest}
}

func plainPlatform(platform *v1.Platform) *v1.Platform {
	if platform == nil {
		return nil
	}

	return &v1.Platform{Architecture: platform.Architecture, OS: platform.OS, Variant: platform.Variant}
}

func label(index v1.ImageIndex, manifest *v1.IndexManifest, labels map[string]string) (v1.ImageIndex, error) {
	out := mutate.IndexMediaType(v1.ImageIndex(empty.Index), types.OCIImageIndex)

	for _, descriptor := range manifest.Manifests {
		image, err := index.Image(descriptor.Digest)
		if err != nil {
			return nil, fmt.Errorf("reading %s from the index: %w", descriptor.Digest, err)
		}

		config, err := image.ConfigFile()
		if err != nil {
			return nil, fmt.Errorf("reading the config of %s: %w", descriptor.Digest, err)
		}

		config = config.DeepCopy()
		if config.Config.Labels == nil {
			config.Config.Labels = map[string]string{}
		}

		maps.Copy(config.Config.Labels, labels)

		labelled, err := mutate.ConfigFile(plainImage{image}, config)
		if err != nil {
			return nil, fmt.Errorf("labelling %s: %w", descriptor.Digest, err)
		}

		out = mutate.AppendManifests(out, mutate.IndexAddendum{
			Add:        labelled,
			Descriptor: v1.Descriptor{Platform: plainPlatform(descriptor.Platform)},
		})
	}

	return out, nil
}
