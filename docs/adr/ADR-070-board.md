# ADR-070: The board, where users share how a model did

- Status: **decided 2026-12-29 under the owner's delegation of 2026-12-05**, for the version after 0.1.1. The owner asked
  for the board and settled three points of the proposal of 2026-12-27: files from outside may be merged, in the
  directory of the results alone; the project names, lists and recommends no model; a rate is no gate of a release.
- Scope: what a user runs to try a model, what is shared of it, who checks what, the order and the page, and the settings
  that the provider and the runner need for it.
- Related: ADR-027 (the cases, the runner, the grader, the noise), ADR-012 (the budget of a day), ADR-050 (contributions
  from outside, open but for these files).
- Basis: the code of 0.1.1 was read. The times are those of the tries of 2026-12-27 (ADR-027 decision 39). The short way
  of decision 1 has run nowhere yet.

## Context

The owner: "I only need it to work through the right flow", and users who test the platform with a model of theirs push
the result to share it. The lab has 24 cases, a runner and a grader. At 0.1.1 they give a user no row:

- **The way is for a maintainer.** `lab/README.md` asks for KVM, a virtual host, an OpenID Connect issuer and some thirty
  commands, and one round of the 24 cases takes about 11 hours.
- **Most models are refused.** The runner takes vLLM alone (`lab/run/live/settings.go`, `check`), the grader Apache-2.0
  or MIT weights at a full commit (`lab/eval/grade.go`, `Check`), and `bind.sh` a name with a commit and the price 0.
- **Some servers of the OpenAI-compatible API refuse our requests.** The last request of a run asks for `json_schema`,
  which not every server has. Some models think by default and then want fields sent back that the provider drops, or
  need a field of their own to stop it.
- **The rate of the whole set says little.** An answer that reads nothing and repeats the alert is right in 19 of the 24
  cases, and in 11 of the 14 that need only the cluster.

A user has a model and an hour. A board that asks for a day gets no rows.

## Decision

### The way of a user

1. **Six cases on one machine, by one script.** `lab/run/live/short.sh` has three commands: `up` makes an empty site, the
   cluster and an issuer, and asks the model one question, once its server has taken the two requests of decision 6; `run` makes the rounds, grades them and writes the file to
   share; `down` takes all of it away. A row is one to three rounds.

   | Step | Of the user | Of the machine |
   |---|---|---|
   | Get the release and the checkout of its tag | 10 minutes | |
   | `up` | 3 minutes | about 30 minutes, not measured. The first start of a site alone takes 5 to 10 |
   | `run`, one round | 1 minute | about 1 hour 45: a case with its wait took 14 to 20 minutes in our tries |
   | Read the file, open the pull request | 5 minutes | |
   | `down` | 1 minute | some minutes |

   So the hour of a person is enough, and the machine works for two and a half. In the first hour the site stands, the
   model has answered a question, and the first case runs. A run that broke off goes on where it stopped.
   *Not taken:* the 14 cases of the cluster, some 4 hours, or all 24, 11 hours with KVM; the recorded transcripts of tier
   V0, which take a minute, but whose stores answer the queries of the transcript and no others; three cases, about 50
   minutes, too few to say anything.

2. **The six are chosen so that repeating the alert is right in three.** They have the tag `short` in their `case.yaml`.

   | Case | What alerts | What is right |
   |---|---|---|
   | `report-old-table` | The job of the report fails | The report |
   | `orders-hold-connections` | The same | Another service, which holds the connections |
   | `report-shop-closed` | The same | No cause: the shop is closed |
   | `worker-unknown-flag` | The worker is down | The worker |
   | `worker-stock-take` | The same | No cause: a stock take |
   | `checkout-bad-image` | The checkout is down | The checkout |

   One alert stands for three answers and another one for two, so no answer that reads nothing is right in more than three.
   One that always says unknown is right in the two with no cause, so decision 19 shows that count beside. All six need the cluster alone, and
   their alerts come within 14 minutes. The tag makes another case set, and no reading was made with the old one.

