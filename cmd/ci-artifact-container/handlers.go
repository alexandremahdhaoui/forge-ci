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

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/containercontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

var errPublicImage = errors.New("one version is one image, and a public version never changes, so nothing was pushed")

func NewHandlers() Handlers {
	ctrl := containercontroller.New()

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

			out, err := publish(ctx, ctrl, registryFor(in.Spec), citypes.ArtifactInput{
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
			}, nil
		},
	}
}

func tokenEnv(spec map[string]any) string {
	name, _ := spec["tokenEnv"].(string)
	if name == "" {
		name = "GITHUB_TOKEN"
	}

	return name
}

func registryFor(spec map[string]any) containeradapter.Registry {
	return &containeradapter.Remote{Token: citypes.SecretFromEnv(tokenEnv(spec))}
}

func publish(
	ctx context.Context,
	ctrl *containercontroller.Controller,
	registry containeradapter.Registry,
	in citypes.ArtifactInput,
) (citypes.ArtifactOutput, error) {
	plan, err := ctrl.Plan(in)
	if err != nil {
		return citypes.ArtifactOutput{Reason: err.Error()}, err
	}

	out := citypes.ArtifactOutput{Tagged: []string{}}

	if err := refuseToChangeAPublicImage(ctx, registry, plan); err != nil {
		return out, fmt.Errorf("publishing %s: %w", plan.Image, err)
	}

	for _, path := range plan.Layouts {
		log.Printf("publishing %s as %v", path, plan.Tags)

		if err := registry.Push(ctx, path, plan.Tags, plan.Labels); err != nil {
			return out, fmt.Errorf("publishing %s: %w", plan.Image, err)
		}
	}

	out.Published = true
	out.URL = plan.Tags[0]
	out.Tagged = plan.Tags

	return out, nil
}

func refuseToChangeAPublicImage(ctx context.Context, registry containeradapter.Registry, plan containercontroller.Plan) error {
	version := plan.Tags[0]

	held, err := registry.Held(ctx, version)
	if err != nil {
		return err
	}

	for _, path := range plan.Layouts {
		built, err := containeradapter.DigestOf(path, plan.Labels)
		if err != nil {
			return err
		}

		if held != "" && held != built {
			return fmt.Errorf("%w. %s has the digest %s, and the image at %s has the digest %s",
				errPublicImage, version, held, path, built)
		}

		held = built
	}

	return nil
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
