# ADR-053: The read routes of the gateway, a closed list; and the read tools

- Status: **the routes (part 1) are accepted 2026-12-23 under the owner's delegation of
  2026-12-05**, written from the source of what calls them; the exit of S7 records the calls
  themselves and confirms the list or amends it. **Part 2, the read tools, is accepted
  2026-12-23 under the same delegation**, at the start of S8a. Its numbers are initial values,
  set again from the first readings of leg E (ADR-027). **Part 3, the definition `tools` and its
  dispatcher, part 4, the three telemetry tools as built, and part 5, `content` and the kernel-data
  tools, are accepted 2026-12-24 under the same delegation**, when they were built.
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
   CI job `s7-exit` does this. It has not passed in CI yet, and did on 2026-12-26 on a virtual machine of the maintainers, where
   the plugins of the image are at 13.2.5 for metrics and for logs, 13.4.2 for traces, 13.0.10 for profiles and 13.0.7 for the database
   of the kernel. The access log of the gateway has no path (ADR-068
   decision 17), so the test puts a recorder between the dashboard server and the gateway, on the
   address of the gateway and with its certificate. A path in the access log was the alternative, and
   would put queries into it. Each recorded gateway call must match a method and path of the list.
   The dashboard server reads the database of the kernel directly, so the proxy in front of the
   server records those queries apart, as `POST kernel:/api/ds/query 200` for example, outside the
   list. A status of 400 or more fails the case on either path. An unused path listed for a data
   source is only logged: some calls wait for a person to open a field or a heatmap.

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
   | | `node` (2026-12-29) | `name`, `since`, `limit`; `until` | 24 hours; the last 100 starts and ends, the oldest first |

   A read of the state of an object has no time range, since it has one state. So the sentence
   "refuses a call without a time range and a limit" is a rule of tools that read a store of
   things that happened, `events` and `logs` of the cluster among them, and **every tool has a
   bound on size**. A read tool for something else, such as a repository or a tracker, follows
   the second half (delivery bundle, row 30).

   Added 2026-12-29: **`node`, what started, ended or restarted on one node** (issue 56). Decided under the owner's
   delegation of 2026-12-05. An investigation of a container that was killed for memory read 25 results and did not find the
   trigger: two other pods had started on the same node 6 and 21 seconds before the two kills, and the program that was killed
   attaches to every new process of its node. Nothing about the killed pod shows that, and `list` and `events` have no node.

   | Option | |
   |---|---|
   | (a) An operation that reads the pods of the node and the events of its kubelet, and orders by time | One call. The state of a pod has the last two runs of each container for as long as the pod is there, and the events have the pods that are gone, for an hour by default |
   | (b) A field `node` of `list` and of `events` | Two calls and a join by the model, and the table of the API server says when a pod was made and not when a container started or ended |
   | (c) A query of a metrics store | A site with no such store, or whose store does not keep the start of a container, has none |

   Taken: (a). It reads no kind that is not on the list of decision 12, so the role of the chart stays as it is. Of a container it
   shows the name, the times, the reason and the exit code. The message of an end is left out, since it may be the last lines of a
   log. A `Started` of a pod that is still there is not said twice. Where the credential does not read the events, the answer has the pods and
   says so. When the window has more than the limit, the end of it is kept, which is where the kill is. The limit
   is 100 and not the 200 of `events`: an answer above 32 KiB loses its end (decision 10), and 200 lines with long names are above it.
   The model reads when to ask it in the description of the tool, and the operating rules of the pillars say to look at the node; they name no tool, as before.
   Cap: `tool-kubernetes-read` with its internal package 1,450 lines.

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

    Added 2026-12-26, after the review: a credential that the text of a warning or of a refusal
    repeats, as its token or password, is `[credential]` there, as ADR-028 decision 3 has it for
    the query rows. Decided under the owner's delegation of 2026-12-05.

    Added 2026-12-26, after the review: the lines of a pod log and the messages of events hold no
    control that the answer could enact. Each line is escaped as the telemetry logs tool escapes
    one, a line of a log is cut at 2 KiB, and the message of an event is folded to one line before
    it is escaped. Decided under the owner's delegation of 2026-12-05.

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

    Building the tool on 2026-12-24 left four points open, each decided under the owner's delegation
    of 2026-12-05.

    - **`get` and `list` take every kind but `Event`.** Events are things that happened, so they are
      read by `events` alone, with a time range and a limit (decision 9). A `list` of them would have
      neither.
    - **`rollout` reads `ControllerRevision` too, and nothing else does.** A `Deployment` keeps its
      revisions as `ReplicaSet` objects, a `StatefulSet` and a `DaemonSet` as those. It shows of one
      the number, the name, the time, the cause that a person gave (`kubernetes.io/change-cause`, by the
      rule of decision 13) and the images with their resources; the rest is a copy of a pod template. The alternative, the hash labels of the pods that run, names no revision that has
      ended, which is the one that a person wants to compare with. The role of the chart gains
      `controllerrevisions` of the group `apps`. Where a credential lacks it, the answer has the
      object and says that the revisions are missing.
    - **`list` is the table that the API server prints for people**, one line for an object: a hundred
      whole objects would leave a model the first five, and a `limit` can ask for less. `get` has the
      object, its metadata and its status first.
    - **An object names what it refers to**, so a pod shows the name of the secret that it mounts. The
      list is of what is read, and an event says that name too.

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
    Other tools keep such copies under names of their own, and a probe can send a password as a
    header. So the values of `httpHeaders` are withheld as those of `env` are, and an annotation is
    shown only where it is short and plain: at most 128 bytes on one line, with no quote, bracket,
    equals sign or colon before a blank, and no run of 40 characters of base64. Any other is shown as its
    size and hash. The same holds for the cause of a change, which `kubectl --record` fills with a
    whole command line and the `env` that it sets.

    Until the review of 2026-12-24 an annotation was withheld that was longer than 512 bytes or held
    `"apiVersion"`, and a small object that was packed or written as YAML passed. A list of the forms of
    a copy ends with the next tool. A closed list of names that are shown would hold as well, and would
    withhold the notes that a site writes for itself, such as an owner.

    Added 2026-12-25, after the review of the release: **the values of `command` and `args` are withheld** too, of a container, an exec probe
    and a hook. A password stands there as often as in an `env` (`--requirepass`, `-a`), and the scrub of the dispatcher does not know one
    by its place. Shown are the program, the names of the options, and `--name=[withheld]`; any other word is `[withheld]`, among
    them a subcommand and a short option with its value behind it, which nobody can tell from a password. (a) As stated; (b) as they
    are, with a sentence that says so, which relies on the reader; (c) the size and hash of each value, by which a short password is found by trying.
    Taken: (a), decided under the owner's delegation of 2026-12-05.