3. **The lab gets an issuer of its own**, `lab/estate/people`, a small program with a certificate that it signs itself. It
   runs as a container beside the site, whose kernel is told to trust it. The site stays as it is released: its people come
   by `identity-oidc`, as anywhere. *Not taken:* an issuer of the user, the hardest part of the old way for one person; the
   key of the site operator, which may manage plugins and nothing else (ADR-067 decision 9).

4. **`up` never touches another site.** It refuses a machine on which the compose project of `self-host-full`, a cluster
   `shop-east` or a service `shop-git` exists or a program has one of the ports 3000, 6443, 8080, 8081 and 8443, and a
   directory that is not empty. `up` and `run` both refuse a checkout that is not at the tag of the release, or in which a file
   was changed or, below `lab`, added: the cases, the runner and the grader come from there. After a restart of the machine
   `run` starts the server of the Git tree again by `lab/estate/up.sh`, since that is a unit that does not outlive one. `down` removes what stands in the directory that `up` made, and
   keeps the records and the file to share. The update check of this site is off, since it is no installation.

5. **What it needs:** Linux on x86-64 with systemd, Docker with Compose, `sudo`, Go, Git, Helm, `curl` and `openssl`, and the 8
   processors and 16 GiB that a site asks for, with some more memory for the cluster, which nobody measured. No KVM, no
   name in a DNS and no public address.

### Any model

6. **The provider gets two settings**, and the defaults stay as they are. `answerFormat: json_object` asks for that format
   and writes the schema into the request as text. `extra` is a JSON object with more fields of a chat request, for what a
   server has of its own; it may name none of the fields that the provider writes. A question of a person has no
   schema, and the last request of an investigation has one and no tool. So `up` sends the server one request with a tool and
   one with the answer format, both with the fields of `extra`, before it makes anything, and ends where one is refused. The
   key goes to `curl` on standard input. *Not taken:* a switch for each server,
   which would be a list of vendors; carrying the thoughts of a model back to it, which changes the SDK and the stored
   steps, and waits for whoever needs it.

7. **An arm that is not pinned says `unpinned: true`.** It has a name that its user chose, `server` as `hosted` or `own`,
   and, if the user likes, the quantisation and whether the model thinks. It says too what the site was told: the
   tokens that the model takes and answers, the answer format, and whether `extra` was there. It has no revision, no licence and no version,
   since nobody checked one. `eval.Table`, `live run` and leg E refuse such an arm, so a reading of the project is as strict
   as before. *Not taken:* pinned rows beside these. Nobody checks a commit that a stranger writes.

8. **`bind.sh` takes a price, a limit in dollars a day and the two settings.** The price is needed, as everywhere, and the
   limit is 20 dollars where nobody gives one. In our tries a case read from 23,000 to 816,000 tokens, and one
   investigation is capped at a million. So 20 dollars may not last for a round at more than 4 dollars for a million tokens
   in, or for three at more than 1.30, and the guide says so. `try` ends an unpinned arm once the budget cut an investigation,
   or one still waits for it or for the server when the runner gives it up: the next case would fare no better.

### The file

9. **The board is a directory of this repository.**

   | Path | Of whom |
   |---|---|
   | `lab/board/results/<version>/<name>.json` | Users, one file for each result. The only place where files from outside are merged |
   | `lab/board/releases/<version>.json` | Maintainers: the commit, the digest, the case set, the grader and the six cases of a version, by `board open` |
   | `lab/board/README.md` | The page, by `board page` |

   Old results stay valid when `main` changes a case, since each is held against the record of its version.
   *Not taken:* a service, a site or a second repository, each of which somebody has to run; an issue form, whose text a
   maintainer would have to turn into a file.

