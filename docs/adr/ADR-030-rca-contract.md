# ADR-030: The investigation contract: the first message, the answer and what code does with it

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point that
  was a choice names its options and is decided under that delegation; the mark is not repeated
  on each line. The bounds are initial values, set again from the first readings of leg E
  (ADR-027).
- Scope: the question of `00` section 9: the order and the bounds of the context pack, the schema
  of the RCA, its flags, the lookback of the change candidates, the task kinds and the answer
  spec. It settles `05` A9 and A11 and `09` A1 and, for the footer, A11.
- Blocks: `context-pack` and `rca-contract` (built 2026-12-24); the types of a run that they need from
  `harnesses` and `agent-runs` (S8a).
- Related: ADR-051 (the harness contract), ADR-047 (what the footer lists for each tool), ADR-053
  (the result of a read tool), ADR-025 (the entity reference), ADR-043 (hook stages), ADR-027
  (the grader, which reads the reference of decision 9).
- Citations: `00` to `09` are the files of `docs/architecture/`; "delivery" is
  `docs/design/delivery-bundle-2026-11.md`.

## Context

The method sits before the first turn of a model and after its last (`00` section 2.1 row 16):
code says what is known, the model reasons, and code turns the answer into something a person and
a grader can use. Both ends are listeners of ours on the hooks of `agent-runs`, so they hold for
every harness. `05` sections 5.4 and 5.7 and `09` sections 3.2 and 5.1 give the blocks, the keys
and the flags. This record fixes the order, the numbers, the bytes and the schema, so that the two
plugins can be written and tested without a model.

## Part 1. The task

1. **Two kinds: `investigate` and `ask`.** `investigate` has a subject that is an incident, a
   first message built by `context-pack` and the answer spec of part 3. `ask` has a question of a
   person, an entity reference, an incident or nothing as its subject, no answer spec, and free
   text as its answer.

   - A kind is a string that a minor of `harnesses` may add to. A kind that a harness does not
     list goes to the default harness **for a kind whose tools are all reads**, which both are. A
     kind that may write has to say who may run it, and gets no fallback (delivery, row 25).
   - A run starts again from its first message after a crash for the same reason: every tool that
     it was offered is a read. The dispatcher checks that, and does not assume it (delivery, row
     28).
   - `Task.Trigger` is an opaque reference of the consumer, handed to the in-process listeners of
     `run/*` and stored on the run (delivery, row 26).
   - A remote listener of `run/first-message` gets the subject key and the scrubbed summary, for a
     run with an incident and for one without (delivery, row 27). `07` section 3.4 said "the
     incident key" and is corrected.

2. **The answer spec is what the checker of the kind returns**, a JSON Schema or nothing. The
   pillar group names the checker (`05` section 2.3), `agent-runs` asks it once before the run,
   and the harness sends it on unchanged with the last request, the one that has no tools, and
   with no request that offers tools: a server that holds an answer to a schema leaves no room for
   a tool call, and in the spike of S8a no first request with both called a tool (ADR-052 decision
   4). It is a request to the model and no promise: a model server may ignore it, so the first
   message names the keys too, and the checker reads the answer with a parser that expects the worst
   (decision 8).

3. **An answer of the kind `ask` cites its evidence by id.** Each tool result of a run has a short
   id, `r1`, `r2` and so on, given by the tool set of `agent-runs` in the order of the calls and
   written on the first line of what the model sees. The text cites `[r7]`. Whoever shows the
   answer resolves the ids against the step rows and prints the reference of the result: tool,
   query, range, link. An id with no result is printed as it stands. No listener checks an answer
   of this kind in the first release.

## Part 2. The first message, context pack v1

