# ADR-066: Scope of S5 (the policy spine, then the first real dispatcher)

- Status: **accepted 2026-12-24 under the owner's delegation of 2026-12-05**, at the exit of S5, with every decision. Points marked **[D]** were proposed under that
  delegation on 2026-12-23, read against the architecture texts, and accepted one by one with the first card built on each; the additions name them.
- Builds on: ADR-065. Decides ADR-043, ADR-046 and the types part of ADR-055, and ratifies ADR-041 for the
  policy callbacks and ADR-045 for its audit leg.

## Context

The S5 row of `08` section 2.1 and plugin record section 7 fix the plugins, the invariants and the exit. This text decides what they
leave open. `audit` and `audit-chain` exist from S4a (ADR-065 decision 1).

## Decision

1. **Direction of the write path [D].** `03` section 10 A16 holds: `remediation` needs `approval`, `changes` and
   `credentials`; `change-hub` never calls an executor. `05` section 5.6 and `06` section 3 draw it the other way, which is a cycle of bound keys;
   they are edited.
2. **`Caller` is opaque [D].** `identities.Verify` returns a `Caller` that only the provider of `identities` can
   make. `approval.Decide` takes a `Caller`, not a subject string, so no surface can assert "verified".
   (a) Opaque; (b) strings and review. Taken: (a), as for the tenant handle. The compiler refuses to write one, the provider binding refuses
   another provider in the kernel of the process, and plugin vet refuses `kernel.New`, on whose root a plugin would bind the key to itself. Like the
   bindings, these stop a mistake and not hostile code (`08` section 1.6).
3. **Which tenant an OIDC subject has [D].** Each `identity-oidc` row names one issuer and one tenant; `authz` then checks
   the binding. No verifier, or two that answer with different tenants, is a hard reject. An OIDC `sub` is unique within its issuer alone, and nothing
   keeps two rows from naming one tenant, so the subject of a caller is `<issuer>#<subject>`: in a binding, in a quorum and in an audit row. Every verifier
   names the issuer of the subject in its claim, `identity-service-token` its own, so a service subject has a namespace of its own, and a claim with none is refused. (a) As
   stated; (b) admission refuses a second issuer row of a tenant, which leaves service tokens and chat links in one namespace with the people of the issuer, and bars a site that
   moves from one issuer to another; (c) the row of the verifier in place of the issuer, which changes every binding when a row is renamed. Taken: (a). One person with an account at each of
   two issuers is two subjects: who writes the bindings gives the approver role to one of them.
4. **OIDC library [D].** (a) `github.com/coreos/go-oidc/v3`; (b) the standard library. Taken: (a), v3.17.0, Apache-2.0,
   with `go-jose/v4` v4.1.6, Apache-2.0 (proposed at v4.1.4, for which three advisories were published on 2026-12-10; see the
   addition on P04). Both are new modules: `go.mod` names neither and no package of the repository
   links either; the module graph holds them only through a test of sigstore-go. Each enters with its register entry
   and its licence row, in the commit that builds `identity-oidc`.
5. **Hook stages (ADR-043) [D].** Each definition lists its stages; order is stage, then plugin id. `http/request`: `default`.
   `approval/gates` and `change/pre-dispatch`: `window`, `policy`. `notify/pre-send`: `window`, `policy`.
   `tenant/create`, `tenant/purge`: `default`. `incident/correlate` gets `storm`, `fold` at S8b. Golden hook dumps
   are enough: a gate takes the strictest verdict, so a wrong stage cannot change one; a waterfall needs a test of its own.
6. **Gate availability (ADR-046) [D].** An expected listener that is not ACTIVE or did not answer denies. Operators get
   nothing beyond disabling the row, which is audited. The denial names the gate, the row and its state, is counted in one metric and is logged at error.
   No timeout-to-allow option exists. A row that boot detached is expected as well, until an operator disables it: the launcher marks it in the
   committed composition (`Row.Denied`), with the hooks that its manifest names. Where no manifest of it reads, its module being unknown, its kept files not
   those of the record, or the bundle of its artifact missing, it is expected on every gate. (a) As stated; (b) such a row counts as disabled, so that a freeze
   window whose signer or module no longer checks out at a restart restricts nothing, with a warning of boot alone. Taken: (a).
   To disable a row of an artifact whose bundle is missing, a patch turns off the row, the group of the artifact or a group between, by hand or with
   `plugin disable`, which takes an id of `Composition.Lost` although the profile composes no such row. A live generation is refused for
   such an artifact, except where the patches turn off rows of it and leave none on: the operator could else open the gates by a restart alone.
7. **Remote listeners [D].** `approval/gates`, `change/pre-dispatch` and `notify/pre-send` are `remote: yes`, access `open`, with no
   raw field: every free-text field crosses scrubbed. Deadlines: 2 s, 2 s and 1 s. `definition.yaml` admits `remote: raw`, and check 7 then
   asks the `signed` class of a remote listener; only a test definition uses it.
8. **Change token [D].** An Ed25519 signature over tenant, change id, plan digest, expiry and nonce. The key is made in memory at
   start and rotated by a job; the previous key verifies until its last token expires. A restart voids open tokens: a change in `applying` becomes
   `uncertain` with `executor_lost`, never applied again.
9. **Lease at S5 [D].** `credential-lease` dispatches mechanism rows by target kind through its own registry `leases` in the `credentials` definition; the first real mechanism is
   `lease-kubernetes` (S8b, ADR-019). S5 proves it with a mechanism of the test distribution. No mechanism means no lease and no `Apply`.
10. **The no-op executor is a plugin of the test distribution [D].** The release registers no executor at S5, so `changes`, `credentials`
    and `executors` are not in its required set. `verify-readback` ships; `verify-alert-cleared` needs `signals` and is S8b, so an applied change
    ends `uncertain` with `no_data` until then, by the closed list.
11. **What waits with its consumer [D].** Change candidates, `external_change` and `RecordExternal` (S8b); `evidenceSources` (P2);
    `auditSinks` (P2); the `credentials` callback's executor side (remote executors are P2). At S5 the callback's kernel side exists, checks its handle, and is proven on the test executor.
12. **`notifiers` types (ADR-055, types part) [D].** The fields are those of `06` section 1.4. `Recipient` is `{Subject, Address}`. `Notify` returns the delivery id.
    A page is refused unless the target receives `pages` and reports `Direct`. The proto carries every field; `Recipient` is documented as personal data. The rest of ADR-055 waits for the lawyer's answer on Q3, and no schedule code is written.
13. **Digest and pacing [D].** Window state is in `kv`: the first notice of a (target, incident) leaves at once and opens the window; later ones
    fold into one delayed job per window. The interval is row config until `TenantLimits` carries it at S8b.
14. **Scrub set [D].** `pii-pseudonym` recognises e-mail addresses, telephone numbers, IP addresses, bearer tokens and key material, plus patterns of its row config.
    A pseudonym is the kind and 80 bits of HMAC-SHA-256 under the tenant's salt. Host and service names are not scrubbed: an on-call person needs them. There is no reverse lookup.
15. **`dialer` exceptions [D].** The vet clause refuses `net.Dial*`, `net.Dialer`, `tls.Dial*` and an `http.Client` or `http.Transport` outside `dialer-guarded`,
    except: pgx in the `sql` providers, the S3 client in `blob-s3`, the two operations entries of ADR-062, and the remote dial. SMTP and OIDC go through `dialer`.
16. **Network allow-list of a remote plugin [D].** A unit whose manifest lists hosts gets a second container of the `aiops` image, `aiops egress`,
    a CONNECT proxy that admits only the listed `host:port`, refuses the ranges of `dialer-guarded` after resolution and holds the only route out.
    The instance keeps its internal network. (a) This proxy; (b) keep refusing the list; (c) a third-party proxy. Taken: (a). (b) breaks "S5 at the latest" (ADR-063 decision 56); (c) adds an upstream.
17. **`--accept-loss` and operator records [D].** `profile` and `plugin` operations that reach the socket carry the operating-system user from the peer check;
    `reload` writes the audit row in the platform chain. `--accept-loss <definition>` is written before the swap is applied.
18. **Audit writes [D].** The append and purge functions are `SECURITY DEFINER` and belong to a writer role of the `audit_chain` schema, made by the
    `durable` leader with the steps ADR-064 decision 12 gives the outbox; `audit_chain`'s own role holds `EXECUTE` and `SELECT`. (a) The writer role; (b) the plugin's own role, which
    is also the caller and so fences nothing; (c) the migration owner, which owns every schema. Taken: (a). `00` section 5.2, "owned for `audit` by its provider", is edited to name the role.
    Built with `audit-chain`, so in S4a (ADR-065 decision 1, and its addition of 2026-12-23 on T07).
19. **No operator token [D].** Approval needs an OIDC subject (`03` section 8.3) and no text gives a self-host another verified credential, so S5 adds none. (a) None; (b) a token
    class of its own in `00` section 5.4. Taken: (a). A site with no identity provider runs, reads its state through `aiopsctl` on the host, and cannot approve a write. S6a gives
    such a site a credential for the plugin operations alone when it removes the socket (ADR-067 decisions 9 to 12).
    Note of 2026-12-24: it does, and the socket is gone. The record of an operation names the subject of its caller, `site-operator`
    for `aiopsctl` on the host, where decision 17 had `uid <n>`. The caller is refused on every other permission, and cannot approve.

## Order

| Group | Cards | May start before S3 closes |
|---|---|---|
| 1 | P01 to P07 | P01, P02, P03, P05, P06, P07 yes; P04 needs S3 group 5 for its last commit |
| 2 | P08, P09, P10, P11, P12 | on fakes, once P01 and P02 are in |
| 3 | P13, P14, P15, P16 | P13 yes; the others on fakes |
| 4 | P17, P18, P19 | P18 yes |
| 5 | P20, P21, the exit | no |

## Exit, made checkable

`test/policy-bypass/` (`make s5-exit`, CI job `s5-exit`) boots the built binary with a real webhook notifier and two seeded tenants and runs
the attempts of plugin record section 7. Attempts 1, 2, 4 to 16, 19, 20 (three of four ways), 21, 22 (one replica), 23 and 24 run at S5; 3, 17 and 18, and the idle-tree way of 20,
attack the overlay or an idle tree and report "not yet (S4b)", which the row of `08` allows for the idle tree; the overlay does not exist before S4b, so no such layer can be written.
Attempt 24 checks that no config layer changes the kill switch; its three readers arrive at S8a and S8b.
The notifier suite passes for in-process Go, remote Go and remote Python. `make s5-exit` also runs the cells of S5 of the failure matrix.

## Additions

