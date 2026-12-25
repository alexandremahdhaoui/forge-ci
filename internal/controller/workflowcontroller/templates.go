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

package workflowcontroller

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

// File is one rendered workflow: its name (without extension) and its
// full content.
type File struct {
	Name    string
	Content string
}

// RenderAll renders every owned workflow plus the runner, when one is
// configured. Verbatim content wins over a kind's template.
func RenderAll(spec Spec) ([]File, error) {
	spec = spec.withDefaults()

	// A cache keyed by repos hashes the pipeline's repos, and a pipeline
	// that declares none has nothing to hash: refused rather than rendered
	// as a key over nothing that every run shares.
	if len(cachesKeyed(spec, CacheKeyRepos)) > 0 && len(spec.Repos) == 0 {
		return nil, errors.New("a cache keyed by repos needs the pipeline to declare repos, and it declares none")
	}

	files := make([]File, 0, len(spec.Workflows)+1)

	for _, w := range spec.Workflows {
		content, err := render(spec, w)
		if err != nil {
			return nil, err
		}

		files = append(files, File{Name: w.Name, Content: content})
	}

	if spec.Runner.Name != "" {
		files = append(files, File{Name: spec.Runner.Name, Content: renderRunner(spec)})
	}

	return files, nil
}

func render(spec Spec, w WorkflowSpec) (string, error) {
	if w.Content != "" {
		return w.Content, nil
	}

	switch w.Kind {
	case KindCommand:
		return renderCommand(spec, w)
	case KindFanOut:
		return renderFanOut(spec, w), nil
	case KindRelease:
		return renderRelease(spec, w), nil
	default:
		return "", fmt.Errorf("workflow %q: nothing renders kind %q", w.Name, w.Kind)
	}
}

func renderCommand(spec Spec, w WorkflowSpec) (string, error) {
	var b strings.Builder

	b.WriteString(w.Header)
	fmt.Fprintf(&b, "name: %s\n\non:\n", w.Name)

	writeOn(&b, w.On)

	job := w.Job
	if job == "" {
		job = "run"
	}

	if spec.Jobs == JobsWhole {
		b.WriteString("\n" + rightsWithToken("", w.Packages))
	} else {
		b.WriteString("\npermissions: {}\n")
	}

	fmt.Fprintf(&b, "\nconcurrency:\n  group: %s\n  cancel-in-progress: %t\n",
		spec.Concurrency.Group, spec.Concurrency.CancelInProgress)

	if spec.Jobs != JobsWhole {
		jobs, err := phasedJobs(spec, w)
		if err != nil {
			return "", err
		}

		writePhasedJobs(&b, spec, w, jobs)

		ids := make([]string, 0, len(jobs))
		for _, j := range jobs {
			ids = append(ids, j.id)
		}

		if err := writeReportJob(&b, spec, w, ids); err != nil {
			return "", err
		}

		return b.String(), nil
	}

	writeRunsOn(&b, spec, job)
	writePrelude(&b, spec, w.Secret, false)

	stepName := w.StepName
	if stepName == "" {
		stepName = "Run the command"
	}

	fmt.Fprintf(&b, "\n      - name: %s\n        id: phase\n", stepName)
	writeCommandEnv(&b, w, true)
	b.WriteString("        run: |\n")
	writeCapturedCommand(&b, w.Command, outcomeOutput(jobSelfReconcile, jobEvaluate))

	if w.Push {
		fmt.Fprintf(&b, "\n      - name: Push what the pipeline wrote\n        run: |\n          cd %s\n          git push origin HEAD:%s\n",
			spec.Dir, spec.Ref)
	}

	b.WriteString("    outputs:\n      outcome: ${{ steps.phase.outputs.outcome }}\n")

	if err := writeReportJob(&b, spec, w, []string{job}); err != nil {
		return "", err
	}

	return b.String(), nil
}

// writeOn renders what starts a command workflow. A cron and a dispatch
// event both take workflow_dispatch as well, always: a workflow only a
// schedule or another repo can fire cannot be tested by the person who just
// changed it, and an untestable workflow is how one of these went eight
// days without completing a single run.
func writeOn(b *strings.Builder, on OnSpec) {
	if on.Cron != "" {
		fmt.Fprintf(b, "  schedule:\n    - cron: \"%s\"\n  workflow_dispatch: {}\n", on.Cron)
	}

	if len(on.Events) > 0 {
		b.WriteString("  repository_dispatch:\n")
		writeList(b, "    ", "types", on.Events)
		b.WriteString("  workflow_dispatch: {}\n")
	}

	// A push to the repo the workflow lives on. Nothing dispatches when a
	// factory's own workspace files change, so its pipeline asks for this or
	// an edit to the pipeline never runs the pipeline. A push that touched
	// only the ignored paths never starts the run: the platform's own
	// filter, blind to what a file is for.
	if on.Push != nil {
		b.WriteString("  push:\n")
		writeList(b, "    ", "branches", on.Push.Branches)

		if len(on.Push.IgnorePaths) > 0 {
			writeList(b, "    ", "paths-ignore", quoted(on.Push.IgnorePaths))
		}
	}
}

func rightsWithToken(indent string, packages bool) string {
	rights := indent + "permissions:\n" + indent + "  contents: write\n"
	if packages {
		rights += indent + "  packages: write\n"
	}

	return rights
}

func writePrelude(b *strings.Builder, spec Spec, secret string, caches bool) {
	writeSetup(b, spec)

	if caches {
		writeContentCachesRestore(b, spec)
	}

	writeWorkspaceCheckout(b, spec, secret)
	writeToolchain(b, spec, caches)
}

