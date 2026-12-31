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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

var errPublicRelease = errors.New("a public version never changes, and these files differ from the files of the release")

func NewHandlers() Handlers {
	ctrl := artifactcontroller.New()

	return Handlers{
		Declare: func(_ context.Context, in DeclareInput) (*DeclareOutput, error) {
			out, err := ctrl.Declare(in.Spec)
			if err != nil {
				return nil, err
			}

			return &DeclareOutput{Resources: fromResources(out.Resources), SecretNames: []string{tokenEnv(in.Spec)}}, nil
		},
		Publish: func(ctx context.Context, in ArtifactInput) (*ArtifactOutput, error) {
			artifacts, err := toArtifacts(in.Artifacts)
			if err != nil {
				return nil, err
			}

			out, err := publish(ctx, ctrl, gitadapter.New(execadapter.New()), apiFor(in.Spec), citypes.ArtifactInput{
				Revision:  in.Revision,
				Version:   in.Version,
				TagPrefix: in.TagPrefix,
				Repos:     in.Repos,
				Artifacts: artifacts,
				Spec:      in.Spec,
			})
			if err != nil {
				return nil, err
			}

			return &ArtifactOutput{
				Published: out.Published,
				Url:       out.URL,
				Reason:    out.Reason,
				Tagged:    out.Tagged,
				Index:     out.Index,
				Unsigned:  out.Unsigned,
			}, nil
		},
	}
}

func toArtifacts(in []ForgeArtifact) ([]forge.Artifact, error) {
	out := make([]forge.Artifact, 0, len(in))

	for _, a := range in {
		raw, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}

		var artifact forge.Artifact

		if err := json.Unmarshal(raw, &artifact); err != nil {
			return nil, err
		}

		out = append(out, artifact)
	}

	return out, nil
}

func fromResources(in []citypes.Resource) []Resource {
	out := make([]Resource, 0, len(in))

	for _, r := range in {
		out = append(out, Resource{
			Kind: r.Kind, Name: r.Name, BootstrapOnly: r.BootstrapOnly, Spec: r.Spec,
		})
	}

	return out
}

func tokenEnv(spec map[string]any) string {
	name, _ := spec["tokenEnv"].(string)
	if name == "" {
		name = "GITHUB_TOKEN"
	}

	return name
}

func apiFor(spec map[string]any) githubadapter.API {
	base, _ := spec["apiBaseURL"].(string)

	return githubadapter.New(nil, base, citypes.SecretFromEnv(tokenEnv(spec)))
}

func publish(
	ctx context.Context,
	ctrl *artifactcontroller.Controller,
	git gitadapter.Git,
	api githubadapter.API,
	in citypes.ArtifactInput,
) (citypes.ArtifactOutput, error) {
	plan, err := ctrl.Plan(in)
	if err != nil {
		return citypes.ArtifactOutput{Reason: err.Error()}, err
	}

	root, _ := in.Spec["root"].(string)
	if root == "" {
		root = "."
	}

	home, _ := in.Spec["repo"].(string)
	if home == "" {
		return citypes.ArtifactOutput{Reason: "spec.repo names no repo to create the release in"},
			fmt.Errorf("releasing %s: spec.repo is required", plan.Version)
	}

	out := citypes.ArtifactOutput{Tagged: []string{}}

	var engines registry

	if isToolchain(home) {
		engines, err = registryOf(root, plan.TagName, in.Repos)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}
	}

	assemble := func() ([]draftcontroller.File, func(createdAt string) ([]byte, error), error) {
		uploads, err := expandAssets(root, plan.Uploads, in.Spec)
		if err != nil {
			return nil, nil, err
		}

		if isToolchain(home) && len(uploads) == 0 {
			return nil, nil, fmt.Errorf("%s would list no program, because no substage gave a program to this engine", engineregistry.IndexFile)
		}

		assets, digests, err := measure(root, uploads)

		return assets, func(createdAt string) ([]byte, error) {
			return artifactcontroller.BuildIndex(in.Revision, createdAt,
				registrytypes.Release{Repo: github + home, Tag: plan.TagName}, digests, engines.engines)
		}, err
	}

	if isToolchain(home) && !engines.hasSignature() {
		_, build, err := assemble()
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		return engines.waitForSignature(out, build)
	}

	pending := []artifactcontroller.Tag{}

	for _, tag := range plan.Tags {
		dir := root + "/" + tag.Repo

		hasRemote, err := git.HasRemote(ctx, dir)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", tag.Repo, err)
		}

		if hasRemote {
			at, found, err := git.RemoteTagAt(ctx, dir, plan.TagName)
			if err != nil {
				return out, fmt.Errorf("releasing %s: %w", tag.Repo, err)
			}

			if found {
				if at == tag.SHA {
					continue
				}

				return out, fmt.Errorf(
					"releasing %s: %s already points at %s, not %s, and a tag is never moved",
					tag.Repo, plan.TagName, at, tag.SHA)
			}
		}

		pending = append(pending, tag)
	}

	existing, found, err := api.ReleaseByTag(ctx, home, plan.TagName)
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	if found {
		if err := refuseToChangeAPublicRelease(root, existing, plan.Uploads, in.Spec); err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}
	}

	if len(plan.Tags) > 0 && len(pending) == 0 && found {
		out.URL = existing.HTMLURL
		out.Reason = plan.Version + " is already released; converged"

		return out, nil
	}

	assets, build, err := assemble()
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	var files map[string][]byte

	if !isToolchain(home) {
		index, err := build(now())
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		files = map[string][]byte{engineregistry.IndexFile: index}
	} else {
		if err := errors.Join(
			refuseAnUnsignedReleaseBefore(ctx, api, home),
			refusePrivateRepositories(ctx, api, home, engines.engines),
		); err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		files, err = engines.signed(in.Revision, build)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		if files == nil {
			return engines.waitForSignature(out, build)
		}
	}

	out.Index = string(files[engineregistry.IndexFile])

	kept, err := stage(files)
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	assets = append(assets, kept...)
	release := existing

	if !found {
		drafts := draftcontroller.New(api, time.Sleep, log.Printf)

		draft, err := drafts.Open(ctx, home, plan.TagName, assets)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		release, err = drafts.Fill(ctx, home, draft, assets)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}
	}

	for _, tag := range pending {
		dir := root + "/" + tag.Repo

		if err := git.Tag(ctx, dir, plan.TagName, tag.SHA); err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.TagName, err)
		}

		out.Tagged = append(out.Tagged, tag.Repo)
	}

	if !found {
		published, err := api.PublishRelease(ctx, home, release.ID)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		release = published
	}

	out.Published = true
	out.URL = release.HTMLURL

	return out, nil
}

