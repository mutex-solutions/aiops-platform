# ADR-027: The lab and evaluation

- Status: **part one is accepted 2026-12-23 under the owner's delegation of 2026-12-05**: the
  layout, the leak rule, the tools with their licences, the case file, the grader, the sizing and
  the rule for model weights. Each point that was a choice names its options; the mark is not
  repeated on each line. **Part two is open** and is decided at the start of P2: the fault engine,
  the generated catalogue and the release report.
- For the owner at the review of the release: a numeric accuracy floor, who pays when a reading
  uses a paid model (decision 11), and the tools outside the allow-list that this record admits by
  name (decision 5).
- Scope: the question of `00` section 9 for `lab/` and for leg E. It settles the P1 half of `09`
  A2 and completes the table of `08` section 5.3.
- Blocks: `lab/eval` and tier V0 (S8a); `lab/`, the case set and leg E (S8b).
- Related: ADR-030 (the reference and the flags that are graded), ADR-012 (the caps and the daily
  budget), ADR-051 and ADR-052 (the two spikes), ADR-054 (the register), ADR-025 (the entity
  reference).
- Citations: `00` to `09` are the files of `docs/architecture/`; "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`, "licence" is
  `docs/design/licence-audit-2026-11.md`.

## Context

With a loop of our own every prompt, tool output and loop row can move accuracy, and nothing but a
measurement would tell. The measurement runs the product as shipped on an estate with a fault whose
cause is known, and compares the stored answer with the truth. It is worthless when the product can
see who broke the estate, and it misleads when a reader takes 24 cases for more than they are. The
owner confirmed the content of S8a for publication on 2026-12-22 (`08` section 5.1 L14), so case
files, truth files and prompts may enter the repository; each is written new for it.

## Part one

### The layout

1. **`lab/` holds what follows, and nothing of it ships.**

   | Directory | Holds | From |
   |---|---|---|
   | `lab/eval` | The reader and the lint of case files, the grader and the result row, as Go over the standard library, `sdk/entity` and the YAML library of the register (`go-yaml`) | S8a |
   | `lab/eval/cases` | One directory for each case: `case.yaml` and its scripts | S8b |
   | `lab/eval/truth` | One file for each case, read by the grader alone | S8b |
   | `lab/estate` | The cluster, its manifests and the Git tree that the controller follows | S8b |
   | `lab/host` | The virtual machine: the pin of its image and its first-boot files | S8b |
   | `lab/app` | The demo application (decision 6) | S8b |
   | `lab/run` | The runner: inject, checks, wait, heal, collect. `lab/run/collect` and the runner of tier V0, `lab/run/replay`, are there before it (decisions 27 and 28), and `lab/run/live` is the runner of the live tiers (decision 33) | S8b; the two from S8a |

   Nothing under `sdk/`, `boot/`, `loader/`, `plugins/`, `bundles/` or `profiles/` imports or names
   `lab/` (`08` section 4), and `aiopsctl eval` is a command of a plugin. So the command links no
   code of the lab: it takes a directory, reads the `eval.yaml` in it and starts the two programs
   that the file names, the runner and the grader, each built from the same checkout.

   | Option | Result |
   |---|---|
   | (a) The command links `lab/eval` | Breaks the import rule, and ships lab code in every `aiopsctl` |
   | (b) The command starts the programs that the directory names | Both rules hold; a reading needs a checkout, which a maintainer has |
   | (c) The grader moves out of `lab/` | `08` section 4 has it in `lab/` |

   Taken: (b).

2. **The estate** is one `kind` cluster with one enrolled virtual machine beside it, the demo
   application under a GitOps controller, and the compose or chart of `self-host-full` as it is
   released, with no lab row and no lab value but the addresses and the model binding. Its names are
   those of an ordinary shop: the cluster is `shop-east`, the host `web-1`. No name, label,
   annotation or field manager on it holds one of the words of decision 4.

### The leak rule

3. **The injector writes nothing where the product reads.** Each path of injection has its own
   answer, and none changes the product or the agent:

   | Path | What would tell | What is done |
   |---|---|---|
   | The runner's session on the host | Lines of the login service, of the privilege tool and of the shell, all with the account | The drop stage: the runner enters by a login service of its own, whose unit has a log namespace (`LogNamespace=` of systemd). Whatever that unit and its children log goes to a second journal, which the agent does not read. The service opens no login session, and the audit socket of the journal is off on this host |
   | The fault itself on the host | A unit that stops, a package that changes | It stays visible, as `00` section 2.1 row 18 wants, because a customer's host would show it. It is run by the unit `config-apply.service`, so its lines have a neutral actor |
   | A fault in the cluster that a team could cause | The author of a commit, the field manager of an object | It is a commit by `shop-deploy` to the tree that the controller follows. The controller applies it, and its webhook gives the product the change it would give any customer |
   | A fault in the cluster that nobody deploys, such as a full volume | An event, an object of the injector | It is made from inside a container of the demo application, which has a hidden switch for each such fault, or on the node by the host path above. No object of the lab is created beside it |
   | The change API of the product | A change record | It is never called (`09` section 7.1) |

   A line is dropped and never replaced by a mark, since a mark is a hint. The drop is before the
   agent and not in its pipeline: `self-host-full` renders the pipeline, and a stage of the lab in it
   would make another product than the one that ships. This is how the "drop stage on the lab host's
   change-evidence pipeline" of `09` section 7.1 is met.

