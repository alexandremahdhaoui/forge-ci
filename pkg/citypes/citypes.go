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

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alexandremahdhaoui/forge/pkg/forge"
)

const (
	DirtySuffix = "-dirty"

	DefaultBranch = "main"

	KindDependencyLock = "dependency-lock"

	ArtifactDir = ".forge-ci/artifacts"
	CarriedDir  = ".forge-ci/carried"
	PackMark    = ".forge-ci/pack-mark"
	PackList    = ".forge-ci/pack-list"

	RecordDir  = ".forge-ci/records"
	MembersDir = ".forge-ci/members"
	SignedDir  = ".forge-ci/signed"

	RegistryInArtifactDir = "registry/index.json"
	RegistryFile          = ArtifactDir + "/" + RegistryInArtifactDir

	ImageDir      = ArtifactDir + "/images"
	ImageListFile = ImageDir + "/index.json"

	ImageStatement = `{"critical":{"identity":{"docker-reference":"%s"},"image":{"docker-manifest-digest":"%s"},"type":"cosign container image signature"},"optional":{}}`

	KeyTest = "forge-ci signs this text only to test a private key"

	ImageKey  = `"[A-Za-z.]+":`
	ImageKeys = `"(schemaVersion|mediaType|manifests|config|layers|size|digest|platform|architecture|os|variant|artifactType)":`

	ImageListForm = `[{]"schemaVersion":2,"mediaType":"application/vnd[.]oci[.]image[.]index[.]v1[+]json","manifests":\[` +
		imageListEntry + `(,` + imageListEntry + `)*\][}]`
	ImagePlatformForm = `[{]"schemaVersion":2,"mediaType":"` + imagePlatformType + `",` +
		`"config":[{]"mediaType":"` + imageConfigType + `",` + imageContent + `[}],` +
		`"layers":\[(` + imageLayer + `(,` + imageLayer + `)*)?\][}]`

	imageContent      = `"size":[0-9]+,"digest":"sha256:[0-9a-f]{64}"`
	imagePlatformType = `application/vnd[.](oci[.]image[.]manifest[.]v1|docker[.]distribution[.]manifest[.]v2)[+]json`
	imageListEntry    = `[{]"mediaType":"` + imagePlatformType + `",` + imageContent +
		`(,"platform":[{]"architecture":"[a-z0-9_]+","os":"[a-z0-9]+"(,"variant":"[a-z0-9.]+")?[}])?(,"artifactType":"` + imageConfigType + `")?[}]`
	imageConfigType = `application/vnd[.](oci[.]image[.]config|docker[.]container[.]image)[.]v1[+]json`
	imageLayer      = `[{]"mediaType":"application/vnd[.](oci[.]image[.]layer[.]v1[.]tar([+](gzip|zstd))?|docker[.]image[.]rootfs[.]diff[.]tar([.]gzip)?)",` + imageContent + `[}]`
)

