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

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/applymarkadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/draftcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/pipelinecontroller"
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
	enginecli.Bootstrap(enginecli.Config{
		Name:    "forge-ci",
		Version: Version,
		RunCLI:  run,
		FailureHandler: func(err error) {
			fmt.Fprintf(os.Stderr, "forge-ci: %v\n", err)
		},
	})
}

func run() error {
	caller := engineadapter.NewMCPCaller(engineversion.GetEffectiveVersion(Version), os.Stderr)
	git := gitadapter.New(execadapter.New())
	files := fsadapter.New()

	reconciler, err := reconcilecontroller.New(caller, git, time.Now)
	if err != nil {
		return err
	}

	pipeline := pipelinecontroller.New(pipelinecontroller.Parts{
		Files:      files,
		Mark:       applymarkadapter.New(),
		Reconcile:  reconciler,
		Publisher:  publisherWith(git),
		Signatures: signaturecontroller.New(files, engineregistry.PublicKeys),
	})

	return clidriver.New(os.Stdout, pipeline).Run(context.Background(), os.Args[1:])
}

func publisherWith(git gitadapter.Git) func(tokenEnv, apiBaseURL string) releasecontroller.Publisher {
	return func(tokenEnv, apiBaseURL string) releasecontroller.Publisher {
		api := githubadapter.New(nil, apiBaseURL, citypes.SecretFromEnv(tokenEnv))

		return releasecontroller.New(git, api, draftcontroller.New(api, time.Sleep, log.Printf))
	}
}
