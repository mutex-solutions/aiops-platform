# S6a exit report

- Date: 2026-12-24.
- For: the project owner.
- Status: **S6a is built. Its exit passes with a kernel on the host, on a development host. With a kernel in a container, on Docker and on Podman, it has not been run anywhere:** the development host has no container runtime, so those two runs are for CI. Section 4 lists what CI has still to show. S6a closes once the hosted run on the merged commit passes and the review of the step has no open finding.
- Sources: [`ADR-067`](../adr/ADR-067-s6a-scope.md), decisions 1 to 22 with its dated notes; the S6a row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.2; [`ADR-044`](../adr/ADR-044-builder.md), the additions on S6a; `test/contrib`; the tests that sections 2 and 3 name.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different; **not run**, where the test is written and no run has given its result.

## 1. The exit

`make s6a-exit` runs one list of steps three times on one build: with a kernel as a process of the host (`TestS6aExitOnTheHost`), with a kernel in a container of Docker, and with one on the rootless Podman of the pinned Fedora machine (`TestS6aExit`). The images `aiops` and `aiops-contrib` are built as the release pipeline builds them, both in one step from the served modules with a throwaway release key, and the servers are those of the images. The profile is `self-host-full`, which names no identity issuer.

The run on the host passed whole on 2026-12-24, on a shared Linux host, in 23 minutes, of which 22 are the two builds with every suite of their plugins on PostgreSQL 16 and an S3-compatible store. The test was race-built and nothing skipped; there was no race report. It ran as the command of `make s6a-exit-host` with the modules of the toolchain from a prepared cache, and not as the make target, which fetches them. It passed again in the same form on the tree that has the exits of S5, S6a and S7 merged, in 22 minutes, with the same images built anew, and on 2026-12-25 with the repairs of the strict review, in 22 minutes, with no skip and no race report. The two runs in a container have no result, and the column below says so.

| Step | What it holds | On the host | In a container |
|---|---|---|---|
| X1 | `aiops-contrib` is built by the builder from `dist/contrib.yaml`. Its signed manifest is that of `aiops` with one plugin more: each binding, the required set, the definitions and the pins are unchanged, and neither accepts a licence | **met** | **not run** |
| X2 | `self-host-full` boots on both, with the same rows, each ACTIVE, and the row of `contrib/blob-dir` is there and disabled | **met** | **not run** |
| X3 | The T3 of `aiops`, the boot of the shipped `dev`, passes on both | **met** | **not run**. It boots the image, on the network of the host |
| X4 | `contrib/blob-dir` takes the place of `blob-s3` in the running process, and `blob-s3` that of `contrib/blob-dir`. Each way is rejected while the store that leaves holds an object, and changes nothing then | **met** | **not run** |
| X5 | An index is composed, signed and published, a pack is found in it, by `aiopsctl` and by the search of the plugin manager, and installed by id and version into the running process | **met** | **not run** |
| X6 | A document that another key signed, one with a lower serial and one past its end are refused, by `aiopsctl` and by the plugin manager. Of the first the refusal says that nothing reads it | **met** | **not run**. That no byte reaches the parser is `TestSearchVerifiesBeforeItParses` |
| Audit | Each operation of X4 and X5 has one row on the chain of the platform, with its outcome, by the site operator | **met** | **not run** |

**The site operator** (ADR-067, "Exit, made checkable"), in the same process, with no `identity-oidc` row enabled:

