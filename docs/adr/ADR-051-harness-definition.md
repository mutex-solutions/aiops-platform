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

## Additions

- **2026-12-24: the definition `harnesses`, its dispatcher `agent-runs`, `ask-api` and `aiopsctl ask` are built (W16; part
  one).** Where the text above does not say how, or could not be built as it is written, this was decided under the owner's
  delegation of 2026-12-05:
  - *What a dispatcher does with a run is code of the definition.* `Live` holds the two views with their caps, the order of the
    steps and the ids of the results; `Play` is a run from its first message to its verdict; `Choose` is the selection. The
    fake and `agent-runs` differ in the store, the leases and the jobs alone. (a) As stated; (b) each dispatcher has its own,
    and then the test of a consumer runs on other rules than the site. Taken: (a). The suite runs on the row itself.
  - *`Task` gains four fields.* `Question` is what a person asks, which the sketch had no place for: it stands at the end of the
    first message. `Actor` is who asked, for the tools that the run is offered. `Run` is an id that the consumer chooses, and
    `Follows` the run whose conversation goes on: the history of a request is built from the rows, for the same pillar, kind
    and actor alone.
  - *A second `Dispatch` with the id of a run is how a run starts again.* A run that has ended gives its result once more and
    starts nothing; one that failed, that was cancelled, that waited or whose process died starts from its first message, with
    the next number of its attempt. A cancelled one has nothing that is a result: its caller left, as the job of a row that is
    reloaded does, and is there again. Until such a run starts, `Follow` finds the end of the attempt before, so who dispatches
    a run follows it with `FollowOn`. A lease of `limiter` with the id of the run keeps two processes from one run. (a) As stated; (b) a sweep in
    `agent-runs` that starts what a dead process left, which does the work of the job that the consumer has anyway. Taken: (a).
    A run that no job starts again shows as failed once its deadline is over, one that waits too, with what it waited for.
  - *Each write of a run is fenced by its attempt* (added after the review of 2026-12-24). The lease alone does not keep two
    processes from one run: that of a holder which hangs ends, and nothing tells the holder. So the transaction of a step, of the
    first message, of a wait and of an end begins with a write that finds the run only at the attempt and in the state that the
    writer knows. Where it finds none, the attempt ends with `ErrEnded` and changes nothing. A `Dispatch` of the `api` role holds
    the row in the same way and reads again where the worker was faster.
  - *What ends by itself is a typed error, `Wait`*, with the reason, what it is about and how long a job snoozes: the pause, a
    tenant that is not active, no slot, the budget, the default harness, a row that the run needs, an overloaded model, a harness
    whose breaker is open or that is leaving, one whose places are all held by runs that it did not return from, and a run that goes
    on in another place. A run takes its place at the harness, or is the trial of its breaker, before a slot and the budget are
    taken, and keeps that place until its call, so a run that is withheld has no attempt, also where several wait for the end of one
    rest. A harness that begins to unload between the two costs the run an attempt. What the models refuse is no failure of the harness and opens no breaker.
  - *`Registry` gains `Get`, `Follow` and `Views`.* `Follow` gives the steps of a run as they are written and is how a step is
    forwarded, to whatever process asks. `Views` gives the proxy of a remote harness the two views for the secret of the handle
    (decision 9). A process that follows a run of another one reads its rows once a second: `03` section 10 A24 (3) has the
    doorbell of the outbox for it, which no definition gives to a plugin. S9b settles it with the split of the roles.
  - *The checker says what the answer is to be on `run/answer`*, asked once before the run, with no reason for its end. (a) As
    stated; (b) a hook of its own, which is one more name for one listener. Taken: (a). The hook hears of a run with no answer
    too, since ADR-030 decision 13 has a flag for it. An answer whose check failed is not handed on: the run has failed.
  - *`run/first-message` runs once for each audience of the tenant*, and the blocks are put in the order of the stages after
    it. Rows of the tree of a tenant and of an installed artifact have the stage `extra` alone, and its bounds are held by the
    dispatcher. The remote form of the hook waits for the raw mark of ADR-066 decision 7.
  - *A second turn has what the first one left*: the caps less what was used, and its requests go on in the count of the run. Where
    it ends with no answer, that of the first stands with its verdict, and where no request is left there is no second turn.
  - *Which row builds and which checks is a name in the payload*, `By`, and `Names` compares it with the row of the listener.
    `agent-runs` starts no run while a named row, or the group of the pillar, is not ACTIVE. A row that is off for the tenant is
    none for its runs, since the hooks leave it out: (a) the run waits for it as for one that is not ACTIVE, and says for which;
    (b) it goes on, and a flag says that nobody checked the answer, which each reader of an answer would have to know. Taken: (a).
    It is looked at when a run starts.
  - *What the pillar group says is the config of its row*, beside its children (`05` section 2.3; A13), and `composition` shows it
    as `Row.Config` for group rows alone. The row format had only the form in which the config is the list of the children (`07`
    section 7.1). Now `group` may be that list, and `config` is then data: a map with no reference, which a patch replaces and
    which restarts nothing. (a) As stated; (b) the pillars in the config of `agent-runs`, which every reader of a pillar would
    then have to read there, and a bundle of a pillar could not bring. Taken: (a).
  - *The persona and the rules are the text itself, or the name of a file of `content`*, such as `personas/incident.md`, since
    2026-12-24 (ADR-053 decision 34). The dispatcher reads the files as the run starts and hands the harness their texts. It waits
    with the reason "a text of the pillar cannot be read" while nothing provides `content` or the file cannot be read, and refuses the task
    for a name that no file has, since a run whose persona is the name of a file would seem to work.
  - *The caps of a run are `RunBudgets` of the limits of a tenant*, by `<pillar>/<kind>` and with one default, and
    `tenant-directory` reads them from its config as it reads the job rates. A cap that is absent has the initial value of
    ADR-052 decision 12. `Budget.USD` is nil: nobody states the price of a run before it.
  - *The alias of the model is in `llm.Limits`*, which the dispatcher writes into the step of a request and into the run. It
    names the entry of the row config and no id at an upstream.
  - *The dispatcher corrects the stream where it knows better*: the result of a call has the tool, the status, the text and the
    reference of the call itself, and an answer that says it was done has the cap that a view had refused by.
  - *The whole text of a result that is cut is a row of `agent_runs.run_artifact`*, in the commit of its step.
  - *The refusal of decision 10* reads the name of the registry from `launch.Fenced`, since `boot` knows no word of the domain.
    `plugin check` has the same test in its step 1, with that on the secrets; the check of an index has the gate and the
    latter. As no departure has a fallback yet, no secret is explained, and each is refused.
  - *`ask-api` answers with a stream of events*, and shows a run to the person who asked it alone, since what it read is what
    that person may. A client that leaves cancels a run of its own process (no longer: the addition of 2026-12-29). One that stops to read has thirty seconds for an event,
    and one second once the row leaves, since the stream holds the row.
  - *`aiopsctl ask` is a command of every `aiopsctl`*: its row is in `aiops-cli`, as `ask-api` is a row of every server profile,
    and with it `dialer-guarded`, which leaves `aiops-stack-cli`. (a) As stated; (b) a companion bundle, which would have to
    bring the dialer a second time beside `aiops-stack-cli`. Taken: (a). It prints below the answer what the answer cites.
  - *The mark `contrib`* joins with the adapter that carries a stream: the addition below has it.
  - *Boot prints the departures* where a harness registers, in the log of the row. There are none to show in `plugin list`
    before the first fallback, as `Want` is refused on a provider-bound key; how `plugin-inventory` gets them is for that
    step.
  - *`Request` gains `Loop` and `Audience`* with the first-party loop: what the pillar group says of its loop, and whom the hooks of a
    harness in this process reach. ADR-052, the addition of 2026-12-24, has why.
  - *Caps of the packages*, each provisional: the definition 1,700 lines, its fake 800 and its suite 1,500 (1,600 since 2026-12-25, for the case of a run that begins again); `agent-runs` 1,200,
    `ask-api` 400 and `command-ask` 450.

