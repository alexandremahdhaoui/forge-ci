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

package gitadapter_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/execadaptermock"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

func ok(stdout string) execadapter.Result { return execadapter.Result{Stdout: stdout} }

func TestInitCreatesAMainBranch(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "init", "-b", "main").Return(ok(""), nil).Once()

	require.NoError(t, gitadapter.New(r).Init(context.Background(), "/repo"))
}

func TestCloneRunsFromNowhereInParticular(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "", "git", "clone", "git@x:y.git", "/repo").Return(ok(""), nil).Once()

	require.NoError(t, gitadapter.New(r).Clone(context.Background(), "git@x:y.git", "/repo"))
}

func TestIsRepoReadsTheExitCode(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "rev-parse", "--git-dir").Return(ok(".git"), nil).Once()

	yes, err := gitadapter.New(r).IsRepo(context.Background(), "/repo")
	require.NoError(t, err)
	require.True(t, yes)

	r2 := execadaptermock.NewMockRunner(t)
	r2.EXPECT().Run(mock.Anything, "/x", "git", "rev-parse", "--git-dir").
		Return(execadapter.Result{ExitCode: 128}, nil).Once()

	no, err := gitadapter.New(r2).IsRepo(context.Background(), "/x")
	require.NoError(t, err)
	require.False(t, no)
}

func TestIgnoresPathReadsTheCheckIgnoreExitCode(t *testing.T) {
	for code, ignored := range map[int]bool{0: true, 1: false} {
		r := execadaptermock.NewMockRunner(t)
		r.EXPECT().Run(mock.Anything, "/repo", "git", "check-ignore", "-q", ".envrc").
			Return(execadapter.Result{ExitCode: code}, nil).Once()

		got, err := gitadapter.New(r).IgnoresPath(context.Background(), "/repo", ".envrc")
		require.NoError(t, err)
		require.Equal(t, ignored, got)
	}
}

func TestIgnoresPathNamesTheDirOnAnyOtherExitAndOnABrokenRunner(t *testing.T) {
	failing := execadaptermock.NewMockRunner(t)
	failing.EXPECT().Run(mock.Anything, "/repo", "git", "check-ignore", "-q", ".envrc").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal: not a git repository\n"}, nil).Once()

	_, err := gitadapter.New(failing).IgnoresPath(context.Background(), "/repo", ".envrc")
	require.EqualError(t, err,
		"asking git in /repo whether it ignores .envrc: git exited 128: fatal: not a git repository")

	broken := execadaptermock.NewMockRunner(t)
	broken.EXPECT().Run(mock.Anything, "/repo", "git", "check-ignore", "-q", ".envrc").
		Return(execadapter.Result{}, errBoom).Once()

	_, err = gitadapter.New(broken).IgnoresPath(context.Background(), "/repo", ".envrc")
	require.ErrorIs(t, err, errBoom)
	require.Contains(t, err.Error(), "/repo")
}

func TestIsRepoReportsABrokenRunner(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, mock.Anything, "git", "rev-parse", "--git-dir").
		Return(execadapter.Result{}, errBoom).Once()

	_, err := gitadapter.New(r).IsRepo(context.Background(), "/repo")
	require.ErrorIs(t, err, errBoom)
}

func TestHeadSHAIsTrimmed(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "rev-parse", "HEAD").Return(ok("abc123\n"), nil).Once()

	sha, err := gitadapter.New(r).HeadSHA(context.Background(), "/repo")
	require.NoError(t, err)
	require.Equal(t, "abc123", sha)
}

func TestRemoteSHATakesTheFirstField(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "", "git", "ls-remote", "git@x:y.git", "refs/heads/main").
		Return(ok("abc123\trefs/heads/main\n"), nil).Once()

	sha, err := gitadapter.New(r).RemoteSHA(context.Background(), "git@x:y.git", "")
	require.NoError(t, err)
	require.Equal(t, "abc123", sha)
}

func TestRemoteSHAWithNoSuchRef(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "", "git", "ls-remote", "git@x:y.git", "refs/heads/nope").
		Return(ok(""), nil).Once()

	_, err := gitadapter.New(r).RemoteSHA(context.Background(), "git@x:y.git", "nope")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no such ref")
}