| What it holds | On the host | In a container |
|---|---|---|
| The outcomes of ADR-062 decision 11 that a process of a release gives: `passed` with the change shown, and with a later layer over it; `rejected` (X4); `rolled back` of a generation that restarts the listener which carries the request; a refusal before an id, by a rule and by the verifier; `restart-required`; `not-running` | **met with a recorded exception**: the outcomes that need a lost connection, a full queue, a second submission or a wait that elapsed are held against a process that a test scripts, in `plugins/operations/internal/operations` | **not run** |
| A request with no token, with a token of another key, of another audience, past its time and with `alg: none`, each 401, and nothing written | **met** | **not run** |
| The token of the site operator on `/v1/admin/bindings`, on `/v1/admin/platform-users` and on the approvals, each refused, and no decision recorded | **met with a recorded exception**: the approvals are on the public listener, for which the token is not made, so the refusal there is that of a token of another listener. That the caller itself approves nothing is `TestTheSiteOperatorApprovesNothing` | **not run** |
| Another process on the port of the kernel is not taken for it, and is sent nothing | **met** | **not run** |
| `operator/` removed: the next command makes another pair, and the one before is refused | **met** | **not run** |
| No Unix socket on which the server listens | **met**, read from the sockets that the process holds; `TestNoRowListensOnAUnixSocket` reads the release | **not run** |
| A purge is refused, since the site has nobody who approves it | **met** | **not run** |

What the run on the host cannot show: that the kernel does with a home that is read-only but for the mounts of decision 2, that its internal listener is on the routed network alone and reaches `aiopsctl` through the published port, and that an image starts as it is. The container path of the test itself was exercised on the development host against a stand-in for the runtime, a script that unpacks the image from the registry and runs its program as a process. Every step passed there but the one on Unix sockets, which reads the network of the container, and the stand-in has none of its own; it listed those of the other programs of the host. The start of the stores is not part of it. That says that the test calls a runtime as it means to, and nothing about a runtime.

## 2. The wiring

| What | Status | Evidence |
|---|---|---|
| `contrib/`, its first module and `aiops-contrib` | **met** | `make contrib`: `TestPluginCheckOnEveryContribPlugin`, `TestEveryContribRowIsDisabledAndNoneIsNeeded`, `TestOnlyTheTwoBundlesDiffer`; `TestSelfHostFullBootsAlikeOnBothImagesOnDSN` in `infra-suites`; `TestARowKeepsItsObjectInTheDirectoryOnDSN`, a row of another plugin that keeps its object through `contrib/blob-dir` |
| `self-host-full` in its first form | **met with a recorded exception** | Its dumps are goldens of `cmd/aiopsctl`. It lists what the release has: `aiops-core`, `aiops-base`, `aiops-stack`, `agent-base` and `aiops-selfhost`. `aiops-datasources` and `aiops-pillars-mvp` follow with `casefile` |
| `aiopsctl` reaches the kernel of the compose file of `self-host-full` | **met** in the file, **not run** | `TestAiopsctlReachesTheKernelOfTheContainer`, `TestTheKernelPatchOpensTheListeners`. The file published no internal listener and mounted only `run/` to be written; it is now as that of `dev` |
| The server chart asks the kernel over TLS whether it is ready | **met** in the rendered chart, **not run** on a cluster | `TestTheChartAsksTheKernelOverTLS`. The probe asked in clear text, which no listener of a kernel answers since S6A-10 |
| The index repository | **met** | `TestTheSkeletonRunsAnIndex`, `TestPullRequestChecks`, `TestReleaseWritesCompat`, `TestTheReleaseKeySignsContribPacks` |

## 3. Every decision of ADR-067

