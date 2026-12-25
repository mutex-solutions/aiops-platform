# ADR-030: The investigation contract: the first message, the answer and what code does with it

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point that
  was a choice names its options and is decided under that delegation; the mark is not repeated
  on each line. The bounds are initial values, set again from the first readings of leg E
  (ADR-027).
- Scope: the question of `00` section 9: the order and the bounds of the context pack, the schema
  of the RCA, its flags, the lookback of the change candidates, the task kinds and the answer
  spec. It settles `05` A9 and A11 and `09` A1 and, for the footer, A11.
- Blocks: `context-pack` and `rca-contract` (built at S8b); the types of a run that they need from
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

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
