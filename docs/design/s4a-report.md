# S4a exit report

- Date: 2026-12-24.
- For: the project owner.
- Status: **S4a is built, and its exit passes on a development host and in CI, on the tree of the branch.** Section 4 has what the first run of CI showed and what it has still to show. S4a closes once the hosted run on the merged commit passes and the review of the step has no open finding.
- Sources: [`ADR-065`](../adr/ADR-065-s4a-scope.md), decisions 1 to 18 with its dated additions; the S4a row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.1; `test/tenancy`; the tests that section 2 names.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different.

## 1. The exit

`make s4a-exit` runs the five tests of `test/tenancy` on built binaries with the real providers of `aiops-base`: PostgreSQL 16 and an S3-compatible store. The servers and the test are race-built, and a skip, a race report or a missing test fails the target. It passed whole in 71 s on 2026-12-24, on a shared Linux host, with no skip and no race report. With the rows of S5 in `aiops-base` and `approval` and `pii` among the required keys it passed again on the same day, in 86 s, and its command passed on 2026-12-25 with the repairs of the strict review, in 82 s.

| Step | What it holds | Status | Evidence |
|---|---|---|---|
| N1 | The first boot makes `default`, and the toy listener on `tenant/create` runs once, also after a second boot. On the release itself, `dev` makes `default`, with `stack-provisioning` disabled, since no gateway stands beside it in this test (ADR-068 decision 39), and `admin-api` answers the administrator that the row config names, refuses a caller with no binding and one with no identity, and takes a binding that holds after a restart | **met**. With `stack-provisioning` and its gateway `dev` makes `default` in `TestTheFirstTenantBehindTheGateway`, at the first attempt of the saga (`docs/design/s7-report.md` section 2) | `TestFirstBootCreatesDefaultOnce`: the toy listener on the test distribution, the shipped `dev` on `cmd/aiops` |
| N2 | A plugin of `scope: tenant` is ACTIVE in two trees and has bound keys alone. The process form of each of the seven keys is refused by gate check 8. Neither tree reads the other's rows, entries, secrets or records | **met** | `TestTwoTreesOnBoundViewsOnly` |
| N3 | A transaction with no handle sees no row of any tenant table of the release, `tenant_index` included | **met** | `TestNoHandleSeesZeroRows`: 54 tables on the merged tree with the rows of S5, S6a, S7 and the first ones of S8b, read from the catalog of a database on which the release ran with every plugin that has a schema |
| N4 | A generation with one failing row, and one with one failing copy in the tree of one tenant, is restored, and the chain of the platform has every verdict with its digest and what failed | **met** | `TestAFailedGenerationIsRestoredAndAudited` |
| N5 | A second process on the same database is not ready and names `composer`, while the first stays ready. It is the committer once the first has gone | **met** | `TestASecondProcessFailsReadiness`, two processes of the release on `dev` |

N1 and N5 failed before `tenant-lifecycle` and `tenant-trees` were in `aiops-base`, and are committed so. The parts that N2 to N4 hold were built before them, so those tests passed at once. Each of the five was then run with a defect planted for it, and failed: a saga that asks again at each start, a bound view of `kv` that is always of one tenant, two tables with row-level security taken off, a restore that is not recorded, and a readiness that does not hear the committer.

What the tests leave out on purpose: N3 lets a maintenance role read every tenant in the tables of its own infrastructure provider (ADR-064 decision 23), and the tables of River, which have no policy, be read by the role of the queue and their owner (ADR-064 decision 24). It fails where any other role reads either.

## 2. Every decision of ADR-065

