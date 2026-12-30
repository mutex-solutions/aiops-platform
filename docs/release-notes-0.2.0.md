# aiops-platform 0.2.0

This early release adds web pages, browser sign-in, roles by group, plugin management from a page and notices for chat.
It fixes problems from the first installs.

## Read this first

- **Compare your lists of people before the first start.** At startup the server removes any role the old config
  gave a person and the new one omits, even if someone also granted it by hand. The last `platform-admin` stays
  until replaced. Group grants are independent: a person can still have the same role through a group.
- **No one gains `platform-admin` automatically on upgrade.** No group or other role grants it. Without a `platform-admin`,
  plugin management stays closed in the browser. The internal listener still serves plugin management.
  The web interface and administration are off by default. With `web` on, enable administration by naming a
  `platform-admin` in `kernel.people.platformAdmins` or with `prepare.sh --platform-admin`, or by setting
  `administration: true` on the `web` row.
- **If Helm lists `kernel.leases.namespaces`, set `kernel.leases.nodes: true` to keep `lease-cordon` and `cordon-node`.**
  Keep it set if you may still roll back a cordon; otherwise use `kubectl uncordon` by hand. `allNamespaces: true`
  still allows cordons by default.
- **Copy your trust file before naming a `platform-admin` on Helm.** A nonempty `kernel.trust` or a name in
  `kernel.people.platformAdmins` makes the server read the chart's trust file instead of `trust.yaml` in its volume.
  Copy the whole volume file into `kernel.trust` first to keep accepting plugins signed by those keys.
- **If Helm sets `global.imageRegistry`, check `tracesStore.initContainers`.** Give the list again with the image
  from your registry, or set it to `null` to skip the wait. With the traces store on, Helm refuses the old image there.
- **Name a private registry before the server installs from it.** Use `--registry` in `prepare.sh`, `kernel.registries`
  in Helm, or the exact authority of an index in the operator's `trust.yaml`. An explicit `registries` list in the
  `plugin-manager` row overrides either installer's list, even when set to `[]`.
  A refusal points to the setting, and existing installations keep running.

## Upgrade from 0.1.1

### Before

| If your site has ... | Do this |
|---|---|
| Docker Compose | Stop the services. Copy `/srv/aiops` with owners and modes kept. |
| Helm | Back up both databases, the object store, kernel volumes, backend PVCs and chart values. Save the current Secrets from the cluster or your secret store. The initial `secrets.yaml` lacks some service tokens. |
| Credentials in a row's config | Move them to the secret store and use `${secret:<name>}` before enabling administration. |

The settings page shows unmarked values to a `platform-admin`. Update all servers and any `aiopsctl` that renders
the profile before saving. Older versions reject `set`.

### Docker Compose

