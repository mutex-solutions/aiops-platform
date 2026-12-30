# Contributing

Thank you for looking. This guide takes you from a clone to a pull request. By taking part you agree to the
[Code of Conduct](CODE_OF_CONDUCT.md). A weakness is reported in private, as the [security policy](SECURITY.md) says.

**Sign your commits off** with `git commit -s`. The line `Signed-off-by: Name <address>` says that you may give this code to
the project under its licence, Apache-2.0, by the [Developer Certificate of Origin](https://developercertificate.org/).
You keep your copyright, and there is nothing else to sign ([ADR-050](docs/adr/ADR-050-contributions.md)). The address has to be that of the
author of the commit, and both stay public for good: the private address that GitHub gives you does.

For anything larger than a repair, open an issue first: many choices here are already recorded.

One thing from outside is merged today: [the result of a model that you
tried](#results-for-the-board).

## Your first change

You need Linux on amd64, git, Go (the version in `go.mod`, which `go` fetches by itself), and Docker or Podman, in
which the tests start PostgreSQL and an object store. Without a container runtime, name running ones in
`AIOPS_TEST_DSN` and `AIOPS_TEST_S3`, as `http://<key id>:<secret>@<host>:<port>/<bucket>`.

1. Fork, clone, and make a branch: `git switch -c fix/short-name`.
2. Build once: `go build ./...`
3. Change something, and run the tests of that package (see below).
4. If the product changed, add `docs/changelog.d/<slug>.md` ([how](docs/changelog.d/README.md)).
5. Commit with `git commit -s`, push to your fork and open a pull request against `main`. Its title is a
   [Conventional Commit](https://www.conventionalcommits.org), such as `fix(router): keep the last route`: a pull
   request is squashed, and the title becomes the commit. CI reads it when you open, reopen or push.

A good place to start: the issues labelled
[good first issue](https://github.com/mutex-solutions/aiops-platform/labels/good%20first%20issue).

## Run the few tests that matter

`make` sets the flags that CI uses. Outside `make`, set them yourself:

```sh
export GOFLAGS='-mod=readonly -tags=grpcnotrace' GOWORK=off
make test-stores                      # PostgreSQL and the object store
set -a; . .runtime/stores.env; set +a
```

| You changed | Run |
|---|---|
| One plugin | `go test -race -short ./plugins/<name>/...` |
| A module under `sdk/` | in that directory, `go test -race ./...` |
| A module under `contrib/` | `make contrib` |
| A definition under `sdk/def/` | its `conformance` package, every provider of it, and `go run ./tools/deflint .` |
| A manifest or a plugin's declarations | `go run ./tools/plugingen --write .` |
| A template of `plugin new` | `make templates` |
| The Python SDK | `make python` |
| The charts | `make charts` |
| A dependency | `go run ./tools/register .` (its pin is in `tools/upstream-components.yaml` too) |
| A document that records a decision | `go test ./test/adr ./tools/register ./tools/kernelcheck` |

Then `make test-stores-clean`. `make check` runs what the test job of CI runs and stops the stores that it started.
Without `-short`, `go test` also runs the exits of the steps, which need what their make targets prepare.

`make leg-a` replays the story of the release test, from an alert to an approved repair, with stand-ins for the
model, the stores and the cluster, and `make acceptance` runs all of that test which needs no live service. The
[S8b report](docs/design/s8b-report.md) says what each part covers.

## What runs where

| Your pull request | What runs |
|---|---|
| `docs`: Documents alone, with this guide, the change log and the issue forms | Hygiene and secret scan, and the jobs whose tests read documents |
| `chart`: Server chart sources and deployment tests, with or without documents, except inputs shared with other checks | The `docs` jobs, plus chart rendering and live install and upgrade |
| `full`: Anything else, and every push to `main` that the merge queue has not tested | Every job of [ci.yml](.github/workflows/ci.yml) |

The one required check is **CI passed**: it is green when every job that your change needed passed. To see which
tier yours is:

```sh
git diff --name-only --no-renames origin/main...HEAD | scripts/ci/changes.py classify
```

Where the merge queue is on, a pull request of the tier `full` runs `quick` instead: the `docs` jobs, the plugin,
Python, template, dashboard and alert rule checks, and the kernel and bootstrap tests on PostgreSQL 18.7.
`quick-chart` adds the chart jobs if you touched what they read. The queue then runs every job on your change on top
of the current `main` and of what is queued before it, and merges it only if **CI passed** is green there.
Ask a maintainer for the label `full-ci` to run every job on the pull request itself.

A release is another workflow, [release.yml](.github/workflows/release.yml), started by hand and approved by the
owner.

**From a fork**, every job runs on GitHub's own runners, with a read-only token and no secret. A maintainer starts
the run after reading the diff, and again after each push, so expect a wait. `quick` does not apply to a fork, since
GitHub does not tell its run that the queue is on. The whole run is long, well over an hour: the longest jobs start
machines and build releases. A job that fails for lack of room or time on those runners is ours to repair, not yours:
say so in the pull request. The list of private terms of the hygiene check is not there for a fork and applies when the
change reaches `main`.

## What a maintainer looks at

- The change does one thing, and its title says which.
- A test fails without it. No bound, race flag or check is loosened to make it pass.
- The import boundaries, line caps and register of CI hold. A cap that has to grow is said and argued, not moved
  quietly.
- No secret, private address, local path, name of a person or customer, and nothing that names a tool as the author.
- Outbound calls go through the injected dialer, credentials come from `secrets`, and neither reaches a log or a
  fixture.
- A change under `.github/` or `scripts/` is read twice: it decides what runs. A pull request may not send a job to
  another runner or give it more rights.
- Upgrade and rollback: what an operator has to do is in the change log entry.

One maintainer named in [CODEOWNERS](.github/CODEOWNERS) approves, the conversations are resolved, and the pull
request is squashed.

## Write a plugin

Every feature is a plugin behind a versioned contract. The `aiopsctl` of a
[release](https://github.com/mutex-solutions/aiops-platform/releases) is enough; no checkout of the kernel is
needed.

```sh
aiopsctl plugin new <registry> <owner>/<name> --lang go   # or python; writes the directory <name>
cd <name>
aiopsctl plugin check ./                                  # the one command before a pull request
```

For a pack with no code the first line is `aiopsctl plugin new connector <owner>/<name>`. A new plugin compiles and
fails conformance with one line for each thing left to write. `--contrib` gives it the owner `contrib`, for a pull
request that adds `contrib/<name>/` here; you may also keep it in a repository of your own. The guide from `plugin new`
to a site that installs it: [write and publish](docs/plugins/write-and-publish.md). A connector pack to copy:
[examples/reference-pack](examples/reference-pack/README.md). The contract, the templates, the steps of the check and
the list a `contrib/` pull request is reviewed against: [plugin SDK](docs/architecture/07-c4-plugin-sdk.md), section 8.
No contract is stable yet.

## Issues and labels

Use the [issue forms](https://github.com/mutex-solutions/aiops-platform/issues/new/choose). Every bug and feature
has an issue, so that its progress shows.

| Label | Meaning |
|---|---|
| `bug`, `enhancement`, `documentation` | What kind of change |
| `good first issue`, `help wanted` | Open for you; say so on the issue before you start |
| `question` | Waits for an answer |
| `duplicate`, `invalid`, `wontfix` | Closed, with the reason |

A release comments on the issues that it closes.

## How decisions are written

- The record of what was decided is [`docs/architecture/00-decisions.md`](docs/architecture/00-decisions.md) and
  one record for each topic in [`docs/adr/`](docs/adr/). A record says the question, what was taken, the
  alternatives and what it costs.
- A later change of a record is added as a dated note; the old text stays.
- A design that needs room is written first, in [`docs/design/`](docs/design/).
- Propose a change of a decision in an issue, naming the record. A maintainer decides.
- Documents are in English, short, and say what is not verified.

## Roadmap

| Phase | Goal | State |
|---|---|---|
| S0 | Choose the kernel concurrency core and prove it against the reference model | [Done](docs/design/s0-report.md) |
| S1 | Loader and launcher | [Done](docs/design/s1-report.md) |
| S2 | The authoring path, and remote plugins in Go and Python | [Done](docs/design/s2b-exit-report.md) |
| S3 | Infrastructure on one process: SQL, jobs, events, secrets, storage | Built; [exit report](docs/design/s3-report.md) |
| S4 to S8 | Tenancy, policy, telemetry base, agent runtime, incidents | Built; exit reports of [S4a](docs/design/s4a-report.md), [S5](docs/design/s5-report.md), [S6a](docs/design/s6a-report.md), [S7](docs/design/s7-report.md), [S8a](docs/design/s8a-report.md) and [S8b](docs/design/s8b-report.md) |
| 0.1.0 | First community release: something you can run | [Released](docs/release-notes-0.1.0.md) |
| 0.1.1 | A site hears of a newer version | [Released](docs/release-notes-0.1.1.md) |
| 0.2.0 | A web interface, sign-in with a browser, and plugins managed from a page | [Released](docs/release-notes-0.2.0.md) |

Details are in the [roadmap](docs/architecture/08-profiles-roadmap-adrs.md).

## Results for the board

[The guide](docs/leaderboard.md) says how to try a model of yours and share the result. Such a file goes below
`lab/board/results`, and nowhere else is a file from outside merged. The rules are in
[ADR-070](docs/adr/ADR-070-board.md).

A maintainer does four things before the merge:

1. Look at the changed files, and then approve the run of the workflows. GitHub may hold it for a first contribution from a
   fork, and no check starts before that.
2. The pull request adds one file below `lab/board/results` and changes nothing else.
3. The name is that of a model, and no advertisement, person or insult.
4. The check is green. The step `The files of the board` of the job `hygiene` says within minutes of its start what is wrong with a
   file. It is no proof that the runs happened, and the page says so.

After the merge the maintainer writes the page anew and commits it:

```sh
go run ./lab/board page lab/board
```

A version takes results once its record is there. After a release a maintainer writes it from a checkout of the tag,
since `main` may have other cases by then, and commits it with the page. The digest is that of the server image, the
first line of `images.txt`:

```sh
mkdir -p lab/board/releases
git worktree add ../board-<version> v<version>
(cd ../board-<version> && go run ./lab/board open lab <version> "$(git rev-parse HEAD)" sha256:<hex>) > lab/board/releases/<version>.json
git worktree remove ../board-<version>
```

## Repository layout

| Path | Contents |
|---|---|
| [`docs/architecture/`](docs/architecture/README.md) | Decision record and C4 diagrams. Start with [`00-decisions.md`](docs/architecture/00-decisions.md) |
| [`docs/design/`](docs/design/) | Design records: [plugin system](docs/design/plugin-system-2026-11.md), [community edition](docs/design/community-first-2026-11.md), [agent harness](docs/design/harness-and-upstreams-2026-11.md), [licence audit](docs/design/licence-audit-2026-11.md) |
| [`docs/adr/`](docs/adr/) | Architecture decision records |
| [`docs/install/`](docs/install/self-host-full.md) | How to set up a site, from the first release on |
| [`docs/research/`](docs/research/) | Research on upstream projects and licences |
| [`test/spike/s0/`](test/spike/s0/) | Kernel experiments: two candidate cores, property tests, replay |
| [`test/differential/`](test/differential/README.md) | Scenario corpus and the reference oracle |
| [`sdk/`](sdk/) | The kernel, the service definitions with their fakes and suites, and the Go SDK |
| [`python/`](python/) | The Python SDK for remote plugins |
| [`plugins/`](plugins/) | The first-party plugins |
| [`contrib/`](contrib/) | Plugins and packs of the community |
| [`test/infra/`](test/infra/) | The exit test of S3 |
| [`lab/board/`](lab/board/README.md) | What users shared of a model that they tried, with its check and its page |
| [`docs/images/readme/`](docs/images/readme/) | The pictures of the README. All but the logo have a light and a dark SVG: change both |
