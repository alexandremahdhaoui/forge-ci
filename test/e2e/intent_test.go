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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func releasingRepo(t *testing.T, fake *releaseFake, versioning string) (root, repo, origin string) {
	t.Helper()

	root = allowedRoot(t)
	repo = filepath.Join(root, "demo-repo")
	statePath := filepath.Join(root, "state")

	require.NoError(t, os.MkdirAll(repo, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "forge.yaml"), []byte(releaseForgeYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".envrc"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"),
		[]byte("/.forge/\n.envrc\n/build/\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("one"), 0o600))

	mustRun(t, repo, "git", "init", "-b", "main")
	mustRun(t, repo, "git", "config", "user.email", "e2e@example.com")
	mustRun(t, repo, "git", "config", "user.name", "e2e")
	mustRun(t, repo, "git", "add", ".")
	mustRun(t, repo, "git", "commit", "-m", "feat: first")

	origin = filepath.Join(root, "remotes", "owner", "demo-repo.git")
	require.NoError(t, os.MkdirAll(origin, 0o750))
	mustRun(t, origin, "git", "init", "--bare")
	mustRun(t, origin, "git", "symbolic-ref", "HEAD", "refs/heads/main")
	mustRun(t, repo, "git", "remote", "add", "origin", origin)
	mustRun(t, repo, "git", "push", "origin", "main")

	yaml := strings.Replace(releasePipelineYAML(root, statePath, fake.server.URL), "name: demo\n", "name: demo\n"+versioning, 1)
	require.NoError(t, os.WriteFile(filepath.Join(root, "forge-ci.yaml"), []byte(yaml), 0o600))

	mustRun(t, root, "forge-ci", "bootstrap", "--config", "forge-ci.yaml", "--root", ".")
	mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Equal(t, "v0.1.0", fake.releases["owner/demo-repo"])

	return root, repo, origin
}

func TestARerunOfAReleasedRevisionReusesItsVersionAndConverges(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, "")

	require.NoError(t, os.RemoveAll(repo))
	mustRun(t, root, "git", "clone", origin, "demo-repo")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".envrc"), nil, 0o600))
	require.Contains(t, mustRun(t, repo, "git", "tag"), "v0.1.0", "this clone carries the tag, or the test proves nothing")

	out := mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.NotContains(t, out, "skipped:", "a rerun finishes what the last run started")
	require.NotContains(t, out, "v0.1.1", "the version is read from the record, never derived again")

	require.Equal(t, []string{"v0.1.0"}, strings.Fields(mustRun(t, origin, "git", "tag")))
	require.Equal(t, "v0.1.0", fake.releases["owner/demo-repo"])
	require.Empty(t, fake.drafts, "the existing release was adopted, not drafted again")
}

func TestADocsOnlyCommitSkipsBeforeAnyBuildAndTheNextFixReleases(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, `versioning:
  strategy: semantic
  semantic:
    patch: ["fix:"]
    ignore: ["docs:"]
`)

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("two"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "docs: explain the door")

	out := mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Contains(t, out, `skipped: Nothing to release. 1 commit since v0.1.0, and it is a kind that never releases: "docs: explain the door" in demo-repo.`)
	require.NotContains(t, out, "stage build", "a skipped run builds nothing")
	require.Equal(t, []string{"v0.1.0"}, strings.Fields(mustRun(t, origin, "git", "tag")))

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("three"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "fix: the door")

	out = mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Contains(t, out, "stage build")
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
	require.ElementsMatch(t, []string{"v0.1.0", "v0.1.1"}, strings.Fields(mustRun(t, origin, "git", "tag")))
}

func TestAnUnclaimedSubjectFailsFast(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, `versioning:
  strategy: semantic
  semantic:
    minor: ["feat:"]
    patch: ["fix:"]
    ignore: ["docs:"]
    unmatched: error
`)

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("two"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "pushed from the train")

	out, err := run(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Error(t, err)
	require.Contains(t, out, "pushed from the train")
	require.NotContains(t, out, "stage build")
	require.Equal(t, []string{"v0.1.0"}, strings.Fields(mustRun(t, origin, "git", "tag")))

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("three"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "docs: say it properly")

	out = mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Contains(t, out, "stage build")
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
}

func TestThePhasesReachTheSameReleaseAsOneApply(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, "")

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("two"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "fix: the door")

	out := mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".", "--phase", "self-reconcile")
	require.True(t, strings.HasSuffix(strings.TrimSpace(out), "self-reconcile: converged"), out)

	out = mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".", "--phase", "evaluate")
	require.True(t, strings.HasSuffix(strings.TrimSpace(out), "evaluate: proceed"), out)
	require.Contains(t, out, "Release v0.1.1 (patch).")

	out = mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".",
		"--phase", "stages", "--stage", "build")
	require.Contains(t, out, "stage build")
	require.Equal(t, "v0.1.0", fake.releases["owner/demo-repo"], "the build stage releases nothing")

	removeBuilt(t, repo)

	mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".",
		"--phase", "stages", "--stage", "release")
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
	require.ElementsMatch(t, []string{"v0.1.0", "v0.1.1"}, strings.Fields(mustRun(t, origin, "git", "tag")))
	require.Contains(t, string(fake.assets["demo-tool_linux_amd64"]), "demo-tool works")
}

