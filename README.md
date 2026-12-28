# aiops-platform

[![CI](https://github.com/mutex-solutions/aiops-platform/actions/workflows/ci.yml/badge.svg)](https://github.com/mutex-solutions/aiops-platform/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

An open-source AIOps platform for on-prem estates, built on the Grafana®
observability stack, where every feature is a plugin.

> **Status: 0.1.0, the first community release.** It ran on test machines alone, and
> no site of anybody runs on it yet. Read the
> [release notes](docs/release-notes-0.1.0.md) first: they say what it does, what it
> does not, and how to check what you load. Then
> [install a site](docs/install/self-host-full.md). The
> [S8b report](docs/design/s8b-report.md) says what was shown and how.

![System context, self-hosted profile](docs/architecture/diagrams/png/01-c1-context-self-host-full.png)

## What it will be

0.1.0 has the pillars Incident, Change and Compliance, for one organisation on one site, and pages nobody by
itself yet.

- **One agent per host or cluster.** Unmodified Grafana Alloy with a one-command
  install, shipping metrics, logs, traces, profiles and eBPF signals.
- **One control-plane binary, `aiops`.** It takes in alerts, correlates
  incidents, investigates them with an AI agent, pages on-call, and runs
  approved changes behind safety gates.
- **Seven pillars.** Incident, Change, Compliance, SecOps, FinOps, Continuous
  Improvement and Executive Reporting.
- **Everything is a plugin.** Each capability sits behind a versioned service
  definition with a fake and a conformance suite, so a plugin is testable alone.
  Plugins run in process (Go) or out of process over gRPC (any language).
- **Bring your own stack.** Grafana Mimir™, Loki®, Tempo® and Pyroscope™ are
  the default. Other observability systems plug in through connector packs.
- **On-prem first.** Kubernetes, virtual machines and bare metal. No public
  cloud API is required.

## Roadmap

| Phase | Goal | State |
|---|---|---|
| S0 | Choose the kernel concurrency core and prove it against the reference model | [Done](docs/design/s0-report.md) |
| S1 | Loader and launcher | [Done](docs/design/s1-report.md) |
| S2 | The authoring path, and remote plugins in Go and Python | [Done](docs/design/s2b-exit-report.md) |
| S3 | Infrastructure on one process: SQL, jobs, events, secrets, storage | Built; [exit report](docs/design/s3-report.md) |
| S4 to S8 | Tenancy, policy, telemetry base, agent runtime, incidents | Built; exit reports of [S4a](docs/design/s4a-report.md), [S5](docs/design/s5-report.md), [S6a](docs/design/s6a-report.md), [S7](docs/design/s7-report.md), [S8a](docs/design/s8a-report.md) and [S8b](docs/design/s8b-report.md) |
| 0.1.0 | First community release: something you can run | [Released](docs/release-notes-0.1.0.md) |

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

## Contributing

The project is not ready for feature contributions yet. Issues, questions and
design feedback are welcome. The plan for community plugins and connector
packs is in the [community record](docs/design/community-first-2026-11.md).

## License and trademarks

Licensed under [Apache-2.0](LICENSE); see [NOTICE](NOTICE).

The kernel is a Go port of Cordis and cordis-plugin-loader, both MIT, as
published by the DeepSeek Harness. Upstream components keep their own licenses.
The AGPL-3.0 services of the default stack run unmodified as separate
processes, and the project links none of their code. The full review is in the
[licence audit](docs/design/licence-audit-2026-11.md).

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