10. **The form is closed.** A result, with invented numbers and five of its six runs left out:

    ```json
    {
      "version": 1,
      "shared": "2027-01-15",
      "commit": "1111111111111111111111111111111111111111",
      "digest": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
      "caseSet": "3333333333333333333333333333333333333333333333333333333333333333",
      "grader": "2",
      "model": {
        "name": "example/model-a",
        "server": "hosted",
        "thinking": "off",
        "contextTokens": 32768,
        "answerTokens": 4096,
        "answerFormat": "json_schema",
        "extraFields": false
      },
      "notMeasured": 0,
      "runs": [
        {
          "case": "checkout-bad-image",
          "outcome": "right",
          "ended": true,
          "toolCalls": 7,
          "tokensIn": 61200,
          "tokensOut": 2100
        }
      ]
    }
    ```

    Every text is of a closed list or a strict form, and none is free. `ended` says that the investigation was stopped by
    nothing but itself, so it is false where the guard against repeats ended it. The tokens, the answer format and the extra
    fields are there because they move the score: a run ends where what it read does not fit. What the fields are stays at home.

    `notMeasured` counts the runs that were void or had no alert, and those that say nothing of the model: the budget of the
    day stopped them, or they have no answer and no request of them was answered, unless the runner gave them up while they ran.
    `run` makes each of these again. A run in which the server answered and then refused is of the model with its server, and
    counts. *Not taken:* another outcome of the grader, whose version would move for a case that no reading of the project has.

11. **Never shared:** the records, the transcripts, the answers and any other text of a model; the reason of a void, which
    can hold a path or an address; the reference, which can hold an id; the names of the reading and the arm; the address
    and the key of a server; the id by which the server knows the model, which may name an account. `share` fills the
    file field by field, so a new field of a result cannot slip in, and a test puts a secret into every text of a result
    and looks for it in the file.

12. **No program of ours sends anything.** `run` prints a link that opens the editor of the repository at the right path,
    with an empty file. The user reads the file, pastes it and opens the pull request, with no clone and no fork by hand.
    The link holds the version and the name of the file, and nothing else of the result. The name is that of the model, cut
    at 70 characters, the day and eight digits of the SHA-256 of the file, so two results of one model on one day do not meet.

### The checks

13. **`share` and CI hold a file to the same function**, and `share` writes nothing where it refuses. It refuses:
    - a file that is not byte for byte what `share` writes, but for the space around it. So an unknown key, a key that is
      there twice, a comment and a hidden character have no place;
    - more than 8 KiB, a file that is no plain file, a name of another form;
    - another commit, digest, case set or grader than its version has, or a version that is not open;
    - cases that are not exactly the six, each one to three times and all equally often; more than 1,000 runs that were
      not measured, a bound for the form alone, since a lab may spoil many before it is mended;
    - a name of a model outside its form, or one that holds an IPv4 address, ends in a port or has a host name before the slash;
    - tokens or an answer format outside their form. A host name alone looks like a name of a model, so `run` prints the name
      once more, and says that everybody will read it.

    A file is read as data and never run, and an error quotes nothing of it but its name.

14. **CI runs the check twice:** as a step of the job `hygiene`, which answers within a minute or two of its start and has no
    secret on a fork, and with all tests in the job `test`. GitHub may hold both for a first contribution until a maintainer
    approves the run. CI sees a file when it is public already, so it cannot take a leak back.
    That is why `share` checks first and the user reads.

15. **A maintainer looks at three things,** and approves the run of the workflows after the first: the pull request adds one file below `lab/board/results` and changes nothing
    else; the name is that of a model and no advertisement, person or insult; the check is green. After the merge the
    maintainer runs `go run ./lab/board page lab/board` and commits the page. *Not taken:* the page in the pull request of
    the user, where two at a time would collide; a bot, until this becomes a burden.

16. **What no check shows, and the page says:** that the runs happened, which model answered, and whether worse rounds were
    left out. The cases with their answers are public. Nobody checked the rows.

