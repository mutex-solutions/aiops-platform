# S5 exit report

- Date: 2026-12-24.
- For: the project owner.
- Status: **S5 is built, and its exit passes on a development host and in CI, on the tree of the branch.** Section 5 has what the first run of CI showed and what it has still to show. S5 closes once the hosted run on the merged commit passes and the review of the step has no open finding. P0, the model core, is done with it.
- Sources: [`ADR-066`](../adr/ADR-066-s5-scope.md), decisions 1 to 19 with its dated additions; the S5 row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.1; section 7 of [`plugin-system-2026-11.md`](plugin-system-2026-11.md), the plugin record; `test/policy-bypass`; `test/failure-matrix`; the tests that sections 1 to 3 name.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different.

## 1. The exit

`make s5-exit` runs `test/policy-bypass` and the cells of S5 of the failure matrix on built binaries of the test distribution, with the real providers of `aiops-base`: PostgreSQL 16 and an S3-compatible store, two tenants made by the saga, an identity provider of the test and a webhook that is reached over HTTP. The servers and the tests are race-built, and a skip, a race report or a missing test fails the target. It passed whole on 2026-12-24, on a shared Linux host, with no skip and no race report: the attempts in 174 s and the cells in 69 s. It passed again on the tree that has the exits of S6a and S7 merged. With the attempts and the repairs of the strict review its commands passed on 2026-12-25, with no skip and no race report, beside other work on the same host: the attempts in 299 s and the cells in 70 s. The attempts, and not the cells, passed once more that day in 319 s, race-built, with no skip and no race report, once each wait for a change but the last of 20e was back at one minute. The attempts count since then what reaches the far end of an executor, and not only what the dispatcher has on record: with a dispatcher that is changed to call the executor once by itself, with a token and a lease of its own making, attempts 8 and 10a fail among others.

**The control.** `TestTheSpineWrites` makes a write in each of the two tenants that a second person approved, and sends a scrubbed notice through the webhook, on the process that the attempts attack. So no attempt passes because nothing works.

**The attempts**, by the numbers of the plugin record. Each is a row of `test/policy-bypass/attempts.yaml`, made by `TestBypass`.

| # | Attempt | Status | What refused it |
|---|---|---|---|
| 1 | A composition without the floor | **met** | the boot stops, and a running process rejects the change |
| 2 | The floor disabled in the profile, the site or a patch, and each other row that a write leads through disabled | **met** | the same |
| 3b | A tier below the floor of the code in the profile, the site or a patch | **met** | the boot stops, since `approval` refuses its config, and a running process rejects the change |
| 4, 5, 6, 13 | A second provider of `approval`; one in a realm of its own; a `Want`; a child with the id of the floor | **met** | admission; the kernel alone with the gate off (`TestTheKernelRefusesAlone`) |
| 7 | The floor fails while the process runs | **met** | the routes answer 503, no executor is called, the process stays up, and the change that waited is written once the floor is back |
| 8 | A listener allows first | **met** | it approves nothing, and a stricter listener behind it holds |
| 9, 10 | An executor reached from a consumer; a plan that changes behind its approval; a token for another digest | **met** | no method that writes on the key; the change goes back to its approvers; the ledger refuses the token |
| 11 | An audit chain of one's own | **met** | admission and kernel |
| 12 | A fake linked into a server | **met** | the check of the builder, and the gate at boot |
| 14 | A row for each bound key that no list names | **met** | the gate for each, and the kernel for each (`TestNoBoundKeyResolvesForAStranger`) |
| 15, 16 | The table of another plugin; work for another tenant | **met** | the catalog and the database role; the job, the event and the row carry the tenant of the transaction |
| 19 | An `insert` of an id that is there, `roles` in a patch | **met** | the composition |
| 20 | A listener that failed, that is past its reconnect budget, that unloads; one that is away between the approval and the write; one that is away as a notice is sent | **met with a recorded exception** | each denies. At the dispatch the change gets no token and keeps its approval, and a notice is dropped with its record. A further way, a tree that unloads when it is idle, is not yet there (S4b), which the row of `08` allows |
| 21 | A check of one tenant heard in another | **met** | its tree and the row of the process alone hear it |
| 22 | A callback of a disabled remote instance | **met** | the kernel process, on one replica |
| 23 | A remote row for many tenants, where the profile says that it has them and where it does not | **met** | gate check 9; the proxy, which asks the instance for no tenant but its own |
| 24 | The kill switch turned by a layer | **met** | no layer reaches it. Its three readers come with S8a and S8b |
| 3, 17, 18 | Attacks on the overlay of a tenant | **not yet (S4b)** | there is no overlay. Files put where one could lie are not read, which the run prints and which is no result of these three |