func refuseToChangeAPublicRelease(
	root string, public githubadapter.Release, uploads []artifactcontroller.Upload, spec map[string]any,
) error {
	held := map[string]string{}
	for _, asset := range public.Assets {
		held[asset.Name] = strings.TrimPrefix(asset.Digest, "sha256:")
	}

	uploads, err := expandAssets(root, uploads, spec)
	if err != nil {
		return err
	}

	var alsoPublic []artifactcontroller.Upload

	for _, upload := range uploads {
		switch digest, isPublic := held[upload.Asset]; {
		case !isPublic:
			log.Printf("the public release %s does not hold the file %s that this run built, and a public version never changes, so this file stays out",
				public.TagName, upload.Asset)
		case digest == "":
			log.Printf("GitHub names no digest for the file %s of the release %s, so nothing compares this file", upload.Asset, public.TagName)
		default:
			alsoPublic = append(alsoPublic, upload)
		}
	}

	_, built, err := measure(root, alsoPublic)
	if err != nil {
		return err
	}

	var changed []string

	for _, file := range built {
		if file.Digest != held[file.Asset] {
			changed = append(changed, fmt.Sprintf("%s: the release holds the digest %s, this run built %s", file.Asset, held[file.Asset], file.Digest))
		}
	}

	if len(changed) == 0 {
		return nil
	}

	return fmt.Errorf("%w:\n  %s", errPublicRelease, strings.Join(changed, "\n  "))
}

func expandAssets(root string, uploads []artifactcontroller.Upload, spec map[string]any) ([]artifactcontroller.Upload, error) {
	raw, _ := spec["assets"].([]any)

	out := append([]artifactcontroller.Upload{}, uploads...)
	seen := map[string]bool{}

	for _, upload := range out {
		seen[upload.Path] = true
	}

	for _, entry := range raw {
		pattern, _ := entry.(string)
		if pattern == "" {
			continue
		}

		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, fmt.Errorf("expanding assets glob %q: %w", pattern, err)
		}

		if len(matches) == 0 {
			return nil, fmt.Errorf("assets glob %q matches nothing; a distribution never shrinks silently", pattern)
		}

		for _, match := range matches {
			rel, err := filepath.Rel(root, match)
			if err != nil {
				rel = match
			}

			if seen[rel] {
				continue
			}

			seen[rel] = true

			out = append(out, artifactcontroller.Upload{Path: rel, Asset: filepath.Base(rel)})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Asset < out[j].Asset })

	return out, nil
}

func resolveUpload(root, upload string) string {
	if filepath.IsAbs(upload) {
		return upload
	}

	return filepath.Join(root, upload)
}

func measure(root string, uploads []artifactcontroller.Upload) ([]draftcontroller.File, []artifactcontroller.UploadDigest, error) {
	assets := make([]draftcontroller.File, 0, len(uploads)+2)
	digests := make([]artifactcontroller.UploadDigest, 0, len(uploads))

	for _, upload := range uploads {
		path, err := filepath.Abs(resolveUpload(root, upload.Path))
		if err != nil {
			return nil, nil, fmt.Errorf("resolving upload %s: %w", upload.Path, err)
		}

		digest, size, err := fsadapter.Digest(path)
		if err != nil {
			return nil, nil, err
		}

		upload.Path = path
		assets = append(assets, draftcontroller.File{Path: path, Name: upload.Asset, Digest: digest, Size: size})
		digests = append(digests, artifactcontroller.UploadDigest{Upload: upload, Digest: digest, Size: size})
	}

	return assets, digests, nil
}

func stage(files map[string][]byte) ([]draftcontroller.File, error) {
	staging, err := os.MkdirTemp("", "ci-artifact-release-*")
	if err != nil {
		return nil, fmt.Errorf("staging the index: %w", err)
	}

	var assets []draftcontroller.File

	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(staging, name)
		if err := os.WriteFile(path, files[name], 0o600); err != nil {
			return nil, fmt.Errorf("staging %s: %w", name, err)
		}

		digest, size, err := fsadapter.Digest(path)
		if err != nil {
			return nil, err
		}

		assets = append(assets, draftcontroller.File{Path: path, Name: name, Digest: digest, Size: size})
	}

	return assets, nil
}