// The fixed jobs of one phased apply. Every job stands the workspace up on
// its own and runs `<command> --phase <name>`; the jobs hand each other what
// they decided through the state repo, and the files the stages built cross
// between them as Actions artifacts under the directory the compute engine's
// put keeps them in.
//
// There are two fixed jobs and no more. A release is a substage, so the job
// that publishes is a stage job like any other, named by the pipeline. Every
// job after the evaluate one is named by the pipeline: one per stage, or one
// per substage with a promotion job per stage, as the spec's jobs key says.
// A stage may not take one of these two names.
const (
	jobSelfReconcile = "self-reconcile"
	jobEvaluate      = "evaluate"
	jobStages        = "stages"
	jobSign          = "sign"
)

// The two granularities of the stage jobs.
const (
	JobsPerStage    = "stage"
	JobsPerSubstage = "substage"
)

// The paths a job packs and unpacks are the compute engine's own, read
// from citypes so the renderer and the local put cannot disagree: every
// job that runs targets uploads the artifact directory under a name of its
// own and downloads every name this run has written so far, so a stage
// reads what the stages before it built - the stage that publishes
// included - on a runner that built none of it.
const (
	artifactDir = citypes.ArtifactDir
	carriedDir  = citypes.CarriedDir
	packMark    = citypes.PackMark
	packList    = citypes.PackList
)

// job is one rendered job of a phased workflow: its id, the step name a
// human reads, the flags after `--phase`, what it needs, and whether it
// carries built files out.
type job struct {
	id string
	// name is the job's title: what a person reads in a list of jobs, where
	// the platform would otherwise show the identifier. Derived from the
	// stage and substage names unless the pipeline declares a display name,
	// which is then used verbatim.
	name  string
	step  string
	flags string
	needs []string

	uses     []string
	earlier  []job
	stage    string
	substage string

	token     bool
	publishes bool
	caches    bool

	upload bool
	// gated says the job runs only on proceed: everything after evaluate.
	gated bool
	// capture is the phase whose one-word answer this job publishes as its
	// `outcome` output: the last `<phase>: <word>` line of the report. The
	// two fixed jobs set it; a stage job answers nothing a later job reads.
	capture string
}

func phasedJobs(spec Spec, w WorkflowSpec) ([]job, error) {
	if w.Push {
		return nil, fmt.Errorf("workflow %q: push needs jobs: %s, because a job that only tests or builds has no token to push with", w.Name, JobsWhole)
	}

	jobs := []job{
		{
			id: jobSelfReconcile, name: "Reconcile CI resources",
			step: "Reconcile CI resources", flags: "--phase " + jobSelfReconcile,
			capture: jobSelfReconcile, token: true,
		},
		{
			id: jobEvaluate, name: "Evaluate next steps",
			step: "Evaluate next steps", flags: "--phase " + jobEvaluate,
			needs: []string{jobSelfReconcile}, capture: jobEvaluate, token: true,
		},
	}

	if len(spec.Stages) == 0 {
		return append(jobs, job{
			id: jobStages, name: "Run the stages", step: "Run the stages",
			flags: "--phase stages",
			needs: []string{jobEvaluate}, gated: true, upload: true, token: true, publishes: true,
		}), nil
	}

	var (
		prev    []string
		earlier []job
	)

	signatureOf := w.Signature.Stage

	for i, stage := range spec.Stages {
		if stage.Name == jobSelfReconcile || stage.Name == jobEvaluate {
			return nil, fmt.Errorf("stage %q takes the name of a fixed job; %s and %s are reserved",
				stage.Name, jobSelfReconcile, jobEvaluate)
		}

		if i > 0 && spec.Stages[i-1].Name == signatureOf {
			jobs = append(jobs, job{id: jobSign, needs: append([]string{jobEvaluate}, prev...), uses: slices.Clone(prev), gated: true})
			prev = append(prev, jobSign)
			signatureOf = ""
		}

		common := job{
			gated: true, upload: true, earlier: earlier, stage: stage.Name,
			token: stage.Publishes, publishes: stage.Publishes,
		}

		var ofStage []job

		if spec.Jobs != JobsPerSubstage {
			one := common
			one.id, one.name = stage.Name, stageTitle(stage)
			one.step = "Run stage " + stage.Name
			one.flags = "--phase stages --stage " + stage.Name
			one.needs = append([]string{jobEvaluate}, prev...)
			one.uses = usedJobs(spec, w.Signature, stageUses(stage))
			ofStage = append(ofStage, one)
		} else {
			for _, sub := range stage.Substages {
				siblings := make([]string, 0, len(sub.Needs))
				for _, n := range sub.Needs {
					siblings = append(siblings, stage.Name+"-"+n)
				}

				one := common
				one.id, one.name, one.substage = stage.Name+"-"+sub.Name, substageTitle(stage, sub), sub.Name
				one.step = "Run " + stage.Name + " " + sub.Name
				one.flags = "--phase stages --stage " + stage.Name + " --substage " + sub.Name
				one.needs = slices.Concat([]string{jobEvaluate}, prev, siblings)
				one.uses = dedupe(append(usedJobs(spec, w.Signature, sub.Uses), siblings...))
				ofStage = append(ofStage, one)
			}
		}

		prev = nil
		for _, one := range ofStage {
			prev = append(prev, one.id)
		}

		jobs = append(jobs, ofStage...)
		earlier = slices.Concat(earlier, ofStage)
	}

	if signatureOf != "" {
		return nil, fmt.Errorf("workflow %q: signature names the stage %q, and the pipeline has no such stage in front of another stage", w.Name, signatureOf)
	}

	allowCaches(jobs)

	seen := map[string]bool{}

	for i, j := range jobs {
		jobs[i].needs = dedupe(j.needs)

		if seen[j.id] {
			return nil, fmt.Errorf("two jobs would be named %q; a stage and a substage of another stage collide", j.id)
		}

		seen[j.id] = true
	}

	return jobs, nil
}

