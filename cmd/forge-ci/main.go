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

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/driver/clidriver"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/enginecli"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/engineversion"
)

var Version = "dev"

func main() {
	caller := engineadapter.NewMCPCaller(engineversion.GetEffectiveVersion(Version), os.Stderr)
	git := gitadapter.New(execadapter.New())
	reconciler, built := reconcilecontroller.New(caller, git, time.Now)

	enginecli.Bootstrap(enginecli.Config{
		Name:    "forge-ci",
		Version: Version,
		RunCLI: func() error {
			if built != nil {
				return built
			}

			applying := os.Getenv(clidriver.EnvInApply) != ""

			if err := os.Setenv(clidriver.EnvInApply, "1"); err != nil {
				return fmt.Errorf("marking the apply in progress: %w", err)
			}

			return clidriver.New(os.Stdout, reconciler).
				WithGitHub(githubFor(git)).
				WithVerifier(signaturecontroller.New(fsadapter.New(), engineregistry.PublicKeys)).
				AlreadyApplying(applying).
				Run(context.Background(), os.Args[1:])
		},
		FailureHandler: func(err error) {
			fmt.Fprintf(os.Stderr, "forge-ci: %v\n", err)
		},
	})
}

func githubFor(git gitadapter.Git) clidriver.GitHubFor {
	return func(tokenEnv, apiBaseURL string) clidriver.Publisher {
		api := githubadapter.New(nil, apiBaseURL, citypes.SecretFromEnv(tokenEnv))

		return releasecontroller.New(git, api, draftcontroller.New(api, time.Sleep, log.Printf))
	}
}
