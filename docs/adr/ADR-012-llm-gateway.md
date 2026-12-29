# ADR-012: The LLM gateway: caps, the daily budget, the meter and the key of an external harness

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point that
  was a choice names its options and is decided under that delegation; the mark is not repeated
  on each line. The numbers are initial values and are set again from the first readings of leg
  E. The daily amounts and any paid model are for the owner's review at the release.
- Scope: the question of `00` section 9: what the first release builds of `llm-gateway` (one
  upstream key, the scrub, the meter and the caps of each run, the lease-bound key of an
  external harness, the daily budget with its unit and three price states), what hosted adds,
  and whether the size estimate holds. It settles `03` section 10 A15, A18 and A19 as far as
  they name this record, `09` section 10 A14, and D19 of the delivery record.
- Blocks: `llm-gateway` with the definition `llm` (S8a).
- Related: ADR-051 (the run and its leases), ADR-052 (the initial caps of the loop), ADR-064
  (its note on `llmProviders`, which this record takes over), ADR-027 (the models of a reading),
  ADR-068 decision 4 (verifiers for the auth routes).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`, "delivery" is
  `docs/design/delivery-bundle-2026-11.md`.

## Context

A model call costs money or a place in a queue, carries whatever a tenant's telemetry holds, and
is asked for by a loop that a prompt can steer. So one plugin stands before every model: it
scrubs, counts, refuses and records. `00` section 2.1 row 13 decides that it is ours and embeds
no proxy. `03` section 8.7 gives the order of its checks and leaves open how a budget is taken
from under two runs at once, what a run meets when the money ends in the middle of it, and how
the key of an external harness names a tenant.

`llmProviders` is built, with its suite, `llm-provider-openai-compatible` and
`llm-provider-replay`. `limiter` is built: a lease has a name, an amount, a limit and a flag
`Keep`, which leaves the amount charged when nobody gave the lease back.

## Decisions: the call and the caps

1. **There is one way to a model: the key `llm`, and a run has to be open.** `llm` is
   provider-bound. Its consumers are `agent-runs`, `remote` for the `llm` callback, and from S4b
   the provider of `sidecars` for keys. No other plugin calls a model.

   ```go
   // sdk/def/llm/v0, major 0
   type Gateway interface {
   	// Open takes the budget of a run and returns the run's view of the models. It returns
   	// ErrPaused, ErrSuspended, or *Budget with the moment at which the budget starts again.
   	Open(c *kernel.Context, ctx context.Context, r Run) (View, error)
   }
   type Run struct {
   	ID, Pillar, Kind string
   	Instance         string // the external harness that serves the run; empty in process
   	Caps             Caps   // steps, input tokens, output tokens, the deadline
   	Lowest, Highest  Tier
   }
   type View interface {
   	Stream(ctx context.Context, t Tier, r *Request, out ChunkSink) error
   	Limits(t Tier) (Limits, error) // context and output tokens
   	Close(ctx context.Context) (Totals, error)
   }
   ```

   A `Request` is a `CompletionRequest` of `llmProviders` with no model id: the caller names a
   tier. `agent-runs` wraps the view and hands it to the harness, so the harness sees no more
   than `07` section 4.3 gives it. The alternative, a method that takes a run id with each call,
   would let any holder of the key spend for any run. `Embed` and `Models` of `llmProviders` have no
   consumer in the first release, so `llm` has no method for them; the surface answers the list of
   models itself (decision 13).

2. **The order of the checks is that of `03` section 8.7**, and each refusal has an error of its
   own, since each has another remedy:

   | Check | Error | What the caller does |
   |---|---|---|
   | The run is open | `ErrNoRun` | Nothing: the run ended |
   | `agents-paused` is not set; the tenant is active | `ErrPaused`, `ErrSuspended` | The job snoozes until the switch or the state changes |
   | The tier is in the range of the run | `ErrTier` | A fault of the harness |
   | Steps, tokens, the deadline | `*Cap`, which names the one that is reached | The last request, with no tools |
   | The daily budget | `*Budget`, with the start of the next day | In a run, the last request, with no tools (decision 8); before a run the job snoozes until then |
   | The hook `llm/request`, a gate and then a waterfall | `ErrDenied`, with the row that denied | As the listener says |
   | The scrub, through `pii` | An error of `pii`; nothing is sent | The run fails and is tried again |
   | The provider | `*Overloaded`, `ErrRequest`, or a failure | Decision 4 |

   With no ACTIVE `pii` there is no `llm`: the need is plain, so the consumers are PENDING.

3. **A cap is held before the request leaves.** Steps are counted by the gateway, a request with
   tools at the ceiling is refused, and one without tools is served as the last one. Tool calls are
   counted by the tool set that `agent-runs` gives the harness, which no request of a model passes.

   - *Input tokens* are estimated from the text at one token for each three bytes, rounded up,
     which is above the count of the usual tokenisers for prose and logs. A request whose
     estimate passes what is left of the cap, or the context limit of the model entry, is
     refused. The provider's own count is what is then charged.
   - *Output tokens* are bounded in the request itself: `MaxTokens` is the smallest of what the
     caller asks, what is left of the cap and the output limit of the entry. A stream therefore
     cannot pass the cap.
   - *The deadline* is the smaller of that of the caps and that of the model entry, which is an
     operator value until the probe of P2, as are the two limits and the parallel calls (`09`
     A14).

   The alternatives are a tokeniser for each model, which is a dependency for a number that the
   answer corrects a moment later, and a check after the answer, which lets one request pass the
   cap by any amount.

4. **An overload is tried again only before the first chunk, and briefly.** The gateway waits
   for what the upstream asks, or one, two and four seconds, for at most three tries and ten
   seconds in all, and then passes `*Overloaded` on. The job snoozes and the timeline says so.

   | Option | One full queue of a second |
   |---|---|
   | (a) Pass each refusal on at once | Ends a run in its tenth step, and the restart pays for the first nine again |
   | (b) A short wait in the gateway | Costs a second |
   | (c) A long wait in the gateway | Holds a slot of the tenant while nothing is asked |

   Taken: (b). A stream that broke after its first chunk is an error and is not repeated here,
   since the caller has a part of the answer. No other failure is tried again by the gateway.

5. **What is scrubbed is every string of the request**: the text of each message, the arguments
   of each tool call, the descriptions of the tools, and the string values inside `Params` and
   the answer schema. Names of tools, ids, roles and the keys of a schema are checked against
   closed forms and refused when they do not fit, so they carry no text. An identifier can have
   such a form, as the address of a host has. So a name or a key that the scrub would change is
   refused as well, and the id of a call, which only pairs the call with its result, is replaced in
   both. A string value of a schema is scrubbed once more with the name of its member, since a
   credential is found by it, and each on its own: in the text of a whole schema the quotes before
   an `@` read as part of an address. A number of a schema is read in the same way, and since what
   would take its place is no number, a schema in which the scrub finds one is refused. The answer is not scrubbed, since it was made from scrubbed
   text.

   The scrub has no way back. A model that wants to search for a value that was replaced writes
   the pseudonym into its query and finds nothing. That is the price of a value that never
   leaves, and `tools` says in its result when a value in it was replaced, so the model can see
   why.

6. **A request to the provider carries nothing about the tenant.** No tenant id, run id or user
   goes into a field or a header.

## Decisions: the price, the budget and the meter

7. **A model entry states a price, or the plugin does not start.** The entry is row config:

   ```yaml
   models:
     - alias: default
       tiers: [fast, standard, deep]
       provider: openai-compatible        # the name that a row of llmProviders registered
       model: <id at the upstream>
       price: {inputPerMillion: "0.40", cachedInputPerMillion: "0.10", outputPerMillion: "1.60"}  # USD
       contextTokens: 131072
       outputTokens: 8192
       parallel: 2
       deadline: 15m
   ```

   | State | Written as | Unit of the day |
   |---|---|---|
   | A rate | At least one rate above zero | USD |
   | An explicit zero | `price: 0` | Runs |
   | Absent | No `price`, or a rate left out | None: `Validate` fails and names the entry and the field |

   A left-out rate is not read as zero, since that is the mistake the third state exists for.
   Rates are decimal strings and are counted in millionths of a dollar, so no sum is a float.
   Two entries of different units are refused: a day has one budget. A site that wants a free
   model for one tier and a paid one for another waits for the routing by tier of hosted. Each
   tier has one entry, and with one entry it serves all three.

8. **The daily budget is a lease of `limiter`, and it is taken so that a run that has started can
   always answer.** The name of the lease holds the unit and the day in UTC, so nothing resets
   it. The amount for a day is that of `TenantLimits`; a tenant with none has the default of the
   row: 100 runs, or 20 USD.

   | Unit | At `Open` | At each request | At `Close` |
   |---|---|---|---|
   | Runs | One run, with `Keep` | Nothing | Nothing: the run stays counted |
   | USD | The price of one last request at the context limit of the entry, held for the life of the run | The highest price that this request can have, with `Keep`, given back down to what it cost | What was held for the last request and was not used |

   In runs a run is counted once, when it is opened, so the budget never cuts one that has
   started (`03` A15). A run that a crash ended and that starts again is counted again: it asks
   the model again.

   In USD each request is a lease of its own, so the amount that a day may spend is never passed,
   by two runs at once either. When the day is spent in the middle of a run, the next request is
   refused, and the run answers with the last request that was paid for at its start: it ends
   `incomplete`, with an answer. A crash leaves the highest price of the one request in flight
   charged, which errs to the safe side. So does a request that a model may have and of which no
   count came, as when the caller left before the first chunk: the model may bill for all that it
   was allowed. One that no model took, as while the upstream is away or refuses the key, costs
   nothing.

   | Option for USD | Two runs at once | The money ends inside a run |
   |---|---|---|
   | (a) Add the cost after each answer, and refuse once the sum is over | Pass the amount by what is in flight | The run is cut with no answer |
   | (b) Reserve the caps of the whole run at `Open` | Safe | Cannot happen; but one long cap keeps most of a day's money locked, and the second run waits for nothing |
   | (c) As above | Safe | The run answers |

   Taken: (c). `agent-runs` takes the slot first and then calls `Open`, so a run that found no
   slot is not counted. Both are given back at the end of the run. When either is refused the job
   snoozes and the timeline names which: until the next day for the budget, for a minute for the
   slot.

9. **The meter writes one row for each call that reached a provider**, in
   `llm_gateway.llm_usage`: tenant, run, the number of the request in it, alias, model as the
   upstream names it, tier, input, cached and output tokens, where the counts came from, the cost
   in millionths of a dollar and the rates it was made with, start, duration, and how it ended. A
   rate that changes later changes no old row.

   The counts come from the usage fields of the provider. Where it gives none, the harness's own
   figure is taken, but never one below the estimate of decision 3, so a harness gains nothing by
   reporting less; the harness in the kernel process reports nothing and has the estimate. Those
   figures count against the token caps. The price table gives the cost of a count of the provider;
   with none the cost is the highest price of the request (decision 8), which no report lowers. A
   count with no input token is none.

   `llm_gateway.llm_budget` keeps one row for each tenant and day: the unit, the amount that held,
   and the moment of the first refusal. It is what the timeline and a report read. The lease alone
   decides, and the row is no second counter.

10. **`llm_usage` is the record of model calls, and the audit chain has no row for each one.** The
    chain gets the acts of a person, where each is done: the command that makes or deletes a key,
    and the generation that changes a price or an amount. A row in the chain for each call would put the longest table of the
    kernel into the one that is sealed and exported. DR-13 in `08` section 3 says "audits every
    model call", and this row is how. No prompt and no answer is in `llm_usage`, in a log or in
    an error: the transcript is that of `agent-runs`.

## Decisions: providers and the surface

11. **`llmProviders` stays as it is built, and this record takes over what ADR-064 noted.** The
    registry has no method that calls a provider, so nothing goes past the gateway. The guard half
    of its suite runs on `llm-gateway` from the commit that adds it, in place of the dispatcher of
    the test distribution. The proto of the definition lands with its mark `contrib` and the
    remote adapter once `tools` has shown a stream through the generator (`07` section 5).

12. **One upstream key for each provider row, a secret of the row.** The row reads it for each
    call under the tenant of the call, so a tenant's own key, which is P2, needs no other path. A
    tenant with no such secret calls with no key, for a server that asks for none. This differs
    from ADR-028 decision 5 on purpose: a model server answers from the request alone, so a call
    without a key shows one tenant nothing of another. What an open server must not have is a
    paid account behind it, and that is the operator's to know.

13. **The HTTP surface is built at S8a and is off.** The harness record puts it beside its first
    consumer in S8b. The exit of S8a asks for a refused call of an external harness after its run
    has ended (`08` section 2.2), and an attempt on a surface that is not there shows nothing. So
    the routes, the key and the refusal are built now, and the plugin that uses them later.

    - `POST /v1/llm/chat/completions` and `GET /v1/llm/models`, on the internal listener alone.
      The base URL that a client is given is `/v1/llm`. The models that it lists are the tiers of
      the run, by the names `fast`, `standard` and `deep`.
    - **The wire formats are a list, and the list has one entry**, chat completions. Another
      format joins by an addition to this record, with the wrapper that needs it, and a vendor
      whose harness speaks that vendor's format alone is then reached by a provider row in the
      same format, with no translation on the way. This is option (a) of D19 in the delivery
      record. No text here says that the surface has one format for ever, or that every vendor is
      behind a proxy.
    - A field that the gateway does not know is refused by its name. Passed on, it would be the
      one part of a request that nobody scrubbed.
    - A refusal by a cap, the budget, the pause or the lease is 403 with a code, since clients try
      a 429 or a 5xx again. 429 with `Retry-After` is for an overload alone.

14. **The key of an external harness names its tenant and works while a run is open.** It is
    `aiops-vk.<tenant>.<43 characters>`, 32 random bytes, stored as its SHA-256 in
    `llm_gateway.llm_virtual_key`, for the reasons of ADR-001. `llm-gateway` registers a verifier
    with `identities`, and `http-server` mints the handle, as for the auth routes (ADR-068
    decision 4). This settles `03` A18 for this key: the alternative, one more mint point, widens
    the binding of `tenantMint`.

    The row of the key holds the run that is open for its instance and a time that `llm-gateway`
    renews while it is. `Open` with an `Instance` writes it and refuses a second run, and `Close`,
    or the end of that time, clears it. So the key names the run, one run at a time, and the check
    holds when the route is on another replica than the run. The step and token counts of such a
    run are kept there too. A key with no open run gets 403, and an unknown one 401.

    **Addition of 2026-12-23, with ADR-003 and ADR-004** (decided under the owner's delegation of
    2026-12-05):
    - `Close`, the deadline and a cancel of the run also end its calls that are in flight on the
      surface, on whichever replica they are (ADR-003 decision 6). The surface is built with this,
      since the first upstream does not stop a model call when its client leaves.
    - An instance has one key and so one run at a time, until the cassette of ADR-003 point 5
      shows two keys side by side. It then has one key for each slot. The rule stays one open run
      for each key, and how `Open` picks a free one is settled with that plugin.

15. **An absent price must not keep a page back** (`03` A19). `llm-gateway` that fails `Validate`
    leaves `llm` with no provider, and the provider of `sidecars` in hosted wants it for the keys.
    It takes `llm` in a sub-fiber of its own: an instance whose manifest asks for no `llm`
    callback starts without a key, and one that does waits. The alternatives are a second key for
    the keys alone, which one plugin would provide in two states, and a gateway that starts with no
    price, which is the silent zero of decision 7. S4b builds it with its test provider.

## What hosted adds

Named here so that nothing of the first release has to be undone, and built at S9b: keys for each
tenant and for each remote instance; requests a minute held for each replica at its share, tokens
a minute and concurrency as leases; a fair share of each provider between tenants; a route by tier
from `llm_gateway.model_route`, and with it entries of different units; a tenant's own upstream
key; and the rotation of keys, two valid at once, as ADR-001 decision 5 has it for an agent. Each
is a check before step 5 of `03` section 8.7, a column or a row, and none changes `Open`, `Stream`
or the units.

Not built in either: a cache of answers, a fallback to another model when one fails, and the
translation between wire formats. The first two change what a run is measured on (ADR-027), and
the third is what the customer's proxy does.

## The size

The question was whether to embed a proxy or to write the budgets here (plugin-architecture
section 5 Q3), and the harness record gives 1.5 engineer-weeks for the caps, the meter and the
keys. What can be checked before the build is what the gateway no longer has to hold:

| Part | Lines, tests left out | State |
|---|---|---|
| The provider contract with its binding and the cassettes | 852 | Built |
| The upstream client with its stream reader | 619 | Built |
| Leases with money, over replicas | In `limiter` | Built |
| The view, the checks, the price, the leases, the meter | 900 | Estimate |
| The surface with its key and verifier | 400 | Estimate |

The two estimates are the provisional caps: `sdk/def/llm/v0` 350, with a fake of 300 and a suite
of 800, and `plugins/llm-gateway` 1,300. So the gateway stays a small plugin, and the estimate of
the record holds for what it names. It did not name the surface, the reservation of decision 8 or
the suite, which are about as much again. A proxy would still need every line of the table but the
client, since none of them knows a run.

## Additions

- **2026-12-23: the gateway and the definition `llm` are built (W14; decisions 1 to 11, 13 and 14).** Where the text above
  did not say how, or could not be built as it is written, this was decided under the owner's delegation of 2026-12-05:
  - *An explicit zero is written as three rates `"0"`.* The config of a row is typed, and a field is a number or a set of
    fields and never either, so `price: 0` does not decode. (a) As stated; (b) a kind of config field that takes both, which
    every reader of a config schema would have to learn for one field. Taken: (a). No price at all, and a rate that is left
    out, stay an error of `Validate` with the name of the entry and of the field.
  - *The hook is two hooks*: the gate `llm/request` and the waterfall `llm/route`, both signed. A hook has one name and one
    kind. A listener reads the run, the tier, whether there are tools and the two counts, and no text, since the scrub comes
    after it. A tier outside the range of the run is `ErrTier`, and another one passes the caps and the price of its own model.
  - *`llm` makes and drops the keys*: `MakeKey` and `DropKey` of `Gateway`, for the command of decision 10 and the provider of
    `sidecars` of decision 1. A new key ends the run that is open under the one before. No command calls them yet: it comes
    with the plugin that uses a key.
  - *What a key may do is a binding.* `http-server` asks `authz` for the permission of each route (ADR-066, the addition on P04), and
    the subject of a key, `llm-gateway#<instance>`, is no person whom an administrator binds. So the two routes ask for `models.use`,
    a new role `harness` holds that alone, and `MakeKey` puts the binding of the instance and `DropKey` deletes it, each with its
    audit record. (a) As stated; (b) `chat.ask`, whose role `operator` would let the process of a harness apply a remediation; (c) a route with
    no permission, which `http` refuses. Taken: (a).
  - *The harness's own figure* reaches the meter by `Report` of the view, with the number of the request. `agent-runs` calls it
    with what a harness says in its steps; the harness has `Stream` and `Limits` alone.
  - *The verifier reads the row of a key under the handle of the tenant that the key names*, as ADR-068 decision 2 has it, so
    `tenantMint` lists `aiops/llm-gateway`. `http-server` still mints for the handler, and the gateway hands no handle on.
    (a) As stated; (b) `llm_virtual_key` as a platform table, which takes row-level security off the hash of every key and
    puts `platformSql` on the role that serves the route. Taken: (a), for the reasons of ADR-068.
  - *The highest price of a request* counts a token for each byte of its text and an allowance for the template of the model,
    up to the context limit, since three bytes for a token is an estimate and no bound. What a provider counts above that is
    charged all the same.
  - *The last request changes its lease.* What is held for it is no `Keep` lease, so that a crash gives it back. When it is
    used, its price is first charged with `Keep` and then the held amount is given back, so a crash in between errs to the safe
    side, and the day refuses a little early for that moment.
  - *A row of `llm_usage` is written before the request leaves*, in flight and at its highest price, and is made true at the
    end. So no call goes unrecorded when the database is away, and what a crash leaves in the row is what it leaves charged.
    A refusal or an overload before the first chunk costs nothing, and neither does a request of which the provider says that no model took it, `ErrUntaken`: no
    connection, no key, or a 401, 402, 403 or redirect. Such a fault inside a stream that has begun is none of those, since the model was at work. An outage would else spend the day of each tenant that asks. Another request with no figure, as after a
    timeout, a broken line or a 5xx, costs its highest price. (a) As stated; (b) the
    estimate, as this record had it until 2026-12-24, with which calls that are cancelled early pass the day without bound; (c) the highest price until a `Report`
    lowers it, which takes the word of a harness for what a model bills. Taken: (a), decided under the owner's delegation of 2026-12-05.
  - *What is no failure of the model* is that of a caller that takes no more chunks: it opens no breaker.
  - *The counts of a run whose key was dropped or made again* are summed from its rows of `llm_usage`, so `Close` still returns them.
  - *A model that has all its parallel calls* counts as overloaded for one more, with the wait of decision 4.
  - *The amount of a day* is `ModelBudget` of the tenant's `Limits`, by unit.
  - *Size.* The definition has 470 lines, its fake 460 and its suite 640, and the row with the surface 2,110, comments
    included. The estimates above left out the comments, the counts that a run of an instance keeps in its row, and `Report`.
    The provisional caps are 600 (520 lines since the scrub reads the numbers of a schema), 500, 800 and 2,300.