4. **The stages and their order.** `run/first-message` has six stages. Within one stage the order
   is by plugin id (`00` section 4.3).

   | Stage | Block | Content | Bound |
   |---|---|---|---|
   | `alerts` | `alerts` | The alerts of the incident, one entry each: name, state, start, canonical labels, annotations. The last line is written by code and names the newest cluster | Ten alerts, 1 KiB each |
   | | `group` | How many alerts the incident has, how many are active, and how many are not shown | One line |
   | `changes` | `changes` | The candidates of decision 6, each with its match level | Five, 512 bytes each |
   | `runbooks` | `runbooks` | Titles of the runbooks and active skills that match the canonical labels, each with the name that `tool-runbook-fetch` takes. On a `host:` key the host runbook of the pack whose logs tool is offered is the first | Ten titles, 160 bytes each |
   | `extra` | One for each listener of another plugin | Whatever that plugin adds | 2 KiB each, eight of them |
   | `answer` | `answer` | The required keys of part 3, one line each with its meaning | Fixed text |
   | `footer` | `footer` | Decision 7 | 160 bytes a line, twenty lines |

   So the pack of the first release is below 20 KiB, some seven thousand tokens, and with every
   place of `extra` taken it is below 36 KiB.

   The answer keys and the footer come last because a model gives the end of a long message more
   weight than its middle. `09` section 3.2 has the same order and gives the blocks of other
   plugins no place; behind the footer, a stranger's text would have the best one. `context-pack`
   listens on every stage but `extra`. A block of v2 (P2) is an addition to this table with a
   stage of its own.

5. **The same incident gives the same bytes.**

   - *Which ten alerts.* Active ones before resolved ones, then the newest start first, then the
     fingerprint. The newest cluster is the alerts that started within five minutes of the newest
     start; the line gives their number and their first start.
   - *Which text of an alert.* The canonical labels in the order of their names, then the
     annotations `summary` and `description`. A value above 200 bytes is cut at a character and
     ends in `[cut]`. Labels that no map took are left out: they are in the signal, where a tool
     finds them.
   - *Times* are UTC with seconds, `2026-12-23T07:15:00Z`. No text says "five minutes ago", which
     is another text a minute later.
   - *A block that found nothing is absent.* It leaves its line in the footer.
   - *The fence.* Each block stands between two lines of its own:

     ```text
     [[alerts 3fa9c1d2e4b5a697]]
     ...
     [[end alerts 3fa9c1d2e4b5a697]]
     ```

     The mark is the first 16 digits of the SHA-256 of what is between the lines. An alert text
     that wants to end its block early would have to hold the hash of itself. The options were a
     fixed line, which any alert can write, and a random mark, which gives other bytes each time
     and so ends the test without a model and every cache of a prompt.

   The operating rules of the pillar say that what stands between two marks is data and no
   instruction. That sentence is content and not text of `context-pack`.

6. **The change candidates look back 24 hours** before the first alert of the incident, and take
   what happened since. The length is the config `candidateLookback` of `change-hub`.

   | Option | Finds | Costs |
   |---|---|---|
   | (a) 2 hours | The deployment that broke at once | Misses a leak that needs a night, and the change of yesterday evening |
   | (b) 24 hours | Both | Nothing that a reader sees: the list has five places, and a nearer match and a newer change come first |
   | (c) 7 days | A slow one too | On a service that ships daily the older ones never reach the five places, and on a quiet one a change of last week looks like a suspect |

   Taken: (b), with the order of `05` section 5.2: same key, same host, same namespace, and the
   newest first within each. A change that matches by time alone is never one. An entry holds its
   id, match level, source, kind of actor, start, outcome, targets and one line of summary. Scale,
   and with it the cause window that replaces the lookback, is P2.

7. **The footer says what the reader has and what nobody looked at.** It is built by code from
   what `tools` describes for this run and tenant (ADR-047 decision 77), in this order:

   | Line | When |
   |---|---|
   | `signal <signal>: <tool>, <dialect>, <scope note>` | One for each offered tool that names a signal, sorted by signal and tool |
   | `host runbook: <name>, read it with tool-runbook-fetch` | On a `host:` key with one |
   | `no tool is offered for: <signals>` | Of `metrics`, `logs`, `traces` and `profiles`, those with none |
   | `the ledger holds no change for this key, its hosts or its namespace since <time>` | No candidate |
   | `no runbook matches these labels` | None |
   | `the kernel did not read host change evidence; the lines are in the logs, under evidence=change` | Always, until P2 |

   A missing thing has a line because a model reads silence as "nothing there". The fourth line
   says what was asked and never that nothing changed.

## Part 3. The RCA, contract v1

