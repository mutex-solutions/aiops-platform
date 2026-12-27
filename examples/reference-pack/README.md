# Example connector for VictoriaLogs

`example/connector-victorialogs` is the reference pack of the project: a connector pack with no code for a logs
store that is not in the default stack. It shows what a contributor writes for another system, and CI runs it on
every commit (`make infra-suites`), so that the way it takes stays open. `make connector` is the same run by hand.
It is not maintained as a product, and the owner `example` publishes nothing: to use it, copy it under a publisher
id of your own.

We are not affiliated with VictoriaMetrics, Inc., whose store and MCP server this pack reads.

| | |
|---|---|
| Reads | VictoriaLogs through its MCP server, `mcp-victorialogs`, over Streamable HTTP |
| Recorded against | VictoriaLogs v1.53.0 and mcp-victorialogs v1.11.0, both under the Apache License 2.0 |
| Permissions | The server needs to read the store and nothing else. Its bearer token, `MCP_AUTH_TOKEN`, is the secret `logs-token` |
| Alerts | None of its own. `vmalert` sends to an alert router, which the default pack reads |

## The parts

- `bundle.yaml` has one row of `aiops/tool-mcp`. It allows seven of the thirteen tools of the server, those that
  read log lines, and holds the digest of the whole list: a server with another list fails the row.
- `content/runbooks/host.md` says in LogsQL what to ask first for an alert on a host.
- `fixtures/victorialogs-1.53.0/` is the recording: the two payloads of an alert router, the tool list, one answer or
  more for each allowed tool, and the turns of a model, which `aiopsctl` wrote out of `scenario.yaml`: no output of a
  model is in them. The texts of the tool list are those of the server; `LICENSE` beside them is its licence.
- `testenv/` has the store and the server that it was recorded against, and the lines that the store held. They
  were written for it and come from no system.

## Check it

```sh
aiopsctl plugin check ./
```

It needs a release `aiopsctl` and no toolchain or container runtime. Step 8 is the connector scenario: the server
of the release boots the profile `aiops-only` with this pack and replays the recording.

## Use it

```sh
aiopsctl plugin pack --out artifact
aiopsctl plugin sign --key author.key --out artifact
aiopsctl plugin push registry.example.com/connector-victorialogs --out artifact
```

On the site, whose operator trusts the author:

```sh
aiopsctl trust add author.pub --ids 'example/*'
aiopsctl plugin install oci://registry.example.com/connector-victorialogs@sha256:... --profile aiops-only
aiopsctl plugin enable connector-victorialogs:logs --profile aiops-only
```

The address is in the profile layer, `profiles/aiops-only/aiops.patch.yml`. A patch replaces the whole config, so it
restates the one of `bundle.yaml`:

```yaml
- id: connector-victorialogs:logs
  enabled: true
  config:
    endpoint: "https://logs-mcp.example.internal/mcp"
    auth: {secret: logs-token}
    signal: logs
    dialect: LogsQL
    scopeNote: "Logs in VictoriaLogs, read through its MCP server"
    pillars: [incident]
    allow: [query, hits, field_names, field_values, stream_field_names, stream_field_values, streams]
    toolListDigest: "sha256:38f303221621f873465f44b416e95852df22643e710d1abb0e7761fe72b735f3"
    effects: read
    runbook: runbooks/host.md
# the logs are read here, and not in a store that speaks LogQL
- {id: logs-query-http, enabled: false}
- {id: tool-logs-query, enabled: false}
```

The token is a secret of the pack, which an admin of the tenant sets. The route is on the internal listener, and
"More people" of docs/install/self-host-full.md says where the certificate and the address come from:

```sh
curl --cacert <certificate> -X PUT --data-binary @token -H "Authorization: Bearer $TOKEN" \
  "https://localhost:8081/v1/admin/secrets/example%2Fconnector-victorialogs/logs-token"
```

## Record it again

```sh
docker compose -f testenv/compose.yml up --detach
curl --data-binary @testenv/seed.jsonl \
  'http://localhost:9428/insert/jsonline?_stream_fields=host_id,source&_time_field=_time&_msg_field=_msg'
AIOPS_SNAPSHOT=record AIOPS_RECORD_ENDPOINT=http://localhost:8081/mcp aiopsctl plugin check ./ --write
```

It asks each call of `scenario.yaml` again and prints the digest for `bundle.yaml`. The two payloads are what an alert
router v0.33.1 posted for one alert on `db-1` and then for its end.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
