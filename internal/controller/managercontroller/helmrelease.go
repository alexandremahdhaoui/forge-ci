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

package managercontroller

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const (
	KindHelmRelease = "helm-release"

	StatusDeployed = "deployed"
)

var (
	exactChartVersion = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
		`(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

	chartRepositorySchemes = []string{"oci://", "https://"}
)

type Helm interface {
	Release(ctx context.Context, namespace, name string) (
		release citypes.HelmRelease, found bool, err error)
	InstallRelease(ctx context.Context, release citypes.HelmRelease) error
}

func (r KubernetesRealizer) realizeHelmRelease(res citypes.Resource, opts Options) (Action, error) {
	declared, err := declaredRelease(res.Spec)
	if err != nil {
		return Action{}, err
	}

	id := declared.Namespace + "/" + declared.Name

	apiServer, err := citypes.SpecString(res.Spec, "apiServer")
	if err != nil {
		return Action{}, err
	}

	if err := r.confirmAPIServer(apiServer, "release "+id); err != nil {
		return Action{}, err
	}

	live, found, err := r.helm.Release(r.ctx, declared.Namespace, declared.Name)
	if err != nil {
		return Action{}, fmt.Errorf("reading release %s: %w", id, err)
	}

	if !found {
		return r.installRelease(declared, id, opts)
	}

	return keptRelease(live, declared, id)
}

func (r KubernetesRealizer) confirmAPIServer(declared, subject string) error {
	return ConfirmAPIServer(r.cluster, declared, subject)
}

func ConfirmAPIServer(cluster Kubernetes, declared, subject string) error {
	if declared == "" {
		return fmt.Errorf("reading %s: spec.apiServer is required", subject)
	}

	live := cluster.APIServer()
	if live == "" {
		return fmt.Errorf(
			"reading the api server holding %s: the cluster client names no api server", subject)
	}

	if live != declared {
		return fmt.Errorf(
			"reading the api server holding %s: spec.apiServer names %q and the live cluster is %q",
			subject, declared, live)
	}

	return nil
}

func (r KubernetesRealizer) installRelease(
	declared citypes.HelmRelease, id string, opts Options,
) (Action, error) {
	declared.Version = strings.TrimPrefix(declared.Version, "v")

	text := "install release " + id + " from chart " + declared.Chart + " " + declared.Version

	if opts.DryRun {
		return Kept(opts.would(text)), nil
	}

	if err := r.helm.InstallRelease(r.ctx, declared); err != nil {
		return Action{}, fmt.Errorf("installing release %s: %w", id, err)
	}

	return Did("installed release " + id + " from chart " + declared.Chart + " " + declared.Version), nil
}

func keptRelease(live, declared citypes.HelmRelease, id string) (Action, error) {
	if live.Status != StatusDeployed {
		return Action{}, fmt.Errorf(
			"reading release %s: the cluster holds it in status %q, and only %q is healthy. "+
				"resolve it by hand before reconciling again",
			id, live.Status, StatusDeployed)
	}

	if live.Chart != declared.Chart {
		return Action{}, fmt.Errorf(
			"reading release %s: the cluster holds chart %q and the declaration names chart %q. "+
				"rename the release or remove the one that is there",
			id, live.Chart, declared.Chart)
	}

	if live.Version != strings.TrimPrefix(declared.Version, "v") {
		return Kept(fmt.Sprintf(
			"kept release %s, the cluster holds chart %s %s and the declaration names %s",
			id, live.Chart, live.Version, declared.Version)), nil
	}

	return Kept("kept release " + id), nil
}

func declaredRelease(spec map[string]any) (citypes.HelmRelease, error) {
	namespace, err := citypes.SpecString(spec, "namespace")
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	name, err := citypes.SpecString(spec, "name")
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	chart, err := citypes.SpecString(spec, "chart")
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	if namespace == "" || name == "" || chart == "" {
		return citypes.HelmRelease{}, fmt.Errorf(
			"reading release %s/%s: spec.namespace, spec.name and spec.chart are required",
			namespace, name)
	}

	id := namespace + "/" + name

	repository, err := declaredRepository(spec, id)
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	version, err := declaredVersion(spec, id)
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	values, err := citypes.SpecMap(spec, "values")
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	createNamespace, err := citypes.SpecBool(spec, "createNamespace")
	if err != nil {
		return citypes.HelmRelease{}, err
	}

	return citypes.HelmRelease{
		Namespace:       namespace,
		Name:            name,
		Chart:           chart,
		Version:         version,
		Repository:      repository,
		Values:          values,
		CreateNamespace: createNamespace,
	}, nil
}

func declaredRepository(spec map[string]any, id string) (string, error) {
	repository, err := citypes.SpecString(spec, "repository")
	if err != nil {
		return "", err
	}

	if repository == "" {
		return "", fmt.Errorf("reading release %s: spec.repository is required", id)
	}

	for _, scheme := range chartRepositorySchemes {
		if strings.HasPrefix(repository, scheme) {
			return repository, nil
		}
	}

	return "", fmt.Errorf(
		"reading release %s: spec.repository is %q, and a chart repository is reached over %s",
		id, repository, strings.Join(chartRepositorySchemes, " or "))
}

func declaredVersion(spec map[string]any, id string) (string, error) {
	version, err := citypes.SpecString(spec, "version")
	if err != nil {
		return "", err
	}

	if version == "" {
		return "", fmt.Errorf("reading release %s: spec.version is required", id)
	}

	if !exactChartVersion.MatchString(version) {
		return "", fmt.Errorf(
			"reading release %s: spec.version is %q, and one exact chart version written as "+
				"major.minor.patch with an optional leading v is required, such as 2.13.0 or v2.13.0",
			id, version)
	}

	return version, nil
}
