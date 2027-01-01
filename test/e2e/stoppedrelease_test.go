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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactdircontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/registrytypes"
	"github.com/stretchr/testify/require"
)

type stoppedRelease struct {
	fake               *releaseFake
	root, repo, origin string
}

func (s stoppedRelease) apply(t *testing.T) (string, error) {
	t.Helper()

	return run(t, s.root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".")
}

func (s stoppedRelease) commits(t *testing.T, subject string) {
	t.Helper()

	require.NoError(t, os.WriteFile(filepath.Join(s.repo, "README.md"), []byte(subject), 0o600))
	mustRun(t, s.repo, "git", "commit", "-am", subject)
	mustRun(t, s.repo, "git", "push", "origin", "main")
}

func (s stoppedRelease) tags(t *testing.T) []string {
	t.Helper()

	return strings.Fields(mustRun(t, s.origin, "git", "tag"))
}

func (s stoppedRelease) movesToAnotherMachine(t *testing.T) {
	t.Helper()

	require.NoError(t, os.RemoveAll(filepath.Join(s.root, artifactdircontroller.ArtifactDir)))
	require.NoError(t, os.RemoveAll(s.repo))
	mustRun(t, s.root, "git", "clone", s.origin, s.repo)
	require.NoError(t, os.WriteFile(filepath.Join(s.repo, ".envrc"), nil, 0o600))
}

func (s stoppedRelease) buildsOnAnotherMachine(t *testing.T, otherBytes string) {
	t.Helper()

	s.movesToAnotherMachine(t)
	require.NoError(t, os.WriteFile(filepath.Join(s.repo, ".git", "other-bytes"), []byte(otherBytes), 0o600))
}

var (
	beforeTheTags           = fault{request: "POST /repos/owner/demo-repo/releases"}
	afterTheTags            = fault{request: "PATCH /repos/owner/demo-repo/releases/"}
	afterTheReleaseIsPublic = fault{request: "PATCH /repos/owner/demo-repo/releases/", onlyLosesAnswer: true}
)

func releaseThatStops(t *testing.T, stop fault) stoppedRelease {
	t.Helper()

	s := stoppedRelease{fake: newReleaseFake(t)}
	s.root, s.repo, s.origin = releasingRepo(t, s.fake, "")
	s.commits(t, "fix: the door")

	s.fake.fault.Store(&stop)

	out, err := s.apply(t)
	require.Error(t, err, out)
	require.Contains(t, out, "the next run completes release v0.1.1 first")
	require.Contains(t, out, "forge-ci release --abandon v0.1.1")

	s.fake.fault.Store(nil)

	return s
}

func TestTheNextRunCompletesAStoppedReleaseUnderItsNumber(t *testing.T) {
	for name, stop := range map[string]fault{
		"before the tags": beforeTheTags, "after the tags": afterTheTags, "after the release is public": afterTheReleaseIsPublic,
	} {
		for _, onAnotherMachine := range []bool{false, true} {
			where := " on the same machine"
			if onAnotherMachine {
				where = " on another machine"
			}

			t.Run(name+where, func(t *testing.T) {
				s := releaseThatStops(t, stop)

				if onAnotherMachine {
					s.movesToAnotherMachine(t)
				}

				out, err := s.apply(t)
				require.NoError(t, err, out)
				require.Equal(t, "v0.1.1", s.fake.releases["owner/demo-repo"])
				require.Equal(t, []string{"v0.1.0", "v0.1.1"}, s.tags(t))
				require.Empty(t, s.fake.drafts, "the run finished the draft of the stopped run")

				s.commits(t, "fix: the window")

				out, err = s.apply(t)
				require.NoError(t, err, out)
				require.Equal(t, "v0.1.2", s.fake.releases["owner/demo-repo"], "a finished release holds nothing back")
			})
		}
	}
}

func TestNewerCommitsWaitUntilTheStoppedReleaseIsComplete(t *testing.T) {
	s := releaseThatStops(t, afterTheTags)
	stopped := strings.TrimSpace(mustRun(t, s.repo, "git", "rev-parse", "HEAD"))

	s.commits(t, "fix: the window")

	out, err := s.apply(t)
	require.Error(t, err, out)
	require.Contains(t, out, "forge-factory checkout ")
	require.Contains(t, out, "forge-ci release --abandon v0.1.1")
	require.Equal(t, "v0.1.0", s.fake.releases["owner/demo-repo"])

	mustRun(t, s.repo, "git", "switch", "--detach", stopped)

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Contains(t, out, "newer commits that wait for the next run: demo-repo 1, together 1")
	require.Equal(t, "v0.1.1", s.fake.releases["owner/demo-repo"])

	mustRun(t, s.repo, "git", "switch", "main")

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.2", s.fake.releases["owner/demo-repo"])
	require.Equal(t, []string{"v0.1.0", "v0.1.1", "v0.1.2"}, s.tags(t))
}