- **2026-12-24: a harness runs in a process of its own (W17; decisions 9, 10 and 14).** `harnesses` is `contrib`, `llm` is
  `callback` and `tools` is `both` (ADR-048, the note of 2026-12-24). ADR-041 decision 35 has the wire in its addition of this date.
  Decided under the owner's delegation of 2026-12-05:
  - *The remote reference harness is `example/harness-remote`*, a loop of one page in `examples/`, where the remote examples of the
    test distribution are. The one `Plugin` value passes the obligations of the suite in process, through the proxy over mutual
    TLS, and in `plugin check` in the runtime remote. It is in no profile. A harness in Python passes the same suite.
  - *A handle is known where its run is served.* Besides `Views`, which says whether the run goes on, the proxy of each instance keeps
    the digests of the handles that it gave, each for as long as the call of the harness lasts. (a) As stated; (b) `Views` alone, with
    which a handle that one plugin told another would open the run to it. Taken: (a). So a callback for a run of another
    instance, and with it of another tenant, for one that has ended, and one with no handle all get the same answer, that of a run that has ended.
    The tenant is that of the run, and no message names one. A harness has no name for its secret.
  - *A step is answered.* `Send` returns once the step is written, in both runtimes, so a tool is never called before the step that
    tells of it is there, and a harness learns of a step that is refused.
  - *What a harness fails with keeps its cause.* The kernel process joins the last error of a view to that of the harness, since the
    instance was not told why: an overload snoozes the job, and `Failure` names what was away.
  - *An instance is third-party code*, so one call of a harness may tell of 4,096 steps and 32 MiB, after which the run fails with
    that reason.
  - *Decision 10 holds as built*: check 7 refuses a remote harness that declares a network, the unit of an instance has none, and the
    callbacks name no model, provider or URL. So the gateway is the one way to a model, with its scrub, its caps and its meter.
  - *`run/first-message` has no remote listener yet.* The listeners that the generator writes are those of gates, and this hook is a
    waterfall. It joins with the first remote plugin that adds a block.

