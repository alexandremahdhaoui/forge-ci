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

package clidriver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/reconcilecontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/releasecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge-ci/pkg/config"
)

const DefaultPath = config.FileName

const EnvInApply = "FORGE_CI_IN_APPLY"

var (
	ErrUsage = errors.New(
		"usage: forge-ci <bootstrap|apply|status|poll|graph|validate|release|verify|verify-key> [flags]")
	ErrBlocked  = errors.New("the pipeline did not advance")
	ErrRecurse  = errors.New("apply cannot run inside apply")
	ErrNoGit    = errors.New("this build was wired without a GitHub client")
	ErrNoVerify = errors.New("this build cannot verify a signature")
)

var retiredPhases = map[string]string{
	"reconcile": reconcilecontroller.PhaseSelfReconcile,
	"intent":    reconcilecontroller.PhaseEvaluate,
}

type Reconciler interface {
	Bootstrap(context.Context, config.Pipeline, string, reconcilecontroller.Options) (reconcilecontroller.Report, error)
	Apply(context.Context, config.Pipeline, string, reconcilecontroller.Options) (reconcilecontroller.Report, error)
	Status(context.Context, config.Pipeline, string) (reconcilecontroller.Report, error)
	Poll(context.Context, config.Pipeline, string) (citypes.TriggerOutput, error)
	Abandon(ctx context.Context, p config.Pipeline, root, tag string) (string, error)
}

type Publisher interface {
	Publish(ctx context.Context, dir, repo, tag, sha string) (releasecontroller.Report, error)
}

type GitHubFor func(tokenEnv, apiBaseURL string) Publisher

type Verifier interface {
	Verify(digests string, paths []string) error
	VerifyRegistryKey(secret, signature string) error
	VerifyImageKey(secret, signature, publicKeys string) error
}

type Driver struct {
	out        io.Writer
	reconciler Reconciler
	github     GitHubFor
	verifier   Verifier
	applying   bool
}

func New(out io.Writer, reconciler Reconciler) *Driver {
	return &Driver{out: out, reconciler: reconciler}
}

func (d *Driver) WithGitHub(github GitHubFor) *Driver {
	d.github = github

	return d
}

func (d *Driver) WithVerifier(verifier Verifier) *Driver {
	d.verifier = verifier

	return d
}

func (d *Driver) verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(d.out)

	digests := fs.String("digests", "", "signed SHA256SUMS file, the signature is in the same directory with the suffix .sig")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing flags: %w", err)
	}

	if *digests == "" || fs.NArg() == 0 {
		return errors.New("usage: forge-ci verify --digests FILE PATH [PATH...]")
	}

	if d.verifier == nil {
		return ErrNoVerify
	}

	if err := d.verifier.Verify(*digests, fs.Args()); err != nil {
		return err
	}

	return d.write("verified " + strings.Join(fs.Args(), ", ") + "\n")
}

func (d *Driver) verifyKey(args []string) error {
	fs := flag.NewFlagSet("verify-key", flag.ContinueOnError)
	fs.SetOutput(d.out)

	secret := fs.String("secret", "", "name of the secret with the private key, for the messages")
	signature := fs.String("signature", "", "file with the signature of the test text that the private key made")
	registry := fs.Bool("registry", false, "compare with the public key for the registry of engines, which forge-ci contains")
	publicKeys := fs.String("public-keys", "", "compare with the Ed25519 public keys for images in this file")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing flags: %w", err)
	}

	if *secret == "" || *signature == "" || *registry == (*publicKeys != "") || fs.NArg() > 0 {
		return errors.New("usage: forge-ci verify-key --secret NAME --signature FILE <--registry|--public-keys FILE>")
	}

	if d.verifier == nil {
		return ErrNoVerify
	}

	verify := func() error { return d.verifier.VerifyImageKey(*secret, *signature, *publicKeys) }
	if *registry {
		verify = func() error { return d.verifier.VerifyRegistryKey(*secret, *signature) }
	}

	if err := verify(); err != nil {
		return err
	}

	return d.write("the private key in the secret " + *secret + " belongs to its public key\n")
}

func (d *Driver) AlreadyApplying(applying bool) *Driver {
	d.applying = applying

	return d
}