14. **Credentials.** The three telemetry tools read as ADR-028 has it: `tool-metrics-query` and
    `tool-logs-query` through the query rows, and `tool-traces-query` with a client of its own and
    the same config and rules, its decision 5 included. `tool-kubernetes-read` has the Kubernetes
    read credential of `00` section 5.4: the ServiceAccount of its pod where `kubeconfig` names no
    secret, else the secret of that name, of the tenant of the call and read for each call. With
    no secret named it serves the tenant `default` alone, for the reason of ADR-028 decision 5: the
    cluster of the pod is that of the site. The role in the chart is `get` and `list` on decision
    12 and `get` on `pods/log`, and no `watch`.

    A kubeconfig is a text that a customer wrote, and it can ask for more than a credential. One is
    refused that has the kernel start a program (`exec`, `auth-provider`), names a file, a proxy or a
    server without TLS, or skips the check of the certificate of the server. The tool dials through
    `dialer`, follows no redirect, and is offered to a tenant only where that tenant has a cluster by
    the rule above, which is its prerequisite (decision 21).

15. **The methods of the two dialect keys** are those of ADR-028 decision 8. Each operation of this
    part is one call of one method, but for `rollout` and `node`.

16. **Which tools a remote harness gets** is no matter of this record: the offered set is the same,
    and the callback is that of ADR-041.

## Part 3. The definition `tools` and its dispatcher

`07` section 4.3 has the definition as a sketch, and section 8.2 what its dispatcher owes. Building
them left the points below open. Each is decided under the owner's delegation of 2026-12-05.

