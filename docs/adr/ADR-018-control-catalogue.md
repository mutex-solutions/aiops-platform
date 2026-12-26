# ADR-018: How findings leave the cluster, and the first-party control catalogue

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Lawyer's question
  Q13 stays open and keeps the compliance pillar off `hosted` (`05` section 7). Host findings
  are not decided here; they wait for their trigger (`00` section 7.3).
- Scope: part 1, the question of `00` section 9: how PolicyReports, Trivy and Kubescape results
  reach `signal-ingest-policyreport` with no kernel-side watch that holds cluster credentials,
  how a payload marks a complete snapshot, and the path of Trivy Operator's own report kinds.
  Part 2, the item of `05` section 10: who writes the control catalogue, its form, its version
  and what may be shown.
- Blocks: `signal-ingest-policyreport` and the command that pushes (S8b); `compliance` with its
  catalogue (S8b); `signal-ingest-vulnerability-report` (P2).
- Related: ADR-005 (the agent chart and the image that the push runs in), ADR-025 (entity
  references), ADR-047 (the fields of `signals`).
- Citations: `00` to `09` are the files of `docs/architecture/`; "licence" is
  `docs/design/licence-audit-2026-11.md`.

## Context

Scanners run in the customer's cluster and leave their results there as custom resources or as
a file. A kernel that watched them would hold a credential for the cluster and would not work
for a cluster that it cannot reach. `05` section 7 therefore has the customer's side push, and
closes a finding by absence only when the push says that it is complete.

Read on 2026-12-23, in the sources of the versions named:

| Source | What it produces |
|---|---|
| Kyverno v1.19.2 | `PolicyReport` and `ClusterPolicyReport` of the group `wgpolicyk8s.io`. The OpenReports form is an option of its chart, off by default |
| OpenReports v0.2.1 | **`Report` and `ClusterReport`** of `openreports.io/v1alpha1`. The kinds have other names than in the retired group, where `05` had "the same kinds"; the fields that a finding needs are the same: `source`, `policy`, `rule`, `result`, `severity`, `resources`, `message`, `properties` and the scope |
| Kubescape v4.0.20 | A JSON file of a scan (`--format json`), with a note on the controls that it could not evaluate |
| Trivy Operator v0.36.1 | Twelve list kinds of `aquasecurity.github.io`, none of them a PolicyReport. This closes the UNVERIFIED point of `05` section 7. A separate project of one maintainer turns some of them into PolicyReports |

## Decision: part 1, collection

