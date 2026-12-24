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

package citypes

const (
	TalosBundleNamespace = "kube-system"
	TalosBundleSecret    = "talos-secret-bundle"
	TalosBundleKey       = "bundle.yaml"

	TalosRecoveryBundleFile      = "secrets.yaml"
	TalosRecoveryTalosconfigFile = "talosconfig"
)

type TalosContext struct {
	Endpoints []string
	Node      string
}

type TalosCluster struct {
	Name              string
	Endpoint          string
	KubernetesVersion string
}
