# ADR-068: Scope and working rules of S7 (the telemetry base)

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Every decision
  below that was a choice names its options and is decided under that delegation; the mark is
  not repeated on each line. A legal or licence point takes the written fallback and is listed
  for the owner at the release.
- Scope: roadmap step S7 (`08` section 2.1). It closes the open items that `04` section 9
  leaves to the S7 tasks, and it confirms or corrects the choices made by the packages of S7
  that were built ahead: the gateway definition and its renderer, the installer and the compose
  file, `fleetTemplates` with its composer, and the six templates. S7 code merges after S5.
- Beside it: ADR-001 (agent secrets), ADR-002 (token life), ADR-025 (identity and labels),
  ADR-053 (the read routes), and the addition of 2026-12-23 to ADR-054 (register, exporter,
  gateway suite).
- Citations: `00` to `09` are the files of `docs/architecture/`; "gap-remotecfg",
  "gap-tenant-gateway" and "gap-ebpf" are the files of that name under `docs/research/`.

## Context

S7 builds `auth` with its two rows, `fleet` with its two rows, `fleet-composer` with six
templates, `gateway-renderer`, `stack-provisioning`, the exporter and the log exporter, the
host installer and the `dev` compose. Its exit (`08` section 2.1): a VM install ships four
signals through the gateway with `X-Scope-OrgID` and appears in inventory; the token endpoint
is measured at 300 requests a second and the figure recorded; the suite of `gateway` is green
against the proxy.

Where each open item of `04` section 9 is settled:

| Item of `04` section 9 | Settled in |
|---|---|
| SHA-256 sign-off; whether the agent reads its secret file again | ADR-001 |
| Token life | ADR-002 |
| The margin of `published_at` | Decision 12 |
| How the profiles writer treats a 503 | Decision 16 |
| Body limits of the traces and profiles routes | Decision 15 |
| The identity and label contract; a machine made from a duplicated image; the reach of a bootstrap token | ADR-025 |
| The closed list of the Query group | ADR-053 |
| `metricsQuery` before S8a | Decision 8 |
| The suite of `gateway` and suite neutrality | Decision 9 |
| Lookups before a tenant is known | Decision 2 |
| `Enrol` in two transactions | Decision 5 |
| The consumers of `tokens` | Decision 6 |
| Which templates are on for a tenant with no `tenants` provider | Decision 7 |
| Roles and injects of `auth` and `fleet` | Decision 6; the placement table of `03` section 9 stands |

## Decisions: tokens and enrolment

1. **S7 builds no hosted form.** No client table, serve cache, batched heartbeat, canary or
   role split, no table `fleet.rollout`, and no `limits` row: each is S9b or P2 (`04` section
   3). Where a decision here is good for one process only, it says so.

2. **A credential names its tenant.** A client id is `<tenant>.<uuid>` and a bootstrap token is
   `aiops-bt.<tenant>.<43 characters>`; a tenant id holds no dot (`00` section 5.1). `auth`
   mints a handle for the tenant that is named, reads that tenant's rows under row-level
   security, and the hash of the secret proves the claim, so a caller who names another tenant
   finds no row that fits its secret.

   | Option | Result |
   |---|---|
   | (a) The credential names the tenant | Every lookup table stays a tenant table; `tenantMint` gains `aiops/auth` |
   | (b) Lookup tables as platform tables | Takes row-level security off the secrets of every tenant and puts `platformSql` on the internet-facing role for each request |
   | (c) One index table from id to tenant, as a platform table | The same key on the edge role, for one more read |

   Taken: (a). A tenant named by the caller is unproven until the hash fits, and nothing is
   written, logged as that tenant or answered before then. An unknown tenant, an unknown id and
   a wrong secret give one answer.

3. **`auth.signing_key` is a platform table, wrapped through `kek`.** The keys are of the cell
   (`04` section 3.3), so `auth` reads them through `platformSql`, and `aiops/auth` joins the
   consumers of that key and of `kek`. The private half is sealed under the reserved tenant id
   `platform` (`00` section 5.1), which no tenant can have. (a) That; (b) a key of `auth`'s own
   in a file, one more secret to keep; (c) the keys as a secret of the tenant `default`, which
   does not exist in hosted. Taken: (a). In one process `platformSql` is there. The edge role
   of hosted has no provider of it (`03` section 9), so S9b decides how that role gets the
   current key. Until then `auth` stays PENDING on an edge role of its own, which is closed.

4. **The auth routes get their handle from verifiers.** `auth-endpoints` registers a verifier
   for the bootstrap token and one for the client credentials with `identities`, and
   `http-server` mints for the handler as for every route. The alternative, `auth-endpoints` as
   a mint point, widens the binding of `tenantMint` by an edge row that parses what strangers
   send. This confirms the assumption of `03` A18 for these routes.

5. **`Enrol` checks, then writes twice.** The order: check the token and count nothing; in the
   transaction of `fleet`, match or create the agent and emit the event of a new one; in the transaction of
   `auth`, count one use under a guarded update and store the hash. For an agent that was matched a third one
   follows, in which `fleet` gives it the facts and the attributes and emits its events (the review of 2026-12-24). A crash after the first
   write leaves an agent with no client: the inventory shows it as never seen, it can do
   nothing, and the rerun matches it where no other active agent has its machine id and name
   (ADR-025 decisions 9 and 11). The use is counted last, so a crash costs no use, and the guard
   keeps `uses` within `max_uses` when fifty hosts arrive together: the loser gets 409. An agent
   row without a client is the one residue of both, and `fleet-sweeper` deletes it after 24
   hours. Where `auth` finds that the matched agent has two lines of secrets, neither of which
   may end, it issues nothing, and the handler asks `fleet` for a new agent and issues for that
   one (ADR-001 decision 5). (a) That; (b) the use counted first, which spends a use
   on each crash; (c) one transaction for both, which `00` section 4.3 forbids to domain
   plugins.

6. **Who may take `tokens`**: `aiops/auth-endpoints`, `aiops/auth-keys`, `aiops/fleet`,
   `aiops/gateway-renderer`, `aiops/fleet-agentapi` (it verifies the forwarded token again),
   `aiops/identity-service-token` (it verifies the service tokens that `auth` mints) and
   `aiops/stack-provisioning` (admin tokens). `aiops/sidecars-kubernetes` (`03` A21),
   `aiops/limits` and `aiops/dashboard-sync` join in P2. `aiops/fleet-sweeper` is the eighth of S7
   (decision 37). Each is an entry of `dist.yaml`, and no other plugin can ask for a token. The definition
   gives the key set of agents and that of administrators by two calls, `JWKS` and `AdminJWKS`,
   since the render refuses a key that is in both (decision 11).

7. **Every tenant has every template until S4b.** The registry has no notion of a tenant that
   switched one off, and `fleet-composer` asks nobody, so `agent render` works with no
   `tenants` provider. The overlay of S4b (`04` A14) brings the question and the guard case "a
   template switched off for a tenant is never called for it".

8. **The deaf check waits for its provider.** `fleet-sweeper` takes `metricsQuery` in a `When`
   sub-fiber. `agent.lapsed` and `agent.recovered` ship at S7; `agent.deaf` starts when S8a
   adds the provider. Building the query row at S7 was the other option of `04` section 9; it
   would pull a dialect definition, its corpus and its credential into S7 for one query.

   Decided under the owner's delegation of 2026-12-05 (2026-12-25): the row is `ACTIVE` before that
   sub-fiber is, and a sweep in between judged with no store. An agent that ships on without a poll
   had lapsed then, and stayed so, since a lapsed one is not asked about again. (a) A sweep waits,
   within its own context, for a provider that the row is taking up; (b) each sweep asks about the
   lapsed ones too, which tells one silence twice and asks the store each minute; (c) no sweep runs
   while there is no provider, and nothing lapses on a site without one. Taken: (a).

   The same day, the rest of it: that wait ends at once while the provider is composed and not
   `ACTIVE`, as at the start of a process. (a) The row asks the committed composition, as
   `identity-service-token` does, by the keys that the catalog says each plugin provides, since
   `metricsQuery` has no plugin that it is bound to. While a provider that is to run here is not
   `ACTIVE`, or admission alone keeps it out, the sweep ends with an error, and the round after it
   sweeps again. A denied row that the catalog does not know, such as one of an installed artifact
   whose bundle did not compose, of which the composition has the id alone, may be the provider and
   holds the sweep up too, as a gate expects its listener (ADR-066 decision 6); (b) the sweep goes on and leaves out the silent agents, which needs a third answer of
   `fleet.Probe`; (c) the first minutes of a process sweep nobody, which is a guess at how long a store
   takes. Taken: (a). A provider that is `ACTIVE` and gives the row nothing is in a realm of its own,
   and holds up no sweep. A store that stays down holds them up until it is repaired or switched off;
   one that is `ACTIVE` and does not answer does not, as before.

**As built, 2026-12-24: `tokens` and `auth`** (each choice decided under the owner's delegation of
2026-12-05):

- **A key stays in the key set until the last service token that it signed has ended.** `04`
  section 3.2 ends a key 16 minutes after the switch, and ADR-002 decision 4 lets a service
  token live for 365 days, so a site would lose its dashboards at the first rotation.

  | Option | Result |
  |---|---|
  | (a) The key that signed a service token is held until its end; it signs nothing meanwhile | A set of a few keys, at most one for each month in which a service token was made. `Drop` still ends every token of the key |
  | (b) A key of its own for service tokens, in the same set | A second rotation, whose old keys have to stay as long all the same |
  | (c) Each rotation makes every service token again | A token that the operator put into a data source by hand cannot be exchanged |

  Taken: (a). `signing_key` gains `held_until`, which `MintService` moves before it gives the
  token.