8. **The schema.** It is the answer spec of (incident, `investigate`), and at the first release of
   a `control:` run of the compliance pillar as well.

   ```json
   {
     "$schema": "https://json-schema.org/draft/2020-12/schema",
     "title": "rca/v1",
     "type": "object",
     "additionalProperties": false,
     "required": ["summary", "cause", "rootCause", "evidence", "suspectChangeId", "actionsTaken", "confidence", "followUps"],
     "properties": {
       "summary": {"type": "string", "description": "What happened and to whom, in one to three sentences."},
       "cause": {"type": "string", "description": "Why it happened, and how the evidence shows it. Say so when it is not known."},
       "rootCause": {
         "type": "object",
         "additionalProperties": false,
         "required": ["kind", "names"],
         "properties": {
           "kind": {"type": "string", "enum": ["service", "workload", "host", "namespace", "cluster", "unknown"]},
           "names": {
             "type": "array",
             "description": "The labels that name the entity, spelled as the alerts spell them. Empty for unknown.",
             "items": {
               "type": "object",
               "additionalProperties": false,
               "required": ["label", "value"],
               "properties": {"label": {"type": "string"}, "value": {"type": "string"}}
             }
           }
         }
       },
       "evidence": {
         "type": "array",
         "items": {
           "type": "object",
           "additionalProperties": false,
           "required": ["result", "shows"],
           "properties": {
             "result": {"type": "string", "description": "The id of a tool result of this run, such as r7."},
             "shows": {"type": "string", "description": "What it shows, in one sentence."}
           }
         }
       },
       "suspectChangeId": {"type": "string", "description": "The id of a change of the list you were given, or empty."},
       "actionsTaken": {"type": "array", "items": {"type": "string"}, "description": "What you looked at."},
       "confidence": {"type": "number", "description": "From 0 to 1."},
       "followUps": {"type": "array", "items": {"type": "string"}, "description": "What a person should do or check next."}
     }
   }
   ```

   - *Every key is required and no object is open*, since model servers that hold an answer to a
     schema ask for both. That is why `names` is a list of pairs and not a map, and why "none" is
     an empty text. Bounds on lengths and numbers are left out of the schema, because such servers
     differ in which they take, and code holds them (below).
   - *`unknown` is an answer.* Without it a model that has to name a kind makes one up. It gives
     the flag `unresolved`, and a case with no fault to find expects it (ADR-027 decision 7).
   - *`datastore` and `device` are not in the list*, nor are reach, affected services and the fault
     domain (`05` A11): nothing in the first release gives or reads one. They arrive in v2 with
     `estate`.
   - *An RCA is stored with the name of its contract*, `rca/v1`. A key is added by a new minor
     name and an addition here, never by changing what a stored answer means.

9. **How the answer is read.** The parser takes the first of these that is a JSON object with a
   `summary` or a `cause`: the whole answer; the last fenced block; the last balanced object in the
   text. Then:

   | Found | Done |
   |---|---|
   | None of the three, or more than 256 KiB | The text is stored, and the flag is `degraded` |
   | An object with no `summary` and no `cause` | The same: it says nothing |
   | A key that is missing or of another type | It is empty. That alone is not `degraded` |
   | A key that the schema does not have | It is dropped, and stays in the stored text |
   | A text above its bound: 1 KiB for `summary` and each list entry, 8 KiB for `cause`; a list above 20 entries | It is cut and says so |
   | A confidence that is no number from 0 to 1 | None is stored, which is a doubt signal (`09` section 5.1) |

   The text of the model is always stored as it came. `rca-contract` asks for no second try
   (`00` section 7.3).

10. **Code builds the root-cause reference** from `kind` and `names`:

    1. Every alert of the incident whose canonical labels hold each pair of `names` gives one
       reference of that kind, by the rules of `correlate` (`05` section 5.1). When they give
       exactly one reference between them, that is it.
    2. When no alert holds them all, a service, a workload, a namespace or a cluster is built from
       the names alone if they give every part that ADR-025 decision 2 asks for. The cause is
       often something that raised no alert, such as the database behind the service.
    3. A host comes from step 1 alone, since the id of an agent is on a label and is nothing that
       a model should compose.
    4. Otherwise the names are stored as they came and the flag is `unresolved`.

    The kinds and names are compared as they stand, with no folding of case and no search for
    something similar: a near match is a wrong machine.

