# ADR-045: Caller transactions and SQL authority — S0 findings

- Status: **S0 continuation scope approved by the owner, 2026-11-12; typed operations adopted as the plugin transaction surface by the owner, 2026-11-19 (decision section at the end).** The original raw-SQL gate remains recorded as failed. **The S3 legs were ratified on 2026-12-23** under the owner's delegation of 2026-12-05, on a run that passed on a shared host (the result section of that date); a run on a dedicated host is owed before 0.1.0. The `audit` leg was proved with `audit-chain` at S4a and is **ratified 2026-12-24** at the exit of S5 (the addition of that date); the replica leg stays open to S4b.
- Date: 2026-11-12.
- Scope: S0 correctness evidence and the next experiment, not an accepted change
  to the canonical SQL contract or the later S3 definitions.

## Context

The accepted design uses a caller-owned PostgreSQL transaction, one role/schema
per plugin, FORCE ROW LEVEL SECURITY, and unmodified River InsertTx with a
provider-only role switch. Only the infrastructure participants join that
transaction. The kernel holds no database policy. In-process code is trusted,
not a sandbox against hostile code; the SQL view must nevertheless make its
actual authority clear.

The [frozen criteria](../design/s0-spike-criteria.md) require explicit negative
probes for role/scope-setting changes through the caller's SQL capability. They
are not replaced by a successful direct cross-schema permission denial.

## Measured S0 evidence

On PostgreSQL 16.15, a dedicated fixture used a fresh nonowner runtime login with
NOSUPERUSER, NOBYPASSRLS, NOINHERIT and no role/database creation. It was allowed
to assume the caller and jobs no-login roles, as needed by the mechanism under
test. Scoped tables used ENABLE and FORCE RLS; live fsync and synchronous_commit
were on. The caller transaction entered its own role and a synthetic scope.

The control-enhanced [raw result](../../test/spike/s0/results/20261112T064938Z-sql-boundary-controls-race.json)
and [test log](../../test/spike/s0/results/20261112T064938Z-sql-boundary-controls-race.log)
record process exit **1** under the race detector and classification **fail**.
Before setting tampering, the own scope was visible, the foreign scope was not,
and a missing scope saw zero rows. Rollback left no attack row; the reused pool
backends returned to login role with no scope setting. The earlier qualified
three-file run and its repetition are also retained. The attack observations are:

| Caller statement/capability | Observation |
|---|---|
| SET LOCAL ROLE jobs | Entered the jobs role |
| RESET ROLE | Returned to the login principal |
| set_config of the scope followed by a scoped SELECT | Read the other synthetic scope under FORCE RLS |
| set_config of the scope followed by INSERT | Wrote the other scope; transaction rolled back |
| SET LOCAL scope setting | Changed the setting used by the policy |
| Direct outbox-schema INSERT under the caller role | Denied, SQLSTATE 42501 |

Every attack transaction was rolled back. A race-instrumented repetition
[also failed](../../test/spike/s0/results/20261112T064330Z-sql-boundary-race.log)
for the same assertions, with no race-detector diagnostic. Focused vet completed
without diagnostics. These are not passing acceptance results.

The first invocation is retained but has an unqualified live-directory source
hash because a noncompiled draft appeared between build and run. The qualified
rerun used exactly the three compiled source files and a matching executable
hash. See the [evidence index](../../test/spike/s0/results/README.md).

### Limits of the finding

This minimal experiment used raw pgx.Tx SQL with a mutable transaction setting.
It does **not** prove that every SQL-view implementation is unsafe, that River
InsertTx failed, or that atomic cross-plugin participation is impossible. The
fixture uses a string-valued scope setting rather than a complete opaque Handle/
Tx wrapper; that mechanism choice is stated, not attributed to an implemented
product service. The accepted Tx sketch does expose SQL-string Exec/Query methods,
so these operations are exercised through that capability, not sqlDriver access. River
insertion, four-participant atomicity, worker identity, role-switch cost and
restart/load have not been measured. No product SQL definition exists yet.

The result does prove that this role/GUC mechanism alone is not an unforgeable
capability boundary against SQL that deliberately changes the same session
identity/settings. It must not be described as such. PostgreSQL checks SET ROLE
against login-session membership; FORCE RLS does not make an ordinary custom
setting immutable.

## Owner direction for the next experiment (2026-11-12)

The owner selected option A: continue the bounded spike while retaining the
original guarantees. Keep the measured failure and frozen criteria unchanged.
Options B and C below remain unselected alternatives, not permission to weaken
isolation or change atomicity. No final mechanism or S0 completion is accepted.

### A. Continue a bounded transaction-authority design spike (approved scope)

Retain caller-owned atomic transactions, FORCE RLS, infrastructure-only Tx
participants and unmodified River. Investigate a mechanism that distinguishes
trusted transaction authority from caller SQL, with explicit provenance for the
scope and restricted privileged operations. Validate it on the same negative
cases before selecting an implementation. Possible database capabilities,
separate principals and scoped function paths need their own experiment; none
is asserted to work with River InsertTx yet. Do not use a SQL-text blacklist.

The first deliverable is evidence of feasibility or incompatibility, not a new
accepted contract. Any change in role topology, Tx surface or identity mechanism
requires an owner-approved amendment to the canonical record in the same change.
No third-party dependency is added without its licence check. Before any later
probe can report green, controls must assert the expected denial SQLSTATE and
successful follow-up state; a timeout, connection loss or unrelated SQL error is
not a valid refusal. Positive observed escapes in this run remain failures
regardless of that future validation strengthening.

### B. Explicitly classify role/GUC changes as forbidden trusted-code behavior

Record that the existing mechanism protects against ordinary missing/mistaken
scope and unauthorized direct schema access, not deliberate role/scope rewriting
through raw SQL. Preserve the failing adversarial test as a documented boundary
rather than converting it into a pass. This changes the interpretation of the
SQL guarantee and the frozen acceptance requirement; it therefore requires the
owner's explicit approval and a canonical/criteria amendment before continuing.
It is not a silent simplification justified by schedule.

### C. Require a stronger boundary and permit a different participation contract

If unforgeable isolation through unrestricted caller SQL is required and no
compatible capability mechanism passes, propose a different transaction
participation design with its durability/atomicity tradeoffs. Do not silently
replace same-transaction InsertTx with an outbox bridge or another jobs engine.
Such a change needs a separate owner-approved architecture amendment and
re-baselined tests.

## Approved follow-up observation

The owner authorized option A without weakening the original guarantees. A
separate [pre-execution protocol](../design/s0-sql-authority-followup.md) fixed
three falsifiable hypotheses without modifying the original frozen criteria.
The [recorded matrix](../../test/spike/s0/results/20261112T072707Z-authority-matrix.json)
reproduced their limitations under the race detector:

1. REVOKE SET on the ordinary custom setting does not prevent set_config scope
   tampering; the foreign scoped row remains readable.
2. A SECURITY DEFINER helper attempting SET ROLE is refused with 42501.
3. Removing jobs SET membership denies the identical ordinary role switch to
   both caller SQL and the trusted direct transaction call site, both 42501.