func allowCaches(jobs []job) {
	reachesTheRelease := map[string]bool{}

	for i, j := range slices.Backward(jobs) {
		if j.token || reachesTheRelease[j.id] {
			for _, used := range j.uses {
				reachesTheRelease[used] = true
			}
		}

		jobs[i].caches = !j.token && !reachesTheRelease[j.id]
	}
}

func writeSignatureJob(b *strings.Builder, spec Spec, w WorkflowSpec, j job) {
	fmt.Fprintf(b, "  %s:\n    name: Sign the registry of engines\n", j.id)
	writeList(b, "    ", "needs", j.needs)
	fmt.Fprintf(b, "    if: needs.%s.outputs.outcome == 'proceed'\n    runs-on: %s\n    permissions: {}\n    steps:", jobEvaluate, spec.RunsOn)

	archives := make([]string, 0, len(j.uses))

	for _, used := range j.uses {
		archives = append(archives, "built-"+used+tarExt(spec))
		fmt.Fprintf(b, "\n      - name: Bring back what %s built\n        uses: %s\n        with:\n          pattern: built-${{ github.run_id }}-%s\n          merge-multiple: true\n",
			used, spec.Actions.DownloadArtifact, used)
	}

	b.WriteString(strings.NewReplacer(
		"<archives>", strings.Join(archives, " "),
		"<stage>", w.Signature.Stage,
		"<secret>", w.Signature.Secret,
		"<upload>", spec.Actions.UploadArtifact,
		"<registry>", citypes.RegistryInArtifactDir,
		"<days>", strconv.Itoa(spec.Carry.Retention),
		"<repo>", spec.Repo,
		"<ext>", tarExt(spec),
		"<evaluate>", jobEvaluate,
		"<job>", j.id,
	).Replace(`
      - name: Sign the registry with openssl
        id: sign
        env:
          REVISION: ${{ needs.<evaluate>.outputs.revision }}
          <secret>: ${{ secrets.<secret> }}
        run: |
          for archive in <archives>; do
            if [ -f "$archive" ] && tar -tf "$archive" | grep -x <registry> > found; then
              tar -xOf "$archive" <registry> > index.json
            fi
          done
          if [ ! -f index.json ]; then
            echo "the stage <stage> wrote no registry, so nothing waits for a signature"
            echo signed=false >> "$GITHUB_OUTPUT"
            exit 0
          fi
          if ! grep -E "\"revision\": *\"$REVISION\"" index.json > found; then
            echo "::error::The registry belongs to another revision than $REVISION, which this run releases, so nothing signs it."
            exit 1
          fi
          if [ -z "$<secret>" ]; then
            echo "::error::The secret <secret> is missing, so nothing can sign the registry of engines. Store the private key as the secret <secret> of <repo>."
            exit 1
          fi
          mkdir -p "$(dirname <registry>)"
          if ! printf '%s\n' "$<secret>" | openssl pkeyutl -sign -rawin -inkey /dev/stdin -in index.json -out <registry>.sig; then
            echo "::error::The secret <secret> holds no private Ed25519 key in the PEM form that openssl genpkey writes."
            exit 1
          fi
          tar -caf built-<job><ext> <registry>.sig
          echo signed=true >> "$GITHUB_OUTPUT"

      - name: Keep the signature for the jobs after this one
        if: steps.sign.outputs.signed == 'true'
        uses: <upload>
        with:
          name: built-${{ github.run_id }}-<job>
          path: built-<job><ext>
          retention-days: <days>
`))
}

func stageTitle(stage citypes.DeclaredStage) string {
	if stage.DisplayName != "" {
		return stage.DisplayName
	}

	return stage.Name
}

func substageTitle(stage citypes.DeclaredStage, sub citypes.DeclaredSubstage) string {
	if sub.DisplayName != "" {
		return sub.DisplayName
	}

	return stageTitle(stage) + " › " + sub.Name
}

func stageUses(stage citypes.DeclaredStage) []string {
	var out []string

	for _, sub := range stage.Substages {
		out = append(out, sub.Uses...)
	}

	return out
}

func usedJobs(spec Spec, signature SignatureSpec, uses []string) []string {
	ids := make([]string, 0, len(uses))

	for _, u := range uses {
		stage, sub, _ := strings.Cut(u, "/")

		if stage == signature.Stage {
			ids = append(ids, jobSign)
		}

		if spec.Jobs == JobsPerSubstage {
			ids = append(ids, stage+"-"+sub)
		} else {
			ids = append(ids, stage)
		}
	}

	return dedupe(ids)
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}

	for _, s := range in {
		if !seen[s] {
			out = append(out, s)
			seen[s] = true
		}
	}

	return out
}