- **The denylist stands under the reserved id `platform`**, in the table `jti_denylist`, through
  `sql`. Tenant rows, read one tenant after another through the directory, were the plan.
  `List` of `tenants` names the active tenants alone, and a purge takes the rows of its tenant,
  so a denied token of 365 days would be good again when its tenant is suspended or deleted.
  A platform table was the other option: the role that serves the api in hosted has no
  `platformSql`. The row is written first, together with `auth.denylist_changed`, an event of the
  platform, and then the token of the tenant is marked with its audit record. A row leaves the
  list one minute behind the end of its token, which is how long the gateway takes it.
- **A service token is good while its tenant is active and has it.** `Verify` refuses it when the
  tenant is suspended, deleting or purged. The gateway does not ask, so there it ends by the
  denylist or its `exp`. The denylist takes a token while the row of its tenant is there, so one that nobody
  revoked before the purge of its tenant ends there by its `exp` alone, or with the key that signed it. S4b, which brings the purge, has `auth` put
  the live service tokens of the tenant on the list as a step of it, before their rows go. An agent's token is checked with the keys in memory alone, so an agent
  registers during an outage of the database.
- **A database that is silent holds up no check.** Who has keys waits one second for newer ones, and
  not at all while another call reads them, and asks again five seconds after a failure at the
  earliest. So a registration is through before the agent gives up (decisions 33 and 34).
- **`Verify` reads the denylist of a service token first**, as a revocation that was cut off wrote no
  more than that.
- **The keys in memory are ten seconds old at most** while the database answers. A key signs 300
  seconds after its publication at the earliest, so every process knows it by then. After a
  `Drop` another process may sign with the key for those ten seconds; such a token is refused
  at the gateway and the agent asks for the next one. The key before a dropped one signs again
  where the gateway still has it, and has no end until another key is published, so the agents
  get a token at once. With no such key nobody gets one before the next publication.
- **The times of ADR-001 decision 5.** A use is written once a minute at most, so a secret is out
  of use 31 minutes after the last use that is written, and never before the 30. A call of
  `Reissue` that finds both secrets in use changes no secret and is written as a use: without
  that the holder of the older secret could replace a newer one whose holder has already called.
  A `Revoke` that finds no client leaves a mark, so an enrolment that is between its two writes
  gets no secret.
- **The refusals.** An unknown tenant, an unknown id, a wrong, expired or retired secret are one
  answer, `ErrRefused`. That an agent is revoked, or a tenant not active, is said only to who
  holds the secret, and both match `ErrRefused`. An empty list of scopes is refused, and so is a
  list with one scope that the token may not have, instead of a token that lacks it.
- **What a service token may do**: the read scopes of ADR-053 with `rules:read` and
  `alerts:read`, or `metrics:write` alone (`00` section 5.4). Its subject is the name that the
  operator gives.
- **The type of a token** is `aiops-agent+jwt`, `aiops-service+jwt` (ADR-066, the addition on
  P03) or `aiops-admin+jwt`, and `Verify` takes each from a key of its issuer alone.
- **The budgets are counted in the memory of the process**, a host with 5 tokens in 15 minutes
  and 10 at once, a cluster with 4 for each pod and as many at once. `agent_client.over_budget`
  is raised once in 15 minutes for an agent. With several edge replicas each one counts its own.
- **`auth` looks after what ends on the worker role**, at its start and every hour: it raises
  `service_token.expiring` once, 30 days before the end, and deletes rows that have ended.
- **The interface** has, beside the planned one: `CheckClient`, for the verifier of the client
  credentials (decision 4); `Client`, `Retire` and `SetPods`, for the operator's flag of ADR-001
  decision 5 and for the sweeper; `AdminJWKS`; `Issuers`, so that the render and the tokens
  cannot name two; `Rendered`, `List` and `Drop` of the keys. `Deny` is `RevokeService`, by the
  id of a token of the caller's tenant, since nothing else is ever on the list. The rules of the
  two tables of ADR-001 decision 5 and of the keys are functions of the definition, which the
  provider and the fake share.

**As built, 2026-12-24: `auth-endpoints`** (each choice decided under the owner's delegation of
2026-12-05):

- **What gives the subject of a bootstrap token, or of a client, the permission of its routes**: the
  credential itself. ADR-066 (the addition on P04) left this to this step, since every route names a
  permission and `authz` reads the bindings of a subject.

  | Option | Result |
  |---|---|
  | (a) A claim of a verifier may bring a permission that no role holds, `agent.connect`, and `http-server` lets a caller with it through to a route that names it. `identities` refuses a claim with the permission of a role | Two routes, to whoever holds one of the two credentials and to nobody else. No verifier gives what a binding gives |
  | (b) A binding for each bootstrap token and for each agent | 50,000 rows in the directory, written and removed by `fleet` or `auth`, and one read more for each token |
  | (c) A route that asks for an identity alone | Leaves open each route whose author forgot the permission, which ADR-066 refused |
  | (d) `auth-endpoints` as a mint point | Refused in decision 4 |

  Taken: (a). The gate `http/request` is asked as for every route.
- **The key set is for everybody.** `GET /.well-known/jwks.json` has no credential (`04` section 4.1), and
  the only route with none was that of a mint point. The definition of `http` names the one pattern,
  `KeySet` on the edge listener, whose handler runs for whoever asks, under no tenant. (a) That; (b)
  `tenantMint` for the row, which decision 4 refused; (c) a mark that a row puts on its own route,
  with which any row could open one. Taken: (a). The set is read from `auth` once in ten seconds
  whatever number of requests comes, since the flood guard is not on this route.
- **One verifier knows both credentials**, by their form. The subject is
  `aiops-bootstrap#<id of the token>` or `aiops-agent#<client id>`, under names of the row's own that no
  identity provider can have, and neither counts as verified, so none can approve. A bootstrap token that is spent, or used from an address outside its CIDR, passes the
  verifier, for its holder is proven: the handler then answers 409 or 403, which the installer tells
  apart from 401. Its routes write nothing for one.
- **A token request checks its secret twice**, in the verifier and where the token is made: the
  verifier is shown a copy of the request and hands on a claim alone. The figure of S7 at 300
  requests a second measures it as it is.
- **The address** is the last entry of the last `X-Forwarded-For`. Where that is no address, a token
  with a CIDR is refused.
- **The answers of `POST /v1/enrol`**: 400 for a body that no agent can come of, before anything is
  written; 401, 403 and 409 as above, 409 with `Retry-After` for a rotation under way; 413 over
  64 KiB; 503 with `Retry-After` for whatever cannot be told now. Those of `POST /oauth2/token` are
  of RFC 6749 section 5.2, but for a request that no verifier vouches for, which `http-server`
  answers with its own 401. A client sends its secret in the `Authorization` header, never in the body.
- **The package** is the pin of the register entry `agent`, by the architecture and by the family of
  the distribution: a closed list of ids has `rpm`, and every other id `deb`, since derivatives of
  that family are the more numerous; the installer says so where the host has no such tool. A test
  holds version and sums against the register. A cluster gets none, since its chart brings an image.
  Refusing an unknown distribution was the alternative; it refuses an install that would work.
- **The attributes of the request are not stored.** The agent reports them itself at each poll, and
  the server gives those of the token alone (`04` section 2.2).
- **An agent that is revoked while its host enrols gets no secret**, and the answer is 401. The next
  run gets a new agent.

**As built, 2026-12-24: `auth-keys`** (each choice decided under the owner's delegation of
2026-12-05):

- **The rotation is one step, once a minute**, a job of the platform, so `aiops/auth-keys` joins the
  consumers of `platformSql`. A step reads the keys and does what is next: drop, retire, make, ask
  for the render, publish. It keeps nothing, so a step that was cut off is done again by the next
  one. The first step runs as the row starts, and is made again each five seconds of its first
  minute while a key waits for the gateway. (a) That; (b) a job that waits for the read-back, which
  holds a worker for as long as a gateway is away. A site therefore signs its first token the margin,
  five minutes, after its gateway serves the first render.
- **The next key is made when it is due**, 30 days after the publication of the newest one, for the
  edge and for the administrators, and is `next` in the key set from its render to its first
  signature. The margin and the 30 days are config, `margin` with a floor of 300 seconds and
  `every`, so the exit can see a rotation.
- **An emergency is `drop` in the config of the row**, a list of key ids. A change of the config
  mounts the row again, on which its first step drops each key of the list, has the gateway
  rendered without it and makes the next one. The id stays in the patch, which is the record of the
  operator beside that of `auth` in the audit chain. A command was the alternative: it needs a method
  of the management API on the api role, which holds no key of the administrators, and a job from
  there to the worker.
- **A render is asked for until it was asked for**: after a drop, after a key has ended, for a key
  that no render carries, and at the start of the row, since the one before may have ended between
  the drop and the request.
- **A key of a clock that ran ahead does not stop the signing.** The row replaces one whose
  publication is more than the skew in the future. The time of such a key may come while its
  successor signs, and it ends too soon for a token by then. So the signer is the newest of the keys
  that no token would outlive, and a drop has a key sign again only where its successor is dropped.
  (a) That; (b) to end such a key when its successor is published, for which the publication has to
  tell it from one that signed. Taken: (a).

## Decisions: the gateway

9. **The suite holds behaviour that a client or an upstream can see; the state of the proxy is
   the renderer's own test.** `sdk/def/gateway/v0/conformance` names no upstream, so its proxy
   half takes the route table from its caller: `Proxy(t, Table, Start)`. The table that
   `gateway-renderer` gives it is written by hand from `04` section 4.1 and not taken from the
   code under test. Cases that read the version, a refused listener or the counters of the
   proxy are tests of the renderer. The suite runs where the files are made, in the package
   that renders them, because Go keeps an internal package from `test/`; `test/gateway` is not
   created. This ends the open item of `04` section 9 and is recorded in ADR-054 too.

