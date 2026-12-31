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
	"log"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/licenseadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactdircontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

func NewHandlers() Handlers {
	disk := fsadapter.New()
	ctrl, built := workflowcontroller.New(func(spec workflowcontroller.Spec) githubadapter.API {
		return githubadapter.New(nil, spec.APIBaseURL, citypes.SecretFromEnv(spec.TokenEnv))
	}, disk, licenseadapter.New(log.Printf), time.Now, time.Sleep)

	artifactDir, artifactDirBuilt := artifactdircontroller.New(disk)

	return Handlers{
		Declare: func(_ context.Context, in DeclareInput) (*DeclareOutput, error) {
			if built != nil {
				return nil, built
			}

			out, err := ctrl.Declare(in.Spec, in.Root, toStages(in.Stages), toRepos(in.Repos))
			if err != nil {
				return nil, err
			}

			return &DeclareOutput{Resources: fromResources(out.Resources), SecretNames: out.SecretNames}, nil
		},
		Run: func(ctx context.Context, in RunInput) (*RunOutput, error) {
			if built != nil {
				return nil, built
			}

			out, err := ctrl.Run(ctx, toRunInput(in))
			if err != nil {
				return nil, err
			}

			return &RunOutput{
				Status:  Status(out.Status),
				Message: out.Message,
				Output:  out.Output,
			}, nil
		},
		Put: func(_ context.Context, in ArtifactPutInput) (*ArtifactPutOutput, error) {
			if artifactDirBuilt != nil {
				return nil, artifactDirBuilt
			}

			artifacts, err := toArtifacts(in.Artifacts)
			if err != nil {
				return nil, err
			}

			out, err := artifactDir.Put(citypes.ArtifactPutInput{
				Revision: in.Revision, Artifacts: artifacts, Root: in.Root, Spec: in.Spec,
			})
			if err != nil {
				return nil, err
			}

			wire, err := fromArtifacts(out.Artifacts)
			if err != nil {
				return nil, err
			}

			return &ArtifactPutOutput{Artifacts: wire}, nil
		},
		Get: func(_ context.Context, in ArtifactGetInput) (*ArtifactGetOutput, error) {
			if artifactDirBuilt != nil {
				return nil, artifactDirBuilt
			}

			artifacts, err := toArtifacts(in.Artifacts)
			if err != nil {
				return nil, err
			}

			out, err := artifactDir.Get(citypes.ArtifactGetInput{
				Revision: in.Revision, Artifacts: artifacts, Root: in.Root, InPlace: in.InPlace, Spec: in.Spec,
			})
			if err != nil {
				return nil, err
			}

			wire, err := fromArtifacts(out.Artifacts)
			if err != nil {
				return nil, err
			}

			return &ArtifactGetOutput{Artifacts: wire}, nil
		},
	}
}

func toRunInput(in RunInput) citypes.RunInput {
	targets := make([]citypes.Target, 0, len(in.Targets))
	for _, t := range in.Targets {
		targets = append(targets, citypes.Target{
			Alias: t.Alias, Binary: t.Binary, Args: t.Args, In: t.In,
		})
	}

	repos := make([]citypes.RepoCheckout, 0, len(in.Repos))
	for _, r := range in.Repos {
		repos = append(repos, citypes.RepoCheckout{Name: r.Name, Path: r.Path, SHA: r.Sha, Needs: r.Needs})
	}

	return citypes.RunInput{
		Revision: in.Revision,
		Version:  in.Version,
		Stage:    in.Stage,
		Substage: in.Substage,
		Sync:     in.Sync,
		Targets:  targets,
		Params:   in.Params,
		Repos:    repos,
		Root:     in.Root,
		Spec:     in.Spec,
	}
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

func fromArtifacts(in []forge.Artifact) ([]ForgeArtifact, error) {
	out := make([]ForgeArtifact, 0, len(in))

	for _, a := range in {
		raw, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}

		var wire ForgeArtifact

		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, err
		}

		out = append(out, wire)
	}

	return out, nil
}

func toRepos(in []DeclaredRepo) []citypes.DeclaredRepo {
	out := make([]citypes.DeclaredRepo, 0, len(in))

	for _, r := range in {
		out = append(out, citypes.DeclaredRepo{Name: r.Name})
	}

	return out
}

func toStages(in []DeclaredStage) []citypes.DeclaredStage {
	out := make([]citypes.DeclaredStage, 0, len(in))

	for _, s := range in {
		subs := make([]citypes.DeclaredSubstage, 0, len(s.Substages))
		for _, sub := range s.Substages {
			subs = append(subs, citypes.DeclaredSubstage{
				Name: sub.Name, DisplayName: sub.DisplayName, Needs: sub.Needs, Uses: sub.Uses,
				Image: sub.Image, PublicKeys: sub.PublicKeys,
			})
		}

		out = append(out, citypes.DeclaredStage{
			Name: s.Name, DisplayName: s.DisplayName, Publishes: s.Publishes, Substages: subs,
		})
	}

	return out
}
