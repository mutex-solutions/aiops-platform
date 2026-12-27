# aiops-platform 0.1.0

> **Draft.** 0.1.0 is not released. This text goes with the files of the release, and the lines marked **open** are
> filled in or struck before the tag. [`release-0.1.0-owner.md`](design/release-0.1.0-owner.md) lists what is decided
> before that, and [`s8b-report.md`](design/s8b-report.md) says of each clause of the release test what showed it.

The first community release: a site for one organisation that takes in alerts and the telemetry of hosts and
clusters, puts the alerts on one thing into one incident, investigates it with an agent, and applies a change that a
second person approves.

## Read this first

- **Nobody is paged, and nothing escalates.** 0.1.0 has no on-call provider of its own. An incident says once in
  its timeline that no provider is bound, and its notices go to a web address or a mail relay that you name. If
  you need a page, connect a pager that you have: the notices of an incident reach it as a webhook, and the optional
  bundle `aiops-oncall-external` drives an on-call engine that you run. **That bundle was never run against a real
  engine.** It was written from the published schema and source of one, and is tested against a stand-in.
- **The accuracy of the investigations is not known.** The case set of 24 cases has not been run on any model yet.
  **Open:** the smoke baseline of two models, each with its repository, its revision, its licence and what passed on
  it, and for the default arm that its server is a development build of vLLM that loads the code of the repository
  (ADR-027 decision 12). It is a smoke baseline and no promise, and no floor of accuracy is set.
- **Version 0 of everything.** No service definition is stable. A plugin that is built for 0.1.0 is built or attested
  again for the next minor release.
- **One process, one tenant.** Several replicas, a second tenant and the hosted form are not in 0.1.0.

## What it does

| | |
|---|---|
| Telemetry | One agent on each host by one command, and one chart for each cluster. Metrics, logs, traces and profiles go through a gateway that knows the agent into the stores of the site |
| Alerts | Rules for hosts and for workloads of a cluster, and receivers for the alert router, for a generic JSON form, for what a pipeline deployed and for the findings of scanners |
| Incidents | One for a burst on one entity, with a timeline, a priority and its members. Shown by the API, `aiopsctl` and dashboards |
| Investigations | The first-party harness reads metrics, logs, traces, the cluster, the runbooks and the last changes, with a budget in steps, calls, tokens and time, and answers with evidence. A question of a person takes the same way: `aiopsctl ask` |
| Changes | Five actions on a cluster: four on a workload and one to cordon a node. A person asks, another person approves the very plan, one write is made with a token that ends with it, and two checks say what became of it. There is no action on a host outside a cluster |
| Compliance | A score on a control catalogue of our own from the findings of two scanner families. It is no statement on any framework |
| Audit | A chain of what was done, which `aiopsctl audit verify` computes again |
| Plugins | Packs with no code, plugins in Go and Python in a process of their own, and Go plugins in a distribution that you build and sign. A signed index finds them. `aiopsctl plugin new` writes the first version of each |

Profiles: `self-host-full` on one machine with Compose or on a cluster with Helm, `aiops-only` beside the stores that
you have, `dev`, `cli`, `agent-host` and `agent-k8s`.

## What you get

The images `aiops`, `aiops-contrib` with the contributed plugins, `aiopsctl` and the builder, for linux/amd64, each by
its digest (`images.txt`: the first line is the server image). The release artifact names the builder image;
`release-artifacts.txt` has the reference, by digest, for `release:` in `dist.yaml`, for `plugin smoke --against` and
for `mirror.sh --release`. As files: `aiopsctl` with `bootstrap.sql`, the two signed distribution manifests, the charts
`aiops-0.1.0.tgz` and `aiops-agent-0.1.0.tgz`, the
Compose files with every script and file that the install page names (`deploy-0.1.0.tar.gz`), the rule files, the Go modules and the Python SDK, the SBOMs, the licence
texts, the sources of what is under MPL-2.0, the sums and the provenance.

**Check what you load.** `release.pub` is the public key of the project; compare it with the one that **open: the
place where the owner publishes the key** has. No signature is in a public log.

