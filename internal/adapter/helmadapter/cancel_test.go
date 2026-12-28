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

package helmadapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const longEnoughToAnswerACancel = 10 * time.Second

type silent struct {
	asked  chan struct{}
	answer chan struct{}
}

func newSilent(t *testing.T) silent {
	t.Helper()

	s := silent{asked: make(chan struct{}, 8), answer: make(chan struct{})}
	t.Cleanup(func() { close(s.answer) })

	return s
}

func (s silent) wait() {
	s.asked <- struct{}{}
	<-s.answer
}

type silentStorage struct {
	*driver.Memory
	silent
}

func (s silentStorage) Query(map[string]string) ([]release.Releaser, error) {
	s.wait()

	return nil, driver.ErrReleaseNotFound
}

type silentCluster struct {
	kubefake.PrintingKubeClient
	silent
}

func (c *silentCluster) IsReachable() error {
	c.wait()

	return nil
}

func TestACancelEndsAnInstallWhenTheClusterDoesNotAnswerAndInstallsNothing(t *testing.T) {
	held := newSilent(t)
	releases := holding(t)

	cfg, err := releases.open(theNamespace)
	require.NoError(t, err)

	cfg.KubeClient = &silentCluster{
		PrintingKubeClient: kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard}, silent: held,
	}
	releases.open = func(string) (*action.Configuration, error) { return cfg, nil }

	err = requireACancelEnds(t, held, func(ctx context.Context) error {
		return releases.InstallRelease(ctx, citypes.HelmRelease{
			Namespace:  theNamespace,
			Name:       theName,
			Chart:      theChart,
			Version:    theVersion,
			Repository: indexing(t).URL,
		})
	})

	require.ErrorContains(t, err, "installing release "+theNamespace+"/"+theName+" from chart ")

	_, found, err := releases.Release(context.Background(), theNamespace, theName)
	require.NoError(t, err)
	require.False(t, found)
}

func silentServer(t *testing.T, silentSuffix string) (*httptest.Server, silent) {
	t.Helper()

	listed := indexing(t)
	held := silent{asked: make(chan struct{}, 8), answer: make(chan struct{})}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, silentSuffix) {
			held.wait()

			return
		}

		listed.Config.Handler.ServeHTTP(w, r)
	}))

	t.Cleanup(server.Close)
	t.Cleanup(func() { close(held.answer) })

	return server, held
}

func requireACancelEnds(t *testing.T, held silent, call func(context.Context) error) error {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ended := make(chan error, 1)

	go func() { ended <- call(ctx) }()

	select {
	case <-held.asked:
	case <-time.After(longEnoughToAnswerACancel):
		t.Fatal("nothing asked the silent server")
	}

	cancel()

	select {
	case err := <-ended:
		require.ErrorIs(t, err, context.Canceled)

		return err
	case <-time.After(longEnoughToAnswerACancel):
		t.Fatal("the call still waits after the cancel")

		return nil
	}
}

func TestACancelEndsAReadOfAReleaseWhenTheClusterDoesNotAnswer(t *testing.T) {
	held := newSilent(t)
	store := storage.Init(silentStorage{Memory: driver.NewMemory(), silent: held})
	releases := Releases{open: func(string) (*action.Configuration, error) {
		return &action.Configuration{Releases: store}, nil
	}}

	err := requireACancelEnds(t, held, func(ctx context.Context) error {
		_, _, err := releases.Release(ctx, theNamespace, theName)

		return err
	})

	require.ErrorContains(t, err, "reading release "+theNamespace+"/"+theName+" from helm storage")
}

func TestACancelEndsAnInstallWhenTheChartRepositoryDoesNotAnswer(t *testing.T) {
	for name, silentSuffix := range map[string]string{
		"the index": "/index.yaml",
		"the chart": ".tgz",
	} {
		t.Run(name, func(t *testing.T) {
			temporary := t.TempDir()
			t.Setenv("TMPDIR", temporary)

			server, held := silentServer(t, silentSuffix)

			err := requireACancelEnds(t, held, func(ctx context.Context) error {
				return holding(t).InstallRelease(ctx, citypes.HelmRelease{
					Namespace:  theNamespace,
					Name:       theName,
					Chart:      theChart,
					Version:    theVersion,
					Repository: server.URL,
				})
			})

			require.ErrorContains(t, err,
				"locating chart "+theChart+" "+theVersion+" for release "+theNamespace+"/"+theName)

			server.CloseClientConnections()

			require.Eventually(t, func() bool {
				left, err := os.ReadDir(temporary)

				return err == nil && len(left) == 0
			}, longEnoughToAnswerACancel, 10*time.Millisecond, "the scratch directory stays after the download ended")
		})
	}
}
