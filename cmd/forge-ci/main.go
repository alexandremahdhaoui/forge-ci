package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/engineadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/execadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/gitadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/githubadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/driver/clidriver"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/enginecli"
	"github.com/alexandremahdhaoui/forge/pkg/engineversion"
)

var Version = "dev"

func main() {
	sourceDir := os.Getenv("FORGE_CI_SOURCE_DIR")

	caller := engineadapter.NewMCPCaller(sourceDir, engineversion.GetEffectiveVersion(Version), os.Stderr)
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
		return releasecontroller.New(git, githubadapter.New(nil, apiBaseURL, citypes.SecretFromEnv(tokenEnv)))
	}
}
