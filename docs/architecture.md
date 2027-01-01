# Architecture

The hand written guide. Everything else under `docs/` is generated.

## Three layers

| Layer | Holds | Lives in |
|---|---|---|
| Definition | what you want | `forge-ci.yaml` |
| Engines | what makes it happen | binaries named by URI |
| State | what is true now | a state repo |

forge answers what the targets are and how to build them, in one repo, on one
machine. forge-ci answers which repos at which commits form a release, what
runs where, and what gets promoted. It calls forge for the rest.

## Verbs

| Verb | Does |
|---|---|
| `bootstrap` | Creates the minimum that lets the loop run. Once, by hand. |
| `apply` | Makes everything match the definition. This is the reconcile, and it drives the stages. |
| `status` | Reads without changing. |
| `graph` | Renders the pipeline and its live state as mermaid. |
| `poll` | Asks the triggers whether anything moved. |
| `validate` | Checks the file and stops. |
| `release` | Tags one commit somebody named and publishes its release. What the generated release workflow runs. |
| `release --abandon <tag>` | Gives up a release that started and can never finish. |

`apply` is idempotent, so triggers are dumb. A webhook, a cron and your
keyboard all call the same thing and a duplicate call costs nothing.

`apply --phase <name>` runs one part of the loop: `self-reconcile`,
`evaluate` or `stages`. Each phase reads and writes state, so the next can
run in another process. A compute engine renders the phases as jobs, so a
run reads as what it is. The `self-reconcile` phase answers one word,
`superseded` or `converged`, and the phases after it run only on
`converged`: a whole apply that superseded itself stops in-process, and
this is what stops a phased run the same way, so the run the settle's push
fired is the one that carries the work. Without it a pipeline whose release
moves its own image pin released once per run, forever. The `evaluate` phase is where a revision with
nothing to release ends: already released, no new commit in the release
set, only commits of a kind that never releases, or the same code as the
last release. It answers one word, `skip` or `proceed`, and the phases
after it run only on `proceed`. It also mints the revision, so every job of
the run answers to one identity from the first stage to the last; whether
those commits were PROVEN is what the run records and the release say.

A pipeline with a stage that publishes needs committed files. `evaluate` and a
complete `apply` name each changed file and stop before the first stage.
forge-ci excuses a changed file when three things are true: forge-factory
recorded its digest, the file still has this digest, and git still holds the
content that forge-factory wrote over. The same rule counts for a file that git
ignores and for the lock files at the root of the workspace. forge-ci.yaml and
forge-factory.yaml at the root must equal the committed files in the directory
`workspace` of the factory repository. `apply --stage <name>` alone tests
uncommitted work in a stage that publishes nothing.

The id of a revision holds everything that a job can use: the commit of each
member of the workspace, the changes that are not committed, the digests of all
lock files, and the digests of the files at the root of the workspace. A new
commit in any member, or another version of a library, is another revision, so a
passing run never counts for it. The list `repos` of the pipeline only says what
gets released. `forge-factory sync` records the names of the members, without
the repository that holds the state.

A passing run counts for the exact files that it used and built. forge-ci
records the digest of each file that a run built, and the digests of the files
that a run used from earlier stages. A run that used other files runs again. A
run that built files and each run of a stage that publishes count only for the
version of their release, because a program can hold its version. A run that
neither used nor built a file counts for the revision.

A lock file that forge-factory did not write and that git does not hold stays
unknown everywhere. The state keeps the two digests of the record beside the
content, and `forge-factory checkout` puts them back unchanged.

## A release that stopped

A release has a record in the state. The record says `started` before the first
file is public and `finished` after the last stage that publishes. When a run
finds a release that started and did not finish, the run completes exactly this
release first, with its own version and its own commits. Newer commits wait. The
last line of the run names their number and the command for the next run.

A release that can never finish needs a person. `forge-ci release --abandon
v0.73.0` records who gave the release up and when. forge-ci never uses the
number v0.73.0 again. The command refuses a release that is finished and a
version that never started. The next release counts its commits from the last
release that nobody gave up, and it builds and publishes every part again under
its own number.

