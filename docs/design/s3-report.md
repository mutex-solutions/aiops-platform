# S3 exit report

- Date: 2026-12-24.
- For: the project owner.
- Status: **S3 is built, and what its exit asks for has been seen to pass, with the exceptions that this report names.** It closes on the exit commit below, once the strict round on it has no open finding and its hosted run passes (ADR-064 decision 45). The approval is given under the owner's delegation of 2026-12-05 (decision 47).
- Exit commit: **[LEAD: the exit commit and its public commit]**. The report was first checked against public commit `a3cb89bd`, whose tree is that of the local commit `8f2ef3a8`. Production code changed after it in two places: the repair of the ninth wave (`df611c57` and `dc9ce1f3`) and the batches of `events-outbox` (`c0f2e602`). Section 6 lists what they changed, and sections 2 and 5 which runs were made again. The line caps, tests, probes and records changed too.
- Hosted run on `a3cb89bd`: [51390045780](https://github.com/mutex-solutions/aiops-platform/actions/runs/51390045780), 31 of 32 jobs. The job of the exit stopped in X1 at one timing case, which section 5.1 explains, so `TestS3Exit` did not run there. Hosted run on the exit commit: **[LEAD: number and result]**.
- Sources: [`ADR-064`](../adr/ADR-064-s3-scope.md), decisions 1 to 55 with its dated notes; the S3 parts of the ADRs that section 4.1 lists; the code and the tests; the committed results under [`test/spike/s3/results/`](../../test/spike/s3/results/restart/README.md); the logs of the hosted runs of section 5.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is owed, missing or different; **superseded**.
- Commit ids of eight digits are those of the working line unless the text says "public commit". The public branch holds the same trees in fewer commits.

**Owed, and by when.** Before the release 0.1.0, on a dedicated host: the measurement of ADR-045 (decision 25), the 13 restart runs of 30 cycles with the database on a disk (decision 40), and the call-path gate on the entry read (decision 3). None of the three has been run there. What stands in for each is in section 5.

## 1. Verdict

S3 has the eleven infrastructure definitions of the roadmap with their fakes, suites and first-party providers, the transaction contract on PostgreSQL, a role for each plugin, migrations by the `durable` leader, `plugin purge`, the remote callbacks, and an exit that runs on one process in three environments.

### 1.1 The exit steps

The evidence is of two hosted runs on one implementation, repaired in between in the harness alone: [run 51338962207](https://github.com/mutex-solutions/aiops-platform/actions/runs/51338962207) on public commit `c5daba85`, and [run 51355345389](https://github.com/mutex-solutions/aiops-platform/actions/runs/51355345389) on public commit `794041fa`. The third, [run 51390045780](https://github.com/mutex-solutions/aiops-platform/actions/runs/51390045780) on `a3cb89bd`, is the first of X5 with its database in memory. No single run has had every job green so far, and the run on the exit commit has to be the first.

| Step | What it holds | Status | Evidence |
|---|---|---|---|
| X1 | `make infra-suites`: the suite of every S3 definition on its fake, on each first-party provider and on each provider of an S3 key in the test release, `sqlfake` on both engines, and no skip | **met** | `TestX1RunsEverySuite` holds the target to that list. All four parts passed in the first two runs, as jobs of their own and again inside the job of the exit. In the third they passed as jobs of their own, and the whole target failed in the job of the exit at `TestEventsOutboxKeepsUpOnASlowDiskOnDSN` alone (section 5.1) |
| X2 | A third-party `blob` provider in a distribution built with no change of the core; the swap refused while objects are held, admitted once they are gone | **met** | `TestS3Exit/X2` passed in both runs. `TestThirdPartyBlobProvider` runs the module on the checkout |
| X3 | `events-outbox` replaced by the second allowed provider under load, through the profile layer | **met** | `TestS3Exit/X3` passed in both runs. The second check, at apply, cannot be seen from outside: `TestEventsSwapOnDSN` holds it |
| X4 | `events-outbox` replaced by a third-party provider through a self-built distribution | **met** | `TestS3Exit/X4` passed in both runs; `TestEventsPullSuiteOnDSN` |
| X5 | Each of the 13 providers restarts in place for ten cycles of a minute under load, within bounds 0 to 6 | **met with a recorded exception** | `TestS3ExitRestart`: 13 of 13 in run 51338962207; 9 of 13 in run 51355345389, where `events-outbox`, `kv-postgres`, `tenant-handle` and `kek-local-file` failed bounds 3 and 4 because the disk of the runner was slow. `tenant-handle` and `kek-local-file` also failed bound 0 in one cycle each, from the same disk, and `kek-local-file` bound 6, which was the harness and not a leak (note of 2026-12-23 in ADR-064 on where X5 keeps its database). From `a3cb89bd` on the site of X5 has its database in memory in CI, with `fsync` on, and 13 of 13 passed in run 51390045780. CI therefore says nothing of a disk (section 3.3) |
| X6 | The residue case on the site: a plugin, a pack and a remote plugin, purged by `aiopsctl` | **met** | `TestS3Exit/X6` failed in run 51338962207, since the harness got a 404 from the object store when it read the bucket, and passed in run 51355345389 after the repair of that read; `TestObjectsOfABusyBucketOnS3` |
| X7 | The purge of one plugin changes nothing of any other scope | **met** | `TestS3Exit/X7` passed in both runs |

`TestS3Exit` passed whole in run 51355345389, its only whole run so far, in 1,352 s, with no skip and no race report: both third-party modules, `networks`, `holds`, X2, X3, X4, X7 and X6. X7 runs before X6, since a ledger that is installed again would meet the events that X6 made it refuse (note of 2026-12-23 on the steps).

### 1.2 Every decision of ADR-064, 1 to 55

| Decision | Status | Evidence |
|---:|---|---|
| 1 | **met with a recorded exception** | S3 code began on 2026-12-19 on `s3/integration`, cut from `main` at `66c0131e` after the S2b exit at `95fde453`; the head of ADR-064 restates the citations. The exception: no group was merged into `main` on its own. The line merges whole after this report (closing note of ADR-064) |
| 2 | **met** | [`ADR-042`](../adr/ADR-042-plugin-purge.md) was accepted on 2026-12-22, before the code of `plugin purge`. ADR-045 has its two additions, and the second edits its row of `08` with the audit leg open to S5 and the replica leg to S4b. Section 4.1 lists the additions to the other ADRs |
| 3 | **met with a recorded exception** | `EntryOf` is the one kernel addition: 13 lines, 8,188 of 8,200 (section 2). The four keys of `launch` are held by `launch.O16` to `launch.O20`, a proxy row by `TestModuleTableAnswersAProxyRow`. The exceptions: the call-path gate is owed; `launch` rose twice, to 0.7 and 0.8, and `pluginApi` twice, to 0.5 and 0.6; `sql-platform` and `http-server` join the consumers of `moduleTable`, and `durable` those of `availabilityRecheck`, as dated notes say |
| 4 | **met** | Every provider sits behind a definition and has a solo test on the fakes of its needs (`TestCycle` in each package). No row needs a commercial add-on; `events-nats` and `kek-kms` are not built |
| 5 | **met with a recorded exception** | The lines of `00`, `03`, `07` and `08` that the decision lists are edited. For groups 1 to 4 they were edited together at the end of group 4 and not in the commit that built each part, so the record contradicted merged code for that time (note of 2026-12-23 on the closing text) |
| 6 | **met** | The definitions of S3 are at 0.1 with fake, suite and `definition.yaml`; `TestX1RunsEverySuite` and `make check`'s definition lint hold the shape, and `kv`, `jobs`, `events`, `kek` and `blob` carry `durable: true` |
| 7 | **met** | `sdk/def/tenants/v0` with `tenant-handle`; `tenants.O1` to `tenants.G6`; `TestProviderBindingRefusesTheToyPlugin`; the generated two-tenant case keeps its skip and names what it waits for (`TestTheTenantsCaseNamesWhatItWaitsFor`) |
| 8 | **met** | `sql`, `platformSql`, `sqlDriver` and `migrationSql` on `sql-postgres` and `sql-platform`; every negative is a case, `sql.G1` to `sql.G13` and `sql.O10` to `sql.O20`, on the real pair and on the fake. Rule 4 holds by refusal: `jobs.O4`, `jobs.O9`, `events.O2` |
| 9 | **met** | `durable` leads by a lock on PostgreSQL, applies its own schema first and purges through the reconcilers; `durable.O1` to `durable.O8` on the fake and on the row, `TestDurableSuiteOnDSN`, `TestStandbyTakesOverOnDSN` |
| 10 | **met** | `kv-postgres`; `kv.O1` to `kv.O14`, `TestKVPostgresSuiteOnDSN` |
| 11 | **met** | `aiops/jobs-queue` on River v0.51.2, unmodified, under the role id; `jobs.O1` to `jobs.O14`, `TestJobsQueueSuiteOnDSN`, the bucket in `TestJobsQueueBucketOnDSN` and the replica case in `TestJobsQueueReplicaOnDSN` |
| 12 | **met** | The outbox is a namespace of the definition, made by the leader in three steps (`TestOutboxNamespaceOnDSN`); `events-outbox` and the test-only `events-poll` pass `events.O1` to `events.O15`. The ceiling of one subscription on a slow disk is in section 3.3 |
| 13 | **met** | `secrets` seals with AES-256-GCM and the additional data of the decision; `secrets.O1` to `secrets.O9`, `TestSecretsSuiteOnDSN`, `TestASealedValueOpensInItsRowAlone` |
| 14 | **met** | `kek-local-file`; `kek.O1` to `kek.O6`, `TestAMissingKeyFileNamesTheFile`, `TestShortKeyIsRefusedWithoutItsValue` |
| 15 | **met** | `limiter` on the guarded update, with a test consumer; `limiter.O1` to `limiter.O9`, and `TestLimiterOnDSN` kills a process that holds leases |
| 16 | **met** | `blob-s3` on a standard-library client, chosen by the measurement that the addition of 2026-12-22 to ADR-054 records; `blob.O1` to `blob.O10` on SeaweedFS |
| 17 | **met** | `http-server` answers 401 before any handler and 503 for a declared route whose owner is away; `http.O1` to `http.O6`, and `TestHTTPFailsClosed` on the built binary. `authz` and `identities` are S4a and S5 |
| 18 | **met** | `metrics`, `tracer` and `telemetry` with no upstream and no exporter; `metrics.O1` to `metrics.O7`, `tracer.O1` to `tracer.O6`; the providers record their own series (`TestProvidersRecordTheirSeriesOnDSN`). That an in-process plugin declares the keys as a want and never as a need is a rule of the definition that no check enforces |
| 19 | **met** | No `dialer` exists at S3; it stays with S5 |
| 20 | **met** | The declared kinds compile to one statement each (`TestCatalogCompilesAllKinds`, `TestGenerateStatements`), the guarded update holds its bound (`sql.O11`), and an input that maps `tenant_id` is refused (`TestCatalogRefusesInvalidOperations`) |
| 21 | **met** | One version for schema and catalog, with the digest in the manifest and in the registry; an older binary runs on a newer schema (`TestOldBinaryRunsOnNewerSchemaOnDSN`) and its operations are checked against it (`TestCatalogOfTheBinaryIsCheckedOnDSN`) |
| 22 | **met** | In the module `sdk` pgx is imported by the `driver` package, the fake and the suite of `sql` alone; `TestImportsOfS3` holds `sdk/remote` and `sdk/remotehost` free of it, and `kernelcheck modfile` the require lists |
| 23 | **met** | One bootstrap file with six principals, four of them logins (`TestBootstrapFileOnDSN`, `TestBootstrapOnDSN`), the memberships in `TestBootstrapRoleSwitchingOnDSN`, two sites on one server in `TestBootstrapTwoDBConnectIsolationOnDSN`, and the names in `TestDerivedRolesDoNotCollide` |
| 24 | **met** | River's tables have no row-level security and the fixed grants (`TestJobsQueueSchemaOnDSN`); its cleaner runs with its defaults and removes nothing else (`TestJobsQueueRetentionOnDSN`, `TestJobsQueueRetentionKeepsTheRestOnDSN`) |
| 25 | **met with a recorded exception** | `TestOneTransactionOnDSN` and `TestArbitrationOnDSN` hold the leg and the arbitration in both schedules. The measurement passed on 2026-12-23 with the frozen parameters, on a host that others share. **The run on a dedicated host is owed before 0.1.0** (section 5.2) |
| 26 | **met** | `Spec.Durable`, the derivation of names and the clauses of checks 1, 7 and 9: section 4.2, "Migrations and checks 1, 7 and 9". The scope of the rows of an artifact is the artifact's (`TestTwoPacksReadOnlyTheirOwnOnDSN`) |
| 27 | **met with a recorded exception** | Marked files, one transaction for each version, the row-level security that the applier writes and checks, and River's own migrator. The exception is of form: the first-party plugins hold their migrations as text in Go and not as embedded files, because plugin vet takes a package-level variable for an exemption that needs a marker and a reason. An author who embeds files uses that marker. A migrator runs once for each version, not once for all (note of 2026-12-22) |
| 28 | **met** | `durable` creates before the verdict and drops after the commit: `TestEnableEventsPollLiveOnDSN`, `TestDurableReloadOnDSN`, `TestRemoveDetachesDisableKeepsOnDSN`, `durable.O6`, `durable.O7` |
| 29 | **met** | A method with its own meaning on each of the five definitions: `kv.O7`, `jobs.O13`, `events.O9`, `blob.O5`, `kek.O6` |
| 30 | **met** | Render asks the running process (`TestRenderAsksTheRunningProcess`), admit and the point before the batch refuse, and the disposer answers last (`TestDurableSwapInARunningProcess`, `TestEventsSwapOnDSN`, `TestKVSwapOnDSN`) |
| 31 | **met** | The refusal names `--accept-loss` and says that it is not there until S5 (`TestDurableSwapRefusedAtAdmit`, `TestKVSwapOnDSN`); no command parses the flag |
| 32 | **met** | `aiopsctl plugin purge` over `reload-socket` (`TestPurgeOverTheSocket`, `TestPurgePrintsWhatWasDropped`), refused while the plugin is composed (`TestPurgeRefusedWhileComposed`) |
| 33 | **met with a recorded exception** | `TestResidueOnDSN`, `TestResidueRemoteOnDSN`, `TestPurgeIsolationOnDSN`, and X6 and X7 on the site. The exceptions: the load row is left out of the isolation case and not paused, a digest leaves out `client_beat` too, and the state `pending` of a job is never there, since nothing leads to it |
| 34 | **met** | `aiops-base` in `dev`; the test-only profile `self-host-full-shape` (`TestSelfHostFullShapeBoots`, `TestProvidersAreTheRowsOfAiopsBase`) |
| 35 | **met** | Thirteen required keys, under the server rule alone (`TestRequiredKeysApplyOnlyUnderTheServerRule`); the shipped `dev` passes the audit with its closure (`TestDevPassesTheRequiredSetUnderTheServerRule`) |
| 36 | **met** | The stores start by digest on a network with no route out (`TestStartStoreDocker`, `TestStartStoreObjectStore`), the kernel on the store network (`TestKernelStartUsesStoreNetwork`, `TestBootStoreNetworkSelectionAndRefusal`), and the exits of S2a, S2b and S3 ran so in CI |
| 37 | **met with a recorded exception** | The engines in their order (`TestSourceOrder`), the embedded one with no decompressor of ours (`TestConformanceOnEmbedded`), and the network of a run (`TestImagePathStoresNetworkAndRefusal`). The exception: the embedded engine runs on Linux on amd64 with glibc alone; any other machine needs a DSN or a container runtime |
| 38 | **met** | Every cell on the built binary: section 4.2, "`secret:` references". The launcher writes the row into the reference, in place of a view of `configRefsReady` (note of 2026-12-22) |
| 39 | **met with a recorded exception** | The five callbacks in Go and Python (`TestRemoteCallbacksOnDSN`, `TestPythonCallbackClients`), and a release build that lacks the fake of one fails (`TestReleaseWithACallbackAndNoFakeFails`). The exceptions: OTLP is pinned at v1.10.0 and not v1.11.0, which would have moved a pin; the bounds are the intercept of `metrics` and not the config of the row; metrics and spans that wait at the unload are lost and counted, since the kernel takes no callback after `Deactivate`; and lines below INFO cross from Python and stay in the process in Go |
| 40 | **met with a recorded exception** | All 13 providers passed 30 cycles, 180,000 of 180,000 operations each, on a shared host with everything in memory. The five runs of providers whose code changed later passed too (section 5.3). **The runs on a dedicated host with the data on a disk are owed before 0.1.0** (section 5.3). ADR-064 says how each bound is read and what no operation reaches |
| 41 | **met** | Nothing of the table is built; section 7 hands it on |
| 42 | **met with a recorded exception** | Section 1.1. The exceptions: X5 has its database in memory in CI; a third-party row needs its signed artifact, so the author checks and packs against the build of the site and the job pushes; the server and `aiopsctl` of the exit are the release's own binaries and not race-built, the test binary, the suites and the author's tests are |
| 43 | **met** | Section 4.2 has the test of each case. Two cases had none until this report: `TestNoSwapTakesTheLocalKeyAway` and `TestThePrivilegedKeysHaveOneConsumer` |
| 44 | **met with a recorded exception** | Marked failing tests precede the code across the line, and none is left marked. The exceptions: the case of `metrics` on a fiber whose `Apply` failed came in one commit with its fix; the load driver came with its tests, and the change of `restart-policy` that names the error of a give-up with its own; and `TestOneTransactionOnDSN` never failed, since the providers had the behaviour, and was shown to catch two planted defects; nor did the last part of `jobs.O14`, which fails for each of the two fakes once its check is taken out |
| 45 | **met with a recorded exception** | The groups were built in the order that their needs allow, in waves of several at once, and reviewed wave by wave and not group by group; section 6. Every finding is repaired or stated here |
| 46 | **met** | `TestPluginCheckOnEveryPlugin` and `TestBootOfEachPluginsRow` run on every plugin and example; `kernelcheck` holds the vocabularies of the kernel, `boot` and `loader` |
| 47 | **met** | This report. The owner confirmed on 2026-12-22 the right to publish S3 to S8b in this repository; no index, image or package was published |
| 48 | **met** | Each line that could not be built as written has a dated note with the options; section 4.3 lists them |
| 49 | **met** | The four probes are gone with their exemptions, CI steps and register lines; `TestEachCaseOfADeletedProbeIsCovered` holds the table of their cases in `test/spike/s0/README.md`. The raw-SQL gate stays failed in ADR-045 |
| 50 | **met** | pgx v5.11.0, River v0.51.2 and PostgreSQL 16.15 by digest, unchanged |
| 51 | **met** | Section 4.1 has the part of each ADR and what S3 added to it |
| 52 | **met** | River, SeaweedFS, the PostgreSQL archive and the OTLP modules of Go and Python have their register entries and rows in the licence record. What was not read, the packages in the Alpine layers of the SeaweedFS image, keeps it a tool that nothing of ours ships |
| 53 | **met** | Section 4.4 lists the points for the owner at the release |
| 54 | **met** | The caps are settled (section 3.2); `TestS3CapsAreSettled` holds the record, the Makefile, `ci.yml` and the list together |
| 55 | **met with a recorded exception** | `infra-suites` in four parts, `s3-exit`, `s3-exit-restart`, the stores by `test-stores` or a harness, never as a service. The exceptions: no decompressor joins a require list, as none is linked; `infra-suites` runs as four jobs; and `measure-s3.yml` and `restart-full.yml` are manual, and neither was started for this report |

## 2. The kernel: decision 3

One exported read, `EntryOf`, with its opaque type `Entry`:

```
$ git diff --stat 95fde453..8f2ef3a8 -- sdk/kernel
 sdk/kernel/entry_read_test.go | 161 +++++++++++++++++++++++++++++++++++++
 sdk/kernel/key.go             |  13 ++++
```

`kernelcheck lines sdk/kernel 8200` counts 8,188 lines. The cap did not move. Ten rows read the entry, each in the view that `ProvideFor` made for its consumer; `TestOwnerIsTheRowOfTheView` holds `http-server` to it.

The three checks that decision 3 asks for:

| Check | Result |
|---|---|
| The differential corpus | Runs on every push, in the job of the reference oracle; it passed in the three runs of section 1.1 |
| The property workload at full scale | Passed on 2026-12-24 on `8f2ef3a8`: 1,000 seeds of 1,000 operations on each of the three backends, race-built, in 4,590 s, with the criteria of the runs before it ([record](../../test/spike/s0/results/property-full-s3-entry-read/invocation.json)). No later commit changes `sdk/kernel` or the workload |
| The call-path gate | **Owed on the measurement host, before 0.1.0.** It has not run with the entry read. The gate last passed on the merge of S2a, `d124a40`; since then the production code of `sdk/kernel` has gained these 13 lines and nothing else, and no call that the gate times goes through them |

**The lease cost.** The runs of decision 40 timed 47,190 leases. In the median cycle the p99 was 1.5 µs. In 49 of the 390 cycles it was above 2 µs, the bound of the call-path gate, which measures another thing: millions of leases in a loop, where these are single cold calls. The review in [`ADR-034`](../adr/ADR-034-kernel-concurrency.md) keeps the choice of the shard.

## 3. What was built

### 3.1 The parts

- **The transaction base.** `sql` with its catalog of declared operations, the driver package, `sql-postgres` and `sql-platform`, four logins and a role for each plugin, the bootstrap file, `durable` with its registry, migrations and purges, and the tenant handle with `tenant-handle`.
- **The infrastructure rows.** `kv-postgres`, `jobs-queue`, `events-outbox`, `secrets`, `kek-local-file`, `limiter`, `blob-s3`, `http-server` and `telemetry`. With the four above they are the 13 providers of decision 40. The release has 29 modules.
- **The launcher.** `moduleTable`, `moduleSchemas`, `drained` and `availabilityRecheck`; the check of a durable swap; `secret:` references; the required set of a server; the origin of an artifact's rows.
- **Remote plugins.** The callbacks of `kv`, `blob`, `secrets`, `metrics` and `tracer`, logs, the bounds, and the seeds and the list of calls of `plugin check`.
- **Operations.** `aiopsctl plugin purge`, the `drained` request of the socket, stores for `plugin check`, `smoke` and `dist build`, and the embedded PostgreSQL of the tests.
- **The exit.** `test/infra`, with the two third-party modules, the restart command, and the probes of residue and leaks.

The definitions that existed before rose as follows: `launch` 0.8 with suite 7, `composition` 0.2 with suite 3, `loader` 0.4 with suite 4, `reload` 0.3 with suite 2, `configrefs` 0.2 with suite 2, `operations` 0.7 with suite 25, and `pluginApi` 0.6.

### 3.2 The caps

ADR-064 decision 54 has the table: 89 caps, each the measured count plus ten per cent, rounded up to the next hundred. `sdk/kernel` keeps 8,200 and `loader` 1,300. For 16 packages the rule gives more than the provisional cap did, among them `boot`, which measures 12,306 lines and goes from 12,900 to 13,600. For 54 it gives less: `sql-postgres` goes from 2,500 to 1,200.

### 3.3 Limits that stay

Each is stated in ADR-064 or in the code.

- **One subscription and a slow disk.** A subscription waits for the commit of its handler for every event. From about 7 ms for a flush on, or 6 ms beside the whole load of decision 40, it falls behind 100 events a second, and what waits grows. Batches of acknowledgements moved this from about 2 ms, and a batch grows with the time of a commit, so a slower disk does not take their gain away. A subscriber that expects more on such a disk takes several topics.
- **A killed process** hands its jobs over after about a minute and a half, and up to ten events of a subscription are delivered a second time.
- **A plugin that subscribes on the edge or the api role alone** gets no event, since the deliver jobs run on the worker role. Nothing refuses it: a row may run on several roles, and only the operator knows which processes there are.
- **`TestExitStepsOnTheHost`**, the exit without containers, is in no CI job. The exit itself proves the same with less left out.
- **`go mod tidy` in `sdk/remotehost`** fails, because it follows the tests of `sdk/def/metrics` to `sdk/testkit`, which the closed list of that module leaves out on purpose. No step runs it, and `kernelcheck modfile` holds the list.
- **What the restart cases cannot see**: a leak that hides below a peak of the baseline for some cycles, spans that a restarted `telemetry` drops, and an idle connection that a pool lost and made again.
- **An operation that starts more than 50 ms late** fails bound 3 in X5, which is the machine's doing and not the provider's. The strict reading is kept.
- **The object store of X5** stays on the disk of the runner. In the failed runs some uploads ended at the operation timeout; that the database caused it is likely and was not proven.

## 4. Decisions and additions

### 4.1 The S3 parts of the other ADRs

| ADR | What S3 added |
|---|---|
| [`ADR-034`](../adr/ADR-034-kernel-concurrency.md) | The entry read; the lease cost under the load of S3; the runs of section 2 |
| [`ADR-041`](../adr/ADR-041-remote-protocol.md) | The five callbacks, the `Logs` frame, the bounds and their defaults, the seeds and `calls()` |
| [`ADR-042`](../adr/ADR-042-plugin-purge.md) | Its own text: who may purge, what is dropped, the tier L2 from S5, `external` namespaces |
| [`ADR-044`](../adr/ADR-044-builder.md) | The DSN and the object store of a build, the network of a run, the shipped bootstrap file, the init scan of a server |
| [`ADR-045`](../adr/ADR-045-cross-plugin-transaction.md) | The catalog, the roles and the bootstrap; the measurement and the ratification of the S3 legs; the end of the probes |
| [`ADR-047`](../adr/ADR-047-connectors-artifacts.md) | The two networks of the kernel container; the scope and the purge key of an artifact's rows |
| [`ADR-048`](../adr/ADR-048-manifest.md) | The `durable` entry, the derivation of names, the clauses of checks 1, 7 and 9, the instantiable rule |
| [`ADR-054`](../adr/ADR-054-upstream-register.md) | The new importers and entries, the allow-list, the measurement of the S3 client |
| [`ADR-059`](../adr/ADR-059-s1-scope.md) | References to secrets, the probe of the orchestrator, the limits against the restarts |
| [`ADR-060`](../adr/ADR-060-s2a-scope.md) | The layout of `driver/` and `internal/`, the `durable` field, the stores of the clean machine |
| [`ADR-061`](../adr/ADR-061-commands.md) | The required set, `plugin purge`, the stores of `smoke`, the seed of `plugin check` |
| [`ADR-062`](../adr/ADR-062-enable-transport.md) | The requests `drained` and `purge`, the listener of `http-server` |
| [`ADR-063`](../adr/ADR-063-s2b-scope.md) | The tenant handle at S3, the kernel on the store network, the require lists, the proxy's `tenantMint` |

### 4.2 The cases of decision 43

Each row has the cases of one bullet of the decision and the tests that hold them. `TestReportNamesRealTests` and `TestReportCoversEveryDecision` hold this table to the repository and to the decision.

| Bullet | Case | Tests |
|---|---|---|
| `sql` | Every negative of decision 8 | `sql.G4` to `sql.G13`, `sql.O9`, `sql.O10`, `sql.O12` |
| `sql` | A catalog that names a table or column that the schema lacks | `TestCheckCatalogRefusesMissingTableAndColumnOnDSN`, `TestLeaderRefusesACatalogWithoutItsColumnOnDSN` |
| `sql` | A caller's value never reaches an identifier | `sql.O10` |
| `sql` | The guarded update under concurrent callers | `sql.O11`, `limiter.O1` |
| `sql` | The runtime login refused the migration owner and the platform role | `sql.G7`, `TestBootstrapRoleSwitchingOnDSN` |
| `sql` | `migrationSql` refused to every row but `durable` | `TestThePrivilegedKeysHaveOneConsumer`, with `TestGateChecksTable` and `TestConsumerBoundKeysResolveOnlyForListedEntries`, which refuse a row outside a binding |
| `sql` | A migration that runs `RESET ROLE` and makes a login | `sql.G8`, `TestSQLPlatformOnDSN`, `TestCheckMigrationSQLRefusesRoleEscapes` |
| `sql` | The `kernel-db` cells | `TestFailureMatrix`, `TestKernelDBOutage`, `sql.G11` |
| `sql` | Two instances of `sqlfake` at once, of a plugin and of a provider of `events` | `TestTwoInstancesOnOneServerOnDSN`, `TestTwoInstancesOfAnEventsProviderOnDSN` |
| `sql` | An insert stamped with the tenant; an input that maps `tenant_id` refused | `TestSQLPostgresOnDSN`, `TestUpsertKeepsTwoTenantsApartOnDSN`, `TestCatalogRefusesInvalidOperations` |
| Roles | `--role api` on a database whose schemas are applied, and the dump of that process | `TestRoleAPIOnAppliedDatabaseOnDSN` |
| Roles | Two site databases on one cluster | `TestBootstrapTwoDBConnectIsolationOnDSN` |
| Migrations and checks 1, 7 and 9 | The clauses of check 1: the name, a gap, an unmarked file, the digest, a contract migration, a name of a definition's namespace, platform tables without `platformSql`, a sidecar or `external` entry | `TestDurableClausesRefuse`, `TestDurableClausesPass`, `TestReadManifestRefusesDurableRules`, `TestReadManifestRefusesMigrationGapAndUnmarked` |
| Migrations and checks 1, 7 and 9 | The same checks at `plugin check`, install and boot | `TestGateEntryPoints`, `TestDurableClausesAtTheGate` |
| Migrations and checks 1, 7 and 9 | Two modules of one name, and a migrator outside the allowed set of `jobs`: refused, and not evaluated where the manifest does not decide | `TestDurableCheck7DistributionClauses`, `TestGateMigratorNotEvaluatedAtPluginCheck`, `TestMigratorOfAnArtifactIsCheck7` |
| Migrations and checks 1, 7 and 9 | A long id, and `aiops-test/ev` beside `aiops-test/ev-m` | `TestDerivedName`, `TestDerivedRolesDoNotCollide` |
| Migrations and checks 1, 7 and 9 | A name that the registry holds for another plugin | `TestLedgerHoldsNames`, `TestMountedPrefixOnlyRowMustNotReuseHeldName` |
| Migrations and checks 1, 7 and 9 | A remote manifest with a schema or job kinds | `TestCheck9RefusesRemoteSchemaAndJobKinds`, `TestRemoteDurableAdmitsThreeKinds` |
| Migrations and checks 1, 7 and 9 | A third-party provider of `jobs` with its own migrator | `TestThirdPartyJobsMigrator` |
| Migrations and checks 1, 7 and 9 | A table without `tenant_id`, `NO FORCE`, and a policy of the file's own, refused and rolled back; a platform table gets no tenant policy | `TestBadMigrationRollsBackOnDSN`, `TestCheckMigrationSQLRefusesWeakeningRLS`, `sql.G4` |
| The `durable` leader | A hand-over with a migration in flight | `TestDurableLeaderLockOnDSN`, `sql.G13` |
| The `durable` leader | A row that waits for its schema or its roles and starts with no other event | `sql.O9`, `TestSQLDriverWaitsForRolesAndNamespacesOnDSN`, `TestRowMountedDuringTheFirstTermOnDSN`, `TestKernelDBOutage` |
| The `durable` leader | Its own schema first; the schema of `jobs` from the static migrator | `TestDurableOnDSN`, `TestJobsQueueSchemaOnDSN`, `TestStaticMigratorOnDSN` |
| The `durable` leader | Nothing deleted before the commit | `durable.O7`, `TestRemoveDetachesDisableKeepsOnDSN` |
| The `durable` leader | A stateful row and `events-poll` enabled in a running process; a restored candidate detached | `TestEnableEventsPollLiveOnDSN`, `TestRestoredCandidateLosesItsRolesOnDSN` |
| The `durable` leader | A purge of a kind with no reconciler, and the handle that a reconciler gets | `durable.O2`, `TestPurgeBlocksOnAKind`, `TestDeclareChecksProvidedKeyAndPurgeMintsHandle` |
| The `durable` leader | `Declare` for a key that is not provided, a second reconciler, a namespace of a definition without its key | `TestDeclareChecksProvidedKeyAndPurgeMintsHandle`, `durable.O2`, `TestDefinitionOwnedNamespaceNeedsProvidedKey` |
| The swap | `--accept-loss` refused with its reason | `TestDurableSwapRefusedAtAdmit`, `TestKVSwapOnDSN` |
| The swap | Render against the running process, and with none | `TestRenderAsksTheRunningProcess`, `TestRenderNotEvaluatedWithoutAProcess` |
| The swap | No registration counts as not drained; a registration for a key that is not provided | `TestProviderWithoutRegistrationIsNotDrained`, `launch.O18` |
| The swap | The answer from the disposer after the quiesce | `kv.O8`, `jobs.O13`, `events.O10`, `blob.G3`, `kek.G3`, `TestDrainedAnswersAfterUnloadOnDSN` |
| The swap | A false answer before the batch; a write that lands after it | `TestUndrainedSwapStopsBeforeTheBatch`, `TestWriteAfterTheCheckRestores`, `TestEventsSwapOnDSN` |
| The swap | A `kv` swap with an expired entry left, and a purge after it | `TestKVSwapOnDSN`, `TestPurgeAfterKVSwapOnDSN` |
| The swap | `kek-local-file` restarted after a `Wrap`, then swapped away | `TestNoSwapTakesTheLocalKeyAway`, `TestDrainedStaysFalseAcrossARestart` |
| Scope | Two packs on one plugin | `TestTwoPacksReadOnlyTheirOwnOnDSN`, `kv.O5`, `secrets.O3`, `blob.O3` |
| Scope | What an instantiable plugin may declare | `TestReadManifestInstantiableAllowsOnlyScopedEntries`, `TestDurableClausesRefuse` |
| Scope | The context of another fiber, and one that a dispatcher kept | `secrets.O6`, `TestAKeptContextReadsAsItsRow`, `TestADispatcherReadsTheViewOfAContextThatItKept` |
| Scope | Two remote plugins kept apart, and a remote row outside its group | `TestRemoteCallbacksOnDSN`, `TestRemoteRowOutsideItsGroupIsRefused` |
| The tenant handle | A toy plugin that provides `tenantMint` | `TestProviderBindingRefusesTheToyPlugin` |
| The tenant handle | `EnqueueTx` and `EmitTx` with no tenant and in a `platformSql` transaction | `jobs.O4`, `events.O2` |
| The tenant handle | A schedule with no handle, and the tenant of each run | `jobs.O9` |
| ADR-045 | The one transaction, and the arbitration in both schedules | `TestOneTransactionOnDSN`, `TestArbitrationOnDSN` |
| ADR-045 | The replica case on one process | `jobs.O8`, `TestJobsQueueReplicaOnDSN` |
| ADR-045 | The measurement | `TestMeasureS3`, and its rehearsal `TestMeasureCommandOnDSN` |
| The required set | The `cli` profile with no database; `aiops` stops with the reason | `TestSecretRefInTheCliProfile`, `TestDurableFailsBootWhenDatabaseIsDown`, `TestAuditRequired` |
| The required set | The shipped `dev` under the server rule | `TestDevPassesTheRequiredSetUnderTheServerRule`, `TestBootsTheShippedDevProfile` |
| The required set | `restart-policy` gives up on a real provider with exit code 5 | `TestGiveUpOnARealProvider` |
| `secret:` references | The own scope, another scope, and a live generation that is rejected | `TestSecretRefResolvesInItsOwnScope`, `TestSecretRefOfAnotherScopeIsRejected` |
| `secret:` references | The wait at boot, an optional row and a required one | `TestSecretRefWaitsAtBootAndNeedsNoOtherEvent`, `TestMissingSecretFailsAnOptionalRow`, `TestMissingSecretStopsBootForARequiredRow` |
| `secret:` references | No resolver composed, the `cli` profile, and the cycle | `TestSecretRefWithNoResolverComposed`, `TestSecretRefInTheCliProfile`, `TestSecretRefOfSqlPostgresNamesTheCycle` |
| The callbacks | The own scope alone, and each write its own commit | `TestRemoteCallbacksOnDSN`, `TestKVThroughTheCallback`, `TestSecretsAreReadOnly` |
| The callbacks | Past each bound | `TestTelemetryBounds`, `TestRemoteCallbacksOnDSN` |
| Imports | No `sql`, `durable` or pgx in `boot` and `loader`, no pgx in the remote modules | `TestImportsOfS3` |
| The builder | A stateful suite on the network of a run, and a refusal with no DSN | `TestImagePathStoresNetworkAndRefusal` on a stand-in runtime, `TestReleaseAndBuilderImage` and `TestS3Exit/X4` on the real one |
| Vet | The listener of `http-server` and any other | `TestHTTPServerListenerAdmitted`, `TestOtherListenerRefused` |

The cells of the failure matrix that S3 adds are the four process cells of "`kernel-db` unreachable", in `test/failure-matrix/matrix.yaml`; they pass on the built binary in part 1 of `infra-suites`.

### 4.3 Decided under the delegation, for the owner's review at the release

ADR-064 ends with the index of its delegated decisions, and each dated note after 2026-12-19 says that it was decided so, with its options. Those in which the code differs from the text of a decision:

| Decision | What the text says | What is built |
|---:|---|---|
| 1, 45 | Each group merges into `main` on its own, after a round of its own | One merge at the close of S3; the reviews went by wave |
| 3 | `moduleTable` serves eight listed consumers | `sql-platform` and `http-server` too |
| 11 | The queue is `<cohort>.<class>` | `<cohort>_<class>` in River, whose names take no dot |
| 12 | A `deliver` job for each event | Kept, and an attempt goes on to up to ten events at a time |
| 25, 40 | The runs on a dedicated host are the evidence | Runs on a shared host stand in, and those are owed |
| 27 | A migrator runs in the transaction it is given | Once for each version, each in its own transaction; PostgreSQL refuses River's line in one |
| 37 | An embedded engine for a machine with no runtime | Linux on amd64 with glibc alone |
| 38 | `config-refs` reads the row in a view of `configRefsReady` | The launcher writes the row into the reference |
| 39 | OTLP v1.11.0; bounds in the config of the proxy row | v1.10.0; bounds in the intercept of `metrics` |
| 42 | The author's artifact is checked against the release | Against the build of the site, since gate check 10 asks for an attestation |
| 42 | X5 on the site | On the site, with its database in memory in CI |

### 4.4 Legal and licence points for the owner (decision 53)

1. River's name: the provider is `aiops/jobs-queue`. No mark policy was found. Open: written permission, or a policy if one appears.
2. "S3" in `blob-s3`, licence question Q14: kept under the stated exception.
3. PostgreSQL in `sql-postgres` and `kv-postgres`, licence question Q4: kept under the dialect exception.
4. The embedded PostgreSQL: a `tar.gz` that Go unpacks, so no decompressor is linked. Open: whether the owner records the public-domain text of the wrapper's decompressor by name. Nothing waits for it.
5. SeaweedFS: pulled by digest as a tool of tests, never shipped; its mark policy and the packages of its layers are not read.
6. The client of a cloud KMS: to be read before P2, with `kek-kms`.

The register keeps the mark of River, pgx, OTLP and the PostgreSQL archive at `needs-approval`.

## 5. Results and runs

### 5.1 Hosted runs

| Run | Public commit | Result |
|---|---|---|
| [51142256891](https://github.com/mutex-solutions/aiops-platform/actions/runs/51142256891) | `8bf2ff8d` | 6 of 16 jobs passed: the first run of the stores in CI |
| [51201142608](https://github.com/mutex-solutions/aiops-platform/actions/runs/51201142608) | `d134e03f` | 18 of 19, and 19 of 19 when the one job ran again. `TestKilledWorkerOnDSN` had failed; its cause was found later, a load deadline shorter than the first start of `durable`, and repaired |
| [51234902273](https://github.com/mutex-solutions/aiops-platform/actions/runs/51234902273) | `b5798140` | 18 of 19: `TestMeasureCommandOnDSN` failed, which did not count two arrivals of its warm-up |
| [51298897567](https://github.com/mutex-solutions/aiops-platform/actions/runs/51298897567) | `1c2a69de` | 18 of 19: `TestSelfPackSumIsTheServedOne` failed on a thin module cache |
| [51338962207](https://github.com/mutex-solutions/aiops-platform/actions/runs/51338962207) | `c5daba85` | 32 of 33: all 13 of X5; `TestS3Exit` failed in X6 alone |
| [51355345389](https://github.com/mutex-solutions/aiops-platform/actions/runs/51355345389) | `794041fa` | 29 of 33: `TestS3Exit` whole; four of X5 failed on the disk of the runner |
| [51390045780](https://github.com/mutex-solutions/aiops-platform/actions/runs/51390045780) | `a3cb89bd` | 31 of 32: all 13 of X5, with the database in memory. The job of the exit failed in X1 at one case, and `TestS3Exit` did not run |
| **[LEAD: number]** | **[LEAD: the exit commit]** | **[LEAD: result]** |

**The failure of run 51390045780.** `TestEventsOutboxKeepsUpOnASlowDiskOnDSN` allows an event the time of 2.25 commits and counted 3.2: 42 ms for an event, where a commit had taken 13 ms before. The same test passed in the same run in part 3 of `infra-suites`. Two things were wrong. The case timed the commit before the deliveries, and the disk of a runner changes from one second to the next; an event takes 42 ms where a commit takes about 26 ms, by the times on the lab host. That the disk slowed down in between is concluded and not measured, since the run did not record it. And a batch of `events-outbox` ended after 50 ms, so on a disk that slow it had two events, and one where a commit takes 50 ms. The case times the handler's own commits now, and the batch follows the time of its acknowledgement (note of 2026-12-24 in ADR-064). With 60 ms added to a flush, 59 events take 10 or 11 acknowledgements in place of 58.

Outside CI the steps of `make check` and `infra-suites` run in 28 parts, on a host with no container runtime. They passed, 28 of 28, on `8f2ef3a8`, on `8f07b625` and on `03aa0430`, after which the records alone changed.

### 5.2 The measurement of ADR-045

On 2026-12-23, on commit `13792ef6`, ten repetitions of two arms at 500 transactions a second, `GOMAXPROCS=8`, with the database on a disk:

| | Bound | Measured |
|---|---|---|
| The round trip of the jobs role, p99 | 2 ms | 0.21 ms |
| The whole transaction of the caller, p99 | 25 ms | 2.89 ms |
| Committed, of 600,000 scheduled | 99.9 per cent | 600,000 |
| Partial commits, writes to another tenant, lost ids, jobs not completed | 0 | 0 |

The host was shared: a server of others ran on it. **Owed before 0.1.0: the same command on a dedicated host.** The results are in `test/spike/s3/results/2026-12-23/summary.json`, and [`ADR-045`](../adr/ADR-045-cross-plugin-transaction.md) has the host and what the numbers do not say.

### 5.3 The restarts

On 2026-12-23, on commit `24901b3f`, with `make s3-restart-full`: 30 cycles of a minute for each of the 13 providers. All passed all bounds. No production code changed between that commit and `8f2ef3a8`; the harness did, in how it cuts its ledger and reads the bucket. What changed after `8f2ef3a8` is run again below.

| Provider | Longest recovery, ms | Longest drain, ms | Longest disposal, ms | Last result at most after, s |
|---|---|---|---|---|
| `sql-postgres` | 415 | 383.0 | 1.5 | 1.2 |
| `sql-platform` | 375 | 303.5 | 0.4 | 1.2 |
| `durable` | 368 | 312.8 | 0.2 | 1.2 |
| `kv-postgres` | 300 | 294.9 | 0.3 | 1.7 |
| `jobs-queue` | 310 | 303.7 | 0.3 | 1.5 |
| `events-outbox` | 316 | 313.1 | 0.3 | 1.8 |
| `secrets` | 289 | 285.5 | 0.3 | 4.3 |
| `kek-local-file` | 319 | 314.0 | 0.3 | 1.9 |
| `limiter` | 296 | 293.4 | 0.6 | 8.4 |
| `blob-s3` | 297 | 294.0 | 0.4 | 3.2 |
| `http-server` | 969 | 303.8 | 0.2 | its operations are requests |
| `telemetry` | 305 | 303.4 | 0.1 | 4.7 |
| `tenant-handle` | 381 | 306.6 | 0.0 | 3.8 |

The bounds are 5 s for the recovery, 10 s for the drain and 30 s for the last result. The limits of the release stay ([`ADR-059`](../adr/ADR-059-s1-scope.md), addition of 2026-12-23).

The host was shared, seven and then six providers ran at once, and the home, the database and the objects were in memory. Two sets before this one had failures: `http-server` once in the first; `sql-postgres`, `http-server` and `durable` in the second, each because operations started more than 50 ms late on a busy machine. [`README.md`](../../test/spike/s3/results/restart/README.md) of the results says so.

**The providers that changed later** ran their 30 cycles again, on the same host and in the same way, and passed all bounds with 180,000 of 180,000 operations each:

| Provider | Commit | Longest recovery, ms | Last result at most after, s | Report |
|---|---|---|---|---|
| `jobs-queue` | `72689864` | 302 | 1.4 | [`restart-w9`](../../test/spike/s3/results/restart-w9/README.md) |
| `kv-postgres` | `72689864` | 314 | 1.5 | the same |
| `limiter` | `72689864` | 310 | 1.5 | the same |
| `events-outbox` | `72689864` | 308 | 1.9 | the same |
| `events-outbox` | `c0f2e602` | 318 | 1.7 | [`restart-w10`](../../test/spike/s3/results/restart-w10/README.md) |

The other nine providers have the code that ran first. The repair of the ninth wave also changed `boot`, `internal/builder`, `internal/container`, the proxy of remote plugins and `reload-socket`, which no restart case is about.

**Owed before 0.1.0: the 13 runs on a dedicated host with the data on a disk**, in a directory of their own.

## 6. The review

S3 was built in ten waves of parallel work. The integrated head of a wave was reviewed, repaired and reviewed again beside the next wave; the merges "the review of the second wave" to "the repaired wave seven" in the history hold the repairs, and the notes of ADR-064 what they changed. These are the findings that the last round of a wave left open. All are repaired:

| Left by | Severity | Finding | Held now by |
|---|---|---|---|
| Wave 3 | medium | A slow row held up operations for longer than the record said | `TestOperationWaitsOnceForSlowRowsOnDSN` |
| Wave 4 | medium | Operations less than a second apart kept the leader away for good | `TestLeaderReturnsBetweenOperationsOnDSN` |
| Wave 4 | medium | An operation that restarts the leader rolled back a good generation | `TestOperationKeepsTheRolesOfItsCandidateOnDSN` |
| Wave 4 | low | No case had a live route behind a withdrawn wildcard | `http.O6` |
| Wave 5 | medium | With two slow rows the loop tried one again inside the operation | `TestOperationKeepsTheRolesOfItsCandidateOnDSN` |
| Wave 5 | low | A row mounted beside a slow one was neither tried nor named | `TestOperationKeepsTheRolesOfItsCandidateOnDSN` |
| Wave 7 | low | A `telemetry` whose `Gather` fails for good passed every bound | `TestAnOperationFindsAProviderThatDoesNothing` |
| Wave 7 | low | `plugin smoke --seed` did not say that the seed serves the pack alone | `TestSmokeSaysThatItsSeedServesThePackAlone` |
| Wave 7, as a limit | low | A removal that moved the time of a waiting job would not be seen | `TestResidueOnDSN` |

Writing this report found two cases of decision 43 without a test and one package without a cap; all three are closed.

**The round on the ninth wave** and its repair changed code, and the note of 2026-12-24 in ADR-064 has the reasons:

| What changed | Held now by |
|---|---|
| `CancelTx` of `jobs` keeps no lock on a job that runs: the lock had held up the results of every job of the process | `jobs.O14` |
| `CancelTx` finds a job that its own transaction enqueued, in the two fakes as in `jobs-queue` | `jobs.O14` |
| A delivery that takes over from one that has just ended goes on at once, where it had waited 5 s | `TestAnAttemptThatEndedHoldsUpNoneOnDSN`, `TestEventsOutboxHandsOverOnDSN` |
| A key of `kv`, a name of `limiter` and a topic of `events` that PostgreSQL cannot keep are refused by the definition | `kv.O14`, `limiter.O9`, `events.O2`, `events.O12` |
| A column takes one filter in an operation; two had shared one value | `TestCatalogRefusesTwoFiltersOnOneColumn` |
| The text of a provider's error does not reach a remote plugin | `TestAnErrorOfTheStoreStaysInTheKernel`, `TestTheLogHasTheErrorOfACallback` |
| The addresses of the test stores are in no argument of the container runtime | `TestImagePathStoresNetworkAndRefusal`, `TestBootPassesTheTestStores` |
| An installed plugin that derives the durable name of another is refused at install and boot | `TestAnInstalledPluginDerivesNoNameOfTheDistribution` |
| Checks that no case had held: check 1 at every entry point, the consumers of the database keys, the owner of the directory of the socket, a route of a caller outside the module table | `TestDurableClausesAtEveryEntryPoint`, `TestTheKeysOfTheDatabaseHaveTheirConsumersAlone`, `TestADirectoryOfAnotherUserIsRefused`, `TestACallerOutsideTheTableHasNoRoute` |

**What was still open after that repair**, all low but the first, is closed on this line:

| Found by | Finding | Held now by |
|---|---|---|
| Run 51390045780 | A batch of `events-outbox` lost its gain on a slow disk, and the case took the time of a commit at another moment | `TestEventsOutboxKeepsUpOnASlowDiskOnDSN` |
| The second round | An unload that began during an acknowledgement logged a warning | `TestAnUnloadWarnsOfNothingOnDSN` |
| The second round | No case held that a waiting job which an open transaction cancels starts for nobody | `jobs.O14`, which fails for the fake and for `jobs-test` without their check |
| The second round | The records still had the property workload and the container paths as open, and did not name the repeated restart runs | ADR-034, ADR-064 and the roadmap as they stand |

**The strict round** on the exit commit: **[LEAD: the findings and how each was closed]**.

## 7. Obligations handed on

- **Before 0.1.0, on a dedicated host:** the measurement of ADR-045, the 13 restart runs with the data on a disk, and the call-path gate on the entry read. A miss of the first is a change of design by ADR (decision 25); a drain above 3.3 s raises a limit (ADR-059); a miss of the last is a kernel fix.
- **S4a:** the `tenants` key, `ConfigFor`, the bound views, `authz` and the platform form of rule 4; the operator's write of a secret and the read and purge of a remote plugin's own secret; the assertions of the generated two-tenant test; the identity step of `http-server` in part.
- **S4b and S6b:** `plugin purge --tenant`, the replica leg of ADR-045, contract migrations, a login for each role, sidecar namespaces; two workers with different compositions, which would revoke what the other uses; and the delete of a tenant, which has to take its events before it purges its scopes.
- **S5:** the `audit` leg, `--accept-loss`, `dialer`, `identities`, the tier of `plugin purge`, and the handler form of the restart case of `http`.
- **S6a and S7:** `health` and `plugin-inventory`, `plugin-manager` for the purge; the exporter, `log-export`, the compose files with their stores, and `external` namespaces.
- **S8a and S8b:** the consumers of `limiter`.
- **P2 or a trigger:** `kek-kms` and the rewrap; `events-nats`; `blob-postgres`.
- **With no step yet:** the yearly rotation of a tenant's data key that `00` section 5.4 asks for. No decision of S3 builds it, and `tenant_dek` holds one key for each tenant, so the step that takes it extends that schema.
- **When the general gate L14 clears:** the public index of `aiops-sdk`, a proxy URL as a module source, and the offline build.

## 8. Stop point

S3 closes when the marked places above are filled on the exit commit: a strict round with no open finding, and a hosted run with every job green. Then `s3/integration` merges into `main`, and the check on `main` follows the merge. This report claims neither.
