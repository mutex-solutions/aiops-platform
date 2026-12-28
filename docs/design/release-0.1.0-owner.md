# 0.1.0: what the owner decides or gives before the tag

- Date: 2026-12-25.
- For: the project owner.
- State: nothing is tagged, pushed or published. The code of S8a and S8b is one pull request, which follows the one of S4a
  to S7, by the lead's decision under the delegation of 2026-12-05. [`s8b-report.md`](s8b-report.md) has the evidence.
- Answers of 2026-12-27: points 6 to 21 as recommended. Point 1: the release may go out once everything before it is
  done, the reading of leg E with it, and no further word is needed. Point 2: the key is made by a script that the
  owner runs, and kept in the password store of the organisation; the environment `release` is declared in its
  infrastructure repository.
- Later on 2026-12-27: the reading of leg E is no condition of 0.1.0 (ADR-027 decision 39). It is enough that the flow
  works, which the live runs of leg A show. Results of models are for users to share, on a board that comes after 0.1.0.
- How to answer: a word for each number is enough, such as "3: yes". What is said is recorded in the text named in its
  row. A point with no answer keeps what its last column says.

## 1. Before the tag can be set

| # | What | Why it is yours | Recommended | Without it |
|---|---|---|---|---|
| 1 | **Publication of 0.1.0**: the tag, the release page and the images in a public registry (`08` section 5.1 L14) | Your words of 2026-12-22 cover pushes and pull requests of S3 to S8b. L14 leaves the index, the registry and the public release open | Yes, once points 2 to 6 are done. You give it as the input `confirmation` of the workflow `release.yml`: `publish v0.1.0 to ghcr.io/mutex-solutions` | The job builds, signs and checks, and publishes nothing |
| 2 | **The release key** | Whoever holds it signs what every site trusts by default. No agent makes, sees or keeps it | Make it on a machine of yours with `cosign generate-key-pair`, with a password, and keep one copy offline. Put the two halves and the password into the environment `release` of the repository as `RELEASE_KEY`, `RELEASE_PUBLIC_KEY` and `RELEASE_KEY_PASSWORD`, with yourself as the required reviewer. Publish the public half in a second place that you control, and name it in the release notes | The release job stops at its first step. A leaked key signs until each site removes it: signatures carry no time (ADR-020 decision 15) |
| 3 | **The weights of the two arms of leg E**, and with them those of the live runs of leg A | A licence and hours of hardware are chosen with them (ADR-027 decision 12; L20). Every set has to be of an open licence at a full commit, of two publishers, with the hash of each file | Default arm `Qwen/Qwen4-35B-A3B` at `c93e56b88723044caa5fb44d752795e41f7a0cc8`, whose Apache-2.0 licence file was read at that commit. Second arm `google/gemma-4-31B-it-qat-w4a16-ct` at `52f3f65bc7a02d555763bc923bd1d9094898219d`: that commit has no licence file. Its README states Apache-2.0 and links to a page of the publisher that has the text of the licence. You accepted that on 2026-12-26 (ADR-027 decision 12). The hub publishes a SHA-256 of each file of weights of both at these commits; no file was pulled and compared yet | No reading, so no leg E, and leg E is a gate of 0.1.0 by your decision W10 |
| 4 | **The dedicated host for the reading** | About 60 hours on one machine with 8 processors, 32 GB, KVM and root, or 15 on four, and a server for the two models. No shared host is right for it: the runner changes the firewall and breaks things on purpose | You gave it on 2026-12-27: a virtual machine of its own on the lab host, one of its free cards for the second arm and the server that runs there for the first, if its weights and version are those of the arm. Before the reading: one `live try` of each of the 24 cases, which have never run | As 3 |
| 5 | **The live runs of leg A**: `make leg-a-live` twice, on a real cluster with a host, once on each model, the second with public egress denied. The record lists what a person confirms | They need a site, people with two roles, and somebody who looks at the pages | The lead runs both on the machine of point 4 before the reading starts, since the case of leg A is one of the 24 | Leg A is shown by replay alone, and its live half stays "not run" |
| 6 | **A numeric floor of accuracy**, and who pays where a reading uses a paid model (ADR-027 decision 11; community record section 9 O16) | It says what is good enough, which no agent may | No floor for 0.1.0: the notes give the baseline as it is. Set one after the second reading. No paid model | The same as recommended: the judge holds the written conditions alone |

## 2. Defaults that ship and that you may want another way

| # | What | What ships | Recommended | Without an answer |
|---|---|---|---|---|
| 7 | **The daily budget of a tenant** (ADR-012 decision 8) | 20 USD a day where the model has a price, or 100 runs where all three rates are 0. A price is asked for: a model with none does not start | Keep both. They are caps for a small site, and one line of the configuration changes them | They ship |
| 8 | **A harness that calls a model past the gateway** is not admitted, in no form (ADR-051 decision 12) | It would lose the scrub, the budget, the meter and the switch | Confirm | It stays refused |
| 9 | **Agent secrets are stored as plain SHA-256** (ADR-001 decision 1, the sign-off that `00` section 9 asks a person for) | The secrets are random and long, so a slow hash protects nothing and costs each token | Confirm | It ships so |
| 10 | **The internal listener on rootless Podman**, `%self` (ADR-047, the note of 2026-12-25 on decision 32) | An instance of a plugin that dials the port is answered by the TCP of the host and cut off, with no byte read. On Docker it is refused. The guide has such a site set `listen.internal: "%self:8081"` | Confirm. The strict forms need a right that the kernel container does not get, or were not reached at all | It ships so |
| 11 | **The seven proposals on CI** in ADR-064, note of 2026-12-25. The first is done | Hours of runners | 2 and 6 yes, after the release; the rest no | Nothing changes |

