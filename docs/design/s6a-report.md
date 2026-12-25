# S6a exit report

- Date: 2026-12-24.
- For: the project owner.
- Status: **S6a is built. Its exit passes with a kernel on the host, on a development host and in CI, and with a kernel in a container of Docker, in CI. On the rootless Podman of the pinned Fedora machine it has passed on a virtual machine of the maintainers and not in CI yet** (section 1). S6a closes once the hosted run on the merged commit passes and the review of the step has no open finding.
- Sources: [`ADR-067`](../adr/ADR-067-s6a-scope.md), decisions 1 to 22 with its dated notes; the S6a row of [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.2; [`ADR-044`](../adr/ADR-044-builder.md), the additions on S6a; `test/contrib`; the tests that sections 2 and 3 name.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different; **not run**, where the test is written and no run has given its result.

## 1. The exit

`make s6a-exit` runs one list of steps three times on one build: with a kernel as a process of the host (`TestS6aExitOnTheHost`), with a kernel in a container of Docker, and with one on the rootless Podman of the pinned Fedora machine (`TestS6aExit`). The images `aiops` and `aiops-contrib` are built as the release pipeline builds them, both in one step from the served modules with a throwaway release key, and the servers are those of the images. The profile is `self-host-full`, which names no identity issuer.

The run on the host passed whole on 2026-12-24, on a shared Linux host, in 23 minutes, of which 22 are the two builds with every suite of their plugins on PostgreSQL 16 and an S3-compatible store. The test was race-built and nothing skipped; there was no race report. It ran as the command of `make s6a-exit-host` with the modules of the toolchain from a prepared cache, and not as the make target, which fetches them. It passed again in the same form on the tree that has the exits of S5, S6a and S7 merged, in 22 minutes, with the same images built anew, and on 2026-12-25 with the repairs of the strict review that were made until then, in 22 minutes, with no skip and no race report. Repairs that came later that day, of the operations library among them, have their own tests and have not been through the exit. The run in a container of Docker passed whole in CI on 2026-12-24, in run 51674932631 and in 75 s behind the build of the images, and the one on Podman ended there before its first step.

| Step | What it holds | On the host | In a container |
|---|---|---|---|
| X1 | `aiops-contrib` is built by the builder from `dist/contrib.yaml`. Its signed manifest is that of `aiops` with one plugin more: each binding, the required set, the definitions and the pins are unchanged, and neither accepts a licence | **met** | **met** on Docker, and on Podman (below) |
| X2 | `self-host-full` boots on both, with the same rows, each ACTIVE, and the row of `contrib/blob-dir` is there and disabled | **met** | **met** on Docker, and on Podman (below) |
| X3 | The T3 of `aiops`, the boot of the shipped `dev`, passes on both | **met** | **met** on Docker, and on Podman (below). It boots the image, on the network of the host |
| X4 | `contrib/blob-dir` takes the place of `blob-s3` in the running process, and `blob-s3` that of `contrib/blob-dir`. Each way is rejected while the store that leaves holds an object, and changes nothing then | **met** | **met** on Docker, and on Podman (below) |
| X5 | An index is composed, signed and published, a pack is found in it, by `aiopsctl` and by the search of the plugin manager, and installed by id and version into the running process | **met** | **met** on Docker, and on Podman (below) |
| X6 | A document that another key signed, one with a lower serial and one past its end are refused, by `aiopsctl` and by the plugin manager. Of the first the refusal says that nothing reads it | **met** | **met** on Docker, and on Podman (below). That no byte reaches the parser is `TestSearchVerifiesBeforeItParses` |
| Audit | Each operation of X4 and X5 has one row on the chain of the platform, with its outcome, by the site operator | **met** | **met** on Docker, and on Podman (below) |

**The site operator** (ADR-067, "Exit, made checkable"), in the same process, with no `identity-oidc` row enabled:

| What it holds | On the host | In a container |
|---|---|---|
| The outcomes of ADR-062 decision 11 that a process of a release gives: `passed` with the change shown, and with a later layer over it; `rejected` (X4); `rolled back` of a generation that restarts the listener which carries the request; a refusal before an id, by a rule and by the verifier; `restart-required`; `not-running` | **met with a recorded exception**: the outcomes that need a lost connection, a full queue, a second submission or a wait that elapsed are held against a process that a test scripts, in `plugins/operations/internal/operations` | **met** on Docker, and on Podman (below) |
| A request with no token, with a token of another key, of another audience, past its time and with `alg: none`, each 401, and nothing written | **met** | **met** on Docker, and on Podman (below) |
| The token of the site operator on `/v1/admin/bindings`, on `/v1/admin/platform-users` and on the approvals, each refused, and no decision recorded | **met with a recorded exception**: the approvals are on the public listener, for which the token is not made, so the refusal there is that of a token of another listener. That the caller itself approves nothing is `TestTheSiteOperatorApprovesNothing` | **met** on Docker, and on Podman (below) |
| Another process on the port of the kernel is not taken for it, and is sent nothing | **met** | **met** on Docker, and on Podman (below) |
| `operator/` removed: the next command makes another pair, and the one before is refused | **met** | **met** on Docker, and on Podman (below) |
| No Unix socket on which the server listens | **met**, read from the sockets that the process holds; `TestNoRowListensOnAUnixSocket` reads the release | **met** on Docker, and on Podman (below) |
| A purge is refused, since the site has nobody who approves it | **met** | **met** on Docker, and on Podman (below) |

**The runs of CI.** Run 51674932631 of 2026-12-24, on the tree of the branch and before the merge, built the images on a hosted runner and passed the exit on the host in 26 min 14 s, builds included, and with a kernel in a container of Docker in 77 s, on the same images, with no skip and no race report. The run on Podman was killed by the kernel of its machine before the first step: the test, race-built, had the whole layout of both releases in memory, each with the image of the builder and its toolchain, and took 9.5 GB for it when it was measured afterwards. It pushes the image of the server alone now, which takes 1.6 GB of the 6 GiB of the machine. Run 51736858251 of 2026-12-25 passed the exit on the host and on Docker again, and on Podman every step but the one of the site operator, which counted a Unix socket of the port forwarder of Podman among those of the server. The test knows that socket now.

**The run on Podman, 2026-12-25.** This was a run on a virtual machine of the maintainers, set up as the job is, and not a run of CI. On the tree with the repairs of that day `make s6a-exit-host` built the images and passed in 27 min 24 s, and `make s6a-exit-podman` passed whole on those images in 4 min 17 s, of which the test took 118 s: X1 to X6, the audit and the site operator, with a kernel in a container of rootless Podman 6.1.3 on Fedora 45 under KVM, with no skip and no race report. `make s6a-exit-docker` was not run there. The internal listener of that container is `%self` and not the name on the routed network: the port forwarder of rootless Podman dials an address of any network of the container, so the name was reached by chance alone. An instance that dials the listener is cut off before a byte, where on Docker it is refused (ADR-047, the note of 2026-12-25 on decision 32).

What the run on the host cannot show, and the one on Docker has: that the kernel does with a home that is read-only but for the mounts of decision 2, that its internal listener is on the routed network alone and reaches `aiopsctl` through the published port, and that an image starts as it is.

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
| 2 | **met with a recorded exception** | `TestTheManagerOfTheProcessMakesTheChange`, `TestPluginOperationsOnDSN`, X4 and X5. The mounts of a container: X4 and X5 on Docker, in CI |
| 3 | **met** | `TestSecondWriterFailsNamingTheHolder` for a write of the library, which the manager calls too, and `TestPurgeAsksTheManagerOnce` for a purge in the process of the manager |
| 4 | **met** since the strict review of 2026-12-24 | `TestInstallBesideAProcess`, `TestInstallByIndexBesideAProcess`, `TestTheLibraryPullsThroughTheDialerWithNoCredential`, and `TestAPullHoldsUpNoOtherOperation`: until then a registry that answered without end held the write lock of the site |
| 5 | **met** | `TestTheManagerStopsNoUnit`, `TestAiopsctlStopsTheUnit` |
| 6 | **met** | `TestManagerCannotDisableItself`, the refusals of `TestEnableOutcomesOnARunningProcess` |
| 7, 8 | **met** | `TestEveryOperationIsAudited`, `TestPluginOperationsOnDSN`, the audit step of the exit. That an operation ends with its caller until it has an id, and goes on from then: O5 of the suite of `pluginmanager` |
| 9, 10 | **met with a recorded exception** | Section 1; `TestTheGateHoldsBeforeTheTenantIsMade`, by which the rows of the process are asked on `http/request` before the first tenant is made, as none was until the strict review; `TestTheTokenOfTheSiteOperator`, `TestTheKeyIsReadAtEachRequest`, `TestTheInternalListenerSpeaksTLS`, `TestEnableOutcomesOnARunningProcess`. In a container of Docker: section 1; of Podman: section 1, on a machine of the maintainers |
| 11 | **met** | `reload-socket`, its vet entries and its wire are gone; `TestNoRowListensOnAUnixSocket` |
| 12 | **met** | The purge of the exit; `TestAPurgeNeedsAnIssuer`, `TestAUsedApprovalStaysUsedOnDSN`. That a purge goes on when its caller leaves: O9 of the suite of `pluginmanager` |
| 13 to 16 | **met** | The cases of `plugins/operations/internal/index` and `test/index`; `TestARegistryThatDripsStopsNoIndex`, `TestASearchKeepsTheSnapshotOfAnOperation` |
| 17 to 19 | **met** | `TestReadTrustIndexes`, `TestTrustVerdicts`, `TestCheck5DeniesAnIdItsIndexMayNotList`, `TestCheck5DeniesAMissingRequiredAttestation` |
| 20 | **met** | `TestTheReleaseKeySignsContribPacks` |
| 21 | **met** | X1; `TestReleaseBuildTakesContribModules`, `TestContribModuleMayNotRaiseAPin`, `TestSiteBuildStillRefusesTheContribOwner` |
| 22 | **met with a recorded exception** | The inventory gives the fiber and a count of its activations in place of `epoch`, as decided: `TestActivationsCountEachRestart` |

## 4. What CI has shown and has not

The first run of CI on this code is 51674932631, of 2026-12-24, on the branch that joins S4a to S7. The run on the merged commit has to show again what passed, and what did not:

| What | What the run showed |
|---|---|
| The job `s6a-exit` | **Passed** on the host and on Docker. Podman: section 1, not in CI yet |
| Its time | 33 minutes of the 240, without the steps on Podman |
| `s2a-exit`, `s2a-exit-local`, `s2b-exit` | Their kernels took plugin operations over the published listener. Both paths of `s2a-exit` **passed**. `s2b-exit` passed each step from the proxy to D2, and failed in the last one, `keys`: it met the key pair of the site operator in the home of the site, which `aiopsctl` keeps there since S6a and the step did not know |
| `s3-exit` | X2 **passed**, and of X6 the pack and the remote plugin. X3 and X4 failed at the live swap of the provider of `events`: it restarts what the plugin operation itself runs on, the operation was cancelled by that, and `aiopsctl` was told that it failed. X7 and the ledger of X6 failed on the site that this left. That is a fault of the way over the listener, which S6A-10 brought |
| `systemd-units` | Did not come to its machine: the release that it builds first failed in a suite of `storm-mode` |
| `remote-runtime` | The cases of the unit **passed** on Docker over the new route. The job failed in `TestRemoteEgress`, whose two containers ran on one image, which no runtime can start (S5 exit report, section 5) |
| `contrib` | **Passed**, in 2 minutes |
| The compose file and the server chart of `self-host-full` | Tests read them. No container was started from the compose file, and the jobs of the charts ended before their first case, on the directory of the archives, which the Makefile left at the root of the file system |

What failed in that run is repaired on the branch, on 2026-12-25 (S4a exit report, section 4). The fault of the way over the listener was that the route wrote the end of its own request as the failure of the operation, which had passed; the connection is cut now, and `aiopsctl` asks for the operation by its id (`TestAnOperationOutlivesTheRowsOfItsRoute`; ADR-067, decision 10). `TestS6aExitOnTheHost` passed again on a development host with it, race-built. `s6a-exit` goes on building its two images itself, since the one build of both is what it shows first; the seven jobs that take the test release from `test-release` (ADR-064, the note of 2026-12-25) are not among those of S6a. Of the containers, those of Docker passed again in run 51736858251, and those of Podman on a virtual machine of the maintainers (section 1). There `make systemd-units` passed too, all nine cases (S2b exit report, section 5). It had found that an install through the plugin manager left the instance of a remote plugin with no SELinux label until `plugin start`; `aiopsctl` writes it after the install now (ADR-067, decision 5; `TestAiopsctlLabelsWhatTheManagerInstalled`).

## 5. What stays open after S6a

- **For S6b**: cohort update, quarantine, exemptions by version, scope rollback and the platform tables of the manager.
- **For S4b**: `--tenant` of `list`, `enable` and `disable`.
- **For S8b**: the connector scenario that the index checks name as not evaluated, and `aiops-datasources` with `aiops-pillars-mvp` in `self-host-full`.
- **The caps of S6a are provisional**, as those of S5 are.
- **ADR-050** is due before the first external pull request is merged, `contrib/` included. Until then `contrib/` holds the project's own code alone.