17. **A call is made for a run, and the run says who asks.** `Specs` and `Invoke` take
    `Run{ID, Pillar, Kind, Actor, Tools}`. `agent-runs` fills it and gives a harness a view that holds
    it, so no harness names a run or an actor. `Tools` is the tool set of the pillar group; the tools
    whose rows name the pillar join it. Both methods apply the whole filter, so a tool that a run lost
    is refused at its next call and not only at the start.

    A run that no person asked for has the actor `PlatformActor`, which is the subject of nobody, and
    a run with no actor is refused.

    | Option for such a run | |
    |---|---|
    | (a) It reads what a viewer of the tenant may | Its answer is shown to viewers, so it holds nothing that they could not read |
    | (b) It passes every permission | A tool for a narrower circle would reach every reader of an incident |
    | (c) A subject of its own with a binding | A binding for each tenant that somebody has to make before the first incident |

    Taken: (a).

18. **A spec has a permission.** "A tool is offered only where the actor holds its permission" (`07`
    section 4.3) names no place for it. `ToolSpec.Permission` is one of the roles of a tenant, and
    `incidents.view` where a tool says none; a permission that no role gives is refused at `Register`,
    since it would hide the tool from everybody.

19. **Refused is told from failed by a status**, `ok`, `refused`, `unavailable`, `timeout` or
    `failed`; the last three are what `loop-tool-failures` counts (ADR-052 decision 11). `refused` is
    every call that was not served as it was asked: outside the offered set, with arguments that do not
    fit, denied by the gate, past the limit on calls at once, or past a bound of the tool. The error of
    `Invoke` is for a call that has no answer, since its context ended or a policy could not be asked.
    The alternative, typed errors, does not cross a wire and leaves the text for the model to each
    caller. The breaker of a row counts failures alone, so a model that asks badly closes no tool.

20. **What each operation needs is said in three places.** `ToolSpec.Operations` lists the fields that
    an operation needs beside those that the schema requires of all. The dispatcher writes them into
    the description that the model gets, and a call that lacks one is refused with the whole list.
    In the spike of S8a 107 of 1,155 well-formed calls lacked such a field.

    | Option | |
    |---|---|
    | (a) As above | One tool for a signal, as decision 9 has it |
    | (b) A tool for each operation | A schema can then require everything, and the four tools become eighteen, each sent with every request |
    | (c) The refusal alone | Costs a call for each such mistake |

    Taken: (a). The check of the arguments is `ToolSpec.CheckArgs`, with the keywords of ADR-052
    decision 2; the loop calls it before a call is a step, and the dispatcher again. A field that
    differs from a parameter by its capitals alone is refused under any schema, since a tool in Go
    would read it as that parameter, past its bounds.

21. **Prerequisites are the tool's to judge.** `Prerequisites` are lines for a person. A tool that has
    some is asked with `Describe` for the tenant of the run, and answers `ErrPrerequisite` where one is
    missing: then it is not offered there. The alternative, a name that the dispatcher looks up, would
    have the dispatcher know what an on-call provider is.

22. **The scrub comes before the cut.** The text of `07` section 4.3 has the cap first. A cut can go
    through an address or a token, and the scrub does not know a half of one; and the whole text is
    kept as an artifact, which is scrubbed as well. So the dispatcher scrubs the whole answer, its
    notes and its reference, and then cuts. The end of a cut answer says how much is shown, and an
    answer in which a value was replaced says that (ADR-012 decision 5). Notes of the tool, such as
    "the store had more", stand behind the cut.

    The whole text leaves the registry in `InvokeResult.Whole`, for `agent-runs`, which stores it and
    takes it out before a harness sees the result. An answer of more than 8 MiB is a failure of the
    tool: its client was to stop there.

23. **`tools/post-execute` gives the cap.** Its listeners learn which call it was and how long the
    answer is, and what they return is the number of bytes that the model may see; the row config has
    the highest one, a listener can lower it to 1 KiB, and none can raise it.

    | Option | |
    |---|---|
    | (a) The waterfall over the text | A listener reads text that nothing has scrubbed, and one that does not call `next` drops the cap |
    | (b) The waterfall over the cap | Neither. What the model sees of one result in the first-party loop is changed on `loop/tool-result`, behind the scrub |

    Taken: (b). `tools/pre-execute` has the verdicts `allow` and `deny`, one second for its
    listeners, and no argument in its payload, for the same reason. The dispatcher refuses a tool that
    writes before it asks the gate, so no listener can let one through.

24. **The leases of decision 10** are `tools/run/<id>` and `tools/tenant` of `limiter`, taken in this
    order after the gate and given back however the call ends. They hold over every replica.

