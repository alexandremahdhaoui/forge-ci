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
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/stretchr/testify/require"
)

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func repository(t *testing.T, name string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.Mkdir(dir, 0o755))

	return dir
}

func TestALineIsShownWhileItsProgramStillRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dir := repository(t, "golden-rust")
	shown := writerFunc(func(p []byte) (int, error) {
		if strings.Contains(string(p), "compiling") {
			return len(p), os.WriteFile(filepath.Join(dir, "seen"), nil, 0o644)
		}

		return len(p), nil
	})

	res, err := execadapter.NewLive(shown).
		RunEnv(ctx, dir, nil, "sh", "-c", "echo compiling; until [ -e seen ]; do sleep 0.01; done")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "the program ends only after somebody saw its line")
}

func TestEachShownLineStartsWithTheNameOfItsRepository(t *testing.T) {
	var shown bytes.Buffer

	res, err := execadapter.NewLive(&shown).
		Run(context.Background(), repository(t, "golden-go"), "sh", "-c", "echo one; echo two; echo; printf three")
	require.NoError(t, err)
	require.Equal(t, "one\ntwo\n\nthree", res.Stdout)
	require.Equal(t, "golden-go | one\ngolden-go | two\ngolden-go | \ngolden-go | three\n", shown.String())
}

func TestTheErrorOutputIsShownToo(t *testing.T) {
	var shown bytes.Buffer

	res, err := execadapter.NewLive(&shown).
		Run(context.Background(), repository(t, "golden-go"), "sh", "-c", "echo broken >&2; exit 3")
	require.NoError(t, err)
	require.Equal(t, execadapter.Result{Stderr: "broken\n", ExitCode: 3}, res)
	require.Equal(t, "golden-go | broken\n", shown.String())
}

func TestAShownLineHidesEachSecretOfTheEnvironment(t *testing.T) {
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "first-secret")
	t.Setenv("LONGER_TOKEN", "first-secret-and-more")
	t.Setenv("SIGNING_KEY", "-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMG\n-----END PRIVATE KEY-----\n")
	t.Setenv("REGISTRY_PASSWORD", "third-secret")

	var shown bytes.Buffer

	script := `echo "a $FORGE_CI_GITHUB_TOKEN b $LONGER_TOKEN"; echo "$SIGNING_KEY"; echo "$REGISTRY_PASSWORD" >&2; echo "$CLIENT_SECRET"`
	_, err := execadapter.NewLive(&shown).RunEnv(context.Background(), repository(t, "golden-go"),
		map[string]string{"CLIENT_SECRET": "fourth-secret"}, "sh", "-c", script)
	require.NoError(t, err)
	require.Contains(t, shown.String(), "golden-go | a [redacted] b [redacted]\n")
	require.NotRegexp(t, regexp.MustCompile(`secret|and-more|PRIVATE|MIGH`), shown.String())
}

func TestAShownLineHidesTheBase64FormOfASecret(t *testing.T) {
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "first-secret-value")

	var shown bytes.Buffer

	_, err := execadapter.NewLive(&shown).Run(context.Background(), repository(t, "golden-go"),
		"sh", "-c", `printf %s "$FORGE_CI_GITHUB_TOKEN" | base64; echo "$FORGE_CI_GITHUB_TOKEN" | base64`)
	require.NoError(t, err)
	require.Equal(t, "golden-go | [redacted]\ngolden-go | [redacted]Cg==\n", shown.String())
}

func TestTheKeptOutputOfALiveRunnerHidesEachSecretToo(t *testing.T) {
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "first-secret")

	res, err := execadapter.NewLive(&bytes.Buffer{}).Run(context.Background(), repository(t, "golden-go"),
		"sh", "-c", `echo "out $FORGE_CI_GITHUB_TOKEN"; echo "err $FORGE_CI_GITHUB_TOKEN" >&2; exit 3`)
	require.NoError(t, err)
	require.Equal(t, execadapter.Result{Stdout: "out [redacted]\n", Stderr: "err [redacted]\n", ExitCode: 3}, res)
}

func TestARunnerWithoutALogKeepsTheOutputAsItIs(t *testing.T) {
	t.Setenv("FORGE_CI_GITHUB_TOKEN", "first-secret")

	res, err := execadapter.New().Run(context.Background(), "", "sh", "-c", `echo "$FORGE_CI_GITHUB_TOKEN"`)
	require.NoError(t, err)
	require.Equal(t, execadapter.Result{Stdout: "first-secret\n"}, res)
}

func TestAShortValueOfASecretHidesNoOrdinaryText(t *testing.T) {
	t.Setenv("CACHE_KEY", "1")

	var shown bytes.Buffer

	_, err := execadapter.NewLive(&shown).
		Run(context.Background(), repository(t, "golden-go"), "echo", "11 tests passed")
	require.NoError(t, err)
	require.Equal(t, "golden-go | 11 tests passed\n", shown.String())
}

func TestTwoProgramsAtTheSameTimeNeverMixTheirLines(t *testing.T) {
	var (
		shown bytes.Buffer
		both  sync.WaitGroup
	)

	runner := execadapter.NewLive(&shown)

	for _, name := range []string{"golden-go", "golden-rust"} {
		dir := repository(t, name)

		both.Go(func() {
			_, err := runner.Run(context.Background(), dir, "sh", "-c",
				"i=0; while [ $i -lt 200 ]; do echo out; echo err >&2; i=$((i+1)); done")
			if err != nil {
				t.Error(err)
			}
		})
	}

	both.Wait()

	lines := strings.Split(strings.TrimSuffix(shown.String(), "\n"), "\n")
	require.Len(t, lines, 800)

	for _, line := range lines {
		require.Regexp(t, `^golden-(go|rust) \| (out|err)$`, line)
	}
}

func TestALogThatNobodyCanWriteNeverStopsTheProgram(t *testing.T) {
	broken := writerFunc(func([]byte) (int, error) { return 0, errors.New("the log is closed") })

	res, err := execadapter.NewLive(broken).
		Run(context.Background(), repository(t, "golden-go"), "sh", "-c", "echo one; echo two")
	require.NoError(t, err)
	require.Equal(t, execadapter.Result{Stdout: "one\ntwo\n"}, res)
}
