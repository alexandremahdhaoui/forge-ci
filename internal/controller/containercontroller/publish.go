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
	"bytes"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/containeradapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

func (c *Controller) Publish(ctx context.Context, in citypes.ArtifactInput) (citypes.ArtifactOutput, error) {
	plan, err := c.Plan(in)
	if err != nil {
		return citypes.ArtifactOutput{Reason: err.Error()}, err
	}

	out, err := c.publish(ctx, in.Spec, plan)
	if err != nil {
		return citypes.ArtifactOutput{}, fmt.Errorf("publishing %s: %w", plan.Image, err)
	}

	return out, nil
}

func (c *Controller) publish(ctx context.Context, spec map[string]any, plan Plan) (citypes.ArtifactOutput, error) {
	root, _ := spec["root"].(string)

	known, err := c.publicKeys(root, spec)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	files, err := c.signatureFiles(root)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	isPrepared, err := c.isPrepared(root, plan)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	if len(files) == 0 || !isPrepared {
		return c.waitForSignatures(root, plan, files)
	}

	parts, err := c.registry.Parts(plan.Layout)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	signatures, err := c.signatures(root, plan.Image, parts, slices.Clone(files), known)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	if len(signatures) < len(parts) {
		return c.waitForSignatures(root, plan, files)
	}

	if err := c.refuseToChangeAPublicImage(ctx, plan, parts[0].Digest); err != nil {
		return citypes.ArtifactOutput{}, err
	}

	target := containeradapter.Target{Repository: plan.Image, Tags: plan.Tags, Signatures: signatures}
	if err := c.registry.Push(ctx, plan.Layout, target); err != nil {
		return citypes.ArtifactOutput{}, err
	}

	return citypes.ArtifactOutput{Published: true, URL: plan.Tags[0], Tagged: plan.Tags}, nil
}

func (c *Controller) refuseToChangeAPublicImage(ctx context.Context, plan Plan, built string) error {
	version := plan.Tags[0]

	held, err := c.registry.Held(ctx, version)
	if err != nil {
		return err
	}

	if held != "" && held != built {
		return fmt.Errorf("%w. %s has the digest %s, and the image at %s has the digest %s", ErrPublicImage, version, held, plan.Layout, built)
	}

	return nil
}

func (c *Controller) isPrepared(root string, plan Plan) (bool, error) {
	prepared := filepath.Join(root, citypes.ImageListFile)

	exists, err := c.files.Exists(prepared)
	if err != nil || !exists {
		return false, err
	}

	signed, err := c.files.ReadFile(prepared)
	if err != nil {
		return false, err
	}

	built, err := c.files.ReadFile(filepath.Join(plan.Layout, "index.json"))
	if err != nil {
		return false, err
	}

	return bytes.Equal(signed, built), nil
}

func (c *Controller) waitForSignatures(root string, plan Plan, oldSignatures []string) (citypes.ArtifactOutput, error) {
	if err := c.registry.Label(plan.Layout, plan.Labels); err != nil {
		return citypes.ArtifactOutput{}, err
	}

	parts, err := c.registry.Parts(plan.Layout)
	if err != nil {
		return citypes.ArtifactOutput{}, err
	}

	for _, signature := range oldSignatures {
		if err := c.files.Remove(filepath.Join(root, citypes.ImageDir, signature)); err != nil {
			return citypes.ArtifactOutput{}, err
		}
	}

	out := citypes.ArtifactOutput{
		Tagged: []string{},
		Reason: fmt.Sprintf("the image %s@%s has no signature yet", plan.Image, parts[0].Digest),
	}

	file := citypes.ImageListFile

	for i, part := range parts {
		if i > 0 {
			file = path.Join(citypes.ImageDir, containeradapter.FileName(part.Digest)+".json")
		}

		if err := c.files.WriteFile(filepath.Join(root, file), part.Content); err != nil {
			return citypes.ArtifactOutput{}, err
		}

		out.Unsigned = append(out.Unsigned, file)
	}

	return out, nil
}