- **2026-12-24: the exit of S8a (decisions 5, 7, 9, 10, 11, 13 and 14).** `docs/design/s8a-report.md` has what was shown and what was not.
  - The obligations half of the suite passes for the fake, `harness-native` and `example/harness-remote` in one case, `TestTheSuiteOnThreeHarnesses`.
  - Decision 7 is held by the cells of the failure matrix on a selected harness that is not ACTIVE, on the built binary.
  - *A harness of tenant scope whose copy has never started* leaves its tenant without the default harness too. `tenants.Table` does not
    know which names such a copy holds, and answers for none of them with the contribution of process scope. The run waits, as decision 7
    has it for a default harness that is not ACTIVE, and the runs of other tenants go on. (a) As stated; (b) the default harness is looked
    up in the process alone, with which a tenant whose own harness has the name of the default one is served by the other one while its copy is
    away. Taken: (a), decided under the owner's delegation of 2026-12-05. A copy that ran once and fails later leaves the default harness
    in reach, and the run goes there.
  - Departures: one that is declared has no fallback, so its harness is refused at registration, and a run that selects it goes to the
    default harness, with the tools that its person may use.

- **2026-12-25: the queue for a slot (decision 6).** `05` section 5.4 has incident runs before chat turns and the higher priority
  first. The priority of a job orders the jobs that are due at one moment, and each run that found no slot slept for a minute of its
  own, so whichever woke first after a slot was free took it, and both slots stood idle meanwhile. Decided under the owner's
  delegation of 2026-12-05:
  - *`agent-runs` keeps the queue*, the table `run_waiting`: the rank of each run that found no slot, since when it waits and until when it
    counts. A run that comes while one before it is there leaves the slot to that one. Between equals the one that has waited longer
    goes first.
  - *`Task.Priority`* is what the consumer says of a run of the kind `investigate`, from 0 to that of a job, and no part of what the run is: the next `Dispatch`
    of the id may have another, no `Record` has one and no harness is told. `casefile` gives 3 for a P1, 2 for a P2 and 1 for the others, as to its jobs.
  - *`Wait.After` goes by the place in the queue*: a second for the first run, and for one behind it as many seconds as there are
    runs before it for each slot, a minute at most.
  - *A question is not in the queue.* It leaves the slot to each run that is there, looks each five seconds, and nobody waits for one: who asked by
    `ask-api` may have left.
  - Options: (a) as stated; (b) the release of a slot wakes the job of the first run, which is a job of another row: `jobs` lets a row move
    its own alone, so each consumer would hear an event and keep a part of the queue; (c) the first run waits inside its attempt and holds a
    worker of the queue for each tenant that has a run waiting; (d) a shorter sleep alone, by which the order stays chance. Taken: (a). What it leaves: up to two
    seconds in which a slot is free, and a run that is cancelled while it waits holds up those behind it for some 15 seconds.
