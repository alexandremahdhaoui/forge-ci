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

package execadapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) (Result, error)
	RunEnv(ctx context.Context, dir string, env map[string]string, name string, args ...string) (Result, error)
}

type OS struct {
	live        *liveLog
	secretNames []string
}

var _ Runner = OS{}

func New() OS {
	return OS{}
}

func (o OS) Run(ctx context.Context, dir, name string, args ...string) (Result, error) {
	return o.RunEnv(ctx, dir, nil, name, args...)
}

func (o OS) RunEnv(
	ctx context.Context,
	dir string,
	env map[string]string,
	name string,
	args ...string,
) (Result, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()

	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	var stdout, stderr strings.Builder

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	secrets := strings.NewReplacer()

	if o.live != nil {
		secrets = citypes.HideSecretsOf(cmd.Env, o.secretNames...)

		shownOut, shownErr := o.live.lines(dir, secrets), o.live.lines(dir, secrets)
		defer shownOut.end()
		defer shownErr.end()

		cmd.Stdout = io.MultiWriter(&stdout, shownOut)
		cmd.Stderr = io.MultiWriter(&stderr, shownErr)
	}

	err := cmd.Run()
	res := Result{Stdout: secrets.Replace(stdout.String()), Stderr: secrets.Replace(stderr.String())}

	var exitErr *exec.ExitError
	if err != nil {
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()

			return res, nil
		}

		return res, fmt.Errorf("running %s in %s: %w", name, dir, err)
	}

	return res, nil
}
