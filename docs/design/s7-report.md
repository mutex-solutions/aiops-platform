# S7 exit report

- Date: 2026-12-24, with the run of 2026-12-26.
- For: the project owner.
- Status: **the part of the exit that runs on processes passes on a development host and in CI, and the token load is measured on both. The part that needs containers and a virtual machine stopped at the first tenant in its first run in CI. It passed whole on 2026-12-26, on a virtual machine of the maintainers and not in CI, on the tree that has S8a and S8b too (section 4).** S7 closes once the jobs of section 4 pass on the merged commit, what they read is written into ADR-025 and ADR-053, and the review of the step has no open finding.
- Sources: [`ADR-068`](../adr/ADR-068-s7-scope.md), its section "Exit, made checkable"; the S7 row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.2; `test/telemetry`; the tests that section 3 names.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different; **not run**.

## 1. The exit

The development host has no container runtime for this work. There the exit runs the built release on the profile `dev`, over PostgreSQL 16 and an S3-compatible store, with the state that `prepare.sh` writes and the patch of the `dev` compose, whose addresses alone are others. In front of it stands the pinned gateway proxy, started again each time it ends, as a container is. Four recording servers stand in for the stores. The agent is the pinned v1.21.3 out of its Debian package, which `install.sh` fetched, checked and installed below a directory.

| Case | What passes | Status | Evidence |
|---|---|---|---|
| X1 | The `dev` compose starts; every row is ACTIVE or names what it waits for | **met** | `TestS7Exit` on 2026-12-26: 102 of 102 rows of `dev`, with those of S8, are ACTIVE. The first run in CI failed (section 4). On processes, `TestTheFirstTenantBehindTheGateway`: every row of `dev` is ACTIVE, none waits, and the tenant `default` is made (section 2) |
| X2 | A VM runs `install.sh`, and the agent is in `agent list` within two minutes | **met** | `TestS7Exit` on 2026-12-26: listed within a second of the end of `install.sh`, in a machine of the pinned Fedora image. On the host, `TestAHostBehindTheGateway/install`: listed as active 6 s after the script started, from the bootstrap token that `aiopsctl` printed, with the package read from a local mirror |
| X3 | Series, lines, spans and profiles of that agent are read back from the four stores through the Query routes; a recording upstream sees `X-Scope-OrgID: default` and never a value that the client sent | **met** | The recording upstream: `TestAHostBehindTheGateway/four_signals_under_the_tenant` and `/a_tenant_that_a_client_names`, on all six write routes and a read route, with no token passed on. Reading back from the stores: `TestS7Exit`, each of the four signals, on 2026-12-26 |
| X4 | The compose test of `04` §2.8, and the readings of ADR-025 part 5 | **met with a recorded exception** | What the agent sends: `/the_stamps` and `/the_series_of_the_remote_configuration`, written into ADR-025. What the stores keep, and what the eBPF child sets: `TestS7Exit`, on 2026-12-26, whose readings are in its logs and not yet in ADR-025 |
| X5 | 300 token requests a second for five minutes, the success rate and the p99 recorded | **met** | `TestTokenLoad`, section 2 |
| X6 | A rotation of the signing key, and one of a client secret with no restart, with no write lost | **met** | `/a_new_signing_key_loses_no_write`, `/TestANewSecretNeedsNoRestart`, section 2 |
| X7 | The calls of the dashboards against the list of ADR-053 | **met** | `TestS7Exit` on 2026-12-26, section 4 |

The suite of `gateway` against the proxy, the third line of the exit in `08` §2.2, runs in the job `gateway-suite` on every commit and is no part of this package.

Four defects were planted before the merge, and the exit failed on each: no patch for the address that an enrolment gives; five attempts for the saga of the first tenant, with the late gateway, where each wait was an attempt then; a template that leaves out the name of the host; and a signing key that ends when the next one signs, on which `auth` issues no token at all.

## 2. What the runs showed

Unless a line says otherwise, the figures are those of `make s7-exit-host` on 2026-12-24, on the merged tree with the rows of S5 and S6a in `dev`: both tests side by side, race-built, in 39 minutes, with no skip and no race report. The target passed again on 2026-12-25 with the repairs of the strict review that were made until then, and without those that came later that day, which have their own tests, in 39 minutes, with no skip and no race report: the tenants were made 5 min 28 s and 7 min 56 s after the start of each test, five keys signed one after the other, and each of 2,013 writes of each kind arrived.