- **2026-12-25: the first external harness, and eight fallbacks (S8b; decision 11, and part two).** `harness-external` is built with no cassette, by
  the column "no" of ADR-003 decision 4. Decided under the owner's delegation of 2026-12-05:
  - *The list of ten stands.* No reading that is foreseen asks for an eleventh (the table of part two). What a cassette shows that nobody foresaw is
    still open, and a departure can join in a minor.
  - *Eight have a fallback now*, `MadeGood`: all but `retains-run-data` and `opaque-context`, which no harness declares. The code is that of the
    definition, so the fake and `agent-runs` do the same, and the guard half of the suite has a case for each.
  - *`Descriptor` gains `Instance` and `Reads`.* The first names the process whose key opens the models, for `instance-key`; the second is what a person
    has to hold to read what the process reads, for `native-reads`.
  - *`instance-key`*: a lease of the instance for each run, and `Open` of `llm` with the instance. An instance with no key has the run wait, and it says so.
  - *`opaque-history`*: `Answer.Opaque` is kept as an artifact of the run. A run that follows it goes to the harness of that name, version and upstream
    or waits for it, and with another version it is refused, since the default harness would answer without the conversation.
  - *`native-reads`*: a question of a person who lacks one of `Reads`, or of nobody, goes to the default harness, as one of a kind that
    the harness has not. (a) As stated; (b) the question is refused, as harness section 6.2 can be read. Taken: (a), since the default harness filters by the person.
  - *`wrapped-prompt` and `no-model-steps`*: `Totals` of `llm` has the digest of the first request, and the result of the run has that and the number of
    the requests. The rows of `llm_usage` are the record of each.
  - *`no-answer-schema`*: the schema is the last block of the first message, a text that is an object is read as the answer, and what the checker asks for once
    more is the repair turn.
  - *A result names the departures of the harness that ran*, so each run of the native mode says that its calls were not gated.
  - *The suite* has a harness say with a `Note` which call of an answer it left, and reads the departures: a case that asks for what a harness has declared that it
    cannot do asks for the fallback in its place.
  - *Check of `capabilities.secrets`*: no departure explains a secret of the row. The key and the credential are those of the process.
  - *`plugin-inventory` has the departures of the harnesses of process scope*, from the registry, once there is one. A copy in the tree of a tenant is no row there,
    so those of `harness-external` are in the log of the row, in the record of each run and in `Registry.Inventory`.
- **2026-12-25: the transcript has each call before it is made, and a cap is no fault of the harness** (the review of the release).
  Decided under the owner's delegation of 2026-12-05:
  - *The tool set of a run serves a call that a `ToolCall` step announced and no other*: the id, the tool and the arguments, as one JSON value.
    Any other is `ErrStep`, asks no tool and counts against no cap. `05` section 5.4 has the step "written before the invoke", and nothing held a
    harness to it: one that sent its answer alone had read, and no step said so. (a) As stated; (b) the dispatcher writes the steps of a call
    that nobody announced, as it does for the calls that come past a harness through `tools-mcp-facade`. Taken: (a), since a harness that says
    one thing and asks another is at fault, and hears it at its first test. (b) stays for the facade, whose harness does not see the calls.
  - *A result counts for the checker once it has a step.* `Check.Results` are those of the transcript, so no citation is of a result that
    nobody can look up.
  - *`NoFault` says what a dispatcher does not count against a harness*: what ends by itself (`Waits`), and a cap that the run has reached.
    Before, a cap counted, and five long questions of one person opened the breaker for the incident runs of the tenant.
  - *The breaker logs that the harness failed, and not its words*, which may repeat what an upstream said of a request (ADR-012 decision 10).
    The run keeps them.
- **2026-12-26: the history of a follow-up says what is of the run** (the second review of the release; decision 8). `History.Own` is how
  many of the last turns are of the run itself, and 1 for a follow-up. A harness that bounds a conversation keeps them, as ADR-052 has it
  in its addition of the same day. The rule that a call needs its `ToolCall` step stands at `ToolSet.Invoke` too, where the author of a
  harness reads it.