func TestAddAndCommit(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "add", ".").Return(ok(""), nil).Once()
	r.EXPECT().Run(mock.Anything, "/repo", "git", "var", "GIT_COMMITTER_IDENT").
		Return(ok("A Dev <dev@example.com> 1 +0000\n"), nil).Once()
	r.EXPECT().Run(mock.Anything, "/repo", "git", "commit", "-m", "ci: x").Return(ok(""), nil).Once()

	g := gitadapter.New(r)
	require.NoError(t, g.Add(context.Background(), "/repo", "."))
	require.NoError(t, g.Commit(context.Background(), "/repo", "ci: x"))
}

func TestCommitLeavesAnExistingIdentityAlone(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "var", "GIT_COMMITTER_IDENT").
		Return(ok("A Dev <dev@example.com> 1 +0000\n"), nil).Once()
	r.EXPECT().Run(mock.Anything, "/repo", "git", "commit", "-m", "ci: x").
		Return(ok(""), nil).Once()

	require.NoError(t, gitadapter.New(r).Commit(context.Background(), "/repo", "ci: x"))
}

func TestCommitSuppliesAnIdentityWhenTheHostHasNone(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "var", "GIT_COMMITTER_IDENT").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal: empty ident name"}, nil).Once()
	r.EXPECT().Run(mock.Anything, "/repo", "git",
		"-c", "user.name=Alexandre Mahdhaoui",
		"-c", "user.email=alexandre.mahdhaoui@gmail.com",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgsign=false",
		"commit", "-m", "ci: x").
		Return(ok(""), nil).Once()

	require.NoError(t, gitadapter.New(r).Commit(context.Background(), "/repo", "ci: x"))
}

func TestAnIgnoredRecordPathNamesTheGitignoreFix(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/state", "git", "add", "runs/abc/build/default.json").
		Return(execadapter.Result{
			ExitCode: 1,
			Stderr:   "The following paths are ignored by one of your .gitignore files:\nruns/abc/build\n",
		}, nil).Once()

	err := gitadapter.New(r).Add(context.Background(), "/state", "runs/abc/build/default.json")
	require.Error(t, err)
	require.Contains(t, err.Error(), "anchor output patterns to the repo root")
	require.Contains(t, err.Error(), "/build/, not build/")
}

func TestANonZeroGitExitCarriesStderr(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "rev-parse", "HEAD").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal: no commits yet\n"}, nil).Once()

	_, err := gitadapter.New(r).HeadSHA(context.Background(), "/repo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "reading HEAD of /repo")
	require.Contains(t, err.Error(), "fatal: no commits yet")
}

func TestABrokenRunnerIsWrappedWithWhatWasAttempted(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, mock.Anything, "git", "init", "-b", "main").
		Return(execadapter.Result{}, errBoom).Once()

	err := gitadapter.New(r).Init(context.Background(), "/repo")
	require.ErrorIs(t, err, errBoom)
	require.Contains(t, err.Error(), "initialising /repo")
}

func TestACleanWorktreeHashesToNothing(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".").Return(ok("\n"), nil).Once()

	got, err := gitadapter.New(r).WorktreeHash(context.Background(), "/repo")
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestADirtyWorktreeHashesItsContent(t *testing.T) {
	build := func(status, diff string) string {
		r := execadaptermock.NewMockRunner(t)
		r.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".").Return(ok(status), nil).Once()
		r.EXPECT().Run(mock.Anything, "/repo", "git", "diff", "HEAD", "--", ".").Return(ok(diff), nil).Once()
		r.EXPECT().Run(mock.Anything, "/repo", "git", "ls-files", "--others", "--exclude-standard", "-z", "--", ".").Return(ok(""), nil).Once()

		got, err := gitadapter.New(r).WorktreeHash(context.Background(), "/repo")
		require.NoError(t, err)
		require.Len(t, got, 12)

		return got
	}

	one := build(" M a.go\n", "-old\n+new\n")
	same := build(" M a.go\n", "-old\n+new\n")
	other := build(" M a.go\n", "-old\n+newer\n")

	require.Equal(t, one, same, "the same edit gives the same revision")
	require.NotEqual(t, one, other, "a different edit gives a different revision")
}

