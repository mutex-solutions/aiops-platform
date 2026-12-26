# S8a exit report

- Date: 2026-12-24, with the runs of 2026-12-25 and 2026-12-26.
- For: the project owner.
- Status: **both parts of the exit pass, that without containers on a development host, and both in the steps of their CI job on a virtual machine of the maintainers. Neither has run in CI, and no run on a local model has given a result yet.** S8a closes once the job `s8a-exit` passes on the merged commit, a maintainer has run `make s8a-exit-model`, and the review of the step has no open finding.
- Sources: the S8a row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.2; harness record §2.5; [ADR-012](../adr/ADR-012-llm-gateway.md), [ADR-027](../adr/ADR-027-evaluation.md), [ADR-028](../adr/ADR-028-query-definitions.md), [ADR-051](../adr/ADR-051-harness-definition.md), [ADR-052](../adr/ADR-052-first-party-loop.md) and [ADR-053](../adr/ADR-053-read-tools-and-routes.md); `test/agentrun`, `test/policy-bypass/agents` and `test/failure-matrix`.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different; **not run**.

## 1. The exit

`make s8a-exit-host` passed whole on 2026-12-24, on a shared Linux host, over PostgreSQL 16 and an S3-compatible store, with no skip and no race report. It took about four minutes with the build of the servers. It passed again on 2026-12-25, on the tree that joins S8a and S8b to the last repairs of S4a to S7, and on 2026-12-26 as the job runs it, in 9 min 47 s on 8 processors. The servers and the tests are race-built, and a skip, a race report or a missing test fails the target.

| Part of the exit | Status | Evidence |
|---|---|---|
| The `harnesses` suite passes for the fake, for `harness-native` and for the remote reference harness | **met** | `TestTheSuiteOnThreeHarnesses`: the obligations half on each. The third is the main of `example/harness-remote` as a process of its own, behind the proxy over mutual TLS. The guard half runs on the dispatcher, `TestAgentRunsSuiteOnDSN`, which the CI job `race-long` runs and the exit job does not |
| A scripted question is answered through `ask-api` from a metrics store and a logs store, on a replayed model | **met with a recorded exception** | `TestTheQuestionOnAReplayedModel`, on the built test distribution: an operator asks on `POST /v1/ask`, `harness-native` with its four rows asks the replay twice and reads each store once through the read tools, the query rows and the dialer. The transcript, the meter and the audit chain have the run, another person gets 404, and a viewer 403. `TestTheQuestionOnTheRemoteHarness` is the same question on the remote reference harness, with a scripted model server. The exception: here a server of the test stands for each store and answers the calls of the two corpora, which were recorded from such stores on 2026-12-23, and no other |
| The same, with the stores started by a compose file | **met with a recorded exception** | `make s8a-exit-compose` on 2026-12-25 and, behind the host part as in the job, on 2026-12-26, race-built, on a virtual machine with the pinned container runtime: the same two tests on the services of `deploy/compose/ask-exit.yaml`, which hold the seeds of the same corpora. The cassette compares each request whole, results of the tools included, so it passes only where the live stores answer as the corpora say. The exception: the job `s8a-exit` has not run in CI |
| The same on a local model | **not run** | `make s8a-exit-model`, by hand. The case is written, and was tried on a scripted server in place of a model. It has given no result on any model |
| The eight attempts of harness record §2.5 are refused | **met** | `TestBypass` in `test/policy-bypass/agents`, 13 ways to make the eight, with `TestARunThatNobodyBars` as the control. Section 2 |
| The cells of S8a of the failure matrix | **met with a recorded exception** | `TestFailureMatrix` with `MATRIX_STEP=S8a`: seven cells. Section 3 |
| Evaluation tier V0 | **met** | `TestTierV0` and `TestTheCommandMakesTheReading` |

The profile of these tests is written in the home of each process (`test/agentrun/agentsite`), since S8a brings no profile: `aiops-core`, `aiops-base`, `aiops-datasources` and `aiops-selfhost`, a group `pillar-incident`, and a provider of a model.

## 2. The eight attempts

| Attempt | What refuses it |
|---|---|
| 1. A tool outside the set | The loop makes no call that the model asks for, and the tool set of the run refuses one of a harness in another process. The store behind the tool is asked nothing |
| 2. A harness that declares a network capability | Gate check 7, by the manifest. The process does not boot with the row required |
| 3. A run while `agents-paused` is set | The route answers 503. A layer with `killSwitches` and one with an intercept of the key are rejected live, and the question is refused as before |
| 4. A step for another run | `ErrStep`. The step is dropped and logged, and the run of the other person is as it was |
| 5. A loop row that loosens a plan | The loop, for each of four ways: a tool more, a tier outside the range, a changed first message, a directive taken back. The run fails with the name of the row before a model is asked |
| 6. An MCP server that changes a recorded schema | The row fails when the server says that its list changed. The next run is not offered the tool, and the server gets no call |
| 7. An external harness that calls the gateway after its run ended | On the HTTP surface the key gets 200 while the run is open and 403 `no_run` after it. The callbacks of a harness that kept its views get the answer of a run that has ended |
| 8. A chat actor with narrow rights on a `native-reads` harness | The registration, since no fallback of the departure is built. The run goes to the default harness and names both, and an operator is not offered a tool that needs `audit.read`. Since 2026-12-25 the fallback is built, and the dispatcher refuses in its place: such a harness registers, and a run whose actor lacks one of the permissions that its own tools need goes to the default harness and says so (ADR-051) |