10. **`Published` is true when every ready replica serves the render or a later one.** As first
    written, "every replica reports it", a denylist render between a key and its read-back
    would leave the key unpublished for ever. A later render carries every key that an earlier
    one had unless the key was dropped on purpose, so the promise that no replica lacks the key
    still holds. The order of the renders is in memory: after a restart the first render
    carries every key that was not dropped, and `auth-keys` asks for its version again by the
    `kid`, so no table is needed. No replica ready is false.

11. **Two issuers, two key sets, two listeners.** The key set of agents and the key set of
    administrators are two inputs of the render, and it refuses a key that is in both: with one
    set, whoever holds an agent key could sign an administrator (`00` section 5.4).
    - A token of the admin issuer passes on the internal listener alone, with or without an
      `orgid`, since the paths of a whole cell need none; a pipe is refused there.
    - A pipe on a Query route passes for a token of the edge issuer that also holds the scope
      `admin`. This is how `04` section 4.1 ("admin tokens only") and `00` section 5.4 (the
      admin issuer on the internal listener alone) both hold. Nothing mints such a token in S7.
    - `rules:*` and `alerts:*` are `:read` for GET and `:write` for POST and DELETE.
    - A token for another audience is refused, with 403 by the pinned proxy; the suite asks for
      a refusal and no number.

12. **Files, start and drain.** The files are `bootstrap.json`, `lds.json` and `cds.json`,
    since the proxy reads JSON and the standard library writes it. The proxy starts with the
    arguments that `render.Args` returns: it drains at once, for 300 seconds, and refuses a
    field it does not know. So a connection that is open through a replace may check one more
    request against the old keys and is then closed; the margin between `published_at` and
    `not_before` is therefore at least 300 seconds, which `auth` enforces. New connections take
    a new key within 10 seconds of the replace (`04` section 4.1). The input of a render also
    holds what the plan had not named: the rate of the flood guard, the directory, the id of
    the node, the port of the administration interface, and the certificate of the public
    listener, without which it renders nothing. With ConfigMaps (S8b) the margin is that or the
    measured propagation plus the reload, whichever is longer.

13. **A proxy that finds no file ends, and its supervisor starts it again.** The pinned proxy
    exits when a listener or cluster file is missing at its start, where `04` section 4 had it
    run unready. Nothing is served either way, so it stays closed. The compose file has
    `restart: unless-stopped`; the chart gets it from the Deployment. A file that is there and
    bad leaves the replica unready.

14. **A refused render is found by the read-back.** `04` section 4 alerts on the counters
    `update_rejected` of the proxy, which sit on its administration interface, bound to
    loopback.

    | Option | Finds | Costs |
    |---|---|---|
    | (a) `gateway-renderer` compares the version that each ready replica serves with the last render, and `aiops_gateway_render_unserved_seconds` counts since they differ | A refused file, a file that is no JSON, a write that failed, a mount that did not move, a replica that lost its volume | One read a minute of a route that exists |
    | (b) The counters, through a route of the internal listener to the administration interface | A refused file; a file that is no JSON only by another counter | The first way in to that interface from outside the container |

    Taken: (a). It sees each failure that (b) sees and three that (b) does not. The alert fires
    at five minutes, as the page of `00` section 5.5 does, and the log of the proxy names the
    reason. The administration interface stays on loopback, for a person in the container.

15. **Body limits.** Traces 20 MiB, the default of the OTLP receiver that the pinned traces
    store links; profiles 256 MiB, the default of the pinned profiles store for a whole push,
    which it counts after decompression. Both were read in the sources at the pins. In the
    `dev` compose the stores take at least what the gateway lets through: 100 MiB for metrics,
    100 MiB after decompression for logs, 20 MiB for traces, and 4 MiB for one profile. A push
    that the gateway took is not lost behind it for its size.

16. **The profiles writer retries a 503.** Read on 2026-12-23 in the pinned agent
    (`internal/component/pyroscope/write/write.go`, `shouldRetry`): 408, 429 and every status
    from 500 on are tried again, ten times, with a pause that doubles up to five minutes, from
    memory. So the 503 of a write route is a retry for all four writers. `04` section 2.5 is
    completed; the exit of S7 sees it run in its rotation case.
    **Seen on 2026-12-24.** No write met a 503 while five signing keys turned, so the exit gives one:
    the next write on each of the six write routes was answered 503 with `Retry-After`, and each
    came again, byte for byte, within 13 seconds, that of the profiles writer among them.

17. **Values that no text fixed.** `Retry-After` is 30 seconds on a mapped 503 and 1 second on
    a 429 of the flood guard; a route waits 300 seconds for an answer; the public listener
    takes TLS 1.2 or newer; the access log is JSON on the standard output with the route group,
    the status, the sizes and the tenant, and with no path and no header, so it holds no query
    and no token. The denylist is applied to every route with a token (ADR-002 decision 3). No
    limit on downstream connections is rendered, although the proxy warns of it: the design
    names none, a limit needs the size of the machine, and the flood guard and the bound on
    streams hold the two floods that it names. The chart of S8b sets one from the memory of the
    pod.

18. **The two hops of the gateway stay encrypted.** `02` sections 2.1 and 3 have HTTPS from the
    gateway to `kernel-edge` and from `kernel-worker` to the internal listener. The packages
    built ahead speak plain HTTP on both, since the edge listener of `http-server` has no TLS
    and `04` gives TLS to the public listener only.

    | Option | Result |
    |---|---|
    | (a) TLS on both, as `02` says | Client secrets, bootstrap tokens and admin tokens are on no wire in clear |
    | (b) Plain HTTP, and `02` edited | Weakens what is written, and hosted would have to undo it |
    | (c) Plain HTTP on one host, TLS from S8b | Two forms of one file, and the untested one is the one that matters |

    Taken: (a). It is built with the row `gateway-renderer`, before the exit of S7:
    `http-server` gains `tls: {cert, key}` for its edge listener, the render an authority file
    for the upstream `kernel-edge` and the certificate on the internal listener, and
    `prepare.sh` one more certificate. The proxy suite then dials the internal listener over
    TLS and gives its `kernel-edge` a certificate that the render must check. The hops to the
    four stores stay HTTP, as `02` section 3 has them: the network of `00` section 5.7 is their
    fence.

