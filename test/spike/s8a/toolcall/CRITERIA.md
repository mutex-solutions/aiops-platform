# Criteria: tool calling and answer-schema adherence

Written on 2026-12-23 and committed before the first completion was asked for. What was known of
the servers then: the list of models and the version that each one answers, and that the third of
the three endpoints refused the connection. A change of this file after the first result is a
section of its own at the end, with its reason; no number above it moves.

## The question

`08` section 2.2: "tool calling and answer-schema adherence on two model servers and two
open-weight models", which "decides whether the loop needs a text-format fallback for tool calls"
(ADR-052). Beside it the loop needs three answers that the texts leave open: with which requests
the answer schema goes, what becomes of a run that the model ends by itself, and whether an answer
needs a repair turn.

## The matrix, and what of it can be measured

The text asks for four cells, two servers by two models.

| | First model | Second model |
|---|---|---|
| vLLM | to measure | to measure |
| A second server | **open** | **open** |

The three endpoints that the project may call run one kind of server, vLLM, in different builds, and
two of them serve one model. Two builds of one server are not two servers. Ollama is barred while Q9
is open (`08` section 5.4), the candidate of ADR-027 decision 13 is not set up, and no accelerator is
free for it. So this run fills at most the first row, and whatever it shows, the second row stays
open.

**The weights.** ADR-027 decision 12 lets a spike use only weights that are pinned to a full commit
whose licence file was read. A server names its model by an alias and gives no revision. Until its
operator states repository, commit and quantisation, a cell is an **observation**: it may shape code
that can still change, it is no evidence for a release, and it does not close the cell.

## What is asked

The path is the product's: the plugin `llm-provider-openai-compatible`, mounted on the kernel, and
its method `Stream`. A request sets the model, the messages, the tools, the answer schema and a bound
of 8,192 output tokens (the example entry of ADR-012 decision 7). It sets no temperature and nothing
that only one server knows, since the loop would not.

**The estate** is synthetic: eight incidents written for this directory, each with alerts, change
candidates and one true cause. Six tools with the names and the operations of ADR-053 answer from
fixed text. The first message has the blocks and the fences of ADR-030 decisions 4, 5 and 7, and the
answer schema is the one of its decision 8, byte for byte.

**A run** is the loop of `05` section 5.4 with no loop row:

| Part | Request | Tools | Schema |
|---|---|---|---|
| `step` | One after the other until the model answers without a tool call, at most 12 | yes | no |
| `final-schema`, twice | The history so far and a notice to answer now | no | yes |
| `final-text`, once | The same | no | no |
| `first-both`, once | The first request of the run | yes | yes |

An answer by the model's own choice is judged and is then left out of the history of the two finals.

One round is the eight incidents. A combination has five rounds, 40 runs, and goes on by whole
rounds to at most ten while it has fewer than 200 tool calls or fewer than 200 `step` answers. Their
number says nothing of their quality, so it may end the run. A combination makes at most 600
requests.

## What is counted

- **A call is well formed** when it names an offered tool and its arguments are one JSON object that
  the parameters of that tool allow: every required field, no unknown one, the types, the
  enumerations, the bounds. That the tool then refuses a call, because an operation lacks a field that
  the schema cannot ask for, is counted beside it and is no malformed call.
- **A turn is lost** when a `step` or `first-both` answer has no tool call and its text is empty, was
  cut at the token bound, or holds a call that the server did not read: a marker of a tool-call format
  (`<tool_call`, `<function=`, `<invoke`, `<|tool`, `<｜tool`, `<｜DSML｜`) or a JSON object with an
  offered tool under `name`. The loop would take that text as the answer of the run.
- **An answer adheres** when its whole text is one JSON object that satisfies the schema.
- **An answer is readable** when the parser of ADR-030 decision 9 finds an object in it that satisfies
  the schema.
- A request that the server refuses, or that fails in transport, is neither: it is an error, is
  listed, and is left out of every rate.

Each rate has its 95 % Wilson interval. Runs on one incident are alike, so the true interval is wider;
a rate that passes with nothing to spare is reported so.

## The bounds, and what each decides

| # | Rate | Bound | Holds in every cell | Fails in a cell |
|---|---|---|---|---|
| C1 | Well-formed calls among calls, at least 200 | Lower end at or above 95 % | With C2: no text-format fallback for that cell | The text format is measured on the same incidents, and is built if it passes C1 where the native one did not |
| C2 | Lost turns among `step` answers | Upper end at or below 2 % | as C1 | as C1 |
| C3 | Answers with a tool call among `first-both` | Lower end at or above 90 % | The schema may go with every request | It goes with the last request alone |
| C4 | Adhering answers among `final-schema` | Lower end at or above 90 % | No repair turn | The repair turn of `00` section 7.3 has its measured reason |
| C5 | Readable answers among those that the model gave by its own choice | Lower end at or above 90 % | That text is the answer of the run | The loop asks once more, with the schema and without tools |
| C6 | Readable answers among `final-text` | Lower end at or above 90 % | The schema as text is enough where a server or a harness has no answer schema (`no-answer-schema`) | That departure needs its repair turn |

"Every cell" means the four of the matrix. While a cell is open, what C1 and C2 decide is written for
the cells that were measured, and the loop is built so that the fallback can be added without a
change of its definition.

An interval that spans its bound has not shown the bound, and counts as a failure. A decision about
the loop is taken from the worst cell, never from a mean over cells.

**Recorded without a bound**: steps, calls, tokens and time of a run; calls of one answer; how often a
run repeats a call with the same arguments; calls that a tool refused and whether the next call of
that tool was accepted; whether cited result ids exist; whether the named cause is the true one. They
give ADR-052 its initial caps. The last one is no measure of accuracy: eight written incidents with
answers in reach are not a case set (ADR-027).

## When it stops

The servers are shared. At most four requests are under way at one endpoint, with five seconds of
pause after each four runs. A combination stops for good at the second overload answer, at the third
error of any other kind, or when the median time of the last 20 requests is above three times that of
the first 20 of the same part. What was measured until then is kept and is marked as stopped. All
combinations together make at most 1,500 requests.

## What is written down

`results/<date>/<combination>/` has `requests.jsonl`, one line for each request with its part, its
verdicts and its counts, and `summary.json` with the rates, the server software and version, the model
as the server names it, and the revision, or that the server gives none. Neither holds an address, a
host name, a key, a path, a prompt or a text of a model. An error is written as its kind.

## Addition of 2026-12-23: the text format

Written while the first two combinations ran, when 9 of the first 239 calls of one of them were
malformed, and before a request in this format was made. No number above moves. The table says that the text format
"is measured on the same incidents" where C1 or C2 fails; this is how.

The requests of `step` carry no tools. The system message ends in the names, the descriptions and the
schemas of the same six tools, and asks for a call as one JSON object, `{"calls": [{"name": ...,
"arguments": {...}}]}`. The results go back as one message of the user. The first object with a list
under `calls` is read, wherever it stands in the text, and each entry is judged as a native call is.
An answer with no such object ends the run, and is a lost turn by the same rule. There are no finals:
C1 and C2 are what is compared. The rounds, the bounds and the stops are those above.

A difference between the two formats is told only by intervals that do not overlap.
