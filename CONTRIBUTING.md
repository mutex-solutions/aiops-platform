# Contributing

The project is not ready for feature contributions yet. Issues, questions and
design feedback are welcome. The plan for community plugins and connector
packs is in the [community record](docs/design/community-first-2026-11.md).

One thing from outside is merged today: [the result of a model that you
tried](#results-for-the-board).

Report a weakness in private, as the [security policy](SECURITY.md) describes.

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

Details are in the [roadmap](docs/architecture/08-profiles-roadmap-adrs.md).

## Run the tests

Requires Go 1.26 and Docker or Podman, in which the tests start PostgreSQL 16 and an
object store. Without a container runtime, name running ones in `AIOPS_TEST_DSN` and
`AIOPS_TEST_S3`, as `http://<key id>:<secret>@<host>:<port>/<bucket>`.

```sh
go build ./...
make check
```

`make check` runs what the test job of CI runs, and stops the stores that it started. To
run the Go tests, or those of one package, by themselves:

```sh
make test-stores
set -a; . .runtime/stores.env; set +a
go test -race -short -timeout 30m ./...
make test-stores-clean
```

Without `-short`, `go test` also runs the exits of the steps, which need what their make
targets prepare. `make infra-suites` runs the suites that need both stores, and `make
s3-exit` the exit of S3. The [CI workflow](.github/workflows/ci.yml) shows the rest.

`make leg-a` replays the story of the release test, from an alert to an approved repair, with
stand-ins for the model, the stores and the cluster, and `make acceptance` runs all of that test which
needs no live service. The [S8b report](docs/design/s8b-report.md) says what each part covers.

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
| [`test/infra/`](test/infra/) | The exit test of S3 |
| [`lab/board/`](lab/board/README.md) | What users shared of a model that they tried, with its check and its page |
| [`docs/images/readme/`](docs/images/readme/) | The pictures of the README. All but the logo have a light and a dark SVG: change both |
