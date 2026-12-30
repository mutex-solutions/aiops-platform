<p align="center">
  <img src="docs/images/readme/logo.svg" alt="" width="84">
</p>

<h1 align="center">aiops-platform</h1>

<p align="center">
  <b>When something breaks, know why, and repair it once a person approves.</b><br>
  It watches your servers and clusters, turns a pile of alerts into one incident, and finds the likely cause.<br>
  Open source. It runs on your own machines, with the model you choose.
</p>

<p align="center">
  <a href="https://github.com/mutex-solutions/aiops-platform/releases/latest"><img src="https://img.shields.io/github/v/release/mutex-solutions/aiops-platform" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache-2.0"></a>
  <a href="https://github.com/mutex-solutions/aiops-platform/actions/workflows/ci.yml"><img src="https://github.com/mutex-solutions/aiops-platform/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
</p>

<p align="center">
  <a href="#quickstart">Quickstart</a> ·
  <a href="docs/install/self-host-full.md">Install guide</a> ·
  <a href="#what-you-get">What you get</a> ·
  <a href="docs/release-notes-0.2.0.md">Release notes</a> ·
  <a href="docs/architecture/08-profiles-roadmap-adrs.md">Roadmap</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

<p align="center">
  <a href="docs/install/self-host-full.md#part-a-one-virtual-machine"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/compose-dark.svg"><img src="docs/images/readme/platforms/compose-light.svg" alt="Docker Compose: one machine" width="128"></picture></a>
  <a href="docs/install/self-host-full.md#part-b-a-kubernetes-cluster"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/kubernetes-dark.svg"><img src="docs/images/readme/platforms/kubernetes-light.svg" alt="Kubernetes: with Helm" width="128"></picture></a>
  <a href="docs/install/self-host-full.md#check-the-site"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/linux-dark.svg"><img src="docs/images/readme/platforms/linux-light.svg" alt="Linux hosts: one agent on each" width="128"></picture></a>
  <a href="#work-in-slack-if-you-like"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/slack-dark.svg"><img src="docs/images/readme/platforms/slack-light.svg" alt="Slack: optional" width="128"></picture></a>
  <a href="#see-it-on-dashboards"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/dashboards-dark.svg"><img src="docs/images/readme/platforms/dashboards-light.svg" alt="Grafana® dashboards" width="128"></picture></a>
  <a href="docs/install/self-host-full.md#what-you-need"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/platforms/model-dark.svg"><img src="docs/images/readme/platforms/model-light.svg" alt="Your model: any OpenAI-compatible API" width="128"></picture></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/hero-dark.svg">
    <img src="docs/images/readme/hero-light.svg" alt="A story in four pictures: something breaks, the platform finds the cause, a person approves a restart, and the platform repairs it and then checks" width="100%">
  </picture>
</p>

<p align="center">
  <sub>Repairs are for Kubernetes clusters. On a server outside a cluster it looks for the cause and changes nothing.</sub>
</p>

## What it is

Something fails at night, and the alerts pile up. Somebody has to find out which of them matter, read the logs, look
up what was deployed last, and decide what to do. aiops-platform does the first part of that work. It puts the
alerts on one thing into **one incident**. An AI agent reads the metrics, logs, traces and last changes, and writes
down **the likely cause with the evidence**. On a Kubernetes cluster the platform can then make the repair, such as a
restart, but only after somebody asks for it and **a second person approves** the exact plan.

It is for teams that run their own servers, virtual machines or Kubernetes clusters. No public cloud is required.
You use the command `aiopsctl`, Grafana® dashboards and, if you turn them on, [web pages](docs/install/web.md) and Slack.

**Where it stands.** 0.2.0 is an early community release. So far we ran it only on test machines, and know of no site
that uses it. How often the agent is right is not measured, so read its answer as that of a colleague who may be
wrong. One installation serves one organisation. It does not wake anybody up: it sends notices, and paging needs a
pager of your own. The notes of [0.2.0](docs/release-notes-0.2.0.md),
[0.1.1](docs/release-notes-0.1.1.md) and [0.1.0](docs/release-notes-0.1.0.md) have the rest.