func writePhasedJobs(b *strings.Builder, spec Spec, w WorkflowSpec, jobs []job) {
	b.WriteString("\njobs:\n")

	for _, j := range jobs {
		if j.id == jobSign && w.Signature.Stage != "" {
			writeSignatureJob(b, spec, w, j)

			continue
		}

		fmt.Fprintf(b, "  %s:\n", j.id)

		if j.name != "" {
			fmt.Fprintf(b, "    name: %s\n", j.name)
		}

		if len(j.needs) > 0 {
			writeList(b, "    ", "needs", j.needs)
		}

		if j.id == jobEvaluate {
			fmt.Fprintf(b, "    if: needs.%s.outputs.outcome == '%s'\n", jobSelfReconcile, "converged")
		}

		if j.gated {
			fmt.Fprintf(b, "    if: needs.%s.outputs.outcome == '%s'\n", jobEvaluate, "proceed")
		}

		if j.capture != "" {
			b.WriteString("    outputs:\n      outcome: ${{ steps.phase.outputs.outcome }}\n")
		}

		if j.id == jobEvaluate {
			b.WriteString("      revision: ${{ steps.phase.outputs.revision }}\n")
		}

		fmt.Fprintf(b, "    runs-on: %s\n", spec.RunsOn)

		if j.token {
			b.WriteString(rightsWithToken("    ", w.Packages && j.publishes))
		} else {
			b.WriteString("    permissions: {}\n")
		}

		if spec.image != "" {
			fmt.Fprintf(b, "    container:\n      image: %s\n", spec.image)
		}

		b.WriteString("    steps:\n")

		if j.token {
			writePrelude(b, spec, w.Secret, j.caches)
		} else {
			writeMembersRestore(b, spec)
			writePrelude(b, spec, "", j.caches)
		}

		for _, before := range j.earlier {
			fmt.Fprintf(b, "\n      - name: Bring back the record of %s\n        uses: %s\n        with:\n          name: record-${{ github.run_id }}-%s\n          path: %s\n",
				before.id, spec.Actions.DownloadArtifact, before.id, recordDirectory(before))
		}

		if len(j.uses) > 0 {
			for _, used := range j.uses {
				fmt.Fprintf(b, "\n      - name: Bring back what %s built\n        uses: %s\n        with:\n          pattern: built-${{ github.run_id }}-%s\n          merge-multiple: true\n          path: %s\n", used, spec.Actions.DownloadArtifact, used, carriedDir)
			}

			fmt.Fprintf(b, "\n      - name: Unpack it\n        run: |\n          mkdir -p %s\n          for f in %s/*%s; do\n            [ -e \"$f\" ] || continue\n            tar -x%sf \"$f\" -C %s\n          done\n", artifactDir, carriedDir, tarExt(spec), tarZ(spec), artifactDir)
		}

		if j.upload {
			fmt.Fprintf(b, "\n      - name: Mark what was here before this job ran\n        run: |\n          mkdir -p %s\n          touch %s\n", artifactDir, packMark)
		}

		fmt.Fprintf(b, "\n      - name: %s\n        id: phase\n", j.step)
		writeCommandEnv(b, w, j.token)
		b.WriteString("        run: |\n")

		command := strings.TrimSpace(w.Command) + " " + j.flags
		if j.gated {
			command += " --revision ${{ needs." + jobEvaluate + ".outputs.revision }}"
		}

		switch {
		case j.id == jobEvaluate:
			writeCapturedCommand(b, command, outcomeOutput(j.capture),
				"echo \"revision=$(sed -n 's/^revision //p' "+phaseOut+" | head -n 1)\" >> \"$GITHUB_OUTPUT\"")
		case j.capture != "":
			writeCapturedCommand(b, command, outcomeOutput(j.capture))
		default:
			writeIndented(b, command)
		}

		if j.upload {
			fmt.Fprintf(b, "\n      - name: Pack what this job built\n        id: pack\n        run: |\n          if [ -d %s ]; then\n            find %s -type f -newer %s -printf '%%P\\n' > %s\n          else\n            : > %s\n          fi\n          if [ -s %s ]; then\n            mkdir -p %s\n            tar -c%sf %s/built-%s%s -C %s -T %s\n            echo packed=true >> \"$GITHUB_OUTPUT\"\n          else\n            echo packed=false >> \"$GITHUB_OUTPUT\"\n          fi\n",
				artifactDir, artifactDir, packMark, packList, packList, packList, carriedDir, tarZ(spec), carriedDir, j.id, tarExt(spec), artifactDir, packList)
			fmt.Fprintf(b, "\n      - name: Keep what this job built for the jobs after it\n        if: steps.pack.outputs.packed == 'true'\n        uses: %s\n        with:\n          name: built-${{ github.run_id }}-%s\n          path: %s/built-%s%s\n          retention-days: %d\n", spec.Actions.UploadArtifact, j.id, carriedDir, j.id, tarExt(spec), spec.Carry.Retention)
		}

		if j.stage != "" {
			path := recordDirectory(j)
			if j.substage != "" {
				path += "/" + j.substage + ".json"
			}

			fmt.Fprintf(b, "\n      - name: Keep the record of this job\n        uses: %s\n        with:\n          name: record-${{ github.run_id }}-%s\n          path: %s\n          include-hidden-files: true\n          if-no-files-found: error\n          retention-days: %d\n",
				spec.Actions.UploadArtifact, j.id, path, spec.Carry.Retention)
		}

		if j.id == jobEvaluate && slices.ContainsFunc(jobs, func(other job) bool { return !other.token && other.id != jobSign }) {
			writeMembersKeep(b, spec)
		}

		if j.caches {
			writeContentCachesSave(b, spec)
		}
	}
}

func recordDirectory(j job) string {
	return citypes.RecordDir + "/${{ needs." + jobEvaluate + ".outputs.revision }}/" + j.stage
}

const (
	membersDir      = citypes.MembersDir
	membersArchive  = membersDir + ".tar"
	privateRepoOnly = "github.event.repository.private"
)

