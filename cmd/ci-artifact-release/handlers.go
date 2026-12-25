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
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
)

// NewHandlers wires the release into the generated tool surface.
//
// A generated wire type is not an internal type, so the mapping happens here.
// It is explicit field by field, except for the artifacts: forge owns that
// record, its schema lives in forge, and a copy here would drift from what
// forge emits. Those travel as the JSON they already are.
func NewHandlers() Handlers {
	ctrl := artifactcontroller.New()

	return Handlers{
		Declare: func(_ context.Context, in DeclareInput) (*DeclareOutput, error) {
			out, err := ctrl.Declare(in.Spec)
			if err != nil {
				return nil, err
			}

			return &DeclareOutput{Resources: fromResources(out.Resources)}, nil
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
			}, nil
		},
	}
}

// toArtifacts reads forge's own records off the wire. Unmarshalling is the
// mapping here on purpose: the shape is whatever forge emits, and describing
// it again is what we are avoiding.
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

// apiFor builds the GitHub client from the spec: the token the spec names
// (default GITHUB_TOKEN) against spec.apiBaseURL (default the public API).
//
// There is no gh path. gh reads whatever GH_TOKEN or GITHUB_TOKEN the host
// happens to carry, so it cannot be pointed at the credential the pipeline
// declares, and it is not in every image a job runs in. Both are the same
// defect: a dependency on the ambient environment that is invisible until
// the environment changes.
func apiFor(spec map[string]any) githubadapter.API {
	tokenEnv, _ := spec["tokenEnv"].(string)
	if tokenEnv == "" {
		tokenEnv = "GITHUB_TOKEN"
	}

	base, _ := spec["apiBaseURL"].(string)

	return githubadapter.New(nil, base, citypes.SecretFromEnv(tokenEnv))
}

// publish carries out what the controller decided. The decision is not made
// here, so what gets released is testable without a network.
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

	// The release is created in a repo, and the workspace root is not one. It
	// belongs in the repo that holds the workspace files, because that is what
	// a release of the whole workspace is a release of.
	//
	// The pipeline names it. Reading it off a checkout's origin remote is one
	// more thing that works until the checkout is not the one anybody meant,
	// and every other engine here is told what it acts on.
	home, _ := in.Spec["repo"].(string)
	if home == "" {
		return citypes.ArtifactOutput{Reason: "spec.repo names no repo to create the release in"},
			fmt.Errorf("releasing %s: spec.repo is required", plan.Version)
	}

	out := citypes.ArtifactOutput{Tagged: []string{}}

	sign, err := signingOf(in.Spec, root, in.Repos)
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	// PREFLIGHT. Everything below reads and nothing writes, so a release
	// that cannot complete fails before it has touched a remote. golden run
	// 19 tagged six members and then met a missing asset; the six tags
	// stayed, and the next real release would have refused on every one of
	// them.

	// The remote is the authority on which members are already tagged, not
	// the local tag list: a CI checkout is a fresh clone that carries no
	// tags. A remote that cannot be read is an error, never "absent" -
	// falling through would re-create a published tag.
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
				// Same commit: this member is already released at this
				// version and a re-run stacks nothing on it. Converged.
				if at == tag.SHA {
					continue
				}

				// Different commit: the version is being re-pointed, which
				// changes what a consumer already pinned. Refuse it and
				// name both commits rather than moving the tag.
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

	// A revision already fully published converges rather than re-releasing:
	// every member's tag is on its remote and the release exists, so there
	// is no work left and no build output to demand.
	if len(plan.Tags) > 0 && len(pending) == 0 && found {
		out.URL = existing.HTMLURL
		out.Reason = plan.Version + " is already released; converged"

		return out, nil
	}

	// Every asset is read and digested here, before the first write. A
	// missing file fails the release with nothing tagged and nothing
	// created.
	uploads, err := expandAssets(root, plan.Uploads, in.Spec)
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	if len(sign.engines) > 0 {
		if err := refusePrivateRepositories(ctx, api, home, sign.engines); err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}
	}

	assets, index, err := stageAssets(root, uploads, in.Revision,
		registrytypes.Release{Repo: github + home, Tag: plan.TagName}, sign)
	if err != nil {
		return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
	}

	out.Index = string(index)

	// WRITES, in the order a crash cannot leave a consumer-visible half:
	// a draft release with every asset attached, invisible until published;
	// then the tags; then the publish. A crash after the draft leaves a
	// draft, which nobody can consume. A crash after the tags leaves tags
	// whose release the next run finishes, because it finds them converged
	// and the draft absent from the visible releases.
	release := existing

	if !found {
		// One aggregated release per version: every binary the runs built
		// plus the index that pins their digests, under the same tag the
		// members carry - the workspace is one thing, built together and
		// released together, under one number.
		release, err = api.CreateDraftRelease(ctx, home, plan.TagName)
		if err != nil {
			return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
		}

		// The upload URL comes from the release itself and is on a
		// different host from the API base, which is why the client sends
		// to a full URL rather than joining a path onto the base.
		for _, asset := range assets {
			if err := api.UploadAsset(ctx, release.UploadURL, asset.Path, asset.Name); err != nil {
				return out, fmt.Errorf("releasing %s: %w", plan.Version, err)
			}
		}
	}

	// Every member carries the SAME tag, and this engine computes no part of
	// it. The version arrives decided; deriving one here per member is what
	// put every repo on a version line of its own, so the arithmetic lives
	// in the core and nowhere else.
	for _, tag := range pending {
		dir := root + "/" + tag.Repo

		// Tag re-decides on the union of local and remote: a leftover local
		// tag at the same commit is an interrupted run, and the push is what
		// finishes it; one at a different commit is refused there.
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

// expandAssets widens the uploads with spec.assets: root-relative globs the
// instance names, the door for cross-built binaries no artifact record
// carries. A glob that matches nothing is an error - a distribution that
// silently shrinks is worse than one that fails.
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

			// A glob names a file and nothing about it: a plain asset,
			// uploaded under its own file name and absent from the index.
			out = append(out, artifactcontroller.Upload{Path: rel, Asset: filepath.Base(rel)})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Asset < out[j].Asset })

	return out, nil
}