func (d *Driver) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return ErrUsage
	}

	verb := args[0]

	if verb == "release" {
		return d.release(ctx, args[1:])
	}

	if verb == "verify" {
		return d.verify(args[1:])
	}

	if verb == "verify-key" {
		return d.verifyKey(args[1:])
	}

	p, root, opts, err := d.load(verb, args[1:])
	if err != nil {
		return err
	}

	switch verb {
	case "validate":
		return d.write(describe(p))
	case "bootstrap":
		return d.reportOf(func() (reconcilecontroller.Report, error) {
			return d.reconciler.Bootstrap(ctx, p, root, opts)
		}, false)
	case "apply":
		if d.applying {
			return fmt.Errorf(
				"%w: a stage ran forge-ci apply. every apply already reconciles the pipeline's own "+
					"resources before its first stage, so a stage that applies is the loop calling itself", ErrRecurse)
		}

		return d.reportOf(func() (reconcilecontroller.Report, error) {
			return d.reconciler.Apply(ctx, p, root, opts)
		}, true)
	case "status":
		return d.reportOf(func() (reconcilecontroller.Report, error) {
			return d.reconciler.Status(ctx, p, root)
		}, false)
	case "graph":
		report, err := d.reconciler.Status(ctx, p, root)
		if err != nil {
			return err
		}

		return d.write(mermaid(p, report))
	case "poll":
		out, err := d.reconciler.Poll(ctx, p, root)
		if err != nil {
			return err
		}

		if !out.Changed {
			return d.write("nothing moved\n")
		}

		return d.write("changed: " + out.Reason + "\n")
	default:
		return fmt.Errorf("unknown subcommand %q: %w", verb, ErrUsage)
	}
}

func (d *Driver) load(verb string, args []string) (config.Pipeline, string, reconcilecontroller.Options, error) {
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	fs.SetOutput(d.out)

	path := fs.String("config", DefaultPath, "path to the forge-ci file")
	root := fs.String("root", "", "directory holding the repos, defaults to the pipeline file's parent")
	dryRun := fs.Bool("dry-run", false,
		"say what would change and write nothing, anywhere")
	force := fs.Bool("force", false,
		"rewrite a resource that exists and cannot be compared, which today means one thing: a secret")
	phase := fs.String("phase", "",
		"run one part of the apply: self-reconcile, evaluate or stages. Empty runs the whole loop")
	stage := fs.String("stage", "",
		"run this one stage, after the stage before it has a green record. "+
			"Without --phase it also reconciles, and it accepts uncommitted work when the stage publishes nothing")
	substage := fs.String("substage", "",
		"with --stage: run this one substage and its gates, and decide nothing for the stage")
	revision := fs.String("revision", "",
		"the revision this run is bound to, as the evaluate phase reported it")

	if err := fs.Parse(args); err != nil {
		return config.Pipeline{}, "", reconcilecontroller.Options{}, fmt.Errorf("parsing flags: %w", err)
	}

	if renamed, ok := retiredPhases[*phase]; ok {
		*phase = renamed
	}

	if *phase != "" && !slices.Contains(reconcilecontroller.Phases, *phase) {
		return config.Pipeline{}, "", reconcilecontroller.Options{}, fmt.Errorf(
			"%w: --phase %q is not one of %s", ErrUsage, *phase, strings.Join(reconcilecontroller.Phases, ", "))
	}

	if *stage != "" && *phase != "" && *phase != reconcilecontroller.PhaseStages {
		return config.Pipeline{}, "", reconcilecontroller.Options{}, fmt.Errorf(
			"%w: --stage works alone or with --phase %s", ErrUsage, reconcilecontroller.PhaseStages)
	}

	if *substage != "" && *stage == "" {
		return config.Pipeline{}, "", reconcilecontroller.Options{}, fmt.Errorf(
			"%w: --substage needs --stage", ErrUsage)
	}

	if *revision != "" && *phase != reconcilecontroller.PhaseStages {
		return config.Pipeline{}, "", reconcilecontroller.Options{}, fmt.Errorf(
			"%w: --revision needs --phase %s; every other phase resolves its own",
			ErrUsage, reconcilecontroller.PhaseStages)
	}

	opts := reconcilecontroller.Options{
		DryRun: *dryRun, Force: *force, Phase: *phase,
		Stage: *stage, Substage: *substage,
		Revision: *revision,
	}

	p, abs, err := loadAt(*path, *root)

	return p, abs, opts, err
}

func loadAt(path, root string) (config.Pipeline, string, error) {
	p, err := Load(path)
	if err != nil {
		return config.Pipeline{}, "", err
	}

	if root == "" {
		root = filepath.Dir(path)
	}

	abs, err := filepath.Abs(root)
	if err != nil {
		return config.Pipeline{}, "", fmt.Errorf("resolving %s: %w", root, err)
	}

	return p, abs, nil
}

func (d *Driver) reportOf(
	run func() (reconcilecontroller.Report, error),
	applied bool,
) error {
	report, err := run()
	if err != nil {
		return err
	}

	if err := d.write(render(report, applied)); err != nil {
		return err
	}

	if applied && !report.Advanced() {
		return fmt.Errorf("%w: %s", ErrBlocked, blockedReason(report))
	}

	return nil
}

