# ADR-025: One entity reference, and the labels that name a host

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05 for the grammar, the
  kinds, the Enrol match and the change-evidence contract (parts 1, 2 and 4), and provisional
  for the labels that the pinned components emit (part 3).** `00` section 9 has this record
  close only after the label sets of the agent, the chart and the eBPF child are read on the
  dev stack. Part 5 says what is read, where, and what may still change.
- Scope: the question of `00` section 9: the entity reference grammar and its kinds, host
  identity per profile, target references on change rows, the change-evidence labels and their
  carriers, and the bound on the Enrol match.
- Blocks: the host templates, `fleet` and `Enrol` (S7); `correlate` and the evidence stages
  (S8b).
- Related: ADR-001 (the secrets of an agent), ADR-054 (the token `k8s` in `sdk/entity`),
  ADR-053 (the read routes), ADR-068 (the templates and the installer).
- Citations: `00` to `09` are the files of `docs/architecture/`; "delivery" is
  `docs/design/delivery-bundle-2026-11.md`.

## Context

One key serves the incident, the change target and, from P2, the estate row (`00` section 2.1
row 15), so its form cannot change once a row is stored. `sdk/entity`, the six templates of
`agent-base` and the installer are built. They met points that `04` and `09` leave open, each
of which is settled here.

## Part 1. The entity reference

1. **The grammar is that of `00` section 8.1 and `07` section 4.6**, unchanged: `<kind>:<id>`,
   the kind up to the first colon, the parts joined by `/`, each part percent-encoded by
   `url.PathEscape`. `Parse` takes only what `String` prints, so one entity has one string. No
   case is folded and nothing is trimmed, but for the kind of a workload (added 2026-12-25): `New` writes the kinds that
   Kubernetes has for what runs a pod, and `Pod`, as Kubernetes does, whatever case a label or a person gives, and `Parse` refuses
   the others with the right one. The shipped rules write `Deployment` and other senders `deployment`, and the executor took both for the same
   object: so one Deployment had two tickets at once, and a change that no incident knew and that was no candidate. (a) As stated; (b) the executor refuses
   the other spelling, which leaves the incident of such a sender with a target that nothing takes; (c) lower case for every kind, which changes each
   reference of the shipped rules. Taken: (a), decided under the owner's delegation of 2026-12-05. A kind that Kubernetes does not have stays as it is written.

2. **The kinds and their parts.** An empty part is refused where the table does not say
   otherwise.

   | Kind | Parts | An empty part |
   |---|---|---|
   | `service` | scope, namespace, name | The scope and the namespace may be empty (decision 3) |
   | `host` | `agent/<fleet_collector_id>`, `k8s/<cluster>/<node>` or `ext/<value>` | no |
   | `cluster` | name | no |
   | `namespace` | cluster, name | no |
   | `workload` | cluster, namespace, workload kind, name | no |
   | `datastore` | one part, the declared name; or two, system and address (decision 4) | no |
   | `device` | the declared target name | no |
   | `unmapped`, `control`, `storm` | one part; key-only, never an entity or a target | no |

3. **A service may have no scope and no namespace** (decided under the owner's delegation of
   2026-12-05). `09` section 2.1 says that the scope may be empty and says nothing of a
   namespace with neither of its two sources, which is the common case on a host.

   | Option | Result |
   |---|---|
   | (a) An empty part, `service:prod//checkout` | The key says what the telemetry said |
   | (b) A fixed word, `service:prod/default/checkout` | Is the key of another service in the Kubernetes namespace `default` |
   | (c) No service key; the signal falls to the entity rung | A host service with a name would lose it, although `correlate` has it as its first rung |

   Taken: (a). The semantic conventions of OpenTelemetry (v1.40.0, `service.namespace`) call
   the empty namespace "simply one more valid namespace" and an empty string equal to none, and
   this contract keeps the meaning of what applications ship. A service with an empty namespace
   and one of the same name in a named namespace are two entities. The name is never empty.
   This widens what `sdk/entity` takes and changes no form that it wrote.