func writeMembersKeep(b *strings.Builder, spec Spec) {
	b.WriteString(strings.NewReplacer(
		"<private>", privateRepoOnly, "<members>", membersDir, "<archive>", membersArchive,
		"<upload>", spec.Actions.UploadArtifact, "<days>", strconv.Itoa(spec.Carry.Retention),
	).Replace(`
      - name: Pack the private members for the jobs without a token
        if: <private> && steps.phase.outputs.outcome == 'proceed'
        run: |
          for member in */; do
            [ -e "${member}.git" ] || continue
            address=$(git -C "$member" config --get remote.origin.url)
            name=${address#*github.com[:/]}
            git clone --quiet --mirror "$member" "<members>/${name%.git}.git"
          done
          tar -cf <archive> -C <members> .

      - name: Keep the private members for the jobs without a token
        if: <private> && steps.phase.outputs.outcome == 'proceed'
        uses: <upload>
        with:
          name: members-${{ github.run_id }}
          path: <archive>
          include-hidden-files: true
          if-no-files-found: error
          retention-days: <days>
`))
}

func writeMembersRestore(b *strings.Builder, spec Spec) {
	b.WriteString(strings.NewReplacer(
		"<private>", privateRepoOnly, "<members>", membersDir, "<archive>", membersArchive,
		"<download>", spec.Actions.DownloadArtifact, "<directory>", path.Dir(membersArchive),
	).Replace(`
      - name: Bring back the private members
        if: <private>
        uses: <download>
        with:
          name: members-${{ github.run_id }}
          path: <directory>

      - name: Read every member without a token
        run: |
          git config --global url."https://github.com/".insteadOf "git@github.com:"
          if [ -f <archive> ]; then
            mkdir -p <members>
            tar --no-same-owner -xf <archive> -C <members>
            for member in <members>/*/*.git; do
              name=${member#<members>/}
              for address in git@github.com: https://github.com/; do
                git config --global --add url."file://$PWD/${member%.git}".insteadOf "$address${name%.git}"
              done
            done
          fi
`))
}

// tarExt is the carried tarball's extension, and tarZ the tar flag that
// makes it: gzip or nothing, as carry.compression says.
func tarExt(spec Spec) string {
	if spec.Carry.Compression == CompressionNone {
		return ".tar"
	}

	return ".tar.gz"
}

func tarZ(spec Spec) string {
	if spec.Carry.Compression == CompressionNone {
		return ""
	}

	return "z"
}

func writeCommandEnv(b *strings.Builder, w WorkflowSpec, secrets bool) {
	builtIn, secret := w.Token && secrets, w.Secret != "" && secrets

	if len(w.PayloadEnv) == 0 && !builtIn && !secret {
		return
	}

	b.WriteString("        env:\n")

	if builtIn {
		b.WriteString("          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}\n")
	}

	if secret {
		fmt.Fprintf(b, "          %s: ${{ secrets.%s }}\n", w.Secret, w.Secret)
	}

	for _, field := range w.PayloadEnv {
		fmt.Fprintf(b, "          %s: ${{ github.event.client_payload.%s }}\n",
			strings.ToUpper(field), field)
	}
}

const phaseOut = `"$RUNNER_TEMP/phase.out"`

func writeCapturedCommand(b *strings.Builder, command string, outputs ...string) {
	writeIndented(b, "{ set +e; (\nset -e\n"+strings.TrimSpace(command)+"\n); echo \"$?\" > \"$RUNNER_TEMP/phase.status\"; } | tee "+phaseOut+"\n"+
		strings.Join(outputs, "\n")+"\n"+
		"exit \"$(cat \"$RUNNER_TEMP/phase.status\")\"")
}

func outcomeOutput(phases ...string) string {
	var sed strings.Builder

	for _, phase := range phases {
		fmt.Fprintf(&sed, " -e 's/^%s: //p'", phase)
	}

	return "echo \"outcome=$(sed -n" + sed.String() + " " + phaseOut + " | tail -n 1)\" >> \"$GITHUB_OUTPUT\""
}

func writeList(b *strings.Builder, indent, key string, items []string) {
	fmt.Fprintf(b, "%s%s:\n", indent, key)

	for _, item := range items {
		fmt.Fprintf(b, "%s  - %s\n", indent, item)
	}
}

func quoted(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, `"`+strings.ReplaceAll(item, `"`, `\"`)+`"`)
	}

	return out
}

const jobReport = "report"

