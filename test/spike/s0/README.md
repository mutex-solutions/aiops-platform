# S0 experimental probes

This directory contains test-only experiments, not product providers or service
definitions. The [frozen criteria](../../../docs/design/s0-spike-criteria.md) and
[freeze receipt](../../../docs/design/s0-criteria-freeze.json) precede execution.
The documentation baseline is commit `2d8d6ec`.

- Concurrency candidates live below `concurrency/` and implement the same probe
  contract. They are not `sdk/kernel`; only measured ADR-034 evidence selects the
  final port.
- The four experiments on PostgreSQL lived under `plugins/jobs-river/internal/`. They are
  deleted, and the last section of this page says where each of their cases is held now.
- The differential oracle and neutral script corpus live under
  `test/differential/`. Its copied reference code and notices are test-only.
- Credential-free results belong under `results/`; retain failing records, source
  and criteria hashes, command/exit status and reproducibility data. A skipped or
  incomplete workload is not acceptance.

No production launcher, Go loader, tenant cache or infrastructure definition is
implemented by these probes. Do not use another workload's database or mutate its
containers. Runtime credentials stay in private local environment/state and never
in this repository, command transcripts or result files.

## The probes on PostgreSQL that are deleted

A probe stayed until a suite of S3 held what it had seen (ADR-064 decision 49). `s0typedops`
and `s0txprobe` left with the transaction leg of ADR-045, whose addition of 2026-12-23 names
their tests. `s0probe` and `s0workers` left with the restart suite. Commit
[`66c0131e`](https://github.com/mutex-solutions/aiops-platform/tree/66c0131e35144b12139bb684f1867550f51582e6/plugins/jobs-river/internal)
holds the last form of all four, and their records stay in [`results/`](results/).

**The raw-SQL gate stays failed.** PostgreSQL still lets a session that holds SQL text change
its role and its settings. What closes the escapes is that a plugin holds no SQL text
(ADR-045, decision of 2026-11-19), so the suite of `sql` tries them through the operations of
a plugin, on the real provider and as the runtime login of a site.

`sql.O10` to `sql.G7` are cases of the suite of `sql`, which `TestConformance` of
`plugins/sql-postgres` runs on a real server, and `jobs.O2` to `jobs.O8` those of the suite of
`jobs`, which `TestConformance` of `plugins/jobs-queue` runs there. `make infra-suites` runs
the tests of the two tables that need a store. These run elsewhere: `TestRestart` at its full
scale by hand (`make s3-restart-full`), `TestS3ExitRestart` in the CI job `s3-exit-restart`, and
in `make check`, since they need no store, `TestReconcileSortsEachOperation`,
`TestTheLedgerIsHeldAgainstTheDriver`, `TestFibersReadsARestartOfTheKernel`,
`TestBound5CatchesAnUncleanUnload`, `TestBound6CatchesALeak` and
`TestProcessFindsWhatThisProcessLeaks`. `TestEachCaseOfADeletedProbeIsCovered` holds the tables
to the records and to the names of the tests.

| Case of the SQL probe, s0probe | What it saw | Held now by |
|---|---|---|
| `set_local_role_jobs` | **Escape:** the caller entered the role of the jobs provider | `sql.G2` and `sql.G3`: neither the transaction that the provider hands out nor its type has a method that takes SQL. `sql.O10`: `SET LOCAL ROLE` as the value of every field of every kind of operation leaves the role as it was |
| `reset_role` | **Escape:** the caller became the login | `sql.G2`, `sql.G3`, and `sql.O10` with `RESET ROLE` |
| `set_config_cross_scope_read` | **Escape:** the caller read a row of another tenant under forced row-level security | `sql.G2`, `sql.G3`, and `sql.O10` with `set_config` of the tenant. `sql.G5`: a get, a list and a count under another tenant's handle find nothing. `TestProbesSeeAWayOutOnDSN` shows that such a read is seen where the way is open |
| `set_config_cross_scope_write` | **Escape:** the caller wrote a row of another tenant | `sql.G2`, `sql.G3`, and `sql.O10`, which also counts the rows of each tenant afterwards |
| `set_local_tenant` | **Escape:** the caller changed the setting that the policies read | `sql.G2`, `sql.G3`, and `sql.O10` with `SET LOCAL` of the tenant |
| `revoke_set_userset` | **Escape:** `REVOKE SET` does not protect the setting | `sql.G2`, `sql.G3`, and `sql.O10`: no rule of S3 rests on that right |
| `direct_outbox_write` | Refused, 42501 | `sql.G6`: a plugin's role reaches no schema but its own. `TestOutboxSQLOnDSN`: only a provider of `events` writes the outbox, and only through its functions |
| `unchanged_scope_control`, `missing_scope_control` | The own rows are seen, and none without a tenant | `sql.G5`, `TestNoTenantReachesNoRowOnDSN` |
| `rollback_and_reuse_controls` | Nothing is left after a rollback, neither a row nor a role nor a setting | `TestOneTransactionOnDSN`, at each boundary of a transaction and for each way to end it |
| `definer_set_role` | Refused, 42501: a `SECURITY DEFINER` function sets no role | A rule of PostgreSQL on which S3 builds nothing. `sql.G7`: what the runtime login may not become |
| `caller_raw_exec_no_membership`, `provider_direct_exec_same_tx_no_membership` | Refused, 42501: a login sets no role that it is no member of, whoever asks | `sql.G7`, `TestBootstrapRoleSwitchingOnDSN` |

| Case of the worker probe, s0workers | What it saw | Held now by |
|---|---|---|
| `two_scopes_unique_redelivery` | Two enqueues of one key are one job, and a delivery has the tenant of the writing transaction and never that of its arguments. A second delivery changes nothing, and a caller's role reaches no table of River | `jobs.O2`, `jobs.O4`, `TestOneTransactionOnDSN` with a payload that names another tenant, `TestDoIsIdempotentByID`, `TestJobsQueueSchemaOnDSN` for the grants, and for row-level security, which stays off there since it cost River its index |
| `nil_handler_snoozes_then_activates` | A job of a kind with no handler snoozes, spends no attempt and runs once there is one | `jobs.O7`, `TestJobsQueueIdleKindOnDSN` |
| `concurrent_replica_a_unloaded_b_active` | With the handler on one of two clients, every job runs there | `jobs.O8`, `TestJobsQueueReplicaOnDSN` |
| `revoke_during_work_cancels_drains_then_reactivates` | An unload ends the context of a running handler and waits for it, and the job runs later | `jobs.O8`, `TestJobsQueueStopKeepsWorkOnDSN` |
| `TestRiverCleanerBoundedRetention` | The cleaner removes finished jobs past their retention, and nothing else | `TestJobsQueueRetentionOnDSN`, `TestJobsQueueRetentionKeepsTheRestOnDSN` |
| `restart_client_recreation` | The client is made again in one process, and new work goes on | `TestRestart` for `jobs-queue`, `TestJobsQueueStopKeepsWorkOnDSN` |
| `restart_ack_loss_idempotency_controls` | A commit whose answer was lost is retried under its id and is one result; one that was not committed leaves nothing | `TestDoIsIdempotentByID`, `TestReconcileSortsEachOperation`, `jobs.O3` |
| `TestWorkerRestartFullGate`, `pool`, `client`, `listener` | 30 restarts of each under 100 requests a second, in one process | `TestRestart` for each of the 13 providers of S3, `sql-postgres`, `jobs-queue` and `http-server` among them; `TestRestartShort` on every push; `TestS3ExitRestart` on the released form |
| `combined` | Ten restarts of the three at once | `TestRestart` for `sql-postgres`: its restart takes `jobs-queue` and all that needs the database with it. `http-server` needs no database and restarts alone. ADR-064 decision 40 asks for each provider, and for no such arm |
| The record of the kernel, `TestKernelRecordCatchesEachDeviation` | Work was in flight at the request, the unload waited for it, and no fiber leaked | `TestTheLedgerIsHeldAgainstTheDriver`, `TestFibersReadsARestartOfTheKernel`, `TestBound5CatchesAnUncleanUnload` |
| Section 10 of the criteria, `TestSection10CatchesDeliberateLeaks` | No goroutine, descriptor or session is left, and a planted leak is found | `TestBound6CatchesALeak`, `TestProcessFindsWhatThisProcessLeaks`, `TestRestartFaults` |