11. **Code fills the evidence.** The model gives the id of a result and what it shows. Code finds
    the result in the step rows and stores its tool, query, time range and link with it.

    | Option | A model that errs |
    |---|---|
    | (a) The model writes tool, query, range and link, as `05` section 5.7 has the key | Misspells the query, or writes a link of its own, which a person then follows |
    | (b) The model names the result | Names a wrong one, which a reader sees at once, or none that exists, which code sees |

    Taken: (b), under the rule of `00` section 2.1 row 16 that code builds each reference. The
    stored entry has the four parts that the text asks for. An entry whose id has no result keeps
    its sentence, has no link and is marked as not found; that is a doubt signal. A harness with
    `native-reads` has results that the kernel never saw, so all of its entries are.

    No URL in a text of the model becomes a link anywhere: the notices and the pages show it as
    text.

12. **The suspect change** is stored as such only when its id is on the list that this run was
    given. Any other id stays in the stored text and is a doubt signal. A change that arrived after
    the run started is in the line of decision 14 and is no suspect of this run.

13. **The flags**, each set by code and by nothing else:

    | Flag | Set when |
    |---|---|
    | `degraded` | The answer could not be read (decision 9) |
    | `unresolved` | The answer was read and no reference came out of decision 10, `unknown` included |
    | `incomplete` | `stoppedBy` is a cap, the budget or the deadline; or there is no answer, and the digest of `agent-runs` stands in its place |

    `incomplete` may stand beside either of the others. A flagged RCA is shown with what the flag
    means, never as "nothing to do", and it closes nothing.

14. **The line for what came later** is one sentence, written again at each join: "N alerts and M
    changes arrived after this analysis started and are not accounted for." It is there when N or M
    is above zero, and comes with "investigate again" (`05` section 5.3).

## What proves it

- `context-pack`, alone on the real kernel with fakes: a golden file for a service key, a host key,
  an `unmapped:` key and a `control:` key; ten thousand permutations of the input give the same
  bytes; an annotation that holds a fence line does not end its block; every bound is met by a
  text one byte longer.
- `rca-contract`, the same way: one case for each row of decisions 9 to 13, and a fuzz of the
  parser, whose property is that it ends, never panics and never drops the text.
- Both change what a model sees, so a change of either needs tier V0 (ADR-027 decision 9).

## Consequences

- `ToolResult` of a run carries the id of decision 3, given by `agent-runs`, so an external harness
  gets it in the text of the result like any other.
- `05` sections 5.4 and 5.7 and `09` sections 3.2 and 5.1 stand, in their order of the
  blocks too, with one place more, `extra`, and one correction: the model names a result where
  they had it write the reference.
- The grader reads one field, the reference of decision 10, and the flags.
- ADR-047 gives the footer its texts for each tool, and ADR-053 the reference that a result has.

## Addition of 2026-12-24 (S8b): incidents and routing as built

Status: accepted under the owner's delegation of 2026-12-05. The texts of `03` section 4 and section 10
(A1, A16, A24), `05` sections 3, 5.2, 5.3 and 5.8 and `06` sections 1.4, 3.1 and 5.3 are built in
`sdk/def/incidents/v0`, `sdk/def/routing/v0`, `casefile`, `router` and `command-incident`. The points
below came up in the building; each that was a choice names its options.

15. **The event says the priority before and after, and who has a threshold asks it** (`Event.Meets`).
    `03` section 4 has the incident event say whether the incident first met the paging threshold, and
    `06` section 8.2 keeps that threshold in the binding of the tenant to its provider.

    | Option | A tenant that binds P1, or two policies | One page |
    |---|---|---|
    | (a) `casefile` has a threshold in its config and sets a mark | Is paged at the threshold of the row | Yes |
    | (b) `casefile` reads the binding of `paging` | Right, with a cycle between the two rows | Yes |
    | (c) The event has both priorities, and the reader compares them with its own threshold | Right | Yes: the priority only rises, so one event of an incident passes each threshold |

    Taken: (c). A merge that lifts the incident that survives is such an event too.

16. **One delivery is several transactions, one for each key.** The event `signal.received` names a
    payload, whose alerts may be of many incidents. `casefile` finds the open incident that has each
    alert, takes the key of its placement for the others, and applies the alerts of one key in one
    transaction that holds the row of the key. What is open then decides, and not the placement, which
    is older: the timeline has `join` where correlate said `open` and another alert was faster. A storm
    and an overflow keep the rule that says so. An event that comes again finds each alert with its last
    signal and its time, and does nothing; a sender that repeats an alert whose incident a person
    resolved opens the next one, as ADR-047 decision 85 asks. The state of an alert is
    that of `signals.Latest`, as ADR-026 has it: an alert whose end is stored already opens nothing,
    whichever of the two events comes first, and an old end does not end an alert that fires anew.

