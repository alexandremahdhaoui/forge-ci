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

package workflowcontroller_test

import (
	"fmt"
	"testing"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func specThatAllows(jobs ...string) workflowcontroller.Spec {
	spec := phasedSpec()
	spec.Container.AllowUserNamespaces = jobs

	return spec
}

func containersOf(t *testing.T, workflow string) map[string]map[string]string {
	t.Helper()

	var parsed struct {
		Jobs map[string]struct {
			Container map[string]string `json:"container"`
		} `json:"jobs"`
	}

	require.NoError(t, yaml.Unmarshal([]byte(workflow), &parsed))

	containers := map[string]map[string]string{}
	for name, job := range parsed.Jobs {
		containers[name] = job.Container
	}

	return containers
}

func TestOnlyTheNamedJobsMayUseUserNamespaces(t *testing.T) {
	t.Parallel()

	closed := map[string]string{"image": "ghcr.io/o/toolchain:v1"}
	open := map[string]string{
		"image":   "ghcr.io/o/toolchain:v1",
		"options": "--security-opt seccomp=unconfined --security-opt apparmor=runc --security-opt systempaths=unconfined",
	}

	assert.Equal(t, map[string]map[string]string{
		"self-reconcile": closed, "evaluate": closed, "check": closed, "build": closed, "publish": closed,
	}, containersOf(t, renderCI(t, specThatAllows())))

	assert.Equal(t, map[string]map[string]string{
		"self-reconcile": closed, "evaluate": closed, "check": open, "build": closed, "publish": closed,
	}, containersOf(t, renderCI(t, specThatAllows("check"))))
}

func TestOneSubstageMayUseUserNamespacesWithoutItsStage(t *testing.T) {
	t.Parallel()

	spec := specThatAllows("check-default")
	spec.Jobs = workflowcontroller.JobsPerSubstage

	containers := containersOf(t, renderCI(t, spec))
	assert.Contains(t, containers["check-default"], "options")
	assert.NotContains(t, containers["build-default"], "options")
}

func TestAnUnknownJobMayNotUseUserNamespaces(t *testing.T) {
	t.Parallel()

	_, err := workflowcontroller.RenderAll(specThatAllows("check", "tset"))
	require.EqualError(t, err, `container.allowUserNamespaces names the job "tset", and no such job exists: `+
		`the jobs are build, check, evaluate, publish, self-reconcile`)

	spec := specThatAllows("mine")
	spec.Workflows = append(spec.Workflows, workflowcontroller.WorkflowSpec{Name: "own", Content: "jobs:\n  mine: {}\n"})

	_, err = workflowcontroller.RenderAll(spec)
	require.ErrorContains(t, err, `names the job "mine", and no such job exists`,
		"forge-ci writes no option into a workflow with verbatim content")
}

func TestAJobWithASecretOrAWriteTokenMayNotUseUserNamespaces(t *testing.T) {
	t.Parallel()

	const secret, token = "gets a secret", "gets a token that can write"

	signed := func(s *workflowcontroller.Spec) {
		s.Secrets = []workflowcontroller.SecretSpec{{Name: "KEY"}}
		s.Workflows[0].Signature = workflowcontroller.SignatureSpec{Stage: "build", RegistrySigningKeySecret: "KEY"}
	}

	for name, c := range map[string]struct {
		job    string
		reason string
		change func(*workflowcontroller.Spec)
	}{
		"the job that reconciles": {job: "self-reconcile", reason: secret},
		"the job that evaluates":  {job: "evaluate", reason: secret},
		"the job that publishes":  {job: "publish", reason: secret},
		"the job that signs":      {job: "build", reason: secret, change: signed},
		"the job that reports a failure": {job: "report", reason: token, change: func(s *workflowcontroller.Spec) {
			s.Workflows[0].ReportFailure = true
		}},
		"the one job of a whole workflow": {job: "apply", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Jobs = workflowcontroller.JobsWhole
		}},
		"the job of the runner": {job: "run", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Runner = workflowcontroller.RunnerSpec{Name: "ci-runner", Secret: "PAT"}
		}},
		"the job of a runner without a secret": {job: "run", reason: token, change: func(s *workflowcontroller.Spec) {
			s.Runner = workflowcontroller.RunnerSpec{Name: "ci-runner"}
		}},
		"the job of a release workflow": {job: "release", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Workflows = append(s.Workflows, workflowcontroller.WorkflowSpec{
				Name: "release", Kind: workflowcontroller.KindRelease, Secret: "PAT",
			})
		}},
		"the job of a fan out": {job: "dispatch", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Workflows = append(s.Workflows, workflowcontroller.WorkflowSpec{
				Name: "propagate", Kind: workflowcontroller.KindFanOut, Secret: "PAT",
				EventType: "tag", Consumers: []string{"a"},
			})
		}},
		"a test job whose bootstrap command reads a secret": {job: "check", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Workspace.BootstrapCommand = "login ${{ format('{0}', Secrets.PAT) }}"
		}},
		"a test job whose setup step reads a secret": {job: "check", reason: secret, change: func(s *workflowcontroller.Spec) {
			s.Setup = []workflowcontroller.SetupStep{{Uses: "a/b@v1", With: map[string]string{"token": "${{ secrets.PAT }}"}}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			spec := specThatAllows(c.job)
			if c.change != nil {
				c.change(&spec)
			}

			_, err := workflowcontroller.RenderAll(spec)
			require.ErrorContains(t, err, `container.allowUserNamespaces names the job "`+c.job+`" of the workflow "`)
			require.ErrorContains(t, err, c.reason)
		})
	}
}

