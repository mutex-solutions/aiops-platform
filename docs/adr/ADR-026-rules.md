# ADR-026: The shipped rules: what they say about one entity, and in which words

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** The labels of
  cluster series are read from the source of the pinned chart and confirmed on `kind` with the
  chart (ADR-025 part 5). The rule files and the lint exist since 2026-12-24, with the addition at
  the end.
- Scope: the question of `00` section 9: the rule groups, the labels, the lint, the source
  annotation, the content rule and the closed list of `signal_type`. With the list: the priority
  that each type gives, since `09` section 3.1 has the function and no table.
- Blocks: the rule files `kubernetes-workload` and `host-basics` and the lint (S8b), and the
  priority function of `correlate` (S8b).
- Related: ADR-005 (which series a cluster ships), ADR-021 (`Watchdog` and
  `platform-page-path`, which are not detection content), ADR-025 (entities and labels).
- Citations: `00` to `09` are the files of `docs/architecture/`; "licence" is
  `docs/design/licence-audit-2026-11.md`.

## Context

A label that is added to a rule later changes the identity of its alerts, so the labels are
fixed before the first alert exists. Two facts were read on 2026-12-23 in the pinned sources and
shape the rules:

- on a cluster the series of a node carry its name as `instance`, not as `node`; the state
  series name a workload by its kind, `deployment="cart"`; and `cluster` is on every series;
- the default list of node metrics that the chart keeps has no clock series (ADR-005 decision 8
  chooses the other list).

## Decision

1. **Two groups in P1**, each a file of `aiops-stack` and an asset of the release. The names of
   the groups are the values of `rule_pack`.

   | `rule_id` | Entity | `signal_type` | What it says | Held for |
   |---|---|---|---|---|
   | `workload-down` | workload | `down` | Replicas are wanted and none is ready | 5 min |
   | `workload-replicas-short` | workload | `degraded` | Fewer are ready than wanted, and no roll-out has moved for ten minutes | 15 min |
   | `workload-rollout-stuck` | workload | `failing` | A roll-out reports no progress | 10 min |
   | `workload-crash-loop` | workload | `failing` | Containers of it wait in a restart loop | 10 min |
   | `workload-job-failed` | workload | `failing` | A job ended in failure, on its CronJob where it has one | 1 min |
   | `host-down`, `node-down` | host | `down` | The host's series stopped; the node reports that it is not ready | 5 min |
   | `host-filesystem-space`, `node-filesystem-space` | host | `saturated` | Little space is left, and it runs out within a day | 30 min |
   | `host-memory`, `node-memory` | host | `saturated` | Little memory is available | 15 min |
   | `host-filesystem-read-only`, `node-filesystem-read-only` | host | `faulty` | A filesystem that was writable is read-only | 5 min |
   | `host-clock-drift`, `node-clock-drift` | host | `faulty` | The clock is off or not synchronised | 10 min |

   A host condition is two rules, one for an agent host and one for a cluster node, because a
   rule names one entity by one set of labels. That is 15 rules, under the 30 at which `00`
   section 7.3 wants a `rules` plugin. Thresholds are in the files, each with its reason in an
   annotation. The two rules of P2, the failed unit and the interface that is down, keep their
   phase (`09` section 6.1).

2. **The labels of an alert are these and no other** (decided under the owner's delegation of
   2026-12-05).

   | Entity | Identity labels |
   |---|---|
   | Workload | `cluster`, `namespace`, `workload_kind`, `workload` |
   | Cluster node | `cluster`, `node` |
   | Agent host | `fleet_collector_id` |

   With `alertname`, `rule_id`, `rule_pack`, `signal_type` and `severity`, all static.

   - `workload_kind` is spelled as the API spells it, `Deployment`, and gives the third part of
     the reference `workload:<cluster>/<namespace>/<kind>/<name>`. `00` row 17 names three labels
     for a workload; a Deployment and a StatefulSet may share a name, so three cannot build the
     reference.
   - A pod is rolled up to the workload that owns it, through its ReplicaSet or Job. A pod that
     nothing owns has kind `Pod`.
   - A filesystem, a container or a job name is no label. It would make one alert for each, and
     another identity after a remount. The rule takes the worst one and names it in an
     annotation.
   - `host_name` is no label either, since it is an alias (ADR-025) and a rename would open a
     second alert. The annotation of an agent host looks it up in the last day of
     `node_uname_info`, so the text of a host that is down still has a name in it.
   - `severity` is `critical` for `down` and `warning` for the others. A customer's own router
     needs it, and adding it later would change every identity.
   - No `job`, `instance`, `pod` or version. The digest of the file is an annotation of the
     group, as `09` has it.