// resolveUpload places one upload against the root. An artifact record may
// already carry an absolute path, in which case the root says nothing about
// it.
func resolveUpload(root, upload string) string {
	if filepath.IsAbs(upload) {
		return upload
	}

	return filepath.Join(root, upload)
}

// staged is one file to attach: where it is on disk and the name it is
// attached under.
type staged struct {
	Path string
	Name string
}

// stageAssets resolves the uploads against the root, digests each one, and
// writes the distribution index beside them in a staging dir. The index is
// built from the measured digests, never from claims.
func stageAssets(
	root string,
	uploads []artifactcontroller.Upload,
	revision string,
	release registrytypes.Release,
	sign signing,
) ([]staged, []byte, error) {
	assets := make([]staged, 0, len(uploads)+2)
	digests := make([]artifactcontroller.UploadDigest, 0, len(uploads))

	for _, upload := range uploads {
		// Absolute, not merely joined. An asset is read from disk by this
		// process, whose working directory is nobody's to promise, so a
		// path that is still relative here is read against the wrong
		// directory and the release fails on a file that is sitting there.
		// Joining is not enough on its own: filepath.Join(".", x) is a
		// clean relative path and looks correct right up to the point
		// something else supplies the working directory.
		//
		// The driver absolutises the root already. This does not trust
		// that, because the cost is one syscall and the failure it
		// prevents lands after the tags are cut.
		path, err := filepath.Abs(resolveUpload(root, upload.Path))
		if err != nil {
			return nil, nil, fmt.Errorf("resolving upload %s: %w", upload.Path, err)
		}

		digest, size, err := fsadapter.Digest(path)
		if err != nil {
			return nil, nil, err
		}

		upload.Path = path
		assets = append(assets, staged{Path: path, Name: upload.Asset})
		digests = append(digests, artifactcontroller.UploadDigest{Upload: upload, Digest: digest, Size: size})
	}

	index, err := artifactcontroller.BuildIndex(revision, time.Now().UTC().Format(time.RFC3339), release, digests, sign.engines)
	if err != nil {
		return nil, nil, err
	}

	files := map[string][]byte{engineregistry.IndexFile: index}

	if sign.key != "" {
		files[engineregistry.SignatureFile], err = engineregistry.Sign(index, string(sign.key), sign.known)
		if err != nil {
			return nil, nil, err
		}
	}

	staging, err := os.MkdirTemp("", "ci-artifact-release-*")
	if err != nil {
		return nil, nil, fmt.Errorf("staging the index: %w", err)
	}

	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(staging, name)
		if err := os.WriteFile(path, files[name], 0o600); err != nil {
			return nil, nil, fmt.Errorf("staging %s: %w", name, err)
		}

		assets = append(assets, staged{Path: path, Name: name})
	}

	return assets, index, nil
}
