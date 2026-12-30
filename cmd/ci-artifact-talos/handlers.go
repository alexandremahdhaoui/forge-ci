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

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/machineconfigcontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/talos"
)

func NewHandlers() Handlers {
	return newHandlers(machineconfigcontroller.New(
		fsadapter.New(), talos.NewSecrets(), talos.NewTalosconfig(), &containeradapter.Remote{}))
}

func newHandlers(ctrl *machineconfigcontroller.Controller) Handlers {
	return Handlers{
		Declare: func(ctx context.Context, in DeclareInput) (*DeclareOutput, error) {
			out, err := ctrl.Declare(ctx, citypes.DeclareInput{Spec: in.Spec, Root: in.Root})
			if err != nil {
				return nil, err
			}

			return &DeclareOutput{Resources: fromResources(out.Resources), SecretNames: []string{}}, nil
		},
		Publish: func(_ context.Context, _ ArtifactInput) (*ArtifactOutput, error) {
			return nil, ctrl.Publish()
		},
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