func TestWorktreeHashReportsBothFailures(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal\n"}, nil).Once()

	_, err := gitadapter.New(r).WorktreeHash(context.Background(), "/repo")
	require.Error(t, err)

	r2 := execadaptermock.NewMockRunner(t)
	r2.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".").Return(ok(" M a.go\n"), nil).Once()
	r2.EXPECT().Run(mock.Anything, "/repo", "git", "diff", "HEAD", "--", ".").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal\n"}, nil).Once()

	_, err = gitadapter.New(r2).WorktreeHash(context.Background(), "/repo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "reading uncommitted changes in /repo")

	r3 := execadaptermock.NewMockRunner(t)
	r3.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".").Return(ok("?? a.go\n"), nil).Twice()
	r3.EXPECT().Run(mock.Anything, "/repo", "git", "diff", "HEAD", "--", ".").Return(ok(""), nil).Twice()
	r3.EXPECT().Run(mock.Anything, "/repo", "git", "ls-files", "--others", "--exclude-standard", "-z", "--", ".").
		Return(execadapter.Result{ExitCode: 128, Stderr: "fatal\n"}, nil).Once()
	r3.EXPECT().Run(mock.Anything, "/repo", "git", "ls-files", "--others", "--exclude-standard", "-z", "--", ".").
		Return(ok("a.go\x00"), nil).Once()

	_, err = gitadapter.New(r3).WorktreeHash(context.Background(), "/repo")
	require.ErrorContains(t, err, "listing the files of /repo that git does not hold")

	_, err = gitadapter.New(r3).WorktreeHash(context.Background(), "/repo")
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorContains(t, err, "reading a.go in /repo")
}

func TestStagedIsTrueWhenTheIndexHoldsAnything(t *testing.T) {
	t.Parallel()

	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "diff", "--cached", "--name-only").
		Return(execadapter.Result{Stdout: "revisions/abc.json\n"}, nil)

	staged, err := gitadapter.New(r).Staged(context.Background(), "/repo")
	require.NoError(t, err)
	require.True(t, staged)

	r2 := execadaptermock.NewMockRunner(t)
	r2.EXPECT().Run(mock.Anything, "/repo", "git", "diff", "--cached", "--name-only").
		Return(execadapter.Result{Stdout: "\n"}, nil)

	clean, err := gitadapter.New(r2).Staged(context.Background(), "/repo")
	require.NoError(t, err)
	require.False(t, clean)
}

func TestLatestTagSkipsWhatTheVersionRuleCannotRead(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "tag", "--sort=-v:refname", "--list", "v[0-9]*").
		Return(ok("v1.2\nwip\nv0.44.4\nv0.44.3\n"), nil).Once()

	got, err := gitadapter.New(r).LatestTag(context.Background(), "/w/a", "")
	require.NoError(t, err)
	require.Equal(t, "v0.44.4", got)
}

func TestLatestTagReadsOnlyItsOwnPrefix(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "tag", "--sort=-v:refname", "--list", "forge-v[0-9]*").
		Return(ok("forge-v0.50.0\nforge-v0.49.0\n"), nil).Once()

	got, err := gitadapter.New(r).LatestTag(context.Background(), "/w/a", "forge")
	require.NoError(t, err)
	require.Equal(t, "v0.50.0", got, "the prefix is a namespace, not part of the version")
}

func TestLatestTagLeavesOutTheTagsThatTheCallerNames(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "tag", "--sort=-v:refname", "--list", "forge-v[0-9]*").
		Return(ok("forge-v0.51.0\nforge-v0.50.0\nforge-v0.49.0\n"), nil).Once()

	got, err := gitadapter.New(r).LatestTag(context.Background(), "/w/a", "forge", "v0.51.0", "v0.50.0")
	require.NoError(t, err)
	require.Equal(t, "v0.49.0", got)
}

func TestSubjectsSinceReadsTheWholeHistoryWhenTheTagIsUnknown(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "tag", "--list", "v0.49.0").
		Return(ok(""), nil).Once()
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "log", "--no-merges", "--format=%s").
		Return(ok("feat: one\nfix: two\n"), nil).Once()

	got, err := gitadapter.New(r).SubjectsSince(context.Background(), "/w/a", "v0.49.0")
	require.NoError(t, err)
	require.Equal(t, []string{"feat: one", "fix: two"}, got)
}