17. **The timeline has one line for what one payload did to one incident**, with the rule, the number and
    the names of the alerts, and none for an alert that only came again. One for each alert was the
    other option: a storm would have thousands, and the repeat of a firing alert one every few minutes.

18. **What counts as later than the analysis** (decision 14). Every alert that joins and every change
    that lands after the run was claimed counts, whatever rule it is of. `05` section 5.3 sets the mark
    for a rule that the run did not cover, which is a part of that. An alert that clears and fires again
    is one that the analysis knew. The counts stand on the run, so a second run begins at none. What came
    while the run went on is on the answer when it ends. The first alert or change that sets the mark
    says so in its event, and that is one notice; the line itself is written anew at each join. The counts
    begin anew only with a run that begins anew: an attempt of the job that finds the run ended reads its
    result with the counts that stand, and asks neither the kill switch nor the gate, since it starts
    nothing. One that finds the run going on in another place, or its lease held yet, leaves the counts as
    they were. A run that was cancelled while its incident goes on, as by a reload of the row, has no result
    and begins anew.

19. **A change moves the incident through the ledger, not through its event.** The topics of `changes` and
    `approval` are each delivered in an order of their own, so an event says which change to look at and
    `changes.Get` where it stands, and an event that comes late moves nothing back. The incident passes
    the states between, as the table of `05` section 5.3 has them. An `approval.requested` names a digest
    alone: the change is the one of the ledger that waits with that plan.

    - A change is of each open incident whose key is its target, or whose alerts name the target. An
      incident follows one change at a time, then another that still goes on. `incident_change` keeps
      the id, by which `Behind` gives the alerts to `verify-alert-cleared` (ADR-066, the addition on
      that row). A rollback is of the incidents of the change that it undoes too.
    - `cleared` ends the incident where its alerts have cleared, which is when the check gives that
      verdict, and else leaves it open (`05` section 5.6).
    - An incident whose alerts clear while it is investigated, or while a change is under way, ends when
      that does.
    - `failed` waits for the approval of the rollback, and is `escalated` where nothing can be undone or
      the rollback itself failed.

20. **A run waits and is not lost.** A listener of `incident/investigate` that says no ends the run as
    `denied`. One that is not ACTIVE, `agents-paused`, a slot, a budget, a harness and a change under way
    leave it waiting: its job snoozes, the incident is `open` meanwhile, and the timeline names each
    reason once. A harness that fails is tried three times. Where no row provides `harnesses` or
    `routing`, the job waits in its queue and uses no attempt.

21. **The key of the job is the incident and the number of the run.** `03` section 8.2 had the incident
    alone. A job is unique until it is final, so a run that a person asks for in the moment in which the
    job of the last one ends would have been dropped with no trace. That one run at a time goes on is held
    by the row of the incident: nobody can ask for a run while the last one goes on, whatever a change made
    of the state meanwhile, and a change that ends gives the incident back to the run that goes on, as
    `investigating`.

22. **A person ends an incident from every state but `remediating` and `verifying`**, as a merge does. The
    context of a run that goes on ends with the transaction, by `jobs.CancelTx`.

23. **`Conditions` is one alert.** What `compliance` opens has one alert of no sender, so its end, a merge
    and the marker are the same code as for any other incident. Its fingerprint is `condition/` with the
    key, so two conditions of one incident are two alerts, and `Open` and `Resolve` find a condition where
    a merge has taken it. One that comes back while the incident that had it is open fires there again, as
    an alert does.

24. **`routing` chooses among the pillars that the composition has.** A person who names another one is
    refused. The hint of an alert that names another one, a thread and a channel fall through to the next
    source, and at last to `defaultPillar`. A group row that waits is there: its runs wait. The subject of
    a run is `incident:<id>` (`incidents.Subject`), and its trigger the key. A notice names the pillar that
    the incident gets by the same rule, so it finds the channel of that one.