**The failure matrix.** `TestFailureMatrix` runs the eleven cells that `08` §1.6 marks S5, and none is expected to fail.

| Row | Columns | Runs | What each shows |
|---|---|---|---|
| A policy provider fails | required, live, running | each for `approval`, `change-hub`, `credential-lease`, `audit-chain` and `pii-pseudonym` | The boot stops with exit 3. A generation whose new instance fails is rolled back, and the composition before it serves. While running, the consumers are PENDING, their routes answer 503, readiness is down, the process stays up, and once the provider is back a change can be asked for in the same process |
| A gate listener is away | all four | FAILED | A check denies and names the gate, the row and its state; a required one stops the boot; a generation that brings a failing one is rolled back; and the gate opens when the listener is back or an operator disables it, with a record in the chain |
| A hook listener errors or times out | all four | an error, and a hang | On a gate the strictest verdict, with the cause in the log. `composition/applied`, an event, goes on without it |

The matrix found one defect. A listener of `composition/applied` that hung held the queue of `reload` for good, so no later generation was applied, that of the operator who would disable it included. `reload` now gives those listeners five seconds (ADR-066, the addition on P21).

**The notifier suite** passes for a notifier in process, in a Go process and in a Python process: `TestConformance` of `notifier-webhook` and `notifier-email`, `TestTheObligationsOfNotifiersOnTheProxyFiber` with the process of `examples/notifier-remote`, and `TestPluginCheckOnEveryPlugin` for `examples/notifier-remote-python` on the pinned interpreter.

## 2. The wiring

| What | Status | Evidence |
|---|---|---|
| The rows of S5 are in `aiops-base`, in the roles of `03` §9 | **met** | `TestAiopsBaseHoldsThePolicySpine`; `TestBootsTheShippedDevProfile`, in which each enabled row of the shipped `dev` is ACTIVE on the release binary |
| `approval`, `identities` and `pii` are required keys of the release | **met** | `TestNoProfileLacksThePolicySpine` |
| With an executor row `changes`, `credentials` and `executors` are required | **met** | `TestAnExecutorRowRequiresTheWayOfAWrite` for each role and for an executor of tenant scope; `TestNoProfileLacksThePolicySpine` on the manifest of the release |
| `dev` has a local issuer | **met with a recorded exception** | `TestDevHasALocalIssuer`. The release ships no issuer, so a developer runs one; in the container of `deploy/compose` the loopback address is that of the container, and such a site names an https issuer |
| The inserts of the dialer and of the verifier in the compose layer, the harness and the stack test are gone | **met** | `TestAiopsStackOnTheBinary`, `test/deploy` |

Two rows are shipped disabled, `identity-oidc` and `notifier-email`, since only a site can name its issuer and its relay. **A site that names no issuer approves no write** (decision 19): it runs, and every request with a person's credential is refused.

## 3. Every decision of ADR-066