25. **A record for each call, a refused one included**, with the action `tool.invoked`: the actor, the
    tool, the run, the pillar, the kind, the operation, the status and a digest of the arguments. An
    actor that is the platform is empty. A name that a model made up is in it as it is where it has the
    form of a tool's name, and else as a digest. When the record cannot be written nobody gets the
    answer. A call whose caller left has the status `cancelled`, and one whose answer could not be
    scrubbed `withheld`.
    Note of 2026-12-26, decided under the owner's delegation of 2026-12-05: every call that passed
    the entry of the dispatcher has a record, a refusal whose scrub failed included; a call that
    ends before its tool is called because the table of tools, the authorisation or the gate
    cannot be asked has the status `unasked`.

26. **The wire form is written and not yet generated.** `tools` is a contribution registry and a
    callback at once, and ADR-048 decision 16 asks for the form of that double mark before the
    definition gets it. Until then `definition.yaml` says `no`, and the proto is in `testdata`, where a
    test holds it to every field of the Go types: a service `Tool` for the contribution and a service
    `ToolSet` for the callback, whose run handle is that of the session message (ADR-041 decision 13).
    The generator takes one service for a definition today, so the form of the mark also says which
    of the two it writes for which side.

    Note of 2026-12-24: done. The mark is `both` (ADR-048, the note of 2026-12-24), `tools.proto` is
    beside `definition.yaml` and the adapter in `sdk/remote/def/tools/v0`. The spec and the options of a
    remote tool cross once, in the spec of its `Register`, held to 256 KiB and to the checks of any
    tool. `Describe` is a call of its own for a tool with prerequisites alone: in a plugin process its
    context has an empty handle, which says that a tenant is asked for, and the tool learns what the
    tenant has by its callbacks. `ErrUnavailable` crosses by its name, so a store that is away is told
    from a tool that failed. The whole text of a result that is cut goes to no harness.

27. **Caps of the packages**, each provisional: the definition 850 lines, its fake 600 and its suite
    1,200; the row `tools` with its dispatcher 650; `tool-kubernetes-read` 1,200.

## Part 4. The three telemetry tools, as built

Decisions 9 to 11 and 14 left the points below open. Each is decided under the owner's delegation of
2026-12-05.

28. **What the three have in common is a library of the SDK, `sdk/readtool`**: the check of the range
    and the limit, whose fault an error of a store is, the form of an answer and its link.

    | Option | |
    |---|---|
    | (a) A package beside `sdk/guard` | One place for the rules. The other tools of things that happened, `tool-profiles-query` among them, take it too |
    | (b) A copy in each plugin | No plugin imports another one, so there are three copies, and a fourth at S9a, of the rule that tells a refused call from a failed tool |
    | (c) One plugin with three tools | A site could not disable the tool of one signal, and `tool-traces-query` alone has an endpoint |

    Taken: (a). It imports the kernel and the definitions, and a plugin of `contrib/` does not import it
    yet.

29. **Whose fault an error is.** A query that the store refuses, one that is malformed, an answer above
    `maxBytes` and a log query that counts lines are `refused`, with the words of the store: the model
    can ask again. A store that is away, that sheds queries or that takes no such credential is
    `unavailable`, one past the timeout `timeout`, and an answer that is none of the dialect `failed`.
    So a model that writes bad queries closes no breaker.

30. **The bounds, where the table of decision 9 says less.**

    | Point | Taken |
    |---|---|
    | A query with more series than its limit | The first ones are shown, and a note says how many there are. No store has a limit for it, and the tool parses no query |
    | A step | Whole seconds, and one under the floor is refused with the floor |
    | A value over time | Each has its time: some values to a line, each line of one day |
    | The name of a series, of a label or of a field (added 2026-12-25) | As the dialect of the metrics writes a name of any text: in quotes, that of a series inside the braces, unless it is a plain identifier |
    | A line of a log, a label or a tag | One line of the answer, its line ends and controls escaped, since a program wrote it and could write a line that looks like ours |
    | A trace of more than 500 spans | Every failed span and then the slowest, each with its parents, until 500 are there. The attributes of a span are written for each failed one and for the ten slowest |
    | A trace that the store does not have | An empty answer, which says so. The store answers with an empty trace or with 404 |
    | A range for the traces store | Whole seconds that hold the range that was asked for |
    | A tag whose name holds a slash | Refused, as decision 6 has it |