func TestTheStageJobsReachTheSameReleaseAsOneApply(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, "")

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("two"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "fix: the door")

	apply := func(args ...string) (string, error) {
		return run(t, root, "forge-ci", append([]string{"apply", "--config", "forge-ci.yaml", "--root", "."}, args...)...)
	}

	_, err := apply("--phase", "self-reconcile")
	require.NoError(t, err)

	_, err = apply("--phase", "evaluate")
	require.NoError(t, err)

	out, err := apply("--phase", "stages", "--stage", "release", "--substage", "publish")
	require.Error(t, err, "a job of the stage after one nothing ran is refused")
	require.Contains(t, out, `substage "default"`)
	require.Equal(t, "v0.1.0", fake.releases["owner/demo-repo"], "a refused job releases nothing")

	out, err = apply("--phase", "stages", "--stage", "build", "--substage", "default")
	require.NoError(t, err, out)
	require.Contains(t, out, "stage build")

	removeBuilt(t, repo)

	_, err = apply("--phase", "stages", "--stage", "release", "--substage", "publish")
	require.NoError(t, err)
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
	require.ElementsMatch(t, []string{"v0.1.0", "v0.1.1"}, strings.Fields(mustRun(t, origin, "git", "tag")))
	require.Contains(t, string(fake.assets["demo-tool_linux_amd64"]), "demo-tool works")
}

func TestAPhaseCarriesOnAfterAStageMovedAPipelineRepo(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, "")

	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("two"), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "fix: the door")

	apply := func(args ...string) (string, error) {
		return run(t, root, "forge-ci", append([]string{"apply", "--config", "forge-ci.yaml", "--root", "."}, args...)...)
	}

	_, err := apply("--phase", "self-reconcile")
	require.NoError(t, err)

	out, err := apply("--phase", "evaluate")
	require.NoError(t, err, out)

	revision := revisionFrom(t, out)

	out, err = apply("--phase", "stages", "--stage", "build")
	require.NoError(t, err, out)

	evaluated := strings.TrimSpace(mustRun(t, repo, "git", "rev-parse", "HEAD"))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "published.txt"), []byte("catalog"), 0o600))
	mustRun(t, repo, "git", "add", "published.txt")
	mustRun(t, repo, "git", "commit", "-m", "forge-ci: publish")

	out, err = apply("--phase", "stages", "--stage", "release")
	require.Error(t, err, "without the revision, the stage looks for a record nothing wrote")
	require.Contains(t, out, "no evaluation recorded")

	out, err = apply("--phase", "stages", "--stage", "release", "--revision", revision)
	require.Error(t, err, "the disk holds the commit of the stage and not the evaluated one")
	require.Contains(t, out, "demo-repo: the revision holds "+evaluated)
	require.Contains(t, out, "run: forge-factory checkout "+revision)
	require.Equal(t, "v0.1.0", fake.releases["owner/demo-repo"], "a refused stage releases nothing")

	mustRun(t, repo, "git", "switch", "--detach", evaluated)

	out, err = apply("--phase", "stages", "--stage", "release", "--revision", revision)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
	require.ElementsMatch(t, []string{"v0.1.0", "v0.1.1"}, strings.Fields(mustRun(t, origin, "git", "tag")))
	require.Equal(t, evaluated, strings.TrimSpace(mustRun(t, origin, "git", "rev-parse", "v0.1.1^{commit}")))
}

func revisionFrom(t *testing.T, report string) string {
	t.Helper()

	for _, line := range strings.Split(report, "\n") {
		if rest, ok := strings.CutPrefix(line, "revision "); ok {
			return strings.TrimSpace(rest)
		}
	}

	t.Fatalf("no revision line in the report:\n%s", report)

	return ""
}

func removeBuilt(t *testing.T, repo string) {
	t.Helper()

	built, err := filepath.Glob(filepath.Join(repo, "build", "dist", "demo-tool*"))
	require.NoError(t, err)
	require.NotEmpty(t, built)

	for _, f := range built {
		require.NoError(t, os.Remove(f))
	}
}

func TestOneRunReleasesItsEvaluatedCommitAlthoughAStageCommitsIntoAPipelineRepo(t *testing.T) {
	fake := newReleaseFake(t)
	root, repo, origin := releasingRepo(t, fake, "")

	commits := strings.Replace(releaseForgeYAML, `args: ["-c", "true"]`,
		`args: ["-c", "echo catalog > published.txt && git add published.txt && git commit -qm 'forge-ci: publish'"]`, 1)
	require.NotEqual(t, releaseForgeYAML, commits)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "forge.yaml"), []byte(commits), 0o600))
	mustRun(t, repo, "git", "commit", "-am", "fix: the door")
	evaluated := strings.TrimSpace(mustRun(t, repo, "git", "rev-parse", "HEAD"))

	mustRun(t, root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
	require.Equal(t, evaluated, strings.TrimSpace(mustRun(t, repo, "git", "rev-parse", "HEAD~1")), "the stage added one commit")
	require.Equal(t, "v0.1.1", fake.releases["owner/demo-repo"])
	require.Equal(t, evaluated, strings.TrimSpace(mustRun(t, origin, "git", "rev-parse", "v0.1.1^{commit}")))
}