func writeReportJob(b *strings.Builder, spec Spec, w WorkflowSpec, needs []string) error {
	if !w.ReportFailure {
		return nil
	}

	if slices.Contains(needs, jobReport) {
		return fmt.Errorf("workflow %q: a job takes the name %q, and the report job of a workflow that reports failure holds that name",
			w.Name, jobReport)
	}

	title := strings.ReplaceAll(spec.FailureReport.Title, "{{.Workflow}}", w.Name)

	fmt.Fprintf(b, `
  %s:
    name: Report the result of this run
`, jobReport)
	writeList(b, "    ", "needs", needs)
	fmt.Fprintf(b, `    if: always()
    runs-on: %s
    permissions:
      issues: write
    steps:
      - name: Report the result of this run
        env:
          TOKEN: ${{ github.token }}
          TITLE: "%s"
          RESULTS: ${{ join(needs.*.result, ' ') }}
          OUTCOMES: %s
        run: |
          verdict=green
          for outcome in $OUTCOMES; do
            case "$outcome" in
              superseded|skip) verdict=none ;;
            esac
          done
          for result in $RESULTS; do
            case "$result" in
              success) ;;
              failure) verdict=failed; break ;;
              *) verdict=none ;;
            esac
          done
          if [ "$verdict" = none ]; then
            echo "no job failed and the run did not finish green, so it reports nothing: results $RESULTS, outcomes $OUTCOMES"
            exit 0
          fi
          github() {
            curl -fsS \
              -H "Authorization: Bearer $TOKEN" \
              -H "Accept: application/vnd.github+json" \
              "$@"
          }
          issues="$GITHUB_API_URL/repos/$GITHUB_REPOSITORY/issues"
          run="$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
          open=$(github "$issues?state=open&per_page=100")
          number=$(printf '%%s\n' "$open" \
            | { grep -oE '"(number|title)": *("[^"]*"|[0-9]+)' || true; } \
            | awk -v title="$TITLE" '
                /^"number"/ { sub(/^"number": */, ""); last = $0; next }
                { sub(/^"title": *"/, ""); sub(/"$/, "") }
                $0 == title && found == "" { found = last }
                END { print found }')
          if [ "$verdict" = failed ] && [ -z "$number" ]; then
            github -X POST "$issues" -d "{\"title\":\"$TITLE\",\"body\":\"%s\"}"
            exit 0
          fi
          if [ "$verdict" = failed ]; then
            github -X POST "$issues/$number/comments" -d "{\"body\":\"$run failed.\"}"
            exit 0
          fi
          if [ -z "$number" ]; then
            echo "every job succeeded and no issue is open, so there is nothing to close"
            exit 0
          fi
          github -X POST "$issues/$number/comments" -d "{\"body\":\"$run succeeded in every job, so this run closes the issue.\"}"
          github -X PATCH "$issues/$number" -d '{"state":"closed","state_reason":"completed"}'
`, spec.RunsOn, title, neededOutcomes(needs), spec.FailureReport.Body)

	return nil
}

func neededOutcomes(needs []string) string {
	outcomes := make([]string, 0, len(needs))

	for _, need := range needs {
		outcomes = append(outcomes, "${{ needs."+need+".outputs.outcome }}")
	}

	return strings.Join(outcomes, " ")
}

// renderFanOut tells every consumer about a new tag through a
// repository_dispatch.
func renderFanOut(spec Spec, w WorkflowSpec) string {
	var b strings.Builder

	b.WriteString(w.Header)

	tag := w.TagPattern
	if tag == "" {
		tag = "v*"
	}

	apiBase := w.APIBaseURL
	if apiBase == "" {
		apiBase = defaultAPIBaseURL
	}

	fmt.Fprintf(&b, `name: %s

on:
  push:
    tags:
      - "%s"

jobs:
  dispatch:
    runs-on: %s
    strategy:
      matrix:
`, w.Name, tag, spec.RunsOn)
	writeList(&b, "        ", "consumer", w.Consumers)
	fmt.Fprintf(&b, `    steps:
      - name: Tell ${{ matrix.consumer }}
        run: |
          curl -sS -X POST \
            -H "Authorization: Bearer ${{ secrets.%s }}" \
            -H "Accept: application/vnd.github+json" \
            "%s/repos/${{ github.repository_owner }}/${{ matrix.consumer }}/dispatches" \
            -d '{"event_type":"%s","client_payload":{"tag":"${{ github.ref_name }}"}}'
`, w.Secret, apiBase, w.EventType)

	return b.String()
}

// renderRelease is fully generic: tag one commit and publish a release,
// idempotently, with the workflow's own token.
//
// It runs the toolchain rather than a CLI the runner happens to ship. Both
// halves are separately idempotent and a tag that already points elsewhere
// is refused, which is a rule with a test in releasecontroller rather than a
// shell `if` in generated YAML that nothing can reach.
//
// Its prelude is the command job's, verbatim through the same three
// helpers: the container when the factory names one, the toolchain install
// otherwise, and the workspace checkout either way.
//
// The workspace is not optional here even though this job only writes one
// tag. A toolchain script does `cd <member> && go install`, so it needs the
// members on disk; a lone actions/checkout of this repo makes that step die
// on a directory that does not exist, which is the failure this whole
// mechanism was built to delete. Sharing the prelude is what stops the two
// jobs drifting into one that works and one that does not.
func renderRelease(spec Spec, w WorkflowSpec) string {
	var b strings.Builder

	b.WriteString(w.Header)
	fmt.Fprintf(&b, `name: %s

on:
  workflow_dispatch:
    inputs:
      tag:
        description: semver tag to publish
        required: true
      sha:
        description: commit the tag points at
        required: true

permissions:
  contents: write
`, w.Name)

	writeRunsOn(&b, spec, "release")
	writePrelude(&b, spec, w.Secret, false)
	fmt.Fprintf(&b, `
      - name: Publish the release
        env:
          GITHUB_TOKEN: ${{ github.token }}
          TAG: ${{ inputs.tag }}
          SHA: ${{ inputs.sha }}
        run: |
          forge-ci release --repo "$GITHUB_REPOSITORY" --dir %s --tag "$TAG" --sha "$SHA"
`, spec.Dir)

	return b.String()
}

// renderRunner is the run tool's dispatch target: it builds the same
// workspace as every command workflow and executes the dispatched target
// script at the workspace root. The run name echoes the marker, which is
// what the run tool correlates on.
func renderRunner(spec Spec) string {
	var b strings.Builder

	fmt.Fprintf(&b, `# The remote compute runner: the github compute engine dispatches this
# workflow with a unique marker and the target script, then correlates
# the run by the marker in its name and polls it to conclusion.
name: %s
run-name: run ${{ inputs.marker }}

on:
  workflow_dispatch:
    inputs:
      marker:
        description: correlation marker echoed in the run name
        required: true
      script:
        description: target commands executed at the workspace root
        required: true

permissions:
  contents: write
`, spec.Runner.Name)
	writeRunsOn(&b, spec, "run")
	writePrelude(&b, spec, spec.Runner.Secret, false)
	b.WriteString(`
      - name: Run the targets
        run: |
`)

	if spec.Runner.SetupScript != "" {
		writeIndented(&b, spec.Runner.SetupScript)
	}

	b.WriteString("          ${{ inputs.script }}\n")

	return b.String()
}

