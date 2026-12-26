# ADR-001: Agent secrets are stored as a plain SHA-256 hash, and rotate in place

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point that
  would have been a question to the owner has its options and the mark "decided under the
  owner's delegation of 2026-12-05". The security sign-off that `00` section 9 asks for is
  decision 1, with its reasoning, and is listed for the owner's review of the release.
- Scope: the client secret of an agent and the secret half of a bootstrap token, at rest and in
  rotation. It answers the question of `00` section 9: the sign-off for SHA-256, the amendment
  of gap-tenant-gateway section 1.4, and whether the agent reads `client_secret_file` again.
- Blocks: `auth` (S7, `08` section 2.1). Related: ADR-002 (the life of an access token),
  ADR-005 (one secret for the pods of a cluster), ADR-025 (which agent an enrolment matches),
  ADR-068 (how `auth` reads its tables).
- Citations: `00` to `09` are the files of `docs/architecture/`; "gap-tenant-gateway" is
  `docs/research/gap-tenant-gateway-and-agent-enrolment.md`.

## Context

`Enrol` gives each agent one OAuth2 client, whose secret is 256 bits of a CSPRNG and is shown
once (`00` section 2.1 row 7). gap-tenant-gateway section 1.4 proposed Argon2id for the stored
form. `00` section 2.3 replaces it by SHA-256 and leaves the sign-off to this record.

A fleet of 50,000 hosts asks for about 278 tokens a second (`04` section 2.2), and each request
compares one secret.

## Decision