## Quickstart

This puts everything on **one Linux machine** with Docker Compose. Other ways: [a Kubernetes cluster with
Helm](#on-a-kubernetes-cluster), or [beside the stores you already have](#beside-your-own-observability).

**You need:**

- a machine (linux/amd64) with 8 CPUs, 16 GiB of memory and a recent Docker with Compose, and a user on it who is not
  root and may use Docker;
- a sign-in service that speaks OpenID Connect, such as Keycloak, with [a client for this
  site](docs/install/self-host-full.md#the-people-and-their-issuer) and two groups in it: who administers, and who
  approves;
- a model behind an OpenAI-compatible API, hosted or your own, with its key and price;
- a web address that takes a JSON message by POST, or an incoming webhook of Discord or Microsoft Teams, for the
  notices of incidents and approvals;
- an https webhook outside of this machine, or a mail relay, that tells somebody when the platform itself is down.

The install stops without the last one, unless you say `none`. Without the sign-in service nobody can use the site.
Without the model, incidents still open, but nothing is investigated. [Everything that is needed, and what happens
without it](docs/install/self-host-full.md#what-you-need).

**1. Get the release and check it.** You need `curl`, `openssl` and [cosign](https://github.com/sigstore/cosign).

```sh
VERSION=0.2.0
mkdir aiops-$VERSION && cd aiops-$VERSION
for f in SHA256SUMS SHA256SUMS.sigstore.json release.pub images.txt \
         aiopsctl-$VERSION-linux-amd64.tar.gz deploy-$VERSION.tar.gz; do
  curl -fLO https://github.com/mutex-solutions/aiops-platform/releases/download/v$VERSION/$f
done
cosign verify-blob --key release.pub --insecure-ignore-tlog --bundle SHA256SUMS.sigstore.json SHA256SUMS &&
  sha256sum --ignore-missing -c SHA256SUMS &&
  tar -xzf aiopsctl-$VERSION-linux-amd64.tar.gz && tar -xzf deploy-$VERSION.tar.gz
export PATH="$PWD/aiopsctl:$PATH"
```

Nothing is unpacked if a check fails. Compare `release.pub` with [the key in this repository](docs/release.pub) before you
go on. Run the next steps in the same directory and the same shell.

**2. Make a home for the site.** The first line of `images.txt` is the server image.

```sh
sudo install -d -o "$(id -un)" -g "$(id -gn)" /srv/aiops
export AIOPS_HOME=/srv/aiops/home
mkdir -p "$AIOPS_HOME/profiles/cli"
echo 'bundles: [aiops-core, aiops-cli, aiops-stack-cli]' > "$AIOPS_HOME/profiles/cli/profile.yaml"
aiopsctl dist use "$(head -n 1 images.txt)"
```

**3. Say what your site has.** Put in your own values, and leave out what you do not have yet: the sign-in options go
together, and so do the model options. The script writes every secret and certificate. It ends with what is `NOT SET
YET`: run it again to add that.

```sh
AIOPS_EDGE_ADDRESS=0.0.0.0 deploy/compose/self-host-full/prepare.sh \
  --home "$AIOPS_HOME" --state /srv/aiops/state --bootstrap aiopsctl/bootstrap.sql \
  --edge-host aiops.example.com \
  --platform-health https://pager.example.org/<token> \
  --issuer https://login.example.org/realms/it --audience aiops --client-id aiops \
  --group admin=/platform-admins --group approver=/change-approvers \
  --model-url https://models.example.com/v1 --model <id> --model-price 0.5,0.05,1.5 --model-key <file> \
  --notices https://hooks.example.org/<token>
```

`--edge-host` is the name by which your servers reach this machine. `--platform-health` is the webhook that hears when
the platform itself is down. `--model-price` is in dollars for a million tokens: in, in from the cache, and out. [Each
option](docs/install/self-host-full.md#part-a-one-virtual-machine) is in step 3 of the guide.

**4. Start it and connect it.** `aiopsctl login` prints an address and a code: open it in any browser and sign in as an
administrator. Until the server has started it finds nothing there, so try again after a minute.

```sh
docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml up --detach
aiopsctl login http://127.0.0.1:8080
deploy/helm/aiops/connect.sh --state /srv/aiops/state
```

The first start takes five to ten minutes, and the script waits for it. It prints one last command: run that too. If a
role is missing, `aiopsctl whoami` shows which groups your sign-in service sent. A site with no such client takes a
token in `AIOPS_API_TOKEN` instead.

**5. Add your first server.** On the machine of the site, make a token that lets one server join within an hour:

```sh
export AIOPS_API_URL=http://127.0.0.1:8080
aiopsctl agent token create
```

The server to watch is a Linux host with systemd. Copy `/srv/aiops/state/tls/ca.pem` there and add it to the certificates
that the host trusts. Save the token in a file, unpack the same `deploy` archive, and run:

```sh
sudo agent/install/install.sh --edge-url https://aiops.example.com:8443 --token-file <file>
```

**6. Ask it something.** Back on the machine of the site:

```sh
aiopsctl ask 'Which hosts do you see?'
aiopsctl incident list
```

The dashboards are at `http://127.0.0.1:3000` on that machine. The user is `admin`, and the password is in
`/srv/aiops/state/dashboard-ui/admin-password`.

Next:

- [let it read and repair a Kubernetes cluster](docs/install/self-host-full.md#part-a-one-virtual-machine), step 2 of the guide;
- [send the metrics and logs of that cluster](docs/install/self-host-full.md#check-the-site) with the chart `aiops-agent`;
- [test that somebody hears it](docs/install/self-host-full.md#check-the-site) when the platform itself is down.

### The daily update check

Once a day your server asks us for the newest version, and we count sites by it. It begins after the first whole day of
running. The request carries a random id, the version, and whether you installed with Compose or Helm: no name, address,
alert or number of yours. `AIOPS_UPDATE_CHECK=off` in front of `prepare.sh` turns it off before the first start, and
`aiopsctl plugin disable update-check` at any time. [What is sent](docs/update-check.md).

### On a Kubernetes cluster

You bring Kubernetes 1.30 or newer and a PostgreSQL 16 server; the rest comes as a Helm chart. Make the secrets with
`secrets.sh`, prepare the database, write a short `values.yaml`, then run `helm install` and `connect.sh`.
[Every step of the Kubernetes install](docs/install/self-host-full.md#part-b-a-kubernetes-cluster).

### Beside your own observability

You have your own metrics, logs and alerts? Run only the server and point it at them, with the profile `aiops-only`.
[Every step beside your own stores](docs/install/self-host-full.md#a-site-that-has-its-own-observability).

## What you get

### One incident instead of a pile of alerts

Alerts on the same thing go into the same incident, with a priority and a timeline. Alert rules for servers and for
Kubernetes workloads come with it. It also takes alerts from an alert router that you have or in a simple JSON form, and
it reads what your pipeline deployed and what security scanners found.

```sh
aiopsctl incident list
aiopsctl incident show <incident>
aiopsctl incident timeline <incident>
```

### A likely cause, with the evidence

For an incident on a server or a workload, an investigation starts by itself. The agent can only read, and it stops
when it has used up its budget of steps, calls, tokens and time. Each piece of evidence names the query it comes from,
so you can check it. The last part of `aiopsctl incident show` looks like this:

```text
The rollout of checkout is stuck, and the shop runs on two replicas of the old version.

cause
The deployment of 09:11 names an image that the registry does not have.

root cause  workload:shop-east/shop/Deployment/checkout
suspect     chg-41
confidence  0.90, by the word of the model

evidence, 3
  [r1] The image of checkout 2.4.1 is not in the registry.
      tool-logs-query: {namespace="shop"} |= "checkout"
  [r2] Two of three replicas are available.
      tool-metrics-query: kube_deployment_status_replicas_available{namespace="shop"}
  [r3] The change of 09:11 set the image of checkout to 2.4.1.
      tool-change-lookup: incident:1

next
  - Roll checkout back to 2.4.0.
```

<sub>This is a [test case of the project](lab/run/replay/transcripts/checkout-bad-image-1/run.yaml) in the layout of the
command. The shop is made up, and the answer was written by hand for the test: no model wrote it.</sub>

You choose the model. [Try yours on six made-up faults](docs/leaderboard.md) and, if you like, share how it went on
[the board](lab/board/README.md).

### Ask a question in plain words

```sh
aiopsctl ask 'Which hosts do you see?'
```

The answer cites what the agent read. Add `--follows <run>` to go on from an earlier run, or `--about` to ask about one
incident, server or workload. A question goes on when the command is cut off: `--run <run>` shows it again, and
`--cancel <run>` ends it.

### Repairs that wait for a second person

On a Kubernetes cluster that you allow it to change, there are five actions: restart, scale or roll back a workload,
delete a pod, and stop new pods on a node. One person asks for a change, and the plan says what it will touch. Another
person approves: whoever asked has no vote.

```sh
aiopsctl change request rollout-restart --target workload:prod/shop/Deployment/web
aiopsctl approvals list                                 # what waits for a vote
aiopsctl approvals show <approval>                      # the plan, and the command that approves it
aiopsctl approvals approve <approval> --plan <digest>   # as another person
```

The change is made with a credential of its own, which ends with it. Then two checks see whether the change took
effect and whether the alert cleared. On a server outside a cluster the platform only reads: it changes nothing there.

### Work in Slack, if you like

An optional bundle brings notices, questions and approvals into a Slack thread, with a button for the restart and one for
the approval. It is off until you turn it on. So far it was tested only against a stand-in, never against Slack
itself. Without it, notices go to a web address or by mail, and people approve with `aiopsctl`.
[What the bundle is, and its limits](docs/release-notes-0.1.0.md#optional-and-off).

### See it on dashboards

Five dashboards come with the site: all incidents, one incident, changes, the fleet of agents, and controls with their
findings. With one more token, incidents and changes are also marked on the graphs.
[Open the dashboards](docs/install/self-host-full.md#check-the-site).

### Know who did what, and how you score

An audit log records what was done. `aiopsctl audit export` prints it, and `aiopsctl audit verify` finds what somebody
changed in it afterwards.

What two families of security scanners find becomes a score on the project's own list of controls. The score says nothing
about any official framework.

### Change any part of it

Every feature is a plugin behind a versioned contract with its own tests. Write one in Go or Python, or connect a
store of yours with a pack that needs no code. `aiopsctl plugin new` writes the first version for you. No contract is
stable yet: expect to build or check a plugin for 0.2 again for the next minor release.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/how-it-works-dark.svg">
    <img src="docs/images/readme/how-it-works-light.svg" alt="One agent on each of your servers and clusters sends metrics, logs and traces to your Grafana® stack. aiops-platform takes alerts and evidence from it and brings the cause and a question to your team. After an approval, it makes the change, on Kubernetes clusters only." width="100%">
  </picture>
</p>

1. **One agent** runs on each server and cluster: Grafana Alloy, unmodified. One command installs it on a server, and
   one Helm chart on a cluster. It sends metrics, logs, traces and profiles through a gateway that knows each agent.
2. They land in **the stores of your site**. Grafana Mimir™, Loki®, Tempo® and Pyroscope™ are the default.
   Other systems connect through [connector packs](examples/reference-pack/README.md).
3. **aiops-platform** is one server program, `aiops`. It takes in the alerts and opens incidents. An AI
   agent inside it investigates with the model that you chose, and can read a cluster too.
4. **Your team** reads the cause and decides. Approved changes go to Kubernetes clusters only.

0.2 covers three of seven planned areas: incidents, changes and compliance. The other four are security operations,
cost, continuous improvement and executive reports. They are on the
[roadmap](docs/architecture/08-profiles-roadmap-adrs.md), and so is paging with on-call schedules.

## Documentation

| For | Read |
|---|---|
| Start | [Install guide](docs/install/self-host-full.md), release notes of [0.2.0](docs/release-notes-0.2.0.md), [0.1.1](docs/release-notes-0.1.1.md) and [0.1.0](docs/release-notes-0.1.0.md), [what you need](docs/install/self-host-full.md#what-you-need) |
| Run | [On one machine](docs/install/self-host-full.md#part-a-one-virtual-machine), [on rootless Podman](docs/install/self-host-full.md#a-site-on-rootless-podman), [on Kubernetes](docs/install/self-host-full.md#part-b-a-kubernetes-cluster), [beside your own stores](docs/install/self-host-full.md#a-site-that-has-its-own-observability), [check the site, add hosts, clusters and people](docs/install/self-host-full.md#check-the-site) |
| Limits | [Known limits](docs/release-notes-0.1.0.md#known-limits), [what was tested and how](docs/design/s8b-report.md), [what the update check sends](docs/update-check.md) |
| Try a model | [Your own model on six made-up faults](docs/leaderboard.md), [the board of what users shared](lab/board/README.md) |
| Extend | [Plugin system](docs/design/plugin-system-2026-11.md), [example plugins](examples/), [an example connector pack](examples/reference-pack/README.md), [the plugin index](docs/plugin-index.md), [Python SDK](python/README.md), [optional bundles](dist/bundles/) |
| Understand | [Architecture](docs/architecture/README.md), [decisions](docs/architecture/00-decisions.md), [roadmap](docs/architecture/08-profiles-roadmap-adrs.md), [design records](docs/design/) |
| Help | `aiopsctl help`, [GitHub Issues](https://github.com/mutex-solutions/aiops-platform/issues) |

## Update

A site that you made from a commit before 0.1.0 cannot be upgraded: install it anew.

The log of the server, and `aiopsctl` on its machine, say when a new version is out. Nothing is downloaded or installed by
itself. Read the notes of the version on the [releases
page](https://github.com/mutex-solutions/aiops-platform/releases), and [back up the
site](docs/install/self-host-full.md#part-a-one-virtual-machine) before you change anything. To bring the agent of a
server to the version that your site asks for, run `sudo agent/install/install.sh --upgrade` on that server.

## Contributing

Issues, questions and design feedback are welcome. The project is not ready for feature contributions yet.
[CONTRIBUTING.md](CONTRIBUTING.md) says how far each phase is, how to run the tests, and where things are in the
repository.

## Security

Report a weakness in private, as the [security policy](SECURITY.md) describes. Please do not open a public issue for one.

## License and trademarks

Licensed under [Apache-2.0](LICENSE); see [NOTICE](NOTICE).

The kernel is a Go port of Cordis and cordis-plugin-loader, both MIT, as
published by the DeepSeek Harness. Upstream components keep their own licenses.
The AGPL-3.0 services of the default stack run unmodified as separate
processes, and the project links none of their code. The full review is in the
[licence audit](docs/design/licence-audit-2026-11.md).

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.

## About and contact

aiops-platform is made by [Mutex Solutions](https://mutex.solutions).

- Questions and bugs: [GitHub Issues](https://github.com/mutex-solutions/aiops-platform/issues)
- Security reports: [a private report](https://github.com/mutex-solutions/aiops-platform/security/advisories/new), never a public issue