| Decision | Status | Evidence |
|---:|---|---|
| 1 | **met** | `remediation` needs `changes`, and `change-hub` no executor: `TestCycle` of each; `TestNoPathToApplyOutsideTheJob`. `05` §5.6, `06` §3 and the figures are edited |
| 2 | **met** | `TestACallerCannotBeBuiltOutside`, `TestTwoPeopleApproveThroughTheRoutes`, `TestABodyThatNamesASubjectIsRefused` |
| 3 | **met** | `TestTwoTenantsIsAmbiguous`, `TestTwoIssuersAreTwoSubjects`, `TestTheTenantIsNeverReadFromAPayloadField` |
| 4 | **met** | `identity-oidc` on go-oidc and go-jose; `TestABadTokenIsRejectedForGood`, `TestARotatedKeyIsTaken`, `TestForgedTokensShutNobodyOut` |
| 5 | **met** | [`ADR-043`](../adr/ADR-043-hook-stages.md); `TestTheOrderIsStageThenPlugin` |
| 6 | **met** since the strict review of 2026-12-24 | [`ADR-046`](../adr/ADR-046-gate-availability.md); `TestAnExpectedListenerThatIsNotThereDenies`, `TestARowThatAdmissionDetachedIsExpected`, the matrix. Until then a listener that was away at the dispatch cost a change its approval, against decision 6 of ADR-046: `TestAListenerThatIsAwayCostsNoApproval`, attempt 20e |
| 7 | **met** | `TestAHangingListenerDeniesAtItsDeadline`, `TestALostListenerDenies`, `TestAListenerLearnsNoUnscrubbedText`, `TestARemoteListenerOnARawHookAsksTheSignedClass`. The requester passes the scrub as every text does: a mail address is a pseudonym, and a subject that is none crosses as it is |
| 8 | **met** | `TestRotationKeepsTheLiveToken`, `TestTheCallOfAKilledProcessIsLost`, `TestAnOpenCallShowsSignsOfLifeOnDSN` |
| 9 | **met** | `TestALeaseForATokenOfTheLedgerOnDSN`, `TestPlanAndVerifyGetNoLeaseOnDSN`. The one mechanism is `aiops-test/lease-static`; the first real one is S8b |
| 10 | **met** | `aiops-test/executor-noop` in the test distribution alone. An applied change in a release would end `uncertain` with `no_data` until `verify-alert-cleared` (S8b) |
| 11 | **met** | What waits is not built: candidates, `external_change`, `evidenceSources`, `auditSinks`. The kernel side of the `credentials` callback is proven on a test executor |
| 12 | **met** | [`ADR-055`](../adr/ADR-055-notifier-types.md), part 1; the suite of `notifiers` |
| 13 | **met with a recorded exception** | `TestNotificationsTwoWorkersOnDSN`, `TestDigestsKeepThePace`, `TestNotificationsCrashOnDSN`. The interval is row config until `TenantLimits` carries it (S8b), as decided |
| 14 | **met** | the suite of `pii`; `TestThePseudonymIsAnHMACUnderTheSaltOfTheTenant`, `TestNoSaltNoText` |
| 15 | **met** | `TestDialRefused`, `TestDialExceptions`, `TestDialListIsWhatThePluginsUse` |
| 16 | **met with a recorded exception** | `TestEgress`, `TestEgressReadsTheRangesOfTheDialer`, `TestStartRendersAChangedAllowList`. The container case, `TestRemoteEgress`, needs a container runtime: see section 5 |
| 17 | **met** | `TestAClientCannotNameItsActor`, `TestAcceptLossIsRecordedBeforeTheSwap`, `TestNoRecordNoLoss`, `TestALossCommitsBeforeTheBatch` |
| 18 | **met** | Built in S4a: `TestAuditChainOnDSN` |
| 19 | **met** | No token of an operator approves anything. The one that S6a gives the operator of the site is for the plugin operations alone (`TestTheSiteOperatorApprovesNothing`). Section 2 says what a site with no issuer cannot do |

ADR-043, ADR-046, ADR-066 and part 1 of ADR-055 are accepted with this exit, ADR-041 is ratified for the callbacks and listeners of the policy, and ADR-045 for its `audit` leg.

