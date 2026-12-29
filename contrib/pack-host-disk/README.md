# Host disk pressure pack

`contrib/pack-host-disk` is a connector pack with no code for a host filesystem that fills. It
holds two original Prometheus alert rules, a runbook for the investigation, and one disabled row
of `aiops/signal-ingest-generic-json` for a sender that posts disk alerts in its generic JSON
shape.

## What it holds

- `content/rules/disk.yaml` has `HostDiskLevelLow` (`host-disk-level-low`) and
  `HostDiskFillingFast` (`host-disk-filling-fast`), on the filesystem series of node_exporter. Both carry
  `rule_pack: host-disk`, the type `saturated`, severity `warning`, and name one host by
  `host_id`, which is the scrape label `instance` without its port.
- `content/runbooks/host.md` matches `rule_pack: host-disk`. It tells an investigation to
  confirm the level or trend with `tool-metrics-query`, look for changes with
  `tool-change-lookup`, use `tool-logs-query` where it is bound, and find other runbooks with
  `tool-runbook-fetch`.
- `fixtures/host-disk-0.1/` records a firing payload with both rules on `shop-db-1` and the
  resolved payload that clears the one incident.
- `bundle.yaml` inserts the row `alerts`, disabled, with a label map from `host` to `host_id`.

An alert of the two rules comes through the alert router of the site, to the row
`signal-ingest-alert-webhook`, and has its `host_id` already. The row `alerts` is for another
sender of disk alerts, such as a script or a backup tool.

The name `shop` is invented, and `registry.example.com` stands for the registry of the release.

## What it needs

A PostgreSQL database for the connector scenario, and an `aiopsctl` that carries the suites of
the release. The profile `aiops-only` has the tools that the runbook names. A site points the rows
`metrics-query-http` and `logs-query-http` at its stores, as the comments of the bundle
`aiops-datasources` describe.

## Install and enable

A release publishes the pack as a signed artifact, and its file `packs.json` holds the address. On
a site that trusts the key of the release:

```sh
aiopsctl plugin install oci://registry.example.com/contrib/pack-host-disk@sha256:<digest> --profile aiops-only
aiopsctl plugin enable pack-host-disk:alerts --profile aiops-only
```

The sender needs an ingest token, and posts to `/v1/ingest/pack-host-disk:alerts` with the token as
bearer:

```sh
aiopsctl ingest-token create --name disk-sender
```

The rules are not loaded by the install: copy `content/rules/disk.yaml` into the ruler of the site.

## Try it

From this directory, with a release `aiopsctl`:

```sh
aiopsctl plugin check ./
```

The check lints the rules, runs the `signals` suite on the alert row from the fixtures, and
replays the scenario: the firing payload opens one incident on `host:ext/shop-db-1`, the first
message lists the matched runbook, and the resolved payload clears the incident. The expressions of
the rules are tested in the repository, by `make rule-lint`.
