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

package clidriver

import (
	"cmp"
	"context"
	"flag"
	"fmt"
)

const DefaultTokenEnv = "GITHUB_TOKEN"

type credentials struct {
	tokenEnv   *string
	apiBaseURL *string
}

func bindCredentials(fs *flag.FlagSet) credentials {
	return credentials{
		tokenEnv: fs.String("token-env", DefaultTokenEnv,
			"environment variable holding the GitHub token"),
		apiBaseURL: fs.String("api-base-url", "",
			"GitHub API base; empty means the public API, a fake in tests, a mirror in an airgap"),
	}
}

func (d *Driver) publisher(c credentials) (Publisher, error) {
	if d.github == nil {
		return nil, ErrNoGit
	}

	return d.github(*c.tokenEnv, *c.apiBaseURL), nil
}

func (d *Driver) abandon(ctx context.Context, tag, path, root string) error {
	p, root, err := loadAt(path, root)
	if err != nil {
		return err
	}

	report, err := d.reconciler.Abandon(ctx, p, root, tag)
	if err != nil {
		return err
	}

	return d.write(report + "\n")
}

func (d *Driver) release(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("release", flag.ContinueOnError)
	fs.SetOutput(d.out)

	repo := fs.String("repo", "", "owner/name of the repo to publish the release in")
	tag := fs.String("tag", "", "the tag to publish")
	sha := fs.String("sha", "", "the commit the tag points at")
	dir := fs.String("dir", ".", "checkout the tag is written in")
	abandon := fs.String("abandon", "", "give up the release with this tag. It started and can never finish, and nobody uses its number again")
	path := fs.String("config", "", "with --abandon: path to the forge-ci file, defaults to "+DefaultPath)
	root := fs.String("root", "", "with --abandon: directory holding the repos, defaults to the pipeline file's parent")
	creds := bindCredentials(fs)

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing flags: %w", err)
	}

	if *abandon != "" {
		if *repo != "" || *tag != "" || *sha != "" {
			return fmt.Errorf("%w: --abandon gives a release up, and --repo, --tag and --sha publish one", ErrUsage)
		}

		return d.abandon(ctx, *abandon, cmp.Or(*path, DefaultPath), *root)
	}

	if *path != "" || *root != "" {
		return fmt.Errorf("%w: --config and --root need --abandon", ErrUsage)
	}

	publisher, err := d.publisher(creds)
	if err != nil {
		return err
	}

	report, err := publisher.Publish(ctx, *dir, *repo, *tag, *sha)
	if err != nil {
		return err
	}

	return d.write(fmt.Sprintf("%s: %s %s\n", *tag, report.Reason, report.URL))
}