- **2026-12-24: the row of the release has a stand-in for a model (S8a; decision 7).** `aiops-base` has the row `llm-gateway`
  beside `tools`, `agent-runs`, `ask-api` and the default harness. A row with no model does not start, and check 8 of the gate refuses a
  bundle that disables the only provider of a bound key. So the config of the release has one entry, `default`, whose provider,
  `unset`, no row registers and whose three rates are `"0"`. Decided under the owner's delegation of 2026-12-05.
  (a) As stated; (b) no config, with which the row fails at each start of a site that has no model yet; (c) the row in
  no bundle, so that a site inserts it, which `00` section 4.4 does not have. Taken: (a). It is no silent zero: a patch replaces
  the whole config of a row, so a site that names its model states the price with it, or the row does not start.
  `aiops-base` has the row `llm-provider-openai-compatible` beside it, disabled, since nobody can guess the address of a server: the same
  patch enables it and gives it `baseURL`. `aiops-dev` does so for a server on the developer's machine, `http://localhost:8000/v1`, and a model
  of the name `local` at no cost, and holds `llm-provider-replay`, disabled until the developer names the recordings.

- **2026-12-24: the callbacks of `llm` are built, for a harness in a process of its own (S8a; decisions 1 and 11).** They are
  `Limits`, `Stream`, `Next` and `Stop`, each with the run handle of ADR-051 decision 9, and no field of them names a run, a tenant, a model
  or a provider. Decided under the owner's delegation of 2026-12-05:
  - *A stream crosses as callbacks that take its parts.* A callback is one message and one `Result` (ADR-041 decision 8), and an
    answer comes in parts. (a) `Stream` begins the answer and returns, `Next` waits for a part and returns all that are there, and
    `Stop` ends it; (b) one callback with the whole answer, which shows no part before the last and cannot be given up; (c) a message
    of the session with more than one `Result`, which changes the protocol in every SDK for one definition. Taken: (a). The proxy holds
    64 parts that nobody asked for, and then the model waits, and at most 16 answers of a run at once.
  - *What gives an answer up ends it at the model.* `Stop` returns once the model is no longer asked, so the last request of a run
    finds its place. The end of the run ends every answer of it, whatever the harness does.
  - *A refusal crosses as what it is*: `*Cap`, `*Budget` and `*Overloaded` with their fields, and `ErrTier`, `ErrDenied`, `ErrPaused`,
    `ErrSuspended` and `ErrRequest` by name. The words of a provider or of a listener stay in the kernel process, which joins them to
    the result of the run, so a job snoozes for an overload as it does for a harness of this process.
  - *`llm` is `need` alone in `uses`*, since it is provider-bound. A plugin that lists it and serves no run is answered as for a run
    that has ended: the key of an instance is that of the surface (decision 14), and hosted adds one for each remote instance.
  - The mark `contrib` of `llmProviders` waits for its own proto, as decision 11 says.

