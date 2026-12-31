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

package factoryadapter_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/factoryadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

type committed map[string]string

func (c committed) show(root string) factoryadapter.Show {
	return func(_ context.Context, dir, revision, file string) (string, bool, error) {
		if revision != "HEAD" {
			return "", false, fmt.Errorf("the reader asked for %s", revision)
		}

		member, err := filepath.Rel(root, dir)
		content, found := c[member+"/"+file]

		return content, found, err
	}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))

	return hex.EncodeToString(sum[:])
}

func write(t *testing.T, root, name, content string) {
	t.Helper()

	target := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
	require.NoError(t, os.WriteFile(target, []byte(content), 0o600))
}

func read(t *testing.T, root string, git committed, members ...string) factoryadapter.Record {
	t.Helper()

	record, err := factoryadapter.Read(t.Context(), fsadapter.New(), git.show(root), root, members)
	require.NoError(t, err)

	return record
}

func TestAFileCountsAsWrittenByTheFactoryOnlyWhenItsContentIsKnown(t *testing.T) {
	t.Parallel()

	const onDisk, before = "module one with a newer version", "module one"

	lock := fmt.Sprintf(`{"path": "one/go.mod", "sha256": %q, "gitSha256": %q}`, digestOf(onDisk), digestOf(before))

	for name, tc := range map[string]struct {
		lock  string
		git   committed
		known bool
	}{
		"git holds the content":                                  {lock: `{"path": "one/go.mod"}`, git: committed{"one/go.mod": onDisk}, known: true},
		"the factory wrote it over the content of git":           {lock: lock, git: committed{"one/go.mod": before}, known: true},
		"the factory wrote it over a commit that git lost":       {lock: lock, git: committed{"one/go.mod": "a commit before"}},
		"the factory wrote it over a commit and git lost it all": {lock: lock, git: committed{}},
		"the factory wrote a new file": {
			lock: fmt.Sprintf(`{"path": "one/go.mod", "sha256": %q}`, digestOf(onDisk)), git: committed{}, known: true,
		},
		"the record holds another content": {
			lock: fmt.Sprintf(`{"path": "one/go.mod", "sha256": %q, "gitSha256": %q}`, digestOf("another"), digestOf(before)),
			git:  committed{"one/go.mod": before},
		},
		"the factory did not know the content": {lock: `{"path": "one/go.mod"}`, git: committed{"one/go.mod": before}},
		"neither git nor the factory knows it": {lock: `{"path": "one/go.mod"}`, git: committed{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			write(t, root, "one/go.mod", onDisk)
			write(t, root, factoryadapter.GeneratedPath, `{"members": ["one"], "files": [{"path": "one/go.mod", "versions": {"a/module": "v1.0.0"}}]}`)
			write(t, root, factoryadapter.LocksPath, `{"locks": [`+tc.lock+`]}`)

			record := read(t, root, tc.git, "one")
			if tc.known {
				require.Equal(t, map[string][]string{"one": {"go.mod"}}, record.WrittenByTheFactory)
				require.Empty(t, record.OfUnknownOrigin)

				return
			}

			require.Empty(t, record.WrittenByTheFactory)
			require.Equal(t, map[string]string{"one/go.mod": digestOf(onDisk)}, record.OfUnknownOrigin)
		})
	}
}

func TestAFileAtTheRootThatThePersonChangedIsNamed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, factoryadapter.GeneratedPath, fmt.Sprintf(`{"members": ["one"], "files": [{"path": "go.work", "sha256": %q}]}`, digestOf("use one")))
	write(t, root, factoryadapter.LocksPath, fmt.Sprintf(`{"locks": [{"path": "Cargo.lock", "sha256": %q}]}`, digestOf("a lock")))
	write(t, root, "go.work", "use one")
	write(t, root, "Cargo.lock", "a lock")
	write(t, root, "forge-ci.yaml", "name: one")
	write(t, root, "forge-factory.yaml", "name: one")

	git := committed{"one/workspace/forge-ci.yaml": "name: one", "one/workspace/forge-factory.yaml": "name: one"}
	require.Empty(t, read(t, root, git, "one", "two").OfUnknownOrigin)

	want := map[string]string{}

	for _, name := range []string{"go.work", "Cargo.lock", "forge-ci.yaml", "forge-factory.yaml"} {
		write(t, root, name, "name: a person")
		want[name] = digestOf("name: a person")

		require.Equal(t, want, read(t, root, git, "one", "two").OfUnknownOrigin)
	}
}

func TestAChangedCopyIsNamedAlsoWhenThePipelineDoesNotListTheFactoryRepository(t *testing.T) {
	t.Parallel()

	const factory = "repos:\n  - name: one\n  - name: the-factory\n"

	root := t.TempDir()
	write(t, root, factoryadapter.GeneratedPath, `{"members": ["one", "the-factory"], "files": []}`)
	write(t, root, "forge-factory.yaml", factory)
	write(t, root, "forge-ci.yaml", "name: one")

	git := committed{"the-factory/workspace/forge-ci.yaml": "name: one", "the-factory/workspace/forge-factory.yaml": factory}
	require.Empty(t, read(t, root, git, "one").OfUnknownOrigin)

	write(t, root, "forge-ci.yaml", "name: a person")
	require.Equal(t, map[string]string{"forge-ci.yaml": digestOf("name: a person")}, read(t, root, git, "one").OfUnknownOrigin)
}

