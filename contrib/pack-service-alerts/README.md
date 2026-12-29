# Service alert intake pack

`contrib/pack-service-alerts` is a connector pack with no code for an application that can post
its alerts as generic JSON. It holds one disabled row of `aiops/signal-ingest-generic-json`
with a label map from the application's `app` label to the canonical `service` label, plus a
firing and a resolved fixture.

## What it holds

- `bundle.yaml` inserts the row `alerts`, disabled, with
  `labelMap: [{to: service, from: [app]}]`. The row accepts the generic JSON shape documented on
  `aiops/signal-ingest-generic-json`: one signal or a `signals` list.
- A signal carries `id`, `state` (`firing` or `resolved`), `startsAt`, `endsAt`, `labels`,
  `annotations` and optional `url`. The resolved signal uses the same `id` and `startsAt`.
- `fixtures/shop-1.0/` records a firing and a resolved message of the invented application
  `shop`. Its labels put the alert on `service:prod/shop/checkout` through the label map.
- The row keeps the generic parser's default busy answer, `429`; set `busy: 503` in the profile
  layer only for a sender that retries a 5xx alone. `noResolve` stays false so resolves clear.

The name `shop` is invented, and `registry.example.com` stands for the registry of the release.

## What it needs

A PostgreSQL database for the connector scenario, and an `aiopsctl` that carries the suites of
the release. The profile `aiops-only` has every row that the pack needs. The sender needs an
ingest token and the public address of the site: it posts to
`/v1/ingest/pack-service-alerts:alerts` with the token as bearer.

## Install and enable

A release publishes the pack as a signed artifact, and its file `packs.json` holds the address. On
a site that trusts the key of the release:

```sh
aiopsctl plugin install oci://registry.example.com/contrib/pack-service-alerts@sha256:<digest> --profile aiops-only
aiopsctl plugin enable pack-service-alerts:alerts --profile aiops-only
aiopsctl ingest-token create --name shop-alerts
```

In the profile layer a site may restate the row config, since a patch replaces the whole config:

```yaml
- {id: pack-service-alerts:alerts, config: {labelMap: [{to: service, from: [app]}]}}
```

## Try it

From this directory, with a release `aiopsctl`:

```sh
aiopsctl plugin check ./
```

The check runs the `signals` suite on the alert row from the fixtures and replays the scenario:
the firing message opens one incident on `service:prod/shop/checkout`, and the resolved message
clears it. To try a sender by hand, post the contents of `alert-firing.json` to the route above
and then `alert-resolved.json`.
