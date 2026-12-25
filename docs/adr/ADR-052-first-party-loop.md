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