1. **The stored form is the SHA-256 of the secret, with no salt, no stretching and no key**
   (decided under the owner's delegation of 2026-12-05).

   | Option | For | Against |
   |---|---|---|
   | (a) SHA-256 | One hash per token request; nothing to rotate or to lose | A copy of the table lets its holder test guesses quickly |
   | (b) Argon2id | Slows a guess | Buys nothing here and costs tens of milliseconds and megabytes for each of 278 requests a second |
   | (c) HMAC-SHA-256 under a key of the server | A copy of the table alone tests no guess | One more key to hold on the edge role, to rotate and to lose, for the same nothing |

   Taken: (a). Stretching protects a secret that a person chose. The search space here is
   2^256, which no speed of hashing brings into reach, so a copied table gives no secret back.
   A salt prevents one table of guesses from serving many rows, and there is no such table for
   random 256-bit values. The hash is no credential: the token endpoint takes the secret, never
   the hash.

   What the reasoning rests on, and so what `auth` and its suite hold:

   - the secret comes from `crypto/rand`, 32 bytes, written in base64url without padding (43
     characters), and no path lets a caller choose it;
   - the comparison is constant-time over the two 32-byte hashes, and an unknown client costs
     the same comparison;
   - the secret is in the answer of one call and in no log, event, audit detail or error;
   - a value that people choose never reaches this form. A page acknowledgement, a password or
     a short code needs a decision of its own.

2. **A bootstrap token has the same form** (decided under the owner's delegation of
   2026-12-05): its random part is 32 bytes of the same source and is stored as its SHA-256. It
   is a different credential in all else: it has a time to live, a number of uses and an
   optional CIDR.

3. **The agent reads its secret file again, so a rotation needs no restart.** Read on
   2026-12-23 in the sources of the pinned agent, v1.21.3, and of the modules it requires:

   | Token client | Where it is | What it does |
   |---|---|---|
   | `remotecfg`, `prometheus.remote_write`, `loki.write`, `pyroscope.write` | `github.com/prometheus/common` v0.71.0, `config/http_config.go`: `FileSecret.Immutable` is false, and `oauth2RoundTripper.RoundTrip` fetches the secret before each request | Reads the file at every request. A changed secret builds a new token source, so the next request asks for a token with the new secret |
   | `otelcol.auth.oauth2` | `oauth2clientauthextension` v0.162.0, `clientcredentialsconfig.go`: `Token` calls `createConfig`, which reads the file | Reads the file each time it asks for a token, so within one TTL |

   This closes the UNVERIFIED point of gap-tenant-gateway section 1.4. It is a reading of
   source, not a run of the binary.

4. **The installer still restarts the unit after a rotation, until a run has shown decision 3**
   (decided under the owner's delegation of 2026-12-05). (a) Keep the restart of `04` section
   2.2 and drop it with the case that proves the reading; (b) drop it now. Taken: (a), since
   the text asks for it while the behaviour is unproven, and a host that lost its token clients
   would say so only by silence. The cost of a restart is the batch of logs in memory (`04`
   section 2.5). The case is `TestANewSecretNeedsNoRestart` in the exit of S7: it replaces the
   file of a running agent, retires the old secret, and wants `remotecfg` and the four writers
   to go on past two TTLs with no restart. When it passes, `--re-enrol` stops restarting;
   `--upgrade` keeps the restart for its new binary. On Kubernetes the pods read the mounted
   Secret, so decision 3 also means that no roll-out follows a rotation there; ADR-005 decides
   who writes the Secret.

   **As built, 2026-12-24: the case has run, and `--re-enrol` restarts nothing.**
   `TestAHostBehindTheGateway/TestANewSecretNeedsNoRestart` gave a running agent v1.21.3 a new
   secret by `install.sh --re-enrol`, retired the old one, which the token endpoint then refused,
   and waited 31 minutes, two lives of a token and one minute. In the same process the polls and the
   writes on all six write routes went on, and none of the writes that the exit counts was lost. So
   decision 3 holds for each of its five token clients on the binary. A re-enrolment that writes
   something else too, such as another attribute, still restarts the unit, and so does `--upgrade`.
   The agent ran as a process and not under systemd, which the reading of the file does not know.

5. **A bootstrap token opens a line of its own, and a rotation stays in the line of the secret
   that asks for it** (decided under the owner's delegation of 2026-12-05). A line is what one
   holder of the agent id has, a machine or an enrolled cluster. An agent has at most two lines,
   and a line at most two secrets: the one in use and, during a rotation, the new one beside it.

   `00` section 2.1 row 7 has the old secret retire after two TTLs without use, and `04` section
   3.1 drops a new one that nobody used for 24 hours. Neither says what a second rotation does
   to a pending one, nor who may end a secret that another machine holds. "In use" is a token
   request or a call of `Enrol` within the last two TTLs. The older secret of a line retires
   once the newer one has been used and the older is not in use.

   An enrolment with a client secret is a rotation:

   | Found in the line of that secret | What happens |
   |---|---|
   | One secret | The new one stands beside it |
   | Two, the newer never used | The newer is replaced. The caller holds the older, so an earlier run of the same holder died before it wrote its file |
   | Two, the newer used once and not in use | The newer is replaced. The caller holds the older: the host went back to an earlier copy of its file |
   | Two, the older not in use | The older retires, the newer takes its place, and the new one stands beside it |
   | Two, both in use | 409 with `Retry-After`, and nothing changes: a roll-out is under way, and the caller holds a valid secret |

   An enrolment with a bootstrap token whose match (ADR-025) finds an agent:

   | Found at the agent | What happens |
   |---|---|
   | No line: an enrolment was cut off between its two writes (ADR-068 decision 5) | The first line opens |
   | One line, whatever its state | A second line opens beside it, with the new secret, and nothing ends |
   | Two, one with no use for 30 days, counted from its issue where it had none | That line ends, and the new one takes its place |
   | Any other two | The match does not hold, and a new agent is created: two machines already share the id |

   A line that opened beside another and whose secret nobody used for 24 hours is dropped, as a
   new secret is. The first line of an agent never ends by itself.

   A pending secret says nothing of who has it. The installer enrols, then fetches a package
   for up to half an hour, then starts the unit, so the secret of a second machine is unused
   for minutes after its answer. And a host may be off for longer than two TTLs, for a repair
   or a weekend. So neither state lets a stranger to the line end it.

   | Option | A third clone enrols while the second fetches its package | A host is off for an hour while a second machine enrols under its id |
   |---|---|---|
   | (a) Two lines, as above | It gets an id of its own | Both keep a valid secret |
   | (b) Two secrets of the agent, whoever asked for them; the newest replaces an unused one, and the older retires after two TTLs | The second machine is locked out after its install said that it runs | The host is locked out, and its own secret cannot bring it back |
   | (c) As (b), with an older secret that retires only for a caller with a client secret | It gets an id of its own | Whoever enrolled rotates once more with the secret just given, and the host is locked out |
   | (d) The newest always wins | The second machine is locked out | The host is locked out |

   Taken: (a). Under (b) to (d) the holder of a bootstrap token ends the live secret of a host
   whose machine id and name it knows. With two lines a bootstrap token adds a secret, and takes
   one away only from a machine that nobody has seen for 30 days. The 30 days are longer than a
   holiday shutdown; a shorter time locks out hosts that come back, and a longer one gives more
   reinstalled hosts a new id. The costs: a host that is installed anew twice within 30 days
   gets a new id the second time, unless an operator retired the line of the installation
   before; so does the third run of an installer that died twice within a day; and up to four
   secrets of one agent are valid.

   `RevokeAgent` ends all of them at once. An operator retires one line, or the older secret of
   one, with the same command and a flag, which `00` section 2.1 row 7 calls the explicit
   retire.

6. **gap-tenant-gateway section 1.4 is superseded** in its Argon2id form, in its re-enrol with
   a bootstrap token as the only rotation, and in the UNVERIFIED point above. The research file
   stays as it was written; `00` section 2.3 names the departure and points here.

## What a leak gives

| Lost | Reach | What ends it |
|---|---|---|
| The table `auth.agent_client`, a backup of it included | No secret and no token | Nothing to do for the secrets |
| The file of one host | Tokens of that agent: writes and its own configuration, in one tenant | Revoke or rotate the agent; within one access-token life (ADR-002) |
| A bootstrap token | New agents in one tenant, while it has time and uses, from its CIDR; and one more line for an agent whose machine id and host name the holder knows, bounded by decision 5: it ends a line that nobody used for 30 days, and no other | Delete the token; retire the line, or revoke the agent, that `agent.re_enrolled` names (ADR-025) |

## Consequences

- A check of a secret is one indexed read and one hash, and a token request makes two of them, one
  in the verifier (ADR-068, as built, `auth-endpoints`), so the figure of S7 at
  300 requests a second measures the database and the signature, not the hash.
- `auth.agent_client` has one row for each line of an agent, with its two hashes and the last
  use of each, and the token endpoint writes the last use. It writes once a minute for each
  secret at most, so a poll is no write each time. A token request reads the rows of its client
  id and compares its one hash with each hash there, all of them each time.
- The suite of `tokens` holds decision 5 row by row, on PostgreSQL, with two enrolments at
  once. Two cases are the ones that tell (a) from the others: three machines with one machine
  id and name enrol, and only then ask for their first tokens, and all three get one; and a host
  that is off for an hour, while a second machine enrols under its id, asks for tokens and
  rotates twice, gets its token when it is back.
- An operator who reads the database can hand nobody a secret. Support cannot recover one
  either: a host that lost its file enrols again.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