**The first tenant behind a real gateway.** The gateway found no file at its first starts and ended; the kernel rendered the first keys; the proxy, started seven times in all, then served them, and `auth-keys` published them within seconds. They sign 300 s later. The saga of `default` waits for the key that signs, looks every ten seconds, and made the tenant at its first attempt, 5 min 12 s after the start of the kernel. Where the gateway came two minutes after the kernel it was 7 min 26 s, at the first attempt too. The five attempts that the row ships are left for a store that does not answer. Before the merge each wait was an attempt: the same two sites had their tenant at the fifth attempt, after 5 min 32 s to 6 min 6 s, and at the sixth, after 15 min 59 s to 16 min 50 s, and the second one needed more attempts than the row ships (ADR-068 decision 39).

**The address of an enrolment** is the one that `prepare.sh` was given by `--edge-host` and `AIOPS_EDGE_PORT`, and the agent reaches the gateway, its token and its configuration there. This run gave the script the port and used no compose file, so it did not show that the port was missing in `.env`, by which the compose file publishes it. It is there since the strict review of 2026-12-24 (`TestPrepareKeepsThePortOfTheGateway`).

**The key turns and nothing is lost.** With `every` and `margin` at five minutes, the least that the row takes, five keys signed one after the other in half an hour. Each of 1,986 lines, spans, OTLP lines and OTLP numbers of an application on the host arrived through the agent, one of each a second, and each of 1,986 writes of a client that writes by itself. The write routes answered 9,750 requests with 200, and with 503 only the six that the exit itself has the stores refuse, one on each route, which all came again. A series of each scrape had a sample every minute. The first key stayed in the key set, because it had signed a service token of a year; the second left it 16 minutes after the switch.

**A new secret needs no restart.** ADR-001 decision 4 has the case and what it changed: `install.sh --re-enrol` restarts nothing any more.

**300 tokens a second.** On 2026-12-24 `make token-load` made 90,000 requests in five minutes, 300.0 a second, from 9,000 enrolled agents in turn, each request on a TLS connection of its own. It was run twice, an hour apart:

| | The run of the record | The run before it | Run 51674932631 of CI |
|---|---|---|---|
| Success rate | 100 %: 90,000 answers with a token | 100 %: 90,000 | 100 %: 90,000 |
| **p99**, from the time at which a request was due | **7.0 ms** | 9.9 ms | 44.3 ms |
| p50, p90, p99.9, the longest | 4.1 ms, 5.3 ms, 8.7 ms, 24 ms | 3.7 ms, 5.5 ms, 67 ms, 247 ms | 12.4 ms, 22.8 ms, 63 ms, 109 ms |
| Most at once | 7 | 49 | 28 |
| Load average of the host, before and after | 48 and 25 | 46 and 36 | 4.0 and 6.2 |

The run of CI is that of 2026-12-24 on the tree of the branch, 300.0 requests a second on a virtual machine of six processors and 15 GiB, with everything on it. The rest of this paragraph is of the two others. All of it ran on one Linux host: the proxy with two worker threads, the one kernel process in every role, PostgreSQL, and what makes the load. The host has 128 logical processors and 1 TiB of memory and was shared; the kernel process was held to 16 threads, and the files of PostgreSQL were in memory. So the figure says that neither the signature nor the two reads of a token request limit one process at this rate. It does not say what a disk or the machine of a customer gives, and the first condition on which ADR-002 is opened again is not met by it. There is no threshold before S9b.

## 3. Every decision of ADR-068

Each test of this table passed on the development host on 2026-12-24, on this code or on commits just before it that differ in test code alone, with the pinned proxy where one needs it. Those that the strict review added on that day and the next, in the rows 5, 27 and 28, passed on its commits. `TestThePinnedAgentOnEachAnswer`, `TestTheOracle` and `TestWholeInputSpaceValidates` need the pinned agent or the oracle, which `make collector-validate` and `make fleet-oracle` fetch, and run in the job `collector-validate`. All but `TestTheOracle` were run again for this report.