- **2026-12-24: the refused call that decision 13 builds the surface for is made at the exit of S8a.** `test/policy-bypass/agents`, attempt 7,
  calls the surface of the built binary with the key of an instance: 200 while its run is open, 403 with `no_run` after it, and 401 for a key
  that nobody made. The row that makes the key and opens the run is one of the test distribution, until `harness-external` does (S8b). The
  cell of the failure matrix on an instance that is disabled has the key dropped with its row, and the call in flight ended.

- **2026-12-25: the key of an external harness has its command (decisions 10 and 14).** The routes `/v1/admin/harness-keys/{instance}` and the commands
  `harness setup` and `harness revoke` are those of ADR-003 decision 14. The answer has the limits of the model of each tier too, which the process
  compacts by. `Totals.FirstRequest` is the digest of the first request of a run, over its messages, its tools and its schema as they left the gateway
  (ADR-051, `wrapped-prompt`). `KeyIssuer` and `InstanceOf` say by the subject of a caller which instance it is.
- **2026-12-25: a key has a record of its own in the chain (decision 10).** `llm-gateway` writes `llm_key.made` and `llm_key.deleted`, with
  the instance as the object and nothing of the key, in the transaction that writes or deletes it. The record of the binding, which the
  addition of 2026-12-23 took for that of the key, is written once: a key that was made anew voided the one before and ended its run, and
  the chain did not say so. (a) As stated; (b) a record of the binding at each `PutBinding`, which says something that did not happen. Taken: (a),
  decided under the owner's delegation of 2026-12-05.