31. **The link** is `linkTemplate` with `{operation}`, `{query}`, `{from}` and `{to}` in it, the query
    escaped and the times in milliseconds of the Unix clock. A template with another placeholder, or that
    is no http or https URL, is refused with the config. One template for the row was taken before one for
    each operation, since a page of a store shows a query and a range whatever the operation.

32. **What the traces tool reads was not recorded.** Its calls and its answers are written after the
    published API of the store that the default stack pins (v3.1.1). The exit of S8a runs it on that store,
    and a corpus as the two query definitions have it is recorded there. The case is
    `TestTheTracesToolOnItsStore` (2026-12-24), a run with each of the four operations, in the job
    `s8a-exit`, whose logs keep the answers as `traces-corpus.json`. It passed on 2026-12-25 on a virtual
    machine of the maintainers. The corpus is not in the repository yet.

    Caps, each provisional: `sdk/readtool` 350 lines, `plugins/tool-metrics-query` 250,
    `plugins/tool-logs-query` 200 and `plugins/tool-traces-query` with its internal package 600.

## Part 5. `content` and the kernel-data tools

`00` section 4.1 gives `content` one line, `07` section 7.1 what it serves, and `05` sections 5.5 and
5.8 the three tools that read the data of the kernel. Each point below that they leave open is decided
under the owner's delegation of 2026-12-05.

33. **The files come from the launcher, by `Catalog.Content` of `launch` 0.9**: for each bundle that the
    committed composition has an enabled row of, the files beside `bundle.yaml`, where one of the home wins
    over the shipped one, and for a pack what install unpacked.

    | Option | |
    |---|---|
    | (a) As above | `boot` has the shipped files, the home and the lock already, and checks what install kept of a pack at each read, as at each composition (ADR-047 decision 18). A pack whose tree differs gives an error in place of its files |
    | (b) `content` consumes `profileContext` | The key also composes, commits and hands out the toolbox. A row that serves texts needs none of it |
    | (c) `content` reads the home itself | It cannot see what the binary embeds, and nothing holds the tree of a pack to its digest |

    Taken: (a). A pack of which no row is enabled gives nothing: its operator has not taken it yet.

34. **A file has one name, its owner and its path**: `aiops-datasources/runbooks/host.md`,
    `acme/connector-x/runbooks/host.md`, and `source:docs/runbooks/disk.md` of a repository of the tenant. The
    path alone names a file of a bundle, as `05` section 2.3 writes `personas/incident.md`, while one bundle
    has it. It never names a file of a pack, which stands under the plugin id: else a pack could put
    its own text in the place of a persona. So a row that a pack inserts gives the runbook of its
    tools by the whole name, and `tool-mcp` writes the plugin id before the path that the pack says.

35. **A runbook says which alerts it is for in front matter**, `match`, by the canonical labels and by
    `rule_id`, `rule_pack` and `signal_type`. One alert has to have a value of each label; the runbooks that match more
    labels come first. Its title is its first heading.

    | Option | |
    |---|---|
    | (a) As above | The file is whole by itself, and people keep it with the text. Forges and editors know front matter |
    | (b) An index file beside the runbooks | Two places to keep, and a runbook that is not in the index is lost in silence |
    | (c) The rule names its runbook alone | Holds for our rules and no others |

    Taken: (a). A front matter that does not read leaves the runbook to be found by its name, and is said. The host
    runbook has no `match`: it is for the store of its pack, and the logs tool that is offered names it.

36. **Runbooks in Git are read as the archive of a branch.** `sources` in the config of `content`, a
    field of the tenant, has for each repository its name, the URL of the archive that the forge serves, the
    directory, the URL that stands before a page, and the name of a secret.

    | Option | |
    |---|---|
    | (a) The archive over HTTPS | One request gives every text and the commit, with the standard library. Every forge serves one |
    | (b) The Git protocol | A library and a copy on a disk, for texts of some kilobytes |
    | (c) Raw files by their URL | The titles need a list of the files, which each forge gives in a form of its own |

    Taken: (a). The bounds: 20 repositories; an archive of 8 MiB (`maxBytes`), which unpacks to 512 MiB at most; 1,000 runbooks of
    256 KiB. A copy is kept in memory for five minutes (`refresh`), by the tenant and the whole of its source. While
    a forge is away the last copy serves, with its time, and it is asked again after 30 seconds. Each connection is one of `dialer`; a
    redirect of the forge is followed under the same scheme, and a credential goes with https alone. The
    credential is read for each read of the repository and enters `00` section 5.4 as a class of its own.

    Added 2026-12-26, after the review: with `basic` the end of a line behind the secret is no part
    of it, and a secret with no colon sends nothing and is refused as no `user:password`, as
    ADR-028 decision 3 has it for the query rows. Decided under the owner's delegation of 2026-12-05.