| Decision | Status | Evidence |
|---:|---|---|
| 1 | **met** | `operations` is in `aiops-selfhost` and the other three rows in `aiops-core`; the goldens of the profiles |
| 2 | **met with a recorded exception** | `TestTheManagerOfTheProcessMakesTheChange`, `TestPluginOperationsOnDSN`, X4 and X5. The mounts of a container: **not run** |
| 3 | **met** | `TestSecondWriterFailsNamingTheHolder` for a write of the library, which the manager calls too, and `TestPurgeAsksTheManagerOnce` for a purge in the process of the manager |
| 4 | **met** since the strict review of 2026-12-24 | `TestInstallBesideAProcess`, `TestInstallByIndexBesideAProcess`, `TestTheLibraryPullsThroughTheDialerWithNoCredential`, and `TestAPullHoldsUpNoOtherOperation`: until then a registry that answered without end held the write lock of the site |
| 5 | **met** | `TestTheManagerStopsNoUnit`, `TestAiopsctlStopsTheUnit` |
| 6 | **met** | `TestManagerCannotDisableItself`, the refusals of `TestEnableOutcomesOnARunningProcess` |
| 7, 8 | **met** | `TestEveryOperationIsAudited`, `TestPluginOperationsOnDSN`, the audit step of the exit. That an operation ends with its caller until it has an id, and goes on from then: O5 of the suite of `pluginmanager` |
| 9, 10 | **met with a recorded exception** | Section 1; `TestTheGateHoldsBeforeTheTenantIsMade`, by which the rows of the process are asked on `http/request` before the first tenant is made, as none was until the strict review; `TestTheTokenOfTheSiteOperator`, `TestTheKeyIsReadAtEachRequest`, `TestTheInternalListenerSpeaksTLS`, `TestEnableOutcomesOnARunningProcess`. In a container: **not run** |
| 11 | **met** | `reload-socket`, its vet entries and its wire are gone; `TestNoRowListensOnAUnixSocket` |
| 12 | **met** | The purge of the exit; `TestAPurgeNeedsAnIssuer`, `TestAUsedApprovalStaysUsedOnDSN` |
| 13 to 16 | **met** | The cases of `plugins/operations/internal/index` and `test/index`; `TestARegistryThatDripsStopsNoIndex`, `TestASearchKeepsTheSnapshotOfAnOperation` |
| 17 to 19 | **met** | `TestReadTrustIndexes`, `TestTrustVerdicts`, `TestCheck5DeniesAnIdItsIndexMayNotList`, `TestCheck5DeniesAMissingRequiredAttestation` |
| 20 | **met** | `TestTheReleaseKeySignsContribPacks` |
| 21 | **met** | X1; `TestReleaseBuildTakesContribModules`, `TestContribModuleMayNotRaiseAPin`, `TestSiteBuildStillRefusesTheContribOwner` |
| 22 | **met with a recorded exception** | The inventory gives the fiber and a count of its activations in place of `epoch`, as decided: `TestActivationsCountEachRestart` |

## 4. What CI has not shown

This code has never been on a hosted runner. The hosted run on the merged commit has to show:

| What | Why it is not known yet |
|---|---|
| The job `s6a-exit`, with a kernel in a container of Docker and of Podman | Neither run has been made. The development host lets nobody start a container, and the machine of the Podman run needs QEMU |
| Its time | The build and the run on the host took 23 minutes, and 14 on another run without the race detector, on a host that is faster than a runner. The job has 240 minutes |
| `s2a-exit`, `s2a-exit-local`, `s2b-exit`, `s3-exit` | Their kernels take plugin operations over the published listener since S6A-10. They need a container runtime and were not run |
| `systemd-units` and `remote-runtime` | The cases of the unit moved to the same route. The recipe of `systemd-units` shares its machine with the new target; its commands are the same as before, compared by a dry run |
| `contrib` | Its make target passed on the development host, and the job has never run |
| The compose file and the server chart of `self-host-full` | Tests read them. No container and no pod was started from either |

## 5. What stays open after S6a

- **For S6b**: cohort update, quarantine, exemptions by version, scope rollback and the platform tables of the manager.
- **For S4b**: `--tenant` of `list`, `enable` and `disable`.
- **For S8b**: the connector scenario that the index checks name as not evaluated, and `aiops-datasources` with `aiops-pillars-mvp` in `self-host-full`.
- **The caps of S6a are provisional**, as those of S5 are.
- **ADR-050** is due before the first external pull request is merged, `contrib/` included. Until then `contrib/` holds the project's own code alone.
