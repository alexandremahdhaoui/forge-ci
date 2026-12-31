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
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

var ErrEmptyLayout = errors.New("the image layout holds no manifest")

type Registry interface {
	Push(ctx context.Context, path string, refs []string, labels map[string]string) error
	Held(ctx context.Context, tag string) (string, error)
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

func labelledIndex(path string, labels map[string]string) (v1.ImageIndex, error) {
	idx, err := layout.ImageIndexFromPath(path)
	if err != nil {
		return nil, fmt.Errorf("reading the image layout at %s: %w", path, err)
	}

	manifest, err := idx.IndexManifest()
	if err != nil {
		return nil, fmt.Errorf("reading the index at %s: %w", path, err)
	}

	if len(manifest.Manifests) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrEmptyLayout, path)
	}

	return label(idx, labels)
}

func DigestOf(path string, labels map[string]string) (string, error) {
	labelled, err := labelledIndex(path, labels)
	if err != nil {
		return "", err
	}

	digest, err := labelled.Digest()
	if err != nil {
		return "", fmt.Errorf("reading the digest of %s: %w", path, err)
	}

	return digest.String(), nil
}

func (r *Remote) Push(ctx context.Context, path string, refs []string, labels map[string]string) error {
	labelled, err := labelledIndex(path, labels)
	if err != nil {
		return err
	}

	for _, ref := range refs {
		parsed, err := name.ParseReference(ref)
		if err != nil {
			return fmt.Errorf("reading the reference %q: %w", ref, err)
		}

		if err := remote.WriteIndex(parsed, labelled, r.options(ctx)...); err != nil {
			return fmt.Errorf("pushing %s: %w", ref, err)
		}
	}

	return nil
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

func label(idx v1.ImageIndex, labels map[string]string) (v1.ImageIndex, error) {
	if len(labels) == 0 {
		return idx, nil
	}

	manifest, err := idx.IndexManifest()
	if err != nil {
		return nil, fmt.Errorf("reading the index: %w", err)
	}

	out := mutate.IndexMediaType(v1.ImageIndex(empty.Index), manifest.MediaType)

	for _, descriptor := range manifest.Manifests {
		img, err := idx.Image(descriptor.Digest)
		if err != nil {
			return nil, fmt.Errorf("reading %s from the index: %w", descriptor.Digest, err)
		}

		cf, err := img.ConfigFile()
		if err != nil {
			return nil, fmt.Errorf("reading the config of %s: %w", descriptor.Digest, err)
		}

		cf = cf.DeepCopy()
		if cf.Config.Labels == nil {
			cf.Config.Labels = map[string]string{}
		}

		for k, v := range labels {
			cf.Config.Labels[k] = v
		}

		relabelled, err := mutate.ConfigFile(img, cf)
		if err != nil {
			return nil, fmt.Errorf("labelling %s: %w", descriptor.Digest, err)
		}

		out = mutate.AppendManifests(out, mutate.IndexAddendum{
			Add:        relabelled,
			Descriptor: v1.Descriptor{Platform: descriptor.Platform},
		})
	}

	return out, nil
}
