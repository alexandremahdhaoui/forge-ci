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

package config_test

import (
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
	"github.com/stretchr/testify/require"
)

func base() config.Pipeline {
	return config.Pipeline{
		Name:     "demo",
		Repos:    []config.Repo{{Name: "a", URL: "git@example.com:a.git"}},
		Managers: []config.Manager{{Alias: "local", Engine: "forge://x@v1"}},
		Engines: []config.Engine{
			{Alias: "here", Type: config.PortCompute, Engine: "forge://x@v1", Manager: "local"},
			{Alias: "st", Type: config.PortState, Engine: "forge://x@v1", Manager: "local"},
			{Alias: "watch", Type: config.PortTrigger, Engine: "forge://x@v1", Manager: "local"},
		},
		State:    "st",
		Triggers: []string{"watch"},
		Targets:  []config.Target{{Alias: "build", Binary: "forge", Args: []string{"test-all"}, In: []string{"a"}}},
		Stages: []config.Stage{{
			Name: "build",
			Substages: []config.Substage{{
				Name: "default", Engine: "here", Targets: []string{"build"},
			}},
		}},
	}
}

func requireInvalid(t *testing.T, p config.Pipeline, want string) {
	t.Helper()

	err := p.Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), want)
}

func TestTheBaselineIsValid(t *testing.T) {
	require.NoError(t, base().Validate())
}

func TestNameIsRequired(t *testing.T) {
	p := base()
	p.Name = "   "

	requireInvalid(t, p, "name is required")
}

func TestARepoNeedsANameAndAURL(t *testing.T) {
	p := base()
	p.Repos = []config.Repo{{}}

	requireInvalid(t, p, "repos[0]: name is required")

	p.Repos = []config.Repo{{Name: "a"}}
	requireInvalid(t, p, "url is required")
}

func TestDuplicateRepoNamesAreRejected(t *testing.T) {
	p := base()
	p.Repos = append(p.Repos, config.Repo{Name: "a", URL: "git@example.com:a.git"})

	requireInvalid(t, p, "duplicate repo name")
}

func TestDuplicateAliasesAreRejectedEverywhere(t *testing.T) {
	p := base()
	p.Managers = append(p.Managers, config.Manager{Alias: "local", Engine: "forge://x@v1"})
	requireInvalid(t, p, "duplicate manager alias")

	p = base()
	p.Targets = append(p.Targets, config.Target{Alias: "build", Binary: "forge", Args: []string{"x"}})
	requireInvalid(t, p, "duplicate target alias")

	p = base()
	p.Stages = append(p.Stages, p.Stages[0])
	requireInvalid(t, p, "duplicate stage name")

	p = base()
	p.Stages[0].Substages = append(p.Stages[0].Substages, p.Stages[0].Substages[0])
	requireInvalid(t, p, "duplicate substage name")
}

func TestAManagerNeedsAValidAliasAndURI(t *testing.T) {
	p := base()
	p.Managers[0].Alias = "Local"
	requireInvalid(t, p, "alias must be lowercase kebab-case")

	p = base()
	p.Managers[0].Engine = "https://example.com"
	requireInvalid(t, p, "must start with forge:// or alias://")
}

func TestTheGoSchemeIsRemoved(t *testing.T) {
	p := base()
	p.Managers[0].Engine = "go://ci-manager-local"
	requireInvalid(t, p, "the go:// scheme is removed; use forge://")

	p = base()
	p.Engines[0].Engine = "go://ci-compute-local"
	requireInvalid(t, p, "the go:// scheme is removed; use forge://")
}

func TestAStageNeedsAKebabCaseName(t *testing.T) {
	p := base()
	p.Stages[0].Name = "Build"

	requireInvalid(t, p, "name must be lowercase kebab-case")
}

func TestASubstageNeedsAKebabCaseName(t *testing.T) {
	p := base()
	p.Stages[0].Substages[0].Name = "Default"

	requireInvalid(t, p, "name must be lowercase kebab-case")
}

func TestAStageNeedsASubstage(t *testing.T) {
	p := base()
	p.Stages[0].Substages = nil

	requireInvalid(t, p, "at least one substage is required")
}

func TestASubstageNeedsATarget(t *testing.T) {
	p := base()
	p.Stages[0].Substages[0].Targets = nil

	requireInvalid(t, p, "targets must name at least one target")
}