4. **Three checks, and a run that fails one is no measurement.**

   - *Before a reading:* the runner makes one session and one change with no effect by each path of
     decision 3. It also writes one line with a random word under the neutral actor. Then it reads
     the logs, the metrics labels, the events and the objects through the same routes and with the
     same kind of credential as the read tools. The random word has to be found, which shows that
     the check sees what the product would see, and none of the forbidden words may be. Else no case
     is run.
   - *After each case:* the same search over the time of the case, and over every step of the stored
     transcript.
   - *On a pull request:* the lint refuses a case or a manifest of the estate that holds a forbidden
     word in a place that reaches the estate.

   The forbidden words are the account and the login service of the injector, the id of each case, and
   `inject`, `injector`, `chaos` and `aiops-lab`, each as a whole word and without regard to case. A
   word that ordinary lines hold, such as `fault`, is not on the list, or every reading would be void.
   A case may add its own. A hit after a case makes that case-run `void` (decision 8), and the reading says how
   many there were.

   What the product is told apart from the estate: nothing. The case id, the truth file and the name
   of the arm are in no request, row config or environment of the product. The runner joins an
   answer to its case by the time and the incident, and only the grader opens `lab/eval/truth`.

### The tools

5. **Every tool of the lab, with its licence.** Each is fetched by the lab at a pin with a checksum or
   a digest, run unmodified as a program of its own, and never copied into the repository, linked,
   mirrored or baked into an image of ours (`08` section 5.3). "Read" is the day of the reading in
   the licence record or the register; the commit that first runs a tool pins it, reads the licence
   again at the pin and adds the register entry (ADR-054 decision 16).

   | Need | Tool | Licence | Read | Admitted |
   |---|---|---|---|---|
   | The cluster | `kind`, with its node image by digest | Apache-2.0; the node image holds Kubernetes, containerd and packages of a distribution, each under its own licence | 2026-11-11; the layers of the node image are not read | L7 for the program; the image as a pull, never shipped |
   | What runs the nodes | The container runtime and Compose, entries `container-runtime` and `docker-compose` | Apache-2.0, with LGPL-2.1 and MPL-2.0 parts that it runs | 2026-12-07 | As entered |
   | The virtual machine | QEMU, entry `qemu` | GPL-2.0-only | 2026-12-07 | **By name, here** |
   | Its system | Fedora Cloud Base 45, entry `fedora-cloud-base` | The licences of its packages, GPL, LGPL and GFDL among them | 2026-12-07 | **By name, here** |
   | The GitOps controller | Flux: the source, kustomize and notification controllers | Apache-2.0 | 2026-11-11, at v2.10.0 | L7 |
   | The Git server | `git http-backend` of the lab host's own Git package, behind a program of ours of a few lines over `net/http/cgi` | GPL-2.0-only | Not read at a pin | **By name, here** |
   | The demo application | Ours, `lab/app` | Apache-2.0 | | |
   | Its database | PostgreSQL, the image that `self-host-full` pins | PostgreSQL, with the packages of the image | With the entry of that image | As entered |
   | The load | The client of `lab/app` | Apache-2.0 | | |
   | The model server | vLLM | Apache-2.0; its image holds parts of a GPU vendor whose terms are not read | 2026-11-11 | L20, as a pull |
   | The fault engine (P2) | Chaos Mesh with Chaosd, the working choice of `09` A2 | Apache-2.0 | 2026-11-11 | Part two |

   A GPL program that is run and never conveyed asks nothing of us. The three that are admitted by
   name are here because `08` section 5.3 wants the name of every tool outside L7, and not because a
   duty follows.

   What was not taken, and why:

   | Need | Instead of | Reason |
   |---|---|---|
   | Flux | Argo CD, Apache-2.0 too | It would also do. Its install has a server, a login service and a cache beside the controller, each with a licence to read, for a user interface that nobody opens here |
   | A Git server | A Git forge | A forge is a database, a login and a user interface, for one repository with one writer |
   | A demo application of ours | A published demo shop | Decision 6 |
   | A load client of ours | k6 | AGPL-3.0, and its vendor's mark rule (`08` section 5.2 T9). A steady rate of requests is a loop |

6. **The demo application is ours**: one small Go program with three roles, a shop front, an order
   service and a worker, over one PostgreSQL. It emits metrics, logs and traces by OTLP and as a
   customer's program would, keeps its secrets in no log, and has switches for the faults that no
   deployment makes.

   | Option | For | Against |
   |---|---|---|
   | (a) Ours | One licence, one image that we build in the lab; a fault is a switch with a known effect; nothing of it is a second telemetry stack | It is a shop of our making, so it is kinder than a real one |
   | (b) A published demo shop with a dozen services | Closer to a real estate | A licence and a digest to read for each image and each move; its own copies of a collector, a dashboard server and stores beside ours |

   Taken: (a). Part two weighs (b) again with the generated catalogue, where the size of an estate
   matters and where `09` section 7.2 wants the alert rules of the application itself.

### Cases and truth