37. **No address of an alert is followed.** An address, such as the one in `runbook_url`, is looked for
    under the page URLs of the sources of the tenant. What is then read is the copy of that source, and for any other
    address the call is refused and nothing is dialled. `tool-runbook-fetch` has no `dialer` at all.

38. **The operations and their bounds**, beside the table of decision 9:

    | Tool | Operation | Needs | Bounds |
    |---|---|---|---|
    | `tool-change-lookup` | `incident` | nothing; `incident` | The five candidates of ADR-030 decision 6 |
    | | `namespace` | `cluster`, `namespace`, `from`, `to`, `limit` | 30 days; 100 changes |
    | `tool-runbook-fetch` | `match` | nothing; `labels` | 100 titles |
    | | `read` | `name` | One runbook, which the cap on output cuts |
    | `tool-oncall-who` | none | nothing | One line for each binding |

    `match` with no labels, `incident` and `tool-oncall-who` read a state and have no time range, as decision 9 says of
    such reads.

39. **For an incident the tool asks the ledger what the first message asked**, by one function,
    `incidents.ScopeOf`. It reads the incident of its run unless the model names another one, and it learns
    that from the dispatcher: `Run` and `InvokeRequest` of `tools` gain `Subject`, which the dispatcher sets, whatever
    a harness wrote there. (a) As stated; (b) the id of the incident in the first message, which a model has to copy. Taken: (a).
    `changes` gains `Landed` for the changes on one thing in a window (ADR-066, the addition of this date).

40. **Who is on call is a name.** `tool-oncall-who` writes the name of each responder, or its subject where the
    provider gives none, and the age of an answer that is no longer known. It has one prerequisite, a provider
    that is registered for the tenant (ADR-055 decision 3).

41. **`content` waits for neither `dialer` nor `secrets`.** The texts of the bundles hold the persona of every
    run, so the row is ACTIVE without the two, and then says of each source that it cannot be read.

Caps, each provisional: `sdk/def/content/v0` 200 lines, its fake 200 and its suite 250; `plugins/content` with
its internal package 850; each of the three tools 200.

## Part 6. The dashboards and their annotations

Added 2026-12-24 with S8b, decided under the owner's delegation of 2026-12-05. `annotations`, the row
`annotator` and the bundle `aiops-dashboards` (`00` sections 4.1, 4.4 and 5.4; `05` sections 1.1 A7, 5.8, 6
and 7; `07` section 4.3).

42. **An annotation has a key.** The outbox delivers at least once, a sender tells of one change twice, and a
    change of this platform is applied minutes before it has its verdict, while `05` section 6 asks for one
    annotation for each change. So `Annotation` gains `Key`, and a second `Write` under one key takes the place
    of the first.

    | Option | |
    |---|---|
    | (a) A key in the definition; the provider finds the annotation by a tag | No table, and what is on the server is the truth, also after a restore of either side |
    | (b) A table of `annotator` with the id that the server gave | A write whose answer was lost is written twice, and an annotation that a person deleted fails each later write |
    | (c) No key: each event writes | Two annotations of one change, and more after each crash |

    Taken: (a). The writes of a process go one after the other; two processes may write one key twice at the same
    moment, which a site cannot do before S4b. Since 2026-12-26 a job takes its turn before it reads the
    ledger and keeps it through the write, so an older outcome cannot replace a newer one.

43. **The credential is the token of a service account with the role Editor**, in the one provisioned
    organisation, as a secret of the tenant in the scope of `annotator`, read for each write. `00` section 5.4
    has the row. Read on the pinned server on this day: a Viewer is refused, and the open-source server has no
    finer role than Editor for this. So the bound of the credential at the server is wider than what the row
    does with it, which the table says. Options: (a) as above; (b) an account of the database of the server,
    which bypasses its checks; (c) the administrator of the server, which `00` refuses. Taken: (a). Files cannot provision a
    service account, so a person makes it once; until then each tenant without the secret has no annotation, one
    line in the log says so, and nothing waits.