var SemverTag = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$`)

type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusPassed  Status = "passed"
	StatusFailed  Status = "failed"
)

type Resource struct {
	Kind          string         `json:"kind" jsonschema:"Resource kind, for example directory or table"`
	Name          string         `json:"name" jsonschema:"Unique name within the kind"`
	BootstrapOnly bool           `json:"bootstrapOnly,omitempty" jsonschema:"Realized by a bootstrap and never by an apply"`
	Spec          map[string]any `json:"spec,omitempty" jsonschema:"Kind specific properties"`
}

func (r Resource) ID() string {
	return r.Kind + "/" + r.Name
}

func (r Resource) String() string {
	kind := r.Kind
	if kind == "" {
		kind = "<no kind>"
	}

	name := r.Name
	if name == "" {
		name = "<no name>"
	}

	if len(r.Spec) == 0 {
		return kind + "/" + name + " holding no spec"
	}

	return kind + "/" + name + " holding spec keys " + strings.Join(slices.Sorted(maps.Keys(r.Spec)), ", ")
}

func (r Resource) GoString() string {
	return r.String()
}

type Ownership struct {
	Resource string `json:"resource" jsonschema:"Resource id, kind slash name"`
	Manager  string `json:"manager" jsonschema:"Alias of the manager that created it"`
}

type DeclareInput struct {
	Spec   map[string]any  `json:"spec,omitempty"`
	Root   string          `json:"root,omitempty"`
	Stages []DeclaredStage `json:"stages,omitempty"`
	Repos  []DeclaredRepo  `json:"repos,omitempty"`
}

type DeclaredStage struct {
	Name        string             `json:"name"`
	DisplayName string             `json:"displayName,omitempty"`
	Publishes   bool               `json:"publishes,omitempty"`
	Substages   []DeclaredSubstage `json:"substages,omitempty"`
}

type DeclaredSubstage struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName,omitempty"`
	Needs       []string `json:"needs,omitempty"`
	Uses        []string `json:"uses,omitempty"`
	Image       string   `json:"image,omitempty"`
	PublicKeys  string   `json:"publicKeys,omitempty"`
}

type DeclaredRepo struct {
	Name string `json:"name"`
}

type DeclareOutput struct {
	Resources   []Resource `json:"resources"`
	SecretNames []string   `json:"secretNames"`
}

const DefaultCommitPrefix = "forge-ci:"

func SelfReconcileMessage(prefix string) string {
	if prefix == "" {
		prefix = DefaultCommitPrefix
	}

	return prefix + " self reconcile"
}

type ReconcileInput struct {
	Manager      string         `json:"manager"`
	Resources    []Resource     `json:"resources"`
	Owned        []Ownership    `json:"owned,omitempty"`
	Bootstrap    bool           `json:"bootstrap,omitempty"`
	Spec         map[string]any `json:"spec,omitempty"`
	DryRun       bool           `json:"dryRun,omitempty"`
	Force        bool           `json:"force,omitempty"`
	CommitPrefix string         `json:"commitPrefix,omitempty"`
}

type ReconcileOutput struct {
	Owned       []Ownership `json:"owned"`
	Actions     []string    `json:"actions"`
	Changed     bool        `json:"changed,omitempty"`
	Published   bool        `json:"published,omitempty"`
	SecretNames []string    `json:"secretNames"`
}

type RepoCheckout struct {
	Name  string   `json:"name"`
	Path  string   `json:"path"`
	SHA   string   `json:"sha"`
	Needs []string `json:"needs,omitempty"`
}

type Target struct {
	Alias  string   `json:"alias"`
	Binary string   `json:"binary"`
	Args   []string `json:"args,omitempty"`
	In     []string `json:"in,omitempty"`
}

type RunInput struct {
	Revision    string            `json:"revision"`
	Version     string            `json:"version,omitempty"`
	Stage       string            `json:"stage"`
	Substage    string            `json:"substage"`
	Sync        bool              `json:"sync,omitempty"`
	Targets     []Target          `json:"targets"`
	Params      map[string]string `json:"params,omitempty"`
	Repos       []RepoCheckout    `json:"repos,omitempty"`
	Root        string            `json:"root"`
	SecretNames []string          `json:"secretNames,omitempty"`
	Spec        map[string]any    `json:"spec,omitempty"`
}

type ForgeResult struct {
	TestReports []forge.TestReport `json:"testReports,omitempty"`
	Artifacts   []forge.Artifact   `json:"artifacts,omitempty"`
}

type RunOutput struct {
	Status  Status       `json:"status"`
	Message string       `json:"message,omitempty"`
	Output  string       `json:"output,omitempty"`
	Forge   *ForgeResult `json:"forge,omitempty"`
}

type GateResult struct {
	Alias   string `json:"alias"`
	Status  Status `json:"status"`
	Message string `json:"message,omitempty"`
}

