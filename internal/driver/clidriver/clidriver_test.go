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

package clidriver_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/pipelinecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/driver/clidriver"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/pipelinecontrollermock"
)

var errBoom = errors.New("boom")

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errBoom }

func TestEveryFlagReachesItsCommandAndTheAnswerIsPrinted(t *testing.T) {
	t.Parallel()

	byDefault := pipelinecontroller.Input{Config: "forge-ci.yaml"}
	given := pipelinecontroller.Input{Config: "other.yaml", Root: "somewhere"}
	where := []string{"--config", "other.yaml", "--root", "somewhere"}

	for name, command := range map[string]struct {
		words   []string
		expects func(*pipelinecontrollermock.MockPipeline_Expecter) *mock.Call
	}{
		"validate": {[]string{"validate"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Validate(mock.Anything, "forge-ci.yaml").Call
		}},
		"validate with a file": {[]string{"validate", "--config", "other.yaml"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Validate(mock.Anything, "other.yaml").Call
		}},
		"bootstrap": {[]string{"bootstrap"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Bootstrap(mock.Anything, byDefault, reconcilecontroller.Options{}).Call
		}},
		"bootstrap with every flag": {append([]string{"bootstrap", "--dry-run", "--force"}, where...), func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Bootstrap(mock.Anything, given, reconcilecontroller.Options{DryRun: true, Force: true}).Call
		}},
		"apply": {[]string{"apply"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Apply(mock.Anything, byDefault, reconcilecontroller.Options{}).Call
		}},
		"apply with every flag": {
			append([]string{"apply", "--dry-run", "--force", "--phase", "p", "--stage", "s", "--substage", "u", "--revision", "r"}, where...),
			func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
				return e.Apply(mock.Anything, given, reconcilecontroller.Options{
					DryRun: true, Force: true, Phase: "p", Stage: "s", Substage: "u", Revision: "r",
				}).Call
			},
		},
		"status": {append([]string{"status"}, where...), func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Status(mock.Anything, given).Call
		}},
		"graph": {append([]string{"graph"}, where...), func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Graph(mock.Anything, given).Call
		}},
		"poll": {append([]string{"poll"}, where...), func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Poll(mock.Anything, given).Call
		}},
		"release": {[]string{"release"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Release(mock.Anything, pipelinecontroller.Release{Directory: ".", TokenEnv: "GITHUB_TOKEN"}).Call
		}},
		"release with every flag": {
			append([]string{
				"release", "--repo", "o/r", "--tag", "v0.2.0", "--sha", "abc", "--dir", "a-repo",
				"--token-env", "A_TOKEN", "--api-base-url", "http://fake", "--abandon", "v0.1.0",
			}, where...),
			func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
				return e.Release(mock.Anything, pipelinecontroller.Release{
					Input: given, Repository: "o/r", Tag: "v0.2.0", Commit: "abc", Directory: "a-repo",
					TokenEnv: "A_TOKEN", APIBaseURL: "http://fake", Abandon: "v0.1.0",
				}).Call
			},
		},
		"verify": {[]string{"verify", "--digests", "SHA256SUMS", "a.tar", "records"}, func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
			return e.Verify(mock.Anything, "SHA256SUMS", []string{"a.tar", "records"}).Call
		}},
		"verify-key": {
			[]string{"verify-key", "--secret", "KEY", "--signature", "a.sig", "--registry", "--public-keys", "keys.pem"},
			func(e *pipelinecontrollermock.MockPipeline_Expecter) *mock.Call {
				return e.VerifyKey(mock.Anything, pipelinecontroller.PrivateKey{
					Secret: "KEY", Signature: "a.sig", IsRegistry: true, PublicKeys: "keys.pem",
				}).Call
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			pipeline := pipelinecontrollermock.NewMockPipeline(t)
			command.expects(pipeline.EXPECT()).Return("the answer\n", nil).Once()

			var out bytes.Buffer

			require.NoError(t, clidriver.New(&out, pipeline).Run(t.Context(), command.words))
			require.Equal(t, "the answer\n", out.String())
		})
	}
}

func TestTheAnswerOfAFailedCommandIsPrintedBeforeTheError(t *testing.T) {
	t.Parallel()

	pipeline := pipelinecontrollermock.NewMockPipeline(t)
	pipeline.EXPECT().Apply(mock.Anything, mock.Anything, mock.Anything).Return("stage build: red\n", errBoom).Once()

	var out bytes.Buffer

	require.ErrorIs(t, clidriver.New(&out, pipeline).Run(t.Context(), []string{"apply"}), errBoom)
	require.Equal(t, "stage build: red\n", out.String())
}

func TestAWriterThatFailsIsReported(t *testing.T) {
	t.Parallel()

	pipeline := pipelinecontrollermock.NewMockPipeline(t)
	pipeline.EXPECT().Status(mock.Anything, mock.Anything).Return("revision rev123\n", nil).Once()

	require.ErrorContains(t, clidriver.New(brokenWriter{}, pipeline).Run(t.Context(), []string{"status"}), "writing report: boom")
}

func TestWrongWordsNeverReachACommand(t *testing.T) {
	t.Parallel()

	for name, wrong := range map[string]struct {
		words []string
		says  string
	}{
		"no command":                     {nil, "usage: forge-ci <bootstrap|apply|"},
		"an unknown command":             {[]string{"deploy"}, `unknown subcommand "deploy": usage: forge-ci <bootstrap|apply|`},
		"an unknown flag":                {[]string{"apply", "--nope"}, "parsing flags: flag provided but not defined: -nope"},
		"an unknown flag of release":     {[]string{"release", "--nope"}, "parsing flags: flag provided but not defined: -nope"},
		"a root for validate":            {[]string{"validate", "--root", "."}, "flag provided but not defined: -root"},
		"a dry run of status":            {[]string{"status", "--dry-run"}, "flag provided but not defined: -dry-run"},
		"a forced graph":                 {[]string{"graph", "--force"}, "flag provided but not defined: -force"},
		"a phase of poll":                {[]string{"poll", "--phase", "stages"}, "flag provided but not defined: -phase"},
		"a phase of bootstrap":           {[]string{"bootstrap", "--phase", "stages"}, "flag provided but not defined: -phase"},
		"a word behind the flags":        {[]string{"apply", "--force", "build"}, `apply does not know the word "build": usage: forge-ci <`},
		"a word behind the key to check": {[]string{"verify-key", "--registry", "keys.pem"}, `verify-key does not know the word "keys.pem"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := clidriver.New(io.Discard, pipelinecontrollermock.NewMockPipeline(t)).Run(t.Context(), wrong.words)
			require.ErrorContains(t, err, wrong.says)
		})
	}
}
