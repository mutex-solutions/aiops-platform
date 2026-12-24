# ADR-051: The harness definition: the contract, its dispatcher and its departures

- Status: **part one is accepted 2026-12-23 under the owner's delegation of 2026-12-05**: what
  no cassette can change. **Part two is open**: whether the list of ten departures is right for an
  external harness waits for the cassettes of the second spike of S8a, which are not recorded. Each
  point of part one that was a choice names its options; the mark is not repeated on each line.
- For the owner at the review of the release: decision 12, a harness that calls the model of a
  vendor itself, which the delivery record puts to the owner by name (D7).
- Scope: the question of `00` section 9 for `harnesses` and `agent-runs`: the contract, the class,
  the selection, the run handle of the callbacks, the check of admission, the departures with their
  fallbacks, and the levels of the suite. It settles `03` section 10 A24 (1) and (2), and R12 of
  `07` for this definition.
- Blocks: `sdk/def/harnesses/v0`, `agent-runs`, `ask-api`, `harness-native` (S8a).
- Related: ADR-052 (the loop and its caps), ADR-030 (the task, the first message, the answer),
  ADR-012 (`llm` and the caps), ADR-003 and ADR-004 (the external harness and its tools), ADR-041
  decision 13 (the callback), ADR-048 decision 16 (what the gate reads).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`, "delivery" is
  `docs/design/delivery-bundle-2026-11.md`; the spikes are in `test/spike/s8a`.

## Context

Every pillar agent runs through one registry, so that any harness and any caller get the same
method, caps and transcript (`00` section 2.1 row 2). Harness section 2 gives the contract as tables
and `07` section 4.3 as a sketch in Go. `08` section 2.2 puts a spike before this record, because
the list of departures was made from behaviour that nobody had seen.

That spike needs the image of an upstream, which has not run. Its criteria, its recorder and its
command are in the repository. What waits for it is small: the contract is ours, the default harness
has no departure, and ADR-003 decision 4 has already said what each reading decides and that a
missing one counts as a no. So this record fixes the contract and leaves the list open, and nothing
of S8a rests on the open part.

## Part one

### The contract

1. **The Go of `07` section 4.3 stands, with four points made exact.**

   - `Kind` is a string that a minor may add to; `investigate` and `ask` are those of `v0`.
     `Task.Trigger` is an opaque reference of the consumer: it is stored on the run and handed to
     the listeners of `run/*` in this process, and nobody reads it here (ADR-030 decision 1).
   - `Model` is the view of `llm` that ADR-012 decision 1 returns, without its `Open` and `Close`:
     `Stream` at a tier and `Limits`. The request holds no model id.
   - `Request.Answer` is what the checker of the kind returned (ADR-030 decision 2). *Unchanged*
     means that the harness neither edits it nor drops it, and it does not mean that it goes with
     every request to the model: ADR-052 decision 4 has the measurement and the rule.
   - `Dispatch` returns the id of the run, the answer or none, `stoppedBy`, and the harness that
     ran with its version. The error is for a run that no harness could be asked for; a run that
     ended badly is a result.

2. **Steps.** `ModelCall`, `ToolCall`, `ToolResult`, `Message`, `Note` and one terminal `Answer`.
   `agent-runs` writes each as a row of `run_step` and then forwards it. A step after the terminal one
   is dropped and counted, and so is one that names another run. Of the results, `agent-runs` gives
   the ids `r1`, `r2` in the order of the calls, on the first line of what the model sees (ADR-030
   decision 3).

3. **A run starts again after a crash because its tools are reads, and the dispatcher checks that.**
   It looks at the effects class of every offered tool when it starts a run again, and a run with
   another class ends as failed. In `v0` the tool set refuses to be built with such a tool, so the
   check cannot fail; it is there for the kind that a later record may add (delivery, row 28).

4. **A consumer may later narrow the tools of one run.** `Task` has no such field now. It would be an
   optional field in a minor, and could only take tools away (delivery, row 38).

### The dispatcher

5. **`harnesses` is bound to `agent-runs`, and its consumers need it on a sub-fiber** (`03` A24 (1)).

   | Option | When `pii` is lost, which unloads `llm` and `tools` |
   |---|---|
   | (a) `casefile` and `chat` declare `Need(harnesses)` on the sub-fiber that holds the handler which dispatches | Incidents open, are notified and paged; the `investigate` jobs snooze |
   | (b) `Need` on the row itself | No incident opens |
   | (c) `agent-runs` stays ACTIVE and holds `llm` and `tools` on a sub-fiber of its own | As (a), but a consumer calls a dispatcher that can do nothing, and each has to know that error |

   Taken: (a). The cell for `pii` in the failure matrix is its test.

6. **What `agent-runs` injects** is `tools`, `llm`, `limiter`, `killSwitches` and `composition`, and a
   harness of ours nothing beyond its registry (`03` A24 (2)). The order of one dispatch is fixed: the
   kill switch, the selection, the slot, `Open` of `llm`, the `run` row, `run/first-message`, `Run`,
   `run/answer`, the leases back. The slot comes before the budget, so a run that found none is not
   counted (ADR-012 decision 8). A24 (3), a run recorded on the api role and worked on the worker
   role, stands as written: `Dispatch` writes the row and a job in one transaction when its process
   has no worker role. The first release has one process, so S9b is what exercises it.

7. **Selection** is the tenant, the pillar, the default, in this order (`05` section 2.5). A selected
   harness that is not ACTIVE is waited for as long as the cold budget of the definition, which is
   sixty seconds (initial value: a run takes minutes), and then the default runs and the timeline
   names both. The fallback is
   for a kind whose tools are all reads (ADR-030 decision 1). It never goes from the default to
   another harness: when the default is not ACTIVE the job snoozes.

8. **The follow-up message of `run/answer` is part of the contract now and has no caller at S8a.** At
   most one for each kind and run. The refusal of a second is code of the dispatcher and not a rule
   for listeners.

### The handle of a remote run

9. **The run handle is 32 random bytes that `agent-runs` keeps in memory beside the run.** ADR-041
   decision 13 leaves its layout to this record.

   | Option | Holds | Costs |
   |---|---|---|
   | (a) Random bytes and a table in the replica that runs the harness | Only a run that is going on here; ends with it | A callback has to come to that replica, which ADR-041 already asks for |
   | (b) A signed text with run, tenant and end | Any replica can check it | A key to keep and to change; a handle that is valid after its run was cancelled |
   | (c) The run id | Nothing | An id is in logs and on the timeline |

   Taken: (a). The kernel compares it in constant time, takes the tenant from the run and never from
   the callback, and answers a handle it does not know as an ended run. It stands in no log, no step
   and no error.

### Admission

10. **Check 7 of the gate carries the refusal** of a `harnesses` contributor that lists `dialer` in its
    `uses` or, when it is remote, declares `capabilities.network`. It is one of the ten, since the gate
    keeps ten (`08` section 1.6), and 7 is the one that reads `uses` against what a plugin may reach.
    From now on it reads `registers`, `capabilities.network` and `runtimes` as well. Check 9 was the
    alternative; it is about tenancy, and a single-tenant site needs this refusal too. It is a rule of
    this definition and not of the protocol or of remote plugins (delivery, row 4).

    `plugin check` and the index lint make the same test, and compare `capabilities.secrets` with the
    declared departures.

### Departures

11. **The mechanism.** `Describe()` lists departures from a closed list, boot prints them and the dump
    shows them. A harness in a shipped profile has none, and a test of the profiles holds that. An
    unknown one fails the registration. The fallback of a departure is built with the first harness
    that declares it, so S8a builds none, and a harness that declares one without a built fallback is
    refused at registration with that reason. The alternative, ten fallbacks now, would be code with no
    caller, tested against a guess.

12. **A harness that calls a model outside the gateway is not admitted** in the community edition, in no
    topology and with no departure (`00` section 7.3; option (a) of D7 in the delivery record). It would
    lose the scrub, the budget, the meter and the kill switch at once. The delivery record asks the
    owner to confirm this before acceptance. It is decided here under the delegation because it is the
    written state, and it is listed for the owner because D7 asks for a person.

### The suite

13. **Two halves, two levels.** The obligations and the guard are those of `07` section 8.2, with the
    fake as a harness that replays steps. Two cases join them:

    - *The ceiling holds over the whole run*, also for a harness that pauses and is resumed. The step
      ceiling of an upstream may count one request of its own (ADR-003).
    - *The answer schema reaches the model unchanged with the last request at the latest*, in place
      of "the answer spec reaches the model unchanged" with the first one (decision 1).

    `replay` runs on every pull request, `live` when the pin of an upstream moves and before a release
    that ships the plugin. Departures are proven at `live` alone. `harness-native` has no upstream, so
    its two levels are one.

14. **The remote reference harness of S8a** is a scripted loop of the test distribution that reaches
    `llm` and `tools` by their callbacks. It proves the handle, the views and the cancel over the wire.
    It is in no profile.

## Part two: open

The ten departures are those of harness section 2.4, and until this part is decided the list is
closed as it stands. What may change it is the second spike of S8a, whose six points and their criteria
are in `test/spike/s8a/cassettes/CRITERIA.md`:

| Point | If the cassette is a no, or while there is none | What could change here |
|---|---|---|
| 1 Several paused calls | The adapter answers one call at a time | Nothing |
| 2 Schema on a forced last step | `no-answer-schema` | Its fallback gets its first caller |
| 3 Closing the stream | `best-effort-cancel` | Nothing: the gateway ends the call (ADR-003 decision 6) |
| 4 One base URL | The plugin does not ship | Nothing: no departure covers it (decision 12) |
| 5 A key for each slot | `instance-key` with one run for each instance | Its fallback allows one run for each key |
| 6 The upstream's own sections | `wrapped-prompt` | Nothing |

So no reading can take a departure of the list out of use, and none that is foreseen needs an
eleventh. What can is behaviour that nobody foresaw: that is why the text wants it seen. The list is
decided when the six cassettes are there, by an addition to this record, before
`harness-external` is built (S8b). A departure can join in a minor of `v0`.

## Consequences

- `sdk/def/harnesses/v0`, `agent-runs`, `ask-api` and the first-party loop can be built now.
- W7 and W8 of `00` section 2.4 stand: no shipped profile and no release gate needs an external harness.
- `08` section 1.6 names check 7 for the refusal, and ADR-048 decision 16 lists its fields.
- ADR-041 decision 13 gets the layout of the run handle from decision 9.
- `07` section 8.2 has "the answer spec reach the model unchanged"; decisions 1 and 13 say with which
  request.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
