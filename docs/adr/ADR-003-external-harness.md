# ADR-003: The optional external harness

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05** for the plugin, its
  modes, its fences and what each reading decides. The readings themselves are the cassettes of
  the spike of S8a at the pinned tag. Until a cassette exists, the column "The source says" of
  the table below is a reading of code and no result, and decision 4 has the plugin run as if
  the answer were no.
- Scope: how a loop that runs in an upstream process serves as a harness: the open points of
  `00` section 9, the plugin that drives the process, and what keeps it inside the harness
  contract.
- Blocks: `harness-external` (S8b). It blocks nothing else: the default harness is
  `harness-native`, and no shipped profile and no release gate needs this plugin (`00` section
  2.4 A, W7 and W8).
- Related: ADR-004 (how the process reaches tools), ADR-012 (the key of an instance), ADR-051
  (the harness contract and its departures).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`; "licence" is
  `docs/design/licence-audit-2026-11.md`.

## Context

The first external harness wraps HolmesGPT at the tag 0.46.0. `08` section 2.2 lists six points
of its behaviour that the design rests on and nobody had seen. Its source was read at that tag
on 2026-12-23: `server.py`, `holmes/core/tool_calling_llm.py`, `holmes/core/llm.py`,
`holmes/core/prompt.py`, `holmes/core/conversations.py`, `holmes/config.py` and
`docs/reference/http-api.md`. Nothing was run.

| # | Open point | The source says | What the cassette shows |
|---|---|---|---|
| 1 | Several paused tool calls in one iteration | One `approval_required` event carries all of them in `pending_frontend_tool_calls`, and the next request carries all results | One iteration with two calls, resumed with both results in the order of the ids |
| 2 | `response_format` on a forced last step | The field goes out with every model request, the last included, and the last one carries no tools. "The last" counts the iterations of **one HTTP request**: the server passes no offset, so each resume starts at zero | A resume with no `frontend_tools` whose answer validates against the schema |
| 3 | Whether closing the stream stops the upstream | The loop has a cancel event and the server passes none. A model request in flight is a blocking call, so it runs to its end | The stream closed during a slow model answer, and the time until the last request of that run |
| 4 | One base URL for every model call | The loop and the compaction of its history use the one entry of the model list that the request names. A second model is called only when `fast_model` is set, and a vendor's own models only with an account of that vendor | A run long enough to compact, with every request seen at one address and egress denied |
| 5 | A virtual key per slot | An entry of the model list has its own `api_key` and `api_base`, and a request picks its entry by name | Two runs at once on two entries, each with its own key |
| 6 | Whether its own prompt sections can be switched off | Each section has a switch in the request, `behavior_controls`, and the variable `ENABLED_PROMPTS` of the server wins over it. Two switches, `scoped_namespaces` and `conversation_link`, are in the code and not in its documentation | The first model request equal, byte for byte, to the persona and the blocks that the kernel built |

## Decision

1. **The plugin is `aiops/harness-external`, in the optional bundle `aiops-harness-external`,
   and its process is the container `harness-sidecar`.** The ids with the name of the upstream
   are working names of the architecture. `08` L13 and T9 give the generic ones until the
   register entry says `suffix-ok`, which waits for the lawyer's answer on Q4. No row config,
   metric or schema names the upstream; the README, the register entry and the NOTICE do.

2. **It is an in-process client of the upstream's HTTP interface** and links nothing of it
   (harness section 6.1). One row drives one instance, at the endpoint that `sidecars` names.
   The operator sets the chart or compose value that starts the unmodified image by digest.
   The release that ships the plugin holds an SBOM of that digest with neither of the two
   proprietary packages of `08` L21.

3. **Two modes, with the default mode as harness section 6.2 has it**: every native toolset
   off, the run's tools in each request. The native mode is an opt-in of the row config, and
   boot and every run say which fences it loses.

4. **What a reading decides** (decided under the owner's delegation of 2026-12-05). Without its
   cassette a point counts as answered by no.

   | # | The cassette agrees | It does not, or it is missing |
   |---|---|---|
   | 1 | Calls of one iteration are answered together | The adapter answers the first call and refuses the others with a text that says to ask again. If the upstream then loses a call id, the default mode is not offered |
   | 2 | The adapter ends a run by itself: decision 5 | The departure `no-answer-schema` is declared, and `agent-runs` appends the schema as text |
   | 3 | The three departures of the default mode stand | `best-effort-cancel` is declared in the default mode too. The source points to this row |
   | 4 | The plugin ships | **The plugin does not ship.** `llm-gateway` is the only model route (`00` section 2.1 row 13), and no departure covers a second one |
   | 5 | One slot for each entry of the model list, up to the parallelism of the endpoint | One run at a time for each instance |
   | 6 | `wrapped-prompt` is no longer declared | It stays, and the run records the digest of the first request |

   The alternative was to declare the departures from the source alone and to record the
   cassettes when the plugin is written. It saves the spike and ships claims that nothing
   tested, which harness section 2.5 rules out: a departure is proven truthful at the level
   `live` alone.

5. **The adapter owns the end of a run.** Because the ceiling of the upstream counts one HTTP
   request, it is no ceiling of a run in pause mode. So the adapter counts the iterations over
   all requests of a run. At the ceiling, or at the deadline less the wrap-up time, it answers
   the calls that are pending with a refusal that names the budget, and sends one more request
   with no tools and with the answer spec. With every native toolset off that request holds no
   tool at all. `max_steps` of the upstream is rendered to the same number, as a second fence.
   (a) That; (b) only the refusals of the tool view and the gateway, which end the run with no
   answer and leave the digest of the step rows. Taken: (a), since harness section 2.2 asks a
   conforming harness for one last request without tools.

6. **The gateway ends what the upstream does not.** When the lease of a run ends, by its
   answer, its deadline or a cancel, `llm-gateway` refuses the next call under the instance key
   and cancels the calls in flight under that run id. So a run that was closed spends no more
   tokens, whatever point 3 shows. The alternative, a restart of the process, would end the
   other slot too.

7. **The rendered settings of the process** (decided under the owner's delegation of
   2026-12-05):
   - `ENABLED_PROMPTS` holds one value, the section that carries the additions to the system
     prompt. The persona travels there. No request can switch another section on;
   - the model list holds one entry for each slot, every one with the address of `/v1/llm` and
     its own virtual key, and nothing else names a model. No `fast_model`, no account of the
     vendor;
   - its own store, its scheduled prompts and its conversation worker stay off;
   - in the default mode every toolset is disabled by name.

   The container has the internal network and no other, so a setting that a new version adds
   finds no way out.

8. **A positive check at each start of the row.** The adapter asks the process for its version
   and its toolsets, and the row fails, with the difference in its reason, when the version is
   not the pinned one, when a toolset is enabled or failed in the default mode, or when the
   list differs from the recorded one in the native mode. It repeats the check before a run
   that follows a reconnect. A count alone would pass a build that renamed a toolset.

9. **Compaction becomes a `Note`.** The upstream summarises its own history when it nears the
   context limit and says so with an event. The adapter turns that event into a `Note` step,
   and the model view gives the process the limits of the tier, so it compacts against the real
   ones. If a cassette shows a compaction with no event, the departure `opaque-context` is
   declared.

10. **Proof.** The cassettes of the six points live in the plugin, with the attribution line and
    the licence text (licence section 2.2). The suite of `harnesses` runs at `replay` on every
    pull request, and at `live` when the pin moves and before a release that ships the plugin.
    Leg F3 replays the steps that it serves. A new tag of the upstream is a new recording of
    all six, and the plugin keeps the old pin until they are read.

## Consequences

- 0.1.0 does not wait for this plugin. If point 4 fails, or if the spike does not run, the
  release has no external harness, leg F3 has one plugin less to replay, and nothing else
  changes.
- ADR-051 gets one fact from this reading that the design did not have: the step ceiling of an
  upstream can restart with each request. A harness that pauses proves its ceiling over a whole
  run, and the suite holds a case for it.
- `llm-gateway` cancels calls in flight by run id (decision 6). ADR-012 has the lease; the
  cancel is built with the HTTP surface, whose first user is this plugin.
- `agent-runs` needs no special case for this harness. Everything above is in the adapter or is
  the fallback of a declared departure.