func TestSubjectsSinceReadsTheRangeWhenTheTagIsKnown(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "tag", "--list", "v0.49.0").
		Return(ok("v0.49.0\n"), nil).Once()
	r.EXPECT().Run(mock.Anything, "/w/a", "git", "log", "--no-merges", "--format=%s", "v0.49.0..HEAD").
		Return(ok("feat: only the new one\n"), nil).Once()

	got, err := gitadapter.New(r).SubjectsSince(context.Background(), "/w/a", "v0.49.0")
	require.NoError(t, err)
	require.Equal(t, []string{"feat: only the new one"}, got)
}

func TestCommitWorksOnAHostWithNoGitIdentityAtAll(t *testing.T) {
	dir := t.TempDir()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	for _, k := range []string{
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
	} {
		t.Setenv(k, "")
		require.NoError(t, os.Unsetenv(k))
	}

	g := gitadapter.New(execadapter.New())
	ctx := context.Background()

	run := func(args ...string) {
		t.Helper()

		res, err := execadapter.New().Run(ctx, dir, "git", args...)
		require.NoError(t, err)
		require.Zero(t, res.ExitCode, "git %v: %s", args, res.Stderr)
	}

	run("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "record.json"), []byte("{}\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "record.json"))

	bare, err := execadapter.New().Run(ctx, dir, "git", "commit", "-m", "bare")
	require.NoError(t, err)
	require.NotZero(t, bare.ExitCode, "a bare commit must fail with no identity, or this test proves nothing")
	require.Contains(t, bare.Stderr, "ident")

	require.NoError(t, g.Commit(ctx, dir, "ci: record"))

	sha, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)
	require.NotEmpty(t, sha)

	author, err := execadapter.New().Run(ctx, dir, "git", "log", "-1", "--format=%an <%ae>")
	require.NoError(t, err)
	require.Zero(t, author.ExitCode, author.Stderr)
	require.Contains(t, author.Stdout, "alexandre.mahdhaoui@gmail.com")
}

func stripIdentity(t *testing.T) {
	t.Helper()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	for _, k := range []string{
		"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
	} {
		t.Setenv(k, "")
		require.NoError(t, os.Unsetenv(k))
	}
}

func TestTagWorksOnAHostWithNoGitIdentityAtAll(t *testing.T) {
	dir := t.TempDir()

	stripIdentity(t)

	g := gitadapter.New(execadapter.New())
	ctx := context.Background()
	exec := execadapter.New()

	run := func(args ...string) {
		t.Helper()

		res, err := exec.Run(ctx, dir, "git", args...)
		require.NoError(t, err)
		require.Zero(t, res.ExitCode, "git %v: %s", args, res.Stderr)
	}

	run("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-file"), []byte("x\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a-file"))
	require.NoError(t, g.Commit(ctx, dir, "first"))

	sha, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	at, found, err := g.TagAt(ctx, dir, "v0.2.0")
	require.NoError(t, err)
	require.False(t, found)
	require.Empty(t, at)

	bare, err := exec.Run(ctx, dir, "git", "tag", "-m", "bare", "bare", sha)
	require.NoError(t, err)
	require.NotZero(t, bare.ExitCode, "a bare annotated tag must fail with no identity, or this test proves nothing")

	_ = g.Tag(ctx, dir, "v0.2.0", sha)

	at, found, err = g.TagAt(ctx, dir, "v0.2.0")
	require.NoError(t, err)
	require.True(t, found, "the annotated tag must exist; a missing identity is what stopped it before")

	require.Equal(t, sha, at)

	tagger, err := exec.Run(ctx, dir, "git", "for-each-ref", "--format=%(taggeremail)", "refs/tags/v0.2.0")
	require.NoError(t, err)
	require.Zero(t, tagger.ExitCode, tagger.Stderr)
	require.Contains(t, tagger.Stdout, "alexandre.mahdhaoui@gmail.com")
}

func TestTagRefusesToMoveOne(t *testing.T) {
	dir := t.TempDir()

	stripIdentity(t)

	g := gitadapter.New(execadapter.New())
	ctx := context.Background()

	res, err := execadapter.New().Run(ctx, dir, "git", "init", "-q")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-file"), []byte("x\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a-file"))
	require.NoError(t, g.Commit(ctx, dir, "first"))

	sha, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	require.NoError(t, g.Tag(ctx, dir, "v0.2.0", sha))

	require.NoError(t, g.Tag(ctx, dir, "v0.2.0", sha))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-file"), []byte("y\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a-file"))
	require.NoError(t, g.Commit(ctx, dir, "second"))

	moved, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	err = g.Tag(ctx, dir, "v0.2.0", moved)
	require.Error(t, err)
	require.Contains(t, err.Error(), "never moved")
}