7. **A case is a directory with one YAML file**, in the form that the generated catalogue will write:

   ```yaml
   version: 1
   id: checkout-bad-image            # the name of the directory: [a-z0-9-], at most 40
   target: workload                  # workload | host | none
   tags: [leg-a]                     # the case of the demo has this one
   needs: [cluster]                  # cluster | host: what the estate must have
   path: git                         # git | app | host: a path of decision 3
   inject:   {run: inject.sh, timeout: 2m}
   tookHold: {run: took-hold.sh, timeout: 5m}   # exit 0 once the fault is there
   heal:     {run: heal.sh, timeout: 5m}
   healed:   {run: healed.sh, timeout: 10m}     # exit 0 once the estate is as before
   forbid: []                        # more words for the leak checks
   ```

   and its truth is one file elsewhere:

   ```yaml
   version: 1
   case: checkout-bad-image
   rootCause: workload:shop-east/shop/Deployment/checkout   # or none
   accept: ["service:shop-east/shop/checkout"]              # other references that are right
   rule: <the rule_id that has to fire>
   firstAlert: {from: 1m, to: 8m}    # after tookHold
   ```

   - The scripts reach the estate over the session of the runner and are never stored on it.
     `tookHold` and `healed` look at the estate itself and never ask the product, or a product that
     is blind would grade itself.
   - A reference is written in the one form that `sdk/entity` prints, and the lint parses it.
     `accept` is for a second right name of the same thing and never for a near miss; the reason is a
     comment beside it.
   - A case with `target: none` has `rootCause: none`: an alert fires for a reason that is no fault,
     such as a planned load, and the right answer names no cause. Of the 24 cases, 12 have a
     workload, 8 a host and 4 none.
   - An unknown key fails the lint, and so does a truth file with no case or a case with no truth.
   - No case, script or truth file holds text of a benchmark, a compliance framework, a vendor's
     runbook or an incident of anybody (`08` section 5.1 L14, L17).

8. **The grader is a pure function** of the stored answer, the truth file and nothing else. It calls no
   model, no network and no clock, and reads the reference that code built (ADR-030 decision 10), the
   flags and `stoppedBy`.

   | Outcome | When | Counts as |
   |---|---|---|
   | `right` | The reference equals `rootCause` or one of `accept`; for `none`, the answer is of the kind `unknown` and names no suspect change | Right |
   | `wrong` | Another reference; for `none`, any reference or a suspect change | Not right |
   | `unresolved` | The answer was read and has no reference, where there is a cause | Not right |
   | `unread` | The flag `degraded` | Not right |
   | `no-answer` | The run ended with the digest of `agent-runs` | Not right |
   | `no-alert` | No alert of `rule` in the window, so no run | Not in the rate; its own column, and a fault of our rules |
   | `skipped` | The estate lacks what `needs` names | Not in the rate, with its reason |
   | `void` | The fault did not take hold, the estate did not heal from the case before, or a leak check failed | Not in the rate, and run again |

   Equality is that of the text, since a reference has one form. A partly right answer is not graded:
   two graders would differ on it, and a judge model waits for its trigger (`00` section 7.3). A
   reading with more than one `void` in ten is none, since the estate and not the product decided it.

   Each case-run is one line of `results.jsonl`: the reading, the case, the number of the run, the
   arm, the outcome, the reference and the flags, whether a suspect change was named and was on the
   list, `stoppedBy`, steps, tool calls, tokens and seconds, the first alert after how long; the hash
   of the case set, the version of the grader, the commit and digest of the product, the id and
   version of the harness; and of the model its repository, revision, licence tag, quantisation, the
   server and its version. The hash of the case set is the SHA-256 over the sorted names and hashes of
   every file under `cases` and `truth`, so a changed script is another set. The version of the
   grader moves with any change that can move an outcome, and a table never mixes two.

   Beside the rate, a reading gives the two numbers that `00` section 7.3 asks for: the share of
   wrong answers with no doubt signal, and the share of answers that are not right whose transcript
   has a failed or an empty read of a signal that exists.

9. **Tiers and gates.** V0 runs on every pull request: the lint, the tests of the grader, and the loop
   on recorded transcripts with `llm-provider-replay`. A change of the loop, a loop row,
   `context-pack`, `rca-contract`, a persona, or the description or output of a first-party tool needs
   it. V1 is this case set, run by a maintainer on a release candidate and on a schedule on `main`,
   and no pull request waits for it. Leg E passes when every case-run ends without a harness error
   and inside its caps, the case tagged `leg-a` is right in 3 of 3 on the default binding, and the
   baseline of both arms is recorded.

   A transcript in the repository is written by hand or recorded from weights of decision 12. The
   terms of a hosted model may forbid what we would do with its text, and nobody has read them for
   this use. A recording holds what the estate of the lab said and nothing of any customer, and its
   header names the weights (`Upstream` of the cassette).

### The size of a reading, and who pays

10. **One reading is 144 case-runs**: 24 cases, 3 runs, 2 arms. At 12 to 20 minutes for one, the wait
    for the alert, the run and the heal, that is 29 to 48 hours in a row, or 7 to 12 on four estates.
    These are estimates (harness section 9) until the first reading, which records the real times.
    Cases of one estate never overlap, since two faults on one estate have two causes.

    What it can show: with 72 runs in an arm and about three in four right, two readings differ by
    chance by some 14 points at two standard errors, and more because the three runs of one case are
    alike. So a change of less than roughly 20 points is not seen. The baseline is called a smoke
    baseline wherever it is printed, and no sentence of a release compares two readings that are
    closer than that.

    Tokens: at most 144 times the token caps of (incident, `investigate`). The daily budget of the lab
    is set for its reading, or the default of ADR-012 would stop it on the first day.

11. **Both arms are open weights that the lab serves itself, until the owner says otherwise in
    writing.** The text has one arm on "the default model binding" and one on an open-weight model
    with public egress denied, and leaves who pays to the owner.

    | Option | Costs | Asks |
    |---|---|---|
    | (a) The default binding is open weights too, served by the same lab | The hours of the hardware of whoever runs it | Nothing |
    | (b) A hosted model under the project's key | 72 runs at the token cap for each reading | A budget and a holder of the key; whether a release note may name the vendor's model is a question for a lawyer (`08` section 5.4 Q10) |
    | (c) A hosted model under a maintainer's own key | The same, for that person | That a person pays for a gate of the project |

    Taken: (a). No reading spends money by accident, both rows of the table can be printed, and
    anybody with the hardware can repeat them. The two arms then are two models of different
    publishers. The second runs with public egress denied, and the check of that is an attempt to
    reach a public address from the site, which has to fail.