4. **A datastore has two forms, told apart by the number of parts** (decided under the owner's
   delegation of 2026-12-05): the declared name, or system and address, as `09` section 2.1 has
   them. The alternative, a word in front as `host` has, adds a part that nobody reads. How the
   address is built from a server and a port is fixed with the first producer, `dbState` or the
   trace graph of P2; nothing before that writes one.

5. **A key-only kind is no target.** `remediation`, `signal-core` and `estate` refuse or answer
   "not known" for `unmapped`, `control` and `storm` (`07` section 4.6).

6. **The zero value is no text** (decided under the owner's delegation of 2026-12-05).
   `MarshalText` returns an error for it, since `Parse` reads back no empty string, and a JSON
   field that may hold no reference is tagged `omitzero`. The alternative, an empty string,
   stores a value that no reader accepts.

7. **How a kind is added.** The list grows only by an addition to this record, in the change
   that brings the first producer and the first consumer of the kind, and that change edits
   `00` section 8.1, `04` section 2.8, `09` section 2.1 and the table of `sdk/entity`. A kind
   is never renamed or removed, and the parts of one never change. **A repository is no kind**
   (delivery, D12; decided under the owner's delegation of 2026-12-05): it is a typed parameter
   of an action whose target is a service, a workload or a namespace, as `07` section 1 already
   has it for anything that is no entity. The alternative, a kind `repository`, would add a
   target that no telemetry names and no incident can be keyed by.

8. **Target references on a change row** are a set of references: the service when it is known,
   the workload, the namespace, the cluster and the host, as many of them as the sender's
   payload states. None is derived from another, and an empty set is a change on nothing known,
   which the row says.

**Added 2026-12-25: a reference has 1,024 bytes at most**, in the form that is stored (`entity.MaxRef`), and a longer one is refused as one with an
empty part is. A label has any length, a Chinese character is nine bytes of a reference, and the reference is a
key of tables: PostgreSQL takes no index entry above 2,704 bytes, and the events of a tenant come one after another. So one alert with a
long service name stopped every later incident and page of its tenant. An alert with such a label falls to the next rung of
the ladder of ADR-026 decision 2, and at last to `unmapped:`. (a) As stated; (b) a hash in place of a long id, which nobody can read and which names
no entity to a tool; (c) a bound on the labels at the ingest, which loses the alert. Taken: (a), decided under the owner's delegation of 2026-12-05.

## Part 2. Which agent an enrolment gives

9. **The match of `00` section 2.1 row 11 stands**: a bootstrap enrolment whose machine id and
   host name are those of exactly one active agent of the tenant keeps that agent id. An empty
   machine id or an empty host name matches nothing (decided under the owner's delegation of
   2026-12-05), or every image with an emptied `/etc/machine-id` would be one host. Both are
   compared as sent, byte for byte.

10. **The matched agent need not have stopped polling** (decided under the owner's delegation
    of 2026-12-05).

    | Option | A host reinstalled within three minutes | A rerun after a crash of the installer | A second machine with both identifiers |
    |---|---|---|---|
    | (a) Match whatever the agent does, and report it | Keeps its id | Keeps its id | Shares the id, and is reported |
    | (b) Match only an agent that has missed three polls | Gets a new id: its history ends | Keeps its id | Gets its own id while the first one runs |
    | (c) Refuse the enrolment | No agent | No agent | No agent |

    Taken: (a). (b) breaks the sentence that a reinstalled host keeps its id, for the most
    frequent reinstall, and (c) breaks "no install is refused" of `04` section 2.8. Where the
    matched agent has polled within the last three intervals, `fleet` emits the tenant event
    `agent.re_enrolled` with the agent id, the address the gateway saw and the id of the
    bootstrap token. A reinstalled host cannot be told from a second machine, so it opens a
    second line of secrets too (ADR-001 decision 5): one reinstall in 30 days keeps the id, and
    another one within them gets a new id unless an operator retired the first line.

11. **What the second machine receives**: the same agent id and a secret of its own, and never
    more than that. ADR-001 decision 5 gives each of two machines a line of secrets, which the
    other cannot end, and gives a third machine an id of its own, also while the first two are
    still being installed. So a pair of clones ships under one id: its series and lines carry
    one `fleet_collector_id` and one `host_name`, and its incidents have one key. The inventory
    shows one agent whose address alternates. The remedy is to give the clone a machine id
    (`systemd-machine-id-setup`) and enrol it again.

    From the third machine on, or a second reinstall within 30 days, two active agents have the same machine id and host name, and
    the match of decision 9 needs exactly one. Each later bootstrap enrolment of these
    machines, a reinstall or the rerun of an install that died, then gets a new agent until an
    operator revokes all of them but one. The agents that run are not touched: `fleet` tells the
    match and changes nothing of the agent before `auth` has issued a secret for it, so a third
    machine, or an enrolment that is refused, leaves the attributes, the facts and the events of
    the first one as they were (ADR-068, the review of 2026-12-24). Counting out the
    agents that this rule created was the alternative: it needs one more field that says why an
    agent is there, and the third machine would then be matched to the id of the first.

12. **What a bootstrap token reaches** is therefore what `00` section 5.4 says, with a bound:
    one more line of secrets, for an agent whose machine id and host name the caller knows. It
    ends no secret that was used within 30 days and is reported when that agent is alive.
    With the line come the facts of that machine and the attributes of the token, which the
    shared agent has from then on over its earlier ones, and which select its pipelines: a token
    of `env=dev` gives a host of `env=prod` that knows its double another configuration.
    Whoever holds it can read that agent's configuration and write telemetry as that host until
    the line is retired or the agent revoked, and with one enrolment more can cost the host its
    id at its next reinstall (decision 11). A token with a CIDR, few uses and a short life is
    the control.

## Part 3. The labels of a host

13. **The stamps are those of `04` section 2.8**, and each only fills a label that is absent.
    No template names `host_id`.

    | Pipeline | How the stamp is written |
    |---|---|
    | Metrics, logs and profiles of our components, and the metrics of the eBPF child | A relabel rule that matches the empty label: `fleet_collector_id`, `host_name` |
    | OTLP: the receiver, and the spans of the eBPF child | A resource attribute set where it is nil, before the batch processor: `fleet_collector_id`, `host.name` |

    The relabel components do not work on OTLP resources, so the second form is a processor of
    its own (decided under the owner's delegation of 2026-12-05; the alternative, a
    writer-level label, would name the poller on the device series of P2, which `04` section
    2.3 rules out).

14. **The stores of the default stack keep the resource attributes as labels** (decided under
    the owner's delegation of 2026-12-05). Read on 2026-12-23 at the pinned tags: the metrics
    store writes a resource attribute to the series `target_info` alone unless a limit promotes
    it, and the logs store makes index labels of a default list that holds `service.name` and
    `k8s.cluster.name` and neither `host.name` nor `fleet_collector_id`. With the defaults, the
    stamp of an application's metrics would be on no series that a rule reads, and that of its
    logs would be no stream label.

    | Store | Setting | Attributes |
    |---|---|---|
    | `metrics-store` | `limits.promote_otel_resource_attributes` | `fleet_collector_id`, `host.name`, `host.id` |
    | `logs-store` | `limits_config.otlp_config.resource_attributes.attributes_config`, action `index_label` | `fleet_collector_id`, `host.name` |

    `host.id` stays structured metadata on logs, where it is an alias and no key. The
    alternatives are a join with `target_info` in every rule, and OTLP turned into the two
    other protocols on the host, which loses the form that the application sent. Our compose
    file and, at S8b, our chart carry the settings; a store that the customer runs needs the
    same for our agents to be found in it.

15. **The profiles of `ebpf-profiles` carry the program as `service_name`** (decided under the
    owner's delegation of 2026-12-05): the file name of the executable, without its directory,
    and never its arguments. The profiler profiles a process only when it is a target, and
    without the name every process would be one service. It is a label of the profile and not a
    service key: `correlate` reads signals, and a profile raises none. Our own agent is the
    service `aiops-agent`, on its own profiles.

16. **`unit`, `identifier` and `level` of a journal line are structured metadata** (decided
    under the owner's delegation of 2026-12-05). A host has one unit for each login session, so
    a stream label would multiply streams, which is the reason of `04` A10 for actors and
    targets. The query is by the stream of the host and then by the field.

17. **A tenant is part of an agent id.** The id is `<tenant>.<uuid>` (ADR-068 decision 2), so
    the label `fleet_collector_id` holds the tenant's own name, in that tenant's stores alone.
    Nothing parses it back: the tenant of a series is that of the store it is in.

## Part 4. Change evidence

18. **The fields are those of `04` section 2.9**, frozen for every sender: `evidence`,
    `source`, `operation`, `outcome`, `actor`, `target` and the identity labels. `source` is
    `package`, `privileged-command` or `unit`.

19. **The operations of each source** (decided under the owner's delegation of 2026-12-05; `04`
    leaves the lists to this record):

    | `source` | `operation` | Read from |
    |---|---|---|
    | `package` | `install`, `upgrade`, `downgrade`, `reinstall`, `remove` | One line of the package manager log for each package. A purge is `remove` |
    | `privileged-command` | `run` | One line for each command |
    | `unit` | `start`, `stop`, `restart`, `reload`, `enable`, `disable` | The line of the service manager. `restart` only where the line says so: a restart is often logged as `stop` and `start` |

    An operation that is not in the list leaves the line without the label `evidence`, as `04`
    has it for a line that matches no source. The alternative, a value `other`, would hide a
    gap of the stages behind a label. The list grows as a kind does (decision 7).

20. **`outcome` is `succeeded` or `failed`**, as the line states it (decided under the owner's
    delegation of 2026-12-05). `04` section 2.9 has these two and `09` section 8.1 "applied or
    denied". Taken: those of `04`, which publishes the contract; a command that the privilege
    tool refused is `failed`. For a privileged command `succeeded` says that the tool let it
    run, since its exit status is on no line. `09` is corrected.

21. **Carriers on the default logs store** are those of `04` section 2.9: `evidence`, `source`
    and the identity labels are stream labels, and the four others are structured metadata.

22. **On a store that the default pack reads and that has no structured metadata**, `operation`
    and `outcome` are stream labels as well, and `actor` and `target` stay in the line, where
    the host runbook has the reader look (decided under the owner's delegation of 2026-12-05).
    The first two have twelve and two values, so they cannot multiply streams far. The
    alternatives are all four as labels, which A10 of `04` rules out, and calling such a store
    unsupported. Our agent never meets one; a collector that the customer runs may. A store
    outside the dialect maps the fields in its own pack, which is no part of this contract.

### Note of 2026-12-24: how the stages of `host-logs` read a line

The stages are built, and run on the pinned agent on a line of each operation of decision 19. Each
point is decided under the owner's delegation of 2026-12-05.

| Point | Taken | Because |
|---|---|---|
| Unit lines | The fields that process 1 gives the entry: the unit, the type of the job and its result. Units of the type service alone | A text differs between versions and may lack the name of the unit. The manager of a user's session writes the same text, and is another process |
| `restart` | An entry whose job is of the type `restart`; the start behind it is a `start` | It is what the line says |
| `enable`, `disable` | The line of the control tool on the link in a `.wants` directory | The service manager writes no line of its own. The line is in the journal only where a service ran the tool; where a person did, the command is a `privileged-command` |
| Who wrote that line | The account by the field `_UID`, which the journal takes from the kernel: 0 alone. Any account can write the words, and only root makes the link | The identifier is what a program calls itself. Without the account a user without rights could report any service as disabled |
| The privilege tool | `sudo`, in both implementations. A reason before the first field is `failed` | The one that the distributions of both families install |
| A line that the tool cut | The tool cuts an entry at a space, by default near 1,000 bytes, and writes the rest behind `(command continued)`. The line that has the command is the evidence, **with no `outcome`**, wherever the cut falls, since the reason of a refusal stands in the line before | A long working directory would else hide a command, and `succeeded` would be a guess |
| Who wrote a line of the tool | Not judged. The runbook says that such a line proves nothing | The journal has the account that called the tool, and the program only while it still runs, so the refusal of a tool that ended at once would be lost |
| The identifier `kernel` | Kept where the journal got the entry from the kernel (`_TRANSPORT`), else `not-the-kernel` | The runbook asks for it as the word of the kernel |
| The Debian family | `/var/log/dpkg.log`. The same version on both sides is `reinstall`. **A downgrade is logged as `upgrade`, and has that value** | The log has one word for both, and the agent cannot compare versions. The line has both versions |
| The RPM family | `/var/log/dnf.rpm.log`, and `/var/log/dnf5.log`, which has an upgrade as `install` and `remove` | The words of each log. `dnf5` states no upgrade |
| `target` of a package | Its name, without version and architecture | One value for one package in both families |
| The time of a package line | The one that it states, in the zone of the host; a line of more than a week is dropped | A new agent reads the log from its beginning, and would report old packages as changes of now |
| `journal: false` | The journal is read, and its evidence alone goes on (`04` A11) | The stages have no key |
| A document that lists a package log | The file is read once, by the stages | Two copies of each line otherwise |

## Part 5. What is still to be read

The table is the rest of the condition of `00` section 9. A reading that disagrees with part 3
changes part 3 by a dated note here, and the templates or the store settings with it. Parts 1,
2 and 4 do not depend on it.

| Read | On | By | Closes |
|---|---|---|---|
| That every host pipeline output carries both stamps in the four stores, and that a `host_id` of a test SDK arrives unchanged | The `dev` compose, with an agent on a VM | The exit of S7 (`04` section 2.8, the compose test) | Part 3 for hosts |
| Whether the eBPF child sets `host_id` and `host_name` as series labels and span attributes, and with which value | The same VM, which needs a kernel with BTF | The exit of S7 | The `ebpf-traces` row of `04` section 2.8 |
| That the self-monitoring exporter serves the `remotecfg_*` series from inside a served block, and under which prefix | The same | The exit of S7 | The fleet dashboard and the watchdog |
| Which labels carry cluster, namespace, node and workload on the series of the chart, and that its inventory series carry no host identity | `kind`, with the pinned chart | S8b, with the chart `aiops-agent` | Part 3 for clusters, and the record |

**Read on 2026-12-24, by the part of the exit of S7 that runs on processes** (`make s7-exit-host`; the
agent v1.21.3 that `install.sh` installed, behind the pinned gateway proxy, with recording servers in
place of the four stores):

- **The stamps.** Each of the 583 outputs of `self-monitoring`, `host-metrics`, `host-logs` and
  `otlp-receiver`, over the six write routes, carried `fleet_collector_id` with the enrolled id and
  the name of the host. A `host.id` that a test SDK sent through the receiver arrived as it was
  sent, and no other output had one.
- **The series of the remote configuration.** The exporter of a served block has them **with no
  prefix**: `remotecfg_load_attempts_total`, `remotecfg_load_failures_total`,
  `remotecfg_last_load_successful`, `remotecfg_last_load_success_timestamp_seconds`,
  `remotecfg_last_load_not_modified`, `remotecfg_hash` and `remotecfg_request_duration_seconds`.
  The dashboard and the watchdog read them with the prefix `alloy_` or without, so neither changes.

This reads what the agent sends and closes the third row. The first row also asks what the stores
make of it, and the second needs a kernel with BTF and the rights of root: both are read by
`TestS7Exit` in the CI job `s7-exit`, which keeps each answer of the stores in its logs, and stay
open until that job has run. Part 3 stands as it is until then.

So this record cannot close at the exit of S7, although `00` section 9 has S7 in its decide-by
column: the chart is built at S8b. The host half closes at S7 and the chart half before the
chart ships.

## Consequences

- `sdk/entity` takes a service with an empty namespace. No stored key exists yet, and none that
  is written today changes.
- The two store configurations of the `dev` compose promote the stamps. Without them the
  compose test would find application metrics with no host.
- `fleet` gains the event `agent.re_enrolled`, in `04` section 3.5.
- The evidence stages of S8b have closed lists to be tested against, line by line, for both
  package families.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