func TestTheSameCommitsGoOutUnderTheNextNumberAfterAPersonGaveAReleaseUp(t *testing.T) {
	for name, one := range map[string]struct {
		stop fault
		tags []string
	}{
		"before the tags": {stop: beforeTheTags, tags: []string{"v0.1.0", "v0.1.2"}},
		"after the tags":  {stop: afterTheTags, tags: []string{"v0.1.0", "v0.1.1", "v0.1.2"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := releaseThatStops(t, one.stop)

			out, err := run(t, s.root, "forge-ci", "release", "--abandon", "v0.1.1", "--root", "nowhere")
			require.Error(t, err, out)
			require.Contains(t, out, filepath.Join(s.root, "nowhere"))

			out = mustRun(t, s.root, "forge-ci", "release", "--abandon", "v0.1.1", "--config", "forge-ci.yaml", "--root", ".")
			require.Contains(t, out, "gave release v0.1.1 up")

			out, err = run(t, s.root, "forge-ci", "release", "--abandon", "v0.1.1", "--config", "forge-ci.yaml", "--root", ".")
			require.Error(t, err, out)

			out, err = s.apply(t)
			require.NoError(t, err, out)
			require.Equal(t, "v0.1.2", s.fake.releases["owner/demo-repo"])
			require.Equal(t, one.tags, s.tags(t))
		})
	}
}

func TestAPublicReleaseKeepsItsFilesWhenTheNextRunBuildsOtherBytes(t *testing.T) {
	s := releaseThatStops(t, afterTheReleaseIsPublic)
	public := s.fake.filesOf("owner/demo-repo/v0.1.1")

	s.buildsOnAnotherMachine(t, " with other bytes")

	out, err := s.apply(t)
	require.Error(t, err, out)
	require.Contains(t, out, "demo-tool_linux_amd64: the release holds the digest")
	require.Equal(t, public, s.fake.filesOf("owner/demo-repo/v0.1.1"))

	s.buildsOnAnotherMachine(t, "")

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, public, s.fake.filesOf("owner/demo-repo/v0.1.1"))
}

func TestARunThatBuildsOtherBytesPublishesNothingMoreWhenOnePartOfTheReleaseIsPublic(t *testing.T) {
	s := stoppedRelease{fake: newReleaseFake(t)}
	s.root, s.repo, s.origin = releasingRepo(t, s.fake, "")

	pipeline, err := os.ReadFile(filepath.Join(s.root, "forge-ci.yaml"))
	require.NoError(t, err)

	first := strings.Index(string(pipeline), "  - alias: publish\n")
	last := strings.Index(string(pipeline), "state: ci-state\n")
	mirror := strings.NewReplacer("alias: publish", "alias: mirror", "owner/demo-repo", "owner/mirror").Replace(string(pipeline)[first:last])

	require.NoError(t, os.WriteFile(filepath.Join(s.root, "forge-ci.yaml"), []byte(string(pipeline)[:last]+mirror+string(pipeline)[last:]+`  - name: mirror
    promotion: all-pass
    substages:
      - name: publish
        engine: mirror
        uses:
          - build/default
`), 0o600))
	mustRun(t, s.root, "forge-ci", "bootstrap", "--config", "forge-ci.yaml", "--root", ".")

	s.commits(t, "fix: the door")

	s.fake.fault.Store(&fault{request: "POST /repos/owner/mirror/releases"})

	out, err := s.apply(t)
	require.Error(t, err, out)
	require.Equal(t, "v0.1.1", s.fake.releases["owner/demo-repo"])

	s.fake.fault.Store(nil)

	s.buildsOnAnotherMachine(t, " with other bytes")

	out, err = s.apply(t)
	require.Error(t, err, out)
	require.Contains(t, out, "a public version never changes")
	require.Empty(t, s.fake.releases["owner/mirror"], "the second part never gets files that differ from the first part")
	require.Empty(t, s.fake.drafts)

	s.buildsOnAnotherMachine(t, "")

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.1", s.fake.releases["owner/mirror"])
}

func (s stoppedRelease) commitAndEvaluate(t *testing.T, subject string) (commit, revision string) {
	t.Helper()

	s.commits(t, subject)
	out := mustRun(t, s.root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".", "--phase", "evaluate")

	return strings.TrimSpace(mustRun(t, s.repo, "git", "rev-parse", "HEAD")), revisionFrom(t, out)
}