| Decision | Status | Evidence |
|---:|---|---|
| 1 | **met** | `audit` with `audit-chain` in `aiops-base`; `TestAuditChainOnDSN`, and the audit leg of ADR-045 in `TestOneTransactionOnDSN` |
| 2 | **met** | `tenants.Key` and `tenants.MintKey`; `TestMintsHandleAndEndsAtDispose` |
| 3 | **met** | `TestListNeedsNoHandle`, `TestTombstonedAndReservedIdsAreRefused`, `TestReservedIds` |
| 4 | **met** | `TestTwoTreesSeeTheirOwnRows`, `TestTheContextOfATreeIsForItsConsumer`, `TestConformanceOfTheBoundViews` |
| 5 | **met** | `TestTheLauncherMarksRowsOfTenantScope`, `TestGate8RefusesTheProcessFormInATenantPlugin`, `TestAGroupThatScopesATenantRowIsRefused`, `TestARequiredRowOfTenantScopeIsRefused`, `TestARowNeedingABoundKeyOutsideATreeStaysPending` |
| 6 | **met** | `TestAFailedCopyFailsTheGeneration`, `TestJudgeRunsAgainAfterTheRollback`, N4 |
| 7 | **met** | `TestAnotherTenantsListenerIsNotAsked`, `TestAHookForAIsNotSeenInB` |
| 8 | **met** | `TestRowOfReadsTheNearestRow`, `TestInterceptOnCompositionIsRefused` |
| 9 | **met** | `TestASecondCommitterIsRefusedAndNamesComposer`, `TestALostLeaseDropsReadiness`, `TestAGenerationThatRestartsSqlPlatformKeepsTheLock`, `TestCliProfileNeedsNoLock`, N5 |
| 10 | **met** | `TestPlatformEnqueueRunsWithNoHandle`, `TestPlatformEmitDeliversWithNoHandle`, `TestPlatformLoginCannotEnterAnotherRole` |
| 11 | **met with a recorded exception** | `TestAListenerThatIsNotActiveDelaysTheSaga`, `TestLastAttemptUndoes`, `TestACrashAfterDispatchRunsAgain`, N1. The exception: an attempt that stands still for a minute in a listener and dies or unloads before its next write can leave a saga `done` with a step undone (addition on the review of S4a) |
| 12 | **met** since the strict review of 2026-12-24 | `TestTheFirstAdministrators`, N1 on the release, and `TestAnAdministratorNamedWronglyIsCorrected`: until then a first administrator whom the config named wrongly locked the site out for good |
| 13 | **met** | `TestRoleTable`, `TestARoleOfAnotherTenantDoesNotCount`, `TestAuthzReadsNoCache` |
| 14 | **met** since the same review | `TestAdminAPIOnTheBinary`, `TestTheLastAdminStays`, and `TestAPlatformUserIsRemoved`: until then nothing took the role of a platform user back |
| 15 | **met with a recorded exception** | `TestLimitZeroPausesATenant`, `TestLimitsAreTheConfigOfTheRow`, `TestBusyTenantsHoldUpNoOther`. The exception: a large paused backlog is fetched whole once, and jobs behind it wait that long |
| 16 | **met** | `TestTwoTenants` in each plugin, on `twotenants.Run`, whose own cases are in `sdk/testkit/twotenants` |
| 17 | **met** | `TestProfileSaysMultiTenant`, `TestGate9RefusesAProcessRemoteRowInAMultiTenantProfile`. On a site of two tenants whose profile does not say so, the proxy keeps the instance to its one tenant: `TestAnInstanceIsNotAskedForAnotherTenant`, attempt 23b of `test/policy-bypass` |
| 18 | **met** | `TestSecretReferencesAreOfTheTree`, `TestAdmitChecksTheConfigOfARowOfTenantScope`, `TestTenantTreesOnDSN` |

## 3. What stays open after S4a

- **For S4b, by the roadmap.** Tenant create, suspend and delete as operator actions, so nothing calls `tenant_purge` or `tenant/purge` yet; trees on first use; the tenant overlay, whose table is there and which nothing writes; limits of one tenant; several processes under `composer`; the tenant-tree column of the failure matrix, of which no cell is marked S4a.
- **A remote plugin serves the tenant `default` alone**, that of its connection, until one instance for each tenant comes with S4b. A site whose one tenant has another name has none.
- **A row that listens on `tenant/create` and is enabled once a tenant is made** is not asked for its step in that tenant (ADR-065, the addition on T09).
- **A gate hook has no kernel refusal of its own.** `sdk/gate` holds the rule in its place, since the kernel holds nearly all of the lines that its cap allows (decision 7).
- **The route `GET /v1/audit`** came with the routes of S5, and `GET /v1/admin/audit` for the chain of the platform with it.
- **A remote plugin that reads its tenant record** does so against the fake of `tenants` in its tests. No case has one read it from `tenant-directory` on a running server.
- **The caps of S4a are provisional**, as those of S3 were until its exit, and are to be settled at the close of the step.

