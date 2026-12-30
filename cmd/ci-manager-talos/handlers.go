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
	"errors"
	"fmt"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/managercontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/talos"
)

var errRetiredTalosconfigEnv = errors.New(
	"this manager refuses spec.talosconfigEnv: each resource names its own talosconfig variable, " +
		"written by the engine that declares it")

func NewHandlers() Handlers {
	fs := fsadapter.New()

	return Handlers{
		Reconcile: func(ctx context.Context, in ReconcileInput) (*ReconcileOutput, error) {
			if _, declared := in.Spec["talosconfigEnv"]; declared {
				return nil, fmt.Errorf("reading the spec of manager %s: %w", in.Manager, errRetiredTalosconfigEnv)
			}

			mode, err := applyMode(in.Spec)
			if err != nil {
				return nil, fmt.Errorf("reading the spec of manager %s: %w", in.Manager, err)
			}

			node, err := talos.New(mode)
			if err != nil {
				return nil, fmt.Errorf("building the node client of manager %s: %w", in.Manager, err)
			}

			ctrl := managercontroller.New(managercontroller.NewTalosRealizer(ctx, node, fs), fs)

			out, err := ctrl.Reconcile(toReconcileInput(in))
			if err != nil {
				return nil, err
			}

			return fromReconcileOutput(out), nil
		},
	}
}

func applyMode(spec map[string]interface{}) (string, error) {
	return citypes.SpecString(spec, "applyMode")
}

func toReconcileInput(in ReconcileInput) citypes.ReconcileInput {
	resources := make([]citypes.Resource, 0, len(in.Resources))
	for _, r := range in.Resources {
		resources = append(resources, citypes.Resource{
			Kind: r.Kind, Name: r.Name, BootstrapOnly: r.BootstrapOnly, Spec: r.Spec,
		})
	}

	owned := make([]citypes.Ownership, 0, len(in.Owned))
	for _, o := range in.Owned {
		owned = append(owned, citypes.Ownership{Resource: o.Resource, Manager: o.Manager})
	}

	return citypes.ReconcileInput{
		Manager:      in.Manager,
		Resources:    resources,
		Owned:        owned,
		Bootstrap:    in.Bootstrap,
		Spec:         in.Spec,
		DryRun:       in.DryRun,
		Force:        in.Force,
		CommitPrefix: in.CommitPrefix,
	}
}

func fromReconcileOutput(out citypes.ReconcileOutput) *ReconcileOutput {
	owned := make([]Ownership, 0, len(out.Owned))
	for _, o := range out.Owned {
		owned = append(owned, Ownership{Resource: o.Resource, Manager: o.Manager})
	}

	actions := out.Actions
	if actions == nil {
		actions = []string{}
	}

	return &ReconcileOutput{
		Owned: owned, Actions: actions, Changed: out.Changed, Published: out.Published, SecretNames: []string{},
	}
}