25. **A notice has a job for each target**, which the job of its event makes. So one that is down delays no
    other. Where `Targets` says that a row is away, the names that are there get theirs and the job looks
    again every 30 seconds, for a day at the most, which is well inside the week for which the dispatcher
    knows what it delivered. The key of the incident on a notice is the correlation key with the id of the
    incident behind a `#`: the next incident on a key has a thread and a digest window of its own.
    What a chat surface edits in place comes as a new message to the others.

26. **What is told, and to whom.** The storm and the overflow incident are digests, an approval that is
    asked for or that ended is of the class approval, and the rest is of the class incident: an opening, a
    priority that rose, the marker the first time, a finding, an answer, a change that moved the incident,
    an escalation and the end. A cancelled run is told by the end of its incident. An answer is shown
    by the keys `summary`, `cause` and `followUps` where the checker read it, and else as it was given,
    with what each flag means in words.

27. **The commands are `aiopsctl incident list`, `show`, `timeline`, `investigate`, `resolve`, `merge` and
    `rate`**, over the routes of `/v1/incidents`. `investigate` is also the way to investigate again. They
    stand in `aiops-cli`, since every server profile has the routes. The rating and what fixed the
    incident are lines `feedback.recorded` of the timeline (`05` section 5.8), and the last of a person
    counts.

28. **The table `postmortem` is not there yet.** `00` section 5.2 lists it, and `05` section 5.9 stores no
    field whose only reader ships later: its first reader is `pillar-improve` (P3), which brings it as an
    expand migration. The schema has five tables that no text named: `correlation`, the open incident of
    each key; `incident_alert`, `holder` and `incident_entity`, for the alerts, where each is, and what
    they name; and `incident_change`.

A merge takes back the changes that wait on the incident which ends (`05` section 5.3; ADR-066, the
addition on requests that are taken back). It leaves a job for each in its own transaction, since the ledger
has a transaction of its own and may be away. A change that is approved and has no token yet is among them.
(a) As stated, also where the incident that survives, or a third one, waits on the same change; (b) such a
change is left alone. Taken: (a), by the letter of `05`: the surviving incident offers the actions again from
its own labels, and nobody is asked to approve what an incident wanted that is no more. A write whose token
is out goes on, and its verdict comes to the incident that has the alerts.

**What proves it.** The suite of `incidents` on `casefile` over PostgreSQL and on the fake;
`TestTheMarkerAndInvestigateAgain`; `TestIncidentsOnDSN`, two processes and two tenants over the real rows
of signals, correlation, storms and runs; and `TestIncidentsOnTheBinary`, from the webhook of the alert
router to one page, a merge and the end, with the rows of the release.

**Open.**

- `paging` reads `Event.Meets` and writes its outcome with `Incidents.Note` (S8b, W21). In the test
  distribution `aiops-test/pages-probe` does both until then. The two notices of ADR-021 decision 4 join
  the topics of `router` with it.
- The draft of a change for a finding (`05` section 7), which waits for a plan that names no executor.

## Addition of 2026-12-24 (S8b): the context pack and the answer contract as built

Status: accepted under the owner's delegation of 2026-12-05. Decisions 4 to 13 are built in `context-pack` and
`rca-contract`. The schema, its words, the stored form and the alerts of an incident as their senders told them are in
`sdk/def/incidents/v0`, which both ends of a run, the notices, the API and the lab read. The candidates of
decision 6 are in `changes` and `change-hub` (ADR-066, the addition of this date). The points below came up in the
building; each that was a choice names its options.

29. **A site with no ledger gets the pack, with a line of its own**: "no ledger of changes is there, so nobody looked
    for a change". `context-pack` takes `changes` in a `When`. (a) As stated; (b) the row needs `changes`, so where
    nothing provides it no investigation starts; (c) the line of an empty ledger, which would be false. Taken: (a). A
    ledger that is there and does not answer fails the message, and the run starts again.

30. **The list that a run was given is the one in its first message.** `rca-contract` reads the ids out of the block
    `changes` that stands at the stage `changes`, which no row of a tenant or of an artifact fills.

    | Option | A change that landed while the run went on |
    |---|---|
    | (a) Ask `changes` again when the answer comes, as `03` section 4 had it | Is on the list, or pushes one off it that the model was given |
    | (b) Read the message | Is no suspect, as decision 12 wants |

    Taken: (b). The message is stored with the run, so an attempt of another process reads the same. The id begins a
    line that code writes, and no text of a sender keeps a line break, so none puts an id on the list.

