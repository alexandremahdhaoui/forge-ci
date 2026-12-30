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

package forgeadapter

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/forge"
	"sigs.k8s.io/yaml"
)

const DefaultStorePath = ".forge/artifact-store.yaml"

type Harvester interface {
	Harvest(dir string, since time.Time) (*citypes.ForgeResult, error)
}

type Store struct {
	fs          fsadapter.FS
	secretNames []string
}

var _ Harvester = Store{}

func New(fs fsadapter.FS, secretNames ...string) Store {
	return Store{fs: fs, secretNames: secretNames}
}

func (s Store) Harvest(dir string, since time.Time) (*citypes.ForgeResult, error) {
	path := filepath.Join(dir, DefaultStorePath)

	exists, err := s.fs.Exists(path)
	if err != nil {
		return nil, fmt.Errorf("looking for the artifact store in %s: %w", dir, err)
	}

	if !exists {
		return nil, nil
	}

	raw, err := s.fs.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the artifact store in %s: %w", dir, err)
	}

	var store forge.ArtifactStore
	if err := yaml.Unmarshal(raw, &store); err != nil {
		return nil, fmt.Errorf("parsing the artifact store in %s: %w", dir, err)
	}

	result := &citypes.ForgeResult{Artifacts: store.Artifacts}

	names := make([]string, 0, len(store.TestReports))
	for name := range store.TestReports {
		names = append(names, name)
	}

	sort.Strings(names)

	secrets := citypes.HideSecretsOf(os.Environ(), s.secretNames...)

	for _, name := range names {
		report := store.TestReports[name]
		if report == nil {
			continue
		}

		if report.StartTime.Before(since) {
			continue
		}

		report.ErrorMessage = secrets.Replace(report.ErrorMessage)
		result.TestReports = append(result.TestReports, *report)
	}

	return result, nil
}