## 4. What CI has shown and has not

The sections above are from a development host. The first run of CI on this code is run 51674932631 of 2026-12-24, on the branch that joins S4a to S7 and before the merge. Its longer jobs ran on temporary runners, virtual machines of six processors and 15 GiB. The run on the merged commit has to show again what passed, and what did not:

| What | What the run showed |
|---|---|
| The job `s4a-exit` | **Passed**: N1 to N5, with no skip and no race report, on the containers of `tools/teststores` |
| `infra-suites`, parts 1 to 4 | Parts 1 and 4 **passed**, in 14 and 18 minutes of the 45. Parts 2 and 3 failed in one case each, `TestPlatformEnqueueRunsWithNoHandle` and `TestEnrolmentOnDSN`, which compared an order of text that the locale of the image makes another one. The longest, part 3, ended after 23 minutes |
| `s2a-exit`, `s2a-exit-local` and `s2b-exit` | They compare the rows of the site with those of the shipped `dev`, which they compose themselves, and want each ACTIVE that is not shipped disabled. Both paths of `s2a-exit` **passed**. `s2b-exit` passed each step from the proxy to D2, and failed in the last one, `keys`: it met the key pair of the site operator in the home of the site, which `aiopsctl` keeps there since S6a and the step did not know |
| `s3-exit`, X2 to X4, X6 and X7 | The site of the exit now makes `default` and mounts its tree while the steps run. X2 **passed**, and of X6 the pack and the remote plugin. X3 and X4 failed at the live swap of the provider of `events`: it restarts what the plugin operation itself runs on, the operation was cancelled by that, and `aiopsctl` was told that it failed. X7 and the ledger of X6 failed on the site that this left, so the comparison of every other scope before and after a purge has no result |
| `s3-exit-restart`, X5 | A restart of `sql-platform`, `jobs-queue` and others now takes the two rows with it, within the same bounds. Ten of the thirteen providers **passed** ten restarts under the whole load with every bound: `sql-platform`, `durable`, `kv-postgres`, `events-outbox`, `secrets`, `kek-local-file`, `limiter`, `blob-s3`, `telemetry` and `tenant-handle`. The jobs of `sql-postgres`, `http-server` and `jobs-queue` ended before a restart, in the build of the release, where a suite of `storm-mode`, `llm-gateway` or `reload` failed |
| `builder-image`, `remote-runtime` and the Podman case of the smoke | They boot `aiops-base` in a container, now with the two rows, and in the first two each row was ACTIVE. `builder-image` failed on a list of the test that lacked the rows of S5, and `remote-runtime` in `TestRemoteEgress` (S5 exit report, section 5). The Podman case was not reached |
| The Python job | **Passed**, with the callback of `tenants` and its cross test |

What failed in that run is repaired on the branch, on 2026-12-25, and what has run again since ran on a development host:

- **The live swap of the provider of `events`** passed its operation all along, and the route told `aiopsctl` that it had failed. The connection is cut now and `aiopsctl` asks for the operation by its id (ADR-067, decision 10). `TestExitStepsOnTheHost`, the steps of the S3 exit on processes, passed X2, X3, X4, X7 and X6 on the merged tree, race-built, with the comparison before and after a purge that the run could not make.
- **The three suites that ended a build of the release** were a judge that a rollback asked while it was leaving (`reload`), a gate of a fake that answered before it had read the composition (`storm-mode`), and a clock of a test that ran on (`llm-gateway`). The search behind them found two faults of the product, which are repaired: a tenant directory that had left said that every listener was off, so a gate could allow in that moment, and a run whose opener left before its end was set up stayed open (ADR-065, ADR-066).
- **One build of the test release serves the jobs of a run** (ADR-064, the note of 2026-12-25). The job `test-release` makes it with every suite, and `s2a-exit`, `s2a-exit-local`, `s2b-exit`, `s3-exit`, the 13 jobs of `s3-exit-restart`, `remote-runtime` and `systemd-units` take it. No run of CI has shown that yet, nor the containers of these exits with the repairs.

The runs of S3 that are owed on a dedicated host before 0.1.0 (S3 exit report, sections 5.2 and 5.3) are owed on this composition too, since the rows of S4a restart with the providers that they need.