func TestNoPlaceOfAWorkflowBringsAKeyIntoAJobWithUserNamespaces(t *testing.T) {
	t.Parallel()

	const secret, unreadable = "gets a secret", "contains an expression that forge-ci cannot read"

	command := func(text string) func(*workflowcontroller.Spec) {
		return func(s *workflowcontroller.Spec) { s.Workspace.BootstrapCommand = text }
	}
	header := func(text string) func(*workflowcontroller.Spec) {
		return func(s *workflowcontroller.Spec) { s.Workflows[0].Header = text }
	}
	keyOfTheJob := func(text string) func(*workflowcontroller.Spec) {
		return func(s *workflowcontroller.Spec) { s.RunsOn = "ubuntu-latest\n    " + text }
	}
	step := func(with map[string]string, uses string) func(*workflowcontroller.Spec) {
		return func(s *workflowcontroller.Spec) {
			s.Setup = []workflowcontroller.SetupStep{{Uses: uses, With: with}}
		}
	}

	for name, c := range map[string]struct {
		reason string
		change func(*workflowcontroller.Spec)
	}{
		"a tab before the name":               {secret, command("login ${{\tsecrets.PAT }}")},
		"a new line before the name":          {secret, command("login ${{\nsecrets.PAT }}")},
		"no space before the name":            {secret, command("login ${{secrets.PAT}}")},
		"closing braces in a quoted text":     {secret, command("login ${{ format('}}{0}', secrets.PAT) }}")},
		"an escaped quote in a quoted text":   {secret, command("login ${{ format('it''s }} {0}', secrets.PAT) }}")},
		"an index in place of a dot":          {secret, command("login ${{ secrets['PAT'] }}")},
		"all secrets at once":                 {secret, command("login ${{ toJSON( SECRETS ) }}")},
		"a second expression":                 {secret, command("${{ github.sha }} ${{ github.ref == 'a' && secrets.PAT }}")},
		"a space that is not ASCII":           {unreadable, command("login ${{\u00a0secrets.PAT }}")},
		"an expression without an end":        {unreadable, command("login ${{ github.sha")},
		"a quoted text without an end":        {unreadable, command("login ${{ 'secrets.PAT }}")},
		"a context that nobody knows":         {unreadable, command("login ${{ vault.PAT }}")},
		"the block env of the workflow":       {secret, header("env:\n  PAT: ${{ secrets.PAT }}\n")},
		"the defaults of the workflow":        {secret, header("defaults:\n  run:\n    shell: sh ${{ secrets.PAT }}\n")},
		"the block env of the job":            {secret, keyOfTheJob("env:\n      PAT: ${{ secrets.PAT }}")},
		"a key of the block env":              {secret, keyOfTheJob("env:\n      ${{ secrets.PAT }}: a")},
		"a service of the job":                {secret, keyOfTheJob("services:\n      a:\n        image: b\n        env:\n          PAT: ${{ secrets.PAT }}")},
		"the block with of a step":            {secret, step(map[string]string{"token": "${{\tsecrets.PAT }}"}, "a/b@v1")},
		"the block env of a step":             {secret, step(nil, "a/b@v1\n        env:\n          PAT: ${{ secrets.PAT }}")},
		"a called workflow":                   {"calls another workflow", keyOfTheJob("uses: ./.github/workflows/other.yaml")},
		"a called workflow with every secret": {"calls another workflow", keyOfTheJob("uses: ./.github/workflows/other.yaml\n    secrets: inherit")},
		"second permissions of the workflow":  {`"permissions" already set`, header("permissions: write-all\n")},
		"second permissions of the job":       {`"permissions" already set`, keyOfTheJob("permissions: write-all")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			spec := specThatAllows("check")
			c.change(&spec)

			_, err := workflowcontroller.RenderAll(spec)
			require.ErrorContains(t, err, c.reason)
		})
	}
}