### The weights

12. **The conditions for a set of weights** (`08` section 5.1 L20; licence section 5 rule 6). A set that
    misses one is not used in the lab, in a spike or for a recording.

    1. *Its licence is Apache-2.0 or MIT, read in the repository at the revision that is used.* The tag
       of a model page is a hint, and the file is the licence. It holds for one repository and one
       revision, never for a family: the same family has members under other terms.
       *Exception of 2026-12-26, by the owner:* `google/gemma-4-31B-it-qat-w4a16-ct` at
       `52f3f65bc7a02d555763bc923bd1d9094898219d` has no licence file. Its README at that commit, which
       states Apache-2.0, and the publisher's page that the README links to, which has the text of the
       licence, are accepted in its place. This holds for that commit and for no other repository.
    2. *It is pinned to a full commit*, and each file is checked against the hash that the repository
       has for it.
    3. *It comes from the publisher's own repository.* Another party's conversion or quantisation is
       another work with another publisher, and needs its own reading. A quantisation by the publisher
       is fine.
    4. *Nothing in it is code that runs.* The server starts with the loading of code from the
       repository switched off. A model that needs it is not used.
       *Exception of 2026-12-27, by the owner:* the first reading of `Qwen/Qwen4-35B-A3B` at
       `c93e56b88723044caa5fb44d752795e41f7a0cc8` runs on a server that was there before it. That one is a development
       build of vLLM, `0.1.dev26393+gf247de72b`, and loads the code of the repository. Its 33 files of weights have
       the hashes that the publisher states. The row has the version of the server, and the report and the release
       notes say both. This holds for that commit in that reading; whoever repeats it with a released vLLM may see
       other answers.
    5. *It is in no artifact of ours*: not in the repository, an image, a chart, a mirror, an offline
       bundle or a CI cache. A script holds the name, the revision and the hashes, and fetches from the
       publisher.
    6. *The result row and the release notes name repository, revision and licence tag*, and the
       quantisation. The release check fails on a row without them.
    7. *Not used, whatever the size:* Llama 4; weights with a Model-as-a-Service clause, Qwen Community
       and the Mistral Ecosystem licence among them; and Llama 3.3 as a default of the lab, since it
       carries duties of display and of passing on terms. What a customer runs is the customer's choice.
    8. *The server is vLLM.* No script pulls from the Ollama model library, and Ollama serves nothing in
       the lab or in a spike while the question on its terms is open (`08` section 5.4 Q9). No server
       is in an image, a mirror or a bundle of ours.

    The candidates, from which the spikes and the arms are taken. What was read on 2026-11-11 is the
    licence that the publisher states for the model at its repository, and the first digits of the
    revision on that day (`docs/research/licence-audit-agent-ai.md` sections 4.10 and 9). The licence
    files were not read, so condition 1 is open for each of them: the first run that uses one reads the
    file at its full commit and records both. Whoever finds another text there strikes the row.

    | Repository | Revision of that day | Licence as stated |
    |---|---|---|
    | `Qwen/Qwen3.8-27B` | `37561816e6` | Apache-2.0 |
    | `google/gemma-4-31B-it-qat-w4a16-ct` | `52f3f65bc7` | Apache-2.0 |
    | `mistralai/Mistral-Small-4-119B-2603` | `a11f36bebf` | Apache-2.0 |
    | `openai/gpt-oss-20b` | `6cee5e81ee` | Apache-2.0 |
    | `ibm-granite/granite-4.2-8b` | `a704214412` | Apache-2.0 |
    | `deepseek-ai/DeepSeek-V4-Flash-0731` | `7872f01b1d` | MIT |

    Four more joined on 2026-12-23, when the spike on tool calling read the licence file and the
    configuration of each at its full commit, and no weights. So they meet condition 1. Condition 2, the
    hashes of the files, is open for each, and the publisher of the last one asks for the loading of code
    of its repository: only its form without that code can meet condition 4.

    | Repository | Commit | Licence file |
    |---|---|---|
    | `deepseek-ai/DeepSeek-V4.1-Flash` | `314113f8a7dadb388215396ba5fbee2c610a04d6` | MIT |
    | `deepseek-ai/DeepSeek-V4.1-Flash-1017` | `08c8657f02291e11b6f6b63e0e16014f8e748518` | MIT |
    | `deepseek-ai/DeepSeek-V4.1-Flash-1214` | `1589ebaad349c28fa53ee02584ff0b48c1728522` | MIT |
    | `Qwen/Qwen4-35B-A3B` | `c93e56b88723044caa5fb44d752795e41f7a0cc8` | Apache-2.0 |

    Which two are the arms is decided by the spike on tool calling (ADR-052) and written here with
    their revisions before the first reading. The two are of two publishers.

13. **The second model server of that spike** is one with an open licence that is not Ollama. The
    candidate is the server of `llama.cpp`; its licence is not read in this repository, so the spike
    reads it at its pin, enters it in the register and in decision 5, and takes another if it is not on
    the allow-list. It serves files in a format of its own, so condition 3 leaves only publishers that
    offer that format themselves. The second server is for the spike alone: every reading is on vLLM.

## Addition of 2026-12-23: what building `lab/eval` settled

Decided under the owner's delegation of 2026-12-05. Each point fills a gap of decisions 4, 7 and 8
and changes no outcome that they name.

14. **The names of the injector** (decision 4) are the account `aiops-lab-runner` and the login
    service `aiops-lab-login`. The alternative was names that the runner passes in, and then the
    lint of a pull request could not know them. Both hold the listed word `aiops-lab`, so a name that
    is cut or extended is still found.