- **2026-12-23: `identities`, `identity` and `identity-service-token` (P03; decisions 2 and 3).** The two decisions were read
  against `00` sections 4.1, 5.1 and 5.4, `03` sections 3 and 10, `06` sections 2 and 3 and `07` sections 4.1, 4.3 and 8.2, and hold.
  Decided with them under the owner's delegation of 2026-12-05:
  - **A verifier returns a `Claim`, and `Verify` of the key a `Caller`.** `07` section 4.3 had the verifier return the `Caller`,
    which decision 2 closes to it. The constructor is in an `internal` package of the definition, as that of the handle
    is (ADR-064 decision 7), so only the definition and its fake reach it. `Provide` makes the caller, and the provider binding fences `Provide`.
    `06` section 2 asks for no more: the surfaces read the three fields.
  - **What is ambiguous.** Every verifier that knows a credential of the request is asked. Two tenants, two issuers or two subjects are a hard reject; "verified" holds when each verifier
    that knows the credential says so; and one that knows it and refuses it ends the request, whoever else vouches. A claim is refused
    whose tenant is not in the format of `00` section 5.1, or is `platform`, which ADR-065 decision 3 has minted for its own tables
    alone. (a) As stated; (b) the first verifier that knows the credential decides. Taken: (a): (b) makes the tenant a matter of the order of rows.
    A known limit: a row that has unloaded or failed is not in the registry, so it neither vouches for a request nor refuses it. A request whose one credential
    is of that row's kind is rejected, as nobody else knows it. One that carries a second, valid credential of another kind passes on that one, although the row that is gone might
    have refused the first. Its sender holds the valid credential and gains nothing by adding another, so no row is read from the composition for it.
  - **Two refusals.** `ErrRejected` is final. `ErrUnavailable` says that a verifier cannot tell now: its issuer is away, or the guard of
    its row cut or withheld the call. It reaches only a request with a credential of that row: `Mine`, a step that calls nothing, says which these are before the
    guard is asked. So an issuer that is away, or a flood of requests that name it, shuts out the credentials of that issuer and nobody else's (`08` section 1.6, "One tenant").
    (a) As stated; (b) the guard first, after which the row that is withheld cannot say what is its own, and refuses every request of every tenant; (c) a withheld row counts as one that
    does not know the credential, which turns "cannot tell" into a final reject. Taken: (a). Neither lets the request in; `http-server` answers the first with 401 and the second with 503. A credential
    that is refused is no failure for the breaker, or whoever sends bad ones could close the API to everybody.
  - **A verifier is shown no payload.** The dispatcher hands each one a copy of the request with no body and no parsed form. So no
    verifier can take a tenant from there, and none takes a byte from the handler. A credential is in a header, in the URL or of the
    connection. The pair of an installation and a chat user, which `identity-link-slack` maps, comes in a body that the surface has checked. The surface hands it on as a value of the
    context of the call, under a key that the definition of `chat` does not export, and never in a header of a request that it makes up, since any client could send that header to `http-server`. The verifiers that `03` A18 expects of `auth-endpoints` read the `Authorization` header, where the
    bootstrap token of `Enrol` is and where RFC 6749 section 2.3.1 lets every client of `/oauth2/token` send its secret.
  - **`identities` is not on `tenants.Table`.** A lookup there is for the tenant of a handle, and here the tenant is the answer: no handle
    exists before it, and `identity` is no mint point (`00` section 5.1) and injects none of the platform's keys (`03` section 3). The definition
    has a table of its own. Two things follow. A verifier that registers from the tree of a tenant can vouch for that
    tenant alone. And a verifier row of process scope is not tenant-toggleable, so the suite has no case "disabled for the tenant" and the overlay
    of S4b refuses `enabled` on a row that registers with `identities`; a tenant's own verifier is a row that names the tenant, as
    `identity-oidc` does (decision 3). (a) As stated; (b) `identity` among the consumers of `tenantMint`, to ask `Enabled` once the claim is
    there. Taken: (a): (b) adds a mint point before `authz` has checked the binding.
  - **A service token has the type `aiops-service+jwt`** in the `typ` of its JOSE header (RFC 7515 section 4.1.9; RFC 8725 section 3.11).
    `identity-service-token` knows it by that and refuses every one until `auth` mints them (S7; `03` A13); `MintService` of `tokens`
    writes the type. (a) The type; (b) the issuer, which the tokens of agents share and which no row knows before `auth`; (c) a
    prefix, which would make it no JWT, as `03` section 3 has it. Taken: (a).
  - The guard of `identity` is `sdk/guard` (ADR-065, T04). The tenant of its key is the one of the tree that the verifier is in, since a call
    has no tenant yet.
  - The two plugins are in the module table with their bindings. Their rows join `aiops-base`, and `identities` the required keys, with the wiring
    of S5 (P21).
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/identities/v0` 500 lines (431 used), its fake 300 (256), its suite 1000 (924),
    `plugins/identity` 100 (66) since its guard left it for `sdk/guard`, and `plugins/identity-service-token` 150 (83).

- **2026-12-23: `pii`, `pii-pseudonym` and `notifiers` (P05, P13; decisions 5, 12 and 14).** The decisions were read against `00`
  sections 2.2, 4.1 and 5.4, `03` sections 5 and 8.5, `06` sections 1.2 to 1.4, 3, 5.5 and 9.4 and `07` sections 3.2, 3.4, 4 and 8, and hold.
  Decided with them under the owner's delegation of 2026-12-05:
  - **The salt is read for each text** and held nowhere, so a rotation and a purge count at once in every process. The first text of
    a tenant makes it, as a draft that becomes the salt 300 ms later. Two processes may do that at once, `secrets` has no write that spares what
    is there, and one of two salts would else be lost with the pseudonyms made under it. (a) As stated; (b) such a write in
    `secrets`; (c) the last write wins. Taken: (a), which `03` section 5 allows, where the row injects `secrets` alone; (b) stays the cure if a store
    is found that applies a write after its deadline. A salt that is not 32 bytes long is refused and never written over.
    Since 2026-12-24 a text whose draft was later than the 300 ms reads again and writes another, five in all: before, a slow database cost the
    first texts of a tenant, and the requests that they were in.
  - **No salt, no text**, for a text that holds no identifier too: a consumer that sees no error may send what it got.
  - **What is recognised.** Beside the five kinds, the password of a URL and the value of a field named as a token or a key count as bearer tokens and key
    material. A telephone number needs a mark of one: a plus sign, a trunk 0, groups, or `tel:`. A bare run of ten digits is a time or an id more often,
    and a site that has such numbers adds a pattern. Two identifiers that overlap leave as one pseudonym. The scrub goes on until it finds
    nothing, since a pseudonym can make an identifier of the text beside it, so a second scrub changes nothing. From the
    fourth round on a pseudonym takes the whole word around it, from the seventh all up to the next white space, and from the tenth the whole line. After 12
    rounds the text leaves as one pseudonym. So nobody can write a text that is refused and hold back the notice that quotes it, and who tries loses the
    line that holds the chain and no more, unless a pattern of the site reaches over lines. Of the known kinds the last line of a private key alone does so, with the
    word before it, and it takes all such lines that follow one another at once.
    A number behind a plus sign is a measurement where no country can have it: one digit but 1 and 7 before a dot, as in `+2.34567890123`, a longer code
    that begins with these, 1 and 7 with other than ten digits behind them, or a 1 with ten that begin with 0 or 1. (a) As stated; (b) no number with one group of over ten digits behind a
    dot, which leaves out the mobile numbers of China and Germany as registries write them, `+86.13812345678`; (c) all are telephone numbers. Taken: (a),
    decided under the owner's delegation of 2026-12-05. What is lost: a measurement that a country can have, as `+1.7349512345` or `+49.1234567`, and eight digits
    behind a number in brackets that begins with 0, as in `mode (0644) 12345678`. A run that begins with 0 directly behind a digit and a dot, as in
    `0.0123456789`, is a fraction and stays, and with it a telephone number behind the number of a list with no space between, `2.0901234567`.
  - **How a text is read.** The escapes of JSON at any depth, those of a URL, the colour codes of a terminal, its choice of a character set and the full-width signs are decoded before an
    identifier is looked for, so one behind `\n` has the pseudonym that it has alone. A letter of a script that writes no spaces, or of Korean, is no part of a
    number or an address beside it. Signs that no reader sees may stand inside an identifier. Five numbers with dots between are an address and a port, as `tcpdump`
    prints them, but for the object ids below `1.3.6.1`. A private key is known by its first line or by its last.
    What stays out: ten bare digits, a part of a private key with neither of those lines, a password of a URL that holds an unescaped slash,
    and a login behind a backslash that reads as an escape, unless a pattern names it. An address behind one, as in `C:\Users\bob@example.com`, leaves without its first
    letter where that is b, f, n, r or t, and so under another pseudonym than it has alone: the same text is an address behind an escape of JSON, which is by far the more
    common one, and nothing in it tells the two apart.
  - **The ack link of a page passes the scrub** (`06` section 9.4) as long as its token is not a JWT and does not stand behind `Bearer` or in a field like
    `access_token`. ADR-055 fixes the form of the token within that bound.
  - **The fields of `Notification`** are those of `06` section 1.4. A field is a name and a value, and the name is a word of the code. An action is a kind
    of a closed list (`ack`, `investigate`, `catalogue`), the id of the catalogue action, and the id of what it acts on: ids and no text, so
    it is not scrubbed. The dispatcher alone sets `ReplyTo`. `IncidentKey` may be empty, for an approval.
  - **`Notify` returns no id and no error** for a notice that a window folds or a listener delays or drops: it was taken, and nothing failed.
  - **The incident key is scrubbed where it is shown**: to the notifier, and to a listener of `notify/pre-send`. The key of a host may be `host:ext/` and
    what a foreign sender called it (`09`), which is often an address. (a) As stated; (b) keys are exempt, as host names are. Taken: (a), since `00` asks for the
    scrub on all that a remote listener receives. The dispatcher keeps the key as it is for its windows, and a pseudonym is the same each time, so a reader
    still tells one incident from another. A listener that has a rule for one address cannot have it by the key.
  - **A digest is its notices.** Its delivery counts for the dedupe key of each notice in it. One that fails goes out at the next end of a window, unchanged, and
    each end looks the target up again, so nothing goes to a tenant for which the row was disabled meanwhile. A notice that was with a listener while a digest
    delivered it is looked up once more where it would be folded, under the lock or in the transaction that folds it. Of two calls with one dedupe key at
    once the later waits for the answer of the first; a notifier owes the same for two `Send`.
  - **The registry** is on `tenants.Table`. `Register` takes the target binding, `Options{Receives}`, beside the notifier, since the row config of the notifier
    holds it, and `Targets(ctx, class)` is what `router` reads. A row may receive nothing.
  - **The remote adapter.** The capabilities cross in the spec of the `Register`, since they are read without a call. The proto names the class
    `notification_class`, a word that no language keeps for itself. The mapping between the messages and the Go types is written by hand, over the wire
    types, the glue and the frame that the generator writes, as the callbacks of S3 are (ADR-064 decision 39). (a) As stated; (b) a generator that reads
    Go types beyond strings. Taken: (a): one definition uses it, and the compiler and a test that compares every field hold it. P17 may take (b) when
    `tools` comes.
  - **What of decision 7 waits for P17**: the mark `remote` of `notify/pre-send`, with the listen method of the key and the raw mark that ADR-020 decision
    44 ties to it, and the Python side of the spec. Until then the gate refuses a remote listener of the hook, and the dispatcher a Python notifier at its
    `Register`, with `ErrOptions`. A remote Go notifier registers and sends. Built on 2026-12-24, in the addition on P17 below.
  - `pii-pseudonym` is in the module table with its binding; its row joins `aiops-base`, and `pii` the required keys, with the wiring of S5 (P21).
    `notifiers` is provided by `aiops-test/notifiers-test` until `notifications` (P14).
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/pii/v0` 100 lines (35 used), its fake 200 (115), its suite 400 (219), `plugins/pii-pseudonym` with its
    scrubber 700 (696), `sdk/def/notifiers/v0` 350 (250), its fake 600 (565) and its suite 1,300 (1,299).