## 3. Names, marks and licences

The report of the register at a release, `go run ./tools/register -release .`, passes and prints these for you. The
release job keeps it beside the sums.

| # | What | Recommended | Without it |
|---|---|---|---|
| 12 | **104 entries have the mark `needs-approval`, and the report of the register presents 70 of them for approval, those the release links, ships, copies or pulls**: nobody has read, or cleared, the rules of the owner of each name. Of ids that we chose, `sql-postgres` and `kv-postgres` hold one such name, as the stated exception for the base providers (`00` section 4.3), and the example `example/connector-victorialogs` another. The external on-call engine and the external harness have generic ids for that reason. Every other name stands only where a text says what is linked, pulled or read | Accept all 70 as they are for 0.1.0, the two exceptions included. Clear the name of the external on-call engine later if you want it in an id | The ids stay as they are. The example is published in no index |
| 13 | **The mark of the dashboard stack**: the exact statement stands wherever a mark does, and the release notes name none. Whether the grant for open-source discussion covers release notes of a project with a later paid edition is question Q6 for a lawyer | Keep the notes free of marks until Q6 is answered | The same |
| 14 | **Eight licences recorded by name**, for parts of the Python dependency set and of its interpreter: `Python-2.0.1` twice, `GPL-3.0-or-later WITH GCC-exception-3.1` twice, `APSL-2.0`, `dtoa`, a statement of public domain and one for a header of c-ares | Accept: each is for its one component, whose text ships, and the wheels are installed from their publishers (ADR-054 decisions 50 to 55) | The Python SDK is held back, and with it clause W5 |
| 15 | **GPL programs of the lab and of CI**: QEMU, the Fedora image and the Git server, which run and are given to nobody (ADR-027 decision 5) | Accept: running them asks nothing of us | Leg E has no estate, since they are what it runs on |
| 16 | **The lawyer's questions** Q1 to Q17 of `08` section 5.4 are open. The written fallback of each is built. For 0.1.0 itself Q3 (no on-call provider of our own), Q4 (generic ids), Q6 (above), Q10 (a published baseline that names a model of a vendor) and Q13 (the score is on our own catalogue, and hosted has none) count | Release on the fallbacks. Both arms are open weights, so Q10 does not arise | As recommended |
| 17 | **The name of the project** and its own mark policy, `T8`: what a third-party index may call itself, and who may say "certified" | None for 0.1.0. No status of ours has the word | Nothing is announced under the name of the project by anybody else |

## 4. Where things stand once they are published

| # | What | Recommended | Without it |
|---|---|---|---|
| 18 | **The registry and the repository of the images.** The charts name each image by its digest there, so it is chosen before the build | `ghcr.io/mutex-solutions`, the default of the job: `aiops`, `aiops-contrib` and `aiopsctl` | The default |
| 19 | **How the Go SDK is had.** The `go.mod` files of the repository name each other at `v0.0.0` with a `replace` line, so a tag of the repository alone gives nobody a module that builds. The release has the modules as a file, in the layout of a module proxy | (a) The file alone for 0.1.0, as ADR-044 decision 7 has it. (b), later: a commit with the served `go.mod` files, by the release job, and a tag for each module | (a) |
| 20 | **The Python SDK on a package index**, and the name `aiops-sdk` there | The file alone for 0.1.0. Reserve the name yourself if you want it | The file alone |
| 21 | **A plugin index of the project** | Not with 0.1.0. The format, the checks and a template of the repository ship, and L14 has the index apart from the release | None is named by default |
| 22 | **Who answers**: a place for security reports, and the rules for a first pull request from outside (ADR-050, O5, O18) | Done for the first half on 2026-12-27: private reports are on in the repository, by your word, and `SECURITY.md` names them. ADR-050 before the first such pull request is merged | Reports arrive in private. No rule for a pull request from outside |

## 5. What the lead does, in this order

1. The pull request of S4a to S7 reaches `main`, then the one of S8a and S8b, each with a run of CI that passes.
2. The strict round over the whole release, with no finding open.
3. `make release-rehearsal RELEASE_VERSION=v0.1.0-rc.1` on a machine with a container runtime, with a key that is thrown
   away. It has to pass before the real key is used.
4. Points 3 to 5 above: the live runs and the reading. The notes get the two models and what passed on each.
5. Remove the draft marks of the release notes and update the status block and the 0.1.0 row of the roadmap in
   `README.md`. Set the tag `v0.1.0` on that commit of `main`.
6. `release.yml` for the tag without a confirmation. You read the sums, the provenance and the report of the register, and
   may decrypt the files with the password of the key.
7. `release.yml` again with your confirmation and the id of that run. Nothing is built again.
   If the run stops because an image cannot be read without a login, set `aiops`, `aiops-contrib` and `aiopsctl`
   to public in the package settings and start that run again.