func TestATriggerMustBeATriggerEngine(t *testing.T) {
	p := base()
	p.Triggers = []string{"here"}

	requireInvalid(t, p, "is a compute engine, want trigger")

	p = base()
	p.Triggers = []string{"ghost"}
	requireInvalid(t, p, `"ghost" is not a declared engine`)
}

func TestStateIsRequired(t *testing.T) {
	p := base()
	p.State = ""

	requireInvalid(t, p, "state is required")
}

func TestAPromotionMustBeAPromotionEngine(t *testing.T) {
	p := base()
	p.Stages[0].Promotion = "here"

	requireInvalid(t, p, "is a compute engine, want promotion")
}

func TestATargetAliasMustBeKebabCase(t *testing.T) {
	p := base()
	p.Targets[0].Alias = "Build"

	requireInvalid(t, p, "alias must be lowercase kebab-case")
}

func TestEveryErrorIsReportedNotJustTheFirst(t *testing.T) {
	p := base()
	p.Name = ""
	p.State = ""
	p.Stages[0].Substages[0].Targets = []string{"ghost"}

	err := p.Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), "name is required")
	require.Contains(t, err.Error(), "state is required")
	require.Contains(t, err.Error(), "unknown target")
}

func TestUsesNamesASubstageOfAnEarlierStage(t *testing.T) {
	p := base()
	p.Stages = append(p.Stages, config.Stage{
		Name: "package",
		Substages: []config.Substage{{
			Name: "default", Engine: "here", Targets: []string{"build"},
			Uses: []string{"build/default"},
		}},
	})
	require.NoError(t, p.Validate())

	p.Stages[1].Substages[0].Uses = []string{"package/default"}
	requireInvalid(t, p, `uses names "package", which is not a stage before "package"`)

	p.Stages[1].Substages[0].Uses = []string{"build/other"}
	requireInvalid(t, p, `uses names "build/other", which is not a substage of stage "build"`)

	p.Stages[1].Substages[0].Uses = []string{"build"}
	requireInvalid(t, p, `uses "build" is not <stage>/<substage>`)

	p.Stages[1].Substages[0].Uses = nil
	p.Stages[0].Substages[0].Uses = []string{"package/default"}
	requireInvalid(t, p, `uses names "package", which is not a stage before "build"`)
}

func TestATargetNamesItsBinary(t *testing.T) {
	p := base()
	p.Targets = []config.Target{{Alias: "build", Args: []string{"test-all"}}}
	requireInvalid(t, p, "binary must name the executable to run")

	p.Targets = []config.Target{{Alias: "build", Binary: " "}}
	requireInvalid(t, p, "binary must name the executable to run")
}

func TestAManagerNoEngineNamesIsRefusedByName(t *testing.T) {
	p := base()
	p.Managers = append(p.Managers, config.Manager{Alias: "spare", Engine: "forge://x@v1"})

	requireInvalid(t, p, `managers[1] (spare): manager "spare" is named by no engine, so it is never called`)
}

func TestAManagerOneEngineNamesIsAccepted(t *testing.T) {
	p := base()
	p.Managers = append(p.Managers, config.Manager{Alias: "spare", Engine: "forge://x@v1"})
	p.Engines[0].Manager = "spare"

	require.NoError(t, p.Validate())
}

func TestParseReadsTheKeyOnWithoutQuotes(t *testing.T) {
	p, err := config.Parse([]byte(`
name: demo
state: st
managers: [{alias: local, engine: "forge://m"}]
engines:
  - alias: st
    type: state
    engine: forge://x
    manager: local
  - alias: here
    type: compute
    engine: forge://x
    manager: local
    spec:
      on: change
targets: [{alias: t, binary: forge, args: [test-all]}]
stages:
  - name: prod
    substages: [{name: default, engine: here, targets: [t]}]
`))
	require.NoError(t, err)
	require.Equal(t, map[string]any{"on": "change"}, p.Engines[1].Spec)
}

func TestParseRefusesAnEngineNamingAnUndeclaredManager(t *testing.T) {
	_, err := config.Parse([]byte(`
name: demo
state: st
managers: [{alias: local, engine: "forge://m"}]
engines:
  - {alias: st, type: state, engine: "forge://x", manager: local}
  - {alias: here, type: compute, engine: "forge://x", manager: ghost}
targets: [{alias: t, binary: forge, args: [test-all]}]
stages:
  - name: prod
    substages: [{name: default, engine: here, targets: [t]}]
`))
	require.Error(t, err)
	require.Contains(t, err.Error(), `engines[1] (here): manager "ghost" is not declared`)
}