3. **`signal_type` is a closed list of five** (decided under the owner's delegation of
   2026-12-05). A type says what kind of symptom it is and never which product reported it.

   | `signal_type` | Meaning | Not this |
   |---|---|---|
   | `down` | The entity does no work at all | Part of it still works: `degraded` |
   | `degraded` | It works with less than it should have | |
   | `failing` | It tries and does not get there: restarts, a stuck roll-out, a failed job | |
   | `saturated` | It works, and a resource is about to end | The resource has ended and the entity stopped: `down` |
   | `faulty` | A state that is wrong in itself and hides or corrupts work | |

   The alternatives were a type for each rule, which is `rule_id` again and teaches the priority
   function nothing, and the four of the latency, traffic, errors and saturation school, of
   which P1 has no rule for two. A type is added by an addition to this record with its first
   rule; none is renamed. An unknown value on an alert is treated as none.

4. **The priority of a type**, by the declared criticality of the entity. The criticalities are
   `critical`, `high`, `normal` and `low`, and an entity with none declared is `normal`.

   | | `critical` | `high` | `normal` | `low` |
   |---|---|---|---|---|
   | `down` | P1 | P1 | P2 | P3 |
   | `degraded` | P1 | P2 | P3 | P4 |
   | `failing` | P2 | P2 | P3 | P4 |
   | `faulty` | P2 | P3 | P3 | P4 |
   | `saturated` | P2 | P3 | P3 | P4 |

   With the default paging threshold P2 (`06` section 8.2), a workload or a host that is down
   pages with nothing declared, and nothing else does. So a fresh install is quiet at night
   unless something is down. A foreign rule has no type, and its priority comes from the
   sender's severity: `critical` P2, `high` P3, `warning` P3, `info` P4. The function only raises
   (`09` section 3.1).

5. **What "down" of a host rests on.** An agent that stops leaves no series, and a series that
   is absent has no labels. The rule compares the hosts that were seen in the last day with
   those of the last five minutes. So an alert of a host that stays away **ends after a day**,
   and with it the incident, although nobody repaired anything. The text of the alert says so.
   For a node the cluster itself reports the state, so its rule has no such limit. The
   alternatives were a longer look back, which moves the limit and reports hosts that were
   taken away on purpose for as long; and the event `agent.lapsed` of `fleet`, which knows a
   revoked agent from a dead one and is not an alert. An operator who retires a host revokes
   its agent and silences the alert once.

6. **The annotations**: `summary`, `description`, `source`, `rule_digest` and, where the alert
   takes the worst of several, `worst`. `source` is `ours`, or the upstream project, its version,
   its licence and the name of its rule, such as
   `kubernetes-mixin version-1.5.6 Apache-2.0 KubeDeploymentReplicasMismatch, changed`. There is
   no link to a runbook of an upstream.

7. **The content rule.** A rule may start from kubernetes-mixin at `version-1.5.6`, from the
   mixin of node_exporter at v1.12.1, or from the prometheus-operator runbooks, and from nothing
   else that is not ours. Each gets a register entry with the verdict `ok-with-conditions`, its
   NOTICE text goes into ours, and a changed file says that it was changed (licence section 7.4).
   No expression, threshold or sentence comes from another platform, from an AGPL directory,
   from documentation of a vendor or from its public dashboards. What upstream documentation
   says is written again in our words, with the source in the annotation.

