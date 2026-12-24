//go:build integration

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

package integration_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

func TestTheGitHubComputePutsThenGetsAnArtifactUnderTheRootOverMCP(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join("member", "build", "bin", "tool_linux_amd64")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "member", "build", "bin"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(root, rel), []byte("built bytes"), 0o600))

	var put citypes.ArtifactPutOutput

	require.NoError(t, caller().Call(context.Background(), githubComputeURI, "put", citypes.ArtifactPutInput{
		Revision:  "rev1",
		Root:      root,
		Artifacts: []forge.Artifact{{Name: "tool", Type: "binary", Location: rel}},
		Spec:      map[string]any{},
	}, &put))
	require.Len(t, put.Artifacts, 1)
	require.Equal(t, "forge-ci-artifact://rev1/member/build/bin/tool_linux_amd64", put.Artifacts[0].Location)

	require.NoError(t, os.Remove(filepath.Join(root, rel)))

	var got citypes.ArtifactGetOutput

	require.NoError(t, caller().Call(context.Background(), githubComputeURI, "get", citypes.ArtifactGetInput{
		Revision:  "rev1",
		Root:      root,
		Artifacts: put.Artifacts,
		Spec:      map[string]any{},
	}, &got))
	require.Len(t, got.Artifacts, 1)
	require.Equal(t, filepath.ToSlash(rel), got.Artifacts[0].Location)

	content, err := os.ReadFile(filepath.Join(root, rel))
	require.NoError(t, err)
	require.Equal(t, "built bytes", string(content))
}