func tagFixture(t *testing.T) (g *gitadapter.CLI, dir, sha string) {
	t.Helper()

	stripIdentity(t)

	ctx := context.Background()
	g = gitadapter.New(execadapter.New())
	exec := execadapter.New()
	dir = filepath.Join(t.TempDir(), "checkout")
	bare := filepath.Join(t.TempDir(), "origin.git")

	run := func(wd string, args ...string) {
		t.Helper()

		res, err := exec.Run(ctx, wd, "git", args...)
		require.NoError(t, err)
		require.Zero(t, res.ExitCode, "git %v: %s", args, res.Stderr)
	}

	run("", "init", "-q", "--bare", bare)
	run("", "init", "-q", "-b", "main", dir)
	run(dir, "remote", "add", "origin", bare)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-file"), []byte("x\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a-file"))
	require.NoError(t, g.Commit(ctx, dir, "first"))
	run(dir, "push", "-q", "origin", "main")

	sha, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	return g, dir, sha
}

func TestATagOnTheRemoteButNotInTheCheckoutConverges(t *testing.T) {
	g, dir, sha := tagFixture(t)
	ctx := context.Background()

	require.NoError(t, g.Tag(ctx, dir, "v0.9.0", sha))

	fresh := filepath.Join(t.TempDir(), "fresh")

	urlRes, err := execadapter.New().Run(ctx, dir, "git", "remote", "get-url", "origin")
	require.NoError(t, err)
	origin := strings.TrimSpace(urlRes.Stdout)

	cloneRes, err := execadapter.New().Run(ctx, "", "git", "clone", "-q", "--no-tags", origin, fresh)
	require.NoError(t, err)
	require.Zero(t, cloneRes.ExitCode, cloneRes.Stderr)

	_, found, err := g.TagAt(ctx, fresh, "v0.9.0")
	require.NoError(t, err)
	require.False(t, found, "the fixture must have no local tag, or this test proves nothing")

	require.NoError(t, g.Tag(ctx, fresh, "v0.9.0", sha))

	at, found, err := g.RemoteTagAt(ctx, fresh, "v0.9.0")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, sha, at)
}

func TestARemoteTagAtAnotherCommitRefuses(t *testing.T) {
	g, dir, sha := tagFixture(t)
	ctx := context.Background()

	require.NoError(t, g.Tag(ctx, dir, "v0.9.0", sha))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a-file"), []byte("y\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a-file"))
	require.NoError(t, g.Commit(ctx, dir, "second"))

	moved, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	res, err := execadapter.New().Run(ctx, dir, "git", "tag", "-d", "v0.9.0")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	err = g.Tag(ctx, dir, "v0.9.0", moved)
	require.Error(t, err)
	require.Contains(t, err.Error(), "never moved")
	require.Contains(t, err.Error(), "origin")
}

func TestAnUnreadableRemoteIsAnErrorNotAbsent(t *testing.T) {
	g, dir, sha := tagFixture(t)
	ctx := context.Background()

	res, err := execadapter.New().Run(ctx, dir, "git", "remote", "set-url", "origin",
		filepath.Join(t.TempDir(), "gone.git"))
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	_, _, err = g.RemoteTagAt(ctx, dir, "v0.9.0")
	require.Error(t, err)

	err = g.Tag(ctx, dir, "v0.9.0", sha)
	require.Error(t, err)

	_, found, tagErr := g.TagAt(ctx, dir, "v0.9.0")
	require.NoError(t, tagErr)
	require.False(t, found, "an unreadable remote must stop the tag before it is created")
}

func TestALeftoverLocalTagIsPushedNotRefused(t *testing.T) {
	g, dir, sha := tagFixture(t)
	ctx := context.Background()
	exec := execadapter.New()

	res, err := exec.Run(ctx, dir, "git",
		"-c", "user.name=t", "-c", "user.email=t@t", "tag", "-m", "v0.9.0", "v0.9.0", sha)
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	_, found, err := g.RemoteTagAt(ctx, dir, "v0.9.0")
	require.NoError(t, err)
	require.False(t, found, "the fixture's origin must lack the tag, or this proves nothing")

	require.NoError(t, g.Tag(ctx, dir, "v0.9.0", sha))

	at, found, err := g.RemoteTagAt(ctx, dir, "v0.9.0")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, sha, at)
}

