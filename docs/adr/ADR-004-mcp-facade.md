# ADR-004: How an external harness reaches the tools of a run

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.**
- Scope: the way from a loop in an upstream process to the read tools that the kernel offers a
  run, and the plugin `tools-mcp-facade`.
- Blocks: `harness-external` and `tools-mcp-facade` (S8b). A harness in the kernel process calls
  `tools` through its view, and a remote harness uses the callback of ADR-041; neither needs
  this record.
- Related: ADR-003 (the plugin that drives the process), ADR-012 (the instance key), ADR-041
  and ADR-051 (the `tools` callback and the run handle).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`.

## Context

Every read of a run goes through the tool view that `agent-runs` hands to a harness. The view
holds the actor filter, the effects gate, the count of calls, the output cap, the scrub and the
audit row (`00` section 2.1 row 2). A process outside the kernel has to reach that view and not
the tools behind it.

`00` section 9 names two ways: the tools of the run in each request, which the process pauses
on, and an MCP server in front of the view, with the virtual key in a static header. What the
first upstream does with both was read in its source on 2026-12-23 at the pinned tag 0.46.0
(ADR-003): it takes tool definitions with a request and forgets them after it. Its MCP client is
configured at the start of the process and keeps the list of tools that it read then; it sends
fixed headers, and can fill one more from a header of the request that it is serving.

## Decision

1. **The tools of the run travel with each request.** This is the default of
   `harness-external` and the only way in its default mode. The process stops at every tool
   call, the adapter invokes it through the view of the run and sends the result with the next
   request.

2. **`tools-mcp-facade` is the second way, for a harness that cannot take tools in a request.**
   It is a row of the same optional bundle, off when the bundle is installed, and the row config
   of the harness says which way it uses: `tools: request`, the default, or `tools: facade`.

   | | In the request | Through the facade |
   |---|---|---|
   | The offered set | Exact for each request | The process holds the list that it read at its start; the facade refuses what the run does not offer |
   | Steps | The adapter sees each iteration and stops at its boundary | The loop runs on; only calls are seen |
   | Departures added | None | `advisory-steps`, `no-model-steps`, `best-effort-cancel` |
   | What the process must be able to do | Pause on a tool of its client | Speak MCP over Streamable HTTP |

   Both are built at S8b (decided under the owner's delegation of 2026-12-05). The alternative,
   the facade only when a harness needs it, leaves `00` section 2.4 W8 and `08` section 2.2
   short of a plugin that they name.

3. **The facade serves MCP and nothing beside the tools.** Streamable HTTP at `/v1/tools`, on
   the internal listener alone, which no public route reaches. It offers `tools/list` and
   `tools/call`. It has no resources, prompts, sampling, elicitation or roots, and it opens no
   stream of its own towards the client.

4. **The key names the instance, a header names the run, and the lease proves both** (`03`
   A12). The process sends its virtual key as a bearer token in a fixed header, and the run id
   in a second header that it fills from the request of the adapter. The facade looks for a run
   lease with that id that `agent-runs` holds **for that instance**, and takes the tenant and
   the actor from the lease. So a run of another instance, an ended run and a guessed id are
   refused alike, and no argument that a model writes can choose a run or a tenant. With no
   lease, `tools/call` answers an error, and the key gets nothing from `llm-gateway` either
   (ADR-012).

   Where a process cannot fill a header from a request, the header is absent. The facade then
   takes the one lease of the instance, and `agent-runs` gives such an instance one run at a
   time. Two leases and no header is a refusal and never a guess. What is left to the process
   is to keep its own runs apart: a mix-up inside one instance counts a call on the wrong run
   of the same tenant. The alternative, the lease alone with one run for each instance always,
   closes that and costs every slot but one.

5. **The set is that of the run, checked at the call.** `tools/list` returns the tools that the
   lease offers at that moment. A process that lists at its start has no lease then, so the
   facade answers such a listing with the read tools of the pillars that select this harness, by
   name, description and schema alone, and only while the row of the harness is starting. A call
   outside the set of the run is refused with the text that the view gives, and it is counted
   against the run. The alternative, one tool that takes a name and arguments, hides the schemas
   from the model.

6. **The facade holds no logic of its own.** Each call is `Invoke` on the view of the run, so
   the filter, the caps, the scrub, the step rows and the audit are those of any harness. It
   stores nothing, and a call that outlives its lease is cancelled. An effect other than `read`
   cannot be in a view, and the facade asks `Describe` again and refuses one that says
   otherwise.

7. **The library is the MCP Go SDK**, linked in this plugin and in `tool-mcp` and nowhere else,
   under the exception that `08` L7 records by name. Its licence file and its requirements are
   read at the pin before the first of the two merges, which is `tool-mcp` at S8a.

8. **Proof.** The suite of `harnesses` runs for both values of `tools` at `replay`. The facade
   has cases of its own: a listing with no lease, a call for a tool that the run does not
   offer, a call after the run ended, the run id of another instance, two runs with no header,
   two tenants with two instances, and an argument that names a tenant. The attempt of harness
   section 2.5, an external harness that calls after its run ended, runs against `/v1/llm` and
   `/v1/tools`.

## As built, 2026-12-25 (S8b)

Decided under the owner's delegation of 2026-12-05.

9. **The run is found by `Registry.Leased`** of `harnesses`: the instance of the key, the tenant of its handle, and the run that the header
   `X-Aiops-Run` names. It finds the runs of the process that it is asked in, as the handle of a remote harness does (ADR-051 decision 9),
   so S9b, which splits the roles, has to bring the call to that process.
10. **The dispatcher writes the steps of these calls**, a call before it is made and its result behind it, since the harness does not see them
    first. The harness leaves them out.
11. **The harness is starting** while its row is on for the tenant and has registered nothing. A row of the harness that waits for
    its process is ACTIVE by the kernel, so its state does not say it.
12. **The route asks for `models.use`.** The role of an instance key holds that alone, and the run decides over both surfaces. A permission of its
    own would say nothing that the lease does not.
13. **Each message is a session of its own**, answered as JSON. The server has no way to call the client, and nothing of a run is kept
    between two requests.

## Consequences

- The route `/v1/tools` exists only where the row is enabled, and boot prints it beside
  `/v1/llm`.
- In the facade way an operator gives up exact step counts. Boot and the run record say so,
  through the departures.
- The facade serves no client of a customer. An MCP server for people's own AI clients is
  another item with its own trigger (`00` section 7.3).