func TestNoSecretHidesBehindALineEndThatOnlySomeReadersKnow(t *testing.T) {
	t.Parallel()

	for _, end := range []string{"\u0085", "\u2028", "\u2029"} {
		t.Run(fmt.Sprintf("%U", []rune(end)[0]), func(t *testing.T) {
			t.Parallel()

			spec := specThatAllows("check")
			spec.Workspace.BootstrapCommand = "login" + end + "# ${{ secrets.PAT }}"

			_, err := workflowcontroller.RenderAll(spec)
			require.ErrorContains(t, err, `the workflow "ci" contains the character U+0085, U+2028 or U+2029`)

			spec.Container.AllowUserNamespaces = nil

			_, err = workflowcontroller.RenderAll(spec)
			require.NoError(t, err)
		})
	}
}

func TestAnExpressionWithoutAKeyIsAllowed(t *testing.T) {
	t.Parallel()

	for name, command := range map[string]string{
		"the word outside of an expression":        "echo ${{ github.run_id }} has no secrets ${{ github.sha }}",
		"the word in a quoted text":                "echo ${{ format('secrets of {0}', github.sha) }}",
		"the word as a property":                   "echo ${{ steps.a.outputs.secrets }}",
		"the token of a job without rights":        "echo ${{ github.token }}",
		"numbers, literals, functions and filters": "echo ${{ contains(matrix.*.a, 1.5) || always() && !true == (vars.b >= -2) }}",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			spec := specThatAllows("check")
			spec.Workspace.BootstrapCommand = command

			_, err := workflowcontroller.RenderAll(spec)
			require.NoError(t, err)
		})
	}
}

func TestUserNamespacesNeedAContainer(t *testing.T) {
	t.Parallel()

	spec := specMap(t)
	spec["container"] = map[string]any{"allowUserNamespaces": []any{"test"}}

	_, err := workflowcontroller.ParseSpec(spec)
	require.EqualError(t, err, "container.allowUserNamespaces opens the container of a job, so it needs container.ref or container.file")

	spec["container"] = map[string]any{"ref": "an-image:v1", "allowUserNamespaces": []any{"test"}}

	parsed, err := workflowcontroller.ParseSpec(spec)
	require.NoError(t, err)
	assert.Equal(t, []string{"test"}, parsed.Container.AllowUserNamespaces)
}