type GateInput struct {
	Run  Run            `json:"run"`
	Spec map[string]any `json:"spec,omitempty"`
}

type PromotionInput struct {
	Stage string         `json:"stage"`
	Runs  []Run          `json:"runs"`
	Spec  map[string]any `json:"spec,omitempty"`
}

type PromotionOutput struct {
	Advance bool   `json:"advance"`
	Reason  string `json:"reason"`
}

type ArtifactInput struct {
	Revision  string            `json:"revision" jsonschema:"The revision being released"`
	Version   string            `json:"version" jsonschema:"The semver tag to publish under"`
	TagPrefix string            `json:"tagPrefix,omitempty" jsonschema:"Namespace in front of the tag, empty for none"`
	Repos     map[string]string `json:"repos,omitempty" jsonschema:"Repo name to commit SHA"`
	Artifacts []forge.Artifact  `json:"artifacts,omitempty" jsonschema:"What forge built"`
	Spec      map[string]any    `json:"spec,omitempty" jsonschema:"Engine specific configuration"`
}

type ArtifactOutput struct {
	Published bool     `json:"published" jsonschema:"Whether anything was published"`
	URL       string   `json:"url,omitempty" jsonschema:"Where it landed"`
	Reason    string   `json:"reason,omitempty" jsonschema:"Why it did not publish"`
	Tagged    []string `json:"tagged,omitempty" jsonschema:"Repos that carry the tag now"`
	Index     string   `json:"index,omitempty" jsonschema:"The staged distribution index as JSON text"`
	Unsigned  []string `json:"unsigned,omitempty" jsonschema:"Files below the root that wait for a signature"`
}

type ArtifactPutInput struct {
	Revision  string           `json:"revision"`
	Artifacts []forge.Artifact `json:"artifacts"`
	Root      string           `json:"root"`
	Spec      map[string]any   `json:"spec,omitempty"`
}

type ArtifactPutOutput struct {
	Artifacts []forge.Artifact `json:"artifacts"`
}

type ArtifactGetInput struct {
	Revision  string           `json:"revision"`
	Artifacts []forge.Artifact `json:"artifacts"`
	Root      string           `json:"root"`
	InPlace   bool             `json:"inPlace,omitempty"`
	Spec      map[string]any   `json:"spec,omitempty"`
}

type ArtifactGetOutput struct {
	Artifacts []forge.Artifact `json:"artifacts"`
}

type Revision struct {
	ID        string            `json:"id"`
	CreatedAt time.Time         `json:"createdAt"`
	Repos     map[string]string `json:"repos,omitempty"`
	Dirty     []string          `json:"dirty,omitempty"`
}

type Run struct {
	Revision  string       `json:"revision"`
	Stage     string       `json:"stage"`
	Substage  string       `json:"substage"`
	Engine    string       `json:"engine"`
	Status    Status       `json:"status"`
	StartedAt time.Time    `json:"startedAt"`
	Duration  float64      `json:"duration"`
	Message   string       `json:"message,omitempty"`
	Output    string       `json:"output,omitempty"`
	Forge     *ForgeResult `json:"forge,omitempty"`
	Gates     []GateResult `json:"gates,omitempty"`
}

type StateGetInput struct {
	Kind string         `json:"kind"`
	Key  string         `json:"key,omitempty"`
	Spec map[string]any `json:"spec,omitempty"`
}

type StatePutInput struct {
	Kind    string         `json:"kind"`
	Key     string         `json:"key"`
	Payload string         `json:"payload"`
	Spec    map[string]any `json:"spec,omitempty"`
}

type StateGetOutput struct {
	Found   bool   `json:"found"`
	Payload string `json:"payload,omitempty"`
}

type StateListOutput struct {
	Keys []string `json:"keys"`
}

type TriggerOutput struct {
	Changed     bool   `json:"changed"`
	Reason      string `json:"reason,omitempty"`
	Fingerprint string `json:"fingerprint"`
}