func TestRemoteTagAtPeelsAnAnnotatedTag(t *testing.T) {
	g, dir, sha := tagFixture(t)
	ctx := context.Background()

	require.NoError(t, g.Tag(ctx, dir, "v0.9.0", sha))

	at, found, err := g.RemoteTagAt(ctx, dir, "v0.9.0")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, sha, at, "an annotated tag must answer the commit it wraps")
}

func TestPushSeparatesARejectionFromABreakage(t *testing.T) {
	stripIdentity(t)

	g := gitadapter.New(execadapter.New())
	ctx := context.Background()
	exec := execadapter.New()

	remote := filepath.Join(t.TempDir(), "origin.git")
	dir := t.TempDir()

	for _, args := range [][]string{
		{"init", "--bare", "-q", "-b", "main", remote},
	} {
		res, err := exec.Run(ctx, "", "git", args...)
		require.NoError(t, err)
		require.Zero(t, res.ExitCode, res.Stderr)
	}

	res, err := exec.Run(ctx, dir, "git", "init", "-q", "-b", "main")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	has, err := g.HasRemote(ctx, dir)
	require.NoError(t, err)
	require.False(t, has, "no origin yet, and that is not an error")

	res, err = exec.Run(ctx, dir, "git", "remote", "add", "origin", remote)
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	has, err = g.HasRemote(ctx, dir)
	require.NoError(t, err)
	require.True(t, has)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), []byte("1\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a"))
	require.NoError(t, g.Commit(ctx, dir, "first"))

	branch, err := g.Branch(ctx, dir)
	require.NoError(t, err)
	require.Equal(t, "main", branch)

	require.NoError(t, g.Push(ctx, dir, branch))

	other := t.TempDir()
	res, err = exec.Run(ctx, "", "git", "clone", "-q", remote, other)
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	require.NoError(t, os.WriteFile(filepath.Join(other, "b"), []byte("2\n"), 0o600))
	require.NoError(t, g.Add(ctx, other, "b"))
	require.NoError(t, g.Commit(ctx, other, "theirs"))
	require.NoError(t, g.Push(ctx, other, "main"))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "c"), []byte("3\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "c"))
	require.NoError(t, g.Commit(ctx, dir, "mine"))

	err = g.Push(ctx, dir, "main")
	require.ErrorIs(t, err, gitadapter.ErrRejected)
}

func TestBranchIsEmptyOnADetachedHead(t *testing.T) {
	stripIdentity(t)

	g := gitadapter.New(execadapter.New())
	ctx := context.Background()
	dir := t.TempDir()

	res, err := execadapter.New().Run(ctx, dir, "git", "init", "-q", "-b", "main")
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), []byte("1\n"), 0o600))
	require.NoError(t, g.Add(ctx, dir, "a"))
	require.NoError(t, g.Commit(ctx, dir, "first"))

	sha, err := g.HeadSHA(ctx, dir)
	require.NoError(t, err)

	res, err = execadapter.New().Run(ctx, dir, "git", "checkout", "-q", "--detach", sha)
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, res.Stderr)

	branch, err := g.Branch(ctx, dir)
	require.NoError(t, err)
	require.Empty(t, branch)
}

func TestWorktreeHashExcludesTheNamedPaths(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git",
		"status", "--porcelain", "--", ".", ":(exclude)a.mod", ":(exclude)b.sum").
		Return(ok("\n"), nil).Once()

	got, err := gitadapter.New(r).WorktreeHash(context.Background(), "/repo", "a.mod", "b.sum")
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestAnotherContentOfAFileThatGitDoesNotHoldIsAnotherWorktree(t *testing.T) {
	stripIdentity(t)

	g := gitadapter.New(execadapter.New())
	dir := t.TempDir()

	require.NoError(t, g.Init(t.Context(), dir))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored\n"), 0o600))
	require.NoError(t, g.Add(t.Context(), dir, ".gitignore"))
	require.NoError(t, g.Commit(t.Context(), dir, "first"))

	hash := func(exclude ...string) string {
		t.Helper()

		got, err := g.WorktreeHash(t.Context(), dir, exclude...)
		require.NoError(t, err)

		return got
	}

	name := filepath.Join(dir, "a new file.txt")
	require.NoError(t, os.WriteFile(name, []byte("one\n"), 0o600))
	require.NoError(t, os.Symlink("a file that is not there", filepath.Join(dir, "link")))
	one := hash()
	require.Equal(t, one, hash())

	require.NoError(t, os.WriteFile(name, []byte("two\n"), 0o600))
	two := hash()
	require.NotEqual(t, one, two)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored"), []byte("three\n"), 0o600))
	require.Equal(t, two, hash())
	require.Empty(t, hash("a new file.txt", "link"))
}