| Decision | Status | Evidence |
|---:|---|---|
| 1 | **met** | By reading: no client table, serve cache, table `rollout` or `limits` row |
| 2 | **met** | `TestNoRowOfATenantIsSeenByAnother`, `TestIdOtherThanSubIsRefusedBeforeAMint` |
| 3 | **met** | `TestNoSecretIsStored`, `TestTheKeysOfTheDatabaseHaveTheirConsumersAlone` |
| 4 | **met** | `TestVerifier`, `TestTheKeySetIsForEverybody`, `TestACredentialBringsItsPermission` |
| 5 | **met** since the strict review | `TestARerunAfterACrashCompletesTheSameAgent`, `TestEnrolmentOnDSN`, and `TestAMatchThatDoesNotHoldChangesNothing`: until then the third machine under one id changed the attributes of the first agent, and with them what that host runs |
| 6 | **met** | `TestThePrivilegedKeysHaveOneConsumer`, and the entry of `tokens` in `dist/dist.yaml` |
| 7 | **met** | `TestRenderNeedsNoDatabase`, `TestTheDefaultsShipFourSignals` |
| 8 | **met** | `TestDeafWaitsForMetricsQuery`, `TestATransitionIsEmittedOnce` |
| 9 | **met** | `TestGatewaySuite`, `TestNotReadyWithoutAListener` |
| 10 | **met** | `TestPublishedNeedsEveryReplica` |
| 11 | **met** | `TestRenderRefuses`, `TestGatewaySuite` |
| 12 | **met** | `TestANewKeyWorksInsideTenSeconds`, `TestTheComposeFileStartsTheProxyWithArgs`; the drain through five rotations in the exit |
| 13 | **met** | The first starts of the gateway in the exit, section 2 |
| 14 | **met** | `TestTheReadBackFindsWhatDidNotLand` |
| 15 | **met with a recorded exception** | `TestGoldens` for the gateway. That the stores of the compose file take as much is read in their configuration; no store has been sent a body of that size |
| 16 | **met** | `TestAHostBehindTheGateway/a_write_that_is_answered_503_comes_again`, on each of the six write routes |
| 17 | **met** | `TestGatewaySuite`, `TestGoldens`; the access log of the exit holds the group and the status |
| 18 | **met** | `TestAPlainKernelEdgeGetsNoRequest`, `TestTheNameOfKernelEdgeIsChecked`, `TestTheEdgeListenerSpeaksTLS` |
| 19 | **met** | `TestTheNextListenerFileBringsRenewedCertificates`, `TestAHostTrustsTheSiteOnce` |
| 20 | **met** | `TestConformance` of `fleet-composer`, `TestParseDocumentRefuses`, `TestTheBreakerIsPerTenant` |
| 21 | **met** | `TestFacts`, `TestTierOf`, `TestRenderReadsTheTierFromTheFactsOfTheHost` |
| 22 | **met** | `TestTheDirectoryOfTheAgentIsNotRead`, `TestNoSeriesOfTheAgentIsDropped`, `TestGoldens` of each template |
| 23 | **met with a recorded exception** | `TestGoldens`, `TestWholeInputSpaceValidates`. No Windows host has run the text; that is P2 |
| 24 | **met** | `TestThePinOfTheAgentIsThatOfTheRegister` |
| 25 | **met** | `TestRerunIsIdempotent`, `TestARotationUnderWayIsNamed`, `TestReEnrolRestartsNothing` |
| 26 | **met** | `TestUninstallRemovesOnlyWhatTheScriptWrote`, `TestAForeignConfigurationStays`, `TestAnEdgeThatDoesNotVerifyGetsNoToken` |
| 27 | **not run** | `TestOnlyTheGatewayReachesABackend` and the other cases of `test/deploy` read the files. The services were started together once, by the job `s7-exit` of run 51674932631: all but the metrics store stayed up, which never started, and the job ended before the first tenant (section 4). `aiopsctl dist use` writes the image into the `.env` of the compose file since the strict review, which the architecture asked for and this report had not listed as open: `TestDistUseMovesTheComposeFile`, `TestDistUseOfALayoutOnAComposeSite`, `TestDistUseThatIsInterrupted`, `TestDistUseWhoseSnapshotStays` |
| 28 | **met** | `TestCommandsMapToTheirCalls`, `TestTheFleetOnTheBinary`, `TestAFullDenylistSaysSo` |
| 29 | **met** | `TestWhatIsHeldIsBounded` |
| 30 | **met with a recorded exception** | `TestExternalNamespaceIsRecordedOnDSN`, `TestPurgeStepDeletesATenant`. The probe has passed the real gateway and has met recorders in place of the four stores |
| 31 | **met** | The register check of `tools/register` |
| 32 | **met** | The cap test of `tools/kernelcheck` |
| 33 | **met** | `TestAPollIsOneReadAndACompare`, `TestSweepsAtOnceSayATransitionOnce`, `TestEnrolmentsAtOnceMatch` |
| 34 | **met** | `TestResponseTable`, `TestThePinnedAgentOnEachAnswer`, `TestTheOracle` |
| 35 | **met** | `TestEachMethodHasItsPermission`, `TestARevocationEndsTheSecrets` |
| 36 | **met** | `TestTheFleetOnTheBinary`, `TestAListIsWholeAndPlain` |
| 37 | **met** | `TestADeafHostLapsesWithItsTelemetry`, `TestThePodsOfAClusterFollowTheSeries` |
| 38 | **met** | `TestAServiceTokenApprovesNothing`, `TestIdentityServiceTokenOnDSN` |
| 39 | **met** | `TestAiopsStack`, `TestAiopsStackOnTheBinary`, `TestTheFirstTenantBehindTheGateway` |

