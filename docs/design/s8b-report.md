# S8b exit report

- Date: 2026-12-25, with the runs of 2026-12-26.
- For: the project owner.
- Status: **every part of the release test that a machine can show without a live service passes on a development host. The live half has not run: no real cluster, no model, no chat service, no on-call engine and no person has taken part in any leg. 0.1.0 is not accepted.** S8b closes, and 0.1.0 is tagged, once section 5 is done.
- Sources: the exit of S8b in [`08-profiles-roadmap-adrs.md`](../architecture/08-profiles-roadmap-adrs.md) §2.2 and the release test in [`00-decisions.md`](../architecture/00-decisions.md) §7.1; [ADR-003](../adr/ADR-003-external-harness.md), [ADR-027](../adr/ADR-027-evaluation.md), [ADR-044](../adr/ADR-044-builder.md), [ADR-054](../adr/ADR-054-upstream-register.md) and [ADR-055](../adr/ADR-055-notifier-types.md); `test/acceptance`, `test/independence`, `test/connector` and `lab/`.
- Status vocabulary: **met**; **met with a recorded exception**, where the row says what is missing or different; **not run**.
- Beside this: [`release-0.1.0-owner.md`](release-0.1.0-owner.md), what the owner decides or gives, and [the release notes](../release-notes-0.1.0.md), a draft.

## 1. The six legs

`make acceptance` runs the part of every leg that needs no live service, and in CI the jobs `leg-a` and `legs-b-to-f` do. The scripts name roles, and a provider map says which row has each. Neither job has run in CI yet. Every target of it passed on 2026-12-25 on a shared Linux host, over PostgreSQL 16 and an S3-compatible store, with no container runtime; legs C and D ran as the CI job has them, on the file that `make test-release` wrote. On 2026-12-26 the steps of both jobs ran on fresh virtual machines of the maintainers, set up as a runner is. `leg-a` passed whole, in 12 minutes. Of `legs-b-to-f` legs B to F passed at the first try, and the tool in Python failed: its case took a host with no container runtime for granted, which a runner is not. With that repaired the job passed whole, in 22 minutes.