- **2026-12-26: what belongs to a run** (decisions 2, 3, 6, 7 and 14). Decided under the owner's delegation of 2026-12-05:
  - *Known limit of the transcript.* A request that reached the provider and broke off can be missing from the steps of the
    native and remote loops. The digest counts those steps, so it can say zero requests. The request is metered in `llm_usage`.
    `Stream` does not return the number assigned at dispatch. The remote answer number is assigned before admission, so it
    cannot distinguish such a failure from a refusal before dispatch.
  - *A read leaves time for the last request.* At the wrap-up the remote loop gives up a read in flight, answers the pending
    calls with timeouts and asks once more without reads. Cancellation of the run itself leaves no last request.
  - *History belongs to the answer that stands.* Only the artifact at the sequence of the last answer of the accepted attempt
    goes to the next question. Where that answer has none, the ordinary texts stand alone. A failed follow-up can leave steps
    after that answer.
  - *A heartbeat is not admission.* Until the run has a row, selection can still end in an HTTP refusal with `Retry-After`.
    The handler renews the write deadline while it waits, without sending an event. If the row unloads while either worker
    of the stream starts, the handler stops following and returns 503.

- **2026-12-29: a question outlives its client, and a run without an answer can be followed** (issues 14, 15 and 16; decision 6 and the
  additions of 2026-12-24 and 2026-12-26). Decided under the owner's delegation of 2026-12-05:
  - *A client that leaves no longer cancels its run.* The rule kept a server from runs that nobody reads. What it cost was more: a question
    takes minutes, and a dropped connection, a proxy or a timeout in a script threw them away. The bounds do not need the client: a run
    has its deadline and its caps, a tenant has two slots and the budget of the day, and a question that finds no slot is refused and not
    kept. (One that a process with no worker role hands over waits as a job, and did so before, with its client or without.) Whoever wants to
    use up the slots could always keep the connections open. (a) The run goes on, `GET` has it, and `DELETE /v1/ask/{run}` or `aiopsctl ask --cancel`
    ends it; (b) as before; (c) the run goes on for some minutes after the client left, a second deadline beside the one of the run. Taken: (a). What it leaves:
    a run that nobody waits for keeps its slot until it ends, five minutes at most with the initial caps, also from an incident.
  - *The client gets the id of its run first.* The route asks each second whether the run has begun and then sends the event `run`, which came with the
    first step or after 15 seconds. A client that leaves before it cancels the run, since nobody could find that one. `aiopsctl ask` prints the id at once.
  - *A cancel is for the person who asked, in the process that works the run.* Where another process works it, `DELETE` answers 409 and the deadline
    ends the run, as before. S9b, which splits the roles, settles that with the doorbell. The run still ends when the row unloads.
  - *A run without an answer is a turn that a question can follow.* `HistoryOf` takes what the run had read in the place of its answer. Only a run
    that has not ended, or that never got its first message, is refused. (a) `Digest` as that turn, which names each query and not what came back, so the model would
    read everything again; (b) the texts of the results in `Digest`, which also goes to notices and into chat; (c) a text of its own, `ReadSoFar`, made from the
    steps when a run is followed, for the model alone. Taken: (c). It has the last 64 results in 16 KiB, each with an even share, since a loop drops a turn
    that has no room in half of the context. It has no ids: those of the next run begin at `r1` again, and an answer would cite another result.
  - *The digest goes to the client as before*, in the event `end`, and `aiopsctl ask` now says below it how to go on.
  - *The budget of a second turn* keeps the time of its last request by the requests of the first one too (ADR-052, the addition of this day).
  - *Caps of the packages*: the definition 2,100 lines and `agent-runs` 1,400.

## Consequences

- `sdk/def/harnesses/v0`, `agent-runs`, `ask-api` and the first-party loop can be built now.
- W7 and W8 of `00` section 2.4 stand: no shipped profile and no release gate needs an external harness.
- `08` section 1.6 names check 7 for the refusal, and ADR-048 decision 16 lists its fields.
- ADR-041 decision 13 gets the layout of the run handle from decision 9.
- `07` section 8.2 has "the answer spec reach the model unchanged"; decisions 1 and 13 say with which
  request.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