19. **A renewed certificate is read with the next listener file.** The render changes at least
    once a month, with the signing key, and the proxy reads the certificate files again with
    it, so a certificate renewed 35 days before its end is always in use in time. The
    alternative, a certificate source of its own that the proxy watches, comes with the chart
    of S8b, where a controller renews without telling anybody.

    **As built, 2026-12-23** (decided under the owner's delegation of 2026-12-05):
    - The proxy opens the authority file of `kernel-edge` when that cluster changes, and not
      with the listeners. The render writes the content hash of the listener file into the
      metadata of the cluster, so the two change together and the sentence above holds for all
      three files. The authority as text in the cluster file was the other option; decision 18
      names a file, and the kernel would have to hold what only the gateway checks.
    - A listener file is refused where the authority file cannot be read: the chain of the
      internal listener that no connection matches names it too. Without that the read-back of
      decision 14 would show a new version over a cluster file that was refused. The proxy keeps
      a chain whose bytes stay and opens none of its files, so the version is in the name of that
      chain and each render opens the authority (2026-12-24).
    - The proxy resumes no TLS session with `kernel-edge`, or a certificate that has ended would
      pass until its ticket does. It checks the authority, the end and the host of the address,
      a name or an IP address.
    - The authority of a renewal by `prepare.sh` holds the certificate before it too, so a
      gateway that reads it first still takes the kernel. A kernel that starts on the renewed
      certificate first is refused until the gateway reads the authority, so the script says to
      start both again. It renews with 35 days left, where it had 30, which is less than a month
      and a render.
    - The `dev` site has an authority of its own, `tls/ca.pem`, which signs the certificate of the
      gateway for a year at a time and which each host trusts once (2026-12-24). A render brings a
      renewed certificate into use at any moment, before anybody could carry it to the hosts, and
      `openssl` makes a certificate that signs itself an authority: with the key in its mount the
      gateway could have stood for any site to each enrolled host. (a) As stated: the key of the
      authority is in `ca/`, which no service mounts, and no other certificate is an authority; (b)
      the renewed pair beside the one in use, until an operator who changed every host moves it
      into place, a job for every host each year. Taken: (a). The authority lasts ten years, and has no name
      constraints, since `--edge-host` may name any host later. A run that made an authority says
      that every host has to trust it before the gateway shows a certificate of it. A state that
      lost the key goes on with the certificate that it has, and a new authority in the place of
      one that hosts trust needs `--new-authority`.
    - `http-server` refuses an edge listener with no `tls` on any address but loopback. A plain
      listener that other hosts reach was the alternative, and is what decision 18 ends. The
      kernel reads its own certificate when the row starts.
    - `install.sh` tells `curl` to check the certificate whatever a `.curlrc` of the host says.

**As built, 2026-12-24: the row `gateway-renderer`** (each choice decided under the owner's
delegation of 2026-12-05):

- **The render is a job of the platform**, since one configuration serves the cell. Such a job is
  written in a transaction of `platformSql` (rule 4), so `aiops/gateway-renderer` joins the
  consumers of that key. A job of the tenant `default` was the other option; hosted has no such
  tenant. The row declares no schema, and takes the transaction of the platform role, which only
  carries the enqueue.
- **A request that finds the job running has it run once more.** The unique key keeps one job, and
  it may have read its snapshot before the request came, so an enqueue alone would lose a revoked
  token or a new key. `Render` therefore moves the job to now after it enqueued it; an attempt that
  runs then ends as a snooze and starts again. A key that changes with each run was the other
  option: it lets two renders run at once.
- **The row asks for a render at its start and each minute in which the replicas do not serve the
  last one.** The first brings the routes of a new release, and the second writes a file that was
  lost or that could not be written. A file that has the content of the render is not touched.
- **Before the first signing keys nothing is rendered** and nothing is reported, so the row is
  there before `auth-keys`. Where a listener file is there and a key set is empty, the render is
  an error, since the gateway goes on to take the tokens of a key that was dropped.
- **Each address of a name in `replicas` is a replica**, and `aiops_gateway_render_unserved_seconds`
  counts also while none is ready. An address on which nothing listens is no ready replica. One
  that does not answer, answers with another status, or shows a certificate of another authority or
  host leaves a version unpublished, since nobody knows which keys it has. An address that is in
  the list and silent for good therefore stops the rotation until it is taken off. After five
  minutes the row writes one error with the reason (decision 14).
- **The kernel checks the internal listener by `ca`**, the text of a reference, `gateway-ca` in the
  `dev` compose. `prepare.sh` writes the authority of the site there, which a renewal of the
  certificate leaves as it is. A new authority comes with the one before it, so either side may be
  started first, and the kernel has to start again for it, since it reads the reference when the row
  starts. A run that is cut off while it puts a new authority into its place is ended by the next.
- **The files are at one path on both sides**, `dir`, and hold no secret, so their mode lets the
  proxy run as another user. The defaults of the row are the names and the ports of the `dev`
  compose. The bundle `aiops-stack` has the row (decision 39), and the patch of that compose names
  the authority.

## Decisions: templates and the composer

20. **The interface of `fleetTemplates`** is the one that is built, where the plan had another:
    - `Register(c, Spec, Template)`: the description is a value given once and not a method,
      and `Body` takes a context, since every method of a contribution takes the caller's
      context first;
    - `TierOf` is a function of the definition: it is pure and needs no provider;
    - `Compose` refuses an input that was made for another version of the set (`ErrStale`), or
      its content would be stored under the key of another;
    - the version covers the whole `Spec` of each template, not its content alone, since a
      default, a floor or a field changes the output as well;
    - at the cap a call waits for its place until its deadline, where other registries answer a
      fallback: a configuration has no safe fallback. With the breaker open the composition
      fails (`ErrWithheld`) and the agent keeps what it runs;
    - a features document may say `{"enabled": false}` for a key that has no template here, and
      nothing else for it, so one document serves two sites; `04` section 2.4 refuses only one
      that enables such a key;
    - a member name of an object field that needs an escape is refused, because the parser
      keeps a quoted name as written. No feature of S7 has an object field.

    Not taken for any of them: the planned form, which loses the property named. The document
    is JSON on the API, and `aiopsctl` converts YAML, so no second YAML reader enters the
    server.

21. **The facts of a host, and the tiers.** The facts hook writes, and `TierOf` reads:
    `host.kernel`, the release as `uname -r` prints it; `host.btf`, `true` or `false`;
    `host.arch`, `amd64` or `arm64`, else what `uname -m` says; `host.cgroup`, `v2` or `v1`;
    `host.distro`, `<ID>-<VERSION_ID>` of `os-release` (`rocky-8.10`), or `unknown`. Tier B is
    read from the kernel release: the family mark `el8` or later in it, and 4.18.0-348 or
    later. The alternative, the names of the distributions in `host.distro`, needs a list that
    a new rebuild of the family is missing from. `host.distro` is for people.

22. **What the templates collect.**

    | Template | Taken | Instead of |
    |---|---|---|
    | `host-logs` | A glob is an absolute path. The directory of the agent is excluded under every glob, so no wide glob ships the client secret to the logs store | Trusting the glob |
    | `host-logs` | On Linux `journal` and `files`. The change-evidence stages are S8b, and with neither input the block holds the stamp alone | |
    | `ebpf-traces` | Every port from 1 to 65535, with the application metrics and the service graph | A list of ports, which misses the service nobody listed |
    | `ebpf-profiles` | The processes of the host as targets, named by their program (ADR-025 decision 15) | One name, `unspecified`, for all |
    | `otlp-receiver` | Loopback only, gRPC 4317 and HTTP 4318, stamped before the batch (ADR-025 decision 13) | |
    | `self-monitoring` | Its profiles are of the service `aiops-agent`; its lines are those of the unit and, on Windows, of the event source `Alloy` that the installer of the agent registers | All lines of the system |

    The function that turns the list of globs into one target each is Go and in no template
    text, since the agent's own loop is experimental there; whoever changes it changes the text
    too, or the version of the set would not move. The embedded text is a package variable, as
    `04` section 2.4 asks, under the named exception of plugin vet. A golden file stands for
    each distinct output, and the test compares every tier and system with one.

23. **Windows keeps its two sources of host telemetry, and the receiver.** `04` section 2.4
    gives it "`prometheus.exporter.windows` and `loki.source.windowsevent` only", which is read
    as the sources of host metrics and host logs. Self-monitoring, without which nothing is
    served, and the OTLP receiver are rendered too; there are no eBPF pipelines, since every
    Windows host is tier C. `journal` switches the event logs Application and System; the
    Security log is not collected, and `files` is not read. The input space of `04` section 8
    also holds Windows at tiers A and B, where the text is that of Linux; no host reaches those
    points. The Windows agent is P2, and its first task is to confirm this decision on a host.

24. **The agent stays at v1.21.3.** A move is a change of the register together with the pin of
    the parser. v1.23.0 is out and is not part of S7.

## Decisions: the installer and the compose file

25. **A host that is enrolled is not enrolled again by a plain rerun.** It finishes what an
    earlier run left and writes what differs, and spends no use of a token. An `--edge-url`
    that differs on such a rerun does not move the agent; the script prints the address in use.
    `--re-enrol` takes no token: it uses the secret of the host, and after a 401 it says to
    remove the secret file and to install with a bootstrap token, which ADR-025 then matches to
    the same agent. After a 409 it says that a rotation is under way (ADR-001 decision 5).

26. **What the installer writes and leaves.**
    - It adds three paths to the table of `04` section 2.1: `facts.sh` and `watchdog.sh` under
      `/usr/local/libexec/aiops-agent/`, and `/etc/aiops-agent/.pending`, the mark of a run
      that has not restarted the unit yet.
    - The attributes of a run replace all earlier ones; with none given, those of the file
      stay. A name that begins with `collector.` or `host.` is refused, since the agent reports
      it itself.
    - `/etc/alloy/config.alloy` that it did not write is another agent's: it refuses before it
      enrols, and `--uninstall` leaves it.
    - `--uninstall` removes what it wrote. The package stays, and the agent stays in the
      inventory until an operator revokes it; the script says both.
    - The sum in the answer of `Enrol`, which came over TLS from our edge, is what the package
      is held against, so `rpm` is told not to ask for a signature key that the host does not
      have. A pin may go back, so an older package is accepted, and `dpkg` keeps the
      `config.alloy` that is there.
    - Only an `https` edge is accepted. A private authority is put into the trust store of the
      host, because the local configuration holds the `remotecfg` block of `04` and nothing
      else.
    - The watchdog takes a flat counter for a stopped service only within one process, whose
      start time it compares too.

27. **The `dev` compose has three networks**, not two. On one shared store network the kernel
    could reach a store and name any tenant, which `00` section 5.7 forbids. `store` holds the
    kernel, its database and the object store; `stack` the gateway, the four stores and the
    object store; `routed` the kernel, the gateway and the dashboards. The first two have no
    way out. S8b gives the alert router its path to the kernel.
    - A script on the host, `prepare.sh`, writes every secret once, the four of the database
      included (ADR-064 decision 23), so the repository holds none. All services run as the
      caller, which rootful Docker is assumed for.
    - The dashboard server is `grafana/grafana`, because its open-source name has no tag of the
      pinned version. The build of that version puts the four data source plugins into the
      image, read in its sources, so nothing is fetched at a start. Its own database is a file.
    - Until upstream check U8 lints deployments, a test holds the names of the compose file
      against the register.
    - `aiopsctl dist use` rewrites the image of the compose file, as ADR-060 decision 22 has it
      from the day `deploy/compose` exists. The image is the line `AIOPS_IMAGE` of the `.env` in the state
      directory, whose path `prepare.sh` leaves in `compose.env` of the home, and `dist use` replaces that line once it has
      written the home (built 2026-12-24). A home with no such file runs by no compose file. A site on a cluster gives the image to `helm upgrade`, by the digest in `image.yaml` of the home.

28. **The operator's commands** are a bundle, `aiops-stack-cli`: `agent token create`,
    `agent list`, `agent revoke`, `agent features apply`, and `service-token create` and
    `service-token revoke`, which print a secret once (built with decision 36). Without the last pair nothing issues the
    token that the dashboards read with. The alternative, a token minted at the first boot,
    puts a secret into a file that nobody asked for.

29. **While the database is down, the status of agents waits in memory**, for 10,000 agents at
    most; what does not fit is dropped and counted (`aiops_fleet_status_dropped_total`). The
    next poll of an agent brings its `last_seen` again, so a dropped one costs accuracy and no
    data. Unbounded memory and a queue on disk were the alternatives.

30. **`stack-provisioning` lifts the refusal of `external` entries** in gate check 1, with the
    first plugin that declares one (ADR-048). At S7 its create step proves that each store
    answers on the internal listener and records the namespace, since these stores make a
    tenant at its first write; its purge steps are proven on fakes, and deleting a tenant is
    S4b.

    **As built, 2026-12-24** (decided under the owner's delegation of 2026-12-05):
    - Each of the four stores is one external namespace: `logs-store`, `metrics-store`,
      `profiles-store` and `traces-store`. ADR-042 decision 11 has the record.
    - **What proves a store.** The admin route that each has in `04` section 4.1: the list of
      deletions of the logs store, the status of the deletion of the metrics store, `/api/overrides`
      of the traces store and `/runtime_config` of the profiles store. The last two answer 404
      where the store has no overrides, or no file of them, and that is an answer: the gateway
      answers 503 for a store that is away. `/runtime_config` of the metrics and the logs store,
      the alternative, does not exist at the pins without such a file, which comes with
      `limits` (P2).
    - **A gateway that refuses or is away** is asked for no other store, and `gateway.Render` is
      called once for the attempt, which is what the row takes that key for: a gateway that has
      lost its files, or lists no key of the administrators yet, serves again after a render.
    - **The purge step** follows section 5.3 of gap-tenant-gateway as far as the admin routes
      reach. The metrics store drops rules, routing and blocks and says when no block is left. The
      logs store is asked once to delete every stream, by the selector `{service_name=~".+"}`,
      and the step ends when that deletion is processed; the store gives each stream that
      label unless its `discover_service_name` is empty. The traces store drops the overrides
      that the tenant set. For their data the traces and the profiles store have no call: it
      leaves with the retention of a block for deleted tenants in the limits files, which `limits`
      renders from P2 (`00` section 5.6). Until then the step fails for these two and names the
      way out, the record of an operator. Alternative: count the end of the retention as the
      proof, which holds nothing against a store whose compactor stands still.
    - **The row needs `durable`**, so on a worker that does not lead it is PENDING and says so, and
      the saga waits there for the process that leads. With the key in a `When`, the alternative,
      the step would fail on such a worker and use up the attempts of the saga.
    - The undo of the create step takes nothing back and leaves the record.
    - **The undo of the purge step puts the four stores on record again**, since the tenant lives on. A
      deletion of the logs store reaches as far as the time it was asked for, so a purge counts none
      from before its first attempt, whose ids it keeps in `kv`: the row needs `kv` for that.
      Alternatives: the time of a deletion against the clock of the platform, which is another one;
      a list in memory, by which each restart of the leader asks anew and waits another day.

## Decisions: what comes from outside

31. **Modules.** Each enters with its register entry and licence row, in the commit that first
    uses it.

    | Module | For | Instead of |
    |---|---|---|
    | `connectrpc.com/connect` v1.21.1 | `fleet-agentapi`, `fleet` | The three calls by hand: the framing and the error form are the contract that the agent tests |
    | `github.com/grafana/alloy-remote-config` v0.0.12 | The generated messages, linked | A copy of the `.proto`, which carries its licence and notice into the tree |
    | `go-jose/v4`, which S5 brings with OIDC | ES256 signatures and key sets in `auth` | A second token library |
    | The OpenTelemetry SDK v1.44.0, with its span exporter and the log SDK of v0.20.0, which raise one indirect module | `telemetry-otlp` (ADR-064 decision 18 and its note on the exporter) | v1.48.0, which moves the pin of gRPC |

    `log-export` sits in `aiops-core` and imports no upstream (ADR-054 decision 23), so it
    keeps its records under the key `logs`, from which `telemetry-otlp` reads them.

32. **Line caps** of the packages built ahead stand as they merged: `fleetTemplates` 500, its
    fake 400, its suite 750, and `fleet-composer` 900. The suite of `gateway` rises from 1,000
    to 1,100 with decision 18, for its authority and its two cases on TLS. The parser of the
    features document is in the definition because the fake needs it too. A definition may land
    with its fake and its suite before the red commit of its provider, whose tests need the
    interface to compile; the red commit still comes before the provider.

## Decisions: the fleet, added 2026-12-24

33. **What the row `fleet` adds to `04` sections 3.1 to 3.5** (decided under the owner's
    delegation of 2026-12-05).

    | Point | Taken | Instead of |
    |---|---|---|
    | A poll that changes nothing | One write, the heartbeat, which returns the row of the agent, one read by an index, that of the enabled pipelines, and a compare of two hashes. So the remote attributes stand in `fleet.agent_status` and not in `fleet.agent` | A second read at each poll, where `00` section 2.1 row 6 has one; a copy in both tables |
    | An agent for which nothing composes | One that runs is told that nothing changed. One that has started, and so sends no hash, gets again what it was served last, since an empty answer would leave it with nothing. The first such poll emits `agent_config.withheld` | An error, on which the agent reports `FAILED` although nothing changed at it |
    | A template that left (`04` section 2.4, "a tenant event names it") | `agent_config.reduced`, where the first composition without it is made, with the names of the templates that left | An event for each agent |
    | An agent that says that it stops | It stays in the inventory. The sweep takes its silence for `agent.lapsed` and asks nobody for its telemetry, of which the last minutes are still there | `agent.deaf` for each host that is shut down |
    | What only others know | The caller of `Sweep` brings two questions: whether the telemetry of an agent arrives (decision 8) and whether it has a client (decision 5). With no answer an agent has lapsed, and none is removed | `metricsQuery` or `tokens` in the schema's own row; a mark on the agent that a crash of its writer would leave wrong |
    | The registration of the protocol | The calls `Started` and `Stopped`: `Register` is the name of a contribution to a registry (`07` section 4.3), and the lint of the definitions holds it to that | `Register` and `Unregister`, with an exception in the lint |
    | A deaf agent whose telemetry ends too | Each sweep asks for the telemetry of the deaf again, and one that ships no more has lapsed. With no answer it stays deaf. This also ends what the clock of a host that is ahead began | `agent.deaf` for good, which says of a dead host that its data still arrives |
    | An agent with as many attributes as an enrolment takes | Its own facts, `collector.*` and `host.*`, are kept before all others, up to 64 | The first 64 by name, without which nothing composes for a host whose attributes come first |
    | A revision | It is checked and written in the call, one at a time in a process. It composes for each configuration in use that it changes and for one host of tier A on its own, and those are kept for the next polls. An agent on a system that nothing composes for holds up no revision. A document that stands already makes none | A job, whose refusal the caller would have to fetch |
    | Two enrolments at once | One at a time in a process, so the installs of one host that run together match. S9b, which splits the roles, needs a lock in the database for this and for the point above | A table with a row for each machine |
    | The configurations that an agent loaded | The newest 20 of each agent | All of them: an agent may send one of 8 MiB at each poll |
    | An outage | A registration waits two seconds for the database and is then held (decision 29), with the last contact of each agent. What an agent loaded is not held, since it sends it again. What is held is written when the database is back, and a poll that came before it stands | |

    `agent.removed` is the event of an enrolment that the sweep removes. An enrolment, a
    revocation, a revision and a removal have an audit record too; what an agent reports and the
    transitions of a sweep are events alone. The provisional caps are 450 lines for the
    definition, 500 for its fake, 850 for its suite and 1,700 for the row without its management
    API.

## Decisions: the agent API, added 2026-12-24

34. **How the calls of an agent reach the fleet: the row `fleet-agentapi`** (decided under the
    owner's delegation of 2026-12-05). The agent v1.21.3 itself was run against the row, against
    what the row must never answer, and against each answer of the table of gap-remotecfg
    section 1.3 (`test/agent/remotecfg_test.go`).

    **A mint point has routes that `http-server` asks nothing about.** `00` section 5.1 lists
    `fleet-agentapi`, `signal-core` and `chat` as mint points of their own credentials, while
    ADR-066 has `http-server` ask `identities`, the gate `http/request` and `authz` before each
    handler. The gate and `authz` read the directory of tenants, and so the database, and an agent
    whose registration fails polls no more.

    | Option | Result |
    |---|---|
    | (a) A route brings the `tenantMint` of its row in place of a permission. Its handler runs for every request, under no tenant and no caller, and mints once it has checked the credential | The consumer binding of `tenantMint`, which the distribution writes, is the list of who may have such a route. `http-server` checks the value: only the real one makes a handle, so a value of a plugin's own is refused |
    | (b) A verifier for the token of an agent with `identities`, and a role that holds the permission of the calls | A registration fails in an outage of the database, which `00` section 2.1 row 6 forbids. Two more transactions at each poll, a binding for each agent, and the handle is made before the request says which agent it is |
    | (c) A listener of the row's own | A second server with bounds, TLS, drain and metrics of its own, and no 503 while the row is away |

    Taken: (a), in `http` 0.2 as `Route.Mint`. The route names a permission or brings a mint, never
    both and never neither. The gate is not asked for it: it has no listener before P2, whose
    buckets and body limits for these calls sit in the rows that verify them. A row in the tree of a
    tenant registers no such route, since the credential names the tenant.

    | Point | Taken | Instead of |
    |---|---|---|
    | The order in the row | The token, before a byte of the body is read: signature, issuer, end and audience through `tokens`, the type of an agent, the scope `fleet`. Then `id` equals `sub`. Then the handle, and then the fleet | The check of the type or the scope left to the gateway, which a caller inside the network of the cell goes around |
    | The answers | 401 with no token that is taken, 403 for another type, scope or agent and for a revoked one, 404 for an agent that the fleet does not have, 429 (`resource_exhausted`) over 8 MiB, on the wire or decompressed, and 503 where the fleet cannot tell. Each has one fixed line, since the agent writes it into its log and reports it back; the reason is in the log of the kernel | The error of the row below, which may name a host of the site |
    | A registration | Succeeds for every token that is taken, in an outage of the database, for a revoked agent and for one that has no row | An error that leaves an agent deaf over something that a restart does not mend |
    | What a request says of the configuration | One file has the empty name; of several, the bodies follow each other in the order of their names. A state that is not in the protocol is as none, and the deprecated `attributes` are not read | An error, on which the agent reports a failure although nothing failed |
    | HTTP/2 | Each listener of `http-server` speaks HTTP/1.1 and HTTP/2, with TLS and without, as `04` section 3.1 has it for these calls. The gateway and the pinned agent use HTTP/1.1 | A handler of its own around the row |
    | The oracle | The pinned agent is the judge, and beside it stands the community server of `00` section 2.1 row 6, shepherd v0.21.1, whose release binary runs outside a cluster over a PostgreSQL. `make fleet-oracle` runs the agent on both servers through the same steps and sends both the messages that it sent, as they are and changed (`test/agent/oracle_test.go`). A difference that is not in the table below fails the case, and so does one that ended | A reading of its sources alone; its container image, which holds a base system that the comparison does not need |

    **What the agent does, read on the agent itself.** gap-remotecfg section 1.3 was read in the
    sources of v1.21.2 and holds, but for its start:
    - It registers twice, before its first poll and after it. Where the first call fails, its process
      ends with "could not perform the initial load", also when it has a configuration from before.
      Where the second fails, it runs on and polls no more.
    - So with the edge away a start does not load the configuration that is kept, as `04` section 7
      had it: the unit starts the agent again until the edge answers. The unit of the package has
      `Restart=always` and the limits of systemd, five starts in ten seconds, after which it stays
      down, and the watchdog restarts no agent whose metrics it cannot read. The drop-in of
      `agent/install` lifts that limit and leaves ten seconds between two starts.
    - An outage makes it report `FAILED` with our line of the 503, at once and once more with each
      poll, and the state goes back with the next poll that is answered `not_modified`.
    - The series of the remote configuration have no prefix.
    - It sends its status where the state or the error is another one than it sent last, and not
      where the configuration is. A revision that loads behind one that loaded comes with the
      effective configuration alone, and one that fails with the error of the one before with its
      hash alone.

    **What the comparison with the oracle found** (added 2026-12-24). The last point was a defect of
    ours, which the oracle had met before (its `docs/proofs/applied-status.md`): a second good
    revision had no `agent_config.applied`, and a second one that failed in the same way no
    `agent_config.failed`, by whose hash the canary of `04` section 3.4 counts. `fleet` now takes a
    poll with no status for the outcome that was told last, of the hash of the poll (obligation O16
    of its suite). Beside that the two agree on the start, the next revision, the end of an outage
    and the stop of the agent, on a registration made twice, on the hash and `not_modified`, on
    401, 415, 429 and `invalid_argument` for a body that is no message, on compression, and on
    Connect, Connect as JSON, Connect over HTTP/2, gRPC and gRPC-Web. The differences are wanted:

    | Where | The row | The oracle | Why ours stays |
    |---|---|---|---|
    | A poll while the database is down | 503; the agent goes on as it runs and says `FAILED` | What it served last to the credential, from the memory of the replica, for a time that its configuration sets (60 s) | `00` section 2.1 row 6 has the cache of what was served arrive with hosted (P2). Within the protocol: on an error an agent keeps its configuration |
    | A registration while the database is down | Succeeds always | Succeeds for an agent that was served within that time, else 503 | `00` section 2.1 row 6. The agent of the oracle that is new, or was away for longer, polls no more |
    | A stop while the database is down | Succeeds, and is written later | 503 | The agent makes the call once, so the inventory would miss the stop |
    | Which agent a credential is for | The one that it names; another id, and none, is 403 | Each agent of an organisation; no id is 400 (`invalid_argument`) | ADR-001. To an agent every code is the same error |
    | The attributes | None is needed: with no system of the host nothing composes, which is an answer with no content and no hash | 400 without a `cluster` and a `role` of its own four | The protocol names no attribute that is required |
    | A zero byte in an attribute | It is cut | 400 | An agent whose registration fails polls no more |
    | The deprecated `attributes`, alone | Not read | Read in place of `local_attributes` | No agent that this release installs sends them |
    | A state that is not in the protocol | As none | Kept as its number | A reader of the inventory knows four |
    | An effective configuration with no status, behind a failure | The state stays `FAILED` | `APPLIED` | A field that is not sent is unchanged. The pinned agent sends both there |
    | An agent that stopped | Stays in the inventory | Leaves its list until its next call | An operator looks for a host that is down; `04` section 3.5 derives "inactive" from its last call |
    | GET in place of POST | 404 | 405 | Neither takes that form, which a client has to choose. The agent does not |

    **What the oracle says nothing about**, so that its agreement is not read into it: whether the
    effective configuration is kept, which it does not show; the token of one agent, its scope, its
    end and its revocation, since its credential is its own and the comparison puts it in the place
    of ours; an agent that is not enrolled, since it takes every id; the answer with nothing to
    serve, which it gives for a cluster of no organisation alone (read in its sources: no content,
    and the hash of the empty text, where ours has none); a configuration that does not load, since
    each server refuses to publish one, so the failures of the comparison are messages that the
    agent sends elsewhere (`TestThePinnedAgentOnEachAnswer`); attributes that the server gives; an
    agent on Windows; and any load. It is one implementation of a community, not the reference: the
    vendor of the agent publishes no server.

    The provisional cap of the row is 250 lines.

## Decisions: the management of the fleet, added 2026-12-24

Each is decided under the owner's delegation of 2026-12-05. The number 34 is that of the collector
API.

35. **The management API is the service `aiops.fleet.v1.FleetService`**, served by the row `fleet`
    on the public listener of the api role.

    | Point | Taken | Instead of |
    |---|---|---|
    | The contract | A `.proto` file of our own, `sdk/remote/api/fleet/v1/fleet.proto`, whose Go the adapter generator writes as it writes that of the remote protocol. So the messages have a binary form and a JSON form, and a client in any language is generated from the file | Go structs with a JSON codec, which leaves the contract in the code of the server; the management messages of the agent's vendor, of which gap-remotecfg section 1.6 found no published file |
    | The routes | One route of `http` for each method, `POST /aiops.fleet.v1.FleetService/<method>`, with its own permission, so `http-server` refuses a caller before a handler runs and names the method in its access rules | One route for the service, whose handler would check permissions a second time |
    | The permissions | `fleet.view` for `ListAgents`, `GetAgent`, `ListPipelines` and, from S8b, `ListRevisions`: every role that sees incidents has it, and `tenant-admin`. `fleet.write` for the other methods: `tenant-admin` alone. A features document names the files that an agent ships, which it reads as root, and a token is a credential, so both are of who may write the secrets of a tenant (ADR-065 decision 13) | `fleet.write` for `operator`; a permission for each method, of which no role would have one without the other |
    | The listener | Public, as the operations of `03` section 8.8 that have a command. No tenant is named: it is that of the caller | Internal, which `aiopsctl` on another host does not reach |
    | The tokens of services | Two more methods, `CreateServiceToken` and `RevokeServiceToken`, since decision 28 has a command for each and `fleet` is the row of the api role that may ask `tokens` (decision 6) | A service of its own in `auth`, whose row would then need `http` on every role |
    | A revocation | `fleet` first and `auth` after it, in two transactions. No enrolment matches a revoked agent, and `auth` marks an id that has no secret yet, so an install that is under way gets none. A call that ends between the two is made again: each half does nothing the second time. With `line` it ends one line of secrets, or with `older` the older secret of the line, and the agent stays (ADR-001 decision 5) | One transaction over two schemas (`00` section 4.3) |
    | An error | One that the caller can act on has a code of the protocol and its text; any other is `internal`, and its text is in the log alone | The text of the database in an answer |
    | What stays for S8b | The list of the revisions and the restore of one (`04`, the table of phases). The remote attributes are read here, and are written by the enrolment and the attributes of its token | |

    The row needs `http` and `tokens` as it needs `sql`. A sub-fiber for the API was the other
    option. It would keep the row ACTIVE while `auth` restarts, which helps no agent, since an agent
    reaches `fleet` through rows that need both. On a role with no public listener the row serves no
    API. No answer is kept by a cache (`Cache-Control: no-store`), and no log line, event or record
    holds a token.

36. **The commands and their bundle.** The row `command-fleet` has the six commands of decision 28
    and `agent token revoke`, without which a token that leaked could not be ended before its time.
    - `aiops-stack-cli` is a companion bundle as ADR-061 decision 40 has them: no shipped profile
      lists it, and the operator of a site with `aiops-stack` appends it to the profile `cli` of the
      home. A command that calls a site dials, and vet lets no plugin dial but through `dialer`, so
      the bundle holds the row `dialer-guarded` too: the profile `cli` has none.
    - The commands send the JSON form of the protocol, by which a script can do the same, and import
      no protocol library, which `plugins/fleet` and `plugins/fleet-agentapi` alone do (ADR-054, the
      addition of 2026-12-23).
    - The address and the token come from `AIOPS_API_URL` and `AIOPS_API_TOKEN`, or from `url` and
      `tokenFile` of the row. The token is one of an identity provider of the site (`02` section
      2.2). It is in no flag, since the arguments of a process are for every user of a host to
      read. It goes over `https`, or over `http` to a loopback address.
    - A command that makes a token prints it alone on the standard output, once, and what it is on
      the standard error.
    - From S8b `agent features history` lists the revisions of a pipeline, over `ListRevisions`, and
      `agent features restore` publishes an older one again, over `RestoreRevision`, checked as a new one.
    - `agent features apply` reads YAML by a reader of its own, some thirty lines that are also in
      `operations` for `agent render`: neither plugin can import the other, and no definition may
      import a YAML library.

37. **The sweeper.**

    | Point | Taken | Instead of |
    |---|---|---|
    | The schedule | One of the platform, each minute, which enqueues one job for each active tenant under its handle, unique while one waits or runs (ADR-065 decision 10). `platformSql` and `tenantMint` gain `aiops/fleet-sweeper`: the first because a schedule with no tenant is for its consumers alone, and nothing runs on it | One job that sweeps every tenant in turn, where a slow one holds up the rest; a schedule for each tenant, which nobody would add for a new one |
    | Whether an agent has a client | `Client` of `tokens`, so the sweeper is a consumer of that key, beside those of decision 6 | A method of `fleet` that asks `auth`: decision 33 keeps that question out of the row that has the schema |
    | Deaf or lapsed | An agent is deaf when its newest sample is at most five minutes old, as `04` section 3.2 has it, **and** is from more than one poll after its last call. Without the second half a host that lost its power would be deaf: its samples of the last minutes are still there when it has missed three polls | The age alone; a wait of five more minutes before each `agent.lapsed` |
    | The series | `alloy_build_info`, which the self-monitoring template of every host ships, and the collectors of a cluster. It is read once in a sweep, for the whole tenant, and only when an agent fell silent. An answer with a warning is a partial one, and says nothing of an agent that it lacks | `up`, which any scrape of the host writes; one query for each agent |
    | The pods of a cluster | The number of the pods that ship that series under the id of the cluster, by the labels `namespace` and `pod`, which are given to `SetPods` when they differ. A cluster with no series keeps its number. The labels are confirmed with the chart at S8b, when a cluster first enrols | The number of the enrolment for ever |

    A store that does not answer makes a silent agent lapse (decision 8) and fails the job of that
    minute, which is not tried again: the next one is a minute away.

    The provisional caps are 300 lines for `plugins/fleet/internal/mgmt`, 300 for
    `plugins/fleet-sweeper` and 550 for `plugins/command-fleet`, and each API below `sdk/remote/api`
    has the 100 hand-written lines of a generated package.

## Decisions: the callers with a service token and the bundle, added 2026-12-24

Each is decided under the owner's delegation of 2026-12-05.

38. **A service token identifies a caller, and never a verified one.** `identity-service-token`
    asks `Verify` of `tokens` and returns a claim that is not verified. So the caller may do what
    a binding gives it, as an OIDC subject may (`02` section 2.3), and no vote of it counts for
    an approval (`00` section 2.2, `03` section 8.3).

    | Option | Result |
    |---|---|
    | (a) Never verified | An approval needs persons: `00` section 2.2 counts "distinct verified platform users". A service token names an integration and is held by a file, a data source or a CI job. For up to 365 days (ADR-002) whoever copied it is that service |
    | (b) Verified, since its signature is checked, as that of an ID token is | One operator with `fleet.write` makes two tokens under two names and is the two approvers of an L3 action, neither of them its requester |
    | (c) Verified where the operator who makes the token says so | The same with one more flag, and a credential that decides approvals, which `00` section 5.4 has no class for |

    Taken: (a), as ADR-067 decision 9 has it for the token of the site operator. The signature
    proves which service a request is from, and "verified" says that the subject is a person whom
    an identity provider vouched for. ADR-001 and ADR-002 bound what a copied credential is worth
    by what it is for, and this one is for an integration.

    | Point | Taken | Instead of |
    |---|---|---|
    | The issuer of the subject | `aiops-service`, a name of the verifier's own (ADR-066 decision 3), so a binding names `aiops-service#<name>`. It is no URL, so no `identity-oidc` row can have it, and a site that renames the issuer of `auth` keeps its bindings | The `iss` of the token, which agents share and which a site may set to the URL of its identity provider |
    | A new token under the name of an old one | The same caller, so a rotation needs no new binding, and whoever ends a service for good removes its binding as well | The `jti` as the subject, which each rotation would unbind |
    | The scopes | They are for the gateway, whose routes they name. The kernel asks the bindings alone, so a token with no binding reaches nothing here | A second list of rights in the token, beside the bindings of ADR-065 |
    | What refuses for good, and what for now | A refusal of `auth` is final (401): a bad signature, an end, the denylist, a tenant that is not active. Where `auth` cannot read its tables, or is composed and not ACTIVE, the answer is 503 | 401 for both, which tells a CI job with a good token that it was revoked |
    | `aiops-only` | The row takes `tokens` in a `When`, since a provider-bound key admits no `Want`, and reads from the committed composition whether it has `auth`. With none, or with one that an operator disabled, it rejects every service token (`03` section 10 A13), and no row of the profile needs a key of `aiops-stack` | A need, with which the row waits for ever there, knows no service token, and lets a request with one more credential pass on that one |

    The row stays out of `aiops-base` until the wiring of S5, as ADR-066 has it.

39. **The bundle `aiops-stack`** has the eight rows of `00` section 4.4: `auth`, `auth-endpoints`,
    `auth-keys`, `gateway-renderer`, `fleet`, `fleet-agentapi`, `fleet-sweeper` and
    `stack-provisioning`, in the roles of `03` section 9.
    - `auth-endpoints` has no default for the address that it gives an agent, so the bundle has
      `https://localhost:8443`, the one of the compose file as it is shipped. `prepare.sh` writes
      that of the first `--edge-host` into a reference, which the patch names.
    - `dialer-guarded` is a row of `aiops-base`, enabled in every role. It has no series of its own:
      whoever dials counts its calls.
    - `stack-provisioning` has no default for the address of the gateway, so the bundle gives
      `https://gateway:8444`, at which `gateway-renderer` reads by default. The authority of the
      certificate is the site's, and the patch of the compose file names it for both rows.
    - **In a profile with this bundle the first tenant waits for the gateway.** The create saga
      waits for each listener of `tenant/create` (ADR-065), and `stack-provisioning` proves the four
      stores in its step (decision 30). So a process of `dev` with no gateway beside it, or no
      published signing key, makes no tenant, and its saga says which it is. A row that is not
      ACTIVE is waited for, and so are the key and the gateway: the step answers
      `tenantlifecycle.ErrNotYet`, the saga asks again after ten seconds, and that is no attempt. The
      first signing key of a site signs 300 s after it is published, which used up most of the
      five attempts, and with a gateway that came a minute late all of them. A store that does not
      answer behind the gateway is a failure: it is tried five times, some six minutes in all, and
      then by the next start of `tenant-lifecycle`. (a) As stated; (b) the row disabled
      until a site enables it, which ships tenants whose stores nobody proved and whose purge
      names no namespace. Taken: (a): `dev` is the compose with the gateway and the stores in it
      (`00` section 6.3), and a site with none lists `aiops-only`.

40. **The agent that we install sends no usage reports to its vendor** (2026-12-24, decided under the
    owner's delegation of 2026-12-05). Upstream sends them unless `--disable-reporting` is given, which
    is the flag that it documents, and has no environment variable for it.
    - On a host the drop-in of `install.sh` puts the flag before the `CUSTOM_ARGS` of the settings of
      the package, for the DEB and the RPM alike, whose wrapper is one file. The arguments of the site
      stay and have the last word, so a site that wants the reports writes `--disable-reporting=false`
      there. (a) As stated; (b) `CUSTOM_ARGS` in `agent.env`, which drops the arguments that a site has
      set, and says nothing of it. Taken: (a), whose price is the path of the wrapper in our file: the
      exits of S7 run it from the DEB on a host and from the RPM in the VM.
    - In the chart each collector has `enableReporting: false`, as before. No compose file runs an
      agent, and the stores and the dashboards in them have their own reports switched off.
    - Held by `TestTheAgentSendsNoUsageReports`, `TestTheAgentChart`, `TestAHostBehindTheGateway` and
      `TestS7Exit`.

## Additions of S8b, 2026-12-24

Each is decided under the owner's delegation of 2026-12-05.

- **The revisions of a pipeline (`04` section 3.4).** `fleet` gains `Revisions`, the newest first in
  pages by the number, and `Restore`, which publishes an older revision again: it is checked as a new
  document is, gets the next number, and leaves the chain with the number that it restores. What it
  says of `Disabled` comes back with it. A revision has `Operation`: `create`, `update` or `restore`.
  No column was added. A restore that rewrites the current revision in place was the alternative; it
  would leave no record of what agents ran in between. A document whose template has left the site is
  refused, and the current revision stays.
- **The gateway on a cluster (decisions 12, 17 and 19).** `gateway-renderer` takes `configMap`,
  `tls.watch` and `maxConnections`; ADR-005 decision 15 has the reasons. All three are off by default,
  so the files of the compose site are the same bytes as before. The margin is the 300 seconds of
  decision 12, which begins only when every replica serves the key. Read on 2026-12-25 on a cluster of
  one node, on a virtual machine of the maintainers: a replica served a new listener file 7, 14, 16, 22
  and 26 seconds after the kernel had written the ConfigMap. So the 300 seconds are the longer of the
  two. Five readings on an idle node bound nothing: a kubelet may take its sync period and more, and then
  the key waits, since its margin has not begun.

## Order

| Group | What | After |
|---|---|---|
| 1 | `sdk/entity`, `fleetTemplates` with `fleet-composer`, the gateway definition with the render, the installer, the compose file | Built |
| 2 | The templates; `agent-base`, `agent-host`, `agent render` and the validate job; the exporters | Group 1; the templates are built |
| 3 | `tokens` with `auth`; `fleet` | S4a, S5, this record |
| 4 | `gateway-renderer` with decision 18; `fleet-agentapi`; `fleet-sweeper`, the management API and the commands; `stack-provisioning` | Group 3 |
| 5 | `auth-endpoints` and `auth-keys` | Group 4; built |
| 6 | The exit | All |

## Exit, made checkable

`make s7-exit` and the CI jobs `s7-exit` and `token-load`:

| Case | What passes |
|---|---|
| X1 | The `dev` compose starts; every row is ACTIVE or names what it waits for |
| X2 | A VM runs `install.sh`, and the agent is in `agent list` within two minutes |
| X3 | Series, lines, spans and profiles of that agent are read back from the four stores through the Query routes; a recording upstream sees `X-Scope-OrgID: default` and never a value that the client sent |
| X4 | The compose test of `04` section 2.8, and the readings of ADR-025 part 5 that S7 can make, written into that record |
| X5 | 300 token requests a second for five minutes; the success rate and the p99 are written into the report, with no threshold (ADR-002) |
| X6 | A rotation of the signing key, and one of a client secret with no restart (ADR-001 decision 4), with no write lost |
| X7 | The calls of the dashboards against the list of ADR-053 (its decision 7) |

**As built, 2026-12-24** (each choice decided under the owner's delegation of 2026-12-05). The exit is
`test/telemetry`, and `docs/design/s7-report.md` says what it showed and what it did not.

- **Two parts and the load.** (a) `make s7-exit-host` holds X2, X3, X4 and X6 and the start of X1 on
  processes of one host: the built release with the state of `prepare.sh` and the patch of the
  compose file, the pinned proxy, and the pinned agent that `install.sh` put there; `make
  s7-exit-compose` holds X1 to X4 and X7 on the containers and a VM; (b) all of it on the
  containers and the VM. Taken: (a). The recording upstream of X3 cannot stand in the compose file,
  whose upstreams are the stores; the cases of an hour run where a developer can run them; and what
  only containers show stays in one job. The jobs are `s7-exit-host`, `s7-exit` and `token-load`.
- **The key rotation turns as fast as the row lets it**, `every: 5m` and `margin: 5m`, so five keys sign
  one after the other while the exit writes. No bound of a row is lowered for it.
- **What the first tenant waits for.** The kernel renders the first keys within seconds, and they sign
  300 s after the gateway serves them. The saga of `default` waits for that and uses no attempt
  (decision 39). Beside a gateway that starts with the kernel the tenant was made 5 min 12 s after
  the start of the kernel, beside one that is two minutes late after 7 min 26 s, each at the first
  attempt. While each wait was an attempt, the second site had its tenant after some 16 minutes, and
  with the five attempts of the row as it ships it had none. So no form of the deployment gives the
  row more attempts.

An eBPF component needs a kernel with BTF in the VM. Where the CI runner gives none, that point
runs in a VM of the maintainers and the report says so. The suite of `gateway` runs in the job
`gateway-suite` on every commit.

## Consequences

- `tenantMint`, `platformSql` and `kek` each gain `aiops/auth` in the three distribution files,
  and `00` section 5.1 and `03` sections 2 and 3 name it.
- The rows of `auth` and `fleet` run in one process until S9b, which has to settle decision 3
  before it splits the roles.
- `04` changes in sections 2.1, 2.2, 2.4, 2.5, 2.8, 2.9, 3 to 5, 7 and 9, and `00`, `03`, `08`
  and `09` where they restate it.
- ADR-025 stays open for the chart until S8b, so S7 closes with that half of it unread.
- `plugin smoke` and `dist build --verify` do not yet run the suite of `fleetTemplates` on a
  template of a third party, because the list of registries in the builder matches a key by the
  name of its package. It is closed before a contributed template ships, in S8b; `plugin check`
  runs the suite already.

## The strict review of 2026-12-24

Before the merge to `main`; decided under the owner's delegation of 2026-12-05.

- **A match of an enrolment is confirmed** (decision 5; ADR-025 decisions 11 and 12). `fleet.Enrol` committed the facts and the
  attributes of the token on the matched agent before `auth` had answered, so a third machine under one id, which gets an agent of
  its own, changed what the first host ran, and the events named the wrong agent. `Enrol` now writes of a match only the time
  that keeps a sweep from it, and `Confirm`, a new method, does the rest once there is a secret. A client that left meanwhile
  costs nothing: `Confirm` is tried for five seconds, and where it does not come about the client gets no secret. (a) As stated; (b)
  `fleet` asks `auth` how many lines an agent has, which turns the need between the two around; (c) one transaction over two
  schemas, which `00` section 4.3 excludes. Taken: (a).
- **The denylist has a bound of its own**, ADR-002 decision 3.
- **`dist use` moves the compose file** (decision 27), which the architecture wants and this record made due in S7. It was not built, and
  no report had it as open. Three cases of it were repaired on 2026-12-25:
  - **An image layout is refused on a site that runs by a compose file.** `dist use` takes the directory that `dist build` writes too (ADR-044
    decision 1) and names the image by its path, which no runtime resolves (question Q27 of ADR-061). The path went into `.env`, so no
    service of the file could start. Nothing is written now, and the refusal says to push the layout and to run `dist use` on the reference. (a) As stated;
    (b) the home moves, `.env` stays and a note says so: the next start is then of the image before, which the home may not trust any more.
    Taken: (a). A home with no `compose.env` takes a layout as before.
  - **`.env` moves last.** An end of the command behind the write of `.env` restored the home, whose snapshot does not have that file, and left the
    new image in it. The new text is now written beside `.env` while a failure restores the home, and takes its place by one rename once the snapshot is
    gone. (a) As stated; (b) the old `.env` put back after a failure, which a kill does not do. Taken: (a). What is left is a kill between the two, or a
    rename that fails: the home then names the new image and `.env` the one before. The second is an error with the line to write, and `dist use` or
    `prepare.sh`, which reads `image.yaml`, cures both.
  - **A snapshot that cannot be removed whole** was a third way into that state, whose error did not name `.env`. Its list goes first, and from then on no
    writer restores the home; but a write whose copies stayed, or whose `snapshot/` could not be synced, ended as failed before `.env` had moved. The same end
    took the answer of every other operation: `plugin remove` kept the files of the artifact and did not stop its unit, and an operation that had
    passed was an error, which the audit row calls `failed`. A write is now over once nothing restores it: its list is gone, or its submission is out. What stays
    in `snapshot/` is a note, as is a directory that `plugin remove` cannot delete, and the next write has to empty it first. A write that submitted
    nothing and whose list stays is restored at once, and by the next writer where that fails too. (a) As stated; (b) the rest runs, and the error of
    the clean-up stands beside it, which has the audit chain say `failed` of what the process runs; (c) `dist use` alone names the line of `.env`, which
    leaves the other operations. Taken: (a). Where the sync failed and the power goes too, the list may be back: the next writer then
    restores the home, and `.env` names the new image until `dist use` runs again.
  - **A list that stays behind a submission** keeps every server from starting on the home (ADR-061 decision 17), while the write was told as done.
    The note says so now, and that a write such as `aiopsctl profile sanitize <profile>` cures it once it can empty `snapshot/`. The mark
    `snapshot/submitted` then holds `kept`, so that write does not call the verdict unknown. (a) As stated; (b) the write ends as failed, which the paragraph above excludes;
    (c) boot reads the mark and starts on a home whose mark says `kept`, which gives a server a second rule for a fault that one command cures. Taken: (a).
  - **The mark of a refused submission** was removed with no look at the error. Where `snapshot/` took no change, the mark stayed, the restore put
    one file back and stopped, and the next writer took the verdict for unknown and kept a home of both states. The mark says `refused` in
    place now, or goes, before a restore begins, and the next writer finishes the restore of a snapshot so marked. Where it can be neither, no restore
    begins: the files of the refused write stay whole, the error names them, or the list of them where that cannot be read, and the next writer keeps them. A write that
    submitted nothing has no mark, whatever a look at a `snapshot/` that cannot be entered says, so the next writer restores it. `Settle` had the same fault, and told besides
    that it had restored a home that it had not; it goes the same way. (a) As stated; (b) no restore wherever the mark cannot be removed, which leaves a refused change
    in a home that the next writer could still take back, against ADR-061 decision 17. Taken: (a).
- **The port and the address of the gateway are in `.env`**, `AIOPS_EDGE_PORT` and `AIOPS_EDGE_ADDRESS`, and a later run of `prepare.sh`
  keeps them, as it keeps the hosts. The port was in the address of an enrolment alone: the start command that the script prints
  published 8443, and the next run without the variable moved every host to that port with its next secret.
- **X7 judges each page of the dashboards** (ADR-053 decision 7): one that made no query of its data source, and any call that is answered
  with 400 or more, fail the case, and X1 wants the rows of the kernel to be there. The case has not run on containers yet.

## Additions of 2026-12-29

What the first install of the chart on a cluster showed (each choice decided under the owner's delegation of 2026-12-05).

- **The pod of the gateway waits for its first file** (decision 13). Until the kernel had rendered it, the replicas ended four
  times in that install, with a growing pause, which looks like an install that failed. An init container now waits for `bootstrap.json`, the last
  file that a render writes, and says so in its log. It runs `sh` of the image of the gateway, as the init container of the kernel
  runs `cp` of it, so no other image is pulled, and an image of the proxy with no shell does not do. (a) As stated; (b) a start-up
  probe, which does not help a process that has ended; (c) an image of ours, which has no shell either. Taken: (a). The compose files
  keep `restart: unless-stopped`: nothing there calls a restart a failure.
- **`/` of the public listener answers a page** with 200, for GET and HEAD, with no token. It says what this is, names the version and links
  to the install page. It has no script and nothing of the site. The version is that of the project in the build information of the
  binary, and is left out where that is no release. Every other path of no route keeps its 404. The suite of the definition takes a page at
  `/` or a 4xx, and no call of an upstream in either case; `/no-such-path` takes the place that `/` had in it. An interface for people takes
  the page over later.
- **A notice says that the certificate of the gateway ends** (decision 19), 30 days before, as for a service token (ADR-002 decision 4). The read-back
  of `gateway-renderer` checks that certificate each minute and refuses one that has ended, so it says so too late.
  `stack-provisioning` calls the same listener, runs a round over the tenants each minute and may mint their handles, so it
  reads the end there and sends the notice to every target of the class `incident`, once for each certificate.

  | Option | Result |
  |---|---|
  | (a) `stack-provisioning` reads the end and sends the notice through `notifiers` | One more key that a row may take, and no new right |
  | (b) An event of `gateway-renderer`, which `router` turns into a notice | An event of the platform has no tenant, so one of the two rows needs `tenantMint` for this alone |
  | (c) A metric and a rule of the release | Opens an incident, and says nothing on a site with no token for the series of the kernel |

  Taken: (a). For a certificate that lives less than four months the notice comes in the last quarter of its life: a
  controller of the site renews such a one earlier, and a notice each time would be noise.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