// writeSetup renders the spec's setup actions. The instance names its
// own toolchain actions here; forge-ci renders whatever it is handed.
func writeSetup(b *strings.Builder, spec Spec) {
	for i, step := range spec.Setup {
		if i > 0 {
			b.WriteString("\n")
		}

		fmt.Fprintf(b, "      - uses: %s\n", step.Uses)

		if len(step.With) == 0 {
			continue
		}

		b.WriteString("        with:\n")

		keys := make([]string, 0, len(step.With))
		for k := range step.With {
			keys = append(keys, k)
		}

		sort.Strings(keys)

		for _, k := range keys {
			fmt.Fprintf(b, "          %s: \"%s\"\n", k, step.With[k])
		}
	}
}

// writeWorkspaceCheckout renders the two things a runner needs before it has
// a toolchain: credentials for private members, then the instance's own seed
// command. The seed is verbatim, because forge-ci names no toolchain and no
// bootstrap verb.
//
// This rendered five hand-written lines once. They cloned the factory, ran
// its place script from the directory above it, cloned the repo a second
// time, and passed relative paths across two directory levels. Two of those
// lines carried bugs and every scheduled run failed for a week. The seed
// command already stands a workspace up in one call, so the reimplementation
// is gone rather than repaired.
// writeWorkspaceCheckout stands the workspace up around this repo.
//
// The insteadOf line is written only when there is a secret to write into
// it. A workflow that named none used to render `${{ secrets. }}`, which
// Actions expands to nothing: the rewrite then maps every ssh remote to an
// unauthenticated https one and the clone of the first private member fails
// on a credential that was never there. ParseSpec refuses that config, and
// this refuses to render it either way, because a half-written credential
// line is worse than an absent one.
// actionAt is one of a cache action's entry points: the pinned action with
// "restore" is the same pin under its restore path.
func actionAt(action, entry string) string {
	if i := strings.LastIndex(action, "@"); i >= 0 {
		return action[:i] + "/" + entry + action[i:]
	}

	return action + "/" + entry
}

// display is a cache's name as a person reads it in a step title.
func display(name string) string {
	return strings.ReplaceAll(name, "-", " ")
}

// writeContentCachesRestore brings back every content-keyed cache a
// previous run saved, before the bootstrap, so it reuses what an earlier
// run installed instead of downloading it again. The restore key is a
// prefix: the newest saved cache for this OS wins whatever it holds, which
// is right for a store that converges on its own - an entry that no longer
// matches its description is rebuilt and a missing one installs - so a
// stale cache costs one rebuild, never a lie.
func writeContentCachesRestore(b *strings.Builder, spec Spec) {
	for _, cache := range cachesKeyed(spec, CacheKeyContent) {
		fmt.Fprintf(b, `
      - name: Restore the %s
        id: %s
        uses: %s
        with:
          path: %s
          key: %s-${{ runner.os }}-${{ github.run_id }}
          restore-keys: |
            %s-${{ runner.os }}-
`, display(cache.Name), cache.Name, actionAt(spec.Actions.Cache, "restore"),
			pathList(cache.Paths), cache.Name, cache.Name)
	}
}

// writeContentCachesSave saves every content-keyed cache under a key
// derived from its own content, and only when this job's copy is not the
// one the restore already found. It runs whatever the pipeline concluded:
// the store a red run installed is just as reusable as a green one's.
//
// The condition is the whole point. A save whose key already exists is
// rejected by the cache service, but only AFTER the action has archived the
// path to find that out - half a gigabyte of tar and zstd, measured at 60 to
// 70 seconds, in every job of every run, to upload nothing. Comparing the
// content key with the key the restore matched skips the archive as well as
// the upload, and a job that did install something still saves, because its
// key no longer matches what it started from.
func writeContentCachesSave(b *strings.Builder, spec Spec) {
	for _, cache := range cachesKeyed(spec, CacheKeyContent) {
		first := cache.Paths[0]

		fmt.Fprintf(b, `
      - name: Name the %s by its content
        id: %s-key
        if: always()
        run: |
          echo "key=$(find %s -mindepth 1 -maxdepth 4 2>/dev/null | sort | sha256sum | cut -c1-16)" >> "$GITHUB_OUTPUT"
          echo "present=$([ -d %s ] && echo true || echo false)" >> "$GITHUB_OUTPUT"

      - name: Save the %s
        if: always() && steps.%s-key.outputs.present == 'true' && steps.%s.outputs.cache-matched-key != format('%s-{0}-{1}', runner.os, steps.%s-key.outputs.key)
        uses: %s
        with:
          path: %s
          key: %s-${{ runner.os }}-${{ steps.%s-key.outputs.key }}
`, display(cache.Name), cache.Name, strings.Join(cache.Paths, " "), first,
			display(cache.Name), cache.Name, cache.Name, cache.Name, cache.Name,
			actionAt(spec.Actions.Cache, "save"), pathList(cache.Paths), cache.Name, cache.Name)
	}
}

// pathList renders a cache's paths as the action's path input: one path
// inline, several as a block.
func pathList(paths []string) string {
	if len(paths) == 1 {
		return paths[0]
	}

	var b strings.Builder

	b.WriteString("|")

	for _, p := range paths {
		b.WriteString("\n            " + p)
	}

	return b.String()
}