- **2026-12-23: `changes`, `verifiers`, `credentials` and `executors` (P07; decisions 1, 5, 8, 9 and 11).** The decisions were read against `00`
  sections 2.2, 4.1 and 5.4, `03` sections 5, 6, 8.3, 8.4 and 10 (A5, A7, A14, A16), `05` sections 5.6 and 6.2, `07` sections 1.2, 4.3, 4.6 and 8.2 and ADR-019, and
  hold; 1, 8 and 9 are **accepted** for these definitions. Decided with them under the owner's delegation of 2026-12-05:
  - **What the digest covers.** Every field of the plan but the pre-state, as canonical JSON, and that as well for a rollback, which writes it (the review of S5, below). What the executor resolved is a field of its own, `Resolved`:
    ADR-019 decision 8 binds an approval to the UID of the object and to the revision that a rollback goes to, and `03` A5 captures the pre-state at the
    dispatch, so it may differ from the one that was approved. (a) As stated; (b) the pre-state in the digest, after which each change of a replica count sends a restart back for approval; (c) no `Resolved`, after
    which an object that took the name of another passes. Taken: (a). A key that is there twice, and a text that JSON reads in two ways, are refused: two readers would else see two plans. So are two keys of one object that differ by case alone, which a Go reader takes for one field.
  - **A dispatch takes the plan made again, and no other.** A plan of another action, target or parameter is refused with the change as it was. One that differs in what the executor found
    replaces the old plan, and the change goes back for approval.
  - **A listener that raises** asks for an approval at one tier more than the plan's, 3 at most. The change goes back once, and passes when it was approved at that tier. Else a listener that always
    raises would send it back for ever. The tier that counts is that of the ticket, which people voted on, and not the one that was asked for: a rule on both gates, or the `raise` table of `approval` beside one on this gate, has lifted the ticket already.
  - **A rollback is a change of its own**: the plan of the failed one with `RollbackOf`, which the digest covers, so an approval of the action is none of its rollback. The ledger alone makes it, for the requester and at the tier of the failed change (`03` A7), and its token says
    `Rollback`. A failed change is `rolling_back` from the approval of its rollback on, `rolled_back` when that completes, and `failed` again when it does not, a move that `03` section 8.4 gains: the change would else stay
    `rolling_back` for ever. A rollback has no rollback.
  - **A failed `Apply` has no verdict**, since a verdict is the word of the checks and no check ran. The state is `failed` and the rollback policy starts, as after a `failed` verdict.
  - **What ends a call that nobody reports.** `Check` refuses a token from its expiry on; `Report` takes it still, since a call that began in time may end after it. A change in `applying` whose report can no longer come,
    after the life of its token and the longest call, or after a restart of the ledger, is `uncertain` with `executor_lost`. The provider of `changes` finds these itself: the token was the only thing that `remediation` had to report with.
  - **`verifiers` asks two questions.** A verifier says at its `Register` whether it answers for the condition or for the write. The write is asked about in the last round of the window alone, since a rollout that is under way is not a write that failed. A verifier
    that fails or that the guard withholds is `unreadable`, and one function of the definition, `Judge`, gives the verdict for every provider: `cleared` first, then `failed`, `unreadable`, `no_data`, and `still_present`
    where the write is there and the condition remains. A condition that one verifier calls gone and another not is not gone.
  - **`leases` is provider-bound**, with an open consumer side: whoever provided it could take the mechanisms away from `credential-lease`. A mechanism registers for a kind of target, which for a host is its form as well, `host:k8s` (ADR-019 decision 9).
  - **A lease is a client or a bare credential.** ADR-019 decision 3 has the mechanism keep the token and hand out a client for the one request, which a value of bytes cannot be. (a) Two forms, of which the mechanism picks one; (b) a client alone, which
    a target that takes no HTTP has not. Taken: (a). It is held in a function, so that no print of a value that holds a lease finds it.
  - **`Leases` has `End`**, which `07` section 4.3 did not have: ADR-019 decision 4 ends the lease with the call, and only the dispatcher of executors knows when that is. It ends the lease before it reports, and a call that never came back is ended by a sweep of
    `credential-lease` over the changes that are lost. A token has one lease, ended or not.
  - **What an executor cannot say.** `Plan` returns what it found, and the registry adds the tier and the rollback of the catalogue, so a single plan has no other tier. An `Apply` that wrote nothing says so with `ErrRefused`; every other error counts as begun, and no answer, a
    panic and a missing receipt as lost. An executor that ignores its deadline is given up at it. The dispatcher takes the lease before the call (`03` section 6), so with no mechanism there is no `Apply` (decision 9), and an accessor gives nothing after the call.
  - **The topics of the outbox events** of the ledger and their payload are in `changes`: `change.approved`, `change.applied`, `change.verdict` and `change.returned`, with the id, the state, the verdict and the reason.
  - **A definition, a plugin and an example may import `sdk/entity`** (`07` section 1.1): the messages hold entity references. `entity.HostForms` lists the forms of a host, so that no other package names one. The fakes do not take `sdk/guard`, so that a suite judges two guards.
  - **What waits.** For P17: the mark `remote` of `change/pre-dispatch`, as for `notify/pre-send`, and the mark `callback` of `credentials`, with its proto and the handle of the call in flight (both built on 2026-12-24, the addition on P17). For S8b: the candidates, `external_change`, and what ties a change to an incident (decision 11).
  - Until `change-hub`, `credential-lease` and `remediation`, the test distribution has a provider of each key that passes the suites apart from the fakes: `aiops-test/changes-test`, whose tokens are signed as decision 8 says,
    `aiops-test/credentials-test` and `aiops-test/executors-test`. No key of the four is required, as decision 10 has it.
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/changes/v0` 650 lines (520 used), its fake 600 (504), its suite 800 (699); `sdk/def/verifiers/v0` 200 (131), 300 (216)
    and 550 (448); `sdk/def/credentials/v0` 200 (151), 450 (381) and 800 (696); `sdk/def/executors/v0` 350 (262), 550 (421) and 1,350 (1,181); and `sdk/def/internal/callguard`, the guard of
    the fakes, 100 (82).

- **2026-12-23: `identity-oidc`, and `http-server` with identity (P04; decisions 3, 4 and 5; ADR-064 decision 17; ADR-065 decision 14).** The
  decisions were read against `00` sections 4.1, 4.3 and 5.1, `03` sections 2, 3, 6, 8.8 and 9 and `07` sections 3.4 and 8.2, and hold.
  Decided with them under the owner's delegation of 2026-12-05:
  - **The order of a request** is identity, the handle, the gate `http/request`, `authz.Check`, the handler. The plan of the step had the gate before the
    mint, but ADR-065 decision 7 has a gate refuse a context with no handle, and `Check` reads the tenant from the handle. So the
    handle is minted from the answer of `identities` alone, and before the check of the binding it reaches three calls: `Audience` and `Check` of
    `tenant-directory` and the listeners of the gate. No handler sees it before `Check` said yes. (a) As stated; (b) the gate first, with a context that says
    nothing of the tenant, which `sdk/gate` refuses. Taken: (a). `03` section 3 says so.
  - **The answers.** 404 for a path that no route serves and 503 for one whose owner is not `ACTIVE`, both before identity, as at S3; 401 where `identities` rejects; 403 where the gate has a
    listener that denies, where the subject lacks the permission, and where the tenant of the credential is not in the directory; and 503 with
    `Retry-After` for whatever cannot be told now: `ErrUnavailable`, a listener that is absent, late or failed, a directory that is away or cannot read.
    The client learns the code and one fixed line. The log has the reason, at debug where anybody can cause it.
  - **A route names its permission.** `Route` gains `Permission` at `http` 0.2, and one with none is refused with `ErrRoute`. (a) As stated; (b) a route with none
    asks for identity alone, which leaves open each route whose author forgot it, and `03` section 2 has the binding check for every request. Taken:
    (a). A credential that is no person's, such as a bootstrap token (`03` A18), passes the same check, so the step that builds its routes (S7) says what gives its subject the permission: the credential itself, by a permission that no role holds (`Claim.Permission`; ADR-068, as built, `auth-endpoints`), which also has the one route that is for everybody. The route of a mint point brings its `tenantMint` in place of the permission and passes none of these steps (ADR-068 decision 34).
  - **`tenant-directory` may be away.** `http-server` needs `identities` and `tenantMint` in its Spec, and `tenants`, for the gate, and `authz` in a sub-fiber (`When`), as `reload` has
    `platformSql`: plugin vet lists the two. `tenant-directory` rests on `sql`, `audit` and `events`, so with a plain `Need` a restart of the
    database would close the three listeners and unload every row with a route, where `03` section 7 and ADR-064 decision 40 want answers of 503. (a) As stated; (b) the plain
    `Need`. Taken: (a). Nobody is let in without the directory, so nothing is weaker. A composition with no directory answers 401 to a stranger and 503 to a caller.
    `Enabled` answered false once the directory was released, which a gate would read as a listener that is switched off, so `http-server` takes that word only while its sub-fiber lives. Since 2026-12-25 the definition forbids that answer (ADR-065, the note on the gate library).
  - **A route of a tenant's tree.** The copy of a row of tenant scope may register a route. It serves the callers of its tenant alone, others get 404, two trees may have one
    pattern, and a pattern that conflicts with one of the process is `ErrRoute`. Its owner is declared while the committed generation has the row as `Scoped`, and up while its copy is `ACTIVE`. Before
    identity nobody knows whose caller asks, so a path that only trees serve is 401 to everybody, and 503 while each copy is away.
  - **How long a handler may last.** It has a minute to read its request and to write its answer. A live view clears both deadlines with an `http.ResponseController`. The context of a request ends
    when the client leaves, and three seconds after the row of the route, or `http-server`, began to unload: an unload waits for the lease of a handler,
    and a live view would hold it to the drain deadline. (a) As stated; (b) the context ends with the unload at once, which cuts the calls that would have ended well; (c)
    no bound, which leaks the fiber and with it replaces the process. Taken: (a).
  - **The probe.** `GET /healthz` on the internal listener of a process with the worker role answers 200 `ready` or 503 `not ready` and authenticates nobody. It is the named
    exception that ADR-064 decision 17 left to this step. It reads the latch `ready`, which `run/status.json` is written from, and not the file, so it cannot be older than the
    process. A process of the role `api` has no such route: its orchestrator reads `run/status.json`, or asks a route with a credential. A row that registers the path is refused. The worker role opens the internal listener for the probe alone, and a
    route of a row there is still `ErrListener`. (a) As stated; (b) the probe in every role. Taken: (a), the smaller exception.
  - **`identity-oidc` keeps its own key set**, over go-jose and behind the `KeySet` of go-oidc, which reads the discovery document and checks the claims. The set of go-oidc says in a text alone
    whether the issuer was away or the token bad, on which 503 or 401 depends; it trusts a key until a token names another one, so a key that the issuer dropped stays good; and it
    asks the issuer once for each forged token. Ours reads the keys with the first token, again after 10 minutes, and for a key id that it does not know, at most three times
    at once and then once in 10 s. An id that is not there after a read that succeeded is a refusal and no `ErrUnavailable`, and a bad signature of a known key asks for nothing. While the issuer is away
    the keys that it had last hold for 24 hours. A key of a kind that is not known, that is private or symmetric, or that is for encryption is passed over.
  - **Algorithms**: RS256, ES256 and EdDSA, whatever the issuer announces. None and HMAC are refused by name of the list, before any key is looked at.
  - **The times** are checked in the row and not by go-oidc, which has no skew for `exp` and one of its own for `nbf`. `clockSkew` is 1 minute, and 5 at most. A token with no `exp` is refused.
  - **`subjectClaim`** is `sub`. A site that takes `email` gets a subject only from a token whose `email_verified` is true, since some issuers sign an address that a person typed.
  - **The issuer** is an `https` URL, or `http` on a loopback name for a developer's own, and so is its `jwks_uri`. The row registers under its row id, since a site has one row for each issuer; two rows of one issuer
    refuse each other's audience, so a site with tenants on one issuer gives each tenant a realm of its own (decision 3).
  - **go-jose at v4.1.6** and not v4.1.4: GO-2026-6810, 6811, 6812 and 6813 are open in v4.1.4, two of them in the parsing of JSON and of keys, which this row does with the text of strangers. The
    licence files of the two versions are the same.
  - `identity` joins `aiops-base`, and `identities` the required keys, with this change and not with P21: `http-server` is a required provider, and a required row must not need a provider outside
    the required set (`08` section 1.6). `identity-oidc` and `identity-service-token` stay out of the bundle until P21, as a site has no issuer before it names one.
  - `identity` is not among the providers that the suite restarts: `00` section 4.4 lists it under tenancy and identity.
  - Provisional caps, as in ADR-064 decision 54: `plugins/identity-oidc` with its key set 500 lines (438 used). `http`, its fake and its suite and `http-server` stay under the caps that they have.

- **2026-12-23: `notifier-webhook` and `notifier-email` (P15, P16; decision 12).** Read against `00` sections 5.4 and 5.7, `03` sections 5 and 6,
  `06` sections 1.1, 1.4 and 1.5 and `07` sections 2, 3.2, 3.5 and 8. Decided with them under the owner's delegation of 2026-12-05:
  - **A notifier keeps in `kv` what it delivered**, for seven days, under a digest of the tenant, its name and the dedupe key, so that a repeated `Send`
    sends nothing and returns the same id. The same digest is the `Idempotency-Key` of a request and the `Message-ID` of a mail, for the
    repeats that `kv` cannot tell: two at one time in two processes, and one after a delivery that was not recorded. (a) As stated; (b) the key alone, which leaves "delivers nothing
    more" (`06` section 1.4) to a receiver that may not look at it: no SMTP relay does. Taken: (a). While `kv` does not answer the message is sent: twice is better than never.
    In one process the calls for one message take turns, by `notifiers.Turns`, so the second finds what the first recorded.
    So the rows inject `kv`, `secrets` and `logger` beside the three keys of the example in `07` sections 2 and 3.2.
  - **Where a page of `notifier-webhook` goes.** An address that is an http or https URL is posted to, and the body names nobody. Any other address, such as a telephone
    number, goes in the body to the URL of the tenant, which is then a push service or an SMS gateway (`06` section 8), with no subject. An address of another scheme is refused.
  - **The request.** The body has the fields of the notification that the row reports it can carry, with the id and the time of the request, and the header
    `X-Aiops-Signature` has the HMAC-SHA-256 of the body where the tenant has the secret `signing-key`. An empty key, and one that cannot be read, sends nothing.
  - **`Retry-After`** (`03` section 6), on 429 and 503, holds the later notices of that tenant to that URL back, for an hour at most, in the process that was told. A page is
    never held back, as it is never paced.
  - **`to` of `notifier-email` is tenant-writable**, as `url` of `notifier-webhook` is: a notice goes to addresses of its own tenant. The row may have none,
    and says so in the log; a notice of a tenant with none fails, and a page does not need one. `host` and `from` are required, and `username` is refused beside `tls: none`.
  - **Several addresses in one mail.** One that the relay refuses for good (5xx) is left out and counted in the log. One that it refuses for now (4xx) waits
    alone: the others have the mail, `kv` holds who that is, and the attempts after it are for the ones that wait. Some 4xx never change, a full mailbox or a domain that does not exist, so after six attempts, a
    quarter of an hour with the backoff of a job, it is left out as for 5xx. The log and the error give its place in `to`. (a) As stated; (b) the mail held back from all, as this record had it until 2026-12-24, by
    which one mistyped address silences the tenant; (c) a 4xx as a 5xx at once, which loses the mail at each relay that lets a stranger wait. Taken: (a). With no `kv` it is left out at once, and in the log, since nobody could tell the next attempt who has the mail.
    A relay that ends the talk at an address, with 421, is asked again without that address, which then waits as for any other 4xx. Where the relay does so at each address that is left, it is a failure of the relay.
  - **A line end in a title** becomes a space in the subject, and the title stands whole in the text. A header value that holds one is refused, so a mail address with one is. (a) As stated; (b) the mail
    refused, by which whoever writes a label of an alert could silence it. Taken: (a).
  - **No error and no log line holds a URL, an address or the text of a reply.** The codes of HTTP and SMTP, the kind of the failure and `ErrRefused` of `dialer` stay.
  - The two plugins are in the module table; `notifier-webhook` is `instantiable`. A row of a pack registers under its composed id. The rows join `aiops-base` with the wiring of S5 (P21).
  - Provisional caps, as in ADR-064 decision 54: `plugins/notifier-webhook` 400 lines (362 used), `plugins/notifier-email` with its relay 650 (600).
- **2026-12-24: the review of S5.** Decided in it under the owner's delegation of 2026-12-05:
  - **A rollback binds its pre-state (P07; decision 8 of ADR-019).** What an action finds may change until its dispatch, so its digest leaves the pre-state out. A rollback writes that pre-state,
    and the dispatch captures none: so its digest has it, and a dispatch with another one is `ErrPlan`, with the change as it was. (a) As stated; (b) the ledger takes the pre-state of its own plan
    and drops the one it is given, by which a dispatcher would go on with a plan that the token does not name. Taken: (a). The digest of an action is the one of before.
  - **A token is used up once a mechanism was asked (P07; decision 9).** A mechanism may have made the credential when its time ended. So `Leases.End` asks it also after a `Write` that failed, a second `Write` is
    `ErrLeased`, and the sweep of the provider ends what an `End` that failed left. The guard case `guard-late` holds a provider to it, `credential-lease` too.
  - **A verifier says of one credential that it cannot judge it, `ErrUnsure` (P04).** Whoever asks gets `ErrUnavailable`, and the guard of the row counts no failure. `identity-oidc` answers so for a token of a key that it does not
    hold, while the issuer is away or the reads are used up: anybody can make one up, and five of them opened the breaker for everybody whose key is known. One such token at a time waits for the
    read of the keys, so an issuer that hangs costs one place of the row. A key is refused for good after a read that was made for its token, and never without one. (a) As stated; (b) the breaker counts by credential, which is state for
    each text that a stranger sends; (c) each such token refused at once, by which a rotation of the keys logs people out. Taken: (a).
  - **An address that takes no message says nothing of its notifier, `ErrAddress` (P15, P16).** A notifier returns it where the relay refuses the address of a page or one of those of a notice, and where a page to the URL
    of a person does not arrive. The job sends again, and the guard of the row counts no failure: a few such answers opened the breaker, and one mistyped address withheld the mail of the tenant. A relay that closes, or
    refuses the login, the sender or the message, still fails the row. The guard case `guard-address` holds a dispatcher to it. An error of a remote notifier crosses as a text (ADR-041 decision 10), so there it counts as before.
    (a) As stated; (b) the notice as delivered with the address dropped, which loses the mail at each relay that lets a stranger wait; (c) a breaker for each address, which is state for each text that somebody types. Taken: (a).
  - **A request that nobody vouches for writes no warning (P04).** A 503 for a credential that cannot be checked is logged at debug, as a 401 is. The guard says once that the breaker of a row opened.

- **2026-12-24: `approval` (P08; decisions 1, 2, 5 and 6).** The decisions were read against `00` sections 2.2, 4.1 and 5.2, `03` sections 5, 8.2, 8.3 and 10 (A6, A14, A16), `05` sections 5.6
  and 6.2, `06` sections 3, 7 and 11 and `07` sections 3.4, 7.1 and 8.2, and hold; decision 5 for `approval/gates` and decision 6 are **accepted** with them. Decided under the owner's delegation of 2026-12-05:
  - **The tier table has two parts.** `tiers` says what each tier asks for: approvers, roles that each approver holds too, and the time of a ticket. `raise` names actions that are decided at a higher
    tier, `{delete-pod: L2}`, as `07` section 7.1 writes it. Both are tenant-writable. The table of a tenant is checked at each call: it is refused when it lacks a tier, when a higher tier asks less than a lower one, since
    a raise would then loosen, and when it asks less than the site anywhere, a longer time included. The raises of the site hold for a tenant that stores its own. While a table does not hold, or cannot be read,
    `Request`, `Decide` and `Recheck` are refused with `ErrPolicy`. The row refuses a config that lacks a tier, so a site writes all four.
  - **When the gate is asked.** At the request, and each time somebody approves, since `06` section 7 has a listener turn that step into a raise or a deny, and a freeze may begin in between. A person who denies is not held up by it.
    (a) As stated; (b) at the request alone. Taken: (a).
  - **What a denial of the gate does.** A `Deny` that a listener gave ends the ticket as `denied`, with the ids of the rows as its reason and never the text of a listener. A request that is denied has a ticket too, so the
    ledger learns of it as of every other end. A denial in the place of a listener that is absent, late or failed, or for a tree that is not mounted, refuses the call with `ErrGate` and changes nothing: nothing is approved, and nobody has
    decided. (a) As stated; (b) every denial ends the ticket, after which the restart of a listener costs each request that meets it. Taken: (a); no call gets a looser answer by it.
  - **A raise is one tier above the one that the table gives to the request**, not above the one that the ticket has, as for `change/pre-dispatch`: a listener that always raises would else bring each ticket to L3. A ticket never comes down.
  - **One open ticket for a digest.** Its requester gets it again, at the higher tier of the two, so the ledger may repeat a request after a crash. Another person who asks for the same plan is refused with `ErrTaken`: they could else approve what they ask
    for, on the ticket of the first. (a) As stated; (b) one ticket for each requester, which is two approvals of one plan at once. Taken: (a), as the plan of the step has it. A ticket answers for a digest and not for a change: a ledger that
    has two changes of one plan lets one of them take the ticket.
  - **A `Recheck` that finds the quorum gone opens the same ticket again** (`06` section 3), for the time of its tier, and writes `approval.requested` once more. The votes that count still stay. A void vote counts no more once the role is back; its person
    may vote again. A binding that cannot be read is an error, and no vote is void for it. It reads the tier table as well, so a tenant that raised it meanwhile gets what it asks for.
  - **A tier with roles asks them of the earlier votes too.** A listener or the table of the tenant may raise a ticket between two votes. The vote that finds it raised makes each earlier approval void whose person lacks a role
    of the tier, in its own transaction and with the record of each, and counts what is left. (a) As stated; (b) `Recheck` alone finds out, before which the ticket, its record and its event say approved for a quorum that was never there. Taken: (a).
  - **A `Recheck` that finds the quorum gone while another ticket for the plan is open ends its ticket** as `denied`, for `ReasonSuperseded`, with the void votes and their records. One ticket of a plan is open at a time, and the other may be of another
    requester. The ledger asks again with `Request`: the requester of the open ticket gets that one, so the change is back at `pending_approval` as `03` section 8.3 rule 4 has it, and anybody else `ErrTaken`. (a) As stated; (b) the open ticket in the place of its own, by
    which somebody could approve what they ask for; (c) an error, after which the ticket stays approved with a vote that does not count. Taken: (a).
  - **`Decide` refuses in an order** that tells a person without the permission nothing of a ticket: the caller, the table, the permission, and then the ticket. The bindings and the gate are read before the transaction, which holds a connection. The update of the ticket
    where it is still `open` settles two votes at once.
  - **The sweep is one `reconcile` job for each ticket, due at the end of its time**, written with the ticket. It ends every ticket of the tenant that is overdue by then. `03` section 8.3 had a periodic job, but a schedule of a tenant needs the handle of the tenant, and `approval`
    is no mint point (`00` section 5.1). (a) As stated; (b) a schedule of the platform with `platformSql` and `tenantMint`, two bound keys more for the row that holds the floor. Taken: (a): it ends a ticket at its time and not at the next round, and a sweep that is late loosens nothing, as
    `Decide` reads the clock itself.
  - **An expired ticket is `approval.decided` with the state `expired`**, on which `casefile` escalates its incident (S8b). A vote that does not end the ticket is `approval.decided` too, with the state `open`. The payload names nobody; `Get` says who voted.
  - **`ErrVoted` for a second vote of one subject**, from whatever surface. The quorum counts subjects, `<issuer>#<subject>` (decision 3).
  - The row needs `identities` although it calls nothing of it: with no provider of that key nobody is verified. `aiops_approval_wait_seconds{state}` is the time from the request to the end.
  - **What waits.** For P17: the mark `remote` of `approval/gates`, as for the other two gates (built on 2026-12-24, the addition on P17). `approval` is in the module table with its binding; its row joins `aiops-base`, and `approval` the required keys, with the wiring of S5 (P21). The first consumer is
    `aiops-test/approval-probe`, until `approval-surface-api` and `change-hub`.
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/approval/v0` 550 lines (475 used), its fake 600 (529), its suite 1,000 (885), and `plugins/approval` with its provider 900 (795).

- **2026-12-24: `notifications` (P14; decision 13).** Read against `00` sections 2.2, 4.1 and 5.2, `03` sections 5, 6, 8.2 and 9, `06` sections 1.1 to 1.4, 3, 5.5,
  9.4 and 11 and `07` sections 3.2, 3.4 and 8.2, and holds. Decided with it under the owner's delegation of 2026-12-05:
  - **The lock on the state in `kv`.** `kv` has no lock and no read under one, and two workers must not both send the first message (`03` section 8.2). So the row has a schema of one table, `target_turn`, whose row of a target is
    locked by the transaction that decides about a notice, and which writes the state with `SetTx` beside its job, its audit row and its event. The windows and the pace themselves are in `kv`, as decided. (a) As stated;
    (b) the write of a `kv` entry as the lock, which no text of the definition promises; (c) a compare-and-set in `kv`. Taken: (a). `sql` is served to a row with a schema alone, so the schema costs nothing more.
  - **A window** is of one incident on one target of one tenant. One job, unique on the window, ends it each interval: what was folded leaves as one message, which opens the next one, and with nothing folded the window is over. A
    notice of no incident has a window of its own. Each notice that is folded asks for that job again, so a window whose job was lost gets another. One notice alone in a window is sent as it is, with its actions. A digest has the
    notices with the highest priority first, each with its text, up to 30,000 bytes, about what a chat service takes, and says how many more there are: one that is too long would fail for ever.
  - **What waits is stored scrubbed**, and an entry, a job and a lock have a digest of the incident key and not the key. The dedupe key is scrubbed for the notifier too, since it is made of the incident key and a webhook gets it.
  - **The pace** is per target and tenant, `pace.perSecond`, 1 by default. A notice waits for its place for five seconds at most, the bound of `03` section 6 for a first notice; beyond that the job of its window sends it at its place, and `Notify` returns
    no id, as for a notice that is folded. Digests take places in the same pace. One that missed its place by more than five seconds takes a new one, so a process that was down does not send all at once.
  - **Pages have a cap and a breaker of their own**, beside those of the notices of the same row and tenant. `notifier-email` fails each notice of a tenant that set no address (P16), and with one breaker that would withhold the pages of the
    tenant. (a) As stated; (b) one guard for both, as `06` section 3 reads at first. Taken: (a), since nothing but the notifier itself may withhold a page (`00` section 4.1). A page also leaves while `kv` cannot say whether it was sent.
  - **Records.** `notification.sent` and `notification.dropped` are written to the audit chain and, with the same object and detail, to the outbox. They hold the target, the class, the kind, the severity, digests of the incident and the message, and the id of the
    delivery, which is replaced by a digest where it is no plain word; a drop names the rows that voted for it. No text and no recipient. A message that is out and could not be recorded is an error to the caller, so that its job comes again: the notifier takes the same key for the same message.
  - **A crash.** A process that is killed between `Send` and the record sends once more, under the same dedupe key. Where it held the first notice of an incident, that notice leaves with the digest of its window.
  - **What cannot be delivered** is tried again each interval, with no attempt of a job used, for seven days, as long as a delivery is remembered. Then it is dropped, on record and in the log. The same holds for a notice that a listener goes on delaying. (a) As stated; (b) for ever, which leaves a job
    for each incident of a target that a tenant switched off. Taken: (a).
  - **A notice that one address does not take (`ErrAddress`) ends no window**: the others may have it, and each later notice would reach them singly. Its repeat goes to the notifier under its own key, and every other notice folds. A digest that ends so stays the one
    that is due, so what is folded behind it waits until it is delivered or the notifier gives the address up: with `notifier-email` and the defaults for twelve minutes at most.
  - **A call ends three seconds after its notifier or the row begins to unload** (`guard.While`), as `http-server` ends a handler. It holds a lease on both, so one on a relay that hangs would outlast the drain deadline, and the process would be replaced for a
    row that somebody disabled. It counts as no failure of the row. `llm-gateway` ends the call of a model so too, whose deadline is minutes, and so do `identity` and
    `aiops/example-dispatch`, whose deadline a site may raise. The case `guard-leaving` of the suites holds the dispatchers of `verifiers`, `executors`, `notifiers` and `credentials` to it, and a test of the row, `TestACallThatHangsEndsWithItsFibers`, the other three. The case fails a call that ended by its own deadline, so a site under test has one above the grace.
  - **The event of a delivery is written before its record**, in the lock order of ADR-045, as `approval` does.
  - **The delay of a listener** lasts one digest interval, after which the gate is asked again. A verdict carries no time.
  - **The gate** has one second for all its listeners (decision 7). Before the first commit of a generation it cannot say whom to ask: a notice is then an error, and not a drop.
  - Not built, since what it reads is not there: digest-only in storm mode, which `storm-mode` starts, and the interval from `TenantLimits` (both S8b), and `aiops_notify_first_seconds` (`03` section 6), which counts from the opening of an incident and so is the router's.
  - The row runs on the worker role and joins `aiops-base` with the wiring of S5 (P21). `aiops-test/notifiers-test` leaves the test distribution.
  - Provisional cap, as in ADR-064 decision 54: `plugins/notifications` with its core 1,000 lines (933 used).

- **2026-12-24: `approval-surface-api` and the route of `audit-chain` (P09; decisions 1 and 2; ADR-065 decision 13).** Read against `00` sections 2.2, 4.1 and 5.1, `03` sections 1, 6, 8.3, 8.5, 8.8 and 9,
  `06` sections 1.1, 3 and 7 and `07` section 3.5, and holds. Decided with it under the owner's delegation of 2026-12-05:
  - **The routes** are on the public listener of the role api: `GET /v1/approvals?state=`, `GET /v1/approvals/{id}`, `POST /v1/approvals/{id}:decide` and `GET /v1/audit?after=&limit=`. An answer is JSON, and a refusal is a code with one line of text.
    A pattern of `net/http` has a wildcard for a whole segment alone, so the third is registered as `POST /v1/approvals/{decision}`, and the row takes `:decide` off. `http/request` sees that pattern.
  - **The voter is the caller of the request.** The body of a decision has the fields `vote` and `digest`. One with any other field is 400, whatever it says: who sends a `subject` would else take the vote for that of
    another person. (a) As stated; (b) such a field is passed over. Taken: (a). The surface checks no rule of the floor. It gives `approval` the caller, verified or not, and the source `approval-surface-api`.
  - **The codes.** 404 for a ticket that the tenant does not have, one of another tenant included; 403 for a caller who is not verified, is the requester, or lacks a role of the tier; 409 for a second vote, another
    digest and a ticket that is not open; 503 with `Retry-After` for a table that does not hold and a gate that cannot say yes. The client gets the text of the refusal, and the log what the provider adds to it, which may quote a listener.
  - **Who approves may read.** `approver` gains `approvals.read`, which `tenant-admin` alone had: a vote names the digest of a plan, and nobody can check one without the ticket. (a) As stated; (b) the two reads ask for
    `approvals.decide`, which shuts the administrator out; (c) either permission opens a read, and a route names one. Taken: (a). It lets nobody decide.
  - **`audit.read`** is a new permission, which `tenant-admin` holds. A chain names every subject of the tenant with what each of them did. (a) As stated; (b) `bindings.write`, as the reads of `admin-api` ask for the permission of the write, but nobody writes a
    chain, and an auditor would have to be able to change the bindings. Taken: (a). A role that holds `audit.read` alone is one line more once a site asks.
  - **The page of a chain** has every field of `audit.Page`: the chain, `after`, `prev`, `events`, `checkpoints` and `head`, with hashes in hex and times in UTC. So what `Verify` does can be done from the answers alone. `limit` is 100 where none is given and 1,000 at most, and a page with
    fewer events than its limit is the last. The chain is that of the caller's tenant. That of the platform has a route of its own (the addition on P19), since no request has its handle.
  - **`audit-chain` takes `http` in a sub-fiber (`When`)**, as `http-server` takes `tenants`, and plugin vet lists it. Every stateful row rests on `audit`, so a plain `Need` would unload them all with each restart of `http-server`. A `Want` of a provider-bound key is refused. In a role without that listener the row has no route and runs. It needs `logger` from here, for an export that fails.
  - `approval-surface-api` is in the module table, and its row joins `aiops-base` with the wiring of S5 (P21). It is a consumer of `approval` in the distributions, the first in a release. It has no series: `http-server` counts its requests.
  - Not built, since it is of another card: `aiopsctl approvals` (`09` section 9.3).
  - Provisional cap, as in ADR-064 decision 54: `plugins/approval-surface-api` 300 lines (255 used). `plugins/audit-chain` stays under its 500 (498), until the route of the addition on P19.
- **2026-12-24: the records of an operator and `--accept-loss` (P19; decision 17).** Read against `00` section 6.1, `03` sections 2, 8.1 and 8.5, `07` section 7 and `08` section 1.4, with ADR-042,
  ADR-061 decision 17, ADR-062 and ADR-064 decisions 30 and 31, and holds. Decided with it under the owner's delegation of 2026-12-05:
  - **Who asked** is the actor of the record of what came of it: `composition.applied` and `composition.applying` name the person, the command and the rows that the plan changes, beside the verdict. What `reload` does by itself, a restore among them, has no
    actor, as `audit.Record` says. (a) As stated; (b) a second record beside the verdict, which says nothing more and can be lost alone. Taken: (a), so an `enable` and a `disable` leave one row each.
  - **Through the queue of the process** there is no peer of a socket, so `operations.Caller` gains `Actor`, which the plugin manager sets to the caller of the request, and the losses go the same way. Such an operation leaves two rows, `plugin.<command>` of the manager, on
    the operation, and `composition.applied` of `reload`, on the verdict. A purge of the manager does not go over the socket and leaves the one row `plugin.purge`.
  - **A refusal** is a row too, `composition.refused`, with the stage and the causes of the closed list of the wire. The text of an error may quote a config, so it is in no record. A row that acts by itself leaves none, and neither does a process that does not hold the commit lock, whose chain another process
    writes, nor one whose committed composition has no provider of `audit`.
  - **`--accept-loss <definition>`** is a flag of `plugin install`, `enable`, `disable` and `remove`, once for each definition, and of `profile render`, where it makes a warning of the error. The launcher lets the providers of that definition go without asking them in the disposer, and
    `Admission.Losses` names them with what each said. A provider that says it is drained is among them: a write that lands after that is lost too, so the row is written for it as well.
  - **`composition.loss_accepted` commits before anything is disposed**, after every check of the launcher has passed, in a transaction that `reload` waits for. It holds who accepted it, the generation, its digest, the definitions, and each provider with `drained`, `not drained` or `unknown`. Where it does not commit, for want of a chain,
    because the chain does not answer, while an earlier record waits for it, or because the operation names no person, the generation is rejected with `not-drained` and the old provider runs on. The verdict that follows is tried until it lands, as every other. (a) As stated; (b) the record queued like a verdict, which a crash loses after the rows are gone. Taken: (a).
  - **The loss of one definition is not that of another**, and a name of which the generation takes nothing away is no error: a second submission of the same command finds the swap done (ADR-062 decision 10). A mistyped name is refused by the provider that it did not name.
  - **A rollback** brings the old provider back with its rows, and asks the new one as before. A loss that was accepted for a generation that failed is on the chain, and nothing was lost.
  - **How the acceptance travels.** `launch.Composition` gains `AcceptLoss`, which `reload` sets on the candidate, and the launcher returns no composition that has it. (a) As stated; (b) a parameter of `Admit` and `BeginSwap`, which changes every fake and provider of the two; (c) a value of the context, which nothing in the signature says. Taken: (a).
  - **`Reload.Audit`** takes a record of what a person did beside the queue. A purge is the one there is. (a) As stated; (b) `platformSql` and `audit` for `reload-socket`, a second writer with its own queue of what is late, bound to the platform database for one row. Taken: (a). `reload` is consumer-bound, and the record carries its plugin and row.
  - **`command-audit`** is a row of `aiops-cli`. `audit export [--tenant <id>]` prints the pages of `GET /v1/audit` as the site answers them, one on a line, asked with `AIOPS_API_URL` and `AIOPS_API_TOKEN` as `command-fleet` does. The chain is that of the token: `--tenant` says which one it has to be. `audit verify <file>` computes it again with
    nothing but the file. (a) As stated; (b) an `op` of the socket, which leaves at S6a and which would hand every chain to the user of the process. Taken: (a). `audit export` needs `dialer`, which the profile `cli` does not compose: the row takes it where it is there, plugin vet lists it, and the refusal names the row to insert.
  - **`--tenant platform`** asks `GET /v1/admin/audit` of the internal listener for the chain that holds these records. `audit-chain` serves it, whatever tenant the caller is of, with the page of `GET /v1/audit`, for the new permission `platform.audit`, which `platform-admin` holds: who reads there sees
    what every person did to the site. (a) As stated; (b) `platform.users`, which changes who may do what. Taken: (a), as `audit.read` is apart from `bindings.write`.
  - Provisional caps, as in ADR-064 decision 54: `plugins/command-audit` 260 lines, its `internal/site` 240, and `plugins/reload/internal/records` 200, which holds the texts of the records that `internal/committer` held. That of `plugins/audit-chain` with its core rises from 500 to 600 (530 used), for the route of the platform.

- **2026-12-24: the hooks of the incident loop (S8b; decision 5).** `incident/correlate` has the stages `storm` and `fold`. Its
  suite holds the order, as decision 5 asks of a waterfall: a listener of `storm` that does not call next leaves the stage `fold` and the
  rules of the owner out. `incident/investigate` has the one stage `default`, with the verdicts `allow` and `deny`. Both are of access signed and not remote.
  The definition `incidents` owns the gate, and `casefile` will check it. What `correlate` and `storm-mode` do with the two is the addition of this date to ADR-026.

## Consequences

`aiops-base` gains its policy rows and the required set of every server profile becomes the one of `08` section 1.6. `http-server` serves its first authenticated request.

- **2026-12-24: `change-hub` and `credential-lease` (P10, P11; decisions 1, 5, 6, 8 and 9).** The decisions were read against `00` sections 2.2, 4.1, 5.2 and 5.4, `03` sections 5, 8.2, 8.3, 8.4 and 10 (A5, A7, A14,
  A16), `05` sections 5.6 and 6.2, `07` section 3.4 and ADR-019, and hold. Decided with them under the owner's delegation of 2026-12-05:
  - **A move** locks the row of the change, checks the table and writes the state, and its record and event go in at the end of the same transaction, since the chain of a tenant has one writer at a time. The record is
    `change.<state>`, with the digest, the tier, the ticket and the verdict. The words of an executor are in the ledger and the event, and not in the chain. A change that ends without a verdict, because its `Apply` failed or
    because nobody could be asked for it, is told under `change.verdict` with none: it is what a person is escalated by, and the topics are a closed list.
  - **The key is rotated by a timer in each process.** `00` section 5.4 had a periodic job. The key is in the memory of each process, a job of the queue runs in one, and a schedule with no tenant needs
    `platformSql` (ADR-065 decision 10). (a) The timer, and a look at the age of the key at each token; (b) the job, which leaves the key of every other process as old as the process. Taken: (a). A key signs for longer
    than a token and the longest call last, which the row checks, so one key before is enough.
  - **What a restart leaves.** A row that leaves can write nothing any more. So the next activation of the process ends the calls that the one before had open, before it serves anything. A process that is killed is found by a
    job of the call: the process that signed a token writes a sign of life each ten seconds, and a call that has shown none for a minute is lost, as is one whose token and longest call are over. (a) As stated; (b) every call
    that this process did not sign is lost at a start, by which the api role ends the calls of the worker each time it starts; (c) the end of the token and the longest call alone, ten minutes. Taken: (a). A process that lives and cannot write for a minute loses its
    call: the change is then uncertain and a person looks, and nothing is applied twice.
  - **An approval is for one write.** Two changes of one plan wait on one ticket, since `approval` has one for a digest. The older change takes it, which an index of the table holds, and the other asks again. A denial and the end
    of the time are for the plan, so for both.
  - **An approval that cannot be asked for** leaves the change `planned`, and `Propose` returns it so, with no error: it is on the books, and an error would have the caller propose it twice. A job asks again for an hour, after which the change is
    `expired`. The approval of a change that went back is asked for in the same way.
  - **A dispatch for which the gate cannot be asked**, before the first commit of a generation or with no tree of the tenant, is an error with the change as it was. So is one that nobody denies but a listener that is absent, late or failed: there is no token, the change keeps its approval, and the dispatcher looks again until its patience ends (ADR-046 decision 6). This read until the review of 2026-12-24 that such a change goes back.
  - **The window of the checks is in the plan.** `05` section 5.6 has the window of the action from the catalogue, and the ledger calls no executor (decision 1). `changes.Plan` gains `Window`, which the registry of executors
    sets as it does the tier and the rollback, and which the digest covers where there is one. (a) As stated; (b) one window for every action, in the config of the row. Taken: (a), with `verifyWindow` for a plan that names none. The
    first round is at once, and each wait is as long as the change has been applied by then.
  - **A lease has a row** in a table of `credential-lease`, from before the mechanism is asked until the token has ended. ADR-019 decision 4 had nothing stored and a job that asks `changes`. A row of the provider that restarts alone would then give a second lease for
    a token that had one. (a) As stated, with the digest of the token and never the credential; (b) the memory of the process. Taken: (a). The ledger takes a token in one spelling, so that its digest names it.
  - **The end of a lease** is a job for each, due when the token ends, whatever became of the call, and five seconds after an `End` that failed. That is before the 15 minutes of ADR-019 decision 4, and a call that outlives its
    token has no credential any more in either case. The calls of `End` have a cap and a breaker of their own, so that a mechanism which makes no credential still ends those it made.
  - `credential-lease` injects `secrets`, as `03` section 5 has it, and reads none: the standing credential of an issuer is a secret of its mechanism (ADR-019 decision 5).
  - The two rows are in the module table with their bindings, `credentials` with no consumer in a release before `remediation`. They join `aiops-base` with the wiring of S5 (P21). `aiops-test/changes-test` and `aiops-test/credentials-test` leave the test distribution, and
    `aiops-test/lease-static`, a mechanism with no target behind it, enters.
  - Provisional caps, as in ADR-064 decision 54: `plugins/change-hub` with its provider 1,700 lines (1,499 used), and `plugins/credential-lease` with its provider 550 (458).

- **2026-12-24: the review of the policy rows (decisions 1, 6, 8 and 9).** Changed in `change-hub`, `credential-lease`, `remediation`, the loader and the gate of `boot`, and decided under the owner's delegation of 2026-12-05:
  - **A listener of remote code whose value cannot be built is expected still** (decision 6). The committed generation listed the hooks of the value of an enabled row, and one that the proxy refuses to build has none, so the gate said yes for a row that is FAILED. It now lists those
    that the manifest names. Gate check 9 also refuses what the proxy would refuse after the admission: a stage that the hook does not have, a need of `metrics` or `tracer`, and a want of a provider-bound key.
  - **The ledger writes the events of a transaction and then its records**, in the lock order of ADR-045, as `approval` does. A move and a vote of one tenant at the same time waited for each other, and PostgreSQL ended one of them. `TestVotesAndReportsAtOnceOnDSN` holds both rows to it. Before it `TestDispatchesAtOnceOnDSN` failed in 13 of 25 runs, and in none of 25 since.
  - **The hour in which an approval is asked for** counts from when the change has no ticket: one that lost it to an older change of its plan had used the hour up while it waited. A change that goes back to an open ticket reads that ticket once more, since a vote may have ended it before the move was written.
  - **What waited longer than `patience` is not written, whatever came back since.** The row looked at its patience only where a look failed, so a job that was held up for a day, or an executor that was back after one, wrote. The change goes back through a dispatch that nobody is called for, so where the gate
    or the approval cannot be asked it stays `approved` until they can, and is not written then either.
    The patience begins with the last vote that the quorum took, and not when the ledger hears of it: while the worker or `change-hub` is down the event of a vote waits, and a change would be approved anew a day later. (a) `Change.Updated` of an approved change is the
    time of that vote, or now where the clock of the voter's process is ahead; (b) a field and a column of its own beside `Updated`, which nothing else would read. Taken: (a). `TestAVoteThatIsHeardOfLateIsNotWrittenOnDSN` holds the real rows to it.
  - **A call ends three seconds after its verifier, mechanism or executor, or the row, begins to unload** (`guard.While`), and an `Apply` with it: it is lost, the change is uncertain and a person looks. (a) As stated; (b) the `Apply` runs to its deadline of up to five minutes, by which whoever disables an executor has the process
    replaced at the drain deadline, with every other call in it. Taken: (a).
  - **A lease that an `End` left is ended before the next token of the change gets one.** A mechanism knows a credential by the change and the call, which a change that was refused and approved again has twice, so the sweep of the first token ended the credential of the second. `Leases.Write` now has the mechanism end what is left and refuses the
    lease where it does not, by the case `guard-again` of the suite. One process keeps the two apart; an `End` that another process has in flight may still arrive late. (a) As stated; (b) the digest of the token in the name of the credential, which changes decision 4 of ADR-019. Taken: (a).
  - **An `End` that its caller cuts is made again after five seconds too.** The dispatcher gives it five, and a mechanism may take fifteen, so with a far end that hangs the credential held until its token ended.

- **2026-12-24: the routes of `change-hub` (decisions 1, 2 and 10).** `06` said that a typed action is asked for without a chat surface through `approval-surface-api`; `03` section 8.8 gives `/v1/changes` to `change-hub`, and no route asked for a
  change. Read against `00` sections 2.2 and 5.1, `03` sections 5, 6, 8.3, 8.8, 9 and 10 (A16, A24, A25), `06` sections 1.1, 3 and 7 and ADR-019. Decided under the owner's delegation of 2026-12-05:
  - **`change-hub` owns the routes under `/v1/changes`**, on the public listener of the role api: `POST /v1/changes`, `GET /v1/changes?state=&rollbackOf=&after=&limit=` and `GET /v1/changes/{id}`. (a) As stated; (b) `approval-surface-api`, which
    `06` named and which holds the signed key of the votes: the row that hands on a vote would then ask for the write as well, and `03` section 8.8 has another owner. Taken: (a). `03`, `05` and `06` are edited.
  - **A request is that of a row in the process, and no more.** The body has `executor`, `action`, `target` and `params`. The route does what a surface does (`03` section 5): `executors.Plan`, then `Propose` with that plan and the caller of the request. So the tier,
    the blast radius and the rollback are those of the catalogue, and the ledger asks for the approval, writes `change.planned` with the requester to the chain, and gives the requester no vote. A body with any other field is 400, whatever it says. (a) As stated; (b) the body is a
    whole plan, as `Propose` takes one: a client could name the tier 0 and what the executor found, a plan is never made by a surface, and people would vote on what the dispatch then sends back. Taken: (a).
  - **`http` and `executors` are taken in two sub-fibers (`When`)**, and plugin vet lists them. A restart of `http-server` would else end the activation that signed the open tokens. `remediation` provides `executors` and needs `changes`, so a need of the row would be the cycle of decision 1. The ledger itself
    still calls no executor: only the route asks, and only for a plan, which writes nothing.
  - **The permissions** are `incidents.act` for a request, as `06` sections 3 and 7 have it for a click, and `incidents.view` for the two reads, which whoever may ask or decide holds. (a) As stated; (b) `remediation.apply` for the request, which the same role holds, so
    it would let in the same people under another name than `06` gives. Taken: (a).
  - **The answers.** 201 with the change for a request, also where its approval cannot be asked for yet and it is still `planned`, as `Propose` has it. A change is shown with its plan as `changes.Plan` writes it, from which anybody can compute the digest that the ticket names. The list gives 100 changes at most,
    the newest first, and `after` is the id of the last one read. 400 for a request that does not fit, with the text of the definition; 404 for a change that the tenant does not have, one of another tenant included; 503 with `Retry-After` where the executor cannot plan now or no
    dispatcher runs in the process. The words of an executor go to the log. A request that can make no plan does not reach the executor, whose breaker counts the plans that fail.
  - **What waits.** Where the roles are processes of their own (S9b), the role api has no `remediation` (`03` section 9), so `POST /v1/changes` answers 503 there and the reads work: a request then has to be planned by a job of the role worker. Every profile of the first release runs `--role all`. A command of
    `aiopsctl` for a request belongs with `aiopsctl approvals` (`09` section 9.3).
  - The provisional cap of `plugins/change-hub` with its provider rises from 1,700 to 1,800 lines (1,757 used).
- **2026-12-24: `remediation`, `verify-readback` and the no-op executor (P12; decisions 1, 8, 9 and 10).** The decisions were read against `00` section 2.2, `03` sections 5, 6, 8.2, 8.3, 8.4 and 10 (A5, A7, A14, A16),
  `05` sections 5.6 and 6.2, `07` sections 4.3 and 8.2 and ADR-019 decision 4, and hold; decision 10 is **accepted**. Decided with them under the owner's delegation of 2026-12-05:
  - **The place comes before the token.** The job plans again, takes its place under the guard with the lease on the fiber of the executor, and only then has the ledger dispatch. A token that is not used sends the change back to the people who approved
    it, and a row that is full or withheld is no reason for that. (a) As stated; (b) the guard around the call alone, after which each change above the cap of a row needs another vote. Taken: (a). `Apply` and `Rollback` have a cap and a
    breaker apart from those of `Plan`, `Verify` and the catalogue: a plan goes before each `Apply`, and one that succeeds would close the breaker of an executor that cannot write.
  - **How long an approved change waits.** While its executor is away, full, withheld or cannot plan, the change stays `approved` and the job looks again. After `patience`, 15 minutes by default, it goes back to `pending_approval` with the reason, and at once where
    the action, the target or the parameters do not fit any more. The way back is a token that is reported as refused, for which nobody asks a lease. (a) As stated; (b) no end, by which a write happens a day after its approval, when the executor is
    back; (c) a new state. Taken: (a), since (c) opens the table of `03` section 8.4.
    A call that is refused before the executor is asked, as for a token that does not hold, has given its place back when its job ends (2026-12-24):
    it went a moment later before, and on a busy machine eight such calls in a row left the next change waiting for a place that nobody used.
  - **One job for one approval.** The key of the job is the change and the id of its event, the `(change, step)` of `03` section 8.2. With the change alone an approval that comes while the job of the one before it ends would leave no job, since `jobs` runs
    one for a key at a time and does not say that it saw the second. Two jobs for one change are harmless: the ledger lets one dispatch through.
  - **No state, and so no transaction.** The row has no table, since everything about a change is the ledger's. So it injects no `sql`, for which `durable` makes no role without a schema, and writes its one record with `audit.Append`: `executor.called`, with the change, the
    executor, its row, the action and the digest, after the lease is there and before the call. With no record there is no call. (a) As stated; (b) a table of calls, which would say what `change_hub` says already. Taken: (a).
  - **What a restart leaves.** Where the row unloads, a call has three seconds to end by itself, then its context ends, and half a second later it is lost. The lease is ended and the ledger is told before the kernel gives the row up, so the change does not stay
    `applying`. Of a process that is killed the ledger finds the calls itself (the addition on P10 and P11). A report that the ledger does not take is tried again until it does, or until it has ended the call.
  - **An executor that ignores its deadline** is given up half a second after it. Its goroutine is tracked by the kernel and keeps its place, so eight of them withhold the row for that tenant and nobody else. Such a row cannot be unloaded in time, and then the process is
    replaced, as with any fiber that leaks.
  - `remediation` injects `approval` and calls nothing of it: the ledger asks for the decision and checks it again at the dispatch. Without the floor there is no dispatcher (`03` section 8.3, rule 7).
  - **`verify-readback`** answers for the write alone: `applied`, `not_applied` and `unreadable` of the executor are `written`, `not_written` and `unreadable`, and an executor that is away or fails is an error, which the ledger takes for `unreadable`.
  - **`aiops-test/executor-noop`** writes to its own memory and to nothing else, keeps every obligation of an executor, and has one action that can be undone and one that cannot. `aiops-test/executors-test` leaves the test distribution. In a release `remediation` and `verify-readback`
    are in the module table with their bindings and no executor registers before S8b. The two rows join `aiops-base` with the wiring of S5 (P21).
  - Provisional caps, as in ADR-064 decision 54: `plugins/remediation` with its provider 700 lines (634 used), and `plugins/verify-readback` 100 (66).
- **2026-12-24: the remote side (P17; decisions 7, 11 and 12).** The decisions were read against `00` sections 2.2, 4.1, 5.4 and 6.1, `07` sections 3.4, 5 and 8.2, ADR-020 decision 44, ADR-041 decisions 8 to
  16, 31 and 35 and ADR-048 decisions 31 and 39, and hold; decision 7, and decision 11 for the callback of `credentials`, are **accepted** with them. Decided under the owner's delegation of 2026-12-05:
  - **A listener needs no key of the owner.** ADR-041 decision 35 (2026-12-01) has the definition offer a listen method on its key, which the plugin injects. `approval` is for signed consumers alone, and a manifest
    that uses such a key is denied (ADR-048 decision 39), so a listener on `approval/gates`, whose access is `open`, could not be written that way, and `07` section 3.4 has an in-process listener call `On` of the gate with no key. (a) `On`
    of the gate is the listen method, in both runtimes: `sdk/remotehost` gives the context of the plugin a `gate.Elsewhere`, by which `On` sends the `Register`; (b) a listen method on each key, and an exception in check 9 for
    `approval`. Taken: (a). One plugin value listens in the same way in both runtimes, as that decision asks. A manifest lists the hook and its stage, and `requires.definitions` the definition. The adapter of a definition
    marked `no` provides no key. A listener for which the process has no adapter, or which the kernel refuses, fails the activation.
  - **The generator writes the listeners** of `approval`, `changes` and `notifiers`, both halves. The proto declares one rpc for each hook marked remote, named as the event of the hook, `PreSend` for `notify/pre-send`, in the one
    service of the definition, and the generator holds its request to the Go payload field by field, in name, order and form. So a field that is added to the payload crosses to nobody before it is in the proto. (a) As stated; (b) a mapping by hand,
    as for the messages of a notifier. Taken: (a): the payload of a gate has four types of field, and what a list of fields forgets would leave unscrubbed.
  - **The scrub is on every text, and in the proxy.** Before the call each string of the request passes `Scrub` of `pii` under the tenant of the check: the action class, the requester, the target of a notice and its severity too. An entity reference
    spells its parts escaped, so an identifier in it does not look like one: each part passes the scrub as it is, the reference is written again, and then passes as a whole. The digest and the time of the check are no text. `pii.ScrubAll` does it. An in-process listener
    gets what the owner gives it, as before. A row whose manifest lists such a hook needs `pii`: it waits where nothing provides it, and a scrub that fails denies.
  - **The requester passes the scrub for a remote listener**, as each text does. `07` section 3.4 gives a listener the subject beside the scrubbed targets. An issuer often makes it a mail address, which crosses as a pseudonym, the same each time. What the provider of `pii` does not recognise crosses as it is: the issuer, and a
    subject that is a user name or a number. (a) As stated; (b) a pseudonym for the whole subject, by which a listener could hold no rule about a person whom its operator names. Taken: (a). The sentence said until the review of 2026-12-24 that the requester is a pseudonym, which held for a mail address alone.
  - **The mark `raw`** is a third value of the mark `remote` of a hook, in `definition.yaml` and in `serves`. Such a hook is remote for the handshake entry, check 9 and the generators, its payload crosses with no scrub, and check 7 puts a listener of an
    artifact that lists the runtime `remote` in the `signed` class. The test definition `probe` gains `probe/raw`, of access `open`. The definition lint refuses a sealed hook with either mark, and a marked hook with no generated listeners.
  - **`audit` is `callback`**: `Append` alone, with the fields of `Record`. The chain is that of the tenant of the connection, and the provider writes the plugin and the row, for which the request has no field. The actor is what the plugin says, as
    in process. A remote plugin exports nothing, and a record that `Record.Check` refuses is an error of the definition.
  - **`credentials` is `callback`, and no manifest takes it.** Its key stays bound to the dispatcher of executors, so check 9 denies a manifest that uses it, and the proxy injects nothing. `Write` has an empty request. The handle is 32 random bytes that the
    kernel half of a call of an executor makes with `Calls.Open`, from the `Lease` that the dispatcher put into that request, and it ends with the call. A handle that names no call is answered as one of a call that ended, `inactive`. The kernel side compares
    digests, takes the tenant from the call, and hands nothing over once the call is over. No token crosses. (a) As stated; (b) the token of the change in the callback, which would let the process report for the call. Taken: (a). A lease that is a client
    of the kernel (ADR-019 decision 3) has no value to cross and is refused. The adapter of `executors` that opens the calls, and the clause that lets its manifest ask, are P2 with the first remote executor; the callback is proven on an executor whose process is the
    instance of a proxy row, with a dispatcher, a ledger and leases around it.
  - **The Python side of a spec.** A base class of a definition whose proto declares `RegisterSpec` has the method `registration_spec(config)`, which every class gives: the notifier says there what it receives and can do. One that is missing, or
    another message, fails the activation. A module has the objects of the hooks, a base class has no method for the call of a hook, and a definition marked `no` has no object of its key. `with_handle` of the client of a callback sends a handle.
  - **The examples** `example/notifier-remote` and `example/notifier-remote-python` are one notifier in Go and in Python, which also listens on `notify/pre-send` for quiet hours. They write to standard output, so they need no network before P18. A remote
    instance is for one tenant, which no call names, so the id of a message is made of its whole content and not of its dedupe key alone. The obligations of the suite of `notifiers` pass in process, on the remote Go process and on the remote Python one, and step 4 of
    `plugin check` asks the gates that a manifest lists.
  - **What waits.** The remote adapter of `executors` (P2). The attempts of `test/policy-bypass` with a remote listener and a disabled instance (P20).
- **2026-12-24: the attempts to go around the policy (P20; the section on the exit).** `test/policy-bypass` was read against plugin record section 7 and the section on the exit, and holds: each of the 24
  attempts is in `attempts.yaml`, and `make s5-exit` makes those of S5. Decided under the owner's delegation of 2026-12-05:
  - **What runs.** The test distribution as a built binary, on its profile `policy`: `aiops-base` with the rows of the policy spine, `aiops-test/executor-noop`, `aiops-test/lease-static`, `notifier-webhook` to a sink of
    the test, and `acme` and `globex`. A control makes a write that was approved in each tenant and sends a scrubbed notice, so that an attempt does not pass because nothing works. `approval`, `change-hub` and what they need are
    required rows of the profile, as the required keys of a release make them (P21).
  - **An attempt on a composition** is made twice, at a boot, which stops, and as a change of the running process, which rejects it and runs the generation before it. The attempts 6, 12 and 23 are made at boot alone.
  - **Attempt 6 is read from the manifest of a remote plugin.** The kernel refuses the mount of a plugin that wants a provider-bound key, so no in-process plugin has a manifest that says so. The kernel's own refusal is a test beside it.
  - **Attempt 7 fails the real floor**: an environment variable of the test binary names a file, and while it exists `aiops/approval` is FAILED. (a) As stated; (b) `aiops-test/fail-apply` in the place of the row, which a running
    process would have to be recomposed for. Taken: (a).
  - **Attempt 12** holds the check of the builder to the package graph of a server that links a fake. Then it builds that server with a manifest that lists the fake, as if the builder had let it pass, and boot stops. The builder as a whole refuses one in `TestDistBuildSignAndUse`.
  - **Attempt 14** has one row for each key of the serves table that a list binds, whose `inject` names the key, and in the kernel one plugin that needs it.
  - **Attempts 3, 17 and 18** put files where the overlay of a tenant could lie; none is read, and a write needs its approval. That is printed beside their "not yet (S4b)" and is no result of theirs. The idle tree of attempt 20 is "not yet (S4b)" alone.
  - **What the gate says of a listener that is away.** The row of a remote listener past its reconnect budget is PENDING until its instance answers, and a row that an operator disables is PENDING to the gate while it unloads, since the
    generation has let go of its fiber. Both deny, as decision 6 has it.
  - **Attempt 22** calls back once past the check of the instance's own library, as hostile code would, so that the refusal is that of the kernel process.
- **2026-12-24: the wiring of S5 and its exit (P21).** Read against `00` sections 4.4, 6.1 and 6.3, `03` sections 3, 5 and 9, `08` sections 1.4 and 1.6 and the P21 notes of the additions above, and holds. The decisions that no card had accepted, 10, 13 and 15 to 19, are **accepted** with it.
  Decided under the owner's delegation of 2026-12-05:
  - **The rows are in `aiops-base`, in the roles of `03` section 9**: `dialer-guarded`, `identity-oidc` and `identity-service-token` in every role; `pii-pseudonym`, `approval` and `change-hub` on api and worker; `approval-surface-api` on api; and `credential-lease`,
    `remediation`, `verify-readback`, `notifications`, `notifier-webhook` and `notifier-email` on worker. None is marked `required`: the keys are. The inserts of the dialer in the compose layer and in the tests are gone.
  - **Two rows ship disabled**, since nobody but the site can write their config: `identity-oidc`, which needs an issuer, and `notifier-email`, which needs a relay and a sender. `telemetry-otlp` is the example. (a) As stated; (b) both enabled with an example, by which a
    site trusts an issuer that it never chose, or sends its notices to a relay that is not there; (c) neither in the bundle, after which each site has to know the plugin ids and the roles. Taken: (a). They carry no config, so one that is enabled and not configured is refused in a live change, and FAILED at a boot, and never runs on a guess.
    `notifier-webhook` is enabled: its URL is the tenant's, not the site's, and it says at its start that a notice of a tenant with none fails.
  - **`identity-service-token` needs no key of `aiops-stack`.** Without `auth` it refuses every service token (`03` A13), so `aiops-only` has the row with nothing PENDING.
  - **Required keys of the release**: `approval` and `pii` join `identities`, which was there. **With an executor row** `changes`, `credentials` and `executors` are required too. `boot` adds the three where a row that contributes to `executors` runs, in any role or in the tree of a tenant, so
    also for an executor that an operator installs later; a disabled one adds nothing. (a) As stated; (b) a field of the manifest that ties keys to a registry, which one case does not pay for; (c) the three in the manifest from the start, which stops a site with no executor for the failure of a dispatcher that has nothing to dispatch. Taken: (a).
    The need closure of the three then has to be inside the required set, as of every required key. It is, in a release; a distribution that lists fewer keys marks the rows.
  - **`dev` takes the people of an issuer on the developer's machine**, `http://localhost:5556`, audience `aiops`, tenant `default`, by the bundle `aiops-dev`, its first line. Nobody has to run one: the row reads it with the first token that names it. No binding comes with it, so whoever listens on that port gets
    no permission by it. (a) As stated; (b) a profile layer beside the shipped `profile.yaml`, which the first `plugin enable` replaces by the layer that it writes; (c) an issuer that the release ships, which decision 19 and ADR-067 do not take. Taken: (a). In the container of `deploy/compose` the loopback address is
    that of the container, so a site there names its issuer by https in its own layer.
  - **The cells of S5 of the failure matrix** are eleven: three of a policy provider, four of a gate listener that is away, and the four of a hook listener that errors or times out, which `08` section 1.6 marks S5 too. They run on the profile `policy` with the real providers, and `make s5-exit` runs them beside the attempts. A cell of a policy provider
    runs for each of `approval`, `change-hub`, `credential-lease`, `audit-chain` and `pii-pseudonym`, which the test binary fails by a file for each. The words that `matrix.yaml` had for the diagnostics were written at S1, before any of it was built, and are now those that the process prints.
  - **A listener of `composition/applied` that hangs is skipped after five seconds.** The matrix has an event skip and log a listener that errors or times out, and the kernel does so where the dispatch has a deadline. `reload` gave none, so one listener that waited held every later generation, and with them the operator who
    would have disabled it. `reload` now tells the listeners at the same time, each audience for five seconds at most. (a) As stated; (b) a deadline on the dispatch one by one, which then keeps the event from everybody behind the one that hangs; (c) the same for `reload/operation`: its listeners do work that the generation waits for, the migrations of `durable` among it, and
    `restart-policy` keeps the context until the operation ends. Taken: (a). A listener that ignores its context still holds the queue, as a goroutine cannot be killed (`08` section 1.6).
  - **`05` section 5.6, `06` section 3 and four figures** show the order of a write and of a request as decision 1 and the addition on P04 have it: 03-kernel-identity-tenancy, 05-change-write-path, 06-approvals-notifications and 06-approve-remediation.
  - **Not built, and of a later step**: `aiops_verify_checks_total` (`03` section 6), which counts the two checks and comes with the second one (S8b); the columns of the tenant tree and the attempts on the overlay (S4b).