func TestParseRefusesAKeyWithACapitalLetterAndASecondDocument(t *testing.T) {
	_, err := config.Parse([]byte("name: demo\nName: other\n"))
	require.ErrorContains(t, err, `unknown key "Name"`)

	_, err = config.Parse([]byte("name: demo\n---\nname: other\n"))
	require.ErrorContains(t, err, "the file holds 2 documents, keep only one")
}

func TestAnArtifactEngineOfASignedStageNeedsASubstageThatCanBuildFiles(t *testing.T) {
	for name, needs := range map[string][]string{
		"no needs":                   nil,
		"only other release engines": {"index"},
	} {
		t.Run(name, func(t *testing.T) {
			p := base()
			p.Engines[0].Spec = map[string]any{"workflows": []any{map[string]any{"signature": map[string]any{"stage": "build"}}}}
			p.Engines = append(p.Engines, config.Engine{Alias: "gh", Type: config.PortArtifact, Engine: "forge://x@v1", Manager: "local"})
			p.Stages[0].Substages = append(p.Stages[0].Substages,
				config.Substage{Name: "index", Engine: "gh", Uses: []string{}, Needs: []string{"default"}},
				config.Substage{Name: "registry", Engine: "gh", Uses: []string{}, Needs: needs},
			)

			requireInvalid(t, p, "stages[0] (build): substages[2] (registry): needs names no substage with targets, and only targets build the files to sign")

			p.Stages[0].Substages[2].Needs = append(needs, "default")
			require.NoError(t, p.Validate())
		})
	}
}

func TestAnArtifactEngineListsTheSubstagesItPublishes(t *testing.T) {
	p := base()
	p.Engines = append(p.Engines, config.Engine{Alias: "gh", Type: config.PortArtifact, Engine: "forge://x@v1", Manager: "local"})
	p.Stages = append(p.Stages, config.Stage{Name: "release", Substages: []config.Substage{{Name: "publish", Engine: "gh"}}})
	requireInvalid(t, p, "stages[1] (release): substages[0] (publish): missing key uses, list the substages that build the files to publish")

	for _, uses := range [][]string{{}, {"build/default"}} {
		p.Stages[1].Substages[0].Uses = uses
		require.NoError(t, p.Validate())
	}
}

func TestAnImageWithoutPublicKeysIsRefusedWithTheWayOutOfAStoppedRelease(t *testing.T) {
	p := base()
	p.Engines = append(p.Engines, config.Engine{
		Alias: "container", Type: config.PortArtifact, Engine: "forge://x@v1", Manager: "local",
		Spec: map[string]any{"image": "ghcr.io/o/toolchain"},
	})
	requireInvalid(t, p, "(container): spec.publicKeys is missing. The image ghcr.io/o/toolchain needs a signature")
	requireInvalid(t, p, "forge-ci release --abandon TAG")

	p.Engines[len(p.Engines)-1].Spec["publicKeys"] = "factory/image-keys.pem"
	require.NoError(t, p.Validate())
}

func TestTheKindOfTheLockFilesIsRefusedWithTheLineToDelete(t *testing.T) {
	p := base()
	p.Engines[1].Spec = map[string]any{"kinds": []any{"dependency-lock"}}
	requireInvalid(t, p, `engines[1] (st): spec.kinds names dependency-lock; delete this entry, because forge-ci always keeps the lock files`)
}

func TestAStageThatPublishesUsesOnlyFilesThatTheRegistrySigns(t *testing.T) {
	signing := func(needs ...string) config.Pipeline {
		p := base()
		p.Engines[0].Spec = map[string]any{"workflows": []any{map[string]any{"signature": map[string]any{"stage": "build"}}}}
		p.Engines = append(p.Engines, config.Engine{Alias: "gh", Type: config.PortArtifact, Engine: "forge://x@v1", Manager: "local"})

		container := p.Stages[0].Substages[0]
		container.Name = "container"
		p.Stages[0].Substages = append(p.Stages[0].Substages, container,
			config.Substage{Name: "registry", Engine: "gh", Uses: []string{}, Needs: needs})
		p.Stages = append(p.Stages, config.Stage{Name: "release", Substages: []config.Substage{
			{Name: "publish", Engine: "gh", Uses: []string{"build/default", "build/container"}},
		}})

		return p
	}

	requireInvalid(t, signing("default"), `stages[0] (build): substages[2] (registry): a later stage publishes the files of "build/container" `+
		`with the engine "gh", and this substage does not sign them. Add "build/container" to needs or to uses`)
	require.NoError(t, signing("default", "container").Validate())
}
