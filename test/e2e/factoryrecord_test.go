//go:build e2e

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

package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const factoryYAML = `version: "1"
name: demo

repos:
  - name: demo-repo
    url: git@github.com:x/demo-repo.git
    languages:
      - go

dependencies:
  go:
    sigs.k8s.io/yaml: v1.6.0

engines:
  - alias: go
    engine: forge://factory-lang-go
`

const goModOfAnOlderVersion = `module example.com/demo

go 1.26

require sigs.k8s.io/yaml v1.5.0
`

const goSource = `package main

import "sigs.k8s.io/yaml"

func main() {
	if _, err := yaml.Marshal("a"); err != nil {
		panic(err)
	}
}
`

func buildTheFactoryOfTheWorkspace(t *testing.T) {
	t.Helper()

	factory := filepath.Join(filepath.Dir(repoRoot()), "forge-factory")
	require.DirExists(t, factory, "this test needs the checkout of forge-factory beside forge-ci")

	build := exec.CommandContext(t.Context(), "go", "build", "-ldflags", "-X main.version=test",
		"-o", binDir, "./cmd/forge-factory", "./cmd/factory-lang-go")
	build.Dir = factory

	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestTheFilesThatTheRealFactoryWritesDoNotMakeARevisionDirty(t *testing.T) {
	buildTheFactoryOfTheWorkspace(t)

	root, statePath := bareWorkspace(t, "true")
	config := filepath.Join(root, "forge-ci.yaml")
	repo := filepath.Join(root, "demo-repo")

	forgeFile, err := os.ReadFile(filepath.Join(repo, "forge.yaml"))
	require.NoError(t, err)

	for name, content := range map[string]string{
		"forge.yaml": string(forgeFile) + "\nfactory:\n  module: example.com/demo\n  goVersion: \"1.26\"\n",
		"go.mod":     goModOfAnOlderVersion,
		"go.sum":     "",
		"main.go":    goSource,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600))
	}

	mustRun(t, repo, "git", "add", ".")
	mustRun(t, repo, "git", "commit", "-m", "a member with an older version")
	require.NoError(t, os.WriteFile(filepath.Join(root, "forge-factory.yaml"), []byte(factoryYAML), 0o600))
	commitTheSourcesOfTheFilesAtTheRoot(t, root, repo, "forge-ci.yaml", "forge-factory.yaml")

	mustRun(t, root, "forge-factory", "sync")
	mustRun(t, repo, "git", "add", ".gitignore")
	mustRun(t, repo, "git", "commit", "-m", "the paths that the factory ignores")

	changed := mustRun(t, repo, "git", "status", "--porcelain")
	require.Contains(t, changed, " M go.mod")
	require.Contains(t, changed, " M go.sum")

	mustRun(t, root, "forge-ci", "bootstrap", "--config", config)
	mustRun(t, root, "forge-ci", "apply", "--config", config)

	ids := revisionIDs(t, statePath)
	require.Len(t, ids, 1)
	require.NotContains(t, ids[0], "-dirty", mustRun(t, repo, "git", "status", "--porcelain"))

	for _, name := range []string{"go.mod", "go.sum"} {
		written, err := os.ReadFile(filepath.Join(repo, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), append(written, "\n// a person\n"...), 0o600))

		out, _ := run(t, root, "forge-ci", "apply", "--config", config)
		require.Contains(t, out, "demo-repo/"+name+": the file changed since the lock resolved it")
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), written, 0o600))
	}

	goMod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "go.mod"),
		append(goMod, "\nreplace github.com/spf13/pflag => ../another\n"...), 0o600))

	lockTwiceAndStayDirty := func(because string) {
		t.Helper()

		for range 2 {
			mustRun(t, root, "forge-factory", "lock", "--offline")

			out, _ := run(t, root, "forge-ci", "apply", "--config", config)
			require.Contains(t, out, "-dirty", because)
		}
	}

	lockTwiceAndStayDirty("a lock does not turn the change of a person into its own")

	mustRun(t, repo, "git", "commit", "-m", "the line of a person", "go.mod")
	mustRun(t, root, "forge-factory", "lock", "--offline")

	out, _ := run(t, root, "forge-ci", "apply", "--config", config)
	require.NotContains(t, out, "-dirty", "git holds the line now")

	mustRun(t, repo, "git", "update-ref", "HEAD", "HEAD~1")
	lockTwiceAndStayDirty("git lost the commit, and the line is still there")

	contentOfGit := mustRun(t, repo, "git", "show", "HEAD:go.mod")
	require.Contains(t, contentOfGit, "v1.5.0")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "go.mod"), []byte(contentOfGit), 0o600))
	mustRun(t, root, "forge-factory", "sync")

	written, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	require.NoError(t, err)
	require.Contains(t, string(written), "v1.6.0")

	out, _ = run(t, root, "forge-ci", "apply", "--config", config)
	require.NotContains(t, out, "-dirty", "a person who follows the advice of the refusal gets a clean revision")
}

func TestARealFactoryNamesAGoModThatGitIgnoresAndThatAPersonWrote(t *testing.T) {
	buildTheFactoryOfTheWorkspace(t)

	root, _ := bareWorkspace(t, "true")
	config := filepath.Join(root, "forge-ci.yaml")
	repo := filepath.Join(root, "demo-repo")

	forgeFile, err := os.ReadFile(filepath.Join(repo, "forge.yaml"))
	require.NoError(t, err)

	for name, content := range map[string]string{
		"forge.yaml": string(forgeFile) + "\nfactory:\n  module: example.com/demo\n  goVersion: \"1.26\"\n",
		"main.go":    goSource,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600))
	}

	require.NoError(t, os.WriteFile(filepath.Join(root, "forge-factory.yaml"), []byte(factoryYAML), 0o600))
	commitTheSourcesOfTheFilesAtTheRoot(t, root, repo, "forge-ci.yaml", "forge-factory.yaml")
	mustRun(t, root, "forge-factory", "sync")

	gitignore, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), append(gitignore, "\ngo.mod\ngo.sum\n"...), 0o600))
	mustRun(t, repo, "git", "add", ".")
	mustRun(t, repo, "git", "commit", "-m", "a member that ignores its generated files")
	mustRun(t, root, "forge-ci", "bootstrap", "--config", config)

	out := mustRun(t, root, "forge-ci", "apply", "--config", config)
	require.NotContains(t, out, "-dirty", "the factory wrote the new files, so their origin is known")

	goMod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "go.mod"),
		append(goMod, "\nreplace github.com/spf13/pflag => ../another\n"...), 0o600))

	for range 2 {
		require.Contains(t, mustRun(t, root, "forge-factory", "lock", "--offline"), "demo-repo/go.mod holds a content")

		out, _ := run(t, root, "forge-ci", "apply", "--config", config)
		require.Contains(t, out, "-dirty", "git does not show an ignored file, so forge-ci must")
	}
}
