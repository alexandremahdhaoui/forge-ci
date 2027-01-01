//go:build e2e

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

package e2e_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

var playedServers sync.Mutex

func playedServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		playedServers.Lock()
		defer playedServers.Unlock()

		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	return server
}

func takeTurnsWithThePlayedServers() {
	playedServers.Lock()
	defer playedServers.Unlock()
}

func startBetweenTurnsOfThePlayedServers(start func() error) error {
	takeTurnsWithThePlayedServers()
	defer takeTurnsWithThePlayedServers()

	return start()
}