```sh
cosign verify-blob --key release.pub --insecure-ignore-tlog --bundle SHA256SUMS.sigstore.json SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
aiopsctl dist use <the server image, by digest>     # verifies the manifest and the image with the key it carries
```

[Install a site](https://github.com/mutex-solutions/aiops-platform/blob/v0.1.0/docs/install/self-host-full.md) has the rest
of the way. The same page is `docs/install/self-host-full.md` in `deploy-0.1.0.tar.gz`.

**The Go SDK.** The modules of the release are in `go-modules-0.1.0.tar.gz`, in the layout of a module proxy. Unpack it
and put it first: `GOPROXY=file://<directory>,https://proxy.golang.org`, with `GONOSUMDB=github.com/mutex-solutions/*`.
The Python SDK is a wheel among the files.

## What the rules need

Where a ruler of your own loads the rule files, on `aiops-only`, it needs these series.

| File | Series | Labels |
|---|---|---|
| `kubernetes-workload.yaml` | The series `kube_*` of kube-state-metrics on deployments, stateful sets, daemon sets, jobs, cron jobs, replica sets and pods | `cluster` on each. Without it no rule fires |
| `host-basics.yaml` | `node_filesystem_*`, `node_memory_*` and `node_timex_*` of a node exporter, the build series of the agent, and `kube_node_*` for the hosts of a cluster | `fleet_collector_id`, which the agent of a site stamps, on the series of an agent host. On those of a node exporter of a cluster: `cluster`, no `fleet_collector_id`, and as `instance` the name of the node as Kubernetes has it, not its address and port (relabel `__meta_kubernetes_pod_node_name` to `instance`). `cluster` on `kube_node_*` |

Each file names its series in the expressions, and `aiopsctl platform-health snippet` prints the rules and routes by which
your alert router and the platform watch each other.

## Optional, and off

`aiopsctl plugin install <bundle>` appends a bundle of this table that is in the release to the profile, with its rows off,
and `aiopsctl plugin enable <row>` turns a row on.

Both commands are for the machine that holds the home, as with Compose. On a site of the chart put the rows into
`kernel.patch` and upgrade: `- insert: [...]` with the rows of the `bundle.yaml` of the bundle and their config, or
`- {id: <row>, enabled: true}` for a row of `aiops-contrib`. The rows of each bundle are in
[dist/bundles at the tag](https://github.com/mutex-solutions/aiops-platform/tree/v0.1.0/dist/bundles).

| Bundle | What | What was shown |
|---|---|---|
| `aiops-chatops-slack` | Notices, questions and approvals in a thread | On the release, against a workspace in memory. Never against the service itself. Put both tokens before the row starts, or start the server again behind them |
| `aiops-oncall-external` | Pages by an on-call engine of yours | As above: against an engine in memory alone |
| The rows of `aiops-contrib` | `blob-dir`, objects in a directory, and `signal-ingest-sample`, a pattern for a parser of alerts | Their suites, and a swap of the store on a running site |

A harness that wraps an outside agent is not in 0.1.0.

## Known limits

- **On rootless Podman** a site sets `listen.internal: "%self:8081"`. The internal listener then closes a connection of an
  instance of a remote plugin unread, where on Docker it is refused.
- **The service tokens of a site live for 365 days**, and nothing renews them by itself. A notice comes 30 days before one
  ends: run `connect.sh --renew` then.
- **A database, a home or a state directory of an earlier commit does not fit.** 0.1.0 is the first form that an upgrade
  starts from.
- **A mail and a webhook have no buttons.** The notice of an analysis names the changes that can be asked for, each with its
  `aiopsctl` command. In a thread of the chat bundle they are buttons, and so is the approval.
- linux/amd64 alone.

## Licences

Apache-2.0. Each image and archive has its notices, its licence texts and its SBOM, and what is under MPL-2.0 comes with
its sources. The stores, the dashboards, the gateway and the agent are pulled from their own publishers, unmodified, and
under their own licences: the project ships none of them.
