# ADR-053: The read routes of the gateway, a closed list; and the read tools

- Status: **the routes (part 1) are accepted 2026-12-23 under the owner's delegation of
  2026-12-05**, written from the source of what calls them; the exit of S7 records the calls
  themselves and confirms the list or amends it. **Part 2, the read tools, is accepted
  2026-12-23 under the same delegation**, at the start of S8a. Its numbers are initial values,
  set again from the first readings of leg E (ADR-027).
- Scope: which paths the group Query of the gateway routes (`04` section 4.1), and, in part 2,
  the operations and bounds of the read tools, the Kubernetes kinds and whether ConfigMap
  values are returned.
- Blocks: `gateway-renderer` and the data sources of the dashboards (S7); the read tools (S8a).
- Related: ADR-028 (endpoint and credential of the query rows), ADR-068 (the rest of the
  render).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`.

## Context

`04` section 4.1 has the group Query as a closed list, "written at S7 start from the operations
of the read tools and from the calls of the provisioned dashboard data sources for all four
signals". A path outside it is not routed. The renderer was built on a candidate list that
nobody had compared with a caller.

The callers were read on 2026-12-23, at the tag `v13.3.1` of the dashboard server that
`deploy/compose/dev.yaml` pins, and in the four data source plugins. The server bundles them
from its catalogue at build time (`scripts/catalog-plugins-defaults`), with no version pinned
there, so the versions read are the last ones published before the release of 2026-11-10:
`prometheus` 13.2.5, `loki` 13.2.5, `tempo` 13.4.2 and `grafana-pyroscope-datasource` 13.0.10.
That each path exists was read in the sources of the pinned stores. Nothing was run.

## Part 1. The routes

1. **A path is in the list when something of ours calls it**: an operation of a read tool that
   a phase of the roadmap ships (harness section 5.1), or a call that a provisioned data source
   makes with our provisioning. A path that only might be called stays out, since adding one is
   a line here, and each one that is there is reach for whoever holds a read token.

2. **The list.** `*` is one path segment. Every other path of the four stores answers 404 at
   the gateway.

   | Path | Method | Called by |
   |---|---|---|
   | `/prometheus/api/v1/query` | GET, POST | The data source and its health check; `tool-metrics-query` |
   | `/prometheus/api/v1/query_range` | GET, POST | The data source; `tool-metrics-query` |
   | `/prometheus/api/v1/query_exemplars` | GET, POST | The data source, at each start and for exemplars |
   | `/prometheus/api/v1/labels` | GET, POST | The data source; `tool-metrics-query` |
   | `/prometheus/api/v1/label/*/values` | GET, POST | The data source; `tool-metrics-query` |
   | `/prometheus/api/v1/series` | GET, POST | The data source; `tool-metrics-query` |
   | `/prometheus/api/v1/metadata` | GET, POST | The data source |
   | `/prometheus/api/v1/status/buildinfo` | GET, POST | The data source, to learn what it speaks to |
   | `/loki/api/v1/query` | GET, POST | The data source and its health check |
   | `/loki/api/v1/query_range` | GET, POST | The data source; `tool-logs-query` |
   | `/loki/api/v1/labels` | GET, POST | The data source; `tool-logs-query` |
   | `/loki/api/v1/label/*/values` | GET, POST | The data source; `tool-logs-query` |
   | `/loki/api/v1/series` | GET, POST | The data source |
   | `/loki/api/v1/index/stats` | GET, POST | The data source, for the size of a query before it runs |
   | `/loki/api/v1/detected_fields` | GET, POST | The data source, for the fields of a line |
   | `/loki/api/v1/detected_field/*/values` | GET, POST | The data source, for the values of one |
   | `/loki/api/v1/patterns` | GET, POST | `tool-logs-query` (`05` section 5.5) |
   | `/api/search` | GET | The data source; `tool-traces-query` |
   | `/api/v2/search/tags` | GET | The data source; `tool-traces-query` |
   | `/api/v2/search/tag/*/values` | GET | The data source; `tool-traces-query` |
   | `/api/v2/traces/*` | GET | The data source; `tool-traces-query` |
   | `/api/traces/*` | GET | The data source, where the path above answers 404 |
   | `/api/metrics/query_range` | GET | The data source |
   | `/api/metrics/query` | GET | The data source, for an instant query |
   | `/api/echo` | GET | The health check of the data source |
   | `/querier.v1.QuerierService/ProfileTypes` | POST | The data source and its health check |
   | `/querier.v1.QuerierService/LabelNames` | POST | The data source |
   | `/querier.v1.QuerierService/LabelValues` | POST | The data source |
   | `/querier.v1.QuerierService/SelectSeries` | POST | The data source |
   | `/querier.v1.QuerierService/SelectMergeStacktraces` | POST | The data source, and `tool-profiles-query` from S9a |
   | `/querier.v1.QuerierService/SelectHeatmap` | POST | The data source |

   A test of the renderer reads this table and fails when it and the rendered routes differ, so
   a path is added here first.

3. **What changed against the candidate list** (decided under the owner's delegation of
   2026-12-05).

   | Path | Now | Why |
   |---|---|---|
   | `/loki/api/v1/detected_fields`, `/loki/api/v1/detected_field/*/values` | in | The logs data source calls both, and shows no field without them |
   | `/api/metrics/query` | in | An instant query of the traces data source |
   | `/querier.v1.QuerierService/SelectHeatmap` | in | The heatmap of the profiles data source |
   | `/loki/api/v1/index/volume`, `/loki/api/v1/index/volume_range` | out | No data source and no tool calls them. The drill-down apps do, and our provisioning installs none (`GF_PLUGINS_PREINSTALL_DISABLED`) |
   | `/querier.v1.QuerierService/Series`, `SelectMergeProfile` and `Diff` | out | No data source calls them. `tool-profiles-query` compares two windows (harness section 5.1), so S9a adds what it calls |

   The alternative was to keep the five that nobody calls, for an operator who installs an app.
   That operator needs a route table of his own, which this edition does not offer; the apps
   wait for a decision that also covers their licence and their writes.

4. **Calls of the server that the provisioning turns off** (decided under the owner's
   delegation of 2026-12-05), so that the list need not hold them:

   - `/prometheus/api/v1/rules`, which the metrics data source asks at each start for the
     queries behind recorded series: `disableRecordingRules: true`;
   - the rules and alerts of a data source on the alerting pages (`/api/v1/rules`,
     `/config/v1/rules` and others): `manageAlerts: false` on the metrics and the logs source.
     The rule files of S8b are content of `aiops-stack` (`00` section 2.1 row 17) and are not
     edited on a page of the dashboard server;
   - the search endpoint of the metrics source and the streaming of the traces source, over
     gRPC: both are off unless a data source switches them on, and ours does not.

   The alternative is to route them. `/prometheus/api/v1/rules` is a read, and S8b may add it
   with the dashboards that need it.

5. **The live tail of logs is not routed** (decided under the owner's delegation of
   2026-12-05). `/loki/api/v1/tail` is a WebSocket, which outlives the five minutes that a
   route waits for an answer and is cut by every render, and no dashboard and no tool of ours
   uses it. The button for it in the explore view answers with an error. The alternative, an
   upgrade route with its own limits, waits for somebody who asks.

6. **Limits of the list, stated.** A trace tag whose name holds a slash has no values here,
   since `*` is one segment and the gateway refuses an escaped slash (`04` section 4).
   `/loki/api/v1/series` and the label reads take POST too, which costs nothing: a route is a
   read by its path and scope, and the stores answer nothing else on these paths. `DELETE` of
   `/prometheus/api/v1/series`, which the metrics store serves, is not routed.

7. **What confirms it.** The exit of S7 opens each provisioned dashboard, the explore view of
   each data source and its health check, and compares the access log of the gateway with the
   list: no 404 for a call of a page of ours, and no listed path of a data source that nothing
   called. The versions of the four plugins are read from the image in that run and written
   here. A new pin of the dashboard server repeats it.

   **As built, 2026-12-24** (decided under the owner's delegation of 2026-12-05). `TestS7Exit` in the
   CI job `s7-exit` does this and has not run yet. The access log of the gateway has no path (ADR-068
   decision 17), so the test puts a recorder between the dashboard server and the gateway, on the
   address of the gateway and with its certificate. A path in the access log was the alternative, and
   would put queries into it. A call outside the list fails the case, and so do one that is answered with 400 or more and a page that
   makes no query of its data source. A listed path that no page
   called is logged and fails nothing, since a page makes some calls only when a person opens a
   field or a heatmap: the list is confirmed or amended here from that log.

8. **Later calls.** From P2 `rightsizing-runner` adds its own, as `00` section 9 has it. A
   reader that is not ours (an external harness in native mode, `04` section 4 `xh`) gets this
   list and no more.

## Part 2. The read tools

What stood already, from `05` section 5.5 and harness section 5.2: a telemetry tool refuses a
call without a time range and a limit, no tool returns a `Secret`, and no tool parses a store's
query. Each point below that was a choice is decided under the owner's delegation of 2026-12-05.

9. **The operations and their bounds.** Each tool has one parameter `operation` from its closed
   list, and refuses what is past a bound with the bound in the text, so the model can ask again.

   | Tool | Operation | Needs | Bounds |
   |---|---|---|---|
   | `tool-metrics-query` | `instant` | `query`, `at`, `limit` | 50 series |
   | | `range` | `query`, `from`, `to`, `limit`; `step` | 30 days; a step of at least 15 s and of at least a 240th of the range, the default; 20 series |
   | | `labels`, `values`, `series` | `from`, `to`, `limit`; for `values` a `label`; for `series` a `match` | 30 days; 200 entries |
   | `tool-logs-query` | `lines` | `query`, `from`, `to`, `limit`; `oldestFirst` | 7 days; 500 lines, 2 KiB a line |
   | | `labels`, `values` | `from`, `to`, `limit`; for `values` a `label`; `selector` | 7 days; 200 entries |
   | | `patterns` | `selector`, `from`, `to`, `limit` | 3 hours, which is what the store keeps; 50 patterns |
   | `tool-traces-query` | `search` | `query`, `from`, `to`, `limit` | 24 hours; 50 traces |
   | | `trace` | `id`, `from`, `to` | 500 spans, the slowest and the failed ones first, as a tree with the parents that they need |
   | | `tags`, `values` | `from`, `to`, `limit`; for `values` a `tag` | 24 hours; 200 entries |
   | `tool-kubernetes-read` | `get`, `list` | `kind`; for `get` a `name`; `namespace` and `selector` | 100 objects, 64 KiB an object |
   | | `events` | `since`, `limit`; `namespace`, `name` | 24 hours; 200 events, the newest first |
   | | `logs` | `namespace`, `pod`, `since`, `limit`; `container`, `previous` | 24 hours; 500 lines |
   | | `rollout` | `kind`, `namespace`, `name` | One object with its replica sets or revisions |

   A read of the state of an object has no time range, since it has one state. So the sentence
   "refuses a call without a time range and a limit" is a rule of tools that read a store of
   things that happened, `events` and `logs` of the cluster among them, and **every tool has a
   bound on size**. A read tool for something else, such as a repository or a tracker, follows
   the second half (delivery bundle, row 30).

10. **What each call may cost.** The client of a tool reads at most 8 MiB of an answer (`maxBytes`
    of the query rows) and gives up after 30 seconds. A result that the model sees is at most
    32 KiB; the whole one is kept as an artifact of the run, and the cut one says so. At most four
    calls of one run and eight of one tenant are under way, each a lease of `limiter`; a call that
    finds none waits five seconds and is then refused with a text that says to ask for less at
    once.

11. **The form of a result** is text in lines, and no JSON of the store: for metrics the labels of a
    series and then its values with their times, for logs the labels once and then the lines. It
    begins with what was asked and ends with what is missing: that it was cut and where, that the
    store had more, and each warning of the store in its words. Beside the text it has a reference
    `{tool, operation, query, from, to, link}`, which is what an RCA cites (ADR-030 decision 11).
    The link is made from the row config `linkTemplate`, which a site sets when it has a page for
    it; with none it is empty. An empty result says that nothing matched, which is no error.

12. **The kinds that `tool-kubernetes-read` reads** are a closed list in its code: `Pod`, `Node`,
    `Namespace`, `Service`, `EndpointSlice`, `Event`, `ConfigMap`, `PersistentVolumeClaim`,
    `PersistentVolume`, `StorageClass`, `ResourceQuota`, `LimitRange`, `Deployment`, `ReplicaSet`,
    `StatefulSet`, `DaemonSet`, `Job`, `CronJob`, `HorizontalPodAutoscaler`,
    `PodDisruptionBudget`, `Ingress` and `NetworkPolicy`. An addition is a line here and a line in
    the role of the chart.

    | Option | Result |
    |---|---|
    | (a) A closed list | What the credential may read is known, and the role in the chart is the same list |
    | (b) Any kind but `Secret` | A custom resource may hold a credential as text, and nobody knows which |
    | (c) A list in the row config | The list of a site and the role of the chart part ways |

    Taken: (a). Objects of a GitOps controller are not in it: what they changed is in the ledger.
    `Secret` is not in it in any form, its names included, and neither are the objects of access
    control and `ServiceAccount`.

13. **The values of a `ConfigMap` are not returned.** The tool gives its metadata and, for each key,
    the name, the size and the first 12 digits of the SHA-256 of the value.

    | Option | Helps | Costs |
    |---|---|---|
    | (a) Names, sizes and hashes | "Did it change, and is it the same on both sides" | A model cannot read a wrong setting |
    | (b) The values, scrubbed | It can | Connection strings and passwords in config maps are common, and the scrub finds the forms that it knows |
    | (c) The values of the objects that carry a label | Both | A label contract for one tool, which nobody has asked for |

    Taken: (a). (c) is what a request would open. For the same reason the tool withholds the
    literal values of `env` and gives their names, and leaves out `managedFields` and the
    annotation that `kubectl apply` writes, which is a second copy of the object with all of it.

14. **Credentials.** The three telemetry tools read as ADR-028 has it: `tool-metrics-query` and
    `tool-logs-query` through the query rows, and `tool-traces-query` with a client of its own and
    the same config and rules, its decision 5 included. `tool-kubernetes-read` has the Kubernetes
    read credential of `00` section 5.4: the ServiceAccount of its pod where `kubeconfig` names no
    secret, else the secret of that name, of the tenant of the call and read for each call. With
    no secret named it serves the tenant `default` alone, for the reason of ADR-028 decision 5: the
    cluster of the pod is that of the site. The role in the chart is `get` and `list` on decision
    12 and `get` on `pods/log`, and no `watch`.

15. **The methods of the two dialect keys** are those of ADR-028 decision 8. Each operation of this
    part is one call of one method, but for `rollout`.

16. **Which tools a remote harness gets** is no matter of this record: the offered set is the same,
    and the callback is that of ADR-041.

## Consequences

- The table of the renderer and the table of its suite change by nine lines, and the data
  sources of the `dev` compose gain the two switches of decision 4.
- The service token of a dashboard reaches the reads of one tenant and nothing that writes,
  deletes or administers.
- A new version of a data source plugin can call a path that is not here. The page then shows
  an error and the access log a 404 with the group `none`, which is how the exit finds it.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