1. **The push is a command of ours that runs on the customer's side**: `aiopsctl findings push`,
   in a CronJob of the chart `aiops-agent`, off until the operator names a scanner, every 15
   minutes unless told otherwise (decided under the owner's delegation of 2026-12-05).

   | Option | For | Against |
   |---|---|---|
   | (a) A job that lists and posts | One listing is one snapshot, so it can say that it is complete; a file of a scanner takes the same way; nothing runs between two pushes | A finding is up to 15 minutes late |
   | (b) A watch in the cluster | Seconds | A process of ours that is always on, and absence has to be worked out from events that can be missed |
   | (c) The web hook of a third-party reporter | Nothing of ours in the cluster | It sends results one by one and has no notion of a complete listing |
   | (d) A watch from the kernel | One credential fewer on the customer's side | Barred by the question |

   Taken: (a). The same command runs outside a cluster, in a pipeline that has just run a
   scanner.

2. **What it may read and where it sends.** Its service account has `list` on the report kinds
   that the values name, and on `namespaces`, and nothing else: no Secret, no workload. It
   posts to the ingest route of the tenant with a signal-ingest token of its own, an existing
   class of `00` section 5.4, from a Secret that the operator names. It holds no agent client,
   since that token is for telemetry and the ingest route does not take it. The kernel holds no
   credential of the cluster for this path.

3. **One payload is one scope.**

   ```json
   {"schema": "findings/1", "cluster": "prod-east", "scanner": "kyverno",
    "scope": "shop", "complete": true, "takenAt": "2026-12-23T09:00:00Z",
    "format": "openreports", "items": []}
   ```

   - `format` is `wgpolicy`, `openreports` or `kubescape`. The items are the objects of the
     scanner less what no finding needs: managed fields, annotations and labels of the object.
   - `scope` is a namespace, or `_cluster` for objects that have none. For a scan file it is the
     namespace of the resource.
   - A payload stays under the body limit of 1 MB (`03` section 6). A scope that does not fit is
     split by the kind of the resource, `shop/Deployment`. A part that still does not fit is
     sent in pieces with `complete: false`, and the command says so on its standard error and
     ends with a status that marks the job as failed. Those pieces open and fix findings and
     close nothing by absence.

4. **When a push may say that it is complete.** Every page of the listing came from one resource
   version, no page failed, the scanner reported no error for the scope, and nothing was cut.
   For a scan file, the note on controls that were not evaluated makes a scope incomplete where
   it names one. The contribution sets `CompleteSnapshot` from the field and never works it out.

5. **A scope that disappears is closed by an index.** A namespace that was deleted sends no
   payload, so its findings would stay for ever. After the scopes the command sends one payload
   with the scope `_index`, whose items are the names of all scopes that it sent or found empty.
   When the index is complete, the findings whose last scope is not in it close as `gone`
   (decided under the owner's delegation of 2026-12-05). The alternative, an age after which a
   finding ends by itself, closes findings of a cluster whose job has failed, which is the lie
   that the field was made to prevent. The index is complete only when the kernel accepted each
   scope before it. A busy answer is tried again as its `Retry-After` says, within the time of
   the job.

6. **An older push changes nothing.** `compliance` keeps the `takenAt` of the last push for each
   (cluster, scanner, scope) and drops one that is older, with a count. Retries and two jobs at
   once are harmless, and the fingerprint of a finding is (cluster, scanner, rule id, resource).

7. **A silent push is visible.** `compliance` shows the age of the last complete index for each
   cluster and scanner beside the score, and the score says "stale" after three intervals. No
   incident opens for it at 0.1.0; the job's own failure is a rule of ADR-026.

8. **Trivy Operator takes the native path** (decided under the owner's delegation of
   2026-12-05): a P2 row that parses its own kinds.

   | Option | Result |
   |---|---|
   | (a) A row that reads the native kinds | A vulnerability keeps its id, the package, the installed and the fixed version as fields, which the family `vulnerability` needs; the push gains kinds to list and nothing more to run |
   | (b) The adapter in the customer's cluster | No row of ours, but one more process with a single maintainer, and those fields arrive as free properties of a report |

   Taken: (a). This is the event that `00` section 7.3 waits for, so the row is no longer
   conditional: it is built with SecOps in P2. Its id is
   **`signal-ingest-vulnerability-report`**. The id with the scanner's name was a working one,
   and `08` T9 keeps an id generic until the mark is cleared. Nothing of it is in 0.1.0. The
   vulnerability database is never mirrored (licence section 2.5).

## Decision: part 2, the catalogue

9. **The catalogue is a file of `compliance`**, written by the project, reviewed as code and
   released with the plugin. Its version is that of its content, `1`, `2` and on, and
   `posture_snapshot` stores it, so a score is only compared with one of the same version. A
   control is never renumbered. One that leaves is marked `retired` with the version.

10. **The form of a control.**

    | Field | Content |
    |---|---|
    | `id` | `<area>-<nn>`, such as `workload-03`. The areas: `workload`, `access`, `network`, `data`, `supply`, `platform`. It is the id in `control:<id>` |
    | `title`, `statement`, `why`, `fix` | Our own words |
    | `sources` | Open sources only: a control of NIST SP 800-53 by number, a technique of ATT&CK by id |
    | `rules` | Pairs of scanner and rule id that give evidence |
    | `mode` | `all` when each rule must pass, `any` when one is enough |

    The first version holds the controls that both payload families of leg A can give evidence
    for, and no control without a rule. A control that nothing evaluates is not in the score.

11. **What may be a source, held by a test.** The build of the catalogue fails when a source is
    not on the list of decision 10, when an entry names a scanner rule whose own definition
    refers to a restricted source, or when a text holds a name on the refused list of licence
    section 7.4. For the second check the repository holds a table of the rules that we use with
    their references as read, the commit and the date, and never a file of a scanner. The
    guidance of NSA and CISA stays out until its notice has been read at the source.

12. **The display allow-list is the same table.** `compliance` hands on the id, name and text of
    a scanner's result only when its rule is in the table and marked clean. For each other
    result it shows our control, or "a rule with no control of ours", and the rule id. So a
    scanner that adds a rule is quiet by default. The filter sits where `Finding` is written for
    readers, before a screen, a first message, an answer and a notification, and the raw payload
    is readable by nobody but the evaluator.

13. **The score is "aiops baseline, version n"**: passed over evaluated controls, as `05` has
    it, with the count of both. A control passes when no finding of its rules is open, and an
    accepted finding is left out and counted beside it. It carries no word that claims
    compliance with anything.

14. **Fixtures carry the scanner's ids and synthetic text**, and the check of the release looks
    for the refused names in every content directory and fixture.

## Consequences

- `05` section 7 names the kinds of the second group as `Report` and `ClusterReport`, and
  `00`, `05` and `08` name the P2 row by its generic id and drop its condition.
- `aiopsctl` gains the command `findings push` in a companion bundle, as ADR-061 has it for
  commands of a server feature. It uses the Kubernetes API with plain requests, since a listing
  needs no client library, and it dials as ADR-062 decision 30 lets a command dial.
- `compliance` stores the last scope of a finding and the last `takenAt` of a scope.
- A cluster without the chart can push from its own pipeline with the same command.
- The pillar on `hosted` still waits for Q13, and cited numbers of the restricted frameworks for
  the same answer.

## Addition of 2026-12-24 (S8b): the catalogue as built

Status: accepted under the owner's delegation of 2026-12-05. Decisions 5 to 14 are built as they
stand, in `sdk/def/compliance/v0` and `plugins/compliance`, and version 1 of the catalogue has 20
controls, each with a rule of both payload families. The points below came up in the building; each
that was a choice names its options.

15. **A finding closes for a third reason, `skipped`.** `05` section 7 has `fixed`, when the resource
    passes, and `gone`, when a complete listing leaves it out. A scanner also reports a rule that it
    does not hold against a resource: somebody excepted it there, or it does not apply.

    | Option | Result |
    |---|---|
    | (a) `fixed` | An exception that somebody writes into the scanner raises the score |
    | (b) `gone` | The finding says that the resource is gone, and it is there |
    | (c) A reason of its own | The reader sees what happened, and the score counts no fix |

    Taken: (c). A result `error` opens nothing and closes nothing, since nobody knows, and `warn` is a
    failure of a rule that its author does not score, so it opens a finding as `fail` does.

    A resource that passes beside the excepted one must not turn the control green either (addition of
    2026-12-24):

    | Option | The score after the exception |
    |---|---|
    | (a) The excepted finding is no evidence, and what passes beside it counts | The control passes. Nobody signed that, it never expires, and nothing counts it |
    | (b) It is counted beside the score, as an accepted risk is | The control passes, and a second number says that somebody excepted something |
    | (c) The control is not evaluated for as long as the exception stands | The control leaves the score |

    Taken: (c). The incident of the control ends, since nothing fails it. The finding stays `skipped`
    until its resource passes, which makes it `fixed`, or is `gone`. Under the mode `any` a rule with an
    excepted finding is none that passes. Who wants the control in the score with the finding left out
    accepts the risk, which is signed and expires. The exception has to leave the scanner first: a risk
    is accepted on an open finding alone. A decision that was signed before the exception goes on to
    count beside the score until it expires.

    What tells an exception (addition of 2026-12-24). A skip alone does not: a scanner also skips a rule
    that does not apply, the name of a pod changes with each rollout, and a first listing may have the
    exception already.

    | Option | Result |
    |---|---|
    | (a) A skip of what was open under the same name | After a rollout the control passes, with the exception still there |
    | (b) Every skip | A control leaves the score wherever its rule does not apply to something |
    | (c) What the scanner says | Both say it. Kyverno names the exceptions in `properties.exceptions` of a skip, since 1.13. Kubescape has the control `passed` with the `subStatus` `w/exceptions`, which was read as a fix |

    Taken: (c), and (a) for a skip that says nothing. The parser gives both as a skip with `excepted`,
    and `compliance` keeps a finding with the reason `skipped` for each, whether or not it ever saw the
    failure. So a push leaves both fields in its items (decision 3). Not covered: a scanner that skips
    and does not say why, once the resource has another name or where no listing had the failure, and a
    resource that a policy itself leaves out, by a precondition or an `exclude`. There the control
    passes when something else passes it.

    Not covered either: the policies of Kyverno that are written in CEL, such as `ValidatingPolicy`, of
    which no control of the catalogue names a rule. Read at v1.16.0 to v1.18.0, they give an exception
    another form. One with `reportResult: pass` is the result `pass` with `properties.exceptions`, and
    an excepted result has the rule `exception`, where a failure has none, so it is another finding than
    the failure. Before a control names a rule of such a policy, the parser has to take a pass with
    `properties.exceptions` for excepted, and the rule `exception` for that of the policy.

16. **What is evidence.** A rule was evaluated in a cluster when a resource passes it there, or an
    open finding fails it whose risk is not accepted. So a control whose only resource is gone, or
    whose only finding is accepted, is not evaluated and leaves the score, and only a pass counts for
    it. A control fails when it fails in one cluster. The mode `any` asks for one rule with no open
    finding in each cluster, and not over all of them, where a clean cluster would hide another.

17. **A decision on a risk is a ticket of `approval`** at tier 1, with the action class
    `accept-risk`, `avoid-risk` or `mitigate-risk`, on the entity of the finding, and bound to the
    digest of the whole request, the reason and the expiry with it. Another person than the requester
    signs. The quorum is checked again when the signature is written, and a tenant asks for more with
    `raise` in the tier table. A decision lasts a year at most. Each step is a row that nothing
    changes. The row takes `approval` in a sub-fiber: with nobody who could sign, the findings and the
    score go on and a decision is refused.

    Decided under the owner's delegation of 2026-12-05 (2026-12-25): the row is `ACTIVE` before that
    sub-fiber is, and an evaluation in between read no signature, so a control whose risk was accepted
    had failed and got an incident. (a) The evaluation waits, within its own context, for a provider that
    the row is taking up; (b) `approval` becomes a need, which ends the findings with the approvals;
    (c) an evaluation with no `approval` writes nothing, so a site with none would have no score. Taken:
    (a). A request for a decision is refused in that moment with 503, and who asks repeats it; the
    incident of a control that fails waits for the next evaluation. Neither records anything wrong.

    The same day, the rest of it: that wait ends at once while `approval` is composed and not `ACTIVE`,
    as at the start of a process, and an error of `approval` read as no signature too. (a) The row asks
    the committed composition, as `identity-service-token` does, and while a decision waits for a ticket
    that cannot be read, the evaluation writes no score and opens no incident, and is tried again after
    `evaluate`; (b) the control of the waiting decision alone is left out, which changes the score of the
    day by what nobody knows; (c) the evaluation goes on and takes the incident back later, after who is
    on call was told. Taken: (a). A tenant with no waiting decision is evaluated all the time, and one
    whose site has no `approval`, or another role for it, as before. An `approval` that stays down keeps
    the last score of a tenant that waits for a signature, and the log says so at each try.

18. **What is clean** (decision 12). A rule is marked clean when three things hold: its own definition
    refers to no restricted source, no file of the scanner that is made after such a source lists it,
    and it names no guide whose terms were not read. The table records the second as `listed`, and the
    build refuses a rule that is listed and clean. The table does not name the file, since it is content
    itself (decision 14); the licence record does. Such a file gives a rule a name of its own, which
    the scanner writes in its results. So the parser takes no name of a control from Kubescape at all,
    and a text that holds the number of a criterion is held back as one that names its source. The first alone keeps a rule out of the catalogue (decision 11). The
    other two make its text silent and leave its evidence. A text that names a restricted source is
    not shown even where the rule is clean, since whoever runs a policy engine may write its messages
    anew. The filter runs before the text is stored, and again when a finding is read, since a later
    table may know more. So neither the tables nor a view over them hold what may not be shown.

19. **The evaluator is one job of each tenant that never ends**: it evaluates, waits for `evaluate`
    (1 minute) and runs again.

    | Option | For | Against |
    |---|---|---|
    | (a) `jobs.Schedule` with no tenant, and a job for each tenant | The form of `fleet-sweeper` | It needs `platformSql`, which is on the worker role alone, and this row is on the api role too |
    | (b) `jobs.Schedule` for each tenant | A schedule by the letter of `03` section 7 | It lives in a process: after a restart somebody has to list the tenants, and one that was purged keeps its schedule |
    | (c) A job with a unique key that snoozes | It is durable, no two run at once, a purge of the tenant takes it | It is no `Schedule` |

    Taken: (c). The first push of a tenant makes the job, and each push makes it again if it is gone.
    An error is logged and the next run tries again, so the job uses up no attempt.

20. **The incident of a control** is opened and resolved through `incidents`, by `Open` and `Resolve`,
    once for each time that the control begins to fail or ceases to. Its priority comes from the worst
    severity that a scanner gave a finding of it: P2 for critical, P3 for high and medium, else P4. No
    rule of ours stands behind a finding, so there is no `signal_type`, and a posture is no outage, so
    none is P1. An incident that a person resolves while the control fails is not opened again before
    the control has passed: who does not want to fix it accepts the risk. Its text is that of the
    catalogue.

21. **A push from the future counts as one of now.** The clock of a cluster may be ahead, and its push
    would hide each one that follows until that time has come.

22. **The routes** are under `/v1/findings` on the public listener, as `03` section 8.8 has it: the
    findings, `score`, `trend`, `controls` and `decisions`. Reading asks for `report.view`, and a
    request for a decision for `incidents.act`. Its signature goes through the surfaces of `approval`.

23. **The check of decision 14 is a test** beside the catalogue, `TestNoContentNamesABenchmark`. It
    reads every content directory and every fixture of the repository for the refused names, in the
    name of a file and in its text.

24. **Version 2 of the catalogue** says in three statements what both scanners check and no more:
    `workload-09` (a limit for memory, and a word on CPU), `workload-10` (one probe at least) and
    `network-02` (one of the two looks when a workload is created and not again). Dropping the weaker
    rule was the other option, and would leave each control with one scanner.

25. **An index that is read before the scopes of its run.** The payloads of a run are read in any order.
    Where a complete index names another scope for the same resources, since the run split a namespace
    by kind or joined it again, and that scope was not listed since the finding was seen, the finding
    waits for it. What the new scopes leave out closes with the next index.

**Names of the scanners.** The table knows `kyverno` and `kubescape`. A push that gives its scanner
another name has findings with no control, which is the quiet default of decision 12. The values file
of the agent chart has to say so.

**Open.** The draft of a change with `source=finding`, which `casefile` writes: a plan of `changes` names an executor, and no
compliance fix has one. A cluster that is taken down for good keeps the score stale and its findings
open, since nothing says that it will not come back: a way to retire a source waits for the first
operator who asks.

## Addition of 2026-12-24 (S8b): the push as built

Status: accepted under the owner's delegation of 2026-12-05. `aiopsctl findings push` is the row
`command-findings` of `aiops-stack-cli`, the bundle that the Job of the agent chart lists anyway.
Decisions 1 to 6 are built as they stand. What they left open:

26. **A namespace is one listing.** The command lists the namespaces, then the reports of the cluster
    and those of one namespace after the other, and gives each payload the time at which its own
    listing began.

    | Option | For | Against |
    |---|---|---|
    | (a) One listing of all namespaces | One request for each 250 reports | The push holds the reports of the whole cluster in the memory of a Job that has 256 MiB |
    | (b) A listing for each namespace | The memory of the largest namespace; a page that fails spoils one scope | A request for each namespace, every 15 minutes |

    Taken: (b). A version of the store that is gone starts the listing of that namespace again, three
    times at most, and a page is asked for three times. A listing that fails is sent as far as it came,
    with `complete: false`, ends the job as failed and leaves the index incomplete.
    A result `error` is the word of the scanner that it does not know, so its scope is incomplete
    too (decision 4); the finding itself is sent, and the job does not fail for it.

27. **A scope with nothing in it is sent too**, with no items and `complete: true`. The index names it,
    so nothing but its own payload could close the findings of a namespace whose last workload went.

28. **A push is of one scanner.** Several write reports of the same kinds. A result belongs to the
    scanner that its `source` names, in part or whole (`KyvernoValidatingPolicy`), or that the label
    `app.kubernetes.io/managed-by` of its report names, and one of a report that names nobody belongs
    to whoever is asked for. The rest is counted on the standard error. The alternative sends all of
    them, so a finding would have a scanner that never made it. A result on no resource is left out and
    counted too: the row refuses the payload that has one.

29. **What a scan of Kubescape did not look at.** The file says so in `scanCoverage`. A control that was
    not evaluated has no result in any namespace, so each scope is incomplete then. A kind that could
    not be listed does the same, and the index is incomplete too, since a namespace may be missing. A
    list that failed for one namespace says so of that one. The namespaces that the scan left out by its
    settings stand in the index, or their findings would close as gone; a scan of some namespaces alone
    has no complete index. `takenAt` is the time of the scan. A scan of files is refused, since a
    manifest is no resource of a cluster.

30. **The time of the push.** `--timeout`, 9 minutes, stands below the 10 minutes of the Job. A busy site is
    asked again when its `Retry-After` says, and one that is away after a pause that grows from 1 to 30
    seconds. A wait that would pass the end is not begun. An answer to the token or to the address ends
    the push, and one to a single payload leaves the others their turn, with the index incomplete.
    `make sender-suite` has the case, in both forms of the reports.