The diagnostic test exits 0 because it correctly records those limits, with
classification `incompatible-mechanisms-reproduced`; the original gate remains
failed. Two earlier follow-up attempts failed before database statements due to
an outdated private endpoint after Docker reassigned an ephemeral published
port. They are retained as inconclusive setup runs, not hypothesis outcomes.

These results match PostgreSQL's documented [session-user membership rule](https://www.postgresql.org/docs/16/sql-set-role.html)
and [parameter-privilege limits](https://www.postgresql.org/docs/16/ddl-priv.html#DDL-PRIV-SET).
Under these exact assumptions, ordinary SET ROLE on one unrestricted-SQL session
cannot authenticate which Go call site issued it. A private Go context flag,
NOINHERIT, LOCAL versus session scope, a random prepared-statement name or a
privilege grant window does not establish that provenance.

A protected tenant-binding registry or signed capability may be investigated
separately; neither is an implemented solution or a provider-role fix. It must
resist replay, introspection, scope replacement, rollback/savepoints and pool
reuse. If a new authenticated executor, query capability, server extension or
restricted SQL surface is needed, its change to the accepted role/Tx mechanism
must be presented to the owner before adoption. No claim that all same-transaction
InsertTx approaches are impossible follows from this diagnostic.

## Independent ordinary atomicity evidence

A separate ordinary-functional fixture has now exercised state, unmodified River
InsertTx, outbox and audit on the same caller-owned transaction. The
[actual result](../../test/spike/s0/results/20261112T174224Z-ordinary-atomicity.json)
records 21 selected passing cases under the race detector, with fsync and
synchronous_commit on: two scoped commits, precommit invisibility, equal writer
transaction IDs, rollback and SQL errors at participant boundaries, failed restore
on an aborted transaction, explicit rollback after cancellation, own connection
loss before commit, missing scope, direct foreign-schema denial and reuse.

This deliberately uses the original unsafe role/GUC mechanism and a provider-owned
identity-column extension. It is evidence for ordinary atomic participation only,
not SQL-authority acceptance, a new capability mechanism, background identity,
performance or a final S3 contract. The failed authority gate is not waived.

## Unexecuted capability hypothesis and tool boundary

A further role-capability protocol and test-only source artifact were prepared
under option A as local-only excluded drafts; they are not included in this
reviewed checkpoint. The hypothesis uses a
capability-authenticated definer grantor, transactional jobs membership and a
same-transaction provider window, restoring/revoking authority before caller SQL
resumes. It does not claim tenant authenticity or unmodified River compatibility.
Prepared-plan substitution, caller-controlled callbacks/deferred SQL, cross-session
cache visibility and shared-role lock serialization are named falsifiers.

A tool-policy review rejected the subsequent protocol-hash shell operation before
execution. That request was not retried or routed through another tool/child.
The capability artifact is **not formatted, compiled or executed** and has no
experimental result. Public-source reasoning and drafted code are not feasibility
acceptance. This ADR authorizes no workaround for tool restrictions and selects
no new authority mechanism.

## Owner-approved typed-operation investigation (not adoption)

After the existing role/GUC limitations and ordinary-functional evidence were
reported, the owner explicitly approved the bounded
[typed-operation surface spike](../design/s0-sql-typed-operations-proposal.md),
selecting “Duyệt spike typed operations, giữ nguyên guarantee”. This permits
investigating a caller Tx without unrestricted SQL-string Exec/Query, while
infrastructure retains its private raw-driver access for the same transaction
and unmodified River InsertTx. It does not approve a new canonical Tx definition
or a final authority mechanism; adoption requires results and a separate explicit
amendment/confirmation. Isolation, atomicity and all unchanged budgets remain.

The rejected capability operation and local drafts remain excluded and unexecuted.
The new investigation must have its own preexecution protocol and reviewed
closed operation surface, with no raw-SQL escape hatch or blacklist. It cannot
retroactively convert the original raw-SQL gate failure into a pass.

## Consequences while proposed

- The bounded transaction-authority correctness spike may resume under option A;
  dependent infrastructure/performance acceptance remains paused until the
  mechanism passes. No failed threshold is waived. Independent kernel work may
  resume with its accepted self-disposal meaning, but no concurrency choice or
  final-port acceptance is inferred from the observations so far.
- No mitigation is implemented by this ADR, and no raw SQL restriction is
  presented as already enforced.
- S0 remains incomplete. Later S3 ratification of definitions/providers and all
  previously open legal/product decisions remain open.

## Restart gate observation, 2026-11-18

The first frozen-scale run of the [full restart gate](https://github.com/mutex-solutions/aiops-platform/blob/66c0131e35144b12139bb684f1867550f51582e6/plugins/jobs-river/internal/s0workers/restart-README.md)
on an idle dedicated host failed and was stopped in pool cycle 20 of 30. Every
acknowledged ID completed in cycles 1 to 6; from cycle 7 completion fell behind,
and from cycle 10 none of a cycle's own IDs completed in time. The retained job
table grows by 15,000 rows per cycle.

Attribution on PostgreSQL 16.15: River's fetch (`JobGetAvailable`) run as the
jobs role is subject to forced row-level security on `river_job`. For a role
subject to a policy the planner may use column statistics only through leakproof
operators; the enum equality on `state` is not leakproof, so the selectivity of
`state = 'available'` is overestimated and, once the table is large, the plan
changes from the prioritized fetching index to a sequential scan with a sort on
every fetch. The same statement uses the index for a superuser, for a role that
bypasses row-level security, and for an owner without forced row-level security.
The policy shape does not matter. With sequential scans disabled for that role as
a diagnostic, twelve cycles on a 160,000-row table each completed all IDs within
one second.

This is a finding about the transaction-authority design under evaluation here,
not about the harness: forced row-level security on River's own tables does not
scale with retained history. Options not yet chosen: a jobs role that is not
subject to row-level security on River's tables, bounded retention of finished
jobs, or both. No mitigation is implemented. The restart gate remains failed at
frozen scale.

## Owner decision on River's tables: jobs role outside row-level security, bounded retention, 2026-11-18

Status: **decision recorded before implementation.** It answers the finding above
for the probe fixtures. It does not accept the transaction-authority design, does
not change the failed SQL authority gate, and the restart gate stays failed at
frozen scale until it is rerun on the idle host.

The owner decided:

1. The jobs role is **not** subject to row-level security on River's own tables.
   Tenant isolation for job data rests on the typed-operations surface (callers
   never get raw SQL on those tables) and on grants, not on policies over
   `river_job`.
2. Finished jobs get bounded retention through River's own cleaner instead of
   being kept forever.

### Role and ownership design

Smallest change that implements (1): **River's five tables stay owned by the
separate NOLOGIN migration owner, row-level security is disabled on them (never
enabled, so also not forced), and they carry no policies.** The jobs role stays a
NOLOGIN, NOSUPERUSER, NOBYPASSRLS nonowner with exactly the table grants it has
today. Nothing else about the role topology changes.

| Principal | Access to River's schema and tables |
|---|---|
| Migration owner (NOLOGIN) | Owns the five tables and their sequences; used only by the migration session. The runtime login is not a member. |
| Jobs role | USAGE on the River schema; SELECT, INSERT, UPDATE, DELETE on `river_job`, `river_leader`, `river_queue`, `river_notification`; SELECT on `river_migration`; USAGE and SELECT on the sequences. No other privilege, no ownership, no BYPASSRLS. |
| Caller roles (per plugin) | **None.** No schema USAGE and no table privilege of any kind. |
| Runtime login | None of its own. It still holds SET-only, NOINHERIT membership in the caller and jobs roles; that is the recorded known-unsafe mechanism and is unchanged here. |
| PUBLIC | None. |

Because RLS is disabled on those tables, the planner has no security-barrier
qualifier to apply to the jobs role and may use column statistics, which is what
restores the index plan for River's fetch. The five tables are checked in the
fixtures as `relrowsecurity = false`, `relforcerowsecurity = false`, zero rows in
`pg_policy`, owner equals the migration owner.

Where `river_job` gets the experimental `tenant`, `scope_id` and `writer_xid`
columns, they remain defaults stamped from the transaction setting and
`pg_current_xact_id()`. They are provenance written by trusted infrastructure,
no longer filtered by a policy.

### What now carries the isolation guarantee

A caller cannot read or write another tenant's job rows because it cannot touch
`river_job` at all, by three layers that do not depend on RLS: (a) the closed
typed-operations surface in `s0typedops` has no operation that names a River
table, accepts SQL text or returns the underlying transaction, and the River
insert runs only from private infrastructure code; (b) the caller role has no
USAGE on the River schema and no privilege on any River table, so the same SQL
issued under the caller role is refused with SQLSTATE 42501; (c) the only role
with privileges on River's tables is the trusted jobs role, which by design sees
all tenants because fetch, completion, rescue and cleanup must.

Say plainly what RLS did and did not protect on these tables. Only the worker
fixture gave the caller role anything on River tables (a SELECT on `river_job`
filtered by the tenant setting, plus schema USAGE); that grant is removed, since
no caller needs it, and the caller role now has no privilege at all. With no
privilege, a policy for it protects nothing that the grants do not already
refuse. The jobs role needs every row, so its policy was
`USING (true)` in the worker and typed-operations fixtures: it filtered nothing.
The only place a policy constrained the jobs role was the atomicity fixture
(`s0txprobe`), where it was keyed to the same writable transaction setting whose
rewriting is the recorded failed gate.

### What is given up compared with forced RLS

- Defence in depth against a caller that obtains raw SQL **as its own caller
  role**: none was provided by RLS on River tables and none is lost, since the
  grants deny everything first. Isolation of the caller-owned tables is not
  affected (below).
- In fixtures that retain the known-unsafe SET membership, a caller with raw SQL
  can `SET ROLE` to the jobs role and then read and write **all** tenants' job
  rows. Before this change, in `s0txprobe` that additionally required rewriting
  the writable scope setting (which is itself a recorded escape); in the worker
  and typed-operations fixtures it was already possible. This is one fewer step
  in one fixture, not a new class of escape, and it is the same weakness as the
  failed gate: a real design must not let callers enter the jobs role at all.
- In `s0txprobe` the policy `WITH CHECK` on `river_job` (tenant and writer
  transaction equal to the current transaction's) no longer rejects a direct
  insert by the jobs role with a forged tenant column. The integrity of those
  columns now rests on the defaults and on only trusted infrastructure running
  the insert.
- A bug in trusted infrastructure that makes it query another tenant's job row
  as the jobs role would not have been caught by RLS either (the jobs policy
  has to admit every row).

### What stays under row-level security

Nothing outside River's five tables changes. The caller-owned result table
(`result`), the typed-operations records, outbox and audit tables, the
atomicity fixture's state, outbox and audit tables and the SQL-boundary probe's
tables keep ENABLE and FORCE ROW LEVEL SECURITY with their tenant/scope policies,
and the existing tests that assert caller isolation there stay.

### Alternatives rejected

- **Grant BYPASSRLS to the jobs role.** It is a role attribute: it applies to
  every table the role is or will be granted, in the whole cluster, and silently
  disables any policy on them. A later grant to the jobs role on a caller-owned
  table would then expose that table. The fixtures assert NOBYPASSRLS on every
  role and that invariant is kept.
- **Make the jobs role the owner of River's tables, RLS not forced.** It fixes the
  plan too, but turns the runtime role into one that can ALTER, DROP, TRUNCATE,
  GRANT, create triggers and turn RLS back on, and merges the migration and
  runtime roles. The login can SET to it in these fixtures. It buys nothing over
  disabling RLS.
- **Keep policies and make them cheaper.** The policy shape does not matter (see
  the finding): any policy applying to the role disables use of non-leakproof
  statistics.
- **Per-role `enable_seqscan = off`.** Diagnostic only; it hides the symptom and
  disables the index-less plan for legitimate scans.

### Bounded retention

River's cleaner is a maintenance service of the client that holds leadership
(elected through `river_leader`); it is not run by a client that is not leader.
At the pinned v0.51.2 its options on `river.Config` are
`CompletedJobRetentionPeriod`, `CancelledJobRetentionPeriod` and
`DiscardedJobRetentionPeriod` (defaults 24 h, 24 h, 7 d; `-1` disables deletion of
that state; the fixtures so far set `-1`) and `JobCleanerTimeout` (default 30 s).
The pass interval is fixed at 30 s, and each pass deletes in batches of 10,000
rows ordered by `id`, with a short pause between full batches. A job becomes
eligible once `finalized_at` is older than its state's retention.

Harness rule, so that observation cannot race the cleaner: the restart gate reads
durable completion by SQL (a poll joining `river_job` and the caller-owned
`result` table, then a final sweep per cycle). The cleaner deletes only
`river_job` rows; it never touches `result`. The probe app takes the retention
period as a parameter and **refuses a value shorter than twice the upper bound of
one cycle** (warm-up, window, completion budgets and the sweep), so a cycle's final
sweep always precedes any deletion of that cycle's jobs. As a second line, an
acknowledged ID whose result row exists but whose job row is gone at the final
sweep is reported as its own failed bound; it is never counted as completed.

The results of the rerun at frozen scale and the numbers measured on the
development host will be appended here as a separate dated section.

## Effect of the jobs-role and retention change on the development host, 2026-11-19

Status: **observations on a busy shared development host, reduced scale; not the
frozen-scale rerun.** PostgreSQL 16.15, fsync and synchronous_commit on, two runs
sharing the host at times, so absolute latencies mean nothing here and are not
used. The change is implemented in the probe fixtures as decided above (River's
tables owned by the migration owner, RLS disabled, no policies, jobs-only
privileges, no caller privilege; four tests rewritten, see the package READMEs)
and the restart gate takes River's retention as a parameter
(`S0_WORKER_RESTART_FULL_JOB_RETENTION_SECONDS`, default 900 s, refused below
twice the cycle bound, 0 for off).

**Plan.** Same table, same role, same statement (River's fetch shape, 150,006
retained rows, freshly analyzed), only the row-level security switched:

| Fixture design | Plan | Cost | Buffers | Execution |
|---|---|---|---|---|
| No RLS on `river_job` (now) | Index scan, `river_job_prioritized_fetching_index` | 0.42..6.20 | 3 | 0.08 ms |
| Forced RLS plus `provider_jobs USING (true)` (before) | Seq Scan, Sort, LockRows | 9,424.70 | 3,183 | 104.7 ms |

Inside the gate, the plan printed as the jobs role was the fetching index at
150,000 rows (cost 0.42..8.46, 3 buffers, 0.08 ms) and again after twelve cycles at
179,963 rows (0.15 ms).

**Scans and completion, retention off, 150,000 pre-grown rows, 12 pool cycles at
100 ids/s** (5 s warm-up, 20 s window, 100 recovery IDs, no
`DIAG_JOBS_NO_SEQSCAN`): every cycle durably completed 2,500 of 2,500
acknowledged IDs (30,000 of 30,000), every frozen bound of every cycle passed at
this scale (ack-to-completion at most 0.56 s, recovery 0.10 to 0.41 s), `river_job`
grew from 150,000 to 179,963 rows. Sequential scans of `river_job` per cycle:
one in cycle 1 reading exactly 150,000 tuples (the observer's own seeding scan of
the pre-grown rows, whose counters arrived after the baseline read), and **0 scans,
0 tuples in cycles 2 to 12**; totals at the end: 16 scans, 150,000 tuples read,
196,516 index scans. The first frozen run had read 97,389 scans and 6.59 billion
tuples. Below roughly 7,500 rows the planner does choose a sequential scan for the
fetch on its own (small table); from about 10,000 rows it did not.

**Retention on, 30 pool cycles, retention 240 s (the minimum for these shortened
cycles is 230 s):** 75,000 of 75,000 acknowledged IDs completed, every bound passed,
`jobs_removed_before_final_sweep` was 0 in every cycle. Live rows rose to about
24,600 by cycle 10 and stayed between about 22,200 and 24,800 to cycle 30 (rows written
would otherwise be 75,000). Table plus index size went from 3.2 MB to 22.7 MB by
cycle 10 and then crept to 34.3 MB by cycle 30 while live rows stayed flat: dead
tuples wait for autovacuum (13 runs, 9,075 dead tuples at the end), so the size is
bounded by churn, not by history, but it is not constant over this short window.
River's fetch averaged 0.27 ms and 25 buffers per call over 33,888 calls (max
5.5 ms); the old design needed about 4,900 buffers per call at 160,000 rows. River's
own delete (`JobDeleteBefore`) averaged 16.7 ms and 4,803 buffers per call and reads
the retained table sequentially, about once per 30 s pass (1 sequential scan of
about 26,200 tuples per cycle from cycle 10): bounded by the retained size, so at
the 900 s default roughly 90,000 rows per pass.

**Retention on over pre-grown history** (150,000 rows finished an hour earlier,
retention 240 s, 6 cycles): the cleaner removed most of them in the first
cycle (live rows 12,441 after cycle 1, 4,906 after cycle 2), 15,000 of 15,000 IDs
completed and every bound passed; file size stayed at 66 to 72 MB (space is reused,
not returned).

**Not shown.** No frozen-scale run (30 + 30 + 30 + 10 cycles, 30 s warm-up, 120 s
window, 1,000 recovery IDs, about 4.3 hours) was made here; the restart gate
remains failed at frozen scale until it is rerun on an idle host with this change.
The SQL-boundary probe (`s0probe`, `TestSQLViewBoundary`) was not touched and
still fails for its recorded reason (a caller's `set_config` of the scope followed by
a scoped read of the other scope's row under FORCE RLS on its own tables, along with
the role-switch escapes). The role/GUC mechanism, the transaction-authority
decision and the S0 status are unchanged by this section.

## Restart gate rerun at frozen scale, 2026-11-19

With River's tables out of row-level security and finished jobs retained for 900
seconds, the [full restart gate](../../test/spike/s0/results/restart-full-frozen-scale/invocation.json)
was rerun on the idle dedicated host and met every frozen bound in all 100
cycles: 30 pool, 30 client and 30 listener recreations and 10 combined, with
15,000 IDs per cycle at 100 per second. Every acknowledged ID completed, with no
duplicate logical result and no River retry; the longest acknowledgement to
durable completion was about one second and the longest recovery about 0.4
seconds; the job table held at about 93,000 live rows.

This is candidate evidence. It does not change the status of the raw-SQL
authority gate, which remains failed, and acceptance stays with the owner.

### Note, 2026-11-19: resource and leak accounting added after that pass

The restart gate's section 10 accounting (warmed baseline, checkpoints after cycles 0/10/20/30,
teardown check against the harness baseline; see [`restart-README.md`](https://github.com/mutex-solutions/aiops-platform/blob/66c0131e35144b12139bb684f1867550f51582e6/plugins/jobs-river/internal/s0workers/restart-README.md),
"Section 10 requirements") was added after the recorded frozen-scale pass above. That pass ran a
binary without it, so it does not cover section 10: for section 10 it is "not evaluated", and the
per-cycle goroutine and descriptor counts in its log are observations only. Section 10 needs a rerun
of the gate with this accounting.

## Decision: typed operations are the plugin transaction surface, 2026-11-19

Status: **accepted by the project owner on 2026-11-19.** This is the adoption that
the typed-operation investigation above left open.

1. The transaction a plugin receives carries no SQL-string method. `Exec`,
   `Query` and `QueryRow` are removed from the plugin-facing `Tx`.
2. A plugin reads and writes through a closed set of typed operations declared
   with its schema and reviewed with the plugin, or through opaque query
   capabilities the provider issues. The provider generates the statements and
   binds every caller value as a parameter. A caller value can never choose a
   role, a setting, a statement, a function or a schema.
3. Infrastructure participants (jobs, events, audit, kv) keep a private
   raw-driver path on the same transaction, so a state change, its job, its
   event and its audit row still commit together or not at all, with River's
   `InsertTx` unmodified.
4. Role switching and row-level security on plugin-owned tables remain as
   defence in depth. They are not the authority boundary: the first probe showed
   they cannot be, and that result stays recorded as a failed gate. It is not
   converted into a pass.
5. A free-form query is not available to a plugin. It needs a reviewed catalog
   extension or a separately scoped privileged provider.

Why: the escape the first probe found is a property of PostgreSQL sessions, not
of a configuration, so no role or setting arrangement closes it while a caller
can submit SQL text. With typed operations a defect in a first-party plugin
cannot cross tenants through the database, because no path carries SQL text
from the plugin. Third-party plugins in a hosted profile run remote and hold no
transaction at all.

Evidence the decision rests on: the typed-operation probe
(`plugins/jobs-river/internal/s0typedops`) commits and rolls back all
participants atomically, refuses cross-scope access, arbitrates revocation
against commit, and rejects each injected catalog fault; it runs against
PostgreSQL 16 on every push. The restart gate passed at frozen scale with the
jobs role outside row-level security on River's tables.

What this does not settle, and is owed at S3 with the `sql` definition: the
concrete Go shape of an operation catalog and how a plugin declares it; the
review and versioning rule for a catalog change; whether the SDK still needs the
driver's row and tag types; the fake and the conformance suite of the typed
surface; migration admission. The limits recorded for the probe still apply: it
is a closed-surface fixture, and it does not protect against native code that
bypasses the surface, which is why in-process plugins stay inside the signed
distribution.

Canonical record changed with this decision, in the same commit: `00-decisions.md`
(transaction contract), `07-c4-plugin-sdk.md` §4.4 (interface, example and rule
2) and the plugin record's transaction contract (interface).


## Restart gate with leak accounting, 2026-11-19

Evidence: `test/spike/s0/results/restart-full-section10/` (commit `e34047e`,
15,169 s, dedicated host). **Pass at frozen scale: 100 of 100 cycles** across
the pool, client, listener and combined arms; every scheduled id was
acknowledged and durably completed, with none unacknowledged and none durable
without an acknowledgement. The leak accounting of the criteria's section 10
passed in all four arms with no finding: quiescence before measurement,
teardown back to the harness baseline, no file-descriptor growth, disposed
generations owning nothing, connections accounted per owner generation, and no
open transaction or stuck statement. This supersedes the earlier frozen-scale
run, which predates the accounting.

## Restart gate on kernel-owned resources, 2026-11-20

The criteria require the restart probe to be rerun "with resources owned by
[the final kernel's] real effects and actual lease/quiesce behavior". Evidence:
`test/spike/s0/results/restart-full-kernel-owned/` (commit `d683ebe`, 15,170 s,
dedicated host). The pool, the job clients and the listener are three kernel
fibers; each resource is created in an effect; a restart is a kernel batch
update of the fiber; dependants return by availability alone; handlers and
jobs hold leases for their whole duration.

**Pass at frozen scale: 100 of 100 cycles.** No acknowledged id was lost and
none was durable without an acknowledgement. Recovery took 252 to 454 ms
(median 404 ms) against the 5 s bound. In every cycle the kernel's own record
showed leases open at the restart request, the unload waiting for them inside
the drain deadline, the order quiesce, drain, dispose, no fiber leaked, blocked
or failed, and a nil `Settle`. The section 10 accounting, extended with the
kernel's goroutines as declared owners, had no finding in any arm, and no
kernel goroutine remained after `Close`.

One behaviour differs from the library-owned variant and is by design of the
kernel: while a listener restarts as a dependant of the pool or the clients,
its accept loop is closed, so clients see refused connections (3 to 18 retried
attempts per cycle, all inside the operation timeout) where the library
variant answered 503.

## Addition of 2026-12-19 (S3, group 1): catalog, roles and bootstrap

Status: first of the two dated additions that ADR-064 decision 2 requires under the
owner's delegation of 2026-12-05. It records the shape that the code of S3 groups 1
and 2 builds on: ADR-064 decisions 20 to 24, the operation catalog and its names, the
roles and the bootstrap file, and River's tables and retention. It does **not** ratify
the transaction leg, the revocation arbitration or the role-switch measurements of
ADR-064 decision 25; those remain open to group 3, whose second addition ratifies the
S3 legs and edits the row of `08` §3.1 only once they pass. The ADR's status and that
row keep their state until then.

### Decision 20: the operation catalog

- A plugin declares its catalog with its schema in `Spec.Durable`. An operation is a
  value of a generic type of `sdk/def/sql/v0`, built from a closed set of kinds over
  the tables of the plugin's own schema: `Insert`, `Upsert` on a declared key, `Get`
  by key, `Update` of declared columns by key, `GuardedUpdate` by key, `Delete` by
  key, `List` with equality and range filters on declared columns with one order and
  a limit, and `Count`. `GuardedUpdate` adds an input amount to a declared numeric
  column only where that column plus the amount stays at or below a declared bound
  column of the same row, in one statement that returns the row or reports that the
  guard did not hold; it is the lease of `limiter`. Input and output are Go structs
  whose fields map to columns.
- `sql-postgres` generates one statement per operation when the catalog is admitted,
  checks it against the applied schema and binds every input field as a parameter. On
  a tenant table it writes `tenant_id` from the tenant of the transaction's handle on
  every insert and upsert; admission refuses an operation whose input maps a field to
  `tenant_id`. The declared key of an upsert there is unique within a tenant: the
  conflict target is `tenant_id` and the key, and the table needs a unique index on
  exactly those columns (2026-12-22). A need beyond these kinds is a new kind, a minor
  of `sql` reviewed as a definition change, never SQL text in a plugin. Opaque query capabilities are issued
  only to the consumers of `platformSql`, each over its own schema, and to the
  infrastructure participants.
- The Go names in `sdk/def/sql/v0` are `Kind` (`KindInsert`, `KindUpsert`, `KindGet`,
  `KindUpdate`, `KindGuardedUpdate`, `KindDelete`, `KindList`, `KindCount`),
  `Operation[In, Out]`, the closed `OperationDecl`, `Descriptor`, `Field`, `Filter`,
  `FilterOp`, `Order`, `Guard`, and `Catalog` with `Descriptors()` and `Digest()`.
  The constructors are `Insert`, `Upsert`, `Get`, `Update`, `GuardedUpdate`, `Delete`,
  `List` and `Count`; the definition errors are `ErrCatalog`, `ErrGuardNotHeld`,
  `ErrNotFound` and `ErrLocked`.

### Decision 21: catalog review and versioning

The catalog is part of the schema declaration. Its digest is in the manifest's
`durable` entry and in the registry beside the schema version. A change of an
operation is reviewed in the plugin's change with its schema; an operation that binary
N-1 uses stays valid on schema N (expand-then-contract); a new kind is a minor of
`sql`. `plugin check` and admission compare the manifest's digest with the code. One
version keeps one compatibility rule; there is no separate catalog version beside the
schema version.

### Decision 22: pgx and the package layout

The plugin-facing package `sdk/def/sql/v0` (the keys `sql` and `platformSql`, `Tx`,
the operations and their results) carries no driver type and imports no driver. pgx
v5 is imported by `sdk/def/sql/v0/driver`, which holds `sqlDriver`, `migrationSql`,
the statement generator and the migration applier, and by the fake and the suite of
`sql`; `kv`, `jobs` and `events` and their fakes and suites import only the
driver-free package, so `sdk/remote` and `sdk/remotehost` keep no pgx line. The
require list of `sdk` gains pgx v5.11.0 and the five lines of its graph (`pgpassfile`,
`pgservicefile`, `puddle/v2`, `golang.org/x/sync`, `golang.org/x/text`). `deflint`
admits that one import in `sdk/def/sql/v0/driver`, the fake and the suite of `sql`.
The SDK needs none of pgx's row and tag types: the plugin surface needs none, and
`sqlDriver` needs `pgx.Tx` and a pool for River's driver. `driver/` is admitted beside
`fake/` and `conformance/` for `sql` alone, and `internal/` for `tenants` alone.

### Decision 23: the roles and their bootstrap

One migration owner (no login), one migration login, one role-admin login, one
platform role (no login), one platform login and one runtime login are created by one
bootstrap SQL file shipped with the release. The migration owner owns every plugin
schema, River's tables and the outbox namespace, holds `CREATE` on the database and
has no `CREATEROLE` or `BYPASSRLS`; its one member is the migration login. The
migration login has `SET`-only, `NOINHERIT` membership in the migration owner and no
`CREATEROLE`, superuser or `BYPASSRLS`; only `sql-platform` connects as it and applies
plugin migration files after `SET LOCAL ROLE` to the owner. The role-admin login holds
`CREATEROLE` and `ADMIN`-only membership in the roles it creates, with `INHERIT` and
`SET` false, no membership in the migration owner or platform role, and only runs the
leader's own role statements, never a plugin's file. The platform role has no
`BYPASSRLS` and holds no grant at S3; the platform login has `SET`-only, `NOINHERIT`
membership in the platform role and in the roles of the bound consumers of
`platformSql`. The runtime login owns no table, holds no `CREATEROLE`, superuser or
`BYPASSRLS`, is `SET`-only and `NOINHERIT` member of the per-plugin roles, the
maintenance roles and the jobs provider's role, and is never a member of the
migration owner or platform role; `sql-postgres` connects as it.

The `durable` leader creates one role per plugin (with its schema, or alone for a
participant with no schema), a maintenance role per participant with a namespace of
its own, the jobs provider's role, and the outbox writer role, all without login and
without `BYPASSRLS`. The outbox writer role owns the `SECURITY DEFINER` functions of
the outbox namespace (ADR-064 decision 12). Every role of the table is named by a
prefix of at most 15 bytes `[a-z][a-z0-9]*_` fixed per site database, a letter of its
kind (`p` plugin, `m` maintenance, `w` writer, `s` bootstrap principal) and `_`, then
a name of at most 61 bytes; two sites' databases on one cluster share no role name.
The bootstrap sets the prefix, creates the first six principals, revokes `CONNECT` and
`TEMPORARY` on the site database from `PUBLIC`, grants `CONNECT` to the four logins,
and does nothing else. The runtime login's `SET` membership in the plugin and jobs
roles is the recorded known-unsafe mechanism of ADR-045:273, kept: only the
participants of `sqlDriver` hold a raw transaction, and role switching and row-level
security stay defence in depth, not the authority boundary.

### Decision 24: River's tables and retention

River's tables stay as the owner decided on 2026-11-18: owned by the migration owner,
whose one member is the migration login; row-level security never enabled, no
policies; the jobs role a non-owner with the fixed grants of ADR-045:266-275; caller
roles with no privilege. Finished jobs get River's own cleaner with River's defaults
(completed 24 h, cancelled 24 h, discarded 7 d) as row config of the jobs provider.

### What this addition records as built

In the group-1 slice of this worktree, `sdk/def/sql/v0` declares the keys `sql` and
`platformSql`, the `DB`, `Platform` and `Lease` interfaces, the `Tx` surface with
`AfterCommit` and `OnRollback` and no SQL-string method, and the catalog types and
validation above; `sdk/def/sql/v0/driver` holds the driver-free statement generator
with its parameter binding. The in-memory fake and the conformance suite of `sql`
pass against that slice. The pgx dependency, `sqlDriver`, `migrationSql`, the
migration applier, the providers, the roles and the bootstrap file land with their
group-1 commits and later groups as ADR-064 decision 45 lists; nothing here records
them as built, and the transaction leg remains unratified until group 3.

## Addition of 2026-12-20 (docs-only): typed operation execution surface

Note of 2026-12-24: the first paragraph and the rule on tenant tables stand. The rest is the
state of its day and is superseded. The fake of `sql` runs operations on PostgreSQL and has
no `SetExec`; `platformSql` implements `Executor`, finds the catalog of its caller through
`moduleTable` and runs under the caller's role; and the suite of `sql` passes on the real
providers (ADR-064, decisions 8 and 20 and the notes from 2026-12-21 on).

This addition records the group-1 typed execution slice behind `Tx` without
rewriting the addition of 2026-12-19 or ratifying the transaction leg.
`sdk/def/sql/v0` exports the optional `Executor` interface
(`ExecOperation(ctx context.Context, desc Descriptor, in any) (any, error)`), the
generic `Exec[In, Out any](ctx, tx, op Operation[In, Out], in In) (Out, error)`
and `ExecList[In, Out any](ctx, tx, op Operation[In, Out], in In) ([]Out, error)`,
`Catalog.Lookup(name string) (Descriptor, error)`, and the errors `ErrNoExecutor`
and `ErrTenantRequired`. `Tx` stays closed: `Executor` is an optional interface a
provider's transaction may implement, not a method of `Tx`, which keeps only
`AfterCommit`, `OnRollback` and `Tenant()`. `Exec`/`ExecList` compile the
operation descriptor, enforce the list/non-list kind split, require a non-nil
transaction implementing `Executor` (else `ErrNoExecutor`), check the input type
against `Descriptor.InputType`, call `ExecOperation` and type-assert the result,
reporting catalog mismatches as `ErrCatalog`; `Catalog.Lookup` returns the named
descriptor or `ErrCatalog`.

The fake implements `Executor` through `Fake.SetExec(ExecFunc)`, a mutex-protected
script invoked with the transaction (and its tenant handle) on each
`ExecOperation`; with no script installed it returns `sql.ErrNoExecutor`. The
`sql-postgres` transaction resolves the caller's catalog through its `moduleTable`
scope, verifies the declared catalog digest when present, generates one statement
per operation, binds typed inputs as parameters, scans outputs, and maps missing
rows to `ErrNotFound` (`Get`, `Update`, `Delete`) or `ErrGuardNotHeld`
(`GuardedUpdate`). For rule 4, a write of kind `Insert`, `Upsert`, `Update`,
`GuardedUpdate` or `Delete` on a tenant table with the zero tenant handle is
refused with `ErrTenantRequired`, while a write whose table is in the schema's
declared `platformTables` is allowed without a handle; reads are not refused by
that check. `sql-platform`'s `platformSql` transaction does not implement
`Executor` yet, so typed execution on it returns `ErrNoExecutor`, and
`sql-platform` still lacks `moduleTable` injection, caller-catalog lookup and
caller-role mapping (deferred). No pgx importer place or require line changes:
`sdk/def/sql/v0` stays driver-free and ADR-054's U2 boundary stands unchanged.
Real PostgreSQL execution of this surface and CI/real-DSN runs remain pending and
are not claimed.

## Addition of 2026-12-23 (S3, group 3): the transaction leg, and the measurement still to run

Status: the second of the two dated additions that ADR-064 decision 2 requires, begun.
It records what ADR-064 decision 25 proves on the real providers and how its two numbers
are taken. **It does not ratify the S3 legs**: the measurement has not been run on the
dedicated host. The section that holds its results ratifies them, and the row of `08` §3.1
stays open until then.

### What is proved

`sql-postgres`, `sql-platform`, `durable`, `kv-postgres`, `jobs-queue` and `events-outbox` run
on PostgreSQL 16.15 with the roles and the forced policies of a site. River's `InsertTx` is
unmodified. A participant of `sqlDriver` with a schema of its own stands for `audit`, whose leg
is S5; the replica leg is S4b.

- `TestOneTransactionOnDSN` (`cmd/aiopsctl/smokeboot`): a state change, its job, its event, its
  `kv` entry, the row of that participant and a second state change commit together or not at
  all. At each of the seven boundaries the transaction ends in four ways: the caller
  returns an error, its context ends, its backend is killed, and a statement of a
  participant fails while the caller hides it. A backend is also killed inside `COMMIT`. None
  leaves a row, and the session goes back to the pool with the role, the tenant and the
  search path of its login. The second state change needs the caller's own role and schema
  back from every participant. A payload that names another tenant or scope changes no
  identity, and what was committed is worked for its own tenant.
- `TestArbitrationOnDSN`, in the same package: the arbitration of revocation against commit, for
  the unload of the caller's fiber and the dispose of the pool fiber, in both schedules.
- `TestJobsQueueSchemaOnDSN`: the grants on River's tables decided on 2026-11-18, and the
  refusal of a caller's role.

`make infra-suites` runs them on every push. They replace the probes `s0typedops` and
`s0txprobe`, which are deleted (ADR-064 decision 49); this record keeps their names, and their
results stay under `test/spike/s0/results/`. The raw-SQL gate stays failed.

### How the two numbers are taken

`test/spike/s3/onetx/README.md` has the one command, `TestMeasureS3`, and the form of its
results. It follows sections 4 and 5 of the S0 criteria, and refuses a run that could not be
evidence unless it is asked for a rehearsal. `measure-s3.yml` is such a rehearsal. Four points
that the criteria leave open on the typed surface (decided under the owner's delegation of
2026-12-05):

1. **The jobs role.** Its entry and its restoration are timed inside the call of `jobs-queue`,
   around the insert, by a `sqlDriver` that the harness serves to that row alone. The
   alternative, an empty switch beside the real one, adds two round trips to the transaction
   that is measured.
2. **The cost-control arm** runs the same providers and statements on a database of its own,
   where the caller's role may make all five writes and no participant switches its role. The
   difference between the arms is then eight round trips and not two, since on the real stack
   `kv`, `events` and `audit` switch as `jobs` does. The alternative, the statements written
   again in the harness, would drift from the providers.
3. **An acknowledged id is accounted for** when each of its five rows is there once, under its
   own tenant, and its job has completed, within 30 s of the window. The jobs are worked while
   the load runs. The event has no subscriber: a tenant's events are delivered one after
   the other, at a rate that ADR-064 decision 40 bounds in the restart suite, and 500
   deliveries a second are no claim of this ADR.
4. **The zero counts** are taken in the measured run: partial commits and rows of another
   tenant from the database afterwards, over every id, and reads across scopes, unauthorised
   schema writes and leaked settings by raw statements under the caller's role, ten a second.
   Only the expected refusal counts as one, and `TestProbesSeeAWayOutOnDSN` opens each way
   out and requires the probe to see it.

One consequence to read the numbers with: `emit` holds the counter of its tenant until the
transaction ends (`03` §10, A10), so whatever a caller does after `EmitTx`, its commit
included, is waited for by the next transaction of that tenant that emits. The measured order,
state, job, event, `kv`, audit, has two participants after it.

## Result of the measurement, 2026-12-23 (S3, group 3): pass, on a shared host

Evidence: [`test/spike/s3/results/2026-12-23/`](../../test/spike/s3/results/2026-12-23/summary.json)
(commit `13792ef6`, 3,027 s, begun 2026-12-22T23:52Z). One run with the frozen parameters:
ten repetitions of two arms, 30 s of warm-up and 120 s of window, 500 transactions a second,
`GOMAXPROCS=8`. **The verdict is `pass`: every bound was kept.** The run was not repeated.

| All ten repetitions | Bound | Protected | Cost-control |
|---|---|---|---|
| Entry of the jobs role and its restoration, p50 / p95 / p99 / maximum | p99 at or below 2 ms | 0.08 / 0.15 / **0.21** / 1.81 ms | no switch |
| Complete caller transaction, p50 / p95 / p99 / maximum | p99 at or below 25 ms | 1.64 / 2.38 / **2.89** / 144.68 ms | 1.23 / 1.73 / 1.88 / 79.78 ms |
| p99 of the transaction, lowest and highest repetition | | 2.74 and 6.91 ms | 1.87 and 1.90 ms |
| Committed in time, of those scheduled in the windows | 99.9 per cent | 600,000 of 600,000 | 600,000 of 600,000 |
| Ids whole in the ledger, warm-up and the two first ids of each repetition included | every one | 750,020 | 750,020 |
| Partial commits, rows of another tenant, lost ids, jobs not completed | none | 0 | 0 |

The probes tried a way out of the caller's scope 15,019 times in the protected arm, at least
3,750 times for each of the four, and got the expected refusal each time. The slowest repetition
accounted for its last id 1.01 s after its window, against 30 s. The eight round trips of the
role switches cost 0.41 ms at p50 and 1.00 ms at p99, which is 34 and 53 per cent of the
transaction without them.

### The host

**The host was not dedicated.** A model server of others ran on it during the whole run. The
database was dedicated: PostgreSQL 16.15 with no other client, in the container of the
measurement, with its data on the host's disk (ext4, `fsync`, `synchronous_commit` and
`full_page_writes` on, its other settings the defaults). The container had no network and no
CPU quota, a memory limit of 256 GiB, a low CPU weight against the others, and 24 cores with
their 48 threads on the socket away from the GPUs in use. The other processes were not kept
off those cores.

Every 30 s the load of the whole host was read inside the container, this run included: a
one-minute load average between 0.03 and 1.23 with a median of 0.43, on 224 logical CPUs, of
which 0.3 per cent were busy over the run. No period was throttled, no page was swapped, and the
throughput of the repetitions varied by less than 0.01 per cent, so the noise rule of the
criteria asks for no repeat.

The command ran as the test binary, built from the commit without the race detector and
started with the flags of `record.json`, since the container has no copy of the repository;
`revision` and `modified` there were read from the worktree that it was built from, and a
stand-in for `git` in the container handed them to the command.

ADR-064 decision 25 asks for a dedicated measurement host, and that requirement stands: **a
run on a dedicated host is owed before the release 0.1.0.** Until then this run is the
evidence on which the S3 legs are ratified and later steps build (decided under the owner's
delegation of 2026-12-05). Options: (a) take it, with the host stated and the other run owed;
(b) hold group 3 until a dedicated host is there. Taken: (a). What the criteria freeze is one
local dedicated database, a record of affinity and limits, and the noise rule, and these were
kept; work of others on the host can add to a latency and takes nothing from it, and both
bounds were kept by a factor of more than eight. The owed run adds a directory beside this one;
if it misses a bound, that is a design change by ADR, as decision 25 says.

### What this ratifies

**The S3 legs of this ADR are ratified**, with the run on a dedicated host owed as above: a state change, its job, its event and its `kv` entry
commit together or not at all in one pgx transaction under forced row-level security and
per-plugin roles, with River's `InsertTx` unmodified and the role switch measured, and with the
arbitration of revocation against commit of the section before. The `audit` leg stays open to
S5 and the replica leg to S4b. The raw-SQL gate stays failed.

What the numbers do not say:

- The server was reached over a Unix socket on the same host. Over a network, each of the eight
  round trips of the role switches, two of them for the jobs role, costs a network round trip
  more.
- The rate was spread over two tenants, 250 transactions a second each. One tenant alone at 500
  was not measured, and since `emit` holds the counter of its tenant until the transaction ends,
  the transactions of one tenant queue there. `03` §8 says when to shard that counter.
- The maximum of 144.68 ms is one of 600,000. Its cause was not looked for: the harness keeps no
  trace of a single transaction, and the control arm, which switches no role, has a maximum of
  the same order.

## Addition of 2026-12-23 (S4a, group 1): the `audit` participant

Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05**, with the scope of
S4a, whose decision 1 (ADR-065) is point 1 here. It rests on nothing of S3 and changes no line
that S3 proves. Each point names what was not taken.

1. **`audit` and `audit-chain` are built in S4a, not S5** (decided under the owner's delegation
   of 2026-12-05; ADR-065 decision 1). `tenant-directory` injects `audit` (`03` section 3), and the exit of S4a asks for a
   restored generation in the audit chain. Options: (a) the definition and its provider move to
   S4a; (b) `tenant-directory` and the committer are built without `audit` and get it at S5; (c) a
   test provider stands in. Taken: (a), since (b) and (c) fail the written exit. The rest of the
   policy spine stays in S5. The audit leg of this record is then proved with `audit-chain` at S4a.
   `00` section 7.2 and `08` section 2.1 say so, and the note of 2026-12-23 in ADR-064 on what S4a
   changes there names its lines that say S5.
2. **The definition holds the form of the hashes.** `03` section 8.5 gives
   `hash = sha256(prev_hash || canonical(event))` and leaves `canonical` open. It is a JSON object with
   the fields tenant, seq, at, plugin, row, actor, action, object and digest in this order, where
   the digest is the SHA-256 of the detail of the event. `audit.Link` and `audit.Digest` compute it for
   every provider, and `audit.Verify` for a reader. The alternative, a form per provider, makes an
   export readable by one of them alone.
3. **The chain of the platform** has the id `platform`. An append in a transaction of `platformSql`
   goes there; the transaction says what it is with a method `Platform()` beside `sql.Tx`, which
   those of `sql-postgres` and `sql-platform` have once rule 4 gets its platform form. A `sql`
   transaction with no handle stays refused. The alternative, to take every transaction with no
   tenant for one of the platform, turns a forgotten handle into a row of the platform.
4. **The mark `remote: callback`** of `00` section 4.1 comes with the proto and the callback at S5
   (ADR-041 decision 13). Until then `definition.yaml` says `remote: "no"`, so the gate refuses a
   remote plugin that uses `audit`. The alternative, the mark now, admits a plugin whose calls
   nothing answers.
5. **An append to a transaction that has ended is lost, and promised no error** (decided under the
   owner's delegation of 2026-12-05). The definition says that such a transaction takes no record and
   that a caller does not count on an error. The providers in memory append in `AfterCommit`, which
   `sql` ignores after the end of a transaction (its case O3), and nothing in `sql.Tx` says that the
   transaction has ended: they return nil and the chain stays as it is. So a test on the fake does not
   show a caller that keeps a transaction after `InTx`. The alternative is better and needs a change of
   `sql` first: a method beside `sql.Tx`, as `Platform()` of rule 3 is, that says that the
   transaction has ended, in both providers and the fake; then `AppendTx` returns an error and a case
   of the suite holds every provider to it. It is open for the change of `sql` that brings `Platform()`
   to its two providers; an error is a stricter promise, so no caller breaks when it comes. (Taken on
   2026-12-23: point 2 of the next addition.)

## Addition of 2026-12-23 (S4a, group 2): the `audit` leg, and the end of a transaction

Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05**, with what S4a builds
(ADR-065, T07; ADR-066 decision 18).

1. **The `audit` leg is proved.** `audit-chain` takes the place of the participant that stood for
   `audit`. `TestOneTransactionOnDSN` ends a transaction of a state change, a job, an event, a `kv`
   entry and an audit record at each boundary in each of its four ways, and `TestArbitrationOnDSN`
   races it against a revocation; all of it commits or nothing does. The job that seals the chain is
   a sixth row of the transaction. The two numbers of the measurement were taken with the stand-in, whose insert
   does less than an append: the run on a dedicated host that is owed before 0.1.0 may take the real row.
2. **A transaction says that it has ended.** This closes point 5 of the addition above in the way
   that it calls better. `sql.Ended(tx)` reads a method `Ended() bool` beside `sql.Tx`, which the
   transactions of `sql-postgres`, `sql-platform` and the fake have from `driver.Identity`. It is true
   once the function that the transaction was opened for is over, so also in its callbacks, and before the
   COMMIT: what comes then can no longer join it. `audit.ChainOf`, through which every provider
   goes, returns `ErrInvalid` for such a transaction, so `AppendTx` is refused by `audit-chain`, by the
   fake and by the provider of the test distribution. Case O22 of the suite of `sql` (revision 3) and O16 of that
   of `audit` (revision 2) hold each provider to it. Both definitions keep their minor, which is on no
   released line yet. The in-memory providers of `jobs`, `events` and `kv` still ignore a
   call after the end, as their definitions promise nothing for it. A transaction that has no such method is taken for open.
3. **Lock order.** An append holds the head of its chain until the transaction ends, as `EmitTx`
   holds the counter of its tenant. Two transactions of one tenant that take the two in opposite orders
   may wait for each other, and PostgreSQL then ends one of them. A plugin that does both emits first
   and appends last, which is also the shorter wait for the others.

## Addition of 2026-12-23 (S3, group 8): the last two probes are deleted

`s0probe` and `s0workers` are deleted (ADR-064 decision 49). Commit `66c0131e` holds their
last form, and their results stay under `test/spike/s0/results/`. **The raw-SQL gate stays
failed**: a session that holds SQL text still enters the jobs role, goes back to the login and
changes the tenant, and nothing here turns that result into a pass. What the gate was to
protect rests on the decision of 2026-11-19, that a plugin holds no SQL text.

`test/spike/s0/README.md` has the table from each escape, and from each other case of the two
probes, to the test that holds it now, and a test keeps it whole. Each escape was planted in
`sql-postgres` and in the generator of its statements before the probes went, one at a time: a
value that runs as `SET LOCAL` of the tenant, as `RESET ROLE` or as `set_config`, and a
transaction with a method that takes SQL. The suite of `sql` found every one, the first three
in `sql.O10` and the last in `sql.G2`. Two gaps were closed first: the suite gives each
operation a value with `SET LOCAL` of the tenant too, and
`TestJobsQueueRetentionKeepsTheRestOnDSN` holds what the cleaner of River leaves, a recent
job and one that is not finished.

## Addition of 2026-12-24 (S5): the `audit` leg with its writers

Status: **accepted 2026-12-24 under the owner's delegation of 2026-12-05**, at the exit of S5. It ratifies the `audit` leg, which the addition of 2026-12-23 (S4a,
group 2) proved with the real row.

1. **Four plugins write a state change, its event and its record in one transaction**: `approval`, `change-hub`, `notifications` and `credential-lease`, the last with no event. `remediation` keeps no
   state and appends alone, before each call of an executor. The suite of `approval` and a case of `change-hub` make the append fail, and the event, and find nothing of the transaction.
2. **The lock order is held by each of them**: the events first and the records last, as point 3 of that addition has it. `change-hub` had it the other way round, and a move and a vote at the same time waited for each other in a ring until PostgreSQL ended
   one of them. `TestDispatchesAtOnceOnDSN` found it, and `change-hub` and `notifications` each have a case that holds the order since (ADR-066, the addition on the routes of `change-hub`).
3. **The run on a dedicated host is still owed** before 0.1.0, with the real row in the place of the stand-in.