## 4. What only CI can show

The first run of CI on this code is 51674932631, of 2026-12-24, on the branch that joins S4a to S7. The host of section 1 has no container runtime, no virtual machine and no root, so the job `s7-exit` was the first to start the services together:

- **What it showed.** Seven of the nine services started from their pinned images and stayed up, and so did the gateway once the kernel had rendered its files, after four starts that found none. 61 of the 61 rows of `dev` were ACTIVE. The first keys were served, and the saga of `default` made its first attempt 5 min 1 s after they were published.
- **Where it stopped.** The metrics store never started: it opens `./metrics-activity.log` by default, in the directory of its image, where the user of the site may not write. The probe of `stack-provisioning` was answered 503 five times, and the tenant was not made. The file is below the data of the store now, in the compose file and in the server chart, which has the same configuration (`TestTheMetricsStoreWritesBelowItsData`).
- **What it did not reach**: the first tenant, the machine, the reading back and the dashboards. The dashboards are opened now also when the machine fails.

**The run of 2026-12-26** had the steps of the job `s7-exit` on a virtual machine of the maintainers with 8 processors, and passed in 13 minutes. A first try of that day showed what no run before it had reached, the pages in a browser. Two things failed, both of the dashboards that S8b brought:

- **No dashboard showed an incident or a change on its graphs.** The mark was on the dashboard server, and the query of the dashboards did not find it, for a reason of its tags. It does since then (ADR-053 decision 44), and `make dashboard-suite` asks as the dashboards do.
- **The case took each page of the kernel's own data for one that reads nothing**, since those queries go to the database and pass no gateway, where the recorder stands. It sees them at the dashboard server now.

`s7-exit-host` **passed** in the first run of CI, race-built on the same kind of runner as `token-load`, in 39 minutes, with no skip and no race report. The tenants were made 5 min 18 s and 7 min 59 s after the start of the kernel, each at the first attempt; the host was in `agent list` 8 s after `install.sh` started; five keys signed one after the other; and each of 1,990 lines, spans, OTLP lines and OTLP numbers of the application arrived, with each of 1,989 writes of the client that writes by itself. The six answers with 503 are those that the exit has the stores refuse.

`race-long` **failed**, in `cmd/aiopsctl/smokeboot`, whose cases share one PostgreSQL server behind the relay of the test. Six cases failed. Two compared an order of text (S4a exit report). `TestAuthOnDSN` and `TestARotationOnDSN`, of `auth` and its keys, read an `unexpected EOF` from the server: the relay closed each connection beyond 128, where the server takes 400. It passes on all of them now (`internal/container`). That the bound was reached in that run is inferred, as the relay logs nothing. The same may be behind `TestSignalsTwoReplicasOnDSN`, which waited for `the event of each group`, and `TestNotificationsPeerEndsWindowOnDSN`, but nothing in the log says so. The next run has to show the six pass together; if one of the last two fails again, it has a cause of its own.