func TestACopyWithoutASourceInAWorkspaceOfAFactoryIsNamed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "forge-ci.yaml", "name: one")
	require.Empty(t, read(t, root, committed{}, "one").OfUnknownOrigin, "no factory wrote this workspace")

	write(t, root, factoryadapter.GeneratedPath, `{"members": ["one"], "files": []}`)
	require.Equal(t, map[string]string{"forge-ci.yaml": digestOf("name: one")}, read(t, root, committed{}, "one").OfUnknownOrigin)
}

func TestAFileThatIsNotThereAndAFileOfTheFactoryItselfAreNoQuestion(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, factoryadapter.GeneratedPath, `{"members": ["one"], "files": [{"path": ".forge/engines.yaml"}, {"path": "one/go.mod"}]}`)
	write(t, root, ".forge/engines.yaml", "engines")

	record := read(t, root, committed{}, "one")
	require.Empty(t, record.OfUnknownOrigin)
	require.Empty(t, record.WrittenByTheFactory)
}

func TestAWorkspaceWithoutAFactoryHasAnEmptyRecord(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "forge-ci.yaml", "no member holds a source of this file")

	record := read(t, root, committed{}, "one")
	require.Empty(t, record.WrittenByTheFactory)
	require.Empty(t, record.OfUnknownOrigin)
}

func TestARecordThatNobodyCanReadIsAnErrorWithItsName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{factoryadapter.GeneratedPath, factoryadapter.LocksPath} {
		for _, content := range []string{"no json", `{"files": ["one/go.sum"], "locks": ["one/go.sum"]}`} {
			root := t.TempDir()
			write(t, root, name, content)

			_, err := factoryadapter.Read(t.Context(), fsadapter.New(), committed{}.show(root), root, nil)
			require.ErrorContains(t, err, "reading the record "+name+" of forge-factory")
		}
	}
}

func TestAnAnswerThatGitCannotGiveStopsTheReader(t *testing.T) {
	t.Parallel()

	refuses := func(context.Context, string, string, string) (string, bool, error) { return "", false, errBoom }

	root := t.TempDir()
	write(t, root, factoryadapter.LocksPath, `{"locks": [{"path": "one/go.mod"}]}`)
	write(t, root, "one/go.mod", "module one")

	_, err := factoryadapter.Read(t.Context(), fsadapter.New(), refuses, root, nil)
	require.ErrorIs(t, err, errBoom)
	require.ErrorContains(t, err, "comparing one/go.mod with git")

	atTheRoot := t.TempDir()
	write(t, atTheRoot, "forge-ci.yaml", "name: one")

	_, err = factoryadapter.Read(t.Context(), fsadapter.New(), refuses, atTheRoot, []string{"one"})
	require.ErrorIs(t, err, errBoom)
}

func TestAWorkspaceOfAFactoryWithoutTheNamesOfItsMembersIsRefusedWithTheCommand(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"forge-factory.yaml":         "name: one",
		factoryadapter.GeneratedPath: `{"files": []}`,
	} {
		root := t.TempDir()
		write(t, root, name, content)

		_, err := factoryadapter.Read(t.Context(), fsadapter.New(), committed{}.show(root), root, []string{"one"})
		require.ErrorIs(t, err, factoryadapter.ErrNoMembers)
		require.ErrorContains(t, err, "forge-factory sync")
	}
}

func TestTheMembersOfTheFactoryAndTheRepositoriesOfThePipelineAreNamedOnce(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, factoryadapter.GeneratedPath, `{"members": ["two", "one"], "files": []}`)

	require.Equal(t, []string{"one", "three", "two"}, read(t, root, committed{}, "three", "one").Members)
}

func TestTheRecordHoldsTheDigestOfEachLockFileAndEachFileAtTheRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, factoryadapter.GeneratedPath, `{"members": ["one"], "files": [
		{"path": "go.work"},
		{"path": ".forge/engines.yaml"},
		{"path": "one/generated.go", "sha256": "`+digestOf("package one")+`"}
	]}`)
	write(t, root, factoryadapter.LocksPath, `{"locks": [
		{"path": "Cargo.lock"},
		{"path": "one/go.sum", "sha256": "`+digestOf("a lock")+`"},
		{"path": "one/not-there.lock"}
	]}`)

	want := map[string]string{}

	for name, content := range map[string]string{
		"go.work": "use one", "Cargo.lock": "a lock of the workspace", "one/go.sum": "a lock",
		"forge-ci.yaml": "name: one", "forge-factory.yaml": "name: one",
		".forge/engines.yaml": "engines", ".forge/toolchain-image": "an image with its version",
	} {
		write(t, root, name, content)
		want[name] = digestOf(content)
	}

	write(t, root, ".forge/env", "a path of this machine")
	write(t, root, "one/generated.go", "package one")
	write(t, root, "FOLLOWUP.md", "no build reads this file")
	require.Equal(t, want, read(t, root, committed{}).Files)

	write(t, root, "Cargo.lock", "another version of a library")
	want["Cargo.lock"] = digestOf("another version of a library")
	require.Equal(t, want, read(t, root, committed{}).Files)

	require.NoError(t, os.Remove(filepath.Join(root, "Cargo.lock")))
	delete(want, "Cargo.lock")
	require.Equal(t, want, read(t, root, committed{}).Files)
}
