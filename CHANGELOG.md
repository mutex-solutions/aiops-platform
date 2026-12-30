# Changelog

All notable changes to this project. The versions follow [Semantic Versioning](https://semver.org). A pull request
writes its entry in [docs/changelog.d](docs/changelog.d/README.md), not here.

## [0.2.0] - 2026-12-30

### Upgrade notes

- **Before enabling administration**, move credentials stored as ordinary settings to the secret store and replace them with `${secret:<name>}` references. Older schemas may not mark credentials, and the settings page shows unmarked values. Upgrade all servers sharing the profile before saving, and `aiopsctl` too where it renders that profile: older versions reject `set`. Before rolling back, restore patches that the older version can read. See [Plugin settings](docs/install/web.md#plugin-settings).
- **A node can no longer be cordoned where `kernel.leases` of the chart lists namespaces.** The upgrade takes the account `lease-cordon` and its right on nodes away, and `cordon-node` is no longer offered. Set `kernel.leases.nodes: true` in the values of the upgrade to keep it. Do so too while a node is still cordoned by an action whose rollback may be asked for: without the account you take the mark away by hand, with `kubectl uncordon`. A site with `allNamespaces: true`, and one without the chart, keeps the action. See #34.
- **The four stores of the chart have an init container** with the image of `objectStore`. With `global.imageRegistry`, give `tracesStore.initContainers` again with the image of your registry, or set it to `null` for no wait. The chart does not render before that, and says so.
- **A plugin of your own that provides `secrets`** has one method more to bring, `PutIfAbsent`. One that only uses `secrets` runs as it is.
- **A person who is no longer in the configuration loses the role.** The first start after the upgrade takes a role from everybody whom an earlier configuration named and today's does not, also where the same person was given that role by hand. See `docs/adr/ADR-071-people-sign-in.md`.
- To install through the server from a registry on a private address, name it first: `--registry` of `prepare.sh`, `kernel.registries` of the chart, or `registries` in the config of `plugin-manager`. Until then such an install is refused, with this setting in the answer. The exact authority of an index that the operator's `trust.yaml` names is also permitted. Existing installations continue to run.
- **An older server refuses a `trust.yaml` with the fields `additions` or `confirmers`.** The chart and `prepare.sh` write `confirmers` where you
  name a `platform-admin`, so take the names out before you go back to an older version. See #66.

### Added

- **Plugin changes in the web interface.** A `platform-admin` can review and install a trusted plugin by address, switch added rows on or off where the site permits it, and remove a plugin without erasing its data. Activity shows who asked, the stages and the result, and offers Undo where available. New rows arrive switched off by default.
- **Administration in the web interface**, off by default. A `platform-admin` can see added plugins and the release inventory, rows that block other changes, what an added plugin still needs, and where its settings come from. Trust shows the site's publishers and indexes. The inventory shows names, not values. See `docs/install/web.md` to turn on administration.
- **Plugin settings and secrets in the web interface.** A `platform-admin` can edit settings of added plugins and bundles, see which layer sets each field, and get patch lines for settings held in Git. A `tenant-admin` can supply or remove plugin secrets on a separate page that shows names and destinations, never stored values. Editing the settings of a plugin with a stored secret takes both roles.
- `connect.sh --secrets` also takes a file `<owner>/<plugin>/<name>`, for a plugin that is not of `aiops`.
- **`kernel.leases.nodes`** says whether an approved action may cordon a node, and `aiopsctl lease accounts --no-nodes` prints the accounts without that one. See #34.
- **A site can refuse a scale and a rollback of a workload that a GitOps controller owns**, with `kernel.leases.refuseManaged: true` or `refuseManaged` of the executor. Without it the plan names the owner and warns that the write will be undone, as before. See #34.
- **A release publishes both Helm charts** to `oci://ghcr.io/mutex-solutions/charts`, signed with the release key and tagged with the chart version. The `.tgz` files stay in the release for sites without a network. See #32.
- **`kernel.model.apiKey`** names a Secret with the key of the model, so no run of `connect.sh` hands it over. See #22.
- **The install page lists every Secret of the chart** with its keys, its form and what a change needs, for a site whose Secrets come from GitOps or an external store. The service tokens are still made by a person. See #21.
- **`kek-key` may be the text of the key in base64**, for a store that takes text alone. See #21.
- Plugin API 0.7 adds titles, descriptions and a secret mark to config schemas. `plugin check` warns about unmarked credential-like field names in plugins that are not of `aiops` or `contrib`. The 0.7 distribution still accepts plugins that require 0.6 and do not use the new keywords.
- **Two packs with no code under `contrib/`.** `contrib/pack-host-disk` has two alert rules for a filesystem that is low or fills fast, a runbook for the investigation, and a row that takes disk alerts as generic JSON. `contrib/pack-service-alerts` has a row for an application that names itself in the label `app`. Each row is disabled until a site enables it.
- **`podAnnotations`** adds annotations to every pod of the chart. See #27.
- **A notice before the certificate of the gateway ends**, 30 days ahead, with the command that renews it. See #20.
- **The public address answers at `/`** with a small page that says what runs there. See #17.
- **The first `platform-admin` of a site**, who may manage plugins: name them in `kernel.people.platformAdmins` of the chart or with
  `--platform-admin` of `prepare.sh`. Nobody has the role by default, by a group or by an upgrade. Who leaves the list loses it at the next
  start, but the last one stays until there is another one. See #66.
- **A refused page of the web interface says who can open it**, and gives a link to send. See #66.
- **A key fingerprint for publishers and sites**: `key generate`, `plugin sign` and the new `key show <file>` print it in the form the site compares, the key id that `trust.yaml` reads. `key show` reads a public key file, or a private key file with its password. See #66.
- **A leaderboard of your own tries.** `lab/run/live/short.sh` tries the platform with a model that you bring on six made-up faults, and `docs/leaderboard.md` says how to share the result. See #52.
- **Settings of an OpenAI-compatible provider** for servers that differ: `answerFormat` and `extra`.
- **Two sites can share one PostgreSQL server**: `global.database` of the chart and the options of `secrets.sh` name the databases, the logins and the prefix of the roles. See #23.
- **`kernel.people.viewers`** of the chart, and `prepare.sh --viewer` with Compose, name people who only read. See #29.
- **What happened on a node.** `tool-kubernetes-read` has the operation `node`: what started, ended or restarted on one node, by time, over all namespaces. An investigation of a container that was killed for memory now looks at its neighbours too. See #56.
- **Notices in the form of a chat service.** The webhook notifier has a preset for the incoming webhooks of Discord and of Microsoft Teams, and a template of JSON for any other service: `kernel.notices` of the chart takes `{preset: discord}`, `{preset: teams}` or `{template: …}` beside `true`, and `prepare.sh` takes `--notices-preset`. The default body is the same as before. See #30.
- **`aiopsctl login`, `logout`, `whoami` and `token`**: sign in to a site with a browser, with no token to paste. See #51.
- **Roles by the groups of the issuer**, in `kernel.people.groups` of the chart. See #50.
- **A plugin index of the project.** It lists the packs of `contrib/` and plugins of other publishers, signed with the release key and renewed twice a month. No site reads it by default: [one command](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/plugin-index.md) adds it, and an artifact is still verified by the signature of its own publisher. The first document comes after this release. See #67.
- Server pulls can use a registry's pull-only Docker `config.json`. Name the registry with `--registry` on Compose, by the path of its credential file, or `kernel.registries` on Helm, by the name of an existing Secret and its key, `.dockerconfigjson` by default.
- **A release publishes each data pack of `contrib/`** as a signed OCI artifact of its own, at the version of the pack. `packs.json` lists the addresses by digest, and `packs-<version>.tar.gz` holds the same artifacts for a site without a network.
- **Change one field of a row's config.** `set` in a patch, such as `kernel.patch` of the chart, replaces the fields that it names, so nobody has to repeat the people of a site to change one limit. `config` still replaces all of it. See #26.
- **Who may sign a plugin, from the chart**: `kernel.trust` is a whole `trust.yaml`, which the server reads by its new flag `--trust` in place of the
  one in the volume. See #66.
- **The web interface brings its fonts**, IBM Plex Sans and IBM Plex Mono under the SIL Open Font License 1.1, so a page looks the same on every machine and asks no other host for a font. The letters of Vietnamese are among them. See #53.
- **A web interface of the platform**, off until you set the row `web`: sign in with your issuer, see what waits now, the incidents, and one incident with its analysis, evidence, alerts, changes, pages and history. `docs/install/web.md` says how to turn it on; it needs HTTPS in front. See #53.
- **In the web interface an operator can act on an incident**: acknowledge its page, investigate again, resolve, merge into another one, and say whether the agent was right. The link of an on-call page and, with the new `publicUrl` of the row `router`, of a notice opens the incident there while the row `web` is on. See #53.
- **Ask the agent in the web interface**, and watch it work: a question has a page of its own with the steps as they come, the answer, what it rests on and a follow-up. The page of an incident shows the steps of a running investigation too, and whoever may ask the agent reads there what the tools gave back. See #53.
- **Changes and tickets in the web interface**: the list of changes, the page of a change with its plan, receipt, checks and rollback, and the page of a ticket, on which an approver votes. A vote counts only for the ticket as it was read: if it changed meanwhile, the page says what is different and asks again. `GET /v1/approvals/{id}` says what a ticket stands for and which roles its level asks for. The schema of `approval` gets one column. See #53.
- **The pages Findings, Fleet and Site** of the web interface: the score with what it does not know, the findings, the controls and the decisions on risks; the agents and why one gets no new configuration; who is on call, the people and their roles, the senders, the plugins and the end of the audit log. They read and do not write. See #53.

### Changed

- **An alert is in its incident sooner.** A job starts within about a tenth of a second of its commit, where it waited for up to a second, and the way from a webhook to the incident has two of them. Each process that works jobs holds one more connection to PostgreSQL for it.
- **The plugin manager now checks `platform.plugins` itself**, on reads too, and refuses a call with no caller. The directory and the secret store
  check who may change tenant roles, platform users and secrets, even where a route misses the check. A write with no caller stays config of the
  site. A provider of one of these three definitions attests its new suite revision. See #66.
- **A question goes on when you leave.** A client that is cut off no longer cancels its run: `aiopsctl ask` prints the id of the run first, and `aiopsctl ask --cancel <run>` ends it. See #16.
- **A change that an executor refuses says why.** The refusal of `aiopsctl change request` and of `POST /v1/changes` has the reason, and so has the answer to a click in Slack. Where the target is the reason, such as a restart of a Deployment with the strategy `Recreate`, the request is also on record as a denied change, which `aiopsctl change show` and the timeline of the incident have. See #38.
- **The words of an executor in a change are scrubbed** of credentials and personal data, stand on one line and end after 1,000 characters. See #38.

### Fixed

- **A slow model gets time for its answer.** The time kept for the last request follows how long the requests of the run really take. See #14.
- **A question can follow a run that ended without an answer**, and goes on from what that run read. See #15.
- **The gateway waits for its first configuration** in place of restarting until it is there. See #24.
- **The dashboards know the major version of their PostgreSQL**, by `global.database`. See #25.
- **The install page** says which PostgreSQL was tried and where `bootstrap.sql` is, and names an ingest token that the site keeps. See #18 and #19.
- **The stores wait for the object store** in place of ending and starting again until it answers. At the first start of a site, that of profiles, of logs or of traces could end when the object store came up later.
- **`aiopsctl dist build` gives some 2.5 GB of memory back** before it compiles, which it held after its scan of the program.
- **The first texts of a new tenant no longer fail on a busy database.** Several at once agree on the salt of their pseudonyms at the first write, in place of waiting for each other. A tenant whose first text was cut off by a stop of the process keeps the salt that it had begun with.
- Hooks and events no longer reach listeners of another kernel in the same process. A server runs one kernel, so nothing changes there.
- **The chart as a dependency of another chart** no longer starts the rollout operator of the logs store. The install page has an example. See #33.
- **The last answer knows how long it may be.** The model reads the number of tokens that its last answer may have, what it reasons included, and gives the cause and the next steps first. A site with its own words for the notice `answer-now` adds `{tokens}` to them. See #57.
- **A site with no receiver of notices is quiet.** Where nobody receives a class of notices, no job is made and nothing is tried again; the log says so once for each class. An address that is set later counts from the next notice on. See #55.
- **A webhook that answers `Retry-After` with a fraction of a second** gets the time that it asks for. See #30.
- **The connector scenario replays more than one pack in a run of `aiopsctl`.** Each replay boots with modules of its own, so it carries nothing over from the command or from the replay before it.
- **The connector scenario replays the packs of `contrib/`** and checks their signature as `plugin install` does. A draft is signed with a throwaway key that only the home of its replay trusts; `plugin verify` and `index compose --check` replay the signed artifact and accept the release key alone.
- **A restart in the middle of a write no longer reports the change as failed.** Where the row of an executor ended just before its write or cut it, the change was `failed` with `inactive context`, and people were asked to approve a rollback. Nobody knows then whether the write is there, so the change is `uncertain` with `executor_lost` now, and nothing rolls back. It was never applied twice.
- **An investigation shows the GitOps sync it cites.** The incident in the web interface, the Incident dashboard and `aiopsctl incident show` give the application, revision, destination cluster and namespace, and sync time. The change opens in the web interface, in the Changes dashboard and with `aiopsctl change show`. See #46.

### Security

- **A refusal never repeats a value of a config.** When a layer file held something that does not compose, such as text around a `${secret:}` reference, the message quoted the value, and it went to the log and to the answer of the administration API. It names the file, the line and the row alone. See #80.
- **OpenTelemetry 1.48.0**, with its log exporter `otlploghttp` at 0.24.0. The OpenTelemetry Go pins move from v1.47.0 and that exporter from v0.23.0, for three upstream fixes: a text that is not UTF-8 no longer fails a whole export, a receiver's `Retry-After` no longer outlasts the limit on retries, and a malformed header variable no longer puts credentials in the log.

## [0.1.1] - 2026-12-29

A site hears of a newer version, and two libraries are newer. See the [release notes](docs/release-notes-0.1.1.md).

## [0.1.0] - 2026-12-28

The first community release. See the [release notes](docs/release-notes-0.1.0.md).