func TestTheCommitsAfterACommitAreCounted(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	for _, answer := range []execadapter.Result{ok("3\n"), ok("many\n"), {ExitCode: 128, Stderr: "fatal\n"}} {
		r.EXPECT().Run(mock.Anything, "/repo", "git", "rev-list", "--count", "abc..HEAD").Return(answer, nil).Once()
	}

	count, err := gitadapter.New(r).CommitsSince(t.Context(), "/repo", "abc")
	require.NoError(t, err)
	require.Equal(t, 3, count)

	for range 2 {
		_, err = gitadapter.New(r).CommitsSince(t.Context(), "/repo", "abc")
		require.ErrorContains(t, err, "counting the commits after abc")
	}
}

func TestTheCommitterIsThePersonThatGitKnows(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	for _, answer := range []execadapter.Result{
		ok("Ada Lovelace <ada@example.com> 1700000000 +0100\n"), ok("nobody\n"), {ExitCode: 128, Stderr: "fatal: empty ident name\n"},
	} {
		r.EXPECT().Run(mock.Anything, "/repo", "git", "var", "GIT_COMMITTER_IDENT").Return(answer, nil).Once()
	}

	person, err := gitadapter.New(r).Committer(t.Context(), "/repo")
	require.NoError(t, err)
	require.Equal(t, "Ada Lovelace <ada@example.com>", person)

	for range 2 {
		_, err = gitadapter.New(r).Committer(t.Context(), "/repo")
		require.ErrorContains(t, err, "reading the name of the person from git")
	}
}

func TestShowTellsAFileThatACommitDoesNotHoldFromAFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  execadapter.Result
		content string
		found   bool
		message string
	}{
		"the commit holds the file":        {answer: ok("module a\n"), content: "module a\n", found: true},
		"no file has this name":            {answer: execadapter.Result{ExitCode: 128, Stderr: "fatal: path 'go.mod' does not exist in 'HEAD'"}},
		"only the disk holds the file":     {answer: execadapter.Result{ExitCode: 128, Stderr: "fatal: path 'go.mod' exists on disk, but not in 'HEAD'"}},
		"the repository has no commit yet": {answer: execadapter.Result{ExitCode: 128, Stderr: "fatal: invalid object name 'HEAD'."}},
		"git refuses": {
			answer:  execadapter.Result{ExitCode: 128, Stderr: "fatal: not a git repository\n"},
			message: "reading go.mod at HEAD in /repo: git exited 128: fatal: not a git repository",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := execadaptermock.NewMockRunner(t)
			r.EXPECT().Run(mock.Anything, "/repo", "git", "show", "HEAD:go.mod").Return(tc.answer, nil).Once()

			content, found, err := gitadapter.New(r).Show(t.Context(), "/repo", "HEAD", "go.mod")
			if tc.message != "" {
				require.EqualError(t, err, tc.message)

				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.found, found)
			require.Equal(t, tc.content, content)
		})
	}

	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "show", "HEAD:go.mod").Return(execadapter.Result{}, errBoom).Once()

	_, _, err := gitadapter.New(r).Show(t.Context(), "/repo", "HEAD", "go.mod")
	require.ErrorIs(t, err, errBoom)
}

func TestTheChangedFilesAreTheNamesWithoutTheMarksOfGit(t *testing.T) {
	r := execadaptermock.NewMockRunner(t)
	r.EXPECT().Run(mock.Anything, "/repo", "git", "status", "--porcelain", "--", ".", ":(exclude)go.sum").
		Return(ok(" M go.mod\n?? a new file.txt\n"), nil).Once()

	files, err := gitadapter.New(r).ChangedFiles(context.Background(), "/repo", "go.sum")
	require.NoError(t, err)
	require.Equal(t, []string{"go.mod", "a new file.txt"}, files)
}