8. **The lint, `tools/rulelint`, runs on every commit** and fails on:

   | Check | How |
   |---|---|
   | The file parses, and each expression with it | The checker of the pinned Prometheus, unmodified, fetched by its sum as a tool of the CI |
   | The static labels are there, `rule_id` is unique and never leaves the list of ids that were ever shipped, and `signal_type` is of the list of decision 3 | The file, against this record |
   | The source annotation is set and names an entry of the register whose verdict allows it | The file, against the register |
   | **The alert has exactly the labels of decision 2** | At least one case for each rule in the test format of Prometheus, whose fired alert is compared label by label. A rule without a case that fires fails, and so does one without a case that stays quiet |
   | Every series that a rule reads is shipped | The names in the expression, against the list that the chart keeps and against a recorded scrape of the host template |

   (decided under the owner's delegation of 2026-12-05). The alternative for the fourth check, a
   walk over the syntax tree of the expression, has to understand every label function and still
   does not see what a join gives. A test of the fired alert sees the result. It also needs no
   parser of the query language in our module graph.

9. **How a rule changes after the first release.** Its expression, threshold and texts may
   change. Its `rule_id`, its entity and its `signal_type` do not: a rule that means something
   else is a new rule, and the old id is retired. An operator raises or drops a rule in the
   configuration of the ruler or by the criticality of the entity, and never edits the file,
   since an upgrade replaces it.

10. **Who loads the files.** The chart and the compose file hand them to the ruler of the default
    tenant (`08` DR-18). In `aiops-only` the customer loads them, and the release notes name the
    series and the labels that they need. Nothing of the kernel evaluates or writes a rule in P1.

## Proof

- Leg A step 2 uses `workload-down`, which is P2 with nothing declared, and the host leg
  `host-filesystem-space` on a host declared `critical`, which makes it P2: each is one
  incident, on the reference that the labels give and at the paging threshold.
- `correlate` holds a table test of decision 4, one case for each cell, and one for a foreign
  alert of each severity.
- A Deployment and a StatefulSet of one name in one namespace give two keys.
- An alert of each rule passes the default label map of `signal-ingest-alert-webhook` and gets
  the reference of decision 2, with no entry of a tenant's map.

## Consequences

- `00` row 17, `09` section 6.1 and `08` DR-18 name the kind among the identity labels of a
  workload, and `09` section 3.1 points here for the table.
- The labels `workload_kind`, `workload` and `node` are canonical for the default label map of
  the alert family, beside those of `05` section 5.1. The rules set them; no template and no
  collector does.
- The tenant's `criticality_map` takes the four words of decision 4.
- `NOTICE` gains the texts of the two mixins with the first rule that starts from one.

## Addition of 2026-12-24 (S8b): `correlate` and `storm-mode` as built

Status: accepted under the owner's delegation of 2026-12-05. Decision 4 is built as it stands, in
`correlate`, with the key ladder of `09` section 3.1 and the rules of `05` section 5.2; `storm-mode`
is rule 0 of the latter. The points below came up in the building; each that was a choice names its
options.

11. **Where something is names it for a rule of ours alone.** `09` section 3.1 has `namespace:` and
    `cluster:` on the entity rung, and `05` section 5.1 calls the same two labels a placement, which
    no map takes for an identity.

    | Option | An alert on `instance="db01:9100"` with `cluster="c1"`, and no map |
    |---|---|
    | (a) The two labels always give a key | Joins one incident for the whole cluster, with every other alert that nobody mapped. It is open as long as any of them fires, and pages once |
    | (b) They give one where a shipped rule sets them, which has the labels of one entity and no more, or where a map gives a label to that kind | Is `unmapped`, on demand, and under the cap |

    Taken: (b). A foreign rule "reaches this rung through a label-map entry to a kind" (`09`). A
    workload and a host need no map, since their labels say what a thing is.

12. **`device` and `datastore` key nothing yet**, though a map may name them: `09` gives them to P2
    and to `dbState`. Such an alert falls to the next rung.

13. **The priority of a `Placement` is that of the alert alone.** Who writes the incident takes the
    higher of the two (`correlator.Higher`), in the transaction in which it finds the incident. A
    priority that `correlate` raised to that of an incident it had read would page for a small alert
    when a person resolved that incident a moment before.

14. **An alert that is over and that no open incident is known to have** gets the key of its labels
    and the rule `ended`. It opens nothing. It is not placed nowhere, since the incident of its
    firing half may be on its way: the writer looks for the fingerprint again.

    The jobs of a row that was away run in any order, so the end of an alert may also be read before
    its beginning (addition of 2026-12-24). `signal-core` looks for that end, of the same row and
    idempotency key and seen later, before it asks for the place and again as it writes. Such an alert
    is asked about as one that is over and gets the rule `ended`, while the signal stays firing, as it
    was sent.

    | Option | What a late beginning does |
    |---|---|
    | (a) Nothing in `signal-core`; who opens the incident asks for the last state | Every writer has to know it, and `correlate` still counts the alert toward the caps |
    | (b) The end is looked for where the alert is placed | Opens nothing |

    Taken: (b), and (a) for what is left. Two jobs that write at the same moment see nothing of each
    other, and an alert that an open incident has keeps the rule `refresh`. So `casefile` takes the state
    of an alert from `signals.Latest` when it opens an incident for it or refreshes one, and never from
    the order of the events.

15. **A storm takes new alerts alone.** `05` section 5.2 puts the storm before the fingerprint and
    says "all new signals". An alert that an open incident has stays there in a storm, firing or
    over. The other reading would move it to the storm incident, and the incident from before the
    storm would never see its end. Both count for the rate.

16. **The minute of the rate is that of the clock in which the payload came**, whenever its job
    runs. So a queue that was behind makes no storm, and an alert of a storm that is read late still
    joins it. A storm is on from its first minute above the rate to the one after its last, since
    each minute begins at 0, and it keeps the key of the minute in which it was first seen. A tenant
    has one at a time.

    | Option | A burst over the end of a minute | A steady rate below the bound |
    |---|---|---|
    | (a) One row for each minute (`03` section 8.2) | May reach twice the rate before it is a storm | Never a storm |
    | (b) A window that slides, from smaller parts | Seen at the rate | The same, for more rows and a sum at each alert |

    Taken: (a), as written, with a mark at the seam.

17. **An alert counts once for each time that its payload came.** A job that runs again asks about
    the same alerts, and ten attempts at a payload of 100 would else be a storm. The alerts of a
    minute are kept beside its count for an hour. Once a minute is above the rate nothing is written
    for it.

18. **The two bounds are of the row config, and a tenant's own go before them**: `openUnmapped` (50)
    of `correlate` and `alertsPerMinute` (500) of `storm-mode`, by these names in
    `tenants.Limits.Ingest`. `tenant-directory` keeps them, from `limits.ingest` of its row (ADR-065,
    the addition of 2026-12-24).

19. **A listener of `incident/correlate` chooses the key and the rule and nothing else.** The
    fingerprint, the priority and the policy are of `correlate`, and an answer with no key fails the
    placement: no plugin takes an alert from its incident, and so from the page. The listeners of
    the process are asked first, then those of artifacts, then those in the tree of the tenant.

20. **The definition `incidents` has what these two rows need**: the open incident with an alert or
    on a key, the count of open ones by kind, and the gate `incident/investigate` over the incident.
    `compliance` added the opening and the end of the incident of a condition (ADR-018 decision 20), and
    `casefile` adds the rest with its provider.

21. **What `correlate` said to open counts toward the cap before it is there.** The incidents of a payload
    open when the whole of it is stored, so a count of open ones alone would let 200 unmapped alerts
    of one payload open 200. Each process adds what it said and does not see yet, each incident for 30
    seconds of its own, so one that was opened and resolved meanwhile counts no longer than that. Two
    processes may still pass the bound by a few, as `03` section 8.2 has it.

**What it changes elsewhere.** `storm-mode` owns the schema `storm_mode`, which `09` section 1.1 had as
none and `00` section 5.2 did not list. The addition to ADR-066 has the stages of the two hooks.

## Addition of 2026-12-24: the files, and what the text left open

Each point is decided under the owner's delegation of 2026-12-05.

22. **Where things are.** The two rule files are in `dist/bundles/aiops-stack/rules`. What only the
    lint reads is beside it in `tools/rulelint`: `cases`, `series` and `ids.txt`, so the binaries that
    embed the bundles do not carry the cases. An alert is named by its `rule_id` in camel case,
    `workload-down` by `WorkloadDown`. `make rule-lint` is the job of the CI; `make check` runs the
    lint without the checker of Prometheus.

23. **The reason of a threshold is in `description`**, since decision 6 has a closed list of
    annotations and none for it. The other option was a sixth annotation, which every reader of an
    alert would have to know.

24. **`rule_digest` is the SHA-256 of the file with the values of `rule_digest` left out.** A digest of
    the whole file cannot stand in the file. It is an annotation of each alert, because a group of a
    rule file has none. `go run ./tools/rulelint -write .` writes it.

25. **How an id stays.** `ids.txt` has each `rule_id` with its entity and its `signal_type`, and the word
    `retired` for one with no rule. The job compares it with the file of the first parent of the
    commit, which for a pull request is the branch that it merges into. The other option, a list of
    the last release, sees a loss only at the next one.

26. **What a rule reads where the table of decision 1 can be read in two ways.**

    | Rule | Taken | Not taken |
    |---|---|---|
    | All of a cluster | Series with a label `cluster` alone, so an alert always has its labels | An alert with no `cluster`, which names no entity |
    | `workload-down`, `workload-replicas-short` | Of a Deployment the replicas that are available, since the chart keeps no series of those that are ready. They differ for `minReadySeconds` alone | An addition to the list that the chart keeps |
    | `workload-replicas-short` | Not with no replica ready, which is `down` and never `degraded` (decision 3) | Both alerts at once |
    | `workload-rollout-stuck` | A Deployment, the one kind that reports it. A StatefulSet or DaemonSet that hangs is short of replicas | A guess from the counts, which a partition or the strategy `OnDelete` makes wrong for good |
    | `workload-crash-loop` | Init containers too. A pod that a node owns, as a static pod is, has the kind `Pod` | The kind `Node`, which would make all static pods of a node one workload |
    | `workload-job-failed` | On a CronJob it ends with the next job that ends well | While a failed job exists, which is until a later one fails, so a repaired CronJob would alert for ever |
    | `node-down` | Not for a node that is cordoned, as upstream has it | A page for each node under maintenance |
    | `host-down` | The series `alloy_build_info`, which each agent has of itself | `node_uname_info`, which stops when `hostMetrics` is switched off and would call the host down |
    | `host-down` | Without the collectors of a cluster, whose series have the label `collector`, though they have the id of a client too (ADR-005 decision 12) | A page for a host that does not exist when a cluster is taken away. Nothing alerts on a cluster that falls silent yet: that is a rule of its own, on `cluster:<name>` |
    | `*-filesystem-space` | "Runs out" is less than 1 % left. So a filesystem that is full already, and grows no more, is reported | Zero left, which a full one that stands at a few kilobytes never reaches |
    | `*-filesystem-space` | Less than 5 % left is reported whatever the trend is (2026-12-27), the threshold of upstream for a filesystem that is almost full. A volume that was full and was cleared within the six hours has a trend that rises, so its second time gave no alert, or one an hour late | The trend alone |
    | `*-filesystem-space`, `*-filesystem-read-only` | Without filesystems in memory and of servers elsewhere | An alert of each host for one full server |

27. **`host-filesystem-read-only` and its twin end after a day**, repaired or not, for the reason of
    decision 5: "was writable" looks back over a day. The text of the alert says so.

28. **The prometheus-operator runbooks have no register entry**, since no rule starts from them. The lint
    refuses a source that has none, so the entry comes with the first rule that does.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
