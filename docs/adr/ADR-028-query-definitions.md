# ADR-028: The query definitions: endpoint, credential and methods; and the kernel read of change evidence

- Status: **part 1, the query definitions and their rows, is accepted 2026-12-23 under the
  owner's delegation of 2026-12-05.** Each point that was a choice names its options. **Part 2,
  the kernel read of change evidence, is open** and is decided at the start of P2, as `00`
  section 9 has it; it lists what already stands.
- Scope: part 1 answers where `metrics-query-http` and `logs-query-http` take their endpoint and
  their credential in every profile, `aiops-only` among them, who holds that credential, what
  the rows do without one, and which methods `metricsQuery` and `logsQuery` have. Part 2 is
  `evidenceSources` with its first contribution, the mapper and the coverage lines.
- Blocks: the query rows, the read tools and `fleet-sweeper`'s deaf check (S8a); the evidence
  read of `change-hub` (P2).
- Related: ADR-053 (the routes of the gateway and the read tools), ADR-047 (the read contract
  and the packs), ADR-002 (the life of a service token), ADR-064 (its notes on the two
  definitions, which this record takes over), ADR-054 (the places of the two dialect names).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`, "community" is
  `docs/design/community-first-2026-11.md`.

## Context

Two rows read telemetry for the kernel. By default they ask the gateway, which knows the tenant
from a service token. `aiops-only` has no gateway and no `auth` (`03` section 10 A13), so there
the same rows ask the customer's own stores with the customer's credential (`00` section 5.4),
and `00` section 9 left the place of both to this record.

The definitions and the two rows were built ahead of S8a. `07` section 4.3 records what they do
and asks this record to take it over. One point was left open by the build: a row with no
`auth.secret` sends no credential, so the store cannot tell which tenant a call is for, and in a
profile with many tenants each of them would have read the same data with nothing to refuse it.

## Part 1. The query definitions and their rows

1. **The endpoint is row config in every profile**, one URL for each row. There is no discovery
   and no address per tenant.

   | Profile | `endpoint` | Set by |
   |---|---|---|
   | `self-host-full`, `dev`, `hosted` | The Query routes of the gateway (ADR-053), with the prefix `/prometheus` for metrics | The deployment: the bundle holds a reference |
   | `aiops-only` | The customer's store that speaks the dialect | The operator, in the profile layer |
   | Any, with a store outside the dialect | None: the row is disabled there, and another pack's tools read the store | The operator |

   The reference is `${file:}`, one file for each row that reaches a store: `metrics-query-url`,
   `logs-query-url` and `traces-query-url` (decided 2026-12-24 under the same delegation, when
   `aiops-datasources` was built). It had been `${flag:}`, and the command line of the server has a
   closed list of flags, none for a site to name. The other options were a flag of the server for each
   URL, which puts the pack into the core, and the address of the gateway as a literal, which the
   deployment then has to patch, and with it the credential.

   One row asks one endpoint for every tenant of the process. In `hosted` that is right, since
   the gateway separates the tenants, and `aiops-only` has one tenant. A second store of the same
   dialect at one site waits for somebody who has one: the key is singular (community section
   6.2).

2. **The credential is a tenant secret in the scope of the row, and the row holds its name.**
   `auth.secret` names it. For each call the row reads that name from `secrets`, for the tenant
   of the call. So the holder of the read credential is the kernel in every profile, and only the
   class changes:

   | Profile | Class of `00` section 5.4 | Who writes the secret | How it ends |
   |---|---|---|---|
   | `self-host-full`, `dev` | Service token, with the read scope of the one signal, made by `aiopsctl service-token create` (ADR-068), one for each row | The operator or the compose set-up | Its `exp`, or the denylist by its `jti` (ADR-002) |
   | `hosted` | Service token, one for each tenant and row | `dashboard-sync`, which mints them again each week | The same |
   | `aiops-only` | Customer datasource credential | The operator | At the customer's store, or by deleting the secret |

   One token for each row, and not one for all, because a class of `00` section 5.4 reaches "one
   integration" and a scope belongs to its plugin: a second row could not read it.

   | Option | A rotation | Two tenants |
   |---|---|---|
   | (a) A name, read for each call | Holds from the next call | Each has its own value under one name |
   | (b) `${secret:name}`, resolved by `config-refs` | Needs a reload of the row | Resolved once, for the tenant `default` (ADR-064 decision 38) |
   | (c) `${file:}` or `${env:}` | Needs a reload | One value for the process |

   Taken: (a). The secret is read once more for each call, which is one indexed row beside a
   query over the network.

   **The set-up makes them** (addition of 2026-12-25, under the same delegation). `deploy/helm/aiops/connect.sh`
   makes one service token for each of `metrics-query-http`, `logs-query-http` and `tool-traces-query`, with the read
   scope of its one signal, and writes it as the secret `service-token` of that row, for a site of the compose file
   and of the chart alike. It runs once the site is up, with the token of a person who has the role `tenant-admin`.

   | Option | |
   |---|---|
   | (a) A script after the first start, which calls the two APIs as that person | Taken. Each token has a maker in the audit chain, and no row gains a right |
   | (b) `stack-provisioning` makes them in the saga of a tenant | A row would write secrets into the scope of others, which today `admin-api` alone can (`secretsAdmin`). In `hosted` `dashboard-sync` needs that right, and its record has to settle it |
   | (c) `prepare.sh` and the chart make them before the first start | Cannot be: the key that signs them is made by the site and first signs minutes after the gateway serves it |

3. **How it is sent.** `auth.scheme` is `bearer`, the default, or `basic`. With `basic` the
   secret is `user:password`, which the row sends as HTTP Basic.

   | Option | Reaches |
   |---|---|
   | (a) Bearer alone | The gateway, and a store behind a proxy that takes a token |
   | (b) Bearer and Basic | Also a metrics server with the one kind of password that such a server has built in, which a customer of `aiops-only` may run as it is |
   | (c) Any header from the config | Everything, `X-Scope-OrgID` among it: a row could then name a tenant to a store, which only the gateway may do (decision 6) |

   Taken: (b). The end of a line behind the secret is no part of it, and a secret with no colon
   sends nothing and is `ErrDenied`. A user and password is hidden in the text of a refusal in each form
   that a store may repeat, as a token is. `basic` with no `auth.secret` is refused with the config.
   A client certificate is not offered: a store that asks for one is reached through
   the customer's proxy until somebody asks. Every other form of login ends at that proxy too.

4. **Which certificate is trusted.** `ca` is the PEM text of the authorities to trust in place of
   those of the system, for an `https` endpoint, as `telemetry-otlp` has it, through
   `dialer.Trust`. The gateway of the `dev` compose and most stores inside a company have a
   certificate that no public authority signed. The alternatives are a switch that checks no
   certificate, which gives the credential to whoever answers, and the trust store of the image,
   which an operator would have to rebuild. A `ca` beside an endpoint that is no `https`, or that holds
   no certificate, is refused with the config.

5. **A row with no `auth.secret` serves the tenant `default` and no other.** A call for any other
   tenant is `ErrDenied` before a request leaves, and the error names `auth.secret`.

   | Option | A site with one tenant and an open store | A profile with many tenants |
   |---|---|---|
   | (a) As built: nothing is sent and nothing is refused | Works | Every tenant reads one store: a leak that no log shows |
   | (b) `auth.secret` is required | Needs a secret that the store ignores | Safe |
   | (c) A gate check refuses the row in a profile that says it has many tenants | Works | Safe where the profile says so and the check runs; a row loaded in another way is not held |
   | (d) The row serves `default` alone | Works | Safe: no such profile has a tenant of that id |

   Taken: (d). The id `default` is reserved for the tenant of a site that has one, and tenant
   create refuses it (`00` section 5.1), so the rule asks nobody how many tenants there are and
   has no window at start. It stands in the client that both rows share, so a third row of a
   dialect gets it too. A read tool with a client of its own, `tool-traces-query` among them,
   holds the same rule, and its test has the two cases: `default` is served with no credential,
   and another tenant reaches no store. A tenant whose secret is missing, while `auth.secret`
   names one, was refused already.

6. **The tenant is in the credential and in nothing else that the row sends.** It never sends
   `X-Scope-OrgID`. The gateway sets that from the token (`04` section 4), and a customer's store
   that wants one gets it from the customer's proxy. A row that wrote it would be a second place
   that decides whose data is read.

7. **The credential has to be read-only**, as `00` section 5.4 has it for a customer's store. No
   probe of ours can show that it is, since the only proof is a write, so the operator states it,
   the guide of `aiops-only` says it, and for a pack `integrates` says it (`07` section 8.4). What
   the row itself promises is smaller and holds always: each call is a `GET` of a path that is
   written in the definition, with no redirect followed.

8. **The methods.** This record takes the list over from the note in `07` section 4.3. Each is a
   read of the tenant whose handle is in the context.

   | Definition | Method | Asks | Refused before it is sent |
   |---|---|---|---|
   | `metricsQuery` | `Instant(q, at)` | `query` | No time, a blank query, or one above 8 KiB |
   | | `Range(q, Range{From, To, Step})` | `query_range` | No range, or a step below a millisecond |
   | | `LabelNames(Selection)` | `labels` | No range or no limit |
   | | `LabelValues(label, Selection)` | `label/<label>/values` | The same, or a name that is no label |
   | | `Series(Selection)` | `series` | The same, or no matcher |
   | `logsQuery` | `Range(q, Range{From, To, Limit, Forward})` | `query_range` | No range or no limit |
   | | `LabelNames(selector, Range)` | `labels` | The same |
   | | `LabelValues(label, selector, Range)` | `label/<label>/values` | The same, or a name that is no label |
   | | `Patterns(selector, Range)` | `patterns` | The same |

   `Selection` is `{Match, From, To, Limit}`. An answer says when it is at its limit and repeats
   the warnings of the store. An answer above `maxBytes` is an error and never a part.

   Three more were weighed and left out, since no reader of S8a sends them: a count of the
   entries a query would read, a live tail, and the metadata of a metric. A method joins in a
   minor of the definition, with its first reader, its exchange in the corpus and its path in
   ADR-053.

9. **Who may ask.** The two keys stay open, and the rule of `00` section 4.1 is about text, not
   about trust: only a row of a connector pack or of a stack bundle writes a query, so only such
   a row injects a key. `metricsQuery` has `tool-metrics-query` and `fleet-sweeper` at S8a and
   `estate-source-series` at P2; `logsQuery` has `tool-logs-query` at S8a and
   `evidence-source-logs` at P2. ADR-047 gives the check that holds it.

10. **The other clients of the Query routes keep these rules.** `tool-traces-query`, and
    `tool-profiles-query` from S9a, have clients and types of their own, and the same config:
    `endpoint`, `auth.secret`, `auth.scheme`, `ca`, `timeout` and `maxBytes`, with the meaning
    they have here. The type of that config, its checks and the client are one, `Config` of the two
    definitions, so a rule of this record is written once. `tool-kubernetes-read` has another
    credential class (ADR-053), and a row of `tool-mcp` the one of its pack (ADR-047).

## What is built, and what is still to do

| Point | State |
|---|---|
| Decisions 1, 2, 5, 6 and 8 | Built, with the suites of the two definitions and the tests of the two rows |
| Decisions 3, 4 and 10, with `auth.scheme` and `ca` | Built 2026-12-24, with the bundle `aiops-datasources` and the three tools. No shipped profile lists the bundle at the exit of S8a, which writes its own (`test/agentrun/agentsite`). `dev` and `self-host-full` list it with the incident step of S8b, and their set-up script then writes the files of the endpoints |
| A run against live stores | One, on 2026-12-25: `make s8a-exit-compose` ran both rows on the two stores of `deploy/compose/ask-exit.yaml`, which hold the seeds of the corpora, with one instant query and one query of lines (the S8a exit report, section 4). The corpora were recorded from two pinned stores on 2026-12-23, and the suites run the rows on a server that replays them |

Caps, each provisional as in ADR-064 decision 54: `sdk/def/internal/queryapi` 450 lines, where it had 350,
since the config of the two rows and its checks moved into it, and those rows 100 each, where they had
150.

## Part 2. The kernel read of change evidence (open, P2 start)

What stands already, from `00` section 2.1 row 19, community section 6.3 D6 and `09` section 8.1:

- `change-hub` dispatches the registry `evidenceSources`, whose request is typed:
  `Read(ctx, Scope{Entities, From, To}) -> Run{Lines{At, Entity, Class, Actor, Ref}, Unseen}`. It
  holds no query text and injects neither key of part 1.
- The first contribution, `evidence-source-logs`, holds the query text and injects `logsQuery`, so
  its endpoint and its credential are those of part 1. It has no credential of its own.
- `change-hub` keeps the one mapper, the coverage lines and the rule that a row stores a
  reference to the evidence and never the line.
- The labels that it reads are frozen by ADR-025 part 4.

What P2 decides: the types of `Scope`, `Run` and `Line` as Go, and their remote form; the drop
reasons of the mapper; the wait of the first read and its debounce; the text of the coverage
lines; and the query text of `evidence-source-logs` with its bounds.

## Consequences

- `aiops-only` needs no plugin of its own to read a customer's metrics and logs: two lines of
  config for each row, and one secret.
- A profile with many tenants that forgets `auth.secret` reads nothing and says why. No profile
  has to state how many tenants it has for that.
- An operator who names a second tenant beside `default` at a site with an open store finds the
  second refused. That site puts a proxy with one token for each tenant before the store.
- The note of `07` section 4.3 points here and no longer says that every tenant reads one store.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