31. **The stored answer keeps the id of a suspect that is not on the list, with a mark that says so**
    (`suspectListed`). Decision 12 had it in the text alone, and `09` section 5.1 computes the doubt from the stored
    RCA when it is read. Whoever shows an answer shows the suspect only with the mark.

32. **The names of an alert are its canonical labels, and the entities that a map named, each by its kind.** A label map
    may give a label straight to a kind, such as `host`, and the canonical labels then have nothing of it: the model could
    not see the host, and decision 10 could not find it. So such an alert shows `host=db01`, and `{"label": "host",
    "value": "db01"}` names it. A canonical label of the same name goes first.

33. **The host runbook is that of each logs tool that is offered**, in the order of the tools, since each is in the
    language of its own store. `03` section 10 (A23) had left open which one is named where there are two. The words "read it
    with tool-runbook-fetch" are there when that tool is offered: a model calls what it is told of.

34. **Titles of runbooks and skills by their labels wait for `content`**, the key that serves them, which has no
    definition yet. On the key of a host the block has the host runbook, which the spec of the tool names. On any other key
    the block is absent, and the footer says that no runbook matches. The titles join the same list behind the host runbook.

35. **What gives way in the footer are the signals.** Above twenty lines the last of them says how many more tools name
    one. What is absent always keeps its line.

36. **How the parser finds the answer.** The last object of a text is the last one that stands in no other: a brace in the
    prose before it is no beginning, and an object inside the answer is no answer. It looks at a thousand braces from the end at
    most. A result id may stand in the brackets in which the model reads it, `[r7]`. A list that was cut is named in `cut`.
    An answer above 256 KiB is not read at all, since what is cut off could be the end of it.

37. **Names that alerts hold and that give no single entity are not tried as names alone.** Step 2 of decision 10 is for
    what raised no alert. A label that an answer gives two values names nothing.

38. **The titles of runbooks join with `content`** (2026-12-24, in place of decision 34). Behind the host runbook
    stand those whose address an alert has in `runbook_url`, as far as a source of the tenant has them, and then those that
    match the labels of an alert (ADR-053 decisions 35 and 37). All have a place among the ten.

    | What is missing | What the message says |
    |---|---|
    | Nothing provides `content` | "nothing serves runbooks here, so nobody looked for one" |
    | A source cannot be read | A line "not looked at" with the reason, three at most |
    | A runbook that a tool names is not served | It is not named: a model would ask for it in vain |

    `content` that is there and does not answer fails the message, as the ledger does (decision 29).

**What proves it.** `context-pack`: the four goldens, ten thousand permutations, a text that wants to end its block, and each
bound with one more. `rca-contract`: a case for each row of decisions 9 to 13, and `FuzzTheAnswer`.
`TestAnInvestigationOnDSN` runs both over the real rows of signals, incidents, runs and changes, for two tenants.
Tier V0 runs the loop on the message and the checker of the two rows (ADR-027 decision 9).

**Added 2026-12-25: a merge raises the severity and the criticality of the incident that stays**, as it does its priority. `05` section 5.2 rule 2 has the
three only rise, and an alert that joins raised them all.

**Added 2026-12-27: the message says which labels name a thing** (decision 10). A live investigation gave a host by the
id of its agent, as the alert has it, and by a `host_name` that the alert does not have, so no alert held each pair and
the right answer was `unresolved`. The block `answer` asks for labels copied from one alert
and for no other, and names the parts that a service or a workload needs which raised no alert.
A model did it again with that text in front of it, so step 1 of decision 10 has one exception: beside the id of the
agent, which names a host alone, a label that the alert does not have is passed over. One that it has with another
value still names nothing, and so does a label of no alert for every other kind: `deployment=payments` beside the
namespace of the alert would else be the workload that alerts.

**Added 2026-12-27: the rules of the incident agent and the block `answer` say what `unknown` is for** where nothing is
broken. Decision 8 has it as the answer to a case with no fault, and no text told a model so: it named the job that
ended as it was meant to, and the last change as the suspect. On the evidence of three such investigations the
rules alone changed little, and the definition in the block did; what three real faults were answered stayed.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