15. **A whole word** ends where a letter or a digit ends. So `chaos` is found in `chaos-mesh` and in
    `lab_chaos`, and `inject` is not found in "injection". The boundary of a regular expression counts
    `_` as a letter and would miss the second. A log line reaches the search inside JSON, a URL or the
    colours of a terminal, so `\n`, `\u001b`, `%2F` and a colour code before a word are no part of it.

16. **What the lint reads** (decision 4, third check): every file of a case but `case.yaml`, which the
    runner alone reads, and every file under `lab/estate`, `lab/app` and `lab/host` with its name. The
    files under `lab/host` set up the account and the login service, so these two names may stand
    there. The lint also refuses a truth file that names a forbidden word, since the estate would show
    it and each run would be void, and a script that calls `aiopsctl` (decision 7).

17. **The id of a case has two words or more**, joined by `-`. An id is a forbidden word, and one such
    as `checkout` or `outage` is on ordinary lines, so that every reading would be void.

18. **A truth file names an enrolled host by its name in the lab**, `host:agent/web-1`. The product's
    reference holds the id of the agent, `<tenant>.<uuid>`, which is made when the host enrols (ADR-025
    decision 17), so no file can hold it.

    | Option | Result |
    |---|---|
    | (a) The runner records the agent id of each host of the lab, and the grader puts it into the reference before it compares | The truth stays a file of the repository; a run without the id gives an error and no row |
    | (b) The grader takes any `host:` reference | Right for a wrong host |
    | (c) The product takes an id from the lab | Not the product that ships |

    Taken: (a). The comparison stays that of the text, and reads the answer and the truth alone.

19. **The runner opens no truth file**, so it records every alert with its rule and its time, and the
    grader finds the one of `rule` in the window. An alert of that rule outside the window is
    `no-alert`.

20. **Three answers that the table of decision 8 left open.** With an alert in the window and no
    answer at all, not even a digest, the run is `no-answer`: the product failed, and the estate did
    not. Where the truth is `none`, names that gave no reference are `wrong`, since only `unknown`
    says that there is no cause, and so is a suspect change that was on no list.

21. **The reason of a `void` begins with `fault:`, `heal:` or `leak:`**, so that a reading can say how
    many were leaks (decision 4). The grader searches the stored transcript and answer itself, whatever
    the runner found. A record with an answer and no transcript is refused, since nothing would have
    been searched.

22. **The hash of the case set** (decision 8) is over one line for each file, its SHA-256, two spaces
    and its name below `lab/eval`. So anybody can repeat it there:
    `find cases truth -type f | LC_ALL=C sort | xargs sha256sum | sha256sum`.

23. **The grader is the program `lab/eval/cmd/grade`** (decision 1) with three commands: `lint`, `run`,
    from the records of the runner to `results.jsonl`, and `table`, which prints the reading. `table`
    refuses rows of two graders, case sets, products or readings, two models in one arm, more than one
    void in ten, and a row without the repository, the full revision, the licence tag and the
    quantisation of its weights (decision 12). It reads the lab, and refuses rows of another case set,
    and an arm that lacks one of the three runs of a case (decision 10) or has it as a `void` alone,
    since each would raise the rate unseen (2026-12-24).

24. **The rules that a case may name are the 15 of ADR-026**, since the estate runs the product as it
    is released. So a case with no fault needs one that fires on it too, such as the memory of a node
    under a planned load. Several rules of a host hold their condition for longer than the wait that
    decision 10 counts with, that of filesystem space for 30 minutes, so `firstAlert` of such a case
    starts there, and a reading takes longer than the estimate by that much for each. No threshold
    or time is shortened for the lab, which would measure another product. The sample cases in
    `lab/eval/testdata` show the form of the files, and their times are made up.