44. **What is marked.** The opening of an incident; each analysis that ended with an answer or a digest, at the end of its run; and
    the end, resolved or merged, as a range from the opening. A change that wrote to its target, or may have, at the time of its write,
    and again with its verdict; one that was denied or lapsed wrote nothing and is in the ledger alone. And each
    change that a sender told of: `change-hub` emits `change.told` in the transaction that writes it into
    `external_change`, with the change as a candidate of the ledger, so the annotation carries the ledger id. Alternative:
    `annotator` reads the payloads of the senders itself, which knows no ledger id.
    Each has the tags `aiops`, its kind and, since 2026-12-26, its key as `key-<key>`, and `service:<name>` and `cluster:<name>` by the canonical labels of
    what it is on. A service reference does not tell an environment from a cluster, so it gives no cluster.
    The pinned server reads a tag `a:b` as the value `b` of the key `a`. By `a` alone it finds no annotation that has `a:b` beside it, and by
    `a:b:c` none at all, so no tag repeats the word of a kind and the key has no second colon. Until 2026-12-26 `incident` stood beside
    `incident:<id>`, and no dashboard showed a mark. Decided under the owner's delegation of 2026-12-05: (a) as stated; (b) queries of the
    dashboards by a tag of their own for each kind, which leaves the trap to whoever writes the next dashboard. Taken: (a).
    Since 2026-12-26 `Check` reserves `aiops` and the prefix `key-`, refuses a second colon in the key and
    checks `AllTags` for `a` beside `a:b`, including `service` beside the `service:<name>` of an entity.
    Since 2026-12-25, decided under the owner's delegation of 2026-12-05: the annotation of a sender's change says what the ledger has when the job runs
    (`Changes.Told`), not what the event said. The pinned server refuses more than 500 bytes of tags (`tags_length`), so
    those that fit are tags and the text names the others. (a) As stated; (b) a higher `tags_length` in our deployments, which the server of a customer does not
    have. Taken: (a). What the server answers with 400 is logged and not sent again.

45. **The text goes through the scrub and is escaped**, since the server of `aiops-only` is the customer's
    and shows an annotation as HTML. A job writes each one, so a server that is away holds up no event, and a write that
    fails is tried again as every job is.

46. **The dashboards are content of `aiops-dashboards`**, which the compose files mount and the chart
    copies: the incidents, one incident with its analysis and its timeline, the ledger of changes, the controls with
    their findings and score, and the fleet. `deploy/dashboards` has left. Each reads the kernel through read-only
    views (`00` section 2.1 row 8) by the data source `kernel`, whose login is that of the addition to ADR-064.

    | Option | |
    |---|---|
    | (a) A view in the schema of each plugin that shows something | The plugin that changes its tables changes its view in the same migration, and the reader sees no column that the plugin does not show |
    | (b) A schema of `annotator` with a copy of what the events tell | A second truth, with no finding and no agent in it |
    | (c) The API of the kernel as a data source | The pinned server has no such data source, and a plugin for it is one more upstream |

    Taken: (a): `casefile`, `change-hub`, `compliance` and `fleet`. `dashboards` in the config of a pillar
    (`05` section 2.3) has no reader and is left out: the dashboards find each other by the tag `aiops`.

47. **What holds them.** `test/dashboards` runs each query of each panel on PostgreSQL by the reader login, and
    `make dashboard-suite` has the pinned server load the provisioning files, answer each of these queries
    and pass the suite of `annotations`. The exit of S7 opens the pages on the compose, and leaves an
    annotation there. The plugin `grafana-postgresql-datasource` is part of the image and of the archive, at 13.0.7
    under AGPL-3.0-only, and runs in a process of its own; nothing of ours links it.

Caps, each provisional: `sdk/def/annotations/v0` 150 lines, its fake 120 and its suite 200; `plugins/annotator` with `internal/core` 600 (519).

## Consequences

- The table of the renderer and the table of its suite change by nine lines, and the data
  sources of the `dev` compose gain the two switches of decision 4.
- The service token of a dashboard reaches the reads of one tenant and nothing that writes,
  deletes or administers.
- A new version of a data source plugin can call a path that is not here. The page then shows
  an error and the access log a 404 with the group `none`, which is how the exit finds it.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