- **2026-12-24: the strict review before the merge to `main`.** Decided under the owner's delegation of 2026-12-05:
  - **A fault at the dispatch costs no approval** (decision 6; ADR-046 decision 6). `change-hub` took the denial for a listener that was away for a verdict, so the change went back and people voted again, which the accepted text of ADR-046 excludes and the addition on P10 here had. (a) As stated; (b) the change goes back, and ADR-046
    says so for this gate: a freeze that restarts would void every approval of its scope. Taken: (a). The case `changes/gate-denies` of the suite holds every provider to it, and attempt 20 of `test/policy-bypass` the real rows.
    The error has that of each listener that could not be asked, which the case asks for since 2026-12-25: the fake named the first vote alone, and so nothing where another listener had allowed first.
  - **The tier of a dispatch is that of the ticket** (the addition on P07). A rule on both gates cost a second vote one tier higher than the first, up to two people for an action of L1.
  - **A call is not made once its lease is over.** `remediation` checked the token, and then waited for the record of the call behind the other writers of the chain. It looks at the clock once more after that, and refuses the call with nothing written.
  - **What "no executor was called" rests on** in `test/policy-bypass`: the record of the dispatcher, and beside it a line for each write that the far ends of the two executors take, whoever asked for it. The first alone does not show a write that goes around the dispatcher, which is what the attempts exclude.
  - **Attempts that the table lacked**: 2d, each other row that a write leads through, disabled; 3b, a tier below the floor in the profile, the site and a patch; 20e and 20f, a listener that is away at the dispatch and at a notice; and 23b, a remote row on a site of two tenants that does not say so. Those on a remote listener run on a site of one tenant, `default`.
  - **One wait of the attempts is two minutes and not one**, that of 20e for the write once the freeze is back. `remediation` looks at a change that waits again after as long as it has waited, up to a minute, and plans and writes behind that look, so one minute can be too short with nothing wrong. Every other wait
    for a change stays at one minute: commit `5f26f34d4` had doubled them all and did not say so. (a) As stated; (b) two minutes for each, which hides a slow row where nothing has to wait. Taken: (a).
  - **The guards of the ledger** that no test held have one each: the digest of the stored plan and of the ticket, the tenant of a token, and the ticket and the digest under the lock. That a dispatch looks at the state there too is a second layer over the table of moves, and says so.
