# Tool calling and answer schema, read on 2026-12-23

What the first spike of S8a gave, by the criteria of [CRITERIA.md](../../toolcall/CRITERIA.md), which
were committed first. ADR-052 has what is decided on it.

**These are observations and no release evidence.** The servers name a model by an alias and give no
revision, so conditions 1 to 4 of ADR-027 decision 12 cannot be shown for what was loaded.

| Directory | Server | Model as the server names it | Calls as | Requests | Runs |
|---|---|---|---|---|---|
| `deepseek` | vLLM 0.28.1rc1 | `deepseek-v41-flash` | native | 428 | 48 |
| `qwen` | vLLM 0.1.dev26393+gf247de72b | `qwen4-35b-a3b` | native | 449 | 40 |
| `qwen-text-format` | the same | the same | text | 230 | 48 |

1,107 requests, at most four at a time for each server. None was refused or failed, and no combination
was stopped. The third endpoint, a second server of the first model, refused the
connection on each of four tries over the measurement, and was not measured.

## The bounds

Counts, then the 95 % Wilson interval. A bound that the interval spans is not shown.

| # | Bound | `deepseek` | `qwen` | `qwen-text-format` |
|---|---|---|---|---|
| C1 well-formed calls | low end 95 % | 613 of 614, 99.1 to 100.0: **holds** | 542 of 566, 93.8 to 97.1: **not shown** | 761 of 781, 96.1 to 98.3: holds |
| C2 lost turns | high end 2 % | 0 of 236, to 1.6: **holds** | 0 of 289, to 1.3: **holds** | 3 of 230, 0.4 to 3.8: **not shown** |
| C3 calls with the schema | low end 90 % | 0 of 48, to 7.4: **fails** | 0 of 40, to 8.8: **fails** | |
| C4 adhering last answers | low end 90 % | 96 of 96, from 96.2: **holds** | 80 of 80, from 95.4: **holds** | |
| C5 readable answers by choice | low end 90 % | 47 of 48, 89.1 to 99.6: **not shown** | 37 of 38, 86.5 to 99.5: **not shown** | 4 of 48: fails |
| C6 readable with the schema as text | low end 90 % | 45 of 48, 83.2 to 97.9: **not shown** | 40 of 40, from 91.2: **holds** | |

Runs on one incident are alike, so every true interval is wider than the one printed.

## What stands behind the counts

- **The servers read every native call.** All 1,180 had an offered name and arguments that are one JSON
  object. The 25 that are malformed break the schema of the tool: a required field is missing (15), a
  value is not in the list (4), a number is above its bound (3), a field is unknown (2), a type is wrong
  (1). That is the model and not the format of the call.
- **The text format does not mend that.** 20 of its 781 calls break the schema as well, 13 of them by a
  missing field. The two intervals for C1 overlap, so no difference between the formats is told. It adds
  a failure that the native one did not show: two empty answers and one call that is no JSON. And 41 of
  its 48 runs ended in an empty list of calls in place of an answer.
- **A schema beside the tools ends the investigation before it starts.** In 88 of 88 first requests that
  carried both, the model called nothing and filled in the schema at once, about an incident that it had
  not looked at. Without the schema all 88 runs began with a call. One of the 88 answers was blank space
  up to the bound of 8,192 tokens.
- **What an answer by choice looks like differs.** One model wrote bare JSON in 34 of 38; the other put it
  into a fence in most (16 of 48 bare). The unreadable ones of `deepseek` lack one closing bracket.
- **Refusals by a tool are common.** 74 of 542 well-formed calls of `qwen` and
  33 of 613 of `deepseek` lacked a field that only
  their operation needs, which the schema of ADR-053's one parameter `operation` cannot ask for. The
  next call of that tool was accepted in 67 of 89 and in 31 of 34 cases (after malformed ones too).
- **Two failures of one class on one tool** happened in 15 of 40 runs of `qwen` and 5 of 48 of `deepseek`, all of them calls that
  the tool did not take, on tools that worked.
- **Size of a run**, median and largest, `deepseek` and then `qwen`: steps 5 and 10, 7 and 12 (the ceiling, reached twice); calls 13
  and 22, 14 and 27; input tokens 19,000 and 43,000, 27,000 and 55,000; output tokens 2,800 and 4,700,
  3,100 and 6,500; time 25 s and 42 s, 26 s and 53 s. The last answer took 10 s and at most 22 s. No run
  sent the same call three times. One answer held more than four calls in 27 of 188 and 2 of 251 cases.
- The named cause was the one written for it in 168 of 176 last answers with the schema. That says that the
  incidents are easy, and nothing about accuracy.

`names_the_cause`, `cited` and the spreads are in `summary.json`. The summaries of the two native
combinations were written before the field `tool_call_format` existed.

## The weights

Read on 2026-12-23 at the repositories of the publishers: the licence file and the configuration at the
full commit, no weights.

| Repository | Commit | Licence file | Of note |
|---|---|---|---|
| `deepseek-ai/DeepSeek-V4.1-Flash` | `314113f8a7dadb388215396ba5fbee2c610a04d6` | MIT | |
| `deepseek-ai/DeepSeek-V4.1-Flash-1017` | `08c8657f02291e11b6f6b63e0e16014f8e748518` | MIT | |
| `deepseek-ai/DeepSeek-V4.1-Flash-1214` | `1589ebaad349c28fa53ee02584ff0b48c1728522` | MIT | |
| `Qwen/Qwen4-35B-A3B` | `c93e56b88723044caa5fb44d752795e41f7a0cc8` | Apache-2.0 | Its tokenizer and processor are code that the publisher asks to load; the form without code is for compatibility and may give other tokens |

So the licences of both families would pass L20. Neither may serve as release evidence today. The alias of
the first fits three repositories, and nobody has said which one is loaded, at which commit, in which
quantisation, and from whom. For the second the same is open, and in addition whether its server loads
code of the repository, which condition 4 rules out. The first needs only the statement of its operator;
the second needs that and a server without that code.
