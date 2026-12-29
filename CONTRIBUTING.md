# Contributing

The project is not ready for feature contributions yet. Issues, questions and
design feedback are welcome. The plan for community plugins and connector
packs is in the [community record](docs/design/community-first-2026-11.md).

Report a weakness in private, as the [security policy](SECURITY.md) describes.

## Write a plugin

The guide for an author outside the project, from `plugin new` to a site that installs
it, is [write and publish](docs/plugins/write-and-publish.md).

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
| [`docs/images/readme/`](docs/images/readme/) | The pictures of the README. All but the logo have a light and a dark SVG: change both |