- **2026-12-26: the start of a stream** (decisions 4 and 8). Decided under the owner's delegation of 2026-12-05.
  The first upstream event that is not a fault counts even where it says nothing visible. A later fault, an overload
  included, is a broken stream: the request stays charged and is not tried again. A fault at the first event keeps its kind.

- **2026-12-29: the key of the upstream may stand in the row config** (decision 12). Decided under the owner's delegation of 2026-12-05.
  A site that gets its secrets from outside mounts the key as a file, and `key: "${file:...}"` of the provider row takes it (ADR-005
  decision 25). It is the key of every tenant of the process, as the upstream is, and what each may spend is held by its own budget as before.
  With it the row does not read the secret of the tenant. (a) As stated; (b) the secret first and the file where there is none, by
  which a key that `connect.sh` handed over long ago goes on in place of the one that the operator just changed; (c) for the tenant
  `default` alone, as ADR-028 decision 5 has a store with no credential, where the reason is the data of others, which a model does not
  hold. Taken: (a). A tenant's own key at P2 needs a rule for the two together.

## Consequences

- One tenant can spend at most its amount in a day, whatever runs at once and whatever dies.
- A run always ends in an answer or in a reason, and never in the middle because of money.
- The amount held back for the last request is large for a model with a long context and a high
  price: at the entry of decision 7 it is 0.07 USD. A day with less than that left opens no run,
  and the refusal gives the amount.
- The estimate of three bytes for a token refuses a request a little early for text that a
  tokeniser packs well, and a little late for a script with short tokens, where the provider's
  count then ends the run one request sooner.
- `00` section 2.1 row 13 and `03` section 8.7 stand. `03` A15, A18, A19 and `09` A14 point here.
- D20 of the delivery record, a listener for the model route alone, stays open with its step.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