func (d *Driver) write(s string) error {
	if _, err := io.WriteString(d.out, s); err != nil {
		return fmt.Errorf("writing report: %w", err)
	}

	return nil
}

func describe(p config.Pipeline) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s: %d repos, %d engines, %d stages\n",
		p.Name, len(p.Repos), len(p.Engines), len(p.Stages))

	for i, s := range p.Stages {
		fmt.Fprintf(&b, "  %d. %s (%d substages)\n", i+1, s.Name, len(s.Substages))
	}

	return b.String()
}

func render(report reconcilecontroller.Report, outputIsInTheLog bool) string {
	var b strings.Builder

	if report.Planned {
		b.WriteString("this is a plan, nothing was written\n")

		if len(report.Actions) == 0 {
			b.WriteString("  everything already matches what is declared\n")
		}

		writeActions(&b, report.Actions)

		return b.String()
	}

	if report.Superseded {
		b.WriteString("reconcile changed this pipeline's own resources and settled them\n")
		b.WriteString("this run is superseded by the run those changes trigger\n")
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseSelfReconcile, reconcilecontroller.ReconciliationSuperseded)

		return b.String()
	}

	if report.Reconciliation != "" {
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseSelfReconcile, report.Reconciliation)

		return b.String()
	}

	fmt.Fprintf(&b, "revision %s\n", report.Revision.ID)

	if report.Skipped {
		fmt.Fprintf(&b, "skipped: %s\n", report.Reason)
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseEvaluate, report.Evaluation)

		return b.String()
	}

	if report.Evaluation != "" {
		writeActions(&b, report.Actions)
		fmt.Fprintf(&b, "%s: %s\n", reconcilecontroller.PhaseEvaluate, report.Evaluation)

		return b.String()
	}

	if report.NothingNew {
		fmt.Fprintf(&b, "nothing new: revision %s already ran green; every run below was reused from the recorded state\n",
			report.Revision.ID)
	}

	for name, sha := range report.Revision.Repos {
		fmt.Fprintf(&b, "  %s %s\n", name, short(sha))
	}

	for _, action := range report.Actions {
		fmt.Fprintf(&b, "  %s\n", action)
	}

	for _, stage := range report.Stages {
		fmt.Fprintf(&b, "stage %s: %s\n", stage.Name, stage.Reason)

		for _, run := range stage.Runs {
			fmt.Fprintf(&b, "  %s %s", run.Substage, run.Status)

			if run.Message != "" {
				fmt.Fprintf(&b, " (%s)", run.Message)
			}

			fmt.Fprintln(&b)

			if !outputIsInTheLog && run.Status == citypes.StatusFailed && run.Output != "" {
				for _, line := range strings.Split(strings.TrimRight(run.Output, "\n"), "\n") {
					fmt.Fprintf(&b, "    | %s\n", line)
				}
			}

			for _, gate := range run.Gates {
				fmt.Fprintf(&b, "    gate %s %s %s\n", gate.Alias, gate.Status, gate.Message)
			}

			if run.Forge != nil {
				for _, tr := range run.Forge.TestReports {
					fmt.Fprintf(&b, "    forge %s %s %d tests %.1f%% coverage\n",
						tr.Stage, tr.Status, tr.TestStats.Total, tr.Coverage.Percentage)
				}
			}
		}
	}

	for _, released := range report.Released {
		fmt.Fprintf(&b, "released %s", released.URL)

		if len(released.Tagged) > 0 {
			fmt.Fprintf(&b, " (tagged %s)", strings.Join(released.Tagged, ", "))
		}

		fmt.Fprintln(&b)
	}

	if report.Waiting != "" {
		fmt.Fprintln(&b, report.Waiting)
	}

	return b.String()
}

func writeActions(b *strings.Builder, actions []string) {
	for _, action := range actions {
		for _, line := range strings.Split(strings.TrimRight(action, "\n"), "\n") {
			fmt.Fprintf(b, "  %s\n", line)
		}
	}
}

func blockedReason(report reconcilecontroller.Report) string {
	for _, stage := range report.Stages {
		if !stage.Advance {
			return stage.Reason
		}
	}

	return "no stage advanced"
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}

	return sha
}

func Load(path string) (config.Pipeline, error) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return config.Pipeline{}, fmt.Errorf("reading %s: %w", path, err)
	}

	p, err := config.Parse(raw)
	if err != nil {
		return config.Pipeline{}, fmt.Errorf("validating %s: %w", path, err)
	}

	return p, nil
}