1. Check and unpack the 0.2.0 files as in step 1 of the
   [README quickstart](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/README.md#quickstart).
   Put the new `aiopsctl` on `PATH`. Work in the directory where you unpacked the files.
2. Save any custom edits to `/srv/aiops/state/.env` and `/srv/aiops/state/patch/aiops.patch.yml` before continuing.
   `prepare.sh` regenerates both. Merge your patch changes into its input, `deploy/compose/self-host-full/kernel.patch.yml`.
3. Run `export AIOPS_HOME=/srv/aiops/home`. Choose the image you use from `images.txt`:
   - Base (`aiops`), first line: `aiopsctl dist use "$(head -n 1 images.txt)"`.
   - `aiops-contrib`, third line: `aiopsctl dist use "$(sed -n '3p' images.txt)"`.
4. As the user of the home, not root, run
   `deploy/compose/self-host-full/prepare.sh --home "$AIOPS_HOME" --state /srv/aiops/state`.
   Skip `--bootstrap` for existing state, and `--platform-health` if the router config and receiver exist.
   With `--platform-admin`, give `--issuer`, `--audience`, all people and groups, and sign-in options again.
5. Reapply custom `.env` settings without overwriting the new image reference. Start the services with
   `docker compose --env-file /srv/aiops/state/.env -f deploy/compose/self-host-full.yaml up --detach`.
   Then run any commands with `--force-recreate` that the script prints.
   After a new server image, start each remote instance again on the host with `aiopsctl plugin start <id>`.

### Kubernetes

Review `kernel.people`, `kernel.trust`, `kernel.registries` and `kernel.leases`.
Keep `kernel.telemetryToken: true` if you already watch the page path.

- If you override `kernel.image`, set it to the full image reference by digest for your 0.2.0 distribution.
  For `aiops-contrib`, use the third line of `images.txt`. An old pin overrides the chart's new image.
- For PostgreSQL other than 16, set `global.database.majorVersion` to your server's major version.
- If you mirror images, check `tracesStore.initContainers`. Custom object store and wait images need `sh` and `curl`.
- For `aiops-only`, replace `-f values.yaml` in either command below with `-f values-aiops-only.yaml -f values.yaml`.

```sh
helm upgrade aiops oci://ghcr.io/mutex-solutions/charts/aiops --version 0.2.0 -n aiops-backends -f values.yaml
```
For an offline site, run `helm upgrade aiops aiops-0.2.0.tgz -n aiops-backends -f values.yaml` instead.
If you used `--set-file kernel.authorities=<file in PEM>`, give it again, or keep the PEM in `kernel.authorities`.
The chart for the cluster agent is `aiops-agent`.

### What changes by itself

At the first start the server applies these additions. It drops no table or column.

| Schema | What changes |
|---|---|
| `approval`, version 2 | Adds `stands_for` to say what a ticket stands for. |
| `casefile`, version 2 | Adds evidence and the listed suspect change to the investigation view. |
| `secrets`, version 2 | Adds `add_secret` to the list of operations, with no table change. |
| `tenant_directory`, version 2 | Adds `group_member` for the groups and roles last seen for a person. |
| `plugin_manager`, version 1 | Adds `act`, a table of plugin changes with who asked, the stages and the outcome. |

Two jobs take an alert to its incident. Workers check the queue more often and hold one more PostgreSQL connection
per process. By default all four chart stores wait for the object store in an init container.
Questions survive a disconnect. Target refusals go on record.

### Back to 0.1.1

On a local kind Kubernetes cluster with PostgreSQL 18.7, the upgrade from 0.1.1 and chart rollback to 0.1.1 used
unchanged test values. The upgrade used a pre-release build of `main` (`b4d7ccf26`), not the final signed assets.
Before upgrade, after upgrade and after rollback, 102 of 102 rows were active. The sampled API results showed no
change to the incident, approvals, changes or secret names.

**Rolling back the chart does not restore data.** A user removed from the configuration lost previously retained
grants on upgrade and did not regain them after chart rollback.

To restore from backup, stop writes and restore the data, configuration and secrets together from the same
pre-upgrade backup before starting 0.1.1. **A restore loses writes made since the backup.**

- On Compose, restore `/srv/aiops` with owners and modes kept. This includes `state/site/people.yml`,
  `home/trust.yaml` and the old distribution (`home/image.yaml` and `home/verified/`). Use the 0.1.1 Compose files
  and `aiopsctl`.
- On Helm, restore both databases, the object store, kernel volumes, backend PVCs and Secrets. Use the 0.1.1 chart
  with the saved values, without `kernel.trust` or `groups`, `groupsClaim`, `viewers`, `platformAdmins` and `login`
  under `kernel.people`.

Use the old patches without `set`, group mappings, `groupsClaim` or `login`. The old trust file must have neither
`confirmers` nor `additions`. People with roles by group alone have no role on 0.1.1.

## What is new

### People and sign-in

`aiopsctl login` gives you a browser address and code; `aiopsctl logout` ends sign-in. `aiopsctl whoami` shows your subject
and groups; `aiopsctl token` is for scripts. Map groups with `kernel.people.groups` or `prepare.sh --group`. Name readers
with `kernel.people.viewers` or `--viewer`. Slack needs a subject binding. The last `platform-admin` stays until replaced.

### The web interface

The public address has a landing page at `/`. To use `/ui/`, enable `web` with an issuer client and HTTPS in front.
See the [web guide](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/install/web.md). Refusals name
the roles that can open the page and give a link to send. Now shows waiting tickets, unacknowledged pages and open
incidents. An incident shows analysis, evidence, alerts, changes, pages and history. Operators can acknowledge a page,
investigate again, resolve, merge or rate the answer. `publicUrl` on `paging` and `router` links to the incident.
Findings shows the score and gaps, findings, controls and risk decisions. Fleet shows agents and why config is withheld.
Site shows on-call, people and roles, senders, plugins and the end of the audit log. All three are read-only.
The pages ship IBM Plex Sans and IBM Plex Mono, including Vietnamese letters, and fetch no fonts.

### Plugins from a page

A `platform-admin` can review a trusted plugin by address, install that digest with rows off, switch added rows where
allowed, and remove a plugin but keep its data. Plugins shows what's missing, what blocks changes and the release
inventory by name. Trust shows publishers and indexes. Activity shows who asked, stages, results and any Undo.
A `platform-admin` can edit added plugins and bundles, see each field's layer and get patch lines for settings in Git.
`set` replaces named top-level fields; `config` replaces all. A `tenant-admin` gives or removes secrets on a page with
names and destinations, not values. If a plugin has a stored secret, changing its settings on the page requires
both roles and a fresh sign-in. With `freshSignIn: false`, the pages cannot complete the change.

For plugins outside `aiops`, `connect.sh --secrets` takes `<owner>/<plugin>/<name>`.
Use a pull-only Docker `config.json` for registry credentials.
Compose takes its path with `--registry`; Helm takes an existing Secret and key, `.dockerconfigjson` by default.

### Notices

On Compose use `--notices-preset` with `--notices`. On Helm, `kernel.notices` takes `{preset: discord}`, `{preset: teams}`
or a JSON `template`; `true` keeps the old body. The gateway certificate notice gives the renewal command 30 days ahead.

### Changes, investigations and questions

Changes lists requested changes with plan, receipt, checks and rollback. An approver votes on the ticket as read.
If it changed, the page shows the difference and asks again. `GET /v1/approvals/{id}` shows its purpose and roles.
`kernel.leases.refuseManaged: true` or executor `refuseManaged` blocks scale and rollback on GitOps-owned workloads.
Otherwise the plan names the owner and warns that it will undo the write. Without Helm the cordon account stays;
`aiopsctl lease accounts --no-nodes` prints the accounts without it.
Ask shows live steps, answer, evidence and a follow-up. Incidents show live steps and restrict access to raw results.
`aiopsctl ask` prints the run id first; `aiopsctl ask --cancel <run>` stops it. The `node` operation in
`tool-kubernetes-read` shows starts, ends and restarts by time across namespaces. For memory kills it looks at neighbours.

### Installing with Helm

`kernel.model.apiKey` names a Secret and key instead of passing it through `connect.sh`. The install guide lists
Secrets, keys, forms and restart steps for GitOps or external stores. Service tokens still need a person. `kek-key` can be
base64 text. `global.database` and `secrets.sh` let two sites share PostgreSQL with separate databases, logins and role
prefixes. `podAnnotations` adds pod annotations; set them for the three packaged charts too.

### Packs, index and signatures

`contrib/pack-host-disk` has two rules for low or fast-filling disks, a runbook and a generic JSON alert row.
`contrib/pack-service-alerts` takes alerts with an `app` label. Both packs have no code and their rows start off.
The plan is to publish the first [project index](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/plugin-index.md)
after 0.2.0. Runs on the 1st and 15th of each month prepare candidates. Only approved candidates are signed with
the release key and published. Add the index with `aiopsctl index add` when it is up. Each artifact still needs
its publisher's signature.
`key generate`, `plugin sign` and `key show <file>` print the key id that `trust.yaml` uses. `key show` takes a public
key or a private key with its password. On Helm the chart passes the trust file to the server with `--trust`.

### Try your own model

`lab/run/live/short.sh` tries six made-up faults on a separate machine. The OpenAI-compatible provider now takes
`answerFormat` and `extra`. The [guide](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/leaderboard.md)
says how to share a result. The board is a smoke test. It does not measure accuracy on your site.

## For authors of plugins

Plugin API 0.7 adds `title`, `description` and `x-aiops-secret` to schemas. Plugins for 0.6 still load without them.
`plugin check` warns about unmarked credential-like fields outside `aiops` and `contrib`. A `secrets` provider needs
`PutIfAbsent`; consumers need no change. An `authz` provider needs `Roles` for `tenants` 0.3. Providers of `pluginManager`,
the directory and the secret store must attest again. The manager refuses calls with no caller and checks
`platform.plugins` even on reads, except that `Wants` checks `secrets.write` instead. The other two check writes
to roles, platform users and secrets. For those two, no caller means site config.
See [the author guide](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/plugins/write-and-publish.md).

## Repaired

- The final request gets time based on earlier requests. The answer gives cause and next steps first. The budget counts
  reasoning tokens; add `{tokens}` to custom `answer-now` text. A follow-up can use what an unanswered run read.
- The gateway waits for its first config. The stores wait for the object store instead of restarting. Dashboards use
  `global.database.majorVersion`. The install guide names the PostgreSQL versions tried, where to find `bootstrap.sql`
  and an ingest token the site keeps. As a dependency, the chart leaves the logs rollout operator off.
- `aiopsctl dist build` gives back about 2.5 GB before compiling. Hooks and events stay within their own kernel.
- Concurrent first texts for a tenant share one salt for pseudonyms. An interrupted first write keeps its salt.
- No receiver means no job or retry. The log says so once per class. A new address counts from the next notice.
  Webhooks can ask for a fraction of a second with `Retry-After`.
- `aiopsctl` can replay several connector packs in one run, with separate modules and the same checks as `plugin install`.
  Drafts use a throwaway key trusted only in the replay home. Signed packs can replay with only the release key through
  `plugin verify` and `index compose --check`.
- Losing the executor around a write leaves the change `uncertain` with `executor_lost`. It does not ask for rollback.
- Refusals say why in `aiopsctl change request`, `POST /v1/changes` and Slack. Find a target denial in `aiopsctl change show`
  and the incident timeline. The server removes credentials and personal data and cuts executor text to one line of at most
  1,000 characters. A config refusal names only file, line and row, not the value, in the log and administration API.
- A cited GitOps sync shows app, revision, destination cluster and namespace, and time in the web interface, Incident
  dashboard and `aiopsctl incident show`. Open the change in the web interface, Changes dashboard or `aiopsctl change show`.

## What was only tried on test machines, and what is not there yet

A separate Chromium smoke test used the `web` and `identity-oidc` plugins with Keycloak 26.8.4 and a fake directory,
fake permissions and fake stores. Two users with roles reached Now. One user with no role was refused.
Production group sync and fresh sign-in with `max_age` were not checked.

The Discord and Teams presets follow published formats and were not tried against the services. The web design
records no check of form headers or secure cookies on localhost, and no streams through a proxy or with a separate
worker. It does not measure busy-page or transcript costs. The administration design did not verify GitOps pruning
of the home volume, locks on network storage or whether publishers will show fingerprints. Grafana with the issuer
and Compose on Podman were not tried. The board design records no full script run or editor-link try from an outside
account at that date. Resume after reboot was not tried. Setup time, extra cluster memory and how many servers take
the setup requests are unknown.

You cannot add or remove a signer from a page. Name the key in `kernel.trust` or `trust.yaml`. There is no catalogue
page: add by address or by `<id>@<version>` from an index the site trusts. There is no page to replace an installed
version or edit people and roles. Configure rows that identify people or add a chat surface on the host and switch
them on there with `aiopsctl plugin enable <row>`.

On Compose, start each remote plugin process on the host with `aiopsctl plugin start <id>` before switching it on.
After switching it off or removing it, stop the process on the host as shown in Activity. On Kubernetes, configure
the process and certificate in `plugins.remote`.

To request a purge of a removed plugin's data, run `aiopsctl plugin purge <id> --confirm` on the host.
After a second person approves the request, repeat the command to purge the data.

## What you get

As in [0.1.1](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/release-notes-0.1.1.md), the linux/amd64
images and files, now with 0.2.0 in their names. Compare `release.pub` with the
[project key](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/release.pub).
```sh
cosign verify-blob --key release.pub --insecure-ignore-tlog --bundle SHA256SUMS.sigstore.json SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
```
The `aiops` and `aiops-agent` charts come as `.tgz` files and as OCI charts tagged `0.2.0`, signed with the release key.
`charts-0.2.0.tar.gz` has their signed layouts. Each data pack is a signed OCI artifact at its own version. `packs.json`
lists the addresses by digest. `packs-0.2.0.tar.gz` holds the artifacts for offline use.
```sh
cosign verify --key release.pub --insecure-ignore-tlog=true ghcr.io/mutex-solutions/charts/aiops:0.2.0
```

## Security

OpenTelemetry Go moves from 1.47.0 to 1.48.0 and its `otlploghttp` log exporter from 0.23.0 to 0.24.0 (#89).
The upstream fixes prevent invalid UTF-8 from causing a whole export to fail, keep a receiver's `Retry-After`
within the retry limit and keep credentials out of logs when a header variable is malformed.

## Known limits

The limits of [0.1.0](https://github.com/mutex-solutions/aiops-platform/blob/v0.2.0/docs/release-notes-0.1.0.md)
and 0.1.1 stand, except that a refused change now says why. One process serves one tenant. Paging needs an outside provider.
Ask has no list or stop button. If the server stops, failure may show only after the run's time is up. A proxy must
pass live steps without buffering. An issuer lockout does not end a web session at once. Some old tickets and long
plans have no vote buttons. Request changes outside the web interface. A merge cannot be undone. Dashboards do not
link to the pages, and Site does not verify audit seals. The web guide explains limits on roles and fresh sign-in.

## Licences

As in 0.1.0: Apache-2.0, with notices, licence texts, SBOMs and MPL-2.0 sources. The fonts use SIL Open Font License 1.1.

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