### The page

17. **Places are ranges, and the case is the unit.** Two rows are clearly apart when the difference of their rates is at least
    `sqrt(2/c)`, for `c` cases: two standard errors at a rate of one half, where they are widest. A second round asks the same
    six questions again, so it adds no case and moves no bound. For two rows of equal size that is 4 more right of 6 runs, 7 of
    12 or 11 of 18. Many rows are many pairs, for which nothing is allowed, and the page says that some stand apart by chance. The place of a row goes from one more than the
    rows clearly above it to the rows that are not clearly below it. *Not taken:* the places 1, 2 and 3, which would be
    chance; the runs as the unit, by which three rounds of a model that answers alike each time would beat one round of it.

18. **What a row says:** the place; the name; who serves it; the tokens that it takes and answers, the answer format and
    whether there were extra fields; how many runs went through the flow, which means that the
    investigation ended by itself with an answer that could be read; how many were right; how many of those where the alert
    is not the answer; the rounds; the runs that were not measured; the calls of a tool and the tokens of a run, each a
    median; the day. The flow is what the owner asked to see, and it gives no place.

19. **Each table ends with two rows that are no model:** "Repeats the alert, reads nothing", right in 3 of 6 and in 0 of 3
    where the alert is not the answer, and "Always says unknown, reads nothing", right in 2 of 6 and in 2 of those 3. The
    record of a release says for each case which of the two is right. No row can be clearly above the first one, not even one
    that is always right, however many rounds it has. The page says so.

20. **The project adds no row of its own**, gives no example with a name that exists, and never says best, winner, verified
    or recommended. The page stands with no row until a user shares one. Two results of one model stay two rows. Each
    version has its table, the newest first, and no two versions are compared.

## Tests, one for each promise

| Promise | Test |
|---|---|
| The six cases are those of decision 2 | The tag is on six cases, all of the cluster alone, and three of them are right by repeating |
| A reading of the project stays strict | `Table`, `live run` and the settings refuse an unpinned arm where a pinned one is asked for |
| Nothing leaks | A secret, a path and an address in each text of a result: none is in the file |
| The form is closed | A table with one refused file for each rule of decision 13, among them a link that points elsewhere, markup in a name, a key twice and a number that is too large |
| The order | Rows whose places are known, with different numbers of rounds, and the numbers of decision 17, which more rounds do not move |
| The files of the repository | The check over `lab/board` as it stands, which CI calls |
| The provider | Each setting in the body of a request; a field that the provider writes itself is refused, and the error does not quote the value |
| The issuer | A token of it passes the verifier of go-oidc, over its own certificate |
| The script | It refuses a machine with a site or a port in use, another checkout and a server that refuses a request, with the key in no argument. `run` asks for what is missing and for nothing else, by the rule of `eval.Result.Measured` |
| The budget | `try` ends an unpinned arm on an investigation that still waits, and keeps its record |

## Consequences

- A row is a weak statement. It shows that the platform works through its flow with that model on six made-up faults. The
  release notes and the README keep saying that how often the agent is right is not measured.
- `lab/eval` and the provider grow, and four line caps move.
- The first row can come with the first version that has `short.sh`. After its release a maintainer runs `board open` with
  its commit and digest, in the change that brings the documents to that version.
- No version is ever closed: a result of an older one stays welcome.
- ADR-050 stays open for every other file from outside.

## Not verified at this date

`short.sh` has run on no machine: the way from nothing to a first case, its half hour, the memory of the site with the
cluster beside it, and whether a server takes the two settings are for a first try. That the pods of the cluster reach
the gateway by its name on the network of the site follows from the notices of the controller, which come that way. The
editor link was not tried with an account from outside. `run` after a restart of the machine was not tried, nor how many
servers take the two requests of decision 6. The real schema of an answer is larger than the one that `up` sends. The times
are of one kind of machine and two models.