func (s stoppedRelease) startsAgain(t *testing.T, commit, revision string) (string, error) {
	t.Helper()

	mustRun(t, s.repo, "git", "switch", "--detach", commit)
	defer mustRun(t, s.repo, "git", "switch", "main")

	return run(t, s.root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".", "--phase", "stages", "--revision", revision)
}

func (s stoppedRelease) latest(t *testing.T) string {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(s.root, "state", "releases", "latest*"))
	require.NoError(t, err)
	require.Len(t, found, 1)

	content, err := os.ReadFile(found[0])
	require.NoError(t, err)

	return string(content)
}

func TestAnOlderRunThatStartsAgainNeverTakesTheNumberOfANewerRun(t *testing.T) {
	for name, one := range map[string]struct {
		newerRunStops bool
		public        string
	}{
		"the newer run released the number":             {public: "v0.1.1"},
		"the newer run is in the middle of its release": {newerRunStops: true, public: "v0.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			s := stoppedRelease{fake: newReleaseFake(t)}
			s.root, s.repo, s.origin = releasingRepo(t, s.fake, "")

			olderCommit, olderRevision := s.commitAndEvaluate(t, "fix: the door")
			_, newerRevision := s.commitAndEvaluate(t, "fix: the window")

			if one.newerRunStops {
				s.fake.fault.Store(&afterTheTags)
			}

			out, err := s.apply(t)
			require.Equal(t, one.newerRunStops, err != nil, out)
			s.fake.fault.Store(nil)

			before, tags := s.latest(t), s.tags(t)

			out, err = s.startsAgain(t, olderCommit, olderRevision)
			require.Error(t, err, out)
			require.Contains(t, out, "release v0.1.1: another revision has this number")
			require.Contains(t, out, "revision "+newerRevision+" has it, so revision "+olderRevision+" publishes nothing")
			require.NotContains(t, out, "--abandon", "nobody may give up the release of the newer run")
			require.Equal(t, before, s.latest(t))
			require.Equal(t, tags, s.tags(t))
			require.Equal(t, one.public, s.fake.releases["owner/demo-repo"])

			if one.newerRunStops {
				out, err = s.apply(t)
				require.NoError(t, err, out)
				require.Equal(t, "v0.1.1", s.fake.releases["owner/demo-repo"])
			}

			s.commits(t, "fix: the roof")

			out, err = s.apply(t)
			require.NoError(t, err, out)
			require.Equal(t, "v0.1.2", s.fake.releases["owner/demo-repo"], "the next release needs no help")
		})
	}
}

func TestAnOlderRunWhoseOwnReleaseIsCompleteChangesNothingWhenItStartsAgain(t *testing.T) {
	s := stoppedRelease{fake: newReleaseFake(t)}
	s.root, s.repo, s.origin = releasingRepo(t, s.fake, "")

	olderCommit, olderRevision := s.commitAndEvaluate(t, "fix: the door")

	s.fake.fault.Store(&afterTheTags)

	out, err := s.startsAgain(t, olderCommit, olderRevision)
	require.Error(t, err, out)
	s.fake.fault.Store(nil)

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.1", s.fake.releases["owner/demo-repo"])

	s.commits(t, "fix: the window")

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.2", s.fake.releases["owner/demo-repo"])

	before, public := s.latest(t), s.fake.filesOf("owner/demo-repo/v0.1.1")

	out, err = s.startsAgain(t, olderCommit, olderRevision)
	require.NoError(t, err, out)
	require.Equal(t, before, s.latest(t))

	s.buildsOnAnotherMachine(t, " with other bytes")

	out, err = s.startsAgain(t, olderCommit, olderRevision)
	require.Error(t, err, out)
	require.Contains(t, out, "release v0.1.1 is complete")
	require.NotContains(t, out, "--abandon")
	require.Equal(t, before, s.latest(t))
	require.Equal(t, public, s.fake.filesOf("owner/demo-repo/v0.1.1"))

	s.buildsOnAnotherMachine(t, "")
	s.commits(t, "fix: the roof")

	out, err = s.apply(t)
	require.NoError(t, err, out)
	require.Equal(t, "v0.1.3", s.fake.releases["owner/demo-repo"], "the next release needs no help")
}

const toolchainHome = "forge-self-factory"