| Clause | Status | Evidence |
|---|---|---|
| **A, the six steps** on `self-host-full` and on `dev`, with the host leg, replayed | **met with a recorded exception** | `make leg-a` passed on both profiles on 2026-12-25, on the tree of this report, and on 2026-12-26 on a virtual machine. The release binary runs behind the pinned gateway, with the pinned agent on a host that `install.sh` enrols. In step 4 a notice of the incident offers the restart, by its command, before anybody asks for it, and no notice of the host leg offers one. The exceptions: the model is a cassette written by hand; stand-ins answer for the four stores, the cluster, the dashboard server and the receiver of the notices; the cluster enrols by the job of its chart and no chart is installed; and no page of a dashboard is opened, only its queries are run |
| A, step 2 with nobody to page | **met** | The incident says once that no provider is bound, and its notice leaves. The page, the acknowledgement and the escalation are held by the suite of `oncallProviders` on its fake and on `paging` with PostgreSQL, which `make leg-a` runs too (W11 with its fallback; ADR-055) |
| A, the latencies against D4 | **met with a recorded exception** | Section 2. Few samples on one host, with a model that answers in 2 s by design. A live run reads the first three from the metrics store, as the upper bound of a bucket and for the whole site |
| A, **live in the lab** | **not run** | `make leg-a-live`, by a maintainer. The script itself passed against the replay of `dev`. It reads the latencies that only the kernel sees in the metrics store, from the series of `03` §6, where the map has `latencies`; that part has run against a stand-in alone. Its record lists what a person confirms |
| A, **live once more on open weights with egress denied** | **not run** | The same target with another map. The script does not check that egress was denied, and asks the person |
| **B, own stores**: the connector scenario on `aiops-only` with the default pack | **met** | `TestLegB`: one incident on the expected entity, the line that no provider is bound, the bound signals in the first message, a call on each tool, and the end. The answers are those of stores that the project does not deploy, recorded at two pinned releases. No row of the profile annotates, so there is no annotation: `TestTheDefaultMapOnOwnStores` |
| **C1, a data pack** | **met** | `TestLegC1`, with the `aiopsctl` of the test release and an empty `PATH`: a pack from the template, whose first check is the work list of the suite; the reference pack in its place, which passes every step; pack, sign, push; an operator who trusts nobody is refused by check 5, and one who trusts the author installs and enables it, and verifies it with the scenario. No toolchain, SDK or container runtime was there to be used |
| **C2, code**, from the template to an alert | **met with a recorded exception** | `TestLegC2`, with the SDK as served modules and a Go toolchain: a `signals` contribution for the sample sender that repeats after a 5xx alone passes `plugin check`, enters a distribution by `dist build`, `dist sign` and `dist use`, and an alarm posted to the server of that distribution is one incident on the service that it names, which ends with the alarm. The exception: on a host with no container runtime `plugin check` runs its steps 1 to 5 and 7 for code in process, and `dist build` took the local path; the image path is that of `make builder-image` |
| C2, the same code as a pull request under `contrib/`, disabled in the next image | **met with a recorded exception** | `contrib/signal-ingest-sample`, from which `TestLegC2` takes its files. `make contrib` holds it, and `TestEveryContribRowIsDisabledAndNoneIsNeeded` its row. `make s6a-exit` with it built the image `aiops-contrib`, on which the same steps passed with a kernel on the host, in a container of Docker and on the rootless Podman of the pinned machine (2026-12-25 and 2026-12-26, a virtual machine of the maintainers). No pull request with it has had a run of CI yet |
| **D, the index** lists the reference pack, and the signature comes before the parser | **met** | `TestLegD/the_index`: `index compose` checks the entry as the CI of an index does; `plugin search` refuses a document of another key, and by the same words one that is no document at all, so nothing had read it; and with the key of the index it finds the pack, which is installed by its id |
| **D, the four refusals** of the gate | **met** | `TestLegD`, six packs, each refused by one check and with nothing changed in the home: a version of a definition that the release does not serve (2), no attestation and that of another artifact (10), an unknown major of the manifest (1), a bundle that changes a row and one with a row of a plugin that is not instantiable (8). The same pack, unchanged, installs |
| **E, evaluation**: 144 case-runs with no error of the harness and inside their caps, the case of leg A right in 3 of 3, a baseline of two models | **not run** | The weights are chosen and single cases were tried on 2026-12-27; no reading was made. `make leg-e` shows the rest: 24 cases, 12 of a workload, 8 of a host and 4 with no fault, their lint, the runner on a real process of the product with stand-ins for the estate and the model, and the judge, which refuses a reading that misses a condition. `make leg-e-live` makes the reading |
| **F1**, each shipped profile without each upstream bundle | **met** | `TestEachProfileWithoutEachUpstreamBundle` on the six profiles, and `TestTheReleaseBootsWithoutEachUpstreamBundleOnDSN` on the release binary for `self-host-full` |
| **F2**, legs A and B with the default provider map | **met** | `TestTheDefaultMap`, `TestTheDefaultMapOnOwnStores` and `TestNoProfileListsAnOptionalBundle`: each role has a row of a shipped profile, and none is of an optional upstream |
| **F3, the chat bundle**: steps 2 to 4 in a thread | **met with a recorded exception** | `TestLegF3/chat`, on the release binary with the map `providers/chat.yaml`: the incident begins one thread, the analysis comes to it with a button for the restart, the operator presses it, a click of somebody who has not signed in counts nothing, and with the sign-in the approval makes one write, whose end is on the card. `TestChatopsSlackTurnOnDSN` replays the cassette of a turn. The exceptions: the workspace is in memory, and the link of the approver is set in the database, while the sign-in itself is tested in the row that links |
| **F3, the on-call provider**: step 2 with a provider | **met with a recorded exception** | `TestLegF3/on-call`, with the map `providers/on-call.yaml`: the first person is asked once and acknowledges by `aiopsctl`; in a second run the first step lapses, the second person is asked and answers at the engine; both alerts end with their incidents. `TestWhatTheEngineAnswers` replays the cassette of the plugin. The exception: the engine is in memory, and the cassettes were written after the published schema, not recorded |
| F3, the external harness | **not in the release** | ADR-003 decision 11 holds it back until six points are recorded from its upstream. The test distribution has it, and `TestTheExternalHarnessOnTheBinary` runs it on a stand-in |

