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

package execadapter_test

import (
	"context"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/stretchr/testify/require"
)

func TestStdoutAndStderrAreCaptured(t *testing.T) {
	res, err := execadapter.New().Run(context.Background(), "", "sh", "-c", "echo out; echo err >&2")
	require.NoError(t, err)
	require.Equal(t, "out\n", res.Stdout)
	require.Equal(t, "err\n", res.Stderr)
	require.Equal(t, 0, res.ExitCode)
}

func TestANonZeroExitIsNotAnError(t *testing.T) {
	res, err := execadapter.New().Run(context.Background(), "", "sh", "-c", "exit 3")
	require.NoError(t, err)
	require.Equal(t, 3, res.ExitCode)
}

func TestTheWorkingDirectoryIsHonoured(t *testing.T) {
	dir := t.TempDir()

	res, err := execadapter.New().Run(context.Background(), dir, "pwd")
	require.NoError(t, err)
	require.Contains(t, res.Stdout, dir)
}

func TestAMissingBinaryIsAnError(t *testing.T) {
	_, err := execadapter.New().Run(context.Background(), "", "definitely-not-a-real-binary-xyz")
	require.Error(t, err)
	require.Contains(t, err.Error(), "running definitely-not-a-real-binary-xyz")
}