`charts-install` **failed** in run 51736858251: Helm did not render the server chart with the values of the job. Behind that no pod of the kernel and none of the dashboards could start. The three causes are in ADR-005, decision 19. With them repaired **the job passed whole on a virtual machine of the maintainers, not in CI**: twice, each time on a new cluster, in 23.5 and 25.5 minutes on 8 processors, of which the build of the images took 13.5 and 15. In both runs, and in the one before them that found the causes:

- **The server chart** with the four stores, the gateway, the dashboards and the object store was ready within 2.6 minutes of `helm install`, and 59 of 59 rows of `self-host-full` were ACTIVE.
- **The first tenant** was made at the first attempt, five minutes after the first keys were served. For it the kernel asks each of the four stores through the gateway.
- **An upgrade** that starts the kernel again found its home and left the files of the gateway byte for byte. An uninstall kept the volume of the home.
- **The agent chart**, with the default features and a client that no site gave: its operator started the three collectors with their configuration, and an uninstall left the Secret of the client and the definition of the resource of the operator.

That run also read what ADR-068 had left to the first cluster: a replica served a new listener file 7 to 26 seconds after the kernel wrote the ConfigMap, in five readings on one node. No telemetry went through that gateway, since the two charts did not know each other; a cluster that enrols and ships is step 1 of leg A of S8b.

`token-load` **passed** (section 2), and so did `gateway-suite` and `collector-validate`. What is left:

| Job | What it shows first |
|---|---|
| `s7-exit` | **The `dev` compose, live**: that the metrics store starts too and the four stores answer the kernel; the first tenant there. **The machine**: `install.sh` as root under systemd, with the RPM from its upstream release, the journal, the watchdog timer, and the eBPF templates on a kernel with BTF. **The stores**: the four signals read back with their stamps as labels, a `host_id` of an SDK as it was sent, and what the eBPF child sets, which closes the host half of ADR-025. **The dashboards**: the health of the four data sources, the pages in a browser, their calls against ADR-053 and the versions of the four plugins. The lines behind the first tenant have never run, but for the judgement of the calls of the pages (`TestThePagesOfTheDashboardsAreJudged`), so the next run may fail for a reason of its own |
| `charts-install` | Nothing that the machine of the maintainers did not show, but on a runner of CI |

`make s7-exit-host` passed again on a development host on 2026-12-25, race-built, with no skip and no race report, on the tree with the repairs of that day. One is of S7: a sweep that comes before the provider of `metricsQuery` of the composition is `ACTIVE`, as at the start of a process, judges nobody, where an agent that ships on without a poll had lapsed for good (ADR-068, decision 8). No job of S7 takes the test release of the job `test-release`, so none waits for it.

If the runner gives no KVM the machine is emulated and slow, and where the eBPF components cannot run there, that point runs in a VM of the maintainers and this report says so (ADR-068).

## 5. What the host form does differently

- **The path of the secret.** The user of the exit may write nothing below `/etc`, and the served configuration names `/etc/aiops-agent/client_secret`. A relay between the agent and the gateway, on the fleet route alone, writes another path of the same length into the answer. Every other call of the agent goes to the gateway itself.
- **systemd and the package manager** are stubs: the test unpacks the real package and starts the agent with the environment and the arguments that the unit gives it. The agent polls each 10 s, where a host polls each minute.
- **The certificate of the kernel** is for the loopback address, from an authority of the test.

## 6. What stays open after S7

- **The service tokens of a tenant that is purged** go on at the gateway until their `exp`, where nobody revoked them before. No path of S7 purges a tenant; S4b, which brings one, has to put them on the denylist first (ADR-068, as built).
- **The denylist holds 6,000 service tokens, of all tenants** (ADR-002 decision 3). A bound for each tenant is due before there is a second one (S4b, S9b).
- **ADR-025** closes for hosts with the job `s7-exit` and for the chart at S8b.
- **The browser of X7** is the Chromium of the runner image, at whatever version that has, which the case logs. The register pins the other programs of CI, and a pinned browser is a new component with a licence to read, so that is for the owner to decide.
- **The chart, the mirror and `self-host-full` with the stack** are S8b, for which both charts install on a cluster now (section 4), and the revisions of a pipeline with them.