// cachesKeyed is the spec's caches with one key kind, in the order
// declared.
func cachesKeyed(spec Spec, key string) []CacheSpec {
	if spec.Caches == nil {
		return nil
	}

	out := []CacheSpec{}

	for _, cache := range *spec.Caches {
		if cache.Key == key {
			out = append(out, cache)
		}
	}

	return out
}

func writeWorkspaceCheckout(b *strings.Builder, spec Spec, secret string) {
	b.WriteString(`
      - name: Check out the workspace around this repo
        run: |
`)

	if secret != "" {
		owner, _, _ := strings.Cut(spec.Repo, "/")

		fmt.Fprintf(b,
			`          git config --global url."https://x-access-token:${{ secrets.%[1]s }}@github.com/".insteadOf "git@github.com:"
          git config --global url."https://x-access-token:${{ secrets.%[1]s }}@github.com/%[2]s/".insteadOf "https://github.com/%[2]s/"
`, secret, owner)
	}

	writeIndented(b, spec.Workspace.BootstrapCommand)
}

// writeRunsOn opens the jobs block and names where the job executes.
//
// A container image supplies the toolchain, so the install step disappears
// with it - but not the checkout: a container carries tools and not a
// workspace, and the members still have to be cloned. Only the two jobs that
// build a workspace take one; a fan-out only curls a dispatch, so it is
// content with whatever the runner ships.
func writeRunsOn(b *strings.Builder, spec Spec, job string) {
	fmt.Fprintf(b, "\njobs:\n  %s:\n    runs-on: %s\n", job, spec.RunsOn)

	if spec.image != "" {
		fmt.Fprintf(b, "    container:\n      image: %s\n", spec.image)
	}

	b.WriteString("    steps:\n")
}

// writeToolchain renders the instance's verbatim toolchain script, with the
// repos-keyed caches restored before it and saved after it.
// forge-ci names no toolchain; the words are the spec's.
//
// No script means the job's container already carries the toolchain, and the
// step goes rather than being emitted empty: a `run: |` with nothing under it
// is not valid YAML. A repos-keyed cache still renders around the place the
// script would be.
func writeToolchain(b *strings.Builder, spec Spec, allowed bool) {
	var caches []CacheSpec
	if allowed {
		caches = cachesKeyed(spec, CacheKeyRepos)
	}

	for _, cache := range caches {
		writeReposCacheRestore(b, spec, cache)
	}

	if spec.Workspace.ToolchainScript != "" {
		b.WriteString(`
      - name: Install the toolchain from the workspace
        run: |
`)
		writeIndented(b, spec.Workspace.ToolchainScript)
	}

	for _, cache := range caches {
		writeReposCacheSave(b, spec, cache)
	}
}

// writeReposCacheRestore brings back what an earlier job of the same
// checkout saved. The key is the HEAD of every repo the pipeline declares,
// hashed after the checkout, and it is exact: a toolchain built from the
// members is a function of their shas, so a different set rebuilds and a
// prefix match would hand a job the toolchain of some other commit. The
// script still runs on a hit - it is the instance's own words and this
// engine cannot split it - and finds its work already done.
//
// The repos are the ones the pipeline declares, handed in at declare time,
// so every job of a run computes one key: a hash over every directory under
// the root would move whenever a stage wrote into a repo the revision does
// not cover, and the jobs after it would each save a copy.
func writeReposCacheRestore(b *strings.Builder, spec Spec, cache CacheSpec) {
	names := make([]string, 0, len(spec.Repos))
	for _, r := range spec.Repos {
		names = append(names, r.Name)
	}

	fmt.Fprintf(b, `
      - name: Name the %s by the members it is built from
        id: %s-key
        run: |
          echo "key=$(for d in %s; do git -C "$d" rev-parse HEAD; done | sha256sum | cut -c1-16)" >> "$GITHUB_OUTPUT"

      - name: Restore the %s
        id: %s-cache
        uses: %s
        with:
          path: |
`, display(cache.Name), cache.Name, strings.Join(names, " "), display(cache.Name), cache.Name,
		actionAt(spec.Actions.Cache, "restore"))

	for _, p := range cache.Paths {
		b.WriteString("            " + p + "\n")
	}

	fmt.Fprintf(b, "          key: %s-${{ runner.os }}-${{ steps.%s-key.outputs.key }}\n", cache.Name, cache.Name)
}

// writeReposCacheSave keeps what the script installed, only on a miss: a
// hit already holds these bytes under this key, and archiving them again
// costs the tar for nothing.
func writeReposCacheSave(b *strings.Builder, spec Spec, cache CacheSpec) {
	fmt.Fprintf(b, `
      - name: Save the %s
        if: steps.%s-cache.outputs.cache-hit != 'true'
        uses: %s
        with:
          path: |
`, display(cache.Name), cache.Name, actionAt(spec.Actions.Cache, "save"))

	for _, p := range cache.Paths {
		b.WriteString("            " + p + "\n")
	}

	fmt.Fprintf(b, "          key: %s-${{ runner.os }}-${{ steps.%s-key.outputs.key }}\n", cache.Name, cache.Name)
}

// writeIndented writes a command block at run-block indentation, one
// line at a time, keeping internal blank lines.
func writeIndented(b *strings.Builder, command string) {
	for _, line := range strings.Split(strings.TrimRight(command, "\n"), "\n") {
		if line == "" {
			b.WriteString("\n")

			continue
		}

		b.WriteString("          " + line + "\n")
	}
}
