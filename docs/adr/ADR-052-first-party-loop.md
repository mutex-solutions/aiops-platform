# ADR-052: The first-party loop: its requests, its rows and its caps

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05, but for decision 3,
  which is open**: whether the loop needs a text format for tool calls. The text wants that decided
  on two model servers and two open-weight models, and what was measured is two models on one server,
  with weights whose revision nobody has stated. Each other point that was a choice names its options;
  the mark is not repeated on each line. The numbers are initial values and are set again from the
  first readings of leg E.
- Scope: the question of `00` section 9 for the loop: `agentLoop`, its two hooks and what a listener
  may change, the four rows, the initial caps, and what the tool-calling spike of S8a decides. The
  reading of principle 6 for a loop in the kernel process is an owner decision (`00` section 2.4 W12)
  and not a matter of this record.
- Blocks: `harness-native`, `loop-budget`, `loop-repeat-guard`, `loop-tool-failures`,
  `loop-compaction` (S8a).
- Related: ADR-051 (the contract), ADR-012 (the model view and the caps it holds), ADR-030 (the
  answer), ADR-053 (the tools), ADR-027 (the weights and the arms).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`. "The spike" is `test/spike/s8a/toolcall`, its bounds
  C1 to C6 are in the `CRITERIA.md` there, and its counts in `test/spike/s8a/results/2026-12-23`.

## Context

`05` section 5.4 has the run as a table and the rows with their numbers. It leaves to a measurement
whether models with weak tool calling need a text format, "not built on a guess". The spike ran a loop
of that table on eight written incidents, through the provider plugin of the product, with 1,107
requests. It answers more than the text asked, because the loop has to do something with the answer
schema that no text settles, and what looks like the plain reading does not work.

What the numbers are worth: both models ran on vLLM; the owner's endpoints name no revision, so by
ADR-027 decision 12 these are observations. The decisions below that rest on them are of a kind that
a later reading can change with no change of a definition, and each says which count it rests on.

## The requests of a run

1. **The loop is the six steps of `05` section 5.4 and harness section 4.1.** The request, the hook
   `loop/pre-step`, the model, the tools, again until an end, the answer. It keeps nothing outside the
   run. Its prefix, the rules, the persona, the tools in the order of their names and the first message,
   has the same bytes in every request of a run, so that a cache of the server can serve it.

2. **The loop checks a call before it is a `ToolCall` step**: the name is offered, and the arguments are
   one JSON object that the parameters of the tool allow. A call that fails is answered with an error
   result that names the field and the rule. In the spike 25 of 1,180 calls failed so, 15 of them by a
   required field that was missing.

   The keywords that the check knows are `type`, `properties`, `required`, `additionalProperties`,
   `items`, `enum`, `minimum`, `maximum`, `pattern` and the annotations. A tool that describes itself
   with another keyword is refused when it registers, since a rule that nobody checks is no rule. The
   validator of `sdk/plugin` has neither `required` nor `enum`, so it is not enough as it is.

3. **Open: a text format for tool calls.** What is measured, on vLLM alone:

   | | First model, native | Second model, native | Second model, text |
   |---|---|---|---|
   | C1, well-formed calls: at least 95 % | 613 of 614: shown | 542 of 566, interval from 93.8 %: not shown | 761 of 781, from 96.1 %: shown |
   | C2, lost turns: at most 2 % | 0 of 236: shown | 0 of 289: shown | 3 of 230, up to 3.8 %: not shown |

   By the letter of the criteria a text format is due for the second model, since it passes C1 where the
   native calls did not. The same criteria say that a difference is told only by intervals that do not
   overlap, and these do; the text format then misses the other bound; and what the native calls got
   wrong is fields of the schema, which a format cannot mend. The server read every native call. So the
   counts give no reason to build it, and they do not close the point either:

   - the second row of the matrix, another model server, is not measured. Ollama is barred (`08` section
     5.4 Q9), and no accelerator is free for the server that ADR-027 decision 13 names. A server that
     reads calls badly is what the format would be for, and none was seen;
   - no cell is evidence while its weights are unpinned.

   **Until it is closed the loop is built with native calls alone**, and the request and the reading of
   calls are one function each in `harness-native`, so that a second format joins with no change of
   `harnesses`, `agentLoop` or a row. The release notes say on which server and models the loop was
   seen to work. What closes the point is the spike in all four cells on weights that meet ADR-027
   decision 12, with the criteria as they stand.

4. **The answer schema goes with the last request and never beside tools.**

   | Option | Measured |
   |---|---|
   | (a) With every request, which is how "sends it on unchanged, also with the last request" can be read (ADR-030 decision 2) | In 88 of 88 first requests the model called no tool and filled in the schema at once, about an incident it had not looked at (C3) |
   | (b) With the one request that has no tools | 176 of 176 answers satisfy the schema (C4) |

   Taken: (b). A server that holds an answer to a schema holds the whole answer to it, and a tool call is
   no such answer. It is a rule of the loop and not only of vLLM: a server that can do both would lose
   nothing by it.

5. **A run ends in one of three ways, and each gives an answer in the schema.**

   | End | What the loop does |
   |---|---|
   | The model answers without a call, and the whole text is one JSON object that satisfies the schema | That is the answer |
   | The model answers without a call, and it is not | One more request, with no tools and with the schema. The text is kept as a `Message` step |
   | The ceiling less one step, the deadline less the wrap-up, `answer-now` | The same request, with the notice to answer now and to name what is missing |

   Without a schema, in a run of the kind `ask`, the text is the answer.

   | Option for an answer by the model's own choice | Costs |
   |---|---|
   | (a) Take the text as it is | One of 48 and one of 38 had no readable answer, and the bound of 90 % is not shown (C5) |
   | (b) Always ask once more | One request for each run, some 10 s in the spike |
   | (c) Ask once more when the text does not satisfy the schema | The same, in 32 of 48 runs of one model and 4 of 38 of the other |

   Taken: (c). It ends as (b) does and leaves a good answer alone. The table of the criteria has (b); the
   bound that it protects is held either way. This request is a step of the run like any other and has
   its place under the ceiling, so it is no repair turn: that stays with `run/answer` and its trigger
   (`00` section 7.3), and C4 gives it no reason. When the last answer does not satisfy the schema
   either, it goes on as it is, and ADR-030 decision 9 reads what it can.

   The bound of output tokens stays on the last request. A model that is held to a schema may write
   blank space for ever, which it did once in the 88 requests of decision 4.

   Added after the review of 2026-12-24. An answer that its server cut, at its bound or by a filter, is no
   answer by the model's own choice: the last request follows. A last one that is cut is given as it is, with
   the reason `output-tokens` or `filtered`. Where the last request is itself more than the model takes at
   once, which the results of two steps can be, the loop shortens results until it fits, the oldest first
   and the pinned ones last, with a note on each, and the reason is `context-tokens`, also where the model
   had ended by itself and the schema of the last request is what finds no room. That is the one
   exception to the rule that nobody shortens the last two steps: a listener still may not.

   | Option for results past the context of the model | |
   |---|---|
   | (a) As above | An answer from what is left, which names itself incomplete, and the transcript has the whole results |
   | (b) A bound on what one step may add, by the context that is left | Cuts each result of a step that would have fitted, before anybody knows what the next request holds |
   | (c) The run ends with no answer, as it was built | The attempts of its job begin from the same first message and may meet it again |

   Taken: (a), under the owner's delegation of 2026-12-05.

6. **Up to four calls of one answer run at the same time, and the others of that answer wait.** None is
   dropped: one model asked for five or six at once in 27 of 188 answers. The cap on calls counts each.

## The hooks

7. **`agentLoop` is the Go of `07` section 4.3 without `FastCall`.** Its only user is the second stage of
   the compaction, which is not in the first release. It joins with that row, in a minor. `harness-native`
   provides the key and owns `loop/pre-step` and `loop/tool-result`. Both are signed and not remote.

8. **A listener can only tighten**, and the loop compares the plan before and after each one: the tools
   are a subset, the notices of others are all there, the directive did not move back, the first
   message, the answer keys and the last two steps are in the view, and the tier is in the range of the
   run. A listener that breaks one of these fails the run with its id. The alternative, to undo its change
   and go on, hides a fault in a row that every run passes.

   `loop/pre-step` has the stages `failures`, `repeat`, `budget` and `compaction`, in this order: what a
   row takes away is gone before the next one counts. `loop/tool-result` has one stage.

9. **Each change is a `Note` step with a closed kind**: `tool-withdrawn`, `notice`, `compacted`,
   `answer-now`, `stopped`. With the rows of the run it gives back what the model saw at each step.

## The rows

10. **The numbers of `05` section 5.4 stand**, with these made exact:

    | Row | Initial values |
    |---|---|
    | `loop-budget` | One notice for each cap at 80 % of the tool calls, the input tokens and the output tokens; `answer-now` at 100 %. The caps leave room for the last request (decision 12) |
    | `loop-repeat-guard` | The same tool with the same arguments, compared after the keys are sorted: a notice at the third, withheld at the fifth. Four steps with no new hash of a result: `answer-now` |
    | `loop-tool-failures` | Two failures of one class: the tool is withdrawn. Decision 11 says what a failure is |
    | `loop-compaction` | Starts at 60 % of the context limit of the tier, by the estimate of ADR-012 decision 3, and takes the oldest results first until 40 % is reached |

    In the spike no run sent the same call three times, so the repeat guard rests on no count.

11. **A failure of a tool is a call that the tool took and could not serve.** Its classes are
    `unavailable`, `timeout` and `failed`. A call that the loop refuses (decision 2), or that the tool refuses
    because a field is missing or past a bound, is a fault of the call.

    | Option | In the spike |
    |---|---|
    | (a) Every error result counts, so two missing fields withdraw a tool | A tool that worked would have been withdrawn in 15 of 40 runs of one model and 5 of 48 of the other |
    | (b) Only failures as above | In none for this reason. The next call of the same tool was accepted in 98 of 123 cases |

    Taken: (b). The sentence of `05` section 5.4, "after two failures of one class a tool is withdrawn",
    stands with this meaning. Faulty calls count against the cap on calls and are what the steps bound.
    So `InvokeResult` has to tell the two apart, which is for the definition `tools`.

## The caps

12. **Initial caps**, one row for each kind and the default of a tenant (`TenantLimits`):

    | Cap | `investigate` | `ask` |
    |---|---|---|
    | Steps, the last request included | 20 | 12 |
    | Tool calls | 50 | 25 |
    | Input tokens, over all requests | 1,000,000 | 400,000 |
    | Output tokens | 40,000 | 16,000 |
    | Deadline | 10 minutes | 5 minutes |
    | Wrap-up | 2 minutes | 1 minute |

    The largest run of the spike had 12 steps, which was its ceiling, 27 calls, 55,000 input and 6,500
    output tokens, and took 53 seconds. The results there were short: a real one may have 32 KiB (ADR-053
    decision 10), some eleven thousand tokens, and is sent again with each later request. That is why the
    input cap is far above what was seen and the others are about twice that. The longest last answer took
    22 seconds, on a fast server; the wrap-up leaves a slow one room. The other option was to have no caps
    until leg E gives numbers, and then the first run that goes round in circles has none.

    A last answer is bounded to 8,192 output tokens or to the output limit of the entry, whichever is
    smaller. The longest seen had 3,072.

## Additions

- **2026-12-24: `agentLoop`, `harness-native` and the four rows are built (W17).** Where the text above does not say how, or
  could not be built as it is written, this was decided under the owner's delegation of 2026-12-05:
  - *A listener joins a hook by a function of the definition*, `OnPreStep` or `OnToolResult`, with no `next`. The kernel
    shows the owner of a waterfall nothing between two listeners, so decision 8 could not name the one that loosens. (a) As
    stated: the dispatch collects the listeners that the audience reaches, and the loop asks one after another in the order of
    the stages, each with a plan of its own, and compares; (b) the plan with methods alone, which cannot loosen but also hides
    from a reviewer that one tried; (c) a check of the whole chain, which knows that a row loosened and not which. Taken: (a).
    The hooks stay waterfalls of the kernel. No listener can keep the ones behind it from being asked, which would be a
    loosening too.
  - *What a loop does around a listener is code of the definition*, `Course`, and the scripted driver of the tests uses it as the
    loop does. The suite runs on both.
  - *The plan holds the whole run*: each call with its arguments, status and hash, every notice, what was used and the caps. So
    a row keeps nothing between two calls, and a process-scope row serves every tenant (`07` section 3.5).
  - *Everything of the history that a listener may change is the text that the model sees of a result*, shorter, outside of the
    last two steps, and the pin that keeps it. It takes out no step: a result is short enough as one line, and a transcript with
    a hole cannot give back what the model saw.
  - *A listener adds one notice for a request* (harness section 4.2). A row with two things to say says the second with the next.
  - *`Why` goes with a directive*, a reason of `harnesses`, since the answer has to say what stopped it. `stop` ends the run with no
    answer, with the digest and the row in its failure.
  - *The words come with the request.* `harness-native` injects nothing beyond its registry (ADR-051 decision 6), so `Request`
    gains `Loop`, the field `loop` of the pillar group, and `Audience`, whom its hooks reach. Under `loop`, `notices` has the
    words of `answer-now`, `budget`, `repeat`, `withheld` and `withdrawn`, with places such as `{tool}`, and the name of a row has what
    the pillar overrides of its config. (a) As stated; (b) default words in the config of the rows, which is prose in a plugin.
    Taken: (a). For a notice with no words the model reads the facts alone, `[budget: cap tool-calls, used 40, limit 50]`: the
    pillars of S8b bring the words. A field that a row does not have fails the run.
  - *The notice of the last request goes with each one that the loop adds*, also behind a text that is no answer yet (decision 5),
    since a chat cannot end with the model. It lists the tools that were withdrawn, for the answer to name.
  - *A run that is offered no tool sends the schema with its first request*, which is its last one, and no notice.
  - *A refused call is a note* of the kind `notice` with the name of the tool: it is no `ToolCall` step (decision 2), and without the
    note no row of the run would say what the model read. It goes back to the model with arguments that are an object and a name
    that a server takes. An id that comes twice in a run is replaced.
  - *The fifth call is made and its result withheld*, by `loop/tool-result`, whose listener replaces what the model sees. (a) As
    stated; (b) the loop does not make the call, for which the plan would need a list of forbidden arguments. Taken: (a): the
    fifth of the same reads costs little, and four steps with nothing new end the run.
  - *A step with refused calls alone has no new hash of a result*, so four of them in a row end a run.
  - *The room of the last request* (decision 10, "the caps leave room") is taken off the caps on tokens before 80 % and 100 % are
    read: in input twice the estimate of the next request, one for it and one for the last; in output the bound of a last answer,
    or a quarter of a cap that is small. The other requests are sent with a bound on their answer that leaves it.
  - *The loop ends a run at the cap on calls itself where no row did before*, so that a pillar without `loop-budget` gets an answer.
    A cap or a budget by which the model view refuses a request with tools leads to the last request in the same way.
  - *A call or a request that is in flight at the wrap-up is given up.* The model reads that the tool did not answer in time.
  - *The loop asks at the tier `standard`* where the range of the run has it, and at the lowest one else. A listener may move it.
  - *The rules stand before the persona* in the system message, as decision 1 lists them.
  - *Caps of the packages*, each provisional: the definition 800 lines (750 until the review of 2026-12-24), its fake 300 and its suite 550; `harness-native` 550 and each
    row 200.
- **2026-12-25: a last request that the cap on input refuses, and a conversation longer than the context** (the review of the
  release; decisions 5 and 10). Decided under the owner's delegation of 2026-12-05:
  - *The last request is made to fit the cap on input as it is made to fit the context.* The room of decision 10 is counted before the
    results of the step are there, so several large ones pass it, and the gateway refused the last request: the run ended with
    no answer. (a) The loop shortens results until the request fits the context and what is left of the cap, the oldest
    first, and the reason stays `input-tokens`; (b) more room, by the most that a step may bring, which with 25 calls of 32 KiB is
    more than half of the default cap. Taken: (a), as for the context.
  - *The oldest turns of a conversation are left out* until the first request, with the schema of the answer, is half of the context
    of the tier. The other half is for the results of the run and the last answer. A `compacted` note of the loop has the number, and the
    model reads it as a notice, `history` with `left-out` among the words of the pillar. Before, a conversation that had grown past the
    context failed at each further question. (a) As stated, in the loop, which alone knows the limits of the tier; (b) a bound in bytes on
    `HistoryOf`, which knows no model; (c) a summary by a model, which is `FastCall` and the second stage of the compaction. Taken: (a). A
    harness in another process gets the 20 turns and bounds them itself.
  - *In a chat a question with no answer loses no history.* A surface keeps the last run that answered, and the next question goes on from that one.
- **2026-12-26: what a conversation, a follow-up and a request that was given up leave of a run** (the second review of the
  release; decision 5 and the addition above). Decided under the owner's delegation of 2026-12-05:
  - *The cap on input bounds the history too.* The first request is at most half of the context and at most a quarter of the cap on input
    that the run has. A tenant with a low cap on a model with a large context had each further question refused, since a last request has
    no result to shorten. (a) A quarter; (b) half, by which `loop-budget`, whose room is twice the next request, asks for the answer
    before the first call of a tool; (c) the cap divided by the steps, which leaves little of a conversation for steps that most
    runs do not make. Taken: (a). With the initial caps the context decides for a model whose context is 200,000 tokens at most
    in a question and 500,000 in an investigation, as the 32,768 that are shipped; above that the cap does. A question that is
    itself above the cap has no answer.
  - *The turns of the run itself stay.* The follow-up of a checker gets the question and the first answer of its run as the last turn
    of the history, and `History.Own` counts such turns, so that a harness leaves out only older ones. (a) As stated; (b) the loop
    keeps the newest turn wherever the context has room for it, which takes from the half that is for results. Taken: (a). Where
    that turn leaves no room, the gateway refuses the follow-up and the first answer stands.
  - *A request that was given up at the wrap-up counts* with its estimate in what the loop has spent, as the gateway keeps it charged.
    Before, the loop saw room for the last request that was not there, shortened nothing, and the run ended with no answer.
  - *Both pillars with runs have words for `history`*, and a test holds the words of the shipped pillars to the notices that
    the loop and its rows say.

- **2026-12-26, second: results that do not fit as one line each, and requests that nobody counted** (the third review of the
  release; decision 5 and the additions above). Decided under the owner's delegation of 2026-12-05:
  - *What does not fit after it is shortened is left out.* One line for each result is still too much where one answer asks for many calls
    under a low cap or in a small context, and the last request was then refused. The loop leaves out calls with their results, and
    what the model said with them, the oldest first and the pinned ones last, until the request fits. The model reads how many in a notice, `results`
    with `left-out` among the words of the pillar, and a `compacted` note has the ids too. (a) As stated; (b) whole steps, which loses all eight
    results of one step where two are too many; (c) the run ends with no answer, against decision 5. Taken: (a). A model whose answer may be longer
    than half of its context counts with half here, since otherwise nothing would be left to answer from. (Half of what the question leaves, since the third addition of this day.)
  - *The loop asks for the answer while the question still has room once more.* A pillar without `loop-budget` could spend the cap on
    requests until not even the question alone fitted, which leaving out results does not mend.
  - *What is promised.* A run has an answer where the cap and the context have room for its question and the notices of the last request. A question above them has none, nor has
    a run whose provider counts more tokens than the estimate of ADR-012 decision 3 by as much as was left.
  - *A follow-up has what the gateway has left for it.* `Live` counts each request of its view as the gateway charges it: by the figure of the
    provider, else by the estimate, and not at all where no model worked on it. The larger of this and of what the steps say counts, since the
    requests of a harness in another process may reach the gateway past the view. Of those that such a harness does not count, the dispatcher knows nothing, and
    the gateway refuses what is too much: the first answer stands. (a) As stated; (b) the estimate as a field of the step, which each
    harness would have to fill in and which the wire would carry; (c) a method of `llm.View` that says what is left, a change of a definition
    for one caller. Taken: (a).
  - *A count of zero is none*, as it was for the gateway: some servers report no token for a request that had some. The loop, `Live` and the fake
    of the gateway took it for a request that costs nothing. The rule is `Usage.Counted` of the definition `llmproviders` now, for all four.

- **2026-12-26, third: the room of the last request, counted in full** (the fourth review of the release; decisions 5, 10 and 12 and
  the additions above). Decided under the owner's delegation of 2026-12-05:
  - *The room that the loop keeps in the cap on input has the notices too*: those that the run has, that of the last answer and `results`, in the
    words of the pillar. With words longer than the tools of the pillar a run could still spend that room. Where a row says something more
    before the last request, `Fit` leaves notices out, after the results and the oldest first, but never that of the last answer; the
    steps keep each one. (a) As stated; (b) the count alone, which cannot know what a row says next; (c) `results` left out
    alone, which is too little where a row says more than that. Taken: (a). So *what is promised* above holds with the notice of the last answer as
    the one that has to find room.
  - *A run whose next request is the last one anyway is not ended by a cap.* With no tool offered, or with the last one withdrawn, a question above
    half of the cap on input, or a ceiling of one step, had the model told to say what is missing and a whole answer marked as cut short. The loop
    and `loop-budget` pass such a run over, for each cap: the one on input, the one on tool calls and the ceiling of steps. So the loop
    reads the ceiling after its rows, which may withdraw the last tool in that very step, and the notice of the last answer names each tool
    that is gone. A row therefore does not see by the directive that the ceiling is reached, and `loop-budget` may add its notice at 80 % before
    the last request, or name another cap that is reached with it. The deadline still counts: at the wrap-up the time is short for any answer.
  - *No request asks for more tokens than its text leaves of the context*, by the estimate. A server that adds `max_tokens` to the prompt refuses the sum, and
    the run failed; the gateway holds the prompt alone to the context. It is so for the last request and for each one before it, and where one
    before it leaves no token at all, the answer is asked for, by `context-tokens`. (a) As stated, in the loop, which can make room; (b) in the gateway, which
    would cut the answer to a few tokens where the loop can shorten results. Taken: (a). The gateway passes on what another caller asks for.
  - *The last request is made to fit before it is sent, and not after a refusal.* It would else go out with a bound of a few tokens where the
    results fill the context. So results are shortened as soon as an answer at its bound has no room behind them: with the 32,768 and 4,096 that
    are shipped, from 28,672 tokens of the last request on. The answer names a cap only where something was shortened or left out.
  - *An answer whose bound is above half of what the question leaves counts with that half*, and no longer with half of the context: behind a long
    question that left the results nothing. The answer gets all that the request then leaves, up to its bound.

- **2026-12-26, fourth: the order of calls at the cap** (decisions 2, 6 and 11). Decided under the owner's delegation of 2026-12-05.
  The loop divides the remaining calls in request order before starting parallel reads. A bad call uses a place too. Each call
  beyond the cap gets a refusal and a note, not an invocation. A follow-up gets no place back for a call refused locally.
  The independent cap at `Invoke` still holds whatever the harness reports.

- **2026-12-29: the time of the last request follows the model** (issue 14; decision 12). Decided under the owner's delegation of 2026-12-05.
  A question on a model that took 30 seconds for a request made 23 good calls and had no answer: the last request, which writes the whole answer, took
  more than the minute that the wrap-up keeps. `Budget.Kept` now says how much is kept: three times the longest request of the run until then, never
  less than the wrap-up, and by itself never more than half of the deadline. The loop reads it after each request.
  The calls of an answer have ten seconds even where that time has come, as far as the wrap-up leaves them: a model whose first request took more than
  half of the run would else answer from nothing.
  - (a) As stated; (b) a longer wrap-up for everybody, which takes the time to read from the models that are fast; (c) a history of the times for each model, over
    all runs, which is state that a process has to keep and that is wrong after each change of the server. Taken: (a). The longest and not the mean, since
    the last request is never the shortest one. Three times, since in the run above it took more than twice as long as the others.
  - What it leaves: the first request is not measured before it ends, and a model that needs more than half of the deadline for one answer has none.
    Such a site raises the deadline in `runBudgets`. The other harnesses keep the wrap-up of the budget, which the contract asks for as the least.
  - *Cap of the package*: `harness-native` 600 lines.

- **2026-12-29, second: the last answer knows its length** (issue 57; decisions 5 and 12). Decided under the owner's delegation of 2026-12-05.
  An answer that reached its bound ended in the middle of a sentence, before the next steps. The bound went to the server and the model did not hear of
  it. The notice `answer-now` now has the place `{tokens}`, and the words of the shipped pillars ask for the cause and the next steps first.
  - *The number* is the least of three: the bound of a last answer, what is left of the cap on output, which the gateway holds, and half of what the
    question leaves of the context, which `Fit` keeps free. So the request never allows less than the model was told, as long as `Fit` finds that room.
  - *What a model reasons counts.* A server counts it as output, so it uses up the same bound, and the provider plugin reads
    that count. The words say so, since nobody knows before how much a model will reason. (a) As stated; (b) a lower number that leaves
    some for it, which is a guess for each model; (c) a higher bound, which a slow model has no time for and which only moves the cut. Taken: (a).
  - *What it leaves*: no server holds a model to the number, so an answer can still be cut, and it says so by `output-tokens` as before. A run that is offered
    no tool still gets no notice. A harness in another process has its own prompt.

## Consequences

- The four rows and the loop can be built now. Nothing in the first release waits for decision 3.
- ADR-030 decision 2 is read with decision 4: *unchanged* is about the schema and not about the request
  it goes with.
- ADR-027 decision 12 asks this record for the two arms of leg E. **They are not named**, because no
  weights are pinned. Two families are candidates by their licence, read at the source: DeepSeek V4.1
  Flash, MIT, and Qwen4 35B A3B, Apache-2.0. The first needs the repository, the commit, the hashes and
  the quantisation from whoever serves it. The second needs these and a server that loads no code of the
  repository (condition 4). They are of two publishers.
- ADR-053's one parameter `operation` for each tool costs a refused call for about one in ten of the
  calls of the spike, since a schema cannot ask for the fields of one operation. The lane that builds the
  tools can say what each operation needs in the refusal, or offer a tool for each operation. This
  record decides neither.
- The provider of ADR-012 has no change: it sends the schema when it is given one.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