A number belongs to the first revision that starts a release with this number. An
older run that starts again, for example through `Re-run failed jobs` on GitHub, can
hold a number that a newer run already uses. The older run then stops before it
publishes anything, names both revisions and changes nothing in the state. The next
release needs no help of a person.

A public version never changes its content. A new run on GitHub has no files of
the run that stopped, so it builds them again. When a new file differs from a
file that a public part already holds, the run stops before it publishes
anything. The error names each file with both digests and the command
`forge-ci release --abandon` with the number. The image engine compares its
image with the registry of images in the same way, and the release engine
compares its files with the release on GitHub. A build that does not give the
same bytes twice therefore costs a new number after a stop.

A run that completes an older release uses the newest forge-factory and not the
one of the revision, because GitHub starts the container of a job before a step
can read the revision. A newer forge-factory can write other text into
`go.work`, `Cargo.toml`, `pnpm-workspace.yaml` or `.forge/engines.yaml`. The
stage then stops, names these files and names `forge-ci release --abandon`.

A person who starts the release workflow by hand, or repeats an old run of the
release workflow, must not use the number of an abandoned release. The command
`forge-ci release --tag` does not read the state, so it cannot refuse the number.

## Phases, stages and releases

There is no release phase. A release is a substage that names an artifact
engine, so it runs where the pipeline puts it, under `stages` like anything
else. Substages of one stage run at the same time, so a release goes in a
stage of its own after the one that builds: stage order is what holds it
behind a green build, and the loop stops at the first stage that does not
advance.

The `stages` phase cuts further. `--phase stages --stage <name>` runs one
stage, and refuses until the stage before it has advanced. `--stage <name> --substage
<name>` runs one substage and its gates and decides nothing. That is what
lets a compute engine render one job per stage, or one per substage.

Whether the stage in front advanced is the promotion's answer, and every
stage job asks it: a state read of that stage's substage records and one
engine call. Nothing between two stages has to run for the second to know
where it stands, and nothing is recorded for a stage as a whole.

Substages of one stage run at the same time unless one says otherwise.
`needs:` names the substages of the same stage that must advance before
this one runs; the stage runs its substages in the waves that graph gives
(`citypes.Waves`, the same walk that orders repos), a substage whose need
did not advance is not run, and the stage does not advance. That is the one
ordering a stage carries. Before it, two writes that must not race had to
live in stages of their own and the stage list stopped describing the
pipeline.

A run proves one set of commits, and only its first phase resolves them.
The `evaluate` phase records the revision beside its release decision and
reports it on its first line; every phase after it is handed that id with
`--revision`, and reads the revision from the record rather than measuring
its own checkout. Without that, each phase in its own process answers for
whatever the repos hold when it clones them - and a stage that publishes
into one of the pipeline's own repos moves one of them halfway through the
run, so the phases after it would look for records under an id nothing
wrote. A record for another revision is refused; a record from before the
revision travelled has none, and the phase resolves its own, so an apply
in flight over an upgrade finishes the way it started.

On GitHub each job starts in a new clone. The job `evaluate` runs
`forge-factory lock` before it resolves the revision, so the id holds the
versions that the stages use. Each stage job runs `forge-factory checkout` with
the id of the revision before it runs the stage, so a commit that somebody
pushes during a run never changes what the run tests. A pipeline with one job
for the complete `apply` writes `forge-factory lock` into its own `command`
before `forge-ci apply` when a substage has the key `sync`.

Every rendered job carries a title: derived from the stage and substage
names, unless the stage or substage declares a `displayName`, which is used
verbatim.

Under `unmatched: error` only the newest commit of each release repo has
to match a list. An older commit that matches none scores patch. History
is never rewritten, so a bad message is fixed by a good commit on top, and
the run that follows releases.

forge-ci's own commit, the one a manager writes when it reconciles the CI
resources, reads `forge-ci: self reconcile`. The prefix is the pipeline's
`versioning.selfReconcileCommitPrefix`, default `forge-ci:`, and the
release decision scores a commit starting with it as a patch unless a
semantic list names the same prefix.