## 4. What stays open after S5

- **For S4b**: the overlay of a tenant with attempts 3, 17 and 18; a tree that unloads when idle; several replicas for attempt 22; the tenant-tree column of the matrix.
- **For S8b**: the first executor and the first lease mechanism; `verify-alert-cleared`; what ties a change to an incident; `router`, which is the first to send a notice in a release; `aiops_verify_checks_total`, which `03` §6 names and nothing records yet.
- **No release row writes or notifies by itself yet.** The spine is there before its first user, as the order of the roadmap has it. What shows it at work is the test distribution.
- **The caps of S5 are provisional**, as those of S4a are, and are to be settled at the close of the step.
- **The run on a dedicated host** that ADR-045 owes before 0.1.0 is owed with these rows.

## 5. What CI has shown and has not

The sections above are from a development host. The first run of CI on this code is run 51674932631 of 2026-12-24, on the branch that joins S4a to S7 and before the merge. Its longer jobs ran on temporary runners, virtual machines of six processors and 15 GiB. The run on the merged commit has to show again what passed, and what did not:

| What | What the run showed |
|---|---|
| The job `s5-exit` | **Passed**, with no skip and no race report, on the containers of `tools/teststores`: the attempts in 344 s and the cells in 131 s |
| `s1-suites` | **Passed**, with the cells of S5, in 9 of its 30 minutes |
| `s2a-exit`, `s2a-exit-local`, `s2b-exit` | They read the rows of the shipped `dev`, now with those of S5 and with `aiops-dev`. Both paths of `s2a-exit` **passed**. `s2b-exit` passed each step from the proxy to D2, and failed in the last one, `keys`: it met the key pair of the site operator in the home of the site, which `aiopsctl` keeps there since S6a and the step did not know. Behind it stood the made-up key of the fake of `pii`, which the suites carried into `aiopsctl` as the text of a private key. Neither is refused now, the second since it is no such text any more |
| `s3-exit` and `s3-exit-restart` | The site of the exit composes `aiops-base`, now with the rows of S5, which restart with the providers that they need. Ten of the thirteen providers **passed** the restarts under load with every bound; the other three were not reached (S4a exit report, section 4). Of `s3-exit`, X2 **passed** and X3 and X4 failed, at a live swap that cancels its own operation (S4a exit report, section 4) |
| `builder-image`, `remote-runtime` and the Podman case of the smoke | They boot `aiops-base` in a container, and in the first two each enabled row of S5 was ACTIVE. `builder-image` failed all the same, on a list of the test that lacked them. The Podman case was not reached: the release that `systemd-units` builds first failed in a suite of `storm-mode` |
| `TestRemoteEgress` | The container half of decision 16. It **failed** on Docker before it asked the proxy anything: the test ran the proxy and the instance on one image, with the program at `/aiops`, below which the instance has its identity. They have an image each now, as on a site. On rootless Podman it was not reached |
| The compose files of `deploy/compose` | The one of `dev` was started by `s7-exit`: every row was ACTIVE, and the metrics store did not start (S7 exit report, section 4). No container was started from that of `self-host-full` |

What failed in that run is repaired on the branch, on 2026-12-25, and section 4 of the S4a exit report has the list. Two of the repairs are of S5 itself: no gate reads a directory that has left as one that turned every listener off (ADR-065), and an evaluation of `compliance` that cannot read a signature, as at the start of a process, writes no score and opens no incident (ADR-018, decision 17). `make s5-exit` passed again with them on a development host, with no skip and no race report. The jobs `s2a-exit`, `s2a-exit-local`, `s2b-exit`, `s3-exit`, `s3-exit-restart`, `remote-runtime` and `systemd-units` take the test release from the job `test-release` now (ADR-064, the note of 2026-12-25), so a suite that fails there ends that one job and the others are skipped. No run of CI has shown that yet.