## 2. The latencies of leg A

From five replays, four of 2026-12-25 and one of 2026-12-26, each with `self-host-full` and `dev` side by side on one host. The second one shared the host with two builds of a release. The third is of the tree on which the notices of an incident leave in their order, and the fourth of the one with the repairs of the review, on a host with other builds beside it for a part of the time. The fifth is the job `leg-a` on a virtual machine with 8 processors.

| Hot path | Target (D4) | First run, the two profiles | Second run | Third run | Fourth run | Fifth run |
|---|---|---|---|---|---|---|
| Webhook ack, p99 of 6 | 250 ms | 11 and 11 ms | 12 and 9 ms | 15 and 10 ms | 9 and 11 ms | 16 and 19 ms |
| Ack to incident, p99 of 4 | 2 s | 0.42 and 0.61 s | 1.71 and 0.98 s | 0.76 and 0.81 s | 0.80 and 1.16 s | 0.73 and 0.98 s |
| First notification, p95 of 2 | 5 s | 1.3 and 1.6 s | 2.7 and 2.7 s | 2.2 and 2.2 s | 3.8 and 2.0 s | 1.6 and 2.2 s |
| Investigation, p50 of 2, by a recorded model | 3 min | 4.5 and 4.4 s | 4.2 and 4.5 s | 5.0 and 4.5 s | 4.6 and 4.5 s | 4.4 and 4.4 s |

An approval waits for a person and a write for the cluster, so both are measured with no target. A quantile of so few values is their largest. It says that nothing waits by design, and not what a site under load does: the second run came within 0.3 s of the target for an incident.

## 3. The other conditions of the exit

| Clause | Status | Evidence |
|---|---|---|
| `aiops-only` boots without `aiops-stack` | **met** | Leg B, whose server is that profile as it is shipped |
| `dev` boots every row, each ACTIVE or saying what it waits for | **met** | `TestTheShippedProfilesAreWhole`, and leg A on `dev`, which waits for each row |
| A Python tool is installed as a remote plugin (W5) | **met with a recorded exception** | `make leg-python`: `TestThePythonToolPassesItsSuite` and `TestAPythonToolIsARemotePluginOnDSN`. A running site takes the signed artifact with no restart, answers a question with the tool, and disables and removes it. The exception: the artifact is packed with an image of no file and the tool runs as a process of the host, on a host with Docker too. `make s2b-exit` packs and starts another Python plugin on containers |
| The harness of one pillar is swapped live and back, and the run row says which ran | **met** | `TestAHarnessIsSwappedLiveAndBackOnDSN`. A run that was on its way ended on the harness that it began with |
| The strict round over the release, with no finding open | **met with a recorded exception** | 2026-12-26, on the merged branch: seven scopes, and two more on the controls of the write path and of the agent runtime. 47 findings. Each is repaired, with a test where code changed, or refused with the reason, and the lead read each repair. The repairs had a second round of their own on the same day: 26 findings, none high. 19 are repaired, each change of behaviour with a test that fails without it, and 5 are refused with the reason. 2 stand as limits that err to the strict side: a change that failed counts as later on its target while its rollback moves, so another verdict may be `uncertain` with no rollback, and a lease that is made just as its token ends is refused at its first use and not before. The repairs of the second round had no third. The exceptions besides: two known limits stand in their records in place of a repair (a request to a model that fails is metered and has no step, ADR-051; a click in chat that is cut short may leave two proposals in rare cases, each with an approval of its own, ADR-066); and the cause of one failure is open: in one run of CI one of 10,000 operations offered right after a restart of `events-outbox` needed a second try, none was lost, and 600 more restarts did not repeat it. The record of that test names the operation and its error now |