25. **What the model wrote is searched for the names of the lab alone** (decided 2026-12-24 under the
    owner's delegation of 2026-12-05; version 2 of the grader). `inject`, `injector` and `chaos` are words of the trade: a wrong
    answer about the injector of a mesh was a `void`, and so in no rate. A step of the kind `model` and
    the answer are searched for the account, the login service, `aiops-lab`, the id of each case and
    the words that the case adds. The note on a call that the loop refused is such a step, since it repeats
    a name or a field that the model made up. What the model was given, the first message and each result
    of a tool, is searched for every word, so whoever read one of the three is still found.

    | Option | A wrong answer with such a word | An answer that read a leak |
    |---|---|---|
    | (a) As above | Wrong | Void by the step in which it was read |
    | (b) Every word everywhere | Void, and in no rate | Void |
    | (c) The answer is not searched | Wrong | An id that came by a way that no step shows passes |

    Taken: (a).

## Addition of 2026-12-24: `aiopsctl eval` and tier V0

Decided under the owner's delegation of 2026-12-05, when the command, the file `eval.yaml` and the
runner of tier V0 were built.

26. **`aiopsctl eval <dir> <reading>`** makes a reading (decision 1). `eval.yaml` in `<dir>` says:

    ```yaml
    version: 1
    cases: ../../eval/testdata/lab     # what the grader gets: the directory of eval/cases and eval/truth
    runner: {package: ., args: [run, transcripts]}
    grader: {package: ../../eval/cmd/grade}
    ```

    - *Each program is a main package of the checkout*, by its directory, and the command builds both
      before it starts either. So the two are of one checkout, as decision 1 asks. (a) As stated;
      (b) a command line that the file holds, with which a grader of last week can grade the product
      of today. Taken: (a). A module path, a pattern and a flag are refused, since go would fetch or
      obey them.
    - *The grader first lints the cases.* Then the runner gets its arguments and the name of the reading,
      and writes the records to its standard output, and the grader gets `run` and then `table`.
    - *`<reading>` is a new directory, and its name is that of the reading.* It keeps `records.jsonl`,
      `results.jsonl` and `reading.md`. A reading takes a day or two, so nothing is written over one, and what
      was written before an error stays.
    - *`--again` makes a reading from its records*: it runs no case, and fails where the grader and the
      case set of the checkout give other rows than were kept.
    - *The row is one of `aiops-cli`.* The command starts its programs itself and calls no method of
      `operations`, which is an exception to ADR-061 decision 20: decision 1 says that the command
      starts them, and a definition would have a method with one caller and no other implementation.
    - An interrupt reaches the runner, which has four seconds. A command has five (ADR-061 decision 5).
      A fault that is then left on the estate is what `heal` of the next reading finds.

27. **One package fills a record**, `lab/run/collect`, for every runner: out of the record of a run, its
    steps and its checked answer, as `agent-runs` keeps them. It reads the last attempt alone, since
    the steps of an earlier one are void. A read is `empty` where the tool says nothing, or has a line
    that is `tools.Nothing`, "Nothing matched.": each first-party read tool writes it in the place of the data,
    and may say below it what that means. (a) As stated; (b) a field of the result, which the wire
    form, the transcript of a run and each remote tool would have to carry for this one reader. Taken: (a). It computes the doubt signals of `09` section 5.1,
    which the product computes too whenever an answer is read, and names them `suspect-not-listed`,
    `unresolved`, `not-alerting`, `no-evidence` and `no-confidence`.

28. **The runner of tier V0 is `lab/run/replay`**, and `lab/run/replay/eval.yaml` makes its reading.

    | Option | What a pull request sees |
    |---|---|
    | (a) `harness-native` and its four rows as they ship, the four first-party read tools, `llm-provider-replay`, and a dispatcher of the lab over `harnesses.Play` | Every change of the loop, a row or a text; needs no database |
    | (b) The rows of `agent-runs`, `llm-gateway` and `tools` too | The same of the loop. `aiopsctl eval` then needs a PostgreSQL, and the three have their suites on one |

    Taken: (a). `harnesses.Play` is the code by which every dispatcher plays a run. The run through all of the
    real rows on a replayed model is the exit of S8a, `TestTheQuestionOnAReplayedModel` (2026-12-24).

    - *A transcript* is a directory `<case>-<run>`: `run.yaml` with the alerts, the changes, what
      each store answers to a query and the caps, and a cassette. `pillar.yaml` beside them has what they share.
    - *Every request is compared.* The replay answers the request that its cassette holds and no
      other, and a run that makes fewer than it holds fails too, as does a cassette with an answer whose
      request nobody recorded. The tier is in no request to a provider, so it is compared with that of
      `run.yaml`, `standard` where the file has none. Whoever means a change runs
      `replay record <transcripts>`, which keeps each answer and writes the requests as the loop now makes
      them; the difference is in the pull request.
    - *There are nine transcripts*, three runs of each sample case, so that the whole way to a table is
      walked: a faulty call, a tool that is withdrawn, the repeat guard, compaction, the cap on calls, a
      text that is no answer, the wrap-up, a `wrong`, an `unresolved` and an `unread`. All are written by
      hand (decision 9). A row needs weights, so the model is called
      `aiops-platform/written-by-hand` with a revision of zeros: its table says that the parts work
      together, and nothing of a model.
    - *The product of such a row* is the runner, which holds the loop: the commit of the checkout and the
      SHA-256 of the program.
    - *The read tools are those of the product* (added after the review of 2026-12-24, which found that a
      change of their descriptions or answers passed the tier). The site mounts the rows of
      `tool-metrics-query`, `tool-logs-query`, `tool-traces-query` and `tool-kubernetes-read`, and every run is
      offered their four specs, so a change of a description or a schema changes each request. A transcript
      says what the metrics and the logs store answer to a query, and the tool makes the text of it. The
      reading of the wire form of a store is that of `metricsquery` and `logsquery`, whose suites hold it. No transcript calls the other two yet, so the form of their answers has the tests of
      those plugins alone; the first transcript that calls one brings its store.
    - *`context-pack` and `rca-contract` are mounted since 2026-12-24*, over the incident of the transcript:
      `run.yaml` has its alerts, with the start and the summary of each, and the changes that the ledger
      has for it, and the first message is what the row builds of them. The stand-ins of the two are gone.
    - *The tools and the texts of the pillar are those of the product too, since 2026-12-24.* The runner reads the persona, the
      rules, the notices and the runbooks out of `dist/bundles`, and mounts `content`, `tool-change-lookup` and
      `tool-runbook-fetch` beside the read tools. `run.yaml` no longer says what a tool answers, so a change of the
      output of a tool is in the requests as well. `tool-oncall-who` alone is left out: a run is offered it where the
      tenant has an on-call provider, and no transcript has one.

## Addition of 2026-12-25: the estate, the 24 cases and the runner of the live tiers

Decided under the owner's delegation of 2026-12-05, when `lab/estate`, `lab/host`, `lab/app`, the cases and
`lab/run/live` were written. No cluster, machine or model has run them yet: the tests use stand-ins, and
the runner has made a reading on a real process of the product with its database.
`lab/README.md` is the page for whoever makes the first reading.

29. **The tools of decision 5 at their pins** are in the register as `kind`, `qemu`, `fedora-cloud-base`,
    `lab-gitops`, `lab-git` and `lab-model-server`, and their licences in the licence record section 19. One
    is new, and admitted here by name since its licence text is outside the allow-list:

    | Need | Tool | Licence | Instead of |
    |---|---|---|---|
    | The session of the runner on the host | The client of OpenSSH of the machine of the lab, entry `lab-ssh`. The server is that of the image | That of OpenSSH, with permissive texts beside it | A client in Go, which is a module more in our graph for a program that no artifact has |

    The release of the controller has seven of them. The lab applies its manifest as it is, takes four away and
    runs the other three at their digests.

30. **The host has two networks.** `site0` leads to the gateway and `desk0` to the runner alone, so a case can
    take the network of the host down and still be healed. The runner enters by `aiops-lab-login.service`, an
    `sshd` with a configuration of its own and no session of PAM, whose log namespace keeps its lines out of the
    journal that the agent reads. The service manager writes lines about a unit too, and these do not go to
    the namespace, so `LogLevelMax=emerg` keeps them from being written for the unit and for the journal of its
    namespace. The first boot names the account in its lines: its journal is removed before the agent comes. The check
    before a reading looks back over a day, which is as far as a runbook has a run read.

    A change runs as `systemd-run --unit=config-apply --pipe`, so the script comes in on standard input and is
    stored nowhere.

31. **The 24 cases.** Ten rules of a host and of a node watch the same five conditions, and the node of a
    `kind` cluster is the machine of the lab itself, so no case is on a `node-` rule, the example of
    decision 24 among them.

    | Path | Cases with a cause | With none |
    |---|---|---|
    | `git` | 9: an image that is not there (leg A), a wrong database, too little memory, a wrong path of a probe, a probe that forgives nothing, an unknown flag, no room, an old table, a setting of the database | |
    | `app` | 3: a full volume, connections that are kept, a worker that stands still | 2: a stock take, a shop that is closed |
    | `host` | 8: two on space, two on memory, two on a host that is not heard, one on a read-only volume, one on the clock | 2: a planned batch, the window of a backup |

    - *In one case the cause alerts nowhere*: a service holds the connections of the database, and the job of
      another workload fails. With the four that have no fault that makes five cases in which naming what alerts is wrong.
      **In the other 19 it is right**: an answer that reads nothing and repeats the entity of the alert is right in 79 % of the
      cases, which is about what decision 10 expects of a model. (Corrected 2026-12-25; the text said that it was no way to pass.) So
      a truth names in `alertsOn` what alerts where that is not the cause, and the table of a reading says the 19 of 24 and gives the
      rate of the other five cases apart, some 15 runs in an arm: by that column a reading tells a model that looks from one that
      repeats. Options: (a) as stated; (b) more cases whose cause is not what alerts, which are to be built and run on an estate
      first, and which join with the next case set. Taken: (a) for the first reading, decided under the owner's delegation of 2026-12-05.
    - *Where there is no fault, the estate says so in its lines*, as a customer's would. The change is of no commit,
      since a commit that pauses a worker is the cause of its alert.
    - *The window of a truth* begins with the time for which the rule holds its condition. For space that runs out it
      is wider: the rule draws a line through six hours, in which a step shows after about a quarter of an hour.
    - *Each script is run by a test* against stand-ins of the programs that it calls: the fault is not there, takes
      hold and is gone again, and what a commit changes is the workload that the truth names. Whether the
      alert fires in its window is for the first run to show, and a case that is mended then is another case set.

32. **A record holds every incident of the time of its case** that decision 19 left open. A full volume of a
    database stops the job of a report too, which is an incident of its own.

    | Option | Which answer is graded |
    |---|---|
    | (a) The runner takes the first incident | That of whichever rule was faster |
    | (b) The runner reads the rule in the truth file | The right one, and decision 4 is gone |
    | (c) The record has them all, and the grader takes the one with the first alert of `rule` | The right one |

    Taken: (c). The leak check reads every transcript, and a row says how the other investigations ended. No outcome of a
    record that could be read before is another one, so the version of the grader stays.

33. **The runner of the live tiers is `lab/run/live`**, and its `eval.yaml` makes the reading of V1.

    - *`site.yaml` says where the site and the estate are*, and is in no commit. The runner refuses what the grader
      would refuse two days later: a commit that is cut off, weights with no licence.
    - *It only reads the product.* The incidents come from `/v1/incidents` with a service token of the role
      `viewer`, and it calls no route that writes. No route serves the steps of an investigation:

      | Option | Result |
      |---|---|
      | (a) Read the tables of `agent_runs`, in a transaction that only reads | The product stays as it is released; a change of that schema breaks the runner, and a test on the real process says so |
      | (b) A route for the steps | A route of the product for the lab alone |

      Taken: (a).
    - *It waits for the investigations of all incidents* and three minutes more for another one, and does not know
      which alert is meant. A case whose alert comes later than that behind another one of the same fault says so
      itself (`settle`, 2026-12-27: the jobs of the report fail minutes before the alert of the database holds, and
      two tries ended as `no-alert` for it). The next case waits until no incident is open, but those of a control, which may
      never end. An incident that stays open makes the next run a `void` of `heal:`.
    - *A void is run again at once*, three times at most. Then the estate is not fit, and the reading ends.
    - *A reading that broke off goes on* from its records in a new directory (`keep`), of the same product and weights
      alone. The first step of an arm heals whatever is left.
    - *Several estates* each make a part, and the grader takes the records of all of them together.

34. **The server of an arm names its model `<owner>/<name>@<commit>`**, which `weights.sh` does after it has checked
    each file by its hash. The runner asks the server for its models and its version before an arm, so a row
    names no weights that did not answer. An alias of a server fitted three repositories in the spike of
    2026-12-23. The script refuses a file of code, an option that loads one, and a file that nobody listed.

35. **The way out of the second arm** is closed by a chain of the packet filter for the networks of the site, before
    its model is bound. The attempt of decision 11 is made from the network of the kernel around each
    case-run, and from the machine itself first, since an attempt that fails everywhere shows nothing. A row
    has `noEgress` only where both attempts failed.

36. **Leg E is judged by code**, `lab/eval/accept`, which the grader runs as `accept` and `aiopsctl eval` where
    `eval.yaml` has `accept: true`. It is a pure function of the case set and the rows:

    | Condition of decision 9 | Read as |
    |---|---|
    | At least 24 cases | 12 of a workload, 8 of a host and 4 with none |
    | Every case-run ends without a harness error and inside its caps | Its investigation, and that of every other incident of it, was stopped by `done` or `repeat`. A run with no answer or one that was skipped misses it. One with no alert of its rule has none of its own, and those of its other incidents count (decision 38) |
    | The case of leg A is right in 3 of 3 on the default binding | On the arm that is called `default` |
    | The baseline of both arms is recorded | Two arms of two publishers, one of them with `noEgress` on every row, in rows that `table` takes, and in neither more than one case-run in ten with no alert (decision 38) |

    No rate is a condition. A floor of accuracy is the owner's to set after the first reading, and joins the table
    then.

37. **How long a reading takes**, by the times of the rules: some five and a half hours of waiting for alerts in one round of the 24
    cases and about as long for the rest, so about 60 hours for the six rounds on one estate and 15 on four.
    Decision 10 had 29 to 48. Each record has the seconds of its case-run in `elapsed`.

38. **What the judge of leg E reads** (2026-12-25, the review of the release; decided under the owner's delegation of 2026-12-05).

    - *An investigation with no transcript is in the record.* `ended` says how it stands: `failed` or `denied` before it came to a harness,
      `waiting` or `running` when the runner gave it up, `not-started` where an incident with the policy `automatic` had none. The row has
      it among `others`, and leg E is not met. One that is cancelled since its incident ended first was not due.
    - *Where no alert of the rule fired, no incident is that of the case*, and `others` has every investigation, the first one too. Before, the first
      incident of the record stood for it, so one that the harness failed was in the row and refused by nobody.
    - *More than one case-run in ten with no alert, of those of an arm that are not void, is no baseline*: the bound that decision 8 has for a reading and its voids.
      One rule that does not fire leaves 3 of 72 and is a fault that its column shows; three leave a rate of the cases that are left. (a) As
      stated; (b) no graded run at all as the only bound, with which 3 of 72 were a baseline. Taken: (a).
    - *The version of the grader stays*, since no reading was made with it and no outcome is another one.

39. **The cases were tried before the first reading** (2026-12-27; decided under the owner's delegation of 2026-12-05).
    Each case ran on a real estate first, and what that showed was mended. So the first reading is of a product whose
    makers saw it on these cases, and its table says so.

    | What was mended | Of what kind |
    |---|---|
    | The controller of the estate sent its notices with no token; a case healed before its own alert; a check after a case looked once | The estate and the runner. None is of the product |
    | The time of an old change was that of the last look of the controller; an almost full filesystem gave no alert the second time | The product, for every site |
    | The message did not say which labels name a thing, nor what `unknown` is for | The contract, which the grader reads and the model was not told |
    | The database of the shop writes down who connects, as many do | The estate: without it nothing showed the cause of `orders-hold-connections`, and a right answer was a guess |

    *The reading is no gate of 0.1.0 (the owner, 2026-12-27):* "I only need it to work through the right flow", and
    which model does well is for users to try and to share. So leg E stays "not run" where it is reported, the notes
    give no number, and decision 11 holds for a reading of ours whenever one is made. What stands for the flow is leg A,
    live. One more reason came out of the tries: an answer that repeats the thing in the alert is right in 19 of the 24
    cases, so a rate over this set says little about how well a model investigates.

    No text of the product names a case, a thing of the shop or a cause. An answer that was wrong on evidence that was
    there stays wrong, and nothing is mended for it.

## Addition of 2026-12-29: the cases of the board, and an arm that nobody pinned

ADR-070 lets a user try a model and share the result. Of this record it changes three points and no other:

- *Decision 12, the weights.* `eval.Model` has a second form, `unpinned`, with a name that its user chose and with no
  revision, licence or version, since nobody checked one. The conditions of decision 12 hold as before for each arm of a reading.
- *Decision 23, the grader.* Six cases have the tag `short`, so the case set has another hash. No reading was made with
  the old one, and the version of the grader stays, since no outcome is another one. `table` refuses an unpinned row, and
  so does leg E.
- *Decision 33, the runner.* `try` takes an unpinned arm and does not ask its server what it has loaded. `run` refuses
  it before anything runs. `try` ends such an arm once the budget of the day cut an investigation, or one still waits when the
  runner gives it up. `bind.sh` takes a price, a limit in dollars a day and two settings of the provider, and with its five
  arguments writes what it wrote before.

## Part two (open, P2 start)

The fault engine and its host daemon (`09` A2 has Chaos Mesh as the working choice); the generator of
the catalogue, which writes the files of decision 7; the noise floor over case-runs and the size that
follows from it, some 300 case-runs in an arm to see 7 points; the release report and its gate; the
table with two rule sets; and whether the published demo shop of decision 6 replaces ours.

## Consequences

- `08` section 5.3 gains the tools of decision 5.
- Tier V0 needs `lab/eval`, `lab/run/collect` and `lab/run/replay` and nothing else of the lab, so S8a has
  its gate before an estate exists.
- The runner needs root on the host that carries the virtual machine and the cluster. It is a
  maintainer's machine and never a runner of CI.
- A reading says what the product did on a kind estate. The first real estate will be worse, and
  nothing here measures by how much.
- Injection through a deployment gives the product a change to suspect, as a customer's would. The
  cases with no deployment are there so that naming the last change is not a way to pass.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
