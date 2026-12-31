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

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/artifactdircontroller"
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
	mustRun(t, s.root, "git", "clone", s.origin, "demo-repo")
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

			out := mustRun(t, s.root, "forge-ci", "release", "--abandon", "v0.1.1", "--config", "forge-ci.yaml", "--root", ".")
			require.Contains(t, out, "gave release v0.1.1 up")

			out, err := run(t, s.root, "forge-ci", "release", "--abandon", "v0.1.1", "--config", "forge-ci.yaml", "--root", ".")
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