## The loop

```
read the definition
ask every engine what resources it needs
hand those to the manager that owns them
resolve the revision from the repo SHAs
for each stage, in order:
    for each substage:
        skip it if it already passed
        run its targets on its compute engine
        evaluate its gates
        record the run
    ask the promotion whether to advance
    stop if it says no
```

A passed substage is never run again. A failed one is retried next apply. That
is what makes the loop safe on a timer.

## What a revision covers

A revision hashes each repo's HEAD **and** a hash of its uncommitted changes. So
an edit you have not committed is its own revision and it reruns.

That is deliberate. Keying only on the commit meant an uncommitted break was
invisible: the substage was already recorded as passed, so the pipeline reported
green on code that did not compile.

The price is that a repo must gitignore its own build output. If it does not, the
tree is dirty after every run, so every apply is a new revision and the loop
never settles.

## Ports

```
forge-ci
   +-- compute    ci-compute-local    runs forge, harvests the artifact store
   +-- state      ci-state-git        reads and writes a state repo
   +-- trigger    ci-trigger-watch    fingerprints the watched repos
   +-- gate       ci-gate-manual      waits for an approval file
   +-- promotion  ci-promotion-all    advances on a pass threshold
   +-- manager    ci-manager-local    creates directories and files
                  ci-manager-dryrun   records intent, changes nothing
```

Engines declare, managers realize. An engine says it needs a directory. It never
says how, and it never names a manager kind. That is what lets you swap
Terraform for CDK without touching an engine.

## Ownership, and why apply refuses

forge-ci records which manager owns which resource and hands that record back on
the next apply. If a resource is owned by `local` and the pipeline now says
`dryrun`, the manager refuses.

That is the only honest answer. No IaC tool can adopt another one's state, so
the choice is stopping loudly or paying for two of everything.

## Bootstrap

Something has to run `apply`, and it cannot create itself. So one command is
manual, once. After that every `apply` reconciles the pipeline's own
resources before its first stage, settles what it changed with a scoped
push, and stops superseded: the run that push fires starts from the
corrected state. There is no self stage. One ran `forge-ci bootstrap` for a
while, before the reconcile moved to the top of apply, and it only
duplicated what every run already does.

A stage that runs `forge-ci apply` is the loop calling itself, and forge-ci
refuses it by name.

**apply must never delete the trigger or the seed.** Break that and a bad
pipeline file leaves you back at the laptop.

## The live stage

`FORGE_CI_LIVE_CONFIG` is the input of the `live` stage. The stage reads the
pipeline file that variable names and checks every declared resource against
the real cluster. An unset value skips the stage by name rather than answering
wrong. The variable stays ambient because a `go-test` stage that declares it
under `spec.env` would clobber what the operator exported.

`FORGE_CI_LIVE_ROOT` is the directory holding the repos the pipeline's entries
name, the same root the CLI takes from `--root`. Unset, it is the pipeline
file's parent, exactly as the CLI derives its default. It stays ambient for the
same reason `FORGE_CI_LIVE_CONFIG` does.

## Layout

```
cmd/                       one binary per engine, plus forge-ci and docgen
pkg/config                 the pipeline schema and its validation
pkg/citypes                the types every engine agrees on
pkg/cienginekit            CLI and MCP from one tool definition
internal/adapter           git, exec, filesystem, MCP, the forge artifact store
internal/controller        the reconcile loop, one controller per port, and
                           pipelinecontroller with one method for each command
internal/driver/clidriver  reads the words of a command and prints the answer
internal/mocks             generated, never edited
```

An adapter declares the interface it satisfies. A controller accepts it. A
driver holds no logic. main wires them and starts a driver.

`pkg/cienginekit` is a known divergence. forge generates this from an OpenAPI
spec via `forge://forge-dev`, and forge-ci hand-rolled it because forge-dev has no
engine type that fits. See the workspace `FOLLOWUP.md`.