## 4. The release job

`release.yml` is started by hand for a tag. Its first run builds, signs and checks and publishes nothing; a second one publishes the files of the first on the words of the owner alone (ADR-044, the addition of 2026-12-25). `TestTheReleaseJobPublishesOnTheOwnersWordAlone` holds the workflow, and `TestNothingIsPublishedWithoutTheWords` the script.

Both runs were rehearsed whole on 2026-12-25, on a throwaway virtual machine set up as a runner is, with 8 processors, a key made for it and thrown away, and the version `v0.1.0-rc.1`. No file of it left the machine.

- `make release-rehearsal` took 23 minutes: both images in two phases with every suite of their plugins, each manifest signed and checked by cosign between the phases, each image signed by `dist sign`, and `dist use` and `profile verify` of the `aiopsctl` that was built, on an empty home. The register check of a release, the licence texts, the SBOMs and the sources of the MPL-2.0 modules passed. It left 28 files of about 950 MB.
- The second run was made by the same script against a registry on that machine, with a program that only prints in the place of the one that makes a release page. Without the exact words it refused. With them it checked both signatures and the sums, copied the images by digest, and `dist use` took the server image from that registry by the reference that the charts have.
- The files came back the same from the encrypted form in which the workflow keeps them.
- Neither run read what was in the archive `deploy`, and no site could start from it: it lacked `connect.sh`, the rules, the dashboards and a script that a service mounts. It has them since 2026-12-26, and `TestTheDeployArchiveIsWhole` holds it. The job was not rehearsed again on that commit; `prepare.sh` of `self-host-full` ran to its end from the unpacked archive in the build container, and no container was started from it.

| Not run | Why |
|---|---|
| The workflow | It needs the default branch, a tag and the release key |
| A copy to a registry of the world, and the release page | That is the publication |
| The mirror script on a release, and an install of the charts that the script writes | `make charts-install` installed both charts of S8b on 2026-12-25 on a virtual machine, with images built apart: 98 of 98 rows ACTIVE. It did again on the tree with the repairs of the review, with the receiver of `platformHealth` in a Secret as the guide has it, and on 2026-12-26 |

## 5. What has to happen before the tag

1. A run of CI on the merged commit, with `leg-a`, `legs-b-to-f` and `s6a-exit` among its jobs.
2. The live runs of leg A, twice, and the reading of leg E. Both need the owner's word on weights and a host (points 3 to 5 of the owner's list). Nothing about them may be written before they ran.
3. What the strict round left open (section 3).
4. The owner's key and confirmation (points 1 and 2).

## 6. What is open in the product at this commit

Each was found by a lane of S8b or by a leg. Three more are repaired since (ADR-066, the addition of 2026-12-25 on the notices of an incident): a notice offers the actions that can be asked for, the notices of one incident leave in their order, and the times of the hot path are measured. The strict round over this branch found more, and each is repaired with a test that failed first: ADR-005 decision 23, ADR-012, ADR-021 decision 14, ADR-025, ADR-027, ADR-047 decisions 98 to 100 and ADR-066 have them. Among them, an optional bundle is installed by its name, `aiopsctl plugin install <bundle>`, and no longer by a change of the profile by hand. The runs on machines of 2026-12-26 found one more: no dashboard showed an incident or a change on its graphs (ADR-053 decision 44).

| Finding | Where it shows |
|---|---|
| A row whose secret is missing at the start, such as `chat-surface-slack` with its two tokens, gives up after some seconds and does not try again when the secret comes. The server has to be started again. The comment of the bundle says only that the boot warns | F3, chat. The release notes say so |
| In the role `api` or `edge` alone some rows wait for keys that only the role `worker` provides | Not in 0.1.0, which runs every role in one process. It matters from S9b on |
| The caps of the packages of S8a and S8b are provisional | ADR-064 decision 54: to be settled at the close of the step |
