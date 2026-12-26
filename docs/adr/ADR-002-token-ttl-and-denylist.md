# ADR-002: Access tokens live 15 minutes, and no list of revoked agents is kept

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** The measurement
  at 300 token requests a second belongs to the exit of S7 (`08` section 2.1). It records a
  figure and has no threshold before S9b, so this decision does not wait for it; "When to open
  it again" says which figure would reopen it.
- Scope: how long the access token of an agent lives, what revokes one, and what the `jti`
  denylist holds. Blocks the test at 300 requests a second and the row `auth`.
- Related: ADR-001 (the client secret), ADR-068 (what the gateway renders, the two issuers).
- Citations: `00` to `09` are the files of `docs/architecture/`; "gap-tenant-gateway" is
  `docs/research/gap-tenant-gateway-and-agent-enrolment.md`.

## Context

An agent holds one client and five token clients: its configuration and four writers. The
gateway verifies a token against the keys in its own file and asks nobody (`00` section 2.1 row
7), so a token is good until it expires, whatever the kernel has decided since. The life of a
token is therefore both the delay of a revocation and the time a host keeps writing while
`kernel-db` is down.

| Life | Token requests a second at 50,000 hosts | A revoked agent goes on for | Writes survive a database outage of |
|---|---|---|---|
| 5 min | 833 | 5 min | 5 min at most |
| 15 min | 278 | 15 min | 15 min at most |
| 60 min | 69 | 60 min | 60 min at most |

A client asks for a new token shortly before the old one ends, so an outage is survived for
between nothing and the whole life, by the moment at which it starts.

## Decision

1. **The access token of an agent lives 15 minutes, and no revoked agent is listed at the
   gateway** (decided under the owner's delegation of 2026-12-05).

   | Option | For | Against |
   |---|---|---|
   | (a) 15 minutes, no denylist on write routes | Revocation needs nothing at the gateway; the text of `00`, `03`, `04` and `08` as it is | 278 requests a second at the size of hosted |
   | (b) 60 minutes with a denylist on write routes | A quarter of the token requests | Each revocation becomes a render, a listener replace and a drain at every replica; the listener file, which a key rotation needs too, grows with the fleet instead of with a few integrations; and a render that does not land leaves a revoked host writing for an hour |
   | (c) 5 minutes, no denylist | A faster revocation | Three times the requests, and a restart of the kernel or the database soon stops writes |

   Taken: (a). It is the value of every text of the set, one revocation mechanism is enough,
   and the file that carries the signing keys never grows with the number of agents.

2. **What the bound is.** A revoked agent gets no new token at once, and a token it holds is
   accepted until its `exp` plus the clock skew that the pinned proxy allows, which is 60
   seconds where the render names none (`clock_skew_seconds` of its JWT filter, v1.40.2, read
   in its source). So the bound on a revocation is 16 minutes from the last token. The render
   keeps the 60 seconds: a host whose clock is a little wrong would otherwise lose data by a
   4xx, which `04` section 4 forbids. `retire_after` of a signing key is one TTL and that
   minute after the switch, for the same reason.

3. **The denylist holds the tokens that outlive the TTL**: service tokens, by their `jti`,
   until their `exp` (`00` section 5.4). An agent token is never in it. The gateway applies the
   deny policy on every route that takes a token and not on the query routes alone (decided
   under the owner's delegation of 2026-12-05). (a) Every route with a token; (b) the routes
   that accept service tokens, as the table of `04` section 4 had it. Taken: (a): the
   conformance text of `04` section 4.1 already asks for 503 on a write route with a revoked
   `jti`, one policy is easier to prove than two, and a scope given by mistake does not open a
   hole.

   **It holds 6,000 tokens at most, of all tenants** (2026-12-24, decided under the owner's
   delegation of 2026-12-05). The list is in one file with the keys of the gateway, which a
   ConfigMap bounds to a mebibyte: an entry takes 158 bytes, and past some 6,600 of them no
   render landed any more, so no later revocation and no new signing key reached the gateway,
   while the command said that the token had ended. `RevokeService` now refuses one more than
   6,000 with `ErrDenylistFull`, and the file keeps its room for keys and routes. (a) That; (b) a
   warning alone, which leaves the state as it was; (c) a list in a file of its own, or a filter,
   which the gateway has to be shown to take. Taken: (a), until a site comes near it: an entry
   leaves with the `exp` of its token, so a pipeline that makes and revokes a token for each of
   its jobs gives it a short life, `--life 1h`, and does not revoke it. Dropping a signing key
   ends every token that it signed. A bound for each tenant is due before there is a second one
   (S4b, S9b).

4. **Every token has an `exp`** (decided under the owner's delegation of 2026-12-05). The
   gateway refuses a token without one, and a denylist row leaves the render when its token has
   expired, so an endless token would need an endless row. `00` section 5.4 has the service
   token of a self-host "long-lived": it is minted for 365 days unless the operator names
   another time, and `auth` raises the tenant event `service_token.expiring` 30 days before it
   ends, since the dashboards of a site go blank with it. `router` makes a notice of it, which names
   the token and how the next one is made. In hosted it lives 30 days, as `00`
   says. Not chosen: a token without `exp`, and a proxy that accepts one.

5. **An emergency goes through the signing key.** Dropping a key ends every token it signed as
   soon as the render lands, in place of one row per token (`04` section 3.2 `keys`). Writers
   get 503 and retry with a new token.

## When to open it again

- The S7 figure shows that one replica cannot serve 300 requests a second with 99.9 % success,
  and more replicas do not help, since the database or the signature is the limit.
- A customer asks for a revocation faster than 16 minutes in writing.
- Hosted has its client table (S9b), which serves tokens through a database outage: the third
  column of the table above then no longer speaks for a longer life.

## Consequences

- `auth` needs no path from `RevokeAgent` to the renderer. `gateway-renderer` renders again for
  a change of the denylist, and the denylist changes only with service tokens.
- The suite of `tokens` refuses a revoked agent at the next token request and checks the 15
  minutes in the claims. The proxy suite of `gateway` refuses an expired token.
- `make token-load` runs 300 requests a second for five minutes and writes the success rate and
  the p99 into the S7 report. The targets of `00` section 5.5 become a gate at S9b.
  Measured on 2026-12-24, one process on a shared host with 128 logical processors and the files of
  its database in memory: 90,000 of 90,000 requests answered with a token, p99 7.0 ms
  (`docs/design/s7-report.md`, section 2). The first point above is not reached by it.
- gap-tenant-gateway section 8 Q1 is answered.