func toolchainPipelineYAML(root, statePath, apiBaseURL string) string {
	pipeline, _, _ := strings.Cut(releasePipelineYAML(root, statePath, apiBaseURL), "targets:\n")

	return strings.NewReplacer(
		"      assets: [\"demo-repo/build/dist/extra-tool_linux_*\"]\n", "",
		"owner/demo-repo", "alexandremahdhaoui/"+toolchainHome,
		"demo-repo", toolchainHome,
		"    spec:\n      watch: ", `    spec:
      workflows:
        - name: ci
          signature:
            stage: build
            registrySigningKeySecret: KEY
      watch: `,
	).Replace(pipeline) + `targets:
  - alias: build-program
    binary: forge
    args:
      - build
      - demo-tool
    in:
      - forge-self-factory
  - alias: build-image
    binary: forge
    args:
      - build
      - image-tool
    in:
      - forge-self-factory
stages:
  - name: build
    promotion: all-pass
    substages:
      - name: programs
        engine: here
        targets:
          - build-program
      - name: image
        engine: here
        needs:
          - programs
        targets:
          - build-image
      - name: registry
        engine: publish
        uses: []
        needs:
          - programs
          - image
  - name: release
    promotion: all-pass
    substages:
      - name: publish
        engine: publish
        uses:
          - build/programs
`
}

func toolchainForgeYAML() string {
	head, afterName, _ := strings.Cut(releaseForgeYAML, "  - name: demo-tool\n")
	entry, _, _ := strings.Cut(afterName, "\ntest:\n")
	entry = "  - name: demo-tool\n" + entry

	return head + entry + strings.ReplaceAll(entry, "demo-tool", "image-tool")
}

func (s stoppedRelease) registryAfter(t *testing.T, stage, revision string) (names []string, out string, err error) {
	t.Helper()

	out, err = run(t, s.root, "forge-ci", "apply", "--config", "forge-ci.yaml", "--root", ".", "--phase", "stages", "--stage", stage, "--revision", revision)

	content, errOfRead := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(citypes.RegistryFile)))
	require.NoError(t, errOfRead, out)

	var index registrytypes.Index
	require.NoError(t, json.Unmarshal(content, &index))
	require.Equal(t, revision, index.Revision)

	for _, tool := range index.Tools {
		names = append(names, tool.Name)
	}

	return names, out, err
}

func TestAStoppedToolchainReleaseSignsAndPublishesTheSameProgramsInEveryRun(t *testing.T) {
	s := stoppedRelease{fake: newReleaseFake(t), root: allowedRoot(t)}
	s.repo = filepath.Join(s.root, toolchainHome)
	s.origin = filepath.Join(s.root, "remotes", toolchainHome+".git")

	require.NoError(t, os.MkdirAll(s.repo, 0o750))
	require.NoError(t, os.MkdirAll(s.origin, 0o750))
	mustRun(t, s.origin, "git", "init", "--bare", "-b", "main")
	mustRun(t, s.repo, "git", "init", "-b", "main")
	mustRun(t, s.repo, "git", "remote", "add", "origin", s.origin)

	for name, content := range map[string]string{
		"forge.yaml": toolchainForgeYAML(), ".envrc": "", ".gitignore": "/.forge/\n.envrc\n/build/\n", "README.md": "one",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(s.repo, name), []byte(content), 0o600))
	}

	mustRun(t, s.repo, "git", "add", ".")
	mustRun(t, s.repo, "git", "commit", "-m", "feat: first")
	mustRun(t, s.repo, "git", "tag", "v0.74.0")
	require.NoError(t, os.WriteFile(filepath.Join(s.root, "forge-ci.yaml"),
		[]byte(toolchainPipelineYAML(s.root, filepath.Join(s.root, "state"), s.fake.server.URL)), 0o600))
	mustRun(t, s.root, "forge-ci", "bootstrap", "--config", "forge-ci.yaml", "--root", ".")

	commit, revision := s.commitAndEvaluate(t, "fix: the door")
	s.signsAndPublishesOnlyTheDemoTool(t, revision)

	_, next := s.commitAndEvaluate(t, "fix: the window")
	require.Equal(t, revision, next, "the next run completes the stopped revision")

	s.movesToAnotherMachine(t)
	mustRun(t, s.repo, "git", "switch", "--detach", commit)
	s.signsAndPublishesOnlyTheDemoTool(t, revision)
}

func (s stoppedRelease) signsAndPublishesOnlyTheDemoTool(t *testing.T, revision string) {
	t.Helper()

	signed, out, err := s.registryAfter(t, "build", revision)
	require.NoError(t, err, out)
	require.Equal(t, []string{"demo-tool"}, signed)

	published, out, err := s.registryAfter(t, "release", revision)
	require.Error(t, err, out)
	require.Contains(t, out, "missing index.json.sig")
	require.Equal(t, signed, published)

	signature := filepath.Join(s.root, filepath.FromSlash(citypes.RegistryFile)) + ".sig"
	require.NoError(t, os.WriteFile(signature, []byte("no test holds the private key"), 0o600))

	_, out, err = s.registryAfter(t, "release", revision)
	require.Error(t, err, out)
	require.Contains(t, out, "bad signature")
	require.Contains(t, out, "the next run completes release v0.74.1 first")
}