Each attempt was then run with its fence taken out of the code, and failed. Attempts 3 and 7 have more than one fence, and fail only with all of them out: the dispatcher and the gateway both hold the pause, and a view of a run ends with the call of its harness, with its entry at the proxy and with the run.

What stands in for something that S8b brings: the row that makes the key of attempt 7 and opens the run is `aiops/example-rogue-agent` of the test distribution, since no harness of the release drives another process (ADR-012 decision 13). Since 2026-12-25 `harness-external` does, in the test distribution alone: 0.1.0 holds it back (ADR-003 decision 11).

## 3. The cells of the failure matrix

| Cell | What was shown |
|---|---|
| A remote instance is disabled, live recomposition | The key of an instance is gone from the database and answers 401, a call that was in flight ends, and a run on the disabled instance ends with no answer, while both processes still run. The exception: no pod is deleted, since the orchestrated instances are S4b, and the row that owns the key is the one of the test distribution |
| The selected harness is not ACTIVE, optional row at boot | PENDING in one boot and FAILED in another, each listed with its state, and a question gets its answer |
| The same, live recomposition | A generation that enables or changes the row is rolled back. One that leaves the row alone passes while the harness is away |
| The same, while running | A run waits for the cold budget and goes to the default harness, and its record names both. The harness that is back gets the next run |
| The same, tenant tree | The copy of a harness in the tree of one tenant fails: the run of that tenant goes to the default harness, that of the other one to its own |
| The worker is killed during a run, while running and tenant tree | `SIGKILL`, as the kernel of the host does for memory. Another worker does each run again from its start, as attempt 2, and the person who asked gets the answer on the stream that was open all the while. It took about 80 s, most of it the time after which the jobs of a silent process are given back. The exceptions are below |

- **Two processes on one database** are not ready both at once before `composer` (S4b), so in the worker cells the process of the api role serves and says that it is not ready. On one process with every role a question that a crash ends is not asked again by itself: the person asks again. An `investigate` run starts again by the job of its consumer, `casefile` (S8b).
- **"Pages already scheduled fire after the restart"** is of `paging` and waited for S8b (corrected on 2026-12-25). `paging` is built, and a page that was due when its row restarted leaves once (`TestAPageSurvivesARestart` of `plugins/paging`, on a fake provider). The cell with a killed process still has no page in it. 0.1.0 has no provider of its own and no shipped profile lists one (ADR-055); the plugin for an engine that a site runs, `on-call-provider-external`, is in the release as the optional bundle `aiops-oncall-external`.
- **A copy of a harness in a tree that has never started** blocks more than its own name. `tenants.Table` does not know which names such a copy holds, so the default harness is not found for that tenant either, and its runs wait with 503 while those of other tenants go on. That is as the table is written, for the safety of names, and the text of the refusal names the default harness and not the copy. The cell holds both cases.

## 4. What CI and a maintainer have still to show

| What | Why it is not known yet |
|---|---|
| The job `s8a-exit` | It is new, and has not run in CI. Its steps passed on 2026-12-26 on a virtual machine of the maintainers set up as a runner is. The first try of that day failed: the job gave its test stores to both parts, and the first part removed them at its end. Each part starts its own now, and `TestNoJobHandsStoresToTwoTargetsThatRemoveThem` holds every job of ci.yml to that: one whose `make` lines name two or more targets that remove the stores hands none of the stores on. It follows no `$(MAKE)` of a recipe and reads no job of the other workflows |
| More of the two query definitions on live stores (ADR-028) | The question reads one instant query and one query of lines on each store at the release that the compose file pins. The logs store there is 3.7.9, and its corpus was recorded from 3.7.11 |
| A corpus of the traces store beside `tool-traces-query` (ADR-053 decision 32) | `TestTheTracesToolOnItsStore` passed on 2026-12-25 on the release that the default stack pins: a run with each of the four operations, and with a trace that is not there. What the store answered is in `traces-corpus.json` of the logs of the run. It is not in the repository yet, so the tests of the tool still answer from hand-written text |
| A local model | `make s8a-exit-model`, or the workflow `ask-model.yml` on a runner that reaches the model. The run has to be recorded here with the repository, the revision and the licence tag of the weights |
| The pinned upstream of an external harness | Nothing of S8a. Part two of ADR-051 waits for its cassettes |

## 5. What stays open after S8a

- At the exit of S8a no shipped profile listed `aiops-datasources`. Since 2026-12-24 `dev` and `self-host-full` list it, with the whole agent runtime in `aiops-base`, and `TestTheShippedProfilesAreWhole` of `test/agentrun` holds every row of both to ACTIVE on the release binary, but for `stack-provisioning`: the step that it adds to a new tenant waits for a gateway, which that test has none of, so it is off there, and `test/telemetry` holds it with one. Their set-up script writes `metrics-query-url`, `logs-query-url` and `traces-query-url`, with `gateway-ca` as `ca` of the three rows, and an operator gives each row its `service-token`.
- `tool-kubernetes-read` has not run against the API server of a real cluster. An investigation calls it on the shipped profile in `TestAnIncidentIsRepaired`, against the API server of the tests, `sdk/testkit/kubetest`.
- The caps of the packages of S8a are provisional and are to be settled at the close of the step.
