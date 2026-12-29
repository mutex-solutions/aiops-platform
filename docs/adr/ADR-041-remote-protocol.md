# ADR-041 (provisional): The remote protocol at major 0 and the identity of a remote instance on a single-tenant self-host

- Status: **accepted 2026-11-29, provisional: it is ratified for the policy
  callbacks of S5 on 2026-12-24 (the addition of that date under decision 35) and is
  ratified at S4b for one tenant per connection and activations across replicas
  (decision 35). Answers recorded 2026-11-27, 2026-11-28, 2026-11-29, 2026-11-30,
  2026-12-01, 2026-12-02, 2026-12-03, 2026-12-04 and 2026-12-05, with the owner's
  second answers of 2026-11-28; the three runs of decision 38 recorded 2026-11-27, and
  the two rows of the third run that were left, with the run of the count of decision
  56 under load, recorded 2026-11-28. Questions
  Q15 to Q29 are answered, Q25 to Q27 by the owner answers of 2026-11-29, and Q28 and
  Q29, the two points that the owner answers of 2026-11-30 on group 1 left, which the
  section "Questions for the owner after the addition of 2026-11-30" put to the
  owner, by the owner answers of 2026-12-01 on group 1. By the answer to Q27 the ADR is
  accepted once Q25 and Q26 are answered and the three records still agree; the section
  "Reading of the records of the owner answers of 2026-11-29, and acceptance" reads the
  records of those answers in this ADR and in the S2b parts of ADR-047 and ADR-061
  against each other, finds that they agree, and sets the ADR accepted.** The project
  owner answered all 14 questions on 2026-11-27, each with its recommended option, Q9
  while nothing is published; the section "Owner answers of 2026-11-27" records them as
  decisions 40 to 53. By the answer to Q14 (decision 53) the ADR is accepted only after
  the three throwaway runs of decision 38 are recorded here, and a run result that
  changes a decision comes back to the owner. The section "Runs of decision 38, recorded
  2026-11-27" holds the runs. The certificate form of decision 20 holds as written. One
  sentence of decision 21 and two of decision 31 did not hold as worded, the modes of
  decision 24 held on rootful Docker and were not run on a rootless runtime or under
  SELinux, and the record of the S2b part of ADR-047 gave the same directory other
  modes. Those points were questions Q15 to Q19 of that section; Q20 was the payload of
  `UpdateConfig`, against ADR-034 decision 21, and Q21 the place of the Unix dial of
  decision 28, against ADR-044 decision 45. The owner answered the seven on 2026-11-28,
  each with its recommended option, and the section "Owner answers of 2026-11-28"
  records them as decisions 54 to 60, with a note of that date at each decision that an
  answer revises. That record does not accept the ADR. By decision 58 the two rows,
  rootless Podman with the user kept and the binds under SELinux labels, were run in a
  throwaway virtual machine on the same date, and the section "Runs after the answers
  of 2026-11-28" records them: both hold under the modes of decision 57. That section
  also holds the run of the count of decision 56 under load. It does not accept the
  ADR either. Two results came back to the owner (decision 53): the room that decision
  56 keeps for a reconnect does not hold while calls are being refused (Q22), and under
  rootless Podman with the user kept the instance holds the site user's group, against
  the words of decision 57 (Q23). Q24 asked the owner to confirm that the field `paths`
  of `UpdateConfig` leaves, which decision 59 words. The condition of the owner's
  answer to question Q17 of the S2b part of ADR-061 was run and is not met on the
  network of a unit, so the row of `plugin verify` in decision 27 was not revised and
  that point went back to the owner as question Q24 of that part. The owner answered
  the four later on 2026-11-28, in a second set of answers of that date, each with
  option (a). The section "Second owner answers of 2026-11-28" records them as
  decisions 61 to 64, with a note of that date at each decision that an answer
  revises. That record does not set the ADR accepted. One point of the same answers
  is open and is no question of this ADR: the image that the runner of `plugin verify`
  runs from on the host of an operator, which the record of those answers in the S2b
  part of ADR-061 puts to the owner. Decision 64 names no image. The section "Reading
  of the records of the second answers, 2026-11-28" reads this record against the
  records of the same answers in the S2b parts of ADR-047 and ADR-061, and against the
  run of ADR-047 decision 59 on Podman. The three records agree on every point that
  they share, and no result of that run touches a decision of this ADR. Decisions 61
  and 64 hold two readings that go beyond the words of the chosen options, and the
  reading puts each to the owner, as questions Q25 and Q26; whether the acceptance
  waits for the image of the runner or for the answers on a unit on Podman is question
  Q27. The ADR is not set accepted. The owner answered Q25 to Q27 on 2026-11-29, each
  with (a), its recommended option, in the owner answers of 2026-11-29, which the
  section "Owner answers of 2026-11-29" records as decisions 65 to 67. Decision 61, the
  note at decision 37 and the dial of decision 64 stand as written, and the acceptance
  waits neither for the image of the runner nor for the answers on a unit on Podman.
  That record does not set the ADR accepted, and it lists the edits that the commit
  that does so owes. The section "Reading of the records of the owner answers of
  2026-11-29, and acceptance" is that commit's reading: the three records agree, the
  runs of the same date in the S2b parts of ADR-047 and ADR-061 touch no decision of
  this ADR, and the ADR is accepted on 2026-11-29, with the edits of that list.
  The ADR is provisional by its row in the ADR table
  (`08:1175`): it is ratified at S5 for the policy callbacks, which the addition of
  2026-12-24 under decision 35 does, and at S4b for one tenant
  per connection and activations across replicas. It was proposed before the first
  commit of groups 1 to 3 of ADR-063 decision 30 and of the exit harness, and it is
  accepted before that code merges into `main` (ADR-063 decision 2). Until its
  acceptance it blocked the protocol packages `sdk/remote` and `sdk/remotehost`, the
  proxy plugin and its authenticated dial, the deployment unit, every command that
  reads or writes a credential (`plugin install`, `start`, `enable`, `disable` and
  `remove`), `serve()` and the fixture of the Python SDK, the stubs of the failure
  matrix and `test/remote/`; each of them still merges only once every other text that
  governs it is accepted. The proposal was revised on 2026-11-27 after its review.
  The owner answers of 2026-11-30 on group 1 of ADR-063 decision 30 are recorded by a
  dated addition under decision 35, which names the seam, the files and the entry of
  `sdk/remotehost`. Two points that those answers do not settle were questions Q28
  and Q29 of the section "Questions for the owner after the addition of 2026-11-30":
  how the version that `Identify.version` carries reaches `Serve`, and the numbers of
  the fields of the messages of a definition. The owner answers of 2026-12-01 on
  group 1 answer both, with the other points that the work of group 1 left, and a
  second dated addition under decision 35 records them. The second owner answers of
  2026-12-01 on group 1, on a panic of a hook of the caller of the kernel side and on
  three readings of the protocol, are recorded by a third dated addition under
  decision 35. The owner answers of 2026-12-02 on group 1, on a panic of
  `Peer.ValidID`, a callback answer over 4 MiB, a cancelled callback, the strings of a
  contribution and the sends of the reader of the kernel side, are recorded by a fourth
  dated addition under decision 35, with notes of that date at decisions 10 and 19. The
  second owner answers of 2026-12-02 on group 1, on UTF-8 in the frames of the session
  and on what the reader of `sdk/remotehost` queues, are recorded by a fifth dated
  addition under decision 35, with second notes of that date at decisions 10 and 19.
  The owner answers of 2026-12-03 on group 1, on a `Deactivate` when no `Activate` was
  sent and on UTF-8 in the other fields of type `string` that a side sends, are
  recorded by a sixth dated addition under decision 35, with notes of that date at
  decisions 8 and 10.
  The owner answers of 2026-12-04 on group 1, on `runtime.Goexit` in a function of the
  caller of the kernel side, a frame of the plugin that does not decode, the time of two
  hooks of the caller, an `Activated` or a `ConfigUpdated` over 4 MiB, a panic of the
  code of a plugin, an `Activate` whose id another session holds, the platforms of
  `sdk/remotehost`, `remote.StatusOf`, the numbers of the fields of a definition and a
  second `Hello`, are recorded by a seventh dated addition under decision 35, with notes
  of that date at decisions 7, 10, 19 and 23.
  The second owner answers of 2026-12-04, on the merge gate of a group, `runtime.Goexit`
  in the code of a plugin that `sdk/remotehost` runs, a panic of the hand-off of a
  plugin, gRPC's other refusals of the form of a frame of the plugin and the platforms
  of `sdk/remotehost`, are recorded by an eighth dated addition under decision 35, with
  second notes of that date at decisions 10 and 23, and, for the merge gate, by a note
  of that date at ADR-063 decision 30.
  The owner answers of 2026-12-05, on a `runtime.Goexit` in a method of the error that
  the code of a plugin returns and on where the snake case of a field's Go name splits,
  are recorded by a ninth dated addition under decision 35, with notes of that date at
  two bullets of earlier additions under decision 35.
  The owner answers of 2026-12-05 on group 2, on the 21 points that the plan of group 2
  of ADR-063 decision 30 and the review of that plan put to the owner, are recorded by a
  tenth dated addition under decision 35, with notes of that date at decisions 16, 18
  and 49, at two bullets of the addition of 2026-11-30 and after the list "Left" of the
  section "Reading of the records of the owner answers of 2026-11-29, and acceptance".
  The three points that the review rounds of group 2 put to the owner, on the release
  in the kernel's `Hello`, an `ErrNotReady` at the last lookup and the instance and the
  time of a report in the status of a row, are decided under the owner's delegation of
  2026-12-05 and recorded by an eleventh dated addition under decision 35, of
  2026-12-06, with notes of that date at decisions 2, 18 and 49.
  The three points that the fourth confirmation round of group 2 left to a decision, on
  a report that names a replaced attempt, a refusal of the handshake with a code alone
  and the read of the pin as the handshake ends, are decided under the same delegation
  and recorded by a twelfth dated addition under decision 35, of 2026-12-07, with notes
  of that date at decisions 10, 18 and 26.
  The bound of a run of `plugin verify` of remote code, which ADR-020 decision 34 makes
  this ADR's, is decided under the same delegation with the plan of group 3 of ADR-063
  decision 30 and recorded by a thirteenth dated addition under decision 35, of
  2026-12-07.
  The point of the breaker of a remote row that the work of group 2 left to the owner,
  how the proxy registers each accepted contribution, is decided under the same
  delegation and recorded by a dated addition under decision 35 of 2026-12-07 on the
  breaker of a remote row, with a note of that date at decision 9.
  The two points that the fixes of the lows owed before the exit of S2b met, the `Bye`
  of a step whose bound has passed and a second report of an attempt before its offer,
  are decided under the same delegation and recorded by a dated addition under
  decision 35 of 2026-12-07 on the lows of the exit, with notes of that date at
  readings 2 and 9 of the addition of 2026-12-01 and at decision 18.
  The points that the plan of group 4 of ADR-063 decision 30 puts to this ADR, the
  shapes of the Python SDK that decisions 29 to 34 name and the readings that a Python
  contribution gives to decisions 11 to 19, 31 and 37, are decided under the owner's
  delegation of 2026-12-05 and recorded by a dated addition under decision 35 of
  2026-12-11 on the Python SDK's shapes.
  The addition of 2026-12-14 under decision 35 records how the load deadline of
  decision 16 reaches the proxy (S2b report §4 (v); G5-D27).
  The callbacks that ship at S3 and the travel of logs, which ADR-064 decision 51 sends
  to this ADR, are decided under the same delegation and recorded by a dated addition
  under decision 35 of 2026-12-23, with notes of that date at decisions 8, 9, 13, 16, 19,
  32, 33, 34 and 36.
- Scope: what ADR-063 decision 34 says this ADR settles. The messages of
  `aiops.remote.v0` and which side sends each field of the first message; how the plugin
  learns the chosen major; where the call that carries `Hello` is declared; one stream or
  a service per definition; the encoding of errors across the boundary; the digest of
  the first message (ADR-063 decision 58) and the activation id (decision 63); the
  callback set, with `tools`; the deadlines, the reconnect budget, what brings a proxy
  back and the bounds on what a peer may send; the pinned-key identity of ADR-063
  decision 55, inside the points of its decision 23; the dial of the proxy under the
  lists of ADR-062 decisions 13 and 14; and the scope of the Python SDK. It changes no
  decision of `00-decisions.md` by itself: each point where an answer would change a
  written line is a question below and names the lines it edits.
- Citations: `00`, `01`, `02`, `03`, `05`, `06`, `07` and `08` are the files of
  `docs/architecture/` with those numbers, and `08:1175` is line 1175 of `08` at commit
  `bbfd839`. ADR-063 cites lines at `50665fa`; the lines of `07` it cites are the same
  here, its `08:1292` is `08:1293`, its `00:410-411` is `00:410-413` with the two classes
  of its decision 55, its `00:417` is `00:419` and its `00:777` is `00:779`. "community",
  "harness" and "delivery" are `docs/design/community-first-2026-11.md`,
  `harness-and-upstreams-2026-11.md` and `delivery-bundle-2026-11.md`, cited the same
  way. The plugin record, `docs/design/plugin-system-2026-11.md`, is cited by section. A
  path with a line, as `boot/limits.go:53`, is a file of the repository at the same
  commit. Other ADRs are cited by decision. "Decision n" alone is a decision of this ADR.

## Context

The owner has decided the frame, and this ADR reopens none of it:

- The protocol major is the proto package `aiops.remote.v0`, matched exactly until
  platform 1.0. Inside a major both sides ignore unknown fields, calls and feature names
  (`07:1126`; `00:267`). The additive rule binds from the first community release that
  ships major 0; before it a change is made by an addition to this ADR, with the
  generated code and every plugin of the repository in the same pull request (ADR-063
  decision 62).
- One handshake message, `Hello`, in its own package `aiops.remote.handshake`, opens
  every connection and is frozen-additive. The kernel dials, both sides send the majors
  they speak, the kernel picks the highest common one, and with none both sides log the
  two lists and the kernel closes the stream (`07:1127`). The file
  `sdk/remote/handshake/handshake.proto` is frozen and S2b does not edit it (ADR-063
  decision 6; ADR-060 decision 42).
- The first message of the chosen major carries the plugin id, the version, the manifest
  digest, the activation id, the definitions as `name@major.minor`, feature names and one
  reserved optional field that nothing reads in the community edition. The tenant and the
  row come from the connection certificate, never from a field (`07:1128`).
- The digest is the SHA-256 of the `plugin.yaml` that the plugin was built with, and the
  kernel compares it with the `plugin.yaml` that install kept (ADR-063 decision 58).
- An activation id is (replica id, epoch): the replica id is a random value that the
  process draws at boot, and the epoch is the proxy's own count of its activations in
  that process (ADR-063 decision 63; `07:1161`).
- A volatile config change reaches a remote instance as a protocol message, and this ADR
  names the message (ADR-063 decision 49; ADR-034, G13 point 10).
- The callback path and the remote listener path are built at S2b on a test definition
  marked `callback` and a test hook marked remote; each real callback arrives with its
  definition (ADR-063 decisions 26 and 51).
- On a single-tenant self-host the kernel and each instance are identified by pinned key
  pairs with no issuer. `plugin install` makes one key pair and a self-signed certificate
  for the instance, which names the plugin id, and on first need one for the kernel.
  Each side trusts exactly the other's certificate: the kernel holds the pin of each
  installed instance in the home, and the unit gives the instance its own key and the
  kernel's certificate. `plugin disable` and `remove` revoke by deleting the pin, which
  the proxy reads at every dial, and `remove` deletes the key. No key of the site can
  mint an identity (ADR-063 decision 55). The points of ADR-063 decision 23 hold whatever
  this ADR writes.

What the documents leave to this ADR is the list of ADR-063 decision 34. Reading that
list against the code and the texts at `bbfd839` shows these facts:

- The freeze test of the handshake file accepts an added field and nothing else: an
  added message, an added option and a changed package each fail it
  (`sdk/remote/handshake/handshake_test.go:140-166`). So the file can hold no service,
  and a plugin that speaks only another major must still answer `Hello` (`07:1127`).
- The kernel dials the plugin and never the reverse (`07:1158`), so the plugin process is
  the server of every call, and a callback, which goes from the plugin to the kernel,
  can only be a message on a stream that the kernel opened (`07:1165`; `02:214`).
- `07:1151` has the instance serve "the contribution services of its definitions on one
  stream per connection". "One stream per remote row" stands in `02:213`, `02:290`,
  `02:336`, plugin record §10 and the row of ADR-036 that quotes it (ADR-036:30). A
  harness contribution is itself a server stream of steps (`07:1197`). The texts do not
  say whether "one stream" is one connection or one call.
- The handshake deadline is 2 s against a running instance, and the same sentence has a
  tree with remote rows mount within it (plugin record §10; ADR-036:30). ADR-036 defers
  the measurement to S4b (ADR-036:364). The load, drain and dispose deadlines are
  construction data for the whole kernel, and a deadline per fiber needs an ADR (ADR-034,
  owner decisions of 2026-11-19, item 4); the launcher's default for each is 10 s, and
  `limits.yaml` may change them (`boot/limits.go:53`, `:92`).
- A proxy disposer never waits on the remote beyond a bound shorter than the dispose
  deadline, and an exhausted reconnect budget unloads the proxy (`07:1196`; `03:493`).
  No line gives either value, and no line says what brings the proxy back.
- `Endpoint(name)` of `sidecars` is available to a caller only while the instance is
  ready, "so its consumer is PENDING and never FAILED" (`03:113`; `07:356`, `:1150`;
  plugin record §10). The matrix states PENDING for the boot cells of "Remote
  unreachable or handshake mismatch" and UNLOADING for its cell "while running"
  (`test/failure-matrix/matrix.yaml:360-385`; `08:477`), and a denial at the handshake
  fails the proxy (`08:510`; ADR-063 decision 66). `sidecars-static` reads the endpoint
  table that install writes and injects nothing (ADR-063 decision 39; `03:113`). No line
  says how it learns that an instance stopped answering, and ADR-063 decision 34 names
  no ADR or addition that fixes the definition `sidecars`.
- A provider limits who may use its provision with an availability check, which the
  kernel runs for each consumer (`sdk/kernel/key.go:232-238`). The kernel keeps the
  answer of a check and runs it again only for a new consumer, for a changed provider or
  after a notification for the key (`sdk/kernel/owner.go:744-750`, `:1153-1162`). The
  one entry of that notification is a method of the root, which the launcher holds
  (`sdk/kernel/rootview.go:247-261`). The context that a plugin gets has no such method,
  and nothing under `sdk/def/launch`, `boot/`, `loader/` or `plugins/` calls or exposes
  it. No code outside a test uses an availability check at `bbfd839`. So a provider
  plugin can state a check and cannot make the kernel run it again.
- A fiber that asks for its own disposal is marked for removal and does not become
  PENDING (`sdk/kernel/owner.go:955-966`).
- A failed fiber is sticky in the kernel, and `restart-policy`, a row of `aiops-core`, is
  the only retry: it calls `Update` on a FAILED fiber with its own backoff and give-up
  rule (`03:66`, `:88`; `07:352`, `:367`).
- The loader commits a change in place only when every changed leaf is under a path that
  the `configSchema` marks volatile and the fiber is ACTIVE; any other change restarts
  the row (`loader/apply.go:435-445`; ADR-048 decision 9). It then emits
  `loader/volatile-update`, an event whose payload is the new config with every
  reference left out and the changed leaves, none of which holds a reference
  (`sdk/def/loader/v0/loader.go:223-236`). The commit is done before the event, and the
  loader drops the error of a listener (`loader/apply.go:105`).
- The matrix harness gives each cell 30 s (`test/failure-matrix/harness_test.go:104`),
  runs the binary of the test distribution on kernel deadlines of 1 s
  (`test/dist/limits.yaml`), and passes a cell at the first status snapshot that holds
  the stated state, read every 10 ms (`test/failure-matrix/harness_test.go:346-369`;
  `test/dist/harness/harness.go:38`).
- Remote listeners run "under a deadline" on the hooks marked remote (`07:450`), and the
  owner of a gate denies when an expected listener is unreachable (`07:448`). No line
  gives the deadline.
- The delivery record names this ADR in four rows and decides none: the callback set
  grows additively inside a major; a call deadline is a value of the definition, not a
  constant of the protocol; "a remote harness declares no network capability" stays a
  rule of the `harnesses` definition; and the tenant comes from the connection, never
  from a payload field (delivery:366, :367, :369, :370).
- `aiopsctl` writes every file of the home with mode 0600 under a home of mode 0700 that
  the site user owns, and the kernel runs as that user (ADR-047 decision 14). A kernel
  container gets the home bound read-only (ADR-047 decision 15), and `snapshot/` holds a
  copy of every file that a write replaces or deletes while the command runs (ADR-047
  decision 13). The unit of an instance names a user that is neither the site user nor
  root and binds one directory of the home, the one that holds that instance's
  credential, read-only (ADR-063 decision 25). A file of mode 0600 that the site user
  owns cannot be read by that other user.
- `plugin disable` has more outcomes than a pass and a failure: a pass that does not show
  the change because a later layer keeps the row enabled, no final result, and a process
  that does not answer each keep the files (ADR-062 decision 11).
- The unit is started with `aiopsctl plugin start <id>` on Compose and with `systemctl
  enable --now` on systemd (`08:1293`), and the pair of an instance is "made by
  `aiopsctl plugin install`" (`00:412`; `02:483`).
- Plugin vet refuses a listener outside one list of plugin ids, and the same list holds
  the one exception of the dial rule, `net.DialUnix` of the operations plugin (ADR-062
  decisions 13 and 14; `internal/vet/vet.go:125-131`). The dial rule binds from the step
  that builds `dialer` (ADR-061 decision 38; `07:1405`). The proxy injects `sidecars`
  and no `dialer` (`03:72`). `dialer-guarded` refuses the cell ranges in hosted, and
  link-local only by default in the self-host profiles, "where the operator's own stores
  sit on private addresses" (`00:217`, `:450`).
- ADR-063 decision 35 read four Python files: one wheel of `grpcio` for CPython 3.12 on
  `manylinux2014_x86_64`, one wheel of `protobuf`, one of `typing-extensions` and one of
  `pytest`. It lists as not read, each read before its first use: the licence texts of
  the libraries inside the native extensions of `grpcio` and `protobuf`, which the owner
  made a condition before the first Python dependency merges (ADR-063 decision 52); the
  packages that `pytest` requires; the interpreter and how it is fetched; the base image
  of the Python plugin image; and the build backend of `aiops-sdk`. The licence record
  still has the gRPC runtime of the Python SDK as "Not read" (licence:68). Another
  interpreter or platform enters the exit only after its files are read (ADR-063
  decision 27).

## Decision

### The handshake call and the chosen major

1. **The call that carries `Hello` is declared in a second file of the package
   `aiops.remote.handshake`.** The file `sdk/remote/handshake/call.proto` declares one
   service, `Handshake`, with one unary call, `Hello`, whose request and whose answer
   are the frozen message `Hello`. The frozen file is not edited (ADR-063 decision 6).
   The call belongs to no major, so every SDK of every major serves it, and a plugin
   that speaks only another major still answers it, which `07:1127` requires. The file
   imports the frozen file and nothing else, and it carries no `go_package` option: the
   Go import path is given to the generator, as for the frozen file (ADR-063 decision
   6). Whether the call is frozen with the message is question Q2.
2. **One connection carries one `Hello` exchange.** After the dial of decision 28 the
   kernel sends `Hello` with its majors, the kind `KERNEL` and its diagnostics, and the
   plugin answers with its majors, the kind `PLUGIN` and its diagnostics. It is the
   first call on the connection, and the kernel makes no call of a major before the
   answer has returned (`07:1127`; ADR-063 decision 23). The diagnostics carry the keys
   `sdk`, `sdkVersion` and `release`; they are logged inside the bound of decision 19
   and never read for a decision (`07:1136`; ADR-063 decision 6). A `Hello` whose kind
   is not the other side's is refused: the kernel closes the connection and the plugin
   answers the call with the status `protocol` of decision 10.
   Note of 2026-12-06, decided under the owner's delegation of 2026-12-05 (the eleventh
   addition under decision 35): the kernel's `release` is the version of the module of
   the release that the build information of the binary records.
3. **The kernel picks the major, and the plugin learns it from the call that follows.**
   The kernel picks the highest major that both lists hold (`07:1127`). The major is the
   proto package (`07:1126`), so the full name of the session call of decision 4 holds
   it, and the plugin learns the chosen major from the service on which the kernel opens
   the session. No message repeats it. With no common major the plugin has both lists
   when it answers `Hello` and logs them, the kernel logs both when the answer returns
   and closes the connection, and the denial names check 3 (`07:1127`; `08:501`;
   ADR-063 decision 27, steps D1 and D2).

   Note of 2026-12-14, decided under the owner's delegation of 2026-12-05
   (G5-D39). In D2 no session stream opens. The Go host logs the end of the
   connection on which it answered with incompatible majors, separately from
   the two lists. The test reads that observation from the instance while
   both processes still run. A refusal alone cannot prove a close, and a
   log at the start of the kernel's close would only show intent. This adds
   no message, protocol field or deadline.

### The session and its messages

4. **One connection, one session stream, and a service per definition.** The package
   `aiops.remote.v0` declares one service, `Remote`, with one bidirectional stream,
   `Session`, which the kernel opens after the `Hello` exchange. The session carries the
   first messages, the activation, the registrations, the callbacks and the liveness
   check. A contribution call and a listener call are not session messages: each is a
   call of the service that the proto of its definition declares, generated by the
   adapter generator (ADR-063 decisions 13 and 44), made by the kernel on the same
   connection, unary or a server stream as the definition has it (`07:1197`). A callback
   is a session message, because the plugin can reach the kernel only on a stream that
   the kernel opened (`07:1158`, `:1165`; `02:214`). The "one stream" of `07:1151`,
   `02:213`, `02:290`, `02:336`, plugin record §10 and ADR-036:30 is then one connection
   that holds one session: an idle row holds one connection with one open stream, and
   each call in flight is one more stream of the transport on that connection. That
   reading is question Q1, and it amends plugin record §10.
5. **A connection ends with its session.** One dial carries one `Hello` exchange, one
   session and at most one activation. When the session ends for any reason the kernel
   closes the connection, and a reconnect is a new dial, a new `Hello`, new first
   messages and a new activation (`03:491`: activation is per connection). So gate
   check 3 is evaluated at every connection, as `08:495` has it for every remote
   handshake.

   Note of 2026-12-15, decided under the owner's delegation of 2026-12-05. `serve()` of
   the Python SDK keeps one map of connections, keyed by the peer string of the
   transport. A `Hello` on a TLS connection whose peer holds an entry whose session has
   not ended is refused with `protocol`, whether or not a `Session` opened on it; a
   `Hello` on a Unix socket, where the credentials are absent, replaces the entry of its
   peer string, since two connections there cannot be told apart (G4-D48; reading 10 of
   the addition of 2026-12-01 under decision 35). The entry is removed when its session
   ends, so a later `Hello` from that peer string is a new connection. The entries whose
   `Hello` was not followed by a `Session` are bounded to 64, and the oldest is evicted
   when a new one passes the bound. A `Session` whose entry was evicted is refused with
   `protocol` as a session that does not follow one `Hello`. This fails the proxy at
   once (decision 18). It is not the transport refusal of decisions 61 and 65, which
   carries `RESOURCE_EXHAUSTED` without a known reason before the first frame.
   Not chosen: dropping the entry when the `Hello` RPC ends, which refuses no second
   `Hello` on a TLS connection because gRPC Python reports the end of that call, not the
   end of its connection; keeping every entry forever, which grows the map without
   bound; and a transport hook, which gRPC Python does not expose.
6. **The first message of the chosen major is one exchange, and each field has one
   sender** (`07:1128`). The kernel's first session message is `Open`, and the plugin's
   is `Identify`.

   | Field of `07:1128` | Sender | Message and form |
   |---|---|---|
   | Activation id | Kernel | `Open.activation`: the two parts of decision 12 |
   | Feature names | Each side, its own | `Open.features` and `Identify.features`: lists of names. No name is defined at S2b, and an unknown name is ignored (`07:1126`) |
   | The reserved optional field | Kernel | `Open.record`: optional bytes for a record the kernel passes to the plugin. The community kernel never sets it and no SDK reads it (`07:1128`; `00:267`) |
   | Plugin id | Plugin | `Identify.plugin`: the `id` of its `plugin.yaml` |
   | Version | Plugin | `Identify.version`: the `version` of its `plugin.yaml` |
   | Manifest digest | Plugin | `Identify.manifest_digest`: decision 11 |
   | Definitions | Plugin | `Identify.definitions`: each `name@major.minor`, one per definition it registers with or listens on |

   - No message of `aiops.remote.v0` has a field that names a row or a tenant. Both come
     from the connection (decision 22), and an unknown field that names either is
     ignored like any unknown field (`07:1128`; ADR-063 decision 23; delivery:370).
   - The row, the pin and the kept manifest are chosen before the dial, from the row
     that the generation mounts. No field of `Identify` selects any of them.
   - The kernel compares `Identify.plugin` with the `id`, and `Identify.version` with
     the `version`, of the kept manifest. A difference is a broken rule of the protocol:
     the kernel sends `Bye` with `protocol`, logs both values on its side, and the proxy
     fails (decision 18). A plugin built from another `plugin.yaml` is already denied by
     its digest (decision 11); this comparison refuses a peer that contradicts its own
     digest, and it adds no clause to check 3.
7. **The kernel evaluates the gate on `Identify` before it sends any config.** The proxy
   hands both `Hello` lists, the digest and each definition version to the handshake
   entry of the gate (ADR-063 decisions 16 and 57). On a denial the kernel sends `Bye`
   with the check and the reason and closes the connection, so the reason is logged on
   both sides, and the proxy fails with check 3 named (`08:510`; ADR-063 decision 66).
   `Activate` is sent only after an admitting verdict.

   Note of 2026-12-04, the owner answers of 2026-12-04 on group 1 (the addition of that
   date under decision 35, its answer 1): a verdict that calls `runtime.Goexit` is read
   as a panic of the verdict, and it is never an admission. The kernel side closes the
   connection and calls `runtime.Goexit` again on the goroutine that called `Handshake`,
   and no `Activate` is sent. The same holds for `Peer.ValidID`, the validator of the
   plugin id that the caller passes the kernel side (decision 19, and the addition of
   2026-11-30 under decision 35), which runs inside the handshake bound as the verdict
   does: one that has not returned when the bound passes is a failed handshake.
8. **The session messages.** `Session` takes a stream of `KernelFrame` from the kernel
   and returns a stream of `PluginFrame` from the plugin. Every frame carries `id`, a
   number from 1 that its sender chooses and never repeats on that stream, and `re`, the
   `id` of the frame it answers, or 0.

   | Message | Sender | Fields | Answered by |
   |---|---|---|---|
   | `Open` | Kernel | Decision 6 | `Identify` |
   | `Identify` | Plugin | Decision 6 | `Activate`, or `Bye` |
   | `Activate` | Kernel | `activation`, `generation`, `config` (`07:1161`). The generation is a label for logs. The config is the row's config as JSON, which the kernel has validated against the `configSchema` of the kept manifest (ADR-063 decision 10) | `Activated` |
   | `Register` | Plugin | `activation`, `effect_id`, `definition` as `name@major.minor`, and one of two kinds: a contribution, with its name and its spec as the definition's proto has it, or a listener, with its hook and stage (`07:1162`) | `Result` |
   | `Unregister` | Plugin | `activation`, `effect_id`: the plugin disposed that effect | `Result` |
   | `Activated` | Plugin | `activation`, a status: the plugin's `Apply` returned | None |
   | `UpdateConfig` | Kernel | `activation`, `config`, `paths`: the volatile change of ADR-063 decision 49, as the loader's event carries it (decision 16) | `ConfigUpdated` |
   | `ConfigUpdated` | Plugin | `activation`, a status | None |
   | `Callback` | Plugin | `activation`, `definition`, `method`, `payload`, `timeout_ms`, and the optional `handle` of decision 13 | `Result`, with the answer's payload |
   | `Deactivate` | Kernel | `activation` (`07:1166`) | `Deactivated` |
   | `Deactivated` | Plugin | `activation` | None |
   | `Ping`, `Pong` | Kernel, plugin | None: the liveness check of decision 16 | `Pong` |
   | `Result` | Either | A status, an optional payload | None |
   | `Bye` | Kernel | A status: why the kernel ends the session. It is the last message | None |
   | `Logs` (note of 2026-12-23) | Plugin | `activation`, `data`: log records of the plugin process | None |

   The wire form. A field name is its name in the proto; `07:1162` and the plugin record
   write `effect_id` the same way.

   | Message | Field, number and type |
   |---|---|
   | `Status` | `code` 1 `uint32`, the number of the transport's status code; `reason` 2 `string`; `message` 3 `string` |
   | `ActivationId` | `replica` 1 `bytes`, 16 bytes; `epoch` 2 `uint64` |
   | `KernelFrame` | `id` 1 `uint64`; `re` 2 `uint64`; one of `open` 10, `activate` 11, `update_config` 12, `deactivate` 13, `ping` 14, `result` 15, `bye` 16, each the message of that name |
   | `PluginFrame` | `id` 1 `uint64`; `re` 2 `uint64`; one of `identify` 10, `register` 11, `unregister` 12, `activated` 13, `config_updated` 14, `callback` 15, `deactivated` 16, `pong` 17, `result` 18 and, by the note of 2026-12-23, `logs` 19 |
   | `Open` | `activation` 1 `ActivationId`; `features` 2 `repeated string`; `record` 3 `optional bytes` |
   | `Identify` | `plugin` 1 `string`; `version` 2 `string`; `manifest_digest` 3 `string`; `definitions` 4 `repeated string`; `features` 5 `repeated string` |
   | `Activate` | `activation` 1 `ActivationId`; `generation` 2 `string`; `config` 3 `bytes`, one JSON value in UTF-8 |
   | `Register` | `activation` 1 `ActivationId`; `effect_id` 2 `uint64`, chosen by the plugin and never repeated in that activation; `definition` 3 `string`; one of `contribution` 4 (`name` 1 `string`, `spec` 2 `bytes`) and `listener` 5 (`hook` 1 `string`, `stage` 2 `string`) |
   | `Unregister` | `activation` 1 `ActivationId`; `effect_id` 2 `uint64` |
   | `Activated`, `ConfigUpdated` | `activation` 1 `ActivationId`; `status` 2 `Status` |
   | `UpdateConfig` | `activation` 1 `ActivationId`; `config` 2 `bytes`, one JSON value in UTF-8; `paths` 3 `repeated string`, the JSON Pointer of each changed leaf |
   | `Callback` | `activation` 1 `ActivationId`; `definition` 2 `string`, as `name@major.minor`; `method` 3 `string`; `payload` 4 `bytes`; `timeout_ms` 5 `uint64`, in milliseconds; `handle` 6 `optional bytes` |
   | `Deactivate`, `Deactivated` | `activation` 1 `ActivationId` |
   | `Ping`, `Pong` | No field |
   | `Result` | `status` 1 `Status`; `payload` 2 `bytes` |
   | `Bye` | `status` 1 `Status` |
   | `Logs` | `activation` 1 `ActivationId`; `data` 2 `bytes`, one OTLP `LogsData` |

   A frame whose kind the receiver does not know is answered with a `Result` of status
   `unknown` and changes nothing: the stream and the activation stay (`07:1126`; ADR-063
   decision 5). An unknown call of a definition's service is answered with the same
   status by the transport. The names above are the names of major 0 and replace the
   descriptive ones of `07` §5 and of plugin record §11 (`07:67`, R9); before the first
   community release they change only by an addition to this ADR (ADR-063 decision 62).

   Note of 2026-11-28, with the owner's answer to question Q20 (decision 59):
   `UpdateConfig` has the fields `activation` 1 and `config` 2, the committed config
   whole, in the form in which `Activate` carries the config. The field `paths` leaves
   both tables, and the words "as the loader's event carries it" of the first no longer
   hold. That the field leaves is no part of the owner's answer, which left it to the
   revision: it is question Q24 of the section "Runs after the answers of 2026-11-28",
   and it is open. Note of 2026-11-28, with the owner's second answers of that date
   (decision 63): the owner answered Q24 with (a). The field leaves, by the owner's
   word, and the question is closed.

   Note of 2026-12-01, the owner answers of 2026-12-01 on group 1 (the addition of that
   date under decision 35, its bullet on the effect ids of an activation): the
   `effect_id` of the rows `Register` of both tables increases within an activation, so
   each `Register` carries an id greater than that of every `Register` before it in the
   same activation. The kernel side keeps only the highest id that the activation has
   sent. A `Register` with an id at or below it, a repeated id included, is a broken
   rule of the protocol: the kernel sends `Bye` with `protocol` and the proxy fails
   (decision 18).

   Note of 2026-12-03, the owner answers of 2026-12-03 on group 1 (the addition of that
   date under decision 35, its bullet on a `Deactivate` when no `Activate` was sent):
   the kernel sends `Deactivate` only on a session on which it has sent an `Activate`.
   When no `Activate` was ever sent on the session, the kernel side sends no
   `Deactivate` and waits for no `Deactivated`: it ends the session at once with its
   `Bye`, `OK` with the message `deactivated` (reading 1 of the addition of 2026-12-01
   under decision 35). For that case alone this qualifies the line of decision 17 by
   which the proxy disposer sends `Deactivate` and waits for `Deactivated`.

   Note of 2026-12-23, decided under the owner's delegation of 2026-12-05 (the addition
   of that date under decision 35): both tables gain `Logs`. It is no request: neither a
   `Logs` that is taken nor one that is dropped is answered.
9. **Activation on the wire.** An activation is ACTIVE on the wire from the kernel's
   `Activate` to its `Deactivate` or to the end of the session, whichever is first.
   - The plugin-side host runs one fiber per activation with that activation's config
     (`07:1152`). It ends that fiber when the session ends, with or without a
     `Deactivate`.
   - The kernel accepts a `Register`, an `Unregister` and a `Callback` only when the
     message's activation id equals the id that the kernel sent in `Open` on that
     stream and that activation is ACTIVE on the wire. A `Register` with any other id, of
     a superseded activation or of an earlier boot of the kernel, is refused with
     `inactive-effect`, and any other message with `inactive` (`07:1162`, `:1165`;
     ADR-063 decision 28).
   - The proxy registers each accepted contribution with the dispatcher that serves its
     definition version, as an effect of the proxy fiber (`07:1149`, `:1129`). It
     refuses a `Register` that the manifest's `registers` or `hooks` does not list, one
     for a registry not marked `contrib`, one for a hook not marked remote and one for a
     definition version that is not served (ADR-048 decision 21; ADR-063 decisions 11
     and 16).
   - The proxy's `Apply` returns when `Activated` arrives with no error. An `Activated`
     with an error, or none inside the bound of decision 16, fails the proxy.
   - Every call that the kernel makes on a definition's service carries two entries of
     call metadata: `aiops-activation`, the activation id, and `aiops-effect`, the
     `effect_id` of the `Register` that the call is for, in decimal. One activation may
     hold two contributions of one definition, or two listeners on one hook at two
     stages, so the pair is what names the target. The plugin-side host routes the call
     to that registration of that activation's fiber and answers `inactive` when the
     activation is not ACTIVE on the wire or holds no such registration. Both values are
     the kernel's and the plugin's own and name no row and no tenant.
   Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (the addition
   of that date under decision 35 on the breaker of a remote row): "as an effect of the
   proxy fiber" is read so. Each accepted contribution is a child fiber of the proxy,
   whose `Apply` registers it with the dispatcher and whose disposal unwinds it, and a
   scope of the proxy fiber, labelled as the effect of the registration, whose disposer
   disposes the child. The ledger of the proxy fiber holds each registration, and an
   `Unregister`, or an entry that a new activation does not take over, unwinds that one
   alone (decision 18). A dispatcher guards each activation that registers, so each
   registration of a remote row has its own cap of calls in flight and its own breaker.
   Note of 2026-12-23 (the addition of that date under decision 35): the kernel takes a
   `Logs` of the activation from the `Activate` to the end of the activation, which for
   logs is the `Deactivated` that ends the plugin's unload, or the end of the session,
   whichever is first. So the lines of the plugin's `Apply` and of its disposers reach
   the row. A `Logs` of another activation, of an earlier boot or outside that time is
   dropped with no answer and no `Bye`. A `Register`, an `Unregister` and a `Callback`
   keep the rule above, which ends at the `Deactivate`.

### Errors across the boundary

10. **An error is a status: a code and a reason from a closed list.** On a call of a
    definition's service the code is the status code of the transport and the reason is
    the trailer `aiops-reason`. In a session message both are fields of the status. No
    error detail message is used, so no further proto package is imported. A receiver
    that does not know a reason, or gets none, acts on the code alone (`07:1126`).

    | Condition | Code | Reason | In Go it is |
    |---|---|---|---|
    | A registration from an activation that is superseded or of an earlier boot | `FAILED_PRECONDITION` | `inactive-effect` | `kernel.ErrInactiveEffect` (`07:1162`) |
    | A call, a callback or another message on an activation that is not ACTIVE on the wire, or a call for a registration it does not hold | `FAILED_PRECONDITION` | `inactive` | `kernel.ErrInactive` (`07:1165`; `03:366`) |
    | The caller's context was cancelled | `CANCELLED` | none | `context.Canceled` |
    | The deadline of the call passed | `DEADLINE_EXCEEDED` | none | `context.DeadlineExceeded` |
    | A registration, a listener or a callback outside the contribution set or the manifest | `PERMISSION_DENIED` | `gate-check-9` | The refusal of the proxy, naming check 9 (`08:507`) |
    | A registration or a callback of a definition version that is not served; a denial at the handshake | `FAILED_PRECONDITION` | `gate-check-3` | The refusal of the proxy, naming check 3 (`08:501`) |
    | A bound of decision 19 is passed | `RESOURCE_EXHAUSTED` | `bound` | The refusal, naming the bound |
    | A message, a call or a callback method that the receiver does not know | `UNIMPLEMENTED` | `unknown` | Reported; nothing changes |
    | A message that breaks an order or a form of this ADR, as a `Hello` of the wrong kind or an `Identify` that differs from the kept manifest | `INVALID_ARGUMENT` | `protocol` | The refusal, naming the rule |
    | The pin is absent, or differs from the certificate that the session was opened with (decision 26) | `UNAUTHENTICATED` | `revoked` | The refusal of the proxy |
    | The instance cannot be reached, or the session is lost and not yet back | `UNAVAILABLE` | none | The error of the kernel side that a dispatcher's breaker counts (`07:1196`) |
    | The contribution's own error | `UNKNOWN` | none | A plain error with the text, or the definition's error value where the trailer below names one |
    | The contribution panicked or raised outside its contract | `INTERNAL` | none | A plain error; the stack stays in the instance's log |

    - The list grows by addition. The text of an error crosses as the status message and
      is logged as data, never as a format string.
    - A definition whose callers must tell one of its own errors from another declares
      the names of those errors in its own proto, which imports nothing (ADR-063 decision
      44). The generated adapter then writes the name into the trailer `aiops-error` on
      the plugin side and turns a name it knows back into the definition's error value
      on the kernel side; an unknown or absent name is the plain error. The two toy
      definitions declare no such error, so the generator gains this with the first
      `contrib` definition that does (`08:680`), and at S2b every error of a
      contribution crosses as `UNKNOWN` with its text.

    Note of 2026-12-02, the owner answers of 2026-12-02 on group 1 (the addition of
    that date under decision 35). Two readings of the table:
    - The row of a cancelled context holds for a callback that `sdk/remotehost` sends:
      one whose context is cancelled by the time it holds the lock of the stream's
      sends is refused locally with `CANCELLED`, and nothing is sent, as one whose
      deadline has passed is (reading 6 of the addition of 2026-12-01 under decision
      35). `serve()` of the Python SDK follows the same rule.
    - A string of a contribution, a field of type `string` of a definition's proto,
      holds valid UTF-8, and the protos keep their `string` fields. The code that the
      adapter generator writes checks each such field before it sends, so that the
      transport, whose encoder refuses a string that is not valid UTF-8, does not end
      the call with `INTERNAL`: the kernel half returns an error that names the field
      and makes no call, and the plugin half answers a result of the contribution that
      is not valid UTF-8 as the row of the contribution's own error has it, `UNKNOWN`
      with a text that names the field, and not as the row of a result outside its
      contract.

    Second note of 2026-12-02, the second owner answers of 2026-12-02 on group 1 (the
    addition under decision 35 that names that set). Two rules of UTF-8 in the frames
    of the session, which both sides and `serve()` of the Python SDK follow:
    - The text of a status that a side writes into a frame of the session, in a
      `Result`, an `Activated`, a `ConfigUpdated` or a `Bye`, is made valid UTF-8
      before the send: in its reason and its message the bytes that are not valid
      UTF-8 are replaced with U+FFFD, as grpc-go does for the status of a call. The code
      and the reason are kept, so the frame is answered as the table says, and the
      session stays or ends as it does for the same frame with a valid text.
    - A name that the code of a plugin gives a `Register`, its definition, name, hook or
      stage, or a `Callback`, its definition or method, and that is not valid UTF-8 is
      refused locally by `sdk/remotehost` with an error that names the field. Nothing is
      sent, and the session stays.

    Note of 2026-12-03, the owner answers of 2026-12-03 on group 1 (the addition of that
    date under decision 35, its bullet on UTF-8). The local refusal of the second note
    of 2026-12-02 extends to every other field of type `string` that a side sends: each
    side refuses locally, before the send, a field of its own that is not valid UTF-8,
    with an error that names the field, and the frame that would carry it is not sent.
    So `Serve` of `sdk/remotehost` refuses at start a version that is not valid UTF-8,
    and the kernel side refuses an `Activate` whose generation, and a `Handshake` whose
    features, are not valid UTF-8. The text of a status is not refused: it keeps the
    rule of that note, U+FFFD in place of each byte that is not valid UTF-8, as built.

    Note of 2026-12-04, the owner answers of 2026-12-04 on group 1 (the addition of that
    date under decision 35). Readings of the table:
    - The row of a message that breaks an order or a form (answers 2, 6 and 10). A frame
      of the plugin that the decoder of the kernel side's transport cannot read is such
      a message: the kernel side reads gRPC's refusal of it by its text, ends the
      session with `INVALID_ARGUMENT` and `protocol` and sends no `Bye`, since the
      transport has ended the stream, and the proxy fails (decision 18).
      `sdk/remotehost` refuses with `protocol` a second `Hello` on one connection, and
      an `Activate` whose activation id another live session of the process holds.
    - The row of a panic (answers 1 and 5). A function of the caller of the kernel side
      that calls `runtime.Goexit` is read as a panic of that function, so a hook that
      does so ends the session with `INTERNAL` and no `Bye`. `sdk/remotehost` recovers a
      panic of the plugin's `Apply` and `Decode` and of an adapter's `Provide` and
      answers `INTERNAL` with no reason. A panic of the plugin's hand-off, which the
      kernel of the plugin process runs, stays `UNKNOWN`, a known ceiling.
    - The text of an error (answer 8). An error that wraps a `*remote.Error` crosses
      with the code and the reason of that `*remote.Error` and with the message
      `err.Error()`, the text of the whole error; a `*remote.Error` itself keeps its
      message.
    - The row of a bound (answer 4). An `Activated` or a `ConfigUpdated` of
      `sdk/remotehost` that would pass 4 MiB is sent with `RESOURCE_EXHAUSTED`, `bound`
      and its text cut (decision 19, its note of this date).

    Second note of 2026-12-04, the second owner answers of 2026-12-04 (the addition
    under decision 35 that names that set). Readings of the table:
    - The row of a panic (answers 1 and 2). Code of a plugin that `sdk/remotehost` runs,
      the plugin's `Apply` and `Decode`, an adapter's `Provide` and the handler of a
      contribution, that calls `runtime.Goexit` is read as a panic of that code: it is
      logged and answered with `INTERNAL` and no reason, and the goroutine of the
      session's changes survives it, so the activation ends with its session. A panic of
      the plugin's hand-off reaches `sdk/remotehost` as the `*kernel.PanicError` that
      `Fiber.Commit` returns, and it is answered with `INTERNAL` and no reason, its
      value logged. The known ceiling of the note of 2026-12-04 above, by which such a
      panic stays `UNKNOWN`, is withdrawn.
    - The row of a message that breaks an order or a form (answer 3). gRPC's other
      refusals on receipt of the form of a frame of the plugin, a compressed flag with
      the identity or an empty encoding, an encoding whose decompressor is not
      installed, a payload format that it does not know and a decompression that fails,
      are read as a frame that does not decode, as the note of 2026-12-04 above reads
      one: the session ends with `INVALID_ARGUMENT` and `protocol`, with no `Bye`, and
      the proxy fails (decision 18).

    Note of 2026-12-24 (the addition of that date under decision 35 on `signals`): the row
    of the contribution's own error has the name of the error in the trailer `aiops-error`
    where the definition declares it, and the enum `Error` of its proto is that
    declaration.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (the twelfth
    addition under decision 35): the proxy acts on the code alone where an instance
    that `Dial` authenticated refuses its `Hello`, or its session, with no reason that
    the kernel side knows. Any code but `UNAVAILABLE`, `DEADLINE_EXCEEDED`,
    `RESOURCE_EXHAUSTED` and `CANCELLED` is a refusal that fails the proxy, with a
    reason that names the code.

### The digest and the activation id

11. **The manifest digest is `sha256:` and 64 lower-case hexadecimal digits over the
    bytes of `plugin.yaml`** (ADR-063 decision 58; ADR-048 decision 1). The plugin sends
    the digest of the `plugin.yaml` its program was built with: `sdk/remotehost` takes
    those bytes from the `main` that the template writes, and `serve()` reads the file
    that `aiops-sdk manifest` wrote beside the plugin's package (`07:1210`). The kernel
    compares it with the digest of the bytes of `bundles/<plugin id>/plugin.yaml`, which
    install kept byte for byte and whose descriptor chains to the locked digest through
    `artifact.json` (ADR-047 decisions 5, 8 and 18). A difference denies with check 3
    (`08:501`). The digest is a drift check and authenticates nothing (ADR-063 decision
    58): the authentication is decision 21.
12. **The activation id has two parts** (ADR-063 decision 63; `07:1161`). `replica` is
    16 bytes that the server process draws from the system's random source when it
    boots, the same for every proxy of that process. `epoch` is an unsigned 64-bit
    count that each proxy keeps of its own activations in that process, from 1. The id
    is compared only among the connections of one proxy row, so a `Register` that
    carries the id of an earlier connection or of an earlier boot never equals the id
    of the stream it arrives on (decision 9). The kernel does not change (ADR-063
    decision 3). In a log and in the metadata of decision 9 the id is written as the
    hexadecimal replica, a `/` and the decimal epoch.

### Callbacks and listeners

13. **The callback set of major 0 is the nine callbacks of `07:1171-1180`, and it grows
    only by addition.** A remote plugin has no other way into the server (`07:1169`).

    | Callback | Scope, in the words of `07:1173-1180` | Arrives |
    |---|---|---|
    | Telemetry | "Logs, metrics and traces over OTLP" (`00:213`) | S3 |
    | `secrets` | "Read-only, the instance's own (tenant, plugin, name) scope" (`00:218`) | S3 |
    | `kv`, `blob` | "The plugin's own prefix; each write is its own commit" (`00:215`) | S3 |
    | `tenants` | "The tenant record, read-only" (`00:224`) | S4a |
    | `audit` | "Append, as its own commit" (`00:226`) | S5 |
    | `credentials` | "For an executor only, answered through `remediation` with the `ChangeToken` of the call in flight" (`00:227`) | S5 |
    | `llm` | "Through `llm-gateway`, with the instance's virtual key. For a harness: by tier, each call carrying the run handle, so it is metered and capped under that run" (`00:229`) | S8a |
    | `tools` | "For a harness only: `Specs` and `Invoke` on the offered tool set of the active run, each call carrying the run handle. A call for another run, for a run that ended or for a tool outside the set is refused" (`00:233`; `08:697`) | S8a |

    The steps are those of ADR-063 decision 26. At S2b the path is built and proven on
    one test definition marked `callback`, which ships in no release table (ADR-063
    decision 51).
    - A callback is the session message `Callback`. `definition` names a definition
      marked `callback` as `name@major.minor`. `method` is the name of one call of the
      service that the definition's proto declares, `payload` is the encoded request of
      that call, and the payload of the `Result` is its encoded answer.
    - The proxy checks a callback as it checks a registration. A definition version that
      is not served is refused with `gate-check-3` (the minor rule of `07:1129`). A
      definition that is not marked `callback`, or that the manifest's `uses` does not
      list, is refused with `gate-check-9` (ADR-048 decision 16; ADR-063 decisions 10
      and 16). A method that the served definition does not have is answered `unknown`.
    - The kernel side of a callback, and the client that stands for the definition in
      `sdk/remotehost` and in `aiops-sdk`, are written from the definition's proto. At
      S2b the one definition is the test definition, so both sides of it are test code,
      beside that definition in Go and under the tests of `python/`: no release module
      and no wheel holds them (ADR-063 decision 51). The adapter generator covers the
      `contrib` form at S2b (ADR-063 decision 13) and gains the `callback` form, driven
      by the mark in `definition.yaml`, with the first callback definition that ships,
      at S3 (`08:680`; ADR-063 decision 26).
    - `handle` is optional opaque bytes that the kernel minted and gave the plugin in
      the request of a call in flight: the run handle for `llm` and `tools`, and for
      `credentials` what ties the callback to the `ChangeToken` of that call (`07:62`,
      R4). The kernel side checks it and the plugin never builds one. Its layout is
      fixed with its definition, by an addition to this ADR: the run handle at S8a with
      ADR-051 (`07:74`, R16), that of `credentials` at S5 (the addition of 2026-12-24 under
      decision 35).
    - A callback is accepted only on the stream of the activation that is ACTIVE on the
      wire, so only by the replica that holds it (`07:1165`; `03:492`). It has no
      credential of its own: it rides the authenticated connection (`00:419`; ADR-063
      decision 23).
    - The set grows additively inside the major, a new callback being a new definition
      marked `callback` or a new method of one. "Read" is a property of the tool set
      that `harnesses` offers a run, not of the protocol, so a later callback that
      writes for a run needs no new major (delivery:366).
    - Note of 2026-12-23 (the addition of that date under decision 35): the row
      Telemetry is two callbacks, of the definitions `metrics` and `tracer`, and the
      session message `Logs`. The logger is built in and has no definition (`00:213`), so
      no callback can name it. The layout of the five callbacks of S3 is in that
      addition, and none of them uses `handle`.
    - Note of 2026-12-23 (ADR-051 decision 9): the run handle is 32 random bytes, which
      `agent-runs` keeps in memory beside the run and forgets with it. The kernel side
      compares it in constant time, takes the tenant from the run and never from the
      callback, and answers a handle that it does not know as an ended run. No log, step
      or error holds it.
    - A remote harness declares no network capability (`07:1197`). That stays a rule of
      the `harnesses` definition and its lint, under ADR-051. It is not a rule of the
      protocol or of the gate in general (delivery:369); the network of an instance is
      ADR-063 decisions 24 and 56.
14. **A listener call is a call of the service of the definition that owns the hook.**
    The plugin registers a listener with `Register`, and the proxy puts a listener of
    its own on the chain for it, at the declared stage (`07:1209`; `07:450`). The
    payload is the scrubbed form that the definition's proto declares for the remote
    side (`07:1164`). S2b proves the path on a test hook marked remote (ADR-063
    decision 51); the scrubbed payloads of the product hooks arrive at S5 (ADR-063
    decision 26).
15. **The deadline of a remote listener is the deadline of the dispatch.** The owner of
    a hook marked remote dispatches under a context deadline, which is that
    definition's own value, and the proxy carries what is left of it as the deadline of
    the call (`07:450`; delivery:367). The protocol holds no constant for it. The proxy
    makes no listener call for a dispatch whose context has no deadline: it returns the
    error to the chain. A listener that misses the deadline, or whose session is lost,
    returns `DEADLINE_EXCEEDED` or `UNAVAILABLE` to the owner and never an allow, so on
    a gate the owner's rule for an unreachable expected listener applies and the check
    denies (`07:448`). The gates on the ack path are not marked remote (`07:456`). The
    values for `notify/pre-send`, `approval/gates` and `change/pre-dispatch` are fixed
    with those definitions at S5, where this ADR is ratified for them (`06:805`;
    `05:845`). Whether the protocol should hold a constant or a ceiling is question Q8.

### Deadlines, the reconnect budget and the bounds

16. **The deadlines.**

    | What is bounded | Value | Source |
    |---|---|---|
    | The handshake against a running instance: the dial, the TLS handshake, `Hello`, `Open`, `Identify` and the verdict of the gate | 2 s. At load it is the smaller of 2 s and four fifths of what is left of the kernel's load deadline, so that the proxy can still report before that deadline (decision 18) | Plugin record §10; ADR-036:30 |
    | The activation: from `Activate` to `Activated` | At load, what is left of the kernel's load deadline when `Activate` is sent. On a reconnect, which runs outside `Apply`, the kernel's load deadline in full, and never past the end of the reconnect budget | `07:358`; ADR-034, owner decisions of 2026-11-19, item 4 |
    | A contribution call | The deadline of the caller's context, which the dispatcher sets (`07:783`, `:1153`) | delivery:367 |
    | A listener call | Decision 15 | `07:450` |
    | A callback | `Callback.timeout_ms`, what is left of the deadline of the plugin's own call | delivery:367 |
    | `UpdateConfig` to `ConfigUpdated` | 2 s | This ADR |
    | The liveness check: a `Ping` every 10 s, and its `Pong` within 5 s | A missing `Pong` is a lost session. At each `Ping` the proxy also reads the pin again (decision 26) | This ADR |
    | The proxy disposer's wait on the remote: from `Deactivate` to `Deactivated` | The smaller of 2 s and half the kernel's dispose deadline | `07:1196`; `03:493` |

    - The 2 s is the handshake, up to the verdict of the gate. The activation that
      follows is the plugin's own `Apply`, and it has the load deadline, as an
      in-process `Apply` has, so that one `Plugin` value meets one bound in both
      runtimes (`07:1198`). A row is therefore ACTIVE within 2 s against a running
      instance only when the plugin's `Apply` returns inside what the handshake left of
      the 2 s. "A tree with remote rows mounts within the handshake deadline" of plugin
      record §10 and ADR-036:30 is then a budget that S4b measures (ADR-036:364), not a
      bound that the protocol enforces. That reading is question Q13.
    - The whole of the proxy's `Apply` stays inside the kernel's load deadline, which is
      kernel-wide. The proxy makes no call on a definition's service for a caller whose
      context has no deadline. A call deadline is never a constant of the protocol, so a
      run of tens of minutes on a remote harness is its definition's choice
      (delivery:367). The cold budget against an instance scaled to zero is a value of
      the hosted form and waits for it (ADR-036:30).
    - Note of 2026-12-23 (the addition of that date under decision 35): an export of
      metrics or spans belongs to no call of the plugin, so its `timeout_ms` is what is
      left of the 2 s that each SDK gives an export.
    - `UpdateConfig` carries what the loader's event carries: the committed config with
      every reference left out, and the changed leaves as `paths`, none of which holds a
      reference (`sdk/def/loader/v0/loader.go:223-236`). The instance takes the values
      at `paths` and keeps every other value of its activation's config. The loader has
      committed the change before the proxy hears of it, and drops a listener's error
      (`loader/apply.go:105`), so the proxy cannot refuse the change. A `ConfigUpdated`
      with an error, or none inside 2 s, therefore ends the session: the kernel sends
      `Bye`, and the proxy dials again as after a lost session (decision 18). The
      `Activate` of the new activation carries the committed config, so an instance
      never keeps serving a config that the kernel replaced. The row stays ACTIVE and
      the generation's verdict does not change. Note of 2026-11-28 (decision 59): the
      first two sentences of this bullet do not hold. `UpdateConfig` carries the
      committed config whole, with each reference resolved again at that commit, as the
      hand-off of ADR-034 decision 21 gives it to the proxy, which does not hear the
      loader's event. The instance replaces the config of its activation with it and
      merges nothing. From its third sentence on the bullet stands, with one reason
      changed: the proxy cannot refuse the change because the kernel process has
      retained the config before the message is sent (ADR-034, G13 points 13 and 15),
      not because the loader drops a listener's error.
    - The values of this table that this ADR gives, and those of decision 18, are
      construction data of the kernel side of the protocol: the dial function of
      decision 28 takes them in one value whose zero value is the values written here.
      The proxy plugin of a release passes the zero value. The proxy of the test
      distribution and the tests of decision 37 pass shorter ones, as the suites run on
      kernel deadlines of 1 s (`test/dist/limits.yaml`), so a matrix cell stays inside
      the 30 s that the harness gives it. No file, no row config and no key sets them at
      S2b; a site that needs another value asks for an addition to this ADR. Note of
      2026-12-05 (answers G2-QB and G2-Q12 of the owner answers of 2026-12-05 on group
      2, in the tenth addition under decision 35): the three waits of the offers of
      decision 18, 5 s doubling to 60 s and the reset after 60 s, are no construction
      data of the kernel side. `sidecars-static` holds them and runs them on its
      `clock`, and the value of this bullet holds the values of decision 16 and the
      other values of decision 18. The proxy of the test distribution gets its shorter
      values from a function of `plugins/remote/plugin.go` that `test/dist/dist.go`
      calls, and still no file, no row config and no key sets them.
      Note of 2026-12-14 (G5-D27, addition under decision 35): the kernel's load
      deadline is a separate input, not a field of `Timings`. A change to the
      limits of a run therefore changes the bounds in the first two rows without
      changing the protocol constants.
17. **The proxy disposer.** At unload the proxy cancels its calls in flight, sends
    `Deactivate`, waits for `Deactivated` no longer than the bound of decision 16 and
    closes the connection whether or not the answer came. Its registrations are effects
    and are unwound by the kernel in the same walk. A remote that ignores `Deactivate`
    therefore costs the bound and nothing else: the disposer returns inside the dispose
    deadline, the outcome is reported and the process is not replaced (`07:1196`;
    ADR-063 decision 65).
18. **The reconnect budget is 30 s. An instance that does not answer leaves the row
    PENDING and returns when its endpoint is offered again; a denial is a failure.**
    - *Loss.* A session is lost when the stream ends without a `Deactivate` or a `Pong`
      is missing. The proxy stays ACTIVE, marks its contributions unavailable, so each
      call fails at once with `UNAVAILABLE` behind the dispatcher's breaker, and dials
      again: at once, then after 250 ms, doubling to 5 s, each wait changed by up to a
      fifth at random (`07:1196`).
    - *Return inside the budget.* A reconnect is a new connection and a new activation
      with the next epoch (decision 5). A registration of the new activation that has
      the definition and the name, or the hook and the stage, of one that the old
      activation held takes that entry over. An entry that the new activation has not
      registered again when `Activated` arrives is unwound.
    - *A peer that accepts and drops.* A session is held once it has been ACTIVE on the
      wire for 60 s. The wait before a dial returns to zero only after a held session;
      after any other loss it goes on from the last wait. Eight sessions lost within ten
      minutes, none of them held, fail the proxy with the rule named, `flapping`: the
      row is FAILED and `restart-policy` owns the retry. So an authenticated peer that
      completes the handshake and closes costs at most eight activations in ten minutes
      before the row fails, and one log line each.
    - *The budget.* It is exhausted when 30 s have passed since the loss with no session
      ACTIVE on the wire. The instance is then "not answering", as it is when a dial at
      load is refused or gets no answer inside the handshake wait of decision 16. A
      refused dial at load is tried again inside that wait.
    - *The report.* The proxy reports an instance that is not answering to `sidecars`
      and stops dialling. At load it returns no error for it: it reports and waits for
      the kernel to end the load. The provider holds that instance as not ready and
      asks the kernel to run the availability check of `sidecars` again. The check now
      refuses the proxy, so the kernel unloads it, every registration is unwound, and
      the row is PENDING and says what it waits for: the instance and the time of the
      report (`03:113`; `07:356`, `:359-360`, `:1150`, `:1196`). That is the "unload
      after the budget" and the PENDING of the matrix row (`08:477`).
    - *The form of the report.* ADR-063 decision 34 gives the definition `sidecars` to
      no ADR, so this ADR fixes the two parts of its process form that the protocol
      needs, and the S2b part of ADR-047, which owns the endpoint table, fixes the rest
      (decision 39). `Endpoint(name)` returns the endpoint and the attempt value of that
      instance's line of the table. `Report(name, attempt)` says that the consumer got
      no answer at the endpoint it was given with that attempt value. A report carries
      nothing else, and a provider never dials or probes an instance. The attempt value
      is a random value in the line, which `plugin enable` replaces before it submits.
    - *What clears a report.* Two things, and nothing else. (1) Time: the provider
      offers the endpoint again 5 s after the report. The wait doubles, to 60 s, for
      each report that follows an offer by less than 60 s; a later report starts from
      5 s. Each offer is one request to the kernel to check again, which loads the
      proxy, and that load is one dial. (2) A new `plugin enable`: a report holds only
      against the attempt value it names, so the generation of an `enable` always
      dials. A rolled-back `enable` restores the line with the other files of the
      snapshot (ADR-062 decision 23).
    - *What this costs and gives.* An absent instance costs at most one load, one dial
      of at most the handshake wait and one unload a minute. The provider logs a report
      and a return once each, not each offer. An instance that comes back, or that the
      operator starts, is picked up within a minute with no command, which is the
      "reconnect" of the boot cell (`08:477`; `test/failure-matrix/matrix.yaml:362`).
      `plugin start` reaches no running process (ADR-062 decision 15), so it clears
      nothing by itself. A known ceiling: `plugin enable` of a row that is already
      enabled and PENDING changes no composition, so it brings the next offer no nearer.
    - *The exit path.* In step C2 of ADR-063 decision 27, `plugin enable` before
      `plugin start` dials, gets no answer and reports; the row is PENDING, the verdict
      fails and the files, the line among them, are restored. In step C3 `plugin start`
      starts the unit and `plugin enable` writes a new attempt value, so the report of
      C2 no longer holds and the load dials.
    - *The path of the request.* The kernel runs a check again only after a
      notification for the key, and no plugin can send one (Context). The provider
      therefore needs a way to ask. This ADR proposes a consumer-bound key of the
      launch definition, which boot provides and which carries one call that takes no
      argument: "the availability of `sidecars` may have changed". Its one consumer is
      `aiops/sidecars-static`, which then injects that key and `clock`, for its waits.
      The other way is an ADR-034 addition. The choice is question Q10, and it changes
      counts and lines that question Q10 lists.
    - *A denial is not "not ready".* A denial of the gate at the handshake, a peer that
      fails decision 21, a revoked pin, a bound of decision 19 that ends a session and a
      broken rule of the protocol each fail the proxy at once, with the check or the
      rule named and no budget: the row is FAILED (`08:510`; ADR-063 decision 66).
      `restart-policy` retries it like any FAILED fiber, and each retry is a new dial,
      so an instance that the operator starts with the right image is picked up with no
      new generation (`03:66`, `:88`; `07:367`). When `restart-policy` gives up, the
      row stays FAILED until an operator updates it (`07:367`); at S2b that is `plugin
      disable`, `plugin start` and `plugin enable`.

    No kernel change is planned for this with question Q10 (a). Two steps above rest on
    what the kernel does and no test shows yet: that a notification after a report moves
    a consumer that is LOADING or ACTIVE to PENDING, as a withdrawn provision does
    (`07:359-360`; `sdk/kernel/owner.go:1118-1143`), and that an ACTIVE proxy can fail.
    The first failing tests of group 2 prove both. If either needs a kernel change, that
    change is an ADR-034 addition under ADR-063 decision 3, proposed before it merges.
    The choice against the other states and the other ways back is question Q3.

    Note of 2026-11-29, with the owner answers of that date on the S2b part of ADR-047
    (questions Q24 and Q25 of that part, each with (a); its decisions 61 and 62). Two
    points are added, and no wait and no state above changes.
    - *What clears a report* gains a case (Q24 (a) of that part). A name that an
      availability check refused for want of a line of the endpoint table is held by
      the provider, which asks the kernel for the check again on the waits of (1): 5 s
      after the refusal, doubling to 60 s while the line stays missing, through the key
      of decision 49. Each request is one read of the table, with no load and no dial
      while the line is missing. A line that `plugin start` writes for a row that is
      already enabled is then answered within a minute, with no command.
    - *Which instance the proxy waits for* (Q25 (a) of that part). The key `sidecars`
      declares an intercept config type that lists instance names, a consumer declares
      its need with `NeedWith`, and the provider reads the names with `Intercepts`; the
      kernel does not change. The proxy is such a consumer and declares its need with
      the plugin id of its artifact. That the proxy, a row built from the manifest at
      install (`03:490`), can declare that need was read and not run.
    - What the proxy does when `Endpoint` returns the error `ErrNotReady` of that part
      is not answered by the set. The section "Owner answers of 2026-11-29" leaves it.

    Note of 2026-12-05 (answers G2-Q1, G2-QD and G2-QB of the owner answers of
    2026-12-05 on group 2): the last bullet of the note of 2026-11-29 is answered by the
    tenth addition under decision 35. The proxy treats `ErrNotReady` as an instance that
    is not answering, with no `Report` and never a denial. At load it makes no dial,
    returns no error and waits; inside the handshake wait it looks the endpoint up again
    on each notification, or after one `Timings.FirstWait`, and dials when a line is
    there. On a reconnect it counts as a dial that got no answer inside the budget. The
    waits of *What clears a report* are values of `sidecars-static` and not of the
    kernel side.

    Note of 2026-12-06, decided under the owner's delegation of 2026-12-05 (the eleventh
    addition under decision 35): after the handshake wait at load, or the budget on a
    reconnect, an `ErrNotReady` at the last lookup ends as *The report* ends: the proxy
    looks the endpoint up again every `Timings.FirstWait` and reports a line that comes
    back, so the row is PENDING and the next offer loads it again. The row that a report
    leaves PENDING says what it waits for through the status: the provider of
    `sidecars` says through the key of decision 49 which instances it holds after a
    report, each with the time of the report, and the launcher names them.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (the twelfth
    addition under decision 35): after a report the proxy goes on looking the endpoint
    up every `Timings.FirstWait`, and reports a line whose attempt is not the one that
    it reported last, as a line that plugin enable wrote between the last lookup and the
    report, so such a row is PENDING too. A refusal of the `Hello` or of the session
    with a code alone, by the note of this date at decision 10, fails the proxy and is
    never reported as an instance that did not answer.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (the addition
    of that date under decision 35 on the lows of the exit): in *What clears a report*,
    a report of the attempt that a report holds, made before the offer of that hold,
    keeps that hold with its time and its wait, asks for the check and logs nothing. So
    the wait doubles once for the reports that follow one offer, whatever the number of
    consumers that report it.
19. **The bounds on what a peer may send.** The peer of the kernel is third-party code,
    so each bound is checked by the receiver before the content is used (ADR-063
    decisions 28 and 34).

    | What | Bound | When it is passed |
    |---|---|---|
    | `Hello` | 4,096 bytes as encoded; at most 16 majors; at most 8 entries of `diagnostics`, a key of at most 64 bytes and a value of at most 256. The bounds on the parts fit inside the bound on the whole | The receiver refuses the `Hello`. The kernel closes the connection; the plugin answers `bound` |
    | Any other message, as encoded, in either direction | 4 MiB | The receiver ends that call or that session with `bound`. A session ended this way fails the proxy; it is not a lost session and has no budget |
    | `Identify` | The plugin id in the grammar of the manifest reader; a version of at most 64 bytes; at most 64 definitions and 64 feature names, each of at most 128 bytes | The kernel sends `Bye` with `bound` and the proxy fails |
    | Registrations held by one activation | 256 | The `Register` is refused with `bound`; the session stays |
    | Callbacks in flight on one activation | 64 | The `Callback` is refused with `bound`; the session stays |
    | Sessions lost by one proxy row that were not held | 8 in ten minutes | The proxy fails with `flapping` (decision 18) |
    | Telemetry of one instance: metrics, spans and logs (note of 2026-12-23) | Six bounds, of the row or the distribution, in the table of the addition of 2026-12-23 under decision 35 | What passes is dropped and counted; the session and the row stay |

    - One rule for the log of `Hello`. A receiver that refuses a `Hello` logs the peer's
      identity, the bound that was passed and the sizes, and nothing of the content. A
      receiver that accepts one logs its majors and its entries of `diagnostics`, each
      value quoted with its control characters escaped. So no log ever holds more of
      `diagnostics` than the bound (ADR-063 decision 28).
    - The SDKs apply the size bounds to what the kernel sends as well.
    - A known ceiling: S2b sets no bound on the rate of messages inside a session. A
      peer that floods costs the one goroutine that reads its session, and a rate bound
      is added by an addition to this ADR when S4b measures remote rows (ADR-036).

    Note of 2026-12-01, the owner answers of 2026-12-01 on group 1 (the addition of
    that date under decision 35): the second row of the table holds as built where the
    receiver's transport refuses the frame before any code of the SDK reads it, which
    gRPC does for a message over its size limit. A receiver whose transport refuses a
    frame over 4 MiB ends with `RESOURCE_EXHAUSTED` and no reason, and the peer gets no
    `Bye`. The kernel side reads its own transport's refusal, by the text with which
    gRPC refuses a message over its size limit, as `bound`, so the proxy fails. A
    sender refuses its own frame over 4 MiB with `bound` and does not send it, so the
    kernel never sends one, and `sdk/remotehost` sends no `Register` and no `Callback`
    over the bound. The kernel's reading rests on a text of grpc-go that is not an API:
    the cases of the kernel side on a frame over 4 MiB, run on the version that the
    register pins (ADR-054 decision 28), show a change of that text at a bump.

    Note of 2026-12-02, the owner answers of 2026-12-02 on group 1 (the addition of
    that date under decision 35): the kernel side's refusal of its own frame over 4 MiB,
    by the note above, takes this form for the `Result` that answers a `Callback`.
    Where the payload that the caller's `Peer.Callback` returns would make that `Result`
    pass 4 MiB, the kernel side checks the size before it sends, answers that `Callback`
    with a `Result` of status `bound` and no payload, and keeps the session, as
    `sdk/remotehost` does for the reply of a contribution over the bound.

    Second note of 2026-12-02, the second owner answers of 2026-12-02 on group 1 (the
    addition under decision 35 that names that set): `sdk/remotehost` bounds what the
    reader of its session queues. At most one `Pong` is pending at a time, and a `Ping`
    that arrives while one is pending adds nothing; the answers to frames of unknown
    kinds share one pending answer in the same way. No new number enters this decision
    and its table gains no row. With the bound, a kernel that floods costs the plugin
    process the one goroutine that reads its session and at most two answers that wait
    to be sent, as the known ceiling above has it.

    Note of 2026-12-04, the owner answers of 2026-12-04 on group 1 (the addition of that
    date under decision 35). Three points:
    - The sender's refusal of its own frame over 4 MiB, by the note of 2026-12-01 above,
      takes this form for an `Activated` and a `ConfigUpdated` of `sdk/remotehost`
      (answer 4): it measures each before the send, and one that would pass 4 MiB is
      sent with a status whose code is `RESOURCE_EXHAUSTED`, whose reason is `bound` and
      whose text is cut, as the kernel side answers a callback whose `Result` would pass
      4 MiB (the note of 2026-12-02 above).
    - The kernel side reads another refusal of its transport by the text of gRPC, as it
      reads that of a frame over 4 MiB: the refusal of a frame of the plugin that the
      decoder cannot read, which ends the session with `protocol` (answer 2; decision
      10, its note of this date). That reading also rests on a text of grpc-go that is
      not an API.
    - A second `Hello` on one connection is refused by `sdk/remotehost` with `protocol`
      before it is read, so one over a bound of the first row of the table gets
      `protocol` and not `bound` (answer 10).

    Note of 2026-12-24 (the addition of that date under decision 35 on `signals`): the
    reply of a call of a definition's service holds at most 65,536 messages, and the text
    of its status 4 KiB.

    Note of 2026-12-23 (the addition of that date under decision 35): the ceiling on the
    rate of messages stands for every frame but `Logs` and the exports of `metrics` and
    `tracer`, whose rate the proxy bounds before it decodes them.

### The identity of the kernel and of an instance

20. **The form of each identity.** Each is an ECDSA key pair on the curve P-256 and one
    self-signed X.509 certificate, version 3, made with the standard library of Go
    inside the operations plugin. No module is linked for it.

    | Field | The instance's certificate | The kernel's certificate |
    |---|---|---|
    | Name | The subject common name is the plugin id, and one URI name is `aiops://plugin/<plugin id>` (ADR-063 decisions 23 and 55) | The subject common name is `aiops-kernel`, and one URI name is `aiops://kernel` |
    | Basic constraints | Not a certificate authority, critical | The same |
    | Key usage | Digital signature; extended usage: server authentication | Digital signature; extended usage: client authentication |
    | Validity | From one hour before it is made to 9999-12-31T23:59:59Z, the value that RFC 5280 section 4.1.2.5 gives a certificate with no well-defined expiry | The same |
    | Serial | 128 random bits | The same |

    - Neither certificate can issue another, and the check of decision 21 is an exact
      comparison, so no key of the site can mint an identity (ADR-063 decision 55).
    - The kernel side and `sdk/remotehost` are written on the TLS of the Go standard
      library and build no chain: each compares the certificate that the peer presents
      with the one it holds.
    - `serve()` cannot do that alone. The TLS inside `grpcio` verifies the dialler
      against a set of roots before any code of the SDK runs, so `serve()` gives it the
      kernel's certificate as the only root and then compares the presented certificate
      itself (decision 21). The library must therefore accept a certificate that is not
      a certificate authority, and whose key usage has no certificate signing, as its
      own trust root. That has not been run (decision 38). The instance's certificate is
      never verified by that library: only the Go kernel verifies it.
    - If the pinned `grpcio` refuses the form, the kernel's certificate alone changes:
      it is marked a certificate authority with a path length of 0, and its key usage
      gains certificate signing. `serve()` and `sdk/remotehost` still refuse every
      presented certificate that is not equal to the pinned one. A certificate signed by
      the kernel's key would then complete the TLS handshake inside `serve()` and be
      refused by that comparison, before `Hello` is answered. "No key of the site can
      mint an identity" would hold by the comparison and no longer by the form, which
      touches the words of ADR-063 decision 55. The form does not change without the
      owner's word (question Q14).
21. **Each side trusts exactly one certificate.** The connection is TLS 1.3 with both
    certificates presented; the kernel side offers nothing lower, and it is one end of
    every connection. The pin of a peer is the SHA-256 of the DER encoding of its
    certificate.
    - The kernel accepts the instance only when the presented certificate equals the
      pinned one and its URI name is the plugin id of the row that dials. The host name
      of the endpoint plays no part: the endpoint table may change it.
    - `sdk/remotehost` and `serve()` accept a dialler only when the presented
      certificate equals the kernel's certificate in the instance's directory, whatever
      the TLS library has already verified.
    - Both checks finish before `Hello` is answered (ADR-063 decision 23). A peer with
      another certificate, with a certificate signed by either pinned key, or in
      plaintext is refused, and the refusing side logs the fingerprint it saw. Note of
      2026-11-28 (decision 54): the last clause is revised. A side logs the fingerprint
      it saw where its own comparison makes the refusal: the kernel side and
      `sdk/remotehost` always, and `serve()` in its comparison of the bullet above.
      Where the TLS of `grpcio` refuses the dialler first, the line of the library is
      the record, with the reason and no fingerprint. The refusal is unchanged.
    - On success each side logs the identity it verified, once per connection: the
      kernel logs the plugin id and the fingerprint of the instance's certificate, and
      the SDK logs the kernel's name and the fingerprint of its certificate. Step C3 of
      ADR-063 decision 27 reads those two lines.
22. **The row and the tenant come from the connection** (`07:1128`; `03:162`). The row is
    the row of the locked plugin whose pin the dial used, and the tenant is `default`
    (ADR-063 decision 23). From S4b the certificate is issued for (tenant, plugin
    instance) and the same rule reads the tenant from it (`00:410`; delivery:370).
23. **Where the key material lives.** All of it is under `$AIOPS_HOME/remote/`, written
    by `aiopsctl` under the write lock of the home (ADR-061 decision 19), and the kernel
    only reads it. The S2b part of ADR-047 enters these paths as rows of its home table
    (ADR-063 decision 34).

    | Path under `$AIOPS_HOME` | Holds | Read by | Given to a unit |
    |---|---|---|---|
    | `remote/kernel/key.pem`, `remote/kernel/cert.pem` | The kernel's key and certificate | The server process, at every dial | Never: no unit binds `remote/kernel/` (ADR-063 decision 23) |
    | `remote/pins/<plugin id>/cert.pem` | The pin: the certificate that the kernel accepts for that plugin's instance | The proxy, at every dial and at every liveness check | Never |
    | `remote/instances/<plugin id>/key.pem`, `cert.pem`, `kernel.pem` | The instance's key, its certificate and a copy of the kernel's certificate | The instance | This directory and no other, read-only (ADR-063 decision 25) |

    - The home is of mode 0700 and the first two rows are files of mode 0600 that the
      site user owns, like every file of the home (ADR-047 decision 14). A kernel
      container reads them through the read-only bind of the home (ADR-047 decision 15).
      The kernel writes none of them, and none is under `run/`, the one directory that
      the kernel writes (ADR-047 decision 13).
    - The instance's user is not the site user (ADR-063 decision 25), so the third row
      needs a mode that this user can read. Decision 24 proposes it and question Q5 puts
      it to the owner.
    - A private key exists in one file. A command of the operations library that
      replaces or deletes one holds its copy in the snapshot of the home only while the
      command runs (ADR-047 decision 13). No key is in an artifact, an image,
      `plugins.lock`, a dump or a log, and a log names a plugin id and a fingerprint
      (ADR-063 decision 23). The owner's answer of 2026-12-14 on G5-D17
      distinguishes the three byte-identical public examples in the builder's
      pinned toolchain from credentials (ADR-063 decision 28). It permits no
      project key in any output.
    - The SDK learns its two inputs from two variables that the unit template sets and
      no artifact can set (ADR-063 decision 25): `AIOPS_REMOTE_LISTEN`, the address to
      listen on, and `AIOPS_REMOTE_CREDENTIALS`, the path of its directory.
    - `sdk/remotehost` and `serve()` listen in exactly two forms. With TLS:
      `AIOPS_REMOTE_LISTEN` is a TCP address and `AIOPS_REMOTE_CREDENTIALS` names a
      directory that holds the three files. Without TLS, for a check runner (decision
      27): `AIOPS_REMOTE_LISTEN` names a Unix socket, `AIOPS_REMOTE_CREDENTIALS` is not
      set, and the directory of the socket is of mode 0700 and owned by the user of the
      process. Every other combination refuses to start and names what is wrong: no
      listen address, a TCP address with no credential directory, a Unix socket with
      one, a socket directory of another mode or owner, and a credential directory that
      lacks a file. Neither SDK has an option that serves TCP in plaintext.

    Note of 2026-12-04, the owner answers of 2026-12-04 on group 1 (the addition of that
    date under decision 35, its answer 7): `sdk/remotehost` listens in the two forms of
    the last bullet on the platforms that the Go build constraint `unix` names. It
    builds on every other platform on which the Go modules of the SDK build, and there
    it refuses the Unix socket form at start and listens in the TLS form alone; the
    check that the directory of the socket is owned by the user of the process is built
    only on `unix`. A cross-build of the module, for `GOOS=windows` and `GOOS=darwin` at
    least, runs in its step of CI and in the Makefile.

    Second note of 2026-12-04, the second owner answers of 2026-12-04 (the addition
    under decision 35 that names that set, its answer 4): `sdk/remotehost` builds on
    every platform on which grpc-go, which it links, builds, in place of every platform
    on which the Go modules of the SDK build, as the note of 2026-12-04 above has it.
    grpc-go v1.82.1, the version that the register pins, does not build for
    `GOOS=plan9`, so neither does `sdk/remotehost`; that is recorded as a limit of
    grpc-go at that version. The rest of that note stands. The comments of the Makefile,
    of `ci.yml`, of the package documentation and of the tests of the module say the
    same.

    Note of 2026-12-12, the first confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. The form of a listen value is decided by the
    address: a value that opens with `unix:` or `uds:` names a Unix socket, whose
    directory `own_dir` checks for mode 0700 and the user of the process, and a value of
    either scheme with `AIOPS_REMOTE_CREDENTIALS` set is refused in the words that the
    absolute form already gave. Before, only a value that `os.path.isabs` held took the
    Unix form and reached `own_dir`; a scheme value with credentials passed to the TCP
    form, grpcio bound the socket that the scheme named under a TLS listener, and
    neither the mode nor the owner of its directory was read. Not chosen: refusing every
    scheme value in the TCP form, with the words it gives, which refuses a value whose
    path lies in a directory of 0700 that `own_dir` admits; and reading the remainder of
    the scheme as a TCP address, which binds the socket that the value names as a port
    name.
24. **The instance's directory is readable through the site user's group.** `aiopsctl`
    writes `remote/instances/<plugin id>/` with mode 0750 and its three files with mode
    0640, under the site user and that user's group. The unit runs the instance with a
    user id that is neither the site user's nor 0 and with the site user's group as its
    only group. On the host the 0700 home keeps every other user out of the directory,
    whatever their group. Inside the instance nothing else of the home is bound, so the
    group reaches no other file, and the reload socket checks the peer's user id, not
    its group (ADR-062 decision 5). This is one exception to "each file with mode 0600"
    of ADR-047 decision 14, and question Q5 holds the other ways. Whether the instance's
    user reads the files under each runtime and mapping that ADR-047 decision 14 admits
    has not been run (decision 38). Note of 2026-11-28, with the owner's answer to
    question Q18 (decision 57): the modes, the group and the guard of this decision are
    replaced by those of ADR-047 decision 43. The directory is of mode 0755 and its
    three files of mode 0644, the unit's user is the pair `65532:65532` and holds no
    group of the host, and on the host the guard is the home and the three directories
    of mode 0700 above the instance's directory. The heading and the first two
    sentences no longer hold. The exception to ADR-047 decision 14 stays one, in the
    form of ADR-047 decision 43. Note of 2026-11-28, with the owner's second answers of
    that date (decision 62): the words "holds no group of the host" of the note above
    read "names no group of the host". The unit names the pair `65532:65532` and no
    group of the host. A runtime that keeps the user adds the site user's group to the
    process of the instance, and that group reaches no file through the one bind.
25. **Lifetime and rotation.** A pair has no expiry: it is valid while it is pinned, as
    a signer key is valid while `trust.yaml` lists it (`00:415`). A date in a
    certificate would stop a single host at a time that no leader is there to move.
    - The instance's pair lives from the `plugin install` or the `plugin start` that
      made it to the `plugin disable` or `plugin remove` that revokes it (decision 26).
    - It is rotated by revoking it and making a new one: `plugin disable`, `plugin
      start`, `plugin enable`, with the plugin's contributions absent in between, as a
      new version arrives at S2b (ADR-063 decision 69).
    - The kernel's pair is made by the first `plugin install` that needs it and lives
      while the site holds an installed remote plugin. The `plugin remove` that removes
      the last one deletes `remote/kernel/`, and the next install makes a new pair. An
      instance trusts only the copy in its own directory, which install and `plugin
      start` write from the current pair.
    - Who can read the kernel's key: the site user; code inside a kernel container,
      which reads the home through a read-only bind and cannot write it (ADR-047
      decision 15; `08:510`); and whoever holds a copy, as a backup of the home. A
      reader of the key can stand in for the kernel towards every instance of the site
      (`00:413`), and need not be able to write the home.
    - Without a command, the only renewal of the kernel's pair is to remove every remote
      plugin of the site and install each again. This ADR therefore proposes one
      command that renews the kernel's pair alone: under the write lock it makes a new
      pair, writes `kernel.pem` into every instance's directory, replaces
      `remote/kernel/` and restarts the units it finds running. Each open session is
      lost with its unit and returns inside the reconnect budget on the new pair. It
      submits no generation. Its form is the S2b part of ADR-061. Question Q4 holds the
      choice, with the way that adds no command.
26. **Revocation with no leader.** The proxy reads the pin, the kernel's key and the
    kernel's certificate from their files at every dial and keeps none across dials,
    so a change of those files takes effect at the next dial, with no leader and no
    restart of the process (ADR-063 decision 23).
    - Revocation does not depend on the unload. At every liveness check the proxy reads
      the pin again. When it is absent, or is not the certificate that the open session
      was opened with, the kernel sends `Bye` with `revoked`, closes the connection and
      the proxy fails with that reason. So a session whose pin is gone ends within one
      liveness interval, 10 s by default, whatever the generation did.
    - With the pin absent the proxy makes no connection: it fails with the reason
      `revoked` before any byte is sent.
    - `plugin install` makes the kernel's pair on first need, the instance's pair, the
      instance's directory and the pin, in the same write as the lock entry, and a
      denial writes nothing (ADR-063 decisions 17 and 55).
    - `plugin disable` first deletes the pin, where no enabled row of another profile
      of the site names the plugin; then it submits the generation that unloads the
      proxy, which ends the open session; then it handles the outcome as the table
      below says (ADR-063 decisions 23 and 68; `03:495`; `07:1195`). While another
      profile's enabled row names the plugin it unloads the proxy of its own profile
      and touches no credential.

      The rule of the table: the pin follows the files. Where ADR-062 decision 11
      restores the snapshot, the pin returns with it and the unit is left as it was.
      Where it keeps the files, the pin stays deleted and the unit is stopped.

      | Outcome of ADR-062 decision 11 | The pin | An open session | The unit |
      |---|---|---|---|
      | `passed`, and the result shows the change | Stays deleted | Ended by the unload | Stopped |
      | `passed`, and the result does not show the change: a later layer keeps the row enabled | Stays deleted. The command exits 1 and says that the credential is revoked and which layer keeps the row | Ended with `revoked` at the proxy's next liveness check. The row is then FAILED until the layer is changed and the row is started and enabled again | Stopped |
      | `rejected`, `rolled back`, `rollback failed`, or `abandoned` with `state-unknown` | Restored with the snapshot | Kept, or, where a liveness check fell while the pin was absent, ended with `revoked`: the row is FAILED and returns with the next retry of `restart-policy`, which reads the restored pin | Not stopped |
      | An error line before an id exists | Restored with the snapshot | As the row above | Not stopped |
      | No final result, before the second submission | Stays deleted | Ended with `revoked` at the next liveness check | As the outcome of the second submission |
      | No final result on the second submission: `abandoned` without `state-unknown` | Restored with the snapshot | As for a restored pin above | Not stopped |
      | No final result on the second submission, any other case; `--wait` elapsed; the connection lost after the operation was accepted | Stays deleted | Ended with `revoked` at the next liveness check | Stopped |
      | No process runs the profile | Stays deleted | None exists | Stopped |
      | A process runs the profile and nothing answers | Stays deleted | Ended with `revoked` at the next liveness check of that process | Stopped |

    - `plugin remove` revokes as `disable` does and, after a result that shows the
      change, deletes `remote/instances/<plugin id>/` and `remote/pins/<plugin id>/`
      with the other kept files, when no profile names the id (ADR-063 decision 68;
      ADR-047 decision 10). In every other outcome its pin follows the table.
    - A revoked pair never returns: from the revocation the kernel refuses a stream
      that the old credential opens, "on that dial and on every later one" (ADR-063
      decision 23). A plugin that is enabled again therefore needs a new pair, and some
      command must make it. This ADR proposes `plugin start`: with no pin it makes a
      new key pair and certificate, replaces the three files of the instance's
      directory, writes the new pin and then starts the unit, or restarts it when it
      is already running, so that no instance keeps the old key. With a pin it writes
      nothing and starts the unit when it is not running. So an instance started again
      with the old key opens no stream on any later dial, also after the row is enabled
      again (ADR-063 decisions 23 and 28).
    - That makes `plugin start` a second command that makes an identity, where `00:412`,
      `02:483` and ADR-063 decision 55 name `plugin install` alone. It also changes the
      systemd flow of `08:1293`: after a `plugin disable`, `systemctl enable --now`
      starts the unit with the revoked key, and the operator needs `aiopsctl plugin
      start <id>` there too. The choice of the command, with the lines it edits, is
      question Q11; what `plugin start` runs for a systemd unit is the S2b part of
      ADR-061.
    - `plugin enable` refuses a row whose pin is absent before it submits anything, as
      it does for a missing endpoint, and prints the exact command `aiopsctl plugin
      start <id>` (ADR-063 decision 17). The text and the exit code are the S2b part of
      ADR-061.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (the twelfth
    addition under decision 35): a connection of `Dial` reads the pin at its dial, as
    its handshake ends and every liveness interval after. A pin that goes during the
    handshake ends the session at its end, after the session stream has opened and the
    gate's verdict has run, with `Bye` with `revoked` before any `Activate`, so no
    config of the row reaches the instance.

    Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (finding 6 of
    the review round of group 3, S2b report §4 (aq)): row 2 of the table, "`passed`, and
    the result does not show the change: a later layer keeps the row enabled", is read
    with ADR-063 decision 68 and ADR-061 decision 49, which came after it. `disable`
    revokes only where no enabled row of any profile of the site names the plugin once
    the change is made, read from the render of the changed profile, and a later layer
    that keeps the row enabled in that profile is such a row. So under that layer no pin
    is deleted, no unit is stopped, `Change.Unit` is `left`, and the change names the row
    and the layer that overrides it, with exit 1 where a process shows the row enabled
    (ADR-062 decision 11); the row of the table describes no outcome that the code
    reaches. Not chosen: a render that leaves the changed
    profile out of the count, which revokes and stops as row 2 has it and breaks the
    reading of decision 68 that a row enabled by the site's own files still names the
    plugin.
27. **Who dials without a site's credential.** Four runners reach a plugin process that
    no site installed. Each uses one of the two forms of decision 23 and no third.

    | Runner | Transport | Identity |
    |---|---|---|
    | `plugin check`, steps 4 and 5; the fixture of decision 33 | A Unix socket, no TLS. The runner makes a directory of mode 0700, starts the plugin's entrypoint with `AIOPS_REMOTE_LISTEN` naming a socket in it and no credential directory, and is the only dialler | The process that the runner started (ADR-063 decision 54, reading 2) |
    | `plugin verify`, against a pulled image | The same Unix socket. The runner starts a container from the image by its digest, with no network, as the runner's own user, with that one directory bound into it | The container that the runner started |
    | `plugin smoke`; the T3 boot of a remote example (ADR-063 decision 31) | TCP with TLS, as on a server: the dial is made by a proxy inside a kernel that the runner boots. The runner makes a throwaway home, and the function that install uses makes the kernel's pair, the instance's pair and the pin in it. `plugin smoke` binds the instance's directory into the plugin's container as a unit does; the T3 runner starts the instance as its own process on a loopback address with that directory | The pairs of the throwaway home |
    | The stubs of the failure matrix; `test/remote/` | TCP with TLS, with pairs made by the same function (ADR-063 decision 64); the exit uses the pairs that `plugin install` made on the clean machine | Those pairs |

    - One function makes a pair, whoever calls it. It writes only into the home it is
      given. A runner that is not a command of a site gives it a throwaway home and
      deletes that home when it ends, so no pair of a test is ever in a site's home.
    - The Unix form carries the same `Hello`, the same session and check 3. No row of a
      server profile reaches it: the proxy dials only through the TLS function of
      decision 28, which refuses a Unix endpoint (ADR-063 decision 23).
    - The command forms of `plugin verify` and `plugin smoke` for remote code are the
      S2b parts of ADR-020 and ADR-061 (decision 39).

    Note of 2026-11-28, with the owner's second answers of that date (decision 64): the
    second row of the table, the row of `plugin verify`, no longer holds. The owner
    answered question Q24 of the S2b part of ADR-061 with (a), and the row reads:

    | Runner | Transport | Identity |
    |---|---|---|
    | `plugin verify`, against a pulled image | TCP with TLS, as on a server. `plugin verify` makes a throwaway home, and the function that install uses makes the kernel's pair, the instance's pair and the pin in it. It starts a container from the image by its digest as a unit, on a network of its own that is the network of ADR-047 decision 32, with the instance's directory bound into it as a unit binds it. The runner is a second container of the run on that network, whose first process is the binary that runs the suites. It dials the unit name on port 7443, as a kernel container does, with the throwaway kernel pair and the throwaway pin, which reach it through its one bind, the run directory. No process of the host dials the container, and no port is published | The pairs of the throwaway home, which serve that one run and are deleted with it. Neither the kernel's pair of a site nor the pin of an installed instance is used |

    The runners are still four, and each still uses one of the two forms of decision
    23: `plugin check` and the fixture the Unix form, and the three other rows the TLS
    form. The three other rows and the three bullets stand. In the second bullet, "The
    Unix form" is now the form of the first row alone. Decision 64 says which dial the
    row uses and what it leaves to other ADRs.

    Note of 2026-11-29, with the owner answers of that date: the row stands, and it
    names no image (decisions 66 and 67). Its words "which reach it through its one
    bind, the run directory" are read: the throwaway kernel pair and the pin reach the
    runner container through the run directory. What else is bound into the runner
    container, the suite binary that question Q25 (d) of the S2b part of ADR-061 has
    bound in read-only among them, is ADR-061's (decision 64).

    Note of 2026-11-29, the owner answers of 2026-11-29 (the owner's answer (d) to
    question Q25 of the S2b part of ADR-061, its decision 78): the transport and the
    identity of the row of `plugin verify` stand, as decision 64 has them. The runner
    container runs from the image of the kernel container that `image.yaml` of the home
    names, with the binary that runs the suites bound in read-only and run in the place
    of the entry point of that image. The words "through its one bind, the run
    directory", in the row and in the bullet "The identity" of decision 64, are read:
    through the run directory, its one writable bind; its one other bind holds the
    binary, read-only. ADR-061 decision 79 has the entry point of an image with no base
    layer run before `Verify` of remote code is written.

### The dial of the proxy and the lists of plugin vet

28. **Two dial functions, and no listener in a plugin.**
    - The kernel side of the protocol, the package of the module `sdk/remote` that
      ADR-063 decision 9 names, exports two dial functions and no other way to open a
      connection. The TLS dial takes the endpoint that `sidecars` gave, the three files
      of decision 23, the timings of decision 16 and a deadline, and returns a
      connection only after decision 21 has passed. It accepts only a TCP endpoint, a
      host and a port. For any other form, a Unix socket among them, it sends no byte
      and the proxy fails with the rule named. It has no variant without TLS. The Unix
      dial takes the path of a socket and nothing of a home.
    - The proxy plugin calls the TLS dial and never the Unix dial. The check runner in
      the operations plugin calls the Unix dial, for the socket of decision 27. So the
      endpoint table, a file of the site, cannot turn a server's dial into a plaintext
      one (ADR-063 decision 23).
    - The list of ADR-062 decision 13 gains no entry at S2b. The proxy opens no
      listener: the kernel dials and never the reverse, and callbacks ride the dialled
      connection (`07:1158`, `:1165`). The listener of an instance is opened by
      `sdk/remotehost` or by `serve()` inside the plugin's own process, so the
      directory of a remote Go plugin holds no call of that decision and vet reads it
      as it reads any plugin.
    - The kernel side of the protocol is in the module `sdk/remote`, so the kernel
      imports nothing that exists to run inside a plugin (ADR-063, question Q6 and
      decision 43). Vet reads calls and not what a library does: an in-process plugin
      that imported `sdk/remotehost` could open a listener through it. Whether the
      import boundary refuses that import is the S2b part of ADR-054 (decision 39).
    - The dial rule is not built before `dialer` exists (ADR-061 decision 38). When it
      is built, a call of either dial function is a dial under the rule, refused in
      every plugin, and the list of ADR-062 decision 14 gains two named entries:
      `aiops/remote` may call the TLS dial, and `aiops/operations` may call the Unix
      dial. That changes the words "one named exception" of `07:1405` and harness:58.
    - The other way is to dial through `dialer`. On a self-host `dialer-guarded` refuses
      link-local addresses only by default (`00:450`), so the address of an instance is
      already admitted there and that way costs nothing in ranges at S2b; the cost
      appears in hosted, where the refused ranges are the cell's, from S4b and S9b.
      What speaks against it at S2b is something else: the proxy's injects hold no
      `dialer` (`03:72`), `dialer` exists for a URL that a tenant supplied (`00:450`)
      and this endpoint is a line of a site file, and the peer is authenticated by its
      pin before any byte of the protocol. The choice is question Q6.

    Note of 2026-11-28, with the owner's answer to question Q21 (decision 60): the
    kernel-side package exports the TLS dial and no Unix dial, so it has one dial
    function where the heading counts two. The last sentence of the first bullet and
    the second sentence of the second do not hold: the check runner brings its own
    connection to the socket of decision 27, on the Unix dial of `internal/remotesuite`
    (ADR-044 decision 45). In the fifth bullet the list of ADR-062 decision 14 gains one
    named entry, `aiops/remote` for the TLS dial, and none for `aiops/operations`. The
    rest of the decision stands.

### The scope of the Python SDK

29. **What `aiops-sdk` holds at S2b** is the parts of `07:1205-1213`, as ADR-063
    decision 18 lists them: one generated module per `contrib` definition and major;
    `@contributes`; `@listens`; `aiops-sdk manifest`; `serve()`; the fixture
    `aiops_sdk.testing.host()`; and the template. At S2b the generated modules are
    those of `echoers` and `stampers` (ADR-063 decision 14). The wheel holds the
    callback envelope of decision 13 and no client of any definition: the client of the
    test definition is test code under `python/` and ships in no wheel (ADR-063
    decision 51). A Python plugin is always remote (`07:1203`). The hand-written Python
    stays under the cap of ADR-063 decision 36. Note of 2026-11-27, with the owner's
    answers on the S2b part of ADR-048: the generated modules are those of three kinds
    of definition, one marked `contrib`, one marked `callback` and one that owns a hook
    marked remote, one module per definition and major (ADR-048 decision 31; `07:1203`
    and `07:1207`; ADR-063 decisions 13 and 18, by notes of that date). The wheel of S2b
    still holds the modules of `echoers` and `stampers` alone, which own no hook and
    are no callback. The module of the test definition, which is marked `callback` and
    owns a hook marked remote, is generated into the tests of `python/` and is in no
    built package (ADR-048 decision 31).
30. **Interpreters.** The lowest interpreter is CPython 3.12, and at S2b the supported
    set is CPython 3.12 on Linux x86-64 with glibc: the one interpreter and platform
    whose wheels ADR-063 decision 35 read and that its decision 27 runs. The standard
    library of that version reads TOML, so `aiops-sdk manifest` needs no TOML package,
    and it writes the closed shape of `plugin.yaml` itself, so it needs no YAML package
    (ADR-063 decision 35). The Python job runs once, on that version (ADR-063 decision
    37). A version or a platform joins the set by an addition to this ADR, after its
    wheels are read and the job runs on it (ADR-063 decisions 27 and 35). Question Q7
    holds the wider set.
31. **`serve()` is synchronous and runs calls on a pool of threads.**
    - It reads the two variables of decision 23, opens the listener in one of the two
      forms, authenticates every dialler (decision 21) and serves the `Hello` call, the
      session and the services of the definitions that the plugin's decorators name.
    - One activation per connection (`07:1211`): for each `Activate` it builds one
      instance of every class marked `@contributes`, with that activation's config,
      registers each and every `@listens` function, and answers `Activated`. It drops
      them when the session ends.
    - `serve()` serves 32 calls at once unless it is given another number. A
      contribution call and a listener call each take one thread of the pool for as
      long as they run, a streamed call for the whole of its stream. The `Session`
      stream takes one thread for as long as its connection is open, and a reconnect
      may overlap the session it replaces. So the pool holds two threads more than the
      number of calls, and the transport's limit on calls at once is set to the same
      sum. Note of 2026-11-28 (decision 56): the transport's limit is one counter over
      sessions and calls (R2-SIZE), so by itself it does not keep the two units for
      sessions. `serve()` counts the calls itself and refuses the call that would be
      number N+1, where N is the number of calls it serves at once. The pool and the
      transport's limit stay at N+2. Note of 2026-11-28, with the owner's second
      answers of that date (decision 61): the two units are kept against calls that
      run, cancelled or not. They are not kept against calls that are being refused: a
      call that the count refuses holds one unit of the transport and one thread of
      the pool until its handler has aborted (L-BURST-RECONNECT). A reconnect that
      arrives then may be refused with `RESOURCE_EXHAUSTED` at the transport's limit.
      That is a dial that got no session, and the proxy dials again inside the
      reconnect budget of decision 18. The sizes stand, and `serve()` gains no code
      beyond the count.
    - A call that finds no free thread is refused with `RESOURCE_EXHAUSTED`. The
      transport makes that refusal before any code of the SDK runs, so it may carry no
      `aiops-reason`, and the kernel acts on the code alone (decision 10). That
      behaviour of the pinned `grpcio` has not been run (decision 38). Note of
      2026-11-28 (decisions 55 and 56): the second sentence holds on one condition,
      that `serve()` installs no server interceptor, and it installs none. It is the
      refusal at the transport's limit of N+2. The refusal of call N+1 is made by the
      count of `serve()`, in the generated handlers, which is code of the SDK. Both
      carry `RESOURCE_EXHAUSTED` and no `aiops-reason`, and the kernel acts on the code
      alone.
    - A contribution object is called from several threads at once, as a provided
      service is in Go (`07:475`). A contribution is a plain method, as `07:1222-1228`
      sketches it. Coroutine contributions are not part of S2b.
    - A thread cannot be stopped from outside. When the deadline of a call passes or
      the kernel cancels it, the kernel has its answer at once, the call context says
      so, and the method runs until it returns.
    - On `UpdateConfig` it merges the values at `paths` into the activation's config,
      then calls the method `config_updated(config, paths)` of each live contribution
      object, in the order of their registration, and answers `ConfigUpdated`. The
      generated base class has that method and it does nothing by default. An exception
      of one is the error of `ConfigUpdated`, which ends the session and brings a new
      activation with the committed config (decision 16). Note of 2026-11-28 (decision
      59): `UpdateConfig` carries the committed config whole and no `paths`. `serve()`
      replaces the activation's config with it, merges nothing and calls
      `config_updated(config)`; the method has no argument `paths`. The rest of the
      bullet stands. That `paths` leaves the message and the method is question Q24
      of the section "Runs after the answers of 2026-11-28", which is open. Note of
      2026-11-28, with the owner's second answers of that date (decision 63): the
      owner answered Q24 with (a). The field leaves the message, the method is
      `config_updated(config)`, and the question is closed.
    - `sdk/remotehost` applies `UpdateConfig` through the hand-off that the plugin's own
      `Define` has, so the plugin's `Volatile` fields read the new values (ADR-063
      decision 49; ADR-034, G13). A plugin whose kept manifest marks no path volatile
      never gets the message: the loader restarts its row instead. An SDK that gets one
      for a plugin with no hand-off, or for an activation it does not hold, answers
      `ConfigUpdated` with `protocol`, with the same end.
    - On the first termination signal `serve()` stops accepting, lets calls in flight
      finish for at most 5 s and exits 0. With no common major it logs both lists
      (ADR-063 decision 28). It logs to the standard error stream; the telemetry
      callback arrives at S3 (ADR-063 decision 26).
      - Note of 2026-12-12, the first confirmation round of group 4, decided under the
        owner's delegation of 2026-12-05. "Lets calls in flight finish for at most 5 s"
        is the wait of the transport's own event: `transport.stop(5)` starts the stop
        and returns the event that grpcio sets once the server has stopped, so
        `serve()` waits on that event for 5 s before it logs the calls still running
        and leaves through `os._exit(0)`. Before, the process left about 7 ms after
        SIGTERM and cut a call in flight. Not chosen: a second timer over the pool,
        whose bound the transport's own event already gives; and `os._exit(0)` at once,
        which is no 5 s.
    - It ignores unknown fields, messages, calls and feature names and applies the
      bounds of decision 19 (`07:1126`; ADR-063 decision 28).
32. **The call context.** The first argument of every contribution method and of every
    listener is the call context (`07:1223`). It carries: the activation's config; the
    time left before the deadline, and whether the call was cancelled; the activation
    id, for logs; a logger; and one client per definition marked `callback` that the
    manifest's `uses` lists, under that definition's key, as `ctx.secrets` in the
    sketch of `07:1227`. The config of a context is the config at the moment the call
    began and does not change while the call runs; a call that begins after
    `ConfigUpdated` was sent gets the new config. A callback is a blocking call that
    carries what is left of the call's deadline as its `timeout_ms` (decision 16). The
    context carries no tenant and no row at S2b: both are the connection's (decision
    22), and the tenant reaches a plugin with the first definition that takes one,
    where S4b ratifies this ADR. A handle of decision 13 is a field of the request of
    the definition that mints it, not of the context. How a Python config type marks a
    field volatile is the S2b part of ADR-048 (decision 39). Note of 2026-12-23 (the
    addition of that date under decision 35): from S3 the client under a key has one
    method per call of its definition, beside the envelope, and `ctx.metrics` and
    `ctx.tracer` have the methods that the addition names.
33. **The fixture wraps `aiopsctl plugin check <dir> --json`** (`07:1212`; ADR-061
    decision 30). `aiops_sdk.testing.host(plugin=<dir>)` is a pytest fixture and a
    context manager. It finds the binary in the variable `AIOPSCTL` or on the search
    path, runs the command once and reads its report. `run_conformance()` passes when
    steps 4 and 5 of the report passed and otherwise fails the test with the report's
    one line per obligation (`07:1577-1578`; ADR-063 decision 17). The report is
    available to the test as read. `plugin check` runs no Python test, so the fixture
    cannot call itself (ADR-063 decision 54, readings 5 and 6). The fixture needs no Go
    toolchain and no container runtime (`07:1236`). S2b fixes these names: `host`, its
    argument `plugin`, and `run_conformance`. The sketch of `07:1236-1243` also shows
    arguments that seed a definition's fake, `tenant` and `secrets`, and `calls()`.
    This ADR proposes that they arrive with the first callback definition that ships in
    a release, at S3, by an addition to this ADR. `07:66` (R8) fixes "the method names
    ... of the test fixture ... the Python parts at S2b", so that is a change of a
    written line and is question Q12. Note of 2026-12-23: the three names are fixed by
    the addition of that date under decision 35.
34. **Version and pins.**
    - The version of `aiops-sdk` is a packaging number that no gate reads (`07:545`).
      Inside the repository it is `0.0.0`, as the Go SDK modules are `v0.0.0` (ADR-060
      decision 21). A release gives it the release's version with the leading `v`
      dropped; a pre-release suffix `-alpha.N`, `-beta.N` or `-rc.N` becomes `aN`, `bN`
      or `rcN`; and the build of the package fails on a release version of any other
      form. `serve()` sends it as `sdkVersion` in `Hello.diagnostics`.
    - The package declares three run-time dependencies, each at the exact version of the
      file that ADR-063 decision 35 read: `grpcio` 1.85.4, `protobuf` 7.36.2 and
      `typing-extensions` 4.16.0. The pins of `grpcio` and `protobuf` are conditional.
      The licence texts of the libraries inside their two native extensions are not
      read, and the owner made that reading a condition before the first Python
      dependency merges (ADR-063 decision 52). If it finds a text that L7 denies until
      reviewed, the dependency does not merge, the owner is asked with that text, and
      question Q15 (c) of ADR-063 is the other way: an `aiops-sdk` without that
      runtime, which rewrites decisions 20, 21 and 31 by an addition.
      Note of 2026-12-23 (the addition of that date under decision 35): a fourth
      run-time dependency, the OTLP messages of the `opentelemetry-proto` package, enters
      with the telemetry clients, once its files are read (ADR-063 decisions 35 and 52).
    - The `protobuf` pin and the pin of the proto compiler of ADR-063 decision 45 are of
      one release of that project and move together, and the compiler's reading is the
      condition of that decision. A case of the Python job imports every generated
      module under the pinned runtime, and fails when the generated code and the runtime
      do not agree.
    - The testing part adds `pytest` 9.2.0, which no plugin image needs to run (ADR-063
      decision 18). On CPython 3.12 on Linux its metadata on the package index requires
      four more packages: `iniconfig` from 2, `packaging` from 24, `pluggy` from 1.6
      below 2, and `pygments` from 2.15. None of the four was read (ADR-063 decision
      35), so none has a pin: each gets its exact version and the SHA-256 of its file
      with its reading, before the testing part merges.
    - Not read either, and each read before its first use (ADR-063 decision 35): the
      interpreter and the form in which CI and the exit fetch it, the base image of the
      Python plugin image, and the build backend of `aiops-sdk`. The licence record
      still has the gRPC runtime of the Python SDK as not read (licence:68); its row is
      written with the commit that first uses it.
    - One constraints file under `python/` holds every package of the set with the
      SHA-256 of each file that was read, and holds no package that was not read. The
      Python job, the exit and the image build of the template install from it with
      hash checking, so nothing unread can be installed, and the check of ADR-063
      decision 52 fails on a package of the set that has no register entry.
    - A pin moves only with a new reading (ADR-063 decision 35). Nothing is published
      before L14 clears (ADR-063 decision 26); whether the published package declares
      ranges is question Q9.

### Provisional, and what waits

35. **What "provisional" means here.** Until the first community release that ships
    major 0, a message, a field, a reason, a value of decisions 16 to 19 or a part of
    decisions 20 to 34 changes by a dated addition to this ADR, proposed and accepted
    as ADR-063 decision 2 has it, with the generated code and every plugin of the
    repository in the same pull request (ADR-063 decision 62). S5 ratifies the policy
    callbacks, `audit` and `credentials`, with the listener deadlines of decision 15 and
    the scrubbed payloads; S4b ratifies one tenant per connection, activations across
    replicas and the issued certificate (`08:1175`; `07:67`, R9).

    Addition of 2026-11-30, the owner answers of 2026-11-30 on group 1. On 2026-11-30
    the owner answered 18 points that the work of group 1 of ADR-063 decision 30 (the
    protocol, the modules, the adapter generator and the `contrib` minor of the toy
    registries) put to the owner. The set is named "the owner answers of 2026-11-30 on
    group 1", and its answers are numbered 1 to 18. This addition records answers 1, 4,
    11, 12 and 15, which fix names and values that no accepted line fixed: ADR-044
    decision 32 has this ADR name the seam of the kernel side and its dial, and ADR-054
    decision 39 has the roots of the compiler follow from where this ADR puts the files
    of `aiops.remote.v0`. It adds names and values and changes none that decisions 1 to
    34 write. The other answers are recorded where each is named: answers 2, 3, 5, 6,
    7, 10, 13 and 16 by notes at ADR-063 decisions 30, 36, 37 and 43; answer 7 also by
    a note under "How the work is run" in the S2b part of ADR-034; answer 8 by notes at
    `08:470`, `07:1198` and plugin record §11; answer 9, which settles the row of the
    S2b part of ADR-054 in decision 39, by an addition to that part; answer 14 by a note
    at ADR-044 decision 37; and answer 17, on question Q31 of the S2b part of ADR-061,
    in that part. Answer 18, on point 10.5 (d) of the licence record, is written on the
    branch `s2b/integration`, where section 10 of that record stands.
    - **The kernel side and its seam** (answer 1). The kernel side of the protocol
      (ADR-063 decision 9) is the package `sdk/remote/kernelside` of the module
      `sdk/remote`. Its seam (ADR-044 decision 32) is one function,
      `Over(cc, t Timings) *Conn`, and the handshake, the session and the one call path
      of the generated stubs are methods of `*Conn`. `cc` is a connection of the
      transport that the kernel side can close: the kernel side closes it on a `Hello`
      of the wrong kind, with no common major and when the session ends (decisions 2, 3
      and 5), so its type is not `grpc.ClientConnInterface` alone, which has no `Close`.
      The TLS dial of decision 28, built in group 2 of ADR-063 decision 30, is
      `Dial(ctx, endpoint, files, t Timings) (*Conn, error)` and returns the same
      `*Conn`. The proxy calls `Dial` and never references the seam, so the fence of
      ADR-044 decision 32 holds as written. `Timings` is the one value of the last
      bullet of decision 16: it holds the values of decisions 16 and 18, and its zero
      value is those values. The set names no function of the proxy package, the
      second seam of ADR-044 decision 32; this ADR names it before the code of the
      proxy, in group 2. Note of 2026-12-05: the owner answers of 2026-12-05 on group 2
      name it, `Over` of `plugins/remote`, give `files` the type `kernelside.Files`
      (answers G2-Q4 and G2-QA), and take the three waits of the offers out of `Timings`
      (answer G2-QB), in the addition of that date below.
    - **The files and packages of the protocol** (answer 1). `aiops.remote.v0` is the
      file `sdk/remote/v0/remote.proto`, in the Go package `remotev0`. The two kinds of
      a `Register` (decision 8) are the nested messages `Register.Contribution` and
      `Register.Listener`. The adapter generator (ADR-063 decision 13) is
      `tools/adaptergen`, one main package of the root module. The roots file of
      ADR-054 decision 39 is `tools/proto-roots.txt`, and it holds one root, `.`, the
      root of the repository, so a `.proto` file imports another by its path from that
      root.
    - **The proto of a definition** (answer 1). It is
      `sdk/def/<name>/v<N>/<name>.proto`, in the package `aiops.def.<name>.v<N>`: a
      namespace of the definition's own and not of the protocol major, so a new major
      of the protocol renames no service of a definition. It imports nothing (ADR-063
      decision 44). It declares one service, named as the Go contribution interface of
      the definition (`Echoer`, `Stamper`), with one rpc per method of that interface,
      named as the method. The messages of a method are `<Method>Request` and
      `<Method>Reply`. The request holds one field per Go parameter after the context,
      and the reply one field per Go result before the error, each named as its Go
      name in snake case. A result that the Go signature leaves unnamed is the field
      `result` where it is the one result before the error, and `result_1`, `result_2`
      and so on, in order, where there are several. So `EchoRequest` holds `msg`,
      `StampRequest` holds `body`, and `EchoReply` and `StampReply` each hold
      `result`, all of type `string`. The answer gives no field a number, and a number
      is on the wire, so the rule that numbers the fields is question Q29 of the
      section "Questions for the owner after the addition of 2026-11-30". No message
      is declared for the spec of a `Register` while a `Register` takes only a name
      and the contribution (`08:680`). Note of 2026-12-01: the owner answers of
      2026-12-01 on group 1 answer Q29 with (a), and the addition of that date below
      numbers the fields. Note of 2026-12-05: answer 2 of the owner answers of
      2026-12-05 says where that snake case splits, in the addition of that date below.
    - **The generated files and the diagnostics** (answer 1). The generated Go of a
      definition, under `sdk/remote/def/<name>/v<N>` (ADR-063 decision 44), is the Go
      package `<name>`. A generated file is named `*.pb.go` where `protoc-gen-go` writes
      it and `zz_*.go` where the adapter generator writes it. The entries of
      `Hello.diagnostics` (decision 2) are `sdk`, the module path of the sender's SDK;
      `sdkVersion`, the version of that module as the build information of the binary
      records it; and `release`, the release of the kernel, which a plugin sends empty.
    - **The entry of `sdk/remotehost`** (answer 4). The `main` of a remote Go plugin,
      which the remote Go form of the template writes in group 3, calls
      `remotehost.Serve(ctx, plugin, manifest []byte, adapters ...remote.Adapter) error`.
      `plugin` is the plugin's value, `manifest` the bytes of the `plugin.yaml` that the
      program was built with, whose digest `Identify` carries (decision 11), and
      `adapters` the generated adapter of each registry that the plugin contributes to.
      `remote.Adapter` is the adapter contract of the root package of the module
      `sdk/remote`. `Serve` reads `AIOPS_REMOTE_LISTEN` and `AIOPS_REMOTE_CREDENTIALS`
      and listens in one of the two forms of decision 23.
      - Each generated adapter carries its `name@major.minor`, and `Serve` sends those
        of the adapters it is given in `Identify.definitions` (decision 6).
      - The `main` passes the version that `Identify.version` carries. The signature
        names no parameter for it beside `plugin`, whose type the answer does not give,
        and the `kernel.Plugin` that the question proposed holds no version. How the
        version reaches `Serve` is question Q28 of the section "Questions for the owner
        after the addition of 2026-11-30", which the owner answers before the commit
        that fixes the signature of `Serve` (ADR-063 decision 33). Note of 2026-12-01:
        the owner answers of 2026-12-01 on group 1 answer Q28 with (a), and the
        addition of that date below gives the signature of `Serve`, with the version
        as a parameter of its own.
      - Whether the plugin has a hand-off (decision 31) is read from the volatile marks
        of `configSchema` in the manifest bytes, by a small reader in `sdk/remotehost`
        that uses no YAML module. Manifest bytes that the reader cannot read make
        `Serve` refuse at start.
    - **The registry of a `contrib` definition inside a plugin process** (answer 11).
      There the plugin half of the generated adapter provides the registry key of its
      definition (ADR-063 decision 8). `Register` crosses as a session `Register` of
      the activation (decision 8), and `sdk/remotehost` sends `Unregister` when the
      effect is disposed. A dispatch method, `Echo` of `echoers` and `Stamp` of
      `stampers`, makes no call and returns a fixed error with the text `not offered to
      a remote plugin`. `Inventory` lists the names that this activation registered. So
      one `Plugin` value registers in the same way in both runtimes (`07:1198`), reads
      its own registrations, and never meets an inactive state that did not happen.
    - **The kernel of a plugin process** (answer 12). `sdk/remotehost` builds one
      kernel root per process with `kernel.New` and runs one fiber per activation on it
      (decision 9; ADR-063 decision 8). It passes fixed values equal to the release's
      limits for the kernel process: a load, a drain and a dispose deadline of 10 s each
      (`dist/limits.yaml`), and the numbers that the file leaves to the launcher's
      defaults (`boot/limits.go:54`), `ArchiveLimit` 256, `EventWindow` 1,024,
      `ObserverQueue` 65,536, `OwnerInbox` 256 and `TerminalLimit` 256. The plugin's
      `Apply` then has in its own process the load deadline that it has in the kernel
      process (decision 16). Its log handler writes to the standard error stream.
    - **The grammar of the plugin id** (answer 15). The bound of decision 19 on
      `Identify.plugin`, the grammar of the manifest reader (ADR-048 decisions 4 and
      29), is checked with a validator that the caller of the kernel side passes it: the
      proxy, or the check runner, builds it on the manifest reader of `boot`. The
      module `sdk/remote` holds no copy of the grammar. An id that the validator refuses
      gets `Bye` with `bound`, and the proxy fails, as decision 19 has it. Note of
      2026-12-05: a plugin may not import `boot`, and answer G2-Q6 of the owner answers
      of 2026-12-05 on group 2 has the proxy take that validator from the key of ADR-063
      decision 57, in the addition of that date below.

    Addition of 2026-12-01, the owner answers of 2026-12-01 on group 1. The addition of
    2026-11-30 left questions Q28 and Q29 of the section "Questions for the owner after
    the addition of 2026-11-30" open, and the work of group 1 of ADR-063 decision 30
    left further points: lines that could not be built as written (ADR-063 decision 33)
    and places where this ADR is silent and the code had to choose. On 2026-12-01 the
    owner answered every one of them, each with the option recommended to the owner. The
    set is named "the owner answers of 2026-12-01 on group 1". This addition records the
    answers that this ADR holds: Q28, Q29, the listener of a Go plugin, the effect ids
    of an activation, the eleven readings of the protocol, the frame over 4 MiB, which
    also has a note of this date at decision 19, and the names of the oneof groups. It
    adds to decision 8 the rule that `effect_id` increases within an activation, which
    a note of this date at decision 8 also states. It qualifies one line that decision
    19 writes, the second row of its table, by which the receiver ends the session with
    `bound`: by the owner's answer, the note of this date at decision 19, a receiver
    whose transport refuses the frame ends with `RESOURCE_EXHAUSTED` and no reason, and
    the peer gets no `Bye`. Otherwise it adds names, values and readings where decisions 1 to 34 are silent or
    leave a choice (reading 3), and it changes no other line that they write. The other
    answers are recorded where each is named: the test definition by a note at ADR-063
    decision 30; the listener also by notes at ADR-063 decision 8 and at `07:1198`; the
    importers of the remote modules by a note at ADR-054 decision 57, with notes at
    `07:32` and `07:36`; and the case of ADR-054 decision 44 that passes on its base by
    a note at that decision. Code of group 1 that an answer changes is changed on the
    group 1 line, each change with a case that fails on its base, before group 1 merges
    (ADR-063 decisions 1, 29 and 30); the note of this date at ADR-063 decision 30
    lists it, with the edits of the records that group 1 owes.
    - **The version that `Serve` sends** (Q28 (a)). The entry of `sdk/remotehost` is
      `remotehost.Serve(ctx, plugin kernel.Plugin, version string, manifest []byte,
      adapters ...remote.Adapter) error`. `plugin` is the value that `plugin.Define`
      returns, and `version` is the `version` of the `plugin.yaml` whose bytes are
      `manifest`, which `Identify.version` carries (decision 6). The rest of the bullet
      "The entry of `sdk/remotehost`" of the addition of 2026-11-30 stands. The `main`
      keeps the version in step with its `plugin.yaml`. A drift is caught by
      `plugin check`, and at the first session by `Identify`, which the kernel answers
      with `Bye` and `protocol` (decision 6).
    - **The numbers of the fields of a definition's proto** (Q29 (a)). Each message of
      a definition's proto numbers its fields from 1 in the order of the Go signature:
      `<Method>Request` in the order of the parameters after the context, and
      `<Method>Reply` in the order of the results before the error. The adapter
      generator refuses a definition proto whose numbers differ. `EchoRequest.msg`,
      `StampRequest.body`, `EchoReply.result` and `StampReply.result` are each field 1.
      A change of the parameters or results of a method needs a new major of the
      definition, so the numbers hold within a major.
    - **A Go plugin listens on a remote hook through the key of the definition that
      owns the hook** (at decision 14). That definition offers a listen method on its
      key. In the plugin process the value that the adapter provides for the key sends
      a session `Register` of kind listener, with the hook and the stage, and a
      listener call is routed by `aiops-effect` (decision 9); in the kernel process the
      same method calls `On`. One `Plugin` value then listens in the same way in both
      runtimes, and two listeners on one hook at two stages are two registrations
      (decision 9). The kernel does not change (ADR-063 decision 3), and
      `sdk/remotehost` keeps the listener path that group 1 built.
      - At S2b the plugin half of the listen method is test code written by hand, as
        the remote adapter stays that of a definition marked `contrib` (ADR-063
        decision 13, its note of 2026-11-27). For the hooks of S5 it is written for
        each definition, or by a later output of the generator, which needs its own
        addition.
      - A plugin that listens through an injected key needs (or wants) the owner's
        key, so its `Inject` holds that key, and the `Inject` rule of ADR-063 decision
        8 and ADR-048 decision 46 admits it (ADR-063 decision 8, its note of this
        date). In process a need joins the owner's epoch, so a restart of the owner
        restarts its listeners.
      - The plugin process never calls `On` for a remote hook, so `sdk/remotehost`
        needs no `kernel.Config.Listeners` map for a sealed hook, the signed test hook
        of ADR-063 decision 51 included.
    - **The effect ids of an activation** (at decision 8). `effect_id` increases
      within an activation: the `effect_id` of each `Register` is greater than that of
      every `Register` before it in the same activation. The kernel side keeps only the
      highest id that the activation has sent and refuses an id at or below it with
      `protocol`: the kernel sends `Bye` with `protocol` and the proxy fails (decision
      18; reading 4 below). Its map of registrations then holds only the ids still
      registered, at most 256 (decision 19).
      - `sdk/remotehost` takes the id and sends its `Register` under one lock, so that
        the registrations of one activation from `Apply` and from tracked work, made
        at the same time, reach the wire in the order of their ids. The change lands
        after a failing case of concurrent registrations.
      - `serve()` of the Python SDK, in group 4, follows the same rule, and so does any
        other SDK.
    - **The readings of the protocol** (decisions 8 to 10, 16 to 19 and 23). The kernel
      side and `sdk/remotehost` read decisions 1 to 34 as below where they are silent or
      leave a choice, and `serve()` of the Python SDK, the check runner and any other
      SDK follow the same readings. Readings 1, 2, 5, 6, 9, 10 and 11 hold as built.
      Reading 7 is not a reading of silent text: it holds as built by the owner's answer
      that qualifies the second row of the table of decision 19, the note of this date
      at that decision. Readings 3, 4 and 8 hold as the owner decided them, and each
      changes code of group 1.
      1. *The status of a `Bye`.* The kernel ends a session with a `Bye` whose status
         is `DEADLINE_EXCEEDED` when the handshake bound passes; the plugin's own
         status when `Activated` or `ConfigUpdated` carries an error;
         `DEADLINE_EXCEEDED` when no `Activated` arrives within the deadline of the
         activation, or no `ConfigUpdated` within 2 s; `UNAVAILABLE` when a `Pong` is
         missing; and `OK` with the message `deactivated` after a `Deactivate`, though
         decision 17 does not ask for a `Bye` there. `Close` of the kernel side ends
         the session with no `Bye`.
      2. *The wait after a `Bye`.* The kernel waits for the plugin to close its side
         of the stream, no longer than the deadline of the step that ended the
         session: the handshake bound, the deadline of the activation, the wait of the
         disposer (decision 17), or 2 s more after an `UpdateConfig` that failed. It
         then closes the connection. After a timeout or a loss the `Bye` may never
         arrive. Note of 2026-12-07, decided under the owner's delegation of
         2026-12-05 (the addition of that date under decision 35 on the lows of the
         exit): after a step whose bound has passed, the `Bye` goes on a goroutine of
         its own and the kernel waits for the plugin to close its side no longer than
         `Timings.Pong` from the moment the step ends the session, at its bound. The
         step returns then, with the session ended, and the connection closes once the
         plugin has closed its side, or `Timings.Pong` after that moment.
      3. *Frames out of order.* `sdk/remotehost` answers a kernel frame out of order
         with `protocol` and keeps the session: a second `Open` gets a `Result`; an
         `Activate` before `Open`, a second `Activate`, or one with another activation
         id gets an `Activated`; an `UpdateConfig` for an activation that it does not
         hold gets a `ConfigUpdated`; and a `Deactivate` for an activation that it does
         not hold gets a `Result`, each with `protocol`. For those last two the row
         `inactive` of decision 10, a message on an activation that is not ACTIVE on the
         wire, could also be read; the owner kept `protocol`, as built. The kernel side
         checks the `re` of each `Activated`, `ConfigUpdated` and `Deactivated`: one
         whose `re` is not the `id` of the `Activate`, `UpdateConfig` or `Deactivate`
         that waits for it, or that arrives when none waits, is a broken rule of the
         protocol, so the kernel sends `Bye` with `protocol` and the proxy fails
         (decision 18). No answer is held for a later request.
      4. *An `effect_id` used twice.* A `Register` whose `effect_id` the activation
         has already used ends the session: the kernel sends `Bye` with `protocol` and
         the proxy fails (decision 18), as for any id at or below the highest (the
         bullet on effect ids above).
      5. *An `Unregister` of an effect that the activation does not hold* gets a
         `Result` with `inactive` (decision 10), and the session stays.
      6. *Callbacks and deadlines.* `sdk/remotehost` refuses a callback whose context
         has no deadline, or whose deadline has passed, locally and sends nothing
         (decision 16). `timeout_ms` is the time left, rounded up to a millisecond.
         The kernel side answers a `Callback` with `timeout_ms` 0 with
         `DEADLINE_EXCEEDED` and does not call the handler, and it caps a value too
         large for a Go duration.
      7. *A frame over 4 MiB* is read as the note of this date at decision 19 has it:
         a transport that refuses it ends with `RESOURCE_EXHAUSTED` and no reason, the
         peer gets no `Bye`, the kernel side reads its own transport's refusal as
         `bound`, and a sender does not send its own frame over the bound. A
         `RESOURCE_EXHAUSTED` with no reason before any frame of the plugin is a dial
         that got no session (decision 61); after a frame, with no reason and without
         gRPC's text of the size limit, it is a lost session.
      8. *Where the handshake bound starts.* It starts at `Over`, which takes the place
         of the dial for a connection that the caller made, and four fifths of what is
         left of the load deadline are reckoned from that moment (decision 16). The
         verdict of the gate is inside the bound, as the table of decision 16 has it:
         the handshake entry of the gate gets the bounded context, and a verdict that
         has not come back when the bound passes is a failed handshake, ended as
         reading 1 has it for the handshake bound.
      9. *Frame writes.* Each frame that the kernel writes is cut at the first of the
         deadline of its step and `Timings.Pong`, 5 s. A plugin that reads nothing for
         5 s is gone: the kernel side cancels the stream and the session is lost, with
         the reconnect budget (decision 18). Note of 2026-12-07, decided under the
         owner's delegation of 2026-12-05 (the same addition): the `Bye` of a step
         whose bound has passed is cut `Timings.Pong` after the step ends the session,
         not at the bound, which has passed when it is written.
      10. *One connection per session.* The kernel side ties the session to the
          connection of its `Hello` by the two addresses of the transport. A known
          ceiling: a new connection on the same pair of addresses passes, and two
          connections on one Unix socket cannot be told apart.
      11. *The Unix socket form* (decision 23). `AIOPS_REMOTE_LISTEN` names a Unix
          socket as an absolute path. Any other value is read as a TCP address, which
          is refused without a credential directory. A `unix:` target is not a form.
    - **The oneof groups of `aiops.remote.v0`.** The oneof of `KernelFrame` and that of
      `PluginFrame` are named `message`, and the oneof of `Register` is named `kind`
      (`sdk/remote/v0/remote.proto`). The names are not on the wire, but they are in
      the descriptors and in the generated code of every SDK built from the proto, so
      they are fixed as built and change only by a dated addition, as a field does.

    Made with this addition: the status of this ADR; notes of this date at decisions 8
    and 19, at the bullets "The proto of a definition" and "The entry of
    `sdk/remotehost`" of the addition of 2026-11-30, and under Q28 and Q29; notes of
    this date at ADR-063 decisions 8 and 30, at ADR-054 decisions 44 and 57, and at
    `07:32`, `07:36` and `07:1198`. No line of `00` changes. Left: the code and the
    edits of the records that the note at ADR-063 decision 30 lists, on the group 1
    line, and the record of these answers in the working record
    `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`, on the branch `s2b/integration`.

    Addition of 2026-12-01, the second owner answers of 2026-12-01 on group 1. Once the
    owner answers of 2026-12-01 on group 1 were built on the group 1 line, four points
    were left where this ADR is silent and the code had to choose: a panic of a hook
    that the caller of the kernel side passes it, and three readings of the protocol.
    Later on 2026-12-01 the owner answered each of them with the option recommended to
    the owner. The set is named "the second owner answers of 2026-12-01 on group 1".
    This addition records those four answers: the panic of a hook, which changes code of
    group 1; readings 1 and 2 below, as built; and reading 3, which changes code of
    group 1. The other answer of the set, that `s2b/integration` merges into `main` once
    a final review round leaves no open finding and CI passes on its head, applies
    ADR-063 decision 30 and is no rule of the protocol. It adds a rule and readings where
    decisions 1 to 34 and the addition of the owner answers of 2026-12-01 on group 1
    above are silent, and it changes no line that they write. A reference elsewhere to
    "the addition of 2026-12-01 under decision 35" names that addition above. Each
    change of code lands on the group 1 line after a case that fails on its base, before
    group 1 merges (ADR-063 decisions 1, 29 and 30).
    - **A panic of a hook of the caller.** `Peer.Register`, `Peer.Unregister` and
      `Peer.Callback`, the hooks through which the proxy judges and serves the messages
      that the kernel side accepts (decisions 9 and 13), run on goroutines of the kernel
      side: the reader of the session runs the first two, and a goroutine of each
      callback runs the third. The kernel side recovers a panic of each of them there,
      logs the value and the stack, and ends the session as a refusal that fails the
      proxy (decision 18), as it already does for a panic of the verdict of the gate
      (decision 7). The panic does not end the kernel process, and the session is not a
      lost one and has no budget. The change lands after a failing case that runs in a
      child process of the test binary, since on its base the panic ends the process
      that runs the case.
    - **Reading 1: the wait after a `Bye` that no step waits on** (at reading 2 of the
      addition above). When the reader of the session finds a broken rule and sends
      `Bye` with `protocol` while no step waits, that is while none of `Handshake`,
      `Activate`, `UpdateConfig` and `Deactivate` waits, the kernel side waits for the
      plugin to close its side of the stream for at most `Timings.Pong`, 5 s, the bound
      of a frame write of reading 9 of that addition, and then closes the connection.
      While a step waits, the wait is cut at that step's deadline, as reading 2 has it.
      Both hold as built.
    - **Reading 2: the highest id after a refused `Register`** (at decision 8 and the
      bullet on the effect ids of the addition above). A `Register` of the activation
      that the caller's `Peer.Register` refuses, or that the bound of 256 registrations
      held refuses (decision 19), still raises the highest id of the activation, since
      the activation has sent that id. A later `Register` with that id is at or below
      the highest, so it ends the session with `protocol`. The first `effect_id` of an
      activation may be 0, since the activation has sent no id before it. Both hold as
      built.
    - **Reading 3, changed: a second or unasked `Identify`** (at decision 8, its row
      `Identify`, and reading 3 of the addition above). The plugin sends one `Identify`
      in a session, the answer to `Open`. An `Identify` that no `Open` waits for, a
      second `Identify` of the session included, is a broken rule of the protocol, as an
      `Activated`, `ConfigUpdated` or `Deactivated` that is not asked for is by reading
      3: the kernel sends `Bye` with `protocol` and the proxy fails (decision 18). Until
      the change, the kernel side takes the first `Identify` and does not act on
      another. The change lands after its failing case.

    Made with this addition: the status of this ADR. No line of `00` changes. Left, on
    the group 1 line on the branch `s2b/integration`: the code of the panic of a hook
    and of reading 3, each after its failing case, and the record of the set, its answer
    on the merge included, in the working record `docs/design/s2b-report.md` and in the
    package documentation of `sdk/remote/kernelside`.

    Addition of 2026-12-02, the owner answers of 2026-12-02 on group 1. The last review
    round of the group 1 line, which carries the owner answers of 2026-12-01 on group 1
    and the second owner answers of that date, left five points where this ADR is
    silent or leaves a choice and the code had to choose: a panic of `Peer.ValidID`, a
    caller's answer to a callback whose `Result` would pass 4 MiB, a callback whose
    context is cancelled, strings of a contribution that are not valid UTF-8, and the
    sends of the reader of the kernel side. On 2026-12-02 the owner answered each of
    them with the option recommended to the owner. The set is named "the owner answers
    of 2026-12-02 on group 1". This addition records those five answers: the panic of
    `Peer.ValidID`, as built; the callback answer over 4 MiB, the cancelled callback and
    the strings of a contribution, each of which changes code of group 1; and the sends
    of the reader, kept as a known ceiling. The set leaves the second owner answers of
    2026-12-01 on group 1 as their addition, the one just above, records them. Its
    other answer, that `s2b/integration` merges into `main` once a final review round
    leaves no open finding and CI passes on its head, applies ADR-063 decision 30 and is
    no rule of the protocol. It adds rules, readings of decision 10 and a known ceiling
    where decisions 1 to 34 and the additions above are silent or leave a choice, and it
    changes no line that they write. Notes of this date at decisions 10 and 19 point
    here. Each change of code lands on the group 1 line after a case that fails on its
    base, before group 1 merges (ADR-063 decisions 1, 29 and 30).
    - **A panic of `Peer.ValidID`.** The validator of the plugin id that the caller
      passes the kernel side (the bullet "The grammar of the plugin id" of the addition
      of 2026-11-30) runs on the goroutine that called `Handshake`, not on a goroutine
      of the kernel side as the hooks of the caller do. Its panic follows the rule of a
      panic of the verdict of the gate, not that of a hook: the kernel side closes the
      connection before the panic leaves `Handshake`, and then raises the same panic
      again to the caller of `Handshake`, so the panic reaches the caller and no
      connection stays behind it. This holds as built. Its case runs in a child process
      of the test binary, as the case of a panic of the verdict does, and is committed
      first.
    - **A caller's answer to a callback over 4 MiB** (decision 19 and its note of this
      date). The `Result` with which the kernel side answers a `Callback` carries the
      payload that the caller's `Peer.Callback` returns (decision 13). Where that
      payload would make the `Result` pass 4 MiB as encoded, the kernel side checks the
      size before it sends, answers that `Callback` with a `Result` whose status is
      `RESOURCE_EXHAUSTED` with the reason `bound` and that carries no payload, and
      keeps the session, as `sdk/remotehost` does for the reply of a contribution over
      the bound, which it does not send. The callback of the plugin then ends with
      `bound`. The change lands after its failing case.
    - **A cancelled callback** (decision 10, its row of a cancelled context, and reading
      6 of the addition of 2026-12-01). A callback whose context is cancelled by the
      time `sdk/remotehost` holds the lock of the stream's sends, where it reads what is
      left of the deadline, is refused locally with `CANCELLED`, and nothing is sent, as
      a callback whose deadline has passed is refused there by reading 6. Until the
      change, a context cancelled while its deadline is still ahead may send the
      `Callback`. `serve()` of the Python SDK, in group 4, follows the same rule. The
      change lands after its failing case.
    - **The strings of a contribution** (decision 10). A field of type `string` of a
      message of a definition's proto, a parameter or a result of a method (the bullet
      "The proto of a definition" of the addition of 2026-11-30), holds valid UTF-8, and
      the protos keep their `string` fields. The encoder of the transport refuses a
      string that is not valid UTF-8 and ends the call with `INTERNAL`, so the code that
      the adapter generator writes checks each such field before it sends and refuses a
      string that is not valid UTF-8 with an error that names the field. The kernel
      half returns that error and makes no call. The plugin half answers a result of the
      contribution that is not valid UTF-8 as the contribution's own error of decision
      10, `UNKNOWN` with a text that names the field, and not as a result outside its
      contract, which is `INTERNAL`. The generated code of `echoers` and `stampers`
      changes with the generator. The changes land after their failing cases.
    - **The sends of the reader of the kernel side, a known ceiling** (reading 9 of the
      addition of 2026-12-01). The reader of the session sends its own answers to the
      plugin under the lock of the stream's sends, and reads nothing while such a send
      waits. A plugin that stops reading stalls it until the cut of reading 9,
      `Timings.Pong`, 5 s, cancels the stream, and the session is lost, with the
      reconnect budget (decision 18). The kernel side keeps this as built. `serve()` of
      the Python SDK, in group 4, keeps its reader off its sends, as `sdk/remotehost`
      does by sending the answers of its reader apart from it, so that the reader goes
      on reading while a send waits.
    - **What stands as recorded.** The second owner answers of 2026-12-01 on group 1
      stand as their addition, the one just above, records them, and this set names the
      form of the first as built. A panic of `Peer.Register`, `Peer.Unregister` or
      `Peer.Callback` is recovered and logged with its value and its stack, and ends the
      session with `INTERNAL` and no `Bye`. Readings 1 and 2 of that addition hold as
      built. Its reading 3 holds with the `re` of `Identify` checked: the kernel side
      takes an `Identify` only as the answer to `Open`, whose `re` is the id of `Open`,
      as it checks the `re` of each other answer (reading 3 of the addition of
      2026-12-01), and any other `Identify` ends the session with `Bye` with `protocol`.

    Made with this addition: the status of this ADR, and notes of this date at decisions
    10 and 19. No line of `00` changes. Left, on the group 1 line on the branch
    `s2b/integration`: the case of the panic of `Peer.ValidID` in a child process; the
    code of the callback answer over 4 MiB in the kernel side, of the cancelled callback
    in `sdk/remotehost`, and of the strings of a contribution in the adapter generator
    and the code that it generates, each after its failing case; and the record of the
    set, its ceiling and its answer on the merge included, in the working record
    `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`. The rules that the set gives `serve()`
    of the Python SDK land with it in group 4.

    Addition of 2026-12-02, the second owner answers of 2026-12-02 on group 1. The
    latest review round of the group 1 line, which carries the owner answers of
    2026-12-02 on group 1, left the owner three points: a text or a name that is not
    valid UTF-8 in a frame of the session, what the reader of `sdk/remotehost` queues,
    and the merge of group 1. Later on 2026-12-02 the owner answered each of them with
    the option recommended to the owner. The set is named "the second owner answers of
    2026-12-02 on group 1". This addition records the two answers that this ADR holds:
    UTF-8 in the frames of the session, which changes code of group 1 for the names that
    a plugin sends, and the bound on what the reader of `sdk/remotehost` queues, which
    changes code of group 1. The third answer, that the merge rule stays as written, so
    that group 1 merges into `main` only after a review round leaves no open finding and
    CI passes on the head of `s2b/integration`, applies ADR-063 decision 30 and is no
    rule of the protocol. The owner answers of 2026-12-01 on group 1, the second owner
    answers of that date and the owner answers of 2026-12-02 on group 1 stand as the
    three additions above record them. This addition qualifies one line that decision 8
    writes, by which a frame of an unknown kind is answered with `unknown`, for the case
    that the bullet on the reader below names; otherwise it adds rules where decisions 1
    to 34 and the additions above are silent, and it changes no line that they write.
    Second notes of this date at decisions 10 and 19 point here. A reference elsewhere
    to "the addition of 2026-12-02 under decision 35" names the addition of the owner
    answers of 2026-12-02 on group 1, the one just above, and a reference to "the note
    of 2026-12-02" at decision 10 or 19 names the first note of that date there. Each
    change of code lands on the group 1 line after a case that fails on its base, before
    group 1 merges (ADR-063 decisions 1, 29 and 30).
    - **UTF-8 in the frames of the session** (decisions 8 and 10). A field of type
      `string` of a message of `aiops.remote.v0` holds valid UTF-8, and the encoder of
      the transport refuses a frame in which one does not: the frame is not sent, and
      the stream of the session ends with `INTERNAL`. Both sides follow two rules, and
      `serve()` of the Python SDK, in group 4, follows them as well.
      - *The text of a status.* A side that writes a status into a frame of the
        session, the status of a `Result`, an `Activated`, a `ConfigUpdated` or a
        `Bye`, makes its reason and its message valid UTF-8 before the send: the bytes
        that are not valid UTF-8 are replaced with U+FFFD, as grpc-go does for the
        status of a call. The code is kept, and so is the reason, each reason of the
        closed list of decision 10 being valid UTF-8, so the frame is answered as
        decision 10 says, and the session stays or ends as it does for the same frame
        with a text that is valid UTF-8. The answer also names `Deactivated`, which
        carries no status (decision 8), so the rule changes nothing in it. Both sides of
        group 1 already replace such bytes before the send.
      - *The names that a plugin sends.* `sdk/remotehost` checks the strings that the
        code of a plugin gives a frame: the definition, the name, the hook and the stage
        of a `Register`, and the definition and the method of a `Callback`. One that is
        not valid UTF-8 is refused locally with an error that names the field, nothing
        is sent, and the session stays. Until the change, the encoder of the transport
        refuses such a frame and the session ends. The change lands after its failing
        case.
    - **What the reader of `sdk/remotehost` queues** (decisions 8, 16 and 19, and
      reading 9 of the addition of 2026-12-01). The reader of the session sends its own
      answers, a `Pong` and the `Result` that answers a frame of an unknown kind, apart
      from itself, so that it reads on while a send waits (the bullet on the sends of
      the reader of the kernel side of the addition just above). Such an answer is
      pending from the moment the reader takes the frame that it answers until its send
      returns. `sdk/remotehost` bounds what its reader queues:
      - At most one `Pong` is pending at a time. A `Ping` that arrives while a `Pong` is
        pending adds nothing, and gets no `Pong` of its own. A kernel that follows
        decision 16 waits for the `Pong` of each `Ping` before it sends the next.
      - The answers to frames of unknown kinds share one pending answer in the same
        way. A frame of an unknown kind that arrives while such an answer is pending
        adds nothing: it changes nothing, as decision 8 has it, and gets no `Result` of
        its own, which qualifies, for that case alone, the line of decision 8 by which
        such a frame is answered with `unknown`.
      - No new number enters decision 19: the bound is one pending answer of each kind,
        and no row of its table. With it, a kernel that floods costs the plugin process
        the one goroutine that reads its session and at most two answers that wait to
        be sent, as the known ceiling of decision 19 on the rate of messages has it.

      Until the change, the reader sends each such answer on a goroutine of its own, so
      a kernel that sends `Ping` or frames of unknown kinds and does not read holds one
      goroutine of the plugin process for each. The change lands after its failing case.

    Made with this addition: the status of this ADR, and second notes of this date at
    decisions 10 and 19. No line of `00` changes. Left, on the group 1 line on the
    branch `s2b/integration`: the code of the names that `sdk/remotehost` refuses and
    of the bound on what its reader queues, each after its failing case; and the record
    of the set, its answer on the merge included, in the working record
    `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`. The rules that the set gives `serve()`
    of the Python SDK land with it in group 4.

    Addition of 2026-12-03, the owner answers of 2026-12-03 on group 1. The group 1
    line, which carries the second owner answers of 2026-12-02 on group 1, left the
    owner two points: a `Deactivate` on a session on which no `Activate` was ever sent,
    and the fields of type `string` that a side sends other than the text of a status
    and the names of a `Register` and a `Callback`, on which the addition just above
    rules. On 2026-12-03 the owner answered each of them with the option recommended to
    the owner. The set is named "the owner answers of 2026-12-03 on group 1". This
    addition records both answers, each of which changes code of group 1. The owner
    answers of 2026-12-01 on group 1, the second owner answers of that date, the owner
    answers of 2026-12-02 on group 1 and the second owner answers of that date stand as
    the four additions above record them. This addition qualifies, for the case that its
    first bullet names, the line of decision 17 by which the proxy disposer sends
    `Deactivate` and waits for `Deactivated`; otherwise it adds rules where decisions 1
    to 34 and the additions above are silent, and it changes no line that they write.
    Notes of this date at decisions 8 and 10 point here. Each change of code lands on
    the group 1 line after a case that fails on its base, before group 1 merges (ADR-063
    decisions 1, 29 and 30).
    - **A `Deactivate` when no `Activate` was sent** (decisions 8, 9 and 17, and
      readings 1 to 3 of the addition of 2026-12-01). An activation is ACTIVE on the
      wire from the kernel's `Activate` (decision 9), so a session on which the kernel
      side has sent no `Activate` holds no activation to deactivate. When the proxy
      disposer ends such a session, the kernel side sends no `Deactivate` and waits for
      no `Deactivated`: it ends the session at once with its `Bye`, `OK` with the
      message `deactivated` (reading 1 of that addition), and then closes the
      connection as after any `Bye` (reading 2 of that addition). The disposer spends
      no part of its bound of decision 16 on an answer that cannot come. Until the
      change, the kernel side sends the `Deactivate`, with the activation id of `Open`,
      which `sdk/remotehost`, holding no activation, answers with a `Result` with
      `protocol` (reading 3 of that addition), and it waits for a `Deactivated` until
      the bound of the disposer passes. The change lands after its failing case.
    - **UTF-8 in the other fields of type `string` that a side sends** (decisions 6, 8
      and 10). The second owner answers of 2026-12-02 on group 1 have a side make the
      text of a status valid UTF-8 before the send, and have `sdk/remotehost` refuse
      the names of a `Register` or a `Callback` that are not valid UTF-8 (the addition
      just above). This answer gives every other field of type `string` that a side
      sends the rule of those names: each side refuses locally, before the send, a
      field of its own that is not valid UTF-8, with an error that names the field, and
      the frame that would carry it is not sent. The answer names these cases:
      - `Serve` of `sdk/remotehost` refuses at start a version, the value that
        `Identify.version` carries (decision 6), that is not valid UTF-8.
      - The kernel side refuses an `Activate` whose generation is not valid UTF-8.
      - The kernel side refuses a `Handshake` whose features, the feature names of the
        kernel that `Open.features` carries (decision 6), are not valid UTF-8.

      The text of a status is not refused: its reason and its message keep being made
      valid UTF-8, with U+FFFD in place of each byte that is not, as the addition just
      above has it and as built. The rule binds each side, so `serve()` of the Python
      SDK, in group 4, follows it for the fields that it sends. Until the change, the
      encoder of the transport refuses a frame that carries such a field, and the
      stream of the session ends with `INTERNAL` (the addition just above). The changes
      land after their failing cases.

    Made with this addition: the status of this ADR, and notes of this date at decisions
    8 and 10. No line of `00` changes. Left, on the group 1 line on the branch
    `s2b/integration`: the code of the `Deactivate` with no `Activate` sent, in the
    kernel side, and of the local refusals of UTF-8, in `Serve` and in the kernel side,
    each after its failing case; and the record of the set in the working record
    `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`. The rule that the set gives `serve()`
    of the Python SDK lands with it in group 4.

    Addition of 2026-12-04, the owner answers of 2026-12-04 on group 1. The last review
    round of the group 1 line, which carries the owner answers of 2026-12-03 on group 1,
    left the owner ten points where this ADR is silent or leaves a choice and the code
    had to choose. On 2026-12-04 the owner answered each of them with the option
    recommended to the owner. The set is named "the owner answers of 2026-12-04
    on group 1", and its answers are numbered 1 to 10 in the order of the bullets below.
    This addition records all ten. Answers 2 and 10 hold as built; answer 3 changes the
    documentation of the kernel side and no code; answers 1 and 4 to 9 change code of
    group 1, and answer 7 also the step of CI of `sdk/remotehost` and the Makefile. The
    owner answers of 2026-12-01 on group 1, the second owner answers of that date, the
    owner answers of 2026-12-02 on group 1, the second owner answers of that date and
    the owner answers of 2026-12-03 on group 1 stand as their additions above record
    them, but for the place where `Peer.ValidID` runs. This addition qualifies two
    lines: the words of the bullet "A panic of `Peer.ValidID`" of the addition of
    2026-12-02 by which the validator runs on the goroutine that called `Handshake`
    (answer 1), and, on a platform that is not `unix`, the line of decision 23 by which
    `sdk/remotehost` listens in two forms (answer 7). Otherwise it adds rules and
    readings where decisions 1 to 34 and the additions above are silent or leave a
    choice, and it changes no line that they write. Notes of this date at decisions 7,
    10, 19 and 23 point here. Each change of code lands on the group 1 line after a case
    that fails on its base, before group 1 merges (ADR-063 decisions 1, 29 and 30).
    - **`runtime.Goexit` in a function of the caller** (answer 1; decision 7, reading 8
      of the addition of 2026-12-01, the bullet on a panic of a hook of the second owner
      answers of 2026-12-01 on group 1, and the bullet "A panic of `Peer.ValidID`" of
      the addition of 2026-12-02). A function that the caller of the kernel side passes
      it and that calls `runtime.Goexit` takes the form of a panic of that function.
      - A verdict of the gate or a `Peer.ValidID` that calls `runtime.Goexit` makes the
        kernel side close the connection and then call `runtime.Goexit` again on the
        goroutine that called `Handshake`, as it raises a panic of either again there.
        It is never an admission, and no `Activate` is sent.
      - A hook, `Peer.Register`, `Peer.Unregister` or `Peer.Callback`, that calls
        `runtime.Goexit` ends the session with `INTERNAL` and no `Bye`, a refusal that
        fails the proxy, as its panic does.
      - `Peer.ValidID` runs inside the handshake bound, as the verdict does: a validator
        that has not returned when the bound passes is a failed handshake, ended as
        reading 1 of the addition of 2026-12-01 has it for the handshake bound. Its
        panic is still raised again on the goroutine that called `Handshake` once the
        connection is closed, as that bullet of the addition of 2026-12-02 has it.

      Until the change, a verdict that calls `runtime.Goexit` ends its goroutine with
      neither an error nor a panic, which the kernel side takes as an admission; a
      `Peer.ValidID` that calls it ends the goroutine that called `Handshake` and leaves
      the connection open; and a hook that calls it ends the goroutine of the kernel
      side that runs it, and the session does not end as a refusal. The changes land
      after their failing cases.
    - **A frame of the plugin that the kernel side cannot decode** (answer 2; decisions
      8, 10 and 18). When the decoder of the kernel side's transport cannot read a frame
      of the plugin, as one with a string that is not valid UTF-8, gRPC refuses it on
      receipt and ends the stream with `INTERNAL` and the text of its decoder. Such a
      frame breaks the form of its message. The kernel side reads that refusal by its
      text, in the way that it reads its transport's refusal of a frame over 4 MiB
      (decision 19, its note of 2026-12-01), and takes it for a broken rule of the
      protocol: the session ends with `INVALID_ARGUMENT` and the reason `protocol`, and
      the proxy fails (decision 18). The transport has ended the stream, so no `Bye` is
      sent. This holds as built. The reading rests on a text of grpc-go that is not an
      API, and it is recorded as such: the cases of the kernel side on a frame that does
      not decode, run on the version that the register pins (ADR-054 decision 28), show
      a change of that text at a bump.
    - **The time of `Peer.Register` and `Peer.Unregister`** (answer 3; decision 16,
      reading 9 of the addition of 2026-12-01, and the bullet on the sends of the reader
      of the kernel side of the addition of 2026-12-02). The reader of the session runs
      these two hooks of the caller and reads nothing while one runs, so the `Pong` of
      the liveness check and the answers that the reader reads or sends wait behind
      them. The documentation of each states that it must return well within
      `Timings.Pong`, 5 s, since a `Pong` that waits behind a hook can pass its 5 s, and
      a missing `Pong` is a lost session (decision 16). The calls of the hooks keep
      their order: the reader runs them in the order of the frames that they judge. This
      changes the documentation of `sdk/remote/kernelside` and no code.
    - **An `Activated` or a `ConfigUpdated` over 4 MiB** (answer 4; decision 19, its
      notes of 2026-12-01 and 2026-12-02). `sdk/remotehost` measures each `Activated`
      and `ConfigUpdated` before the send. One that would pass 4 MiB as encoded, which
      only the text of its status can make it do, is sent with a status whose code is
      `RESOURCE_EXHAUSTED`, whose reason is `bound` and whose text is cut, so that the
      frame is inside the bound, as the kernel side answers a callback whose `Result`
      would pass 4 MiB (the addition of 2026-12-02 above). The kernel side reads such a
      frame as it reads any `Activated` or `ConfigUpdated` that carries an error
      (decisions 9 and 16). Until the change, `sdk/remotehost` measures neither before
      the send. The change lands after its failing case.
    - **A panic of the code of a plugin in `sdk/remotehost`** (answer 5; decision 10,
      its row of a panic). `sdk/remotehost` recovers a panic of the plugin's `Apply` and
      `Decode` and of an adapter's `Provide`, logs the value and the stack, and answers
      with `INTERNAL` and no reason, the row of decision 10 for a panic, in the
      `Activated` or the `ConfigUpdated` of the step in which it ran. Until the change,
      the kernel of the plugin process contains such a panic as an error, which crosses
      as the plugin's own error, `UNKNOWN` with its text. The change lands after its
      failing case. A known ceiling, recorded as such: a panic of the plugin's hand-off
      (decision 31), which the kernel of the plugin process calls and contains as an
      error, stays `UNKNOWN`, since that code is inside the kernel, which does not
      change (ADR-063 decision 3).
    - **An `Activate` whose id another live session holds** (answer 6; decisions 5, 9
      and 12, and reading 3 of the addition of 2026-12-01). `sdk/remotehost` refuses
      with `protocol` an `Activate` whose activation id is that of an activation that
      another live session of the process holds: it answers with an `Activated` whose
      status is `INVALID_ARGUMENT` with the reason `protocol`, as reading 3 of that
      addition answers an `Activate` out of order, and mounts no fiber for it. The live
      session and its activation stay as they are. Until the change, the activation of
      the later `Activate` takes the place of the live one in the table by which
      `sdk/remotehost` routes the calls of the kernel (decision 9). The change lands
      after its failing case.
    - **The platforms of `sdk/remotehost`** (answer 7; decision 23). `sdk/remotehost`
      builds on every platform on which the Go modules of the SDK build. `Serve` makes
      one check of an owner at start: that the directory of the Unix socket is owned by
      the user of the process (decision 23). That check, which the answer names the
      owner check of the credential directory, is built only on the platforms that the
      Go build constraint `unix` names. On any other platform `Serve` refuses the Unix
      socket form at start, naming what is wrong, as decision 23 refuses every
      combination that is not a form, and it listens in the TLS form alone. A
      cross-build of the module, for `GOOS=windows` and `GOOS=darwin` at least, joins
      the step of CI of its directory and the Makefile. Until the change, the module
      reads the owner through `syscall.Stat_t`, which `GOOS=windows` does not have, so
      it does not build there. The change lands after its failing case.
    - **What `remote.StatusOf` gives an error that wraps a `*remote.Error`** (answer 8;
      decision 10). `remote.StatusOf` gives the status with which an error crosses the
      boundary: the kernel side reads with it the error of a hook of its caller, and
      `sdk/remotehost` the error of a call that it serves. An error that wraps a
      `*remote.Error`, a status that a side read, crosses with the code and the reason
      of that `*remote.Error` and with the message `err.Error()`, the text of the whole
      error, as decision 10 has the text of an error cross. A `*remote.Error` that is
      the error itself keeps its own message. Until the change, an error that wraps one
      crosses with the message of the `*remote.Error`, and the text that the wrapping
      adds is lost. The change lands after its failing case.
    - **The numbers of the fields of a definition, compared by number** (answer 9; the
      bullet on Q29 (a) of the addition of 2026-12-01). The adapter generator compares
      the fields of each message of a definition's proto with the Go signature by their
      numbers and not by the order in which the proto declares them: it sorts the fields
      by number, and then requires the names that the Go signature gives, in its order,
      and the numbers 1 to n. The rule of that bullet stands, and the order of
      declaration plays no part in it. Until the change, the generator compares in the
      order of declaration, so it refuses a proto that declares a field before one with
      a lower number, though the numbers are those of the rule. The change lands after
      its failing case.
    - **A second `Hello` on one connection** (answer 10; decisions 2, 5, 10 and 19).
      `sdk/remotehost` refuses a second `Hello` on one connection with `protocol` before
      it reads it, so a second `Hello` over a bound of decision 19 gets `protocol` and
      not `bound`, and a `Hello` after one that was refused is a second `Hello`. The
      order that it breaks, one `Hello` exchange on one connection (decision 2), needs
      nothing of its content. This refusal, which the last repair of the group 1 line
      built, is the reading, and it holds as built.

    Made with this addition: the status of this ADR, and notes of this date at decisions
    7, 10, 19 and 23. No line of `00` changes. Left, on the group 1 line on the branch
    `s2b/integration`: the code of answers 1 and 4 to 9, in the kernel side,
    `sdk/remotehost`, the root package of `sdk/remote` and the adapter generator, each
    after its failing case; the documentation of `Peer.Register` and `Peer.Unregister`
    (answer 3); the cross-build of `sdk/remotehost` in CI and in the Makefile (answer
    7); and the record of the set, the known ceiling of answer 5 among it, in the
    working record `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`.

    Addition of 2026-12-04, the second owner answers of 2026-12-04. The review of the
    group 1 line on `s2b/integration`, which carries the owner answers of 2026-12-04 on
    group 1, left the owner five points: the merge gate of a group, `runtime.Goexit` in
    the code of a plugin that `sdk/remotehost` runs, a panic of the plugin's hand-off,
    gRPC's other refusals on receipt of the form of a frame of the plugin, and the
    platforms on which `sdk/remotehost` builds. Later on 2026-12-04 the owner answered
    each of them with the option recommended to the owner. The set is named "the second
    owner answers of 2026-12-04", and its answers are G and 1 to 4, in the order of the
    points above. This addition records answers 1 to 4. Answer G applies ADR-063
    decision 30 and is no rule of the protocol, and a note of this date at that decision
    records it: a group merges into `main` once a confirmation round finds no finding of
    high or medium severity and CI passes on the head of `s2b/integration`, and a
    finding of low severity that remains is recorded in the working record
    `docs/design/s2b-report.md` and fixed on `s2b/integration` before the exit of S2b,
    so that the round on the whole step, which keeps its rule, still meets it. The
    answers on the merge of the second owner answers of 2026-12-01 on group 1 and of the
    second owner answers of 2026-12-02 on group 1 are read under that note. Answers 1 to
    3 change code of group 1, and answer 4 changes comments and no code. The sets of
    answers that the seven additions above record stand as those additions record them,
    but for two points: this addition withdraws the known ceiling of answer 5 of the
    owner answers of 2026-12-04 on group 1, by which a panic of the plugin's hand-off
    stays `UNKNOWN` (answer 2), and it qualifies the words of answer 7 of that set, and
    of the note of that date at decision 23, by which `sdk/remotehost` builds on every
    platform on which the Go modules of the SDK build (answer 4). Otherwise it adds
    rules and readings where decisions 1 to 34 and the additions above are silent, and
    it changes no line that they write. Second notes of this date at decisions 10 and 23
    point here. A reference elsewhere to "the addition of 2026-12-04 under decision 35"
    names the addition of the owner answers of 2026-12-04 on group 1, the one just
    above, and a reference to "the note of 2026-12-04" at decision 10 or 23 names the
    first note of that date there. Each change of code lands on the group 1 line after a
    case that fails on its base, before group 1 merges (ADR-063 decisions 1, 29 and 30).
    - **`runtime.Goexit` in the code of a plugin in `sdk/remotehost`** (answer 1;
      decisions 9 and 10, and answers 1 and 5 of the owner answers of 2026-12-04 on
      group 1). `sdk/remotehost` runs code of the plugin on the side of the host: the
      plugin's `Apply` and `Decode`, the `Provide` of each adapter, and the handler of a
      contribution, which a call of a definition's service reaches through the generated
      adapter. Such code that calls `runtime.Goexit` is read as a panic of that code, as
      answer 1 of that set reads a function of the caller of the kernel side that calls
      it. `sdk/remotehost` logs it, naming the code, and answers with `INTERNAL` and no
      reason, the row of decision 10 for a panic: in the `Activated` or the
      `ConfigUpdated` of the step in which the code ran, or as the status of the call.
      The goroutine of the session's changes, which applies `Open`, `Activate`,
      `UpdateConfig` and `Deactivate` in their order, survives it, so the activation
      ends with its session and is disposed of, as decision 9 has it. Until the change,
      `sdk/remotehost` recovers a panic of that code and not a `runtime.Goexit`, which
      is no panic and which ends the goroutine that runs the code with nothing logged.
      The change lands after its failing case. Note of 2026-12-05: answer 1 of the owner
      answers of 2026-12-05 reads the methods of the error that the plugin's `Apply` or
      `Decode` or an adapter's `Provide` returns as part of that code, in the addition
      of that date below.
    - **A panic of the plugin's hand-off** (answer 2; decisions 10 and 31, and answer 5
      of the owner answers of 2026-12-04 on group 1). The kernel of the plugin process
      calls the plugin's hand-off when `Fiber.Commit` commits the config of an
      `UpdateConfig` (decision 31), recovers its panic, and returns it from
      `Fiber.Commit` as a `*kernel.PanicError`, a type that the kernel exports.
      `sdk/remotehost` reads that error in what `Fiber.Commit` returns, logs the value
      of the panic, and answers with `INTERNAL` and no reason in the `ConfigUpdated` of
      the step, as it answers a panic of `Apply` or `Decode`. The kernel keeps the value
      of the panic and not its stack, so the log holds the value. The known ceiling that
      answer 5 of that set records, by which a panic of the hand-off crosses as the
      plugin's own error, `UNKNOWN` with its text, is withdrawn. No code of the kernel
      changes (ADR-063 decision 3). Until the change, such a panic crosses as `UNKNOWN`
      with the text of the `*kernel.PanicError`. The change lands after its failing
      case.
    - **gRPC's other refusals of the form of a frame of the plugin** (answer 3;
      decisions 8, 10 and 18, and answer 2 of the owner answers of 2026-12-04 on group
      1). Besides a frame that its decoder cannot read, the receiver of the kernel
      side's transport refuses on receipt a frame of the plugin whose form it does not
      take, before it decodes the message: one whose compressed flag is set while its
      encoding is the identity or empty, one in an encoding whose decompressor is not
      installed, one whose payload format it does not know, and one whose decompression
      fails. gRPC ends the stream with `INTERNAL` and a text of its own for each. The
      kernel side reads each such refusal as a frame that does not decode, where answer
      2 of that set reads one: by its text, and as a broken rule of the protocol, so the
      session ends with `INVALID_ARGUMENT` and the reason `protocol`, no `Bye` is sent,
      since the transport has ended the stream, and the proxy fails (decision 18). These
      are further texts of grpc-go that are not an API, and they are recorded as such:
      the cases of the kernel side on these frames, run on the version that the register
      pins (ADR-054 decision 28), show a change of a text at a bump. Until the change,
      the kernel side reads such a refusal as the end of a stream with no reason that it
      knows, a lost session (decision 18). The change lands after its failing case.
    - **The platforms of `sdk/remotehost`** (answer 4; decision 23, and answer 7 of the
      owner answers of 2026-12-04 on group 1). `sdk/remotehost` links grpc-go, so it
      builds on every platform on which grpc-go builds, and that is the reach of answer
      7 of that set, in place of its words "every platform on which the Go modules of
      the SDK build". grpc-go v1.82.1, the version that the register pins, does not
      build for `GOOS=plan9`: its `clientconn.go` names `syscall.Errno`,
      `syscall.ECONNRESET` and `syscall.ECONNABORTED`, which the package `syscall` of
      that platform does not declare. So `sdk/remotehost` does not build on plan9, and
      that is recorded as a limit of grpc-go v1.82.1. The rest of answer 7 stands: the
      two listen forms on the platforms that the Go build constraint `unix` names, the
      TLS form alone on any other, the owner check built only on `unix`, and the
      cross-build of the module in its step of CI and in the Makefile. The comments of
      the Makefile, of `ci.yml`, of the package documentation in `doc.go` and of the
      tests of the module, which say every platform of the SDK modules, say so, and so
      does this ADR at decision 23. This changes comments and no code.
      Note of 2026-12-29: the register pins grpc-go v1.83.2, and from v1.83.0 grpc-go
      builds for `GOOS=plan9`, so that limit is gone. The rule of answer 4 stands. The
      step of CI and the Makefile still build the module for windows and darwin only.

    Made with this addition: the status of this ADR, second notes of this date at
    decisions 10 and 23, and the note of this date at ADR-063 decision 30, of answer G.
    No line of `00` changes. Left, on the group 1 line on the branch `s2b/integration`:
    the code of answers 1 and 2, in `sdk/remotehost`, and of answer 3, in the kernel
    side, each after its failing case; the comments of answer 4 in the Makefile,
    `ci.yml`, `doc.go` and the tests of `sdk/remotehost`; and the record of the set,
    answer G and the withdrawn ceiling of answer 2 among it, in the working record
    `docs/design/s2b-report.md` and in the package documentation of
    `sdk/remote/kernelside` and `sdk/remotehost`.

    Addition of 2026-12-05, the owner answers of 2026-12-05. The branch
    `s2b/integration`, with group 1 of ADR-063 decision 30, merged into `main` on
    2026-12-05 under the merge gate of answer G of the second owner answers of
    2026-12-04 (ADR-063 decision 30, its note of 2026-12-04): the confirmation round on
    the head of the group 1 line found no finding of high or medium severity, and CI
    passed on that head. The findings of low severity that the round left are listed in
    the working record `docs/design/s2b-report.md`, section 4, item (q), and are owed
    on `s2b/integration` before the exit of S2b, as that note has it. Two of them need
    a rule that this ADR does not give, and items (r) and (s) of that section put them
    to the owner: a `runtime.Goexit` in a method of the error that a step's code of the
    plugin returns, and where the snake case of a field's Go name splits. On 2026-12-05
    the owner answered each with option (a), the option recommended to the owner. The
    set is named "the owner answers of 2026-12-05", and its answers are numbered 1 and
    2, in the order of those two items. This addition records both. Both change code of
    group 1: answer 1 in `sdk/remotehost`, and answer 2 in the adapter generator. The
    sets of answers that the eight additions above record stand as those additions
    record them. This addition adds rules where decisions 1 to 34 and those additions
    are silent or leave a choice, and it changes no line that they write. Notes of this
    date at the bullet "The proto of a definition" of the addition of 2026-11-30 and at
    the bullet of answer 1 of the second owner answers of 2026-12-04 point here. Each
    change of code lands on `s2b/integration` after a case that fails on its base,
    before the exit of S2b (ADR-063 decisions 1, 29 and 30).
    - **A `runtime.Goexit` in a method of the error that the code of a plugin returns**
      (answer 1; decisions 9 and 10, and answer 1 of the second owner answers of
      2026-12-04). Answer 1 of that set reads a `runtime.Goexit` in the plugin's `Apply`
      and `Decode` and in an adapter's `Provide` as a panic of that code. The methods of
      the error that such code returns are read as part of that code.
      - `sdk/remotehost` runs that code on a goroutine of its own, its guard, which
        recovers a panic of the code and reads its `runtime.Goexit`. The guard reads,
        on that goroutine and before it returns, everything that is later read of the
        error that the code returns: its text, by its `Error`, and what the host reads
        of it to give the status of the step, by its `Is`, `As` and `Unwrap`, that is
        whether it holds a panic that a guard recovered and whether it is
        `context.Canceled` or `context.DeadlineExceeded`. The guard then hands on, in
        place of that error, an error that carries those results and calls no method of
        the plugin's error. So no code of the plugin runs outside the guard: neither the
        goroutine of the session's changes, which reads the status of the step, nor the
        load goroutine of the kernel of the plugin process, which reads the text of the
        error of an `Apply` and of a `Provide`, calls a method of the plugin's error.
        No code of the kernel changes (ADR-063 decision 3).
      - A method of that error that panics or calls `runtime.Goexit` is read as a panic
        of the code that returned the error: `sdk/remotehost` logs it, naming the code,
        and answers with `INTERNAL` and no reason, the row of decision 10 for a panic,
        in the `Activated` or the `ConfigUpdated` of the step.
      - The goroutine of the session's changes disposes of the activation from a
        deferred call, so the activation is disposed of whatever ends that goroutine,
        and it ends with its session, as decision 9 has it.

      The handler of a contribution is not in this answer: the generated handler reads
      the error of the contribution with `remote.ContributionStatus` inside the guard of
      the call already. Until the change, the goroutine of the session's changes reads
      the status of the error outside the guard and recovers a panic of its methods but
      not a `runtime.Goexit`, which ends that goroutine, so neither the step nor a later
      `Deactivate` gets an answer and the activation stays held after its session ends;
      and the load goroutine of the kernel reads the text of the error of an `Apply` or
      a `Provide` outside the guard, so a `runtime.Goexit` in its `Error` ends that
      goroutine, the `Activate` ends after 20 s with `DEADLINE_EXCEEDED`, the fiber
      stays LOADING and nothing is logged. The change lands after its failing case.
    - **Where the snake case of a field's Go name splits** (answer 2; the bullet "The
      proto of a definition" of the addition of 2026-11-30, its answer 1, and the bullet
      on Q29 (a) of the addition of 2026-12-01). That bullet names each field of the
      request and the reply of a method as its Go name in snake case, and does not say
      where that case splits at a digit or in a run of upper-case letters; the choice
      fixes the names on the wire of every later definition. The adapter generator
      gives the snake case of a Go name so: each upper-case letter becomes its
      lower-case letter, and `_` goes before an upper-case letter that is not the first
      character of the name and that follows a lower-case letter or a digit, or that
      follows an upper-case letter and is followed by a lower-case one, the last letter
      of a run of upper-case letters that a lower-case letter follows. Letters and
      digits here are those of ASCII, and every other character is kept as it is. So
      `base64Data` gives `base64_data`, `s3Bucket` `s3_bucket`, `userIDList`
      `user_id_list` and `HTTPServer` `http_server`, while `runID` stays `run_id`. The
      camel case that protoc-gen-go gives each such name splits where the Go name
      splits: the generator library of protoc-gen-go, at the pin of the root module,
      gives the fields `base64_data`, `s3_bucket`, `user_id_list`, `http_server` and
      `run_id` the Go names `Base64Data`, `S3Bucket`, `UserIdList`, `HttpServer` and
      `RunId`. The generator refuses a definition's proto whose field for a Go name is
      named otherwise, as those bullets have it. The fields `msg`, `body` and `result`
      of `echoers` and `stampers` take no `_` under either rule, so their protos and
      their generated code do not change. Until the change, the generator puts `_` only
      before an upper-case letter that follows a lower-case one, so it gives
      `base64data`, `s3bucket`, `user_idlist` and `httpserver`, whose camel case by
      protoc-gen-go, `UserIdlist` and `Httpserver` for the last two, does not start in
      upper case a word that the Go name starts, and it refuses a proto whose field for
      `base64Data` is `base64_data`. The change lands after its failing case.

    Made with this addition: the status of this ADR, and notes of this date at the
    bullet "The proto of a definition" of the addition of 2026-11-30 and at the bullet
    of answer 1 of the second owner answers of 2026-12-04. No line of `00` changes.
    Left, on `s2b/integration`, before the exit of S2b: the code of answer 1 in
    `sdk/remotehost`, with its package documentation, and of answer 2 in the adapter
    generator, with the cases of `TestCamelIsTheNameOfProtocGenGo` and of the adapter
    in `tools/adaptergen`, each after its failing case; and the record of the set in the
    working record `docs/design/s2b-report.md`, at its items (r) and (s) and by a dated
    note at its entry of section 3 on `runtime.Goexit` in the code of a plugin.

    Addition of 2026-12-05, the owner answers of 2026-12-05 on group 2. Group 2 of
    ADR-063 decision 30 is `FromManifest`, the proxy with its authenticated dial, the
    resolution of remote rows and gate checks 3 and 9, with what the notes of 2026-11-30
    and 2026-12-01 at that decision move into it: the test callback definition and its
    wire Go, the checks of the proxy on callbacks, and the reload and proxy half of case
    1 of the S2b part of ADR-034. Its work was planned on `main` after group 1 merged
    (the addition above). The plan put 16 points to the owner, G2-Q1 to G2-Q16, and a
    review of the plan put five more, G2-QA to G2-QE. On 2026-12-05 the owner answered
    all 21, each with option (a), the option recommended to the owner. The set is named
    "the owner answers of 2026-12-05 on group 2", and its answers keep those ids. This
    addition records the answers that this ADR holds: G2-Q1 and G2-QD, the addition to
    decision 18 that the list "Left" of the section "Reading of the records of the owner
    answers of 2026-11-29, and acceptance" asks for; G2-Q4 and G2-QA, the second seam of
    ADR-044 decision 32 and the files of the dial, which the addition of 2026-11-30
    leaves to this ADR; G2-Q5, G2-Q6, G2-Q7, G2-Q8, G2-Q12, G2-Q14, G2-Q15 and G2-QB;
    and the names of G2-Q11 that this ADR uses. G2-Q2 is recorded by a note of this date
    at decision 49. The other answers are recorded where each is named: G2-Q2 and G2-Q3
    by a note at decision 67 of the S2b part of ADR-047; G2-Q4, G2-Q12, G2-QA and G2-QC
    by notes at decisions 32 and 39 of the S2b part of ADR-044; G2-Q6 and the name of
    the gate key by a note at ADR-063 decision 57; G2-Q8, G2-Q9 and G2-QE by a note at
    ADR-063 decision 30; G2-Q10 by a note at ADR-063 decision 36; G2-Q11 by notes at
    ADR-063 decision 51 and at decision 56 of the S2b part of ADR-054; G2-Q13 by a note
    at ADR-063 decision 31; G2-Q16 by a note at decision 57 of that part of ADR-054; and
    G2-Q5 also in `03:72`. This addition adds rules where decisions 1 to 34 and the
    additions above are silent or leave a choice. It changes the words of two bullets,
    the last bullet of decision 16 and the bullet "The kernel side and its seam" of the
    addition of 2026-11-30, where the three waits of the offers leave `Timings` (G2-QB),
    and notes of this date at those bullets say so. Each answer governs code of group 2,
    and this record is made before that code merges (ADR-063 decisions 2 and 33).
    - **The second seam, and the files of the dial** (G2-Q4 and G2-QA; ADR-044 decisions
      32 and 39; ADR-063 decision 9; the bullet "The kernel side and its seam" of the
      addition of 2026-11-30). The function of the seam in the proxy package is `Over`
      of `plugins/remote`: `func Over(manifest []byte, dial func(ctx context.Context,
      endpoint string, files kernelside.Files) (*kernelside.Conn, error))
      (kernel.Plugin, error)`, with the one more parameter that G2-QA gives it below.
      The proxy learns the endpoint, from `sidecars`, and the home, from `cmdline`, only
      in `Apply`, so the dial function that `Over` takes receives the endpoint and the
      paths of the files.
      - `Proxy(manifest)` is `Over` on `manifest` and a dial `d`, with the set of G2-QA
        below, where `d` calls `kernelside.Dial` with the `Timings` of its table, the
        zero value in a release. The check runner passes
        `Over` a dial that ignores the endpoint and the files and serves its Unix
        connection through `kernelside.Over`. So one call path serves a server and
        `plugin check`, as ADR-063 decision 9 has it.
      - The TLS dial is `kernelside.Dial(ctx, endpoint string, files kernelside.Files, t
        Timings) (*Conn, error)`, the four parameters of the addition of 2026-11-30.
        `Files` is `Files{Plugin, Key, Cert, Pin}`: the plugin id and three paths, the
        kernel's key, the kernel's certificate and the pin of that plugin (decision 23).
        `Dial` takes the id to check the URI name of the certificate that the peer
        presents (decisions 20 and 21).
      - The logic of the proxy is in the internal package
        `plugins/remote/internal/proxy` and is reached only through `Over`.
        `plugins/remote/plugin.go` declares `Proxy`, `Over` and the function of G2-Q12.
        The fence of ADR-044 decision 32 holds `Over` to its own package and
        `internal/remotesuite` from the commit that adds it.
      - `plugin.FromManifest` refuses a `uses` entry or a hook that the
        `ContributionSet` it takes does not hold, and a key is the value that its
        definition package declares, so no key can be made from a name
        (`sdk/plugin/frommanifest.go`; `sdk/kernel/key.go`). By G2-QA `Over` therefore
        also takes from its caller the keys of the definitions marked `callback` and the
        hooks marked remote that its values may serve. `Proxy` passes the set of its
        adapter table, which holds registries alone. The function of G2-Q12, which
        `test/dist` calls, passes the key and the two hooks of the test definition
        (ADR-063 decision 51). The generated test file of the check binary passes those
        of each definition that the build serves marked `callback`, through
        `internal/remotesuite`, and references no function of the seam.
    - **What the proxy reads for a dial** (G2-Q5 and G2-QC; decisions 23, 26 and 28;
      ADR-044 decision 32). The proxy injects the key `cmdline` of `launch` and reads
      the home from it, as `sidecars-static` (ADR-047 decision 65) and `reload-socket`
      do. At each dial and at each liveness check it reads `remote/kernel/` and
      `remote/pins/<id>/` under that home, and it reads no variable of the environment
      for it. A kernel container has the home bound at its own path, so the paths hold
      there too. `cmdline` is open to every consumer, so no binding list changes, and
      `03:72` names it among the injects of the row by this record. By G2-QC the words
      of the seam rule of ADR-044 decision 32, that neither package reads "an injected
      key to choose a connection", are read so: to choose a connection is to choose its
      form, TLS or Unix, authenticated or not. The endpoint that `sidecars` gives and
      the paths under the home reach only the TLS dial, or the dial that the caller of
      `Over` passes, and they choose no form. A note of this date at that decision says
      so.
    - **`Endpoint` answers `ErrNotReady`** (G2-Q1 and G2-QD; an addition to decision 18;
      decisions 62 and 64 of the S2b part of ADR-047). The proxy treats `ErrNotReady` as
      an instance that is not answering. It sends no `Report` for it, since the provider
      has withdrawn the line already and asked the kernel for the check again (ADR-047
      decision 62), and it is never a denial.
      - At load the proxy makes no dial, returns no error and waits. Inside the
        handshake wait of decision 16 it looks the endpoint up again on each
        notification, or after one `Timings.FirstWait`, and dials when a line is there
        (G2-QD), so a line that came back between the lookup and the check is dialled
        within that wait and the row does not run out the load deadline. Otherwise the
        check of the provider refuses the proxy, the kernel unloads it, and the row is
        PENDING.
      - On a reconnect a lookup that answers `ErrNotReady` counts as a dial that got no
        answer inside the budget of decision 18, and the proxy still sends no `Report`
        for it.
      - So "its consumer is PENDING and never FAILED" of `03:113` holds for the proxy.
        Decision 67 of the S2b part of ADR-047, by its note of this date, says what any
        consumer does with `ErrNotReady` in `Apply`.
    - **The three waits of the offers leave `Timings`** (G2-QB; decisions 16 and 18).
      The waits after which a provider of `sidecars` offers an endpoint again, 5 s
      doubling to 60 s and back to 5 s after 60 s, are values of that provider and not
      construction data of the kernel side. `sidecars-static`, which imports no package
      of the module `sdk/remote` (ADR-054 decision 57), holds the three values itself
      and runs them on the `clock` that it injects, and cases shorten them through the
      fake of `clock`. `Timings` then holds the values of the proxy alone, those of
      decision 16 and the reconnect values of decision 18: the fields `FirstOffer`,
      `LastOffer` and `OfferReset` leave it. The last bullet of decision 16 and the
      bullet "The kernel side and its seam" of the addition of 2026-11-30 are read so,
      by notes of this date.
    - **The check of the id reaches the proxy through the gate key** (G2-Q6; decision
      19; the bullet "The grammar of the plugin id" of the addition of 2026-11-30;
      ADR-063 decision 57). A plugin may not import `boot`, so the proxy builds no
      validator of `Identify.plugin` on the manifest reader. The check of the id on the
      grammar of the manifest reader is read as part of the handshake entry of the gate:
      the value of the key of ADR-063 decision 57 offers the verdict and that check, and
      the proxy passes the check to the kernel side as its validator. In the check
      binary that key is provided by `boot`'s code too (ADR-063 decision 57, its note of
      2026-11-27), so the proxy takes the check from the key there as well. No key and
      no copy of the grammar is added, and the bound of decision 19 stays whole. A note
      of this date at ADR-063 decision 57 says so.
    - **A callback and a listener on a definition whose kernel side no release module
      holds** (G2-Q7; decisions 13 and 14; ADR-063 decision 51; ADR-044 decisions 32 and
      39). The root package of the module `sdk/remote` gains a contract of two parts,
      each with types of the standard library alone.
      - The value that a provider gives for a key marked `callback` may implement a wire
        method, for example `ServeCallback(ctx, method string, payload, handle []byte)
        ([]byte, error)`, which takes the `method`, the `payload` and the `handle` of a
        `Callback` and returns the payload of its `Result`.
      - The key that owns a hook marked remote offers a wire form of its listen method,
        by which the proxy puts its listener on the owner's chain for a listener
        `Register` (decision 14).
      - The proxy asserts these on what it injects, after the checks of decision 13, and
        answers `unknown` where the value that it injects has no wire form for the
        call.
      - At S2b only test code implements them: the provider of the key of the test
        definition in `test/dist`. The adapter generator writes them from S3, with the
        first callback definition that ships, by an addition to this ADR (decision 13).
        The proxy serves the test definition through the same code in a server of the
        test distribution and in the check binary, and neither the module table nor
        ADR-044 decision 39 changes.
      - The root package of `sdk/remote` measures 365 lines of its provisional cap of
        400 at `7bf48e9`, and growth past the cap needs the owner's word (ADR-063
        decision 36).
    - **One function makes a pair** (G2-Q8; decisions 20 and 27). The function is in
      `plugins/operations/internal/operations`, inside the operations plugin as decision
      20 has it, with a thin exported wrapper in `plugins/operations/plugin.go`. That
      file stays inside the fixed cap of 200 lines of `plugins/operations` outside its
      internal package, 158 at `7bf48e9`, so no cap line is added. Group 2 builds the
      function. Test harnesses and the tests of `cmd/aiopsctl` call the wrapper, and
      `plugin install` and `plugin start` call it in group 3. So "one function makes a
      pair, whoever calls it" holds from the first case that needs a pair, and the reads
      of `remote/` by the proxy are proven against the files that the function writes.
      The tests of the kernel side in the module `sdk/remote` still make their own
      certificates, since that module cannot import the root module; that is a reading
      of decision 27, recorded here.
    - **The kernel half of each generated adapter** (G2-Q14). `plugins/remote` holds a
      table written by hand, with one entry per generated adapter of
      `sdk/remote/def/<name>/v<N>`: the registry key and the constructor of the kernel
      half, `NewEchoer` and `NewStamper` at S2b. The proxy hands each accepted
      `Register` to the dispatcher of its served version through that table. A test
      fails when a directory `sdk/remote/def/*/v*` has no entry. `remote.Adapter` keeps
      its plugin half alone, and no contract changes: a new `contrib` definition is a
      core change already (ADR-063 decision 13).
    - **The kept manifest becomes a `plugin.Manifest`** (G2-Q15; ADR-060 decision 4).
      `plugins/remote` imports `go.yaml.in/yaml/v3` v3.0.6, as `plugins/operations`
      does, and decodes the kept `plugin.yaml` into the `plugin.Manifest` that
      `FromManifest` takes. Boot's strict reader has admitted the artifact before the
      factory runs, and `FromManifest` still refuses anything outside the contribution
      set. `sdk/plugin` gains no YAML code, and the register entry `go-yaml` gains the
      importer `plugins/remote` in the commit that first imports it.
    - **The timings of the proxy of the test distribution** (G2-Q12; decision 16;
      ADR-044 decision 39). `plugins/remote/plugin.go` exports one more function, which
      takes a `Timings` and, by G2-QA, the callback keys and the remote hooks, and
      returns a factory of the form that `Registry.Remote` takes. `Proxy` is that
      function with the zero `Timings`. `test/dist/dist.go`, which is written by hand
      and composes its table already, sets `Registry.Remote` to the factory that it
      returns with shorter values. The function takes no connection, so it is no
      function of the seam. The generators still take `Proxy` alone as the factory of a
      table, and the check binary reaches the proxy through `Over`. No file, no row
      config and no key sets the timings, as decision 16 has it.
    - **Names** (G2-Q11; decision 49; ADR-063 decisions 51 and 57). The consumer-bound
      key of decision 49 is `sidecarsRecheck`, and the key of ADR-063 decision 57 is
      `remoteHandshake`, both of `launch`, each added with the minor of `launch` that
      adds it. The internal package of the proxy is `plugins/remote/internal/proxy`. The
      test definition, its hooks, the wire directory and the mains of the test plugins
      are named at ADR-063 decision 51 and at decision 56 of the S2b part of ADR-054.

    Made with this addition: the status of this ADR; notes of this date at decisions 16,
    18 and 49, at the bullets "The kernel side and its seam" and "The grammar of the
    plugin id" of the addition of 2026-11-30, and after the list "Left" of the section
    "Reading of the records of the owner answers of 2026-11-29, and acceptance". The
    notes of the same set in ADR-044, ADR-047, ADR-054 and ADR-063, and the inject in
    `03:72`, are made with it. No line of `00` changes. Left, each with the commit of
    group 2 that it names: the code of each answer, after its failing case (ADR-063
    decision 29); the lines that name and count the keys of `launch`, with the commit
    that adds the two keys; the importer lines of the register, the rows of U2 and the
    entry of the fence, each with the code that needs it; and the record of the set in
    the working record `docs/design/s2b-report.md`, on `s2b/integration`.

    Addition of 2026-12-06, decided under the owner's delegation of 2026-12-05. On
    2026-12-05 the owner delegated every decision until the first community release:
    where no text decides, the option that keeps every written requirement whole is
    taken, built and recorded in the ADR that it touches, with its alternatives. The
    review rounds of group 2 of ADR-063 decision 30 put three points to the owner that
    no text decides, and each is decided so here. Each governs code of group 2, built
    after its failing case (ADR-063 decision 29), and this record is made with that
    code, before it merges (ADR-063 decisions 2 and 33).
    - **The release in the kernel's `Hello`** (decision 2; the bullet "The generated
      files and the diagnostics" of the addition of 2026-11-30). The kernel's `Hello`
      carries the release of the kernel, which a plugin sends empty, and no text said
      where the proxy reads it. Decided: from the build. `Proxy`, `Factory` and `Over`
      of `plugins/remote` pass as the release the version of the module
      `github.com/mutex-solutions/aiops-platform` that the build information of the
      binary records, the main module or a dependency: the version of a release, a
      pseudo-version for a build in its own tree that stamps the VCS, `(devel)` where no
      VCS information is stamped, as in a test binary, and empty where the build
      information holds no module of the release. The diagnostics stay logged and read
      for no decision. Not chosen: the version of the signed release manifest, which the
      proxy does not hold and which a key of `launch` would have to carry; and a
      constant written at release time, which a build in its own tree would not keep
      true.
    - **An `ErrNotReady` at the last lookup** (decision 18; answers G2-Q1 and G2-QD of
      the addition of 2026-12-05). By those answers the proxy waits after `ErrNotReady`
      and looks the endpoint up again inside the handshake wait alone. A check of the
      provider that still admits the proxy, as when the line came back between the last
      lookup and that check, then left the row LOADING until the load deadline failed
      it, or ACTIVE with no session and every call UNAVAILABLE. Decided: such a row ends
      as *The report* ends. After the handshake wait at load, or the budget on a
      reconnect, when the last lookup answered `ErrNotReady`, the proxy looks the
      endpoint up again every `Timings.FirstWait` while its activation lives and
      reports the line that comes back, with one line of its log. The provider holds
      that instance and asks for the check, which refuses the proxy; the kernel unloads
      it, the row is PENDING, and the next offer loads it again. While the line stays
      missing, the check that the lookup asked for refuses the proxy first and nothing
      is reported, as answer G2-Q1 has it. Not chosen: a dial of the line that comes
      back, past the wait or the budget that decisions 16 and 18 bound; and a recorded
      limit that leaves the row LOADING or ACTIVE, which breaks "its consumer is PENDING
      and never FAILED" of `03:113` and the PENDING of *The report*.
    - **The instance and the time of a report in the status of the row** (decision 18,
      *The report*; decision 37, the case of a session that does not return). The
      status names the keys of a row that have no ACTIVE provider, and `sidecars-static`
      is ACTIVE and refuses the proxy, so a row that a report left PENDING said that it
      waited for nothing. Decided: the provider says what it holds, and the launcher
      names it. `launch` goes to 0.4, `compatibleFrom` 0.1, suite revision 4:
      `SidecarsRecheck`, the service of the key of decision 49, gains `Reported(held
      map[string]time.Time) error`, by which the provider of `sidecars` says which
      instances it holds after a report, each with the time of the report on its clock,
      whole at each call. `sidecars-static` says so whenever its holds change, a report
      being held until its offer. `boot` keeps the last call, and a row that is not
      ACTIVE and whose plugin is such an instance, as the instance of a remote row is its
      plugin id (decision 64 of the S2b part of ADR-047), waits, beside its keys, for
      `sidecars: <instance> reported at <time>`, the time in RFC 3339 and UTC. The rows
      of the status and the warning of the audit publish it where they publish what a
      row waits for, at settle and at each committed generation. Not chosen: a reason
      that a refused availability check carries, an ADR-034 addition inside the cap of
      the kernel (ADR-063 decision 3), since no production line of `sdk/kernel` changes
      in group 2; a method of boot's value of the key beyond its interface, a side door
      (`07:516`); and a dated reading by which the row says nothing while the log carries
      the instance, which leaves the words of decision 18 unmet.

    Made with this addition: the status of this ADR; notes of this date at decisions 2,
    18 and 49, and at decision 67 of the S2b part of ADR-047. Left: the record of the
    decisions in the working record `docs/design/s2b-report.md`.

    Addition of 2026-12-07, decided under the owner's delegation of 2026-12-05. The
    fourth confirmation round of group 2 of ADR-063 decision 30 reproduced three points
    that no text decides, and each is decided here by the option that keeps every
    written requirement whole. Each governs code of group 2, built after its failing case
    or held by a guard (ADR-063 decision 29), and this record is made with that code,
    before it merges (ADR-063 decisions 2 and 33).
    - **A report that names a replaced attempt** (decision 18, *The report*; the second
      decision of the eleventh addition above). A report names the attempt that the
      proxy dialled, and a provider of `sidecars` holds a report only against the
      attempt of the line (ADR-047 decision 61). Where plugin enable writes a line with a
      new attempt between the last lookup of the proxy and its report, at load inside
      the handshake wait or on a reconnect at the end of the budget, the provider holds
      nothing and its check admits the proxy again, so the row stayed LOADING until the
      load deadline failed it, or ACTIVE with no session and every call UNAVAILABLE.
      Decided: the rule of the eleventh addition extends to this case. After a report
      the proxy looks the endpoint up every `Timings.FirstWait` while its activation
      lives and reports a line whose attempt is not the one that it reported last, with
      one line of its log; the provider holds it, its check refuses the proxy, the row is
      PENDING and the next offer loads it again. A lookup that answers `ErrNotReady`, as
      one of a held line does, reports nothing. Not chosen: a dial of the new line, past
      the wait or the budget that decisions 16 and 18 bound, as the eleventh addition
      already rejected; and a recorded limit, which breaks "its consumer is PENDING and
      never FAILED" of `03:113` and the pickup within a minute with no command of
      decision 18, and which plugin start followed by plugin enable, the operator's
      recovery, would meet.
    - **A refusal of the handshake with a code alone** (decisions 10 and 18; rows 3 and
      5 of ADR-061 decision 52). An instance that `Dial` has authenticated may refuse
      its `Hello`, or its session, with a status that carries no reason that the kernel
      side knows, as another SDK than `sdk/remotehost` may on an exception. The proxy
      read every such end as an instance that did not answer: it dialled again inside
      the handshake wait or the budget and then reported the instance with the reason of
      row 3 and "aiopsctl plugin start", an instance that runs. Decided: such a refusal
      is read on its code alone, as decision 10 has a receiver with no reason act. Any
      code but `UNAVAILABLE` and `DEADLINE_EXCEEDED`, of an instance that does not
      answer, `RESOURCE_EXHAUSTED`, of a transport that is busy, which the reading of
      decision 61 makes a dial that got no session, and `CANCELLED`, of a call that the
      proxy ended, fails the proxy with a reason of row 5 that names the code: "the
      instance of <id> refused the handshake with the code <code> and no reason that the
      kernel knows". The kernel side reads `UNKNOWN` and `INTERNAL` as a text, so the
      reason names both for either. The proxy dials again for those four codes alone, as
      before. Not chosen: a dial again for every code with a reason of its own in place
      of row 3, which repeats a refusal for the whole wait or budget and still ends in a
      report that the instance did not earn; and the reading as before, which tells the
      operator to start an instance that runs.
    - **The read of the pin as the handshake ends** (decision 26; ADR-063 decision 23).
      A connection of `Dial` reads the pin again as its handshake passes, after the
      gate's verdict, since the third confirmation round of group 2. The comments of the
      kernel side and of its case said that no stream opens on that dial once the pin
      is gone; the session stream opens, and `Open`, `Identify` and the verdict run,
      before that read. Decided: the read stays where it is, and the words say what it
      does. A pin that goes during the handshake ends the session at its end with `Bye`
      with `revoked`, before any `Activate`, so no config of the row reaches the
      instance, and the session ends within one liveness interval, as decision 26
      wants; the stream that the old credential opened on that dial is refused there,
      as ADR-063 decision 23 wants. The case of the kernel side wants no `Activate` read
      by the instance. Not chosen: a second read of the pin after `Hello` and before the
      session opens, which narrows the window and does not close it, since the pin may
      go after any read, and so cannot make "no stream opens" true.

    Made with this addition: the status of this ADR; notes of this date at decisions
    10, 18 and 26. Left: the record of the decisions in the working record
    `docs/design/s2b-report.md`.

    Addition of 2026-12-07, the second of that date, decided under the owner's
    delegation of 2026-12-05 (G3-D28 of the plan of group 3 of ADR-063 decision 30).
    ADR-020 decision 34 bounds a run of `plugin verify` of remote code, "the handshake by
    its deadline, and the step as a whole by a time after which the container is
    stopped and the step fails", and makes the bounds this ADR's. No text gave the
    figure of the step.
    - **The bound of a run of `plugin verify`.** Decided: the handshake keeps its
      deadline (decisions 16 and 52), and the step `suites` is bounded by a fixed 10
      minutes in the code of `Suite`, after which the runner container and the
      container under check are stopped and removed and the step fails, with the reason
      that the bound passed. No flag sets it at S2b. Not chosen: a flag of the bound,
      which the form of the command in ADR-061 decision 54 does not have.

    Made with this addition: the status of this ADR; the note of this date at ADR-061
    decision 54. Left: the record of the decision in the working record
    `docs/design/s2b-report.md`.

    Addition of 2026-12-07, the breaker of a remote row, decided under the owner's
    delegation of 2026-12-05 (G5-D28 of the plan of group 5 of ADR-063 decision 30). The
    work of group 2 left one point of decision 9 to the owner
    (`docs/design/s2b-report.md` §4 (w)), and no text decides it. It is decided here by
    the option that keeps every written requirement whole. It governs code of group 2
    that is built and merged into `main` (`2a196e4`, `3ee9aec`), so no code changes
    with it.
    - **How the proxy registers each accepted contribution** (decisions 9 and 18;
      `07:783`). Decision 9 has the proxy register each accepted contribution "as an
      effect of the proxy fiber", and decision 18 has it unwind one at an `Unregister`,
      and one that a new activation does not take over; the kernel unwinds no one effect
      of a fiber alone. Decided: as built. Each registration is a child fiber of the
      proxy, whose `Apply` registers it with the dispatcher of its served version and
      whose disposal unwinds it, and a scope of the proxy fiber, labelled as the effect
      of the registration, whose disposer disposes the child. So the ledger of the proxy
      fiber holds each registration, as the obligations half of a suite has it, and an
      `Unregister` unwinds that one alone. A dispatcher guards each activation that
      registers, so each registration of a remote row has its own cap of calls in flight
      and its own breaker, where `07:783` gives one per (tenant, row) and the names of an
      in-process row share it. At S2b the one tenant is `default` and the key is the row
      (ADR-063 decision 14), the bundle of a remote artifact holds one row (ADR-063
      decision 67) and the rows of the exit register one name each, so there the guard
      of a registration is the guard of its row. The first definition past the toy
      registries that is marked `contrib` revisits the key of the guard of a remote
      registration, with its guard cases, by an addition to this ADR. Not chosen: one
      effect per registration on the proxy fiber, with an `Unregister` that leaves the
      entry in the dispatcher until the fiber unloads, which breaks the unwind of one at
      an `Unregister` that decisions 9 and 18 have; and an ADR-034 addition by which the
      kernel withdraws one effect of a fiber, a kernel change that ADR-063 decision 3
      does not plan.

    Made with this addition: the status of this ADR; a note of this date at decision 9;
    and the record of the decision in the working record `docs/design/s2b-report.md`
    §4 (w).

    Addition of 2026-12-07, the lows of the exit, decided under the owner's delegation
    of 2026-12-05. The fixes of two lows owed before the exit of S2b
    (`docs/design/s2b-report.md` §4 (x) and (ae) 2) meet a choice that no text decides,
    and each is decided here by the option that keeps every written requirement whole.
    Each governs code built after its failing case (ADR-063 decision 29), and this
    record is made with that code, before it merges (ADR-063 decisions 2 and 33).
    - **The `Bye` of a step whose bound has passed** (decisions 10, 16 and 17; readings
      2 and 9 of the addition of 2026-12-01). A handshake past its bound, `Activate`
      with no `Activated` by the deadline of its context and `Deactivate` with no
      `Deactivated` by its bound end the session with a `Bye` and that bound. Reading 9
      cuts the frame of that `Bye` at the bound, which has passed, so the cut fired at
      once and the `Bye` reached the plugin only where its send won that race, while
      decisions 10 and 17 have it sent. Decided: the `Bye` of a step whose bound has
      passed goes as the `Bye` of a broken rule that no step waits on goes (reading 1
      of the second addition of 2026-12-01): on a goroutine of its own, cut
      `Timings.Pong` after the step ends the session, and the kernel waits for the
      plugin to close its side no longer than that. The step returns at its bound with
      the session ended, so the bounds of decision 16 and the dispose deadline of
      decision 17 hold as before; the connection closes once the plugin has closed its
      side, or `Timings.Pong` after the step. A handshake that passed its bound before
      any session opened sends no `Bye` and closes the connection at once, as before.
      Not chosen: the step waiting up to `Timings.Pong` past its own bound for the
      `Bye`, which breaks the bounds of decision 16 and the disposer that returns
      inside the dispose deadline of decision 17; and the `Bye` cut at the bound, as
      built, which leaves the `Bye` that decisions 10 and 17 send to a race.
    - **A second report of an attempt before its offer** (decision 18, *What clears a
      report*). The wait doubles "for each report that follows an offer by less than
      60 s", and the provider logs a report once, not each offer. No text says what a
      report of the attempt that a report holds does when it comes before the offer of
      that hold, as where two consumers of one instance report it. As built, it started
      the wait again at 5 s and logged the report again, so the report of a second
      consumer 1 s after the offer of a wait that the first had doubled to 10 s set it
      back to 5 s. Decided: such a report keeps the hold, with its time and its wait,
      asks for the check and logs nothing, so the wait doubles once for the reports
      that follow one offer, and the time that the row says to the launcher stays that
      of the first report. Not chosen: the wait started again at 5 s, as built, which
      shortens a doubled wait and logs one report twice, against the doubling and the
      one log line of decision 18; and a wait that doubles at each report, so that the
      reports of two consumers after one offer give 20 s, which ties the wait to the
      number of consumers and not to the offers that found the instance absent.

    Made with this addition: the status of this ADR; notes of this date at readings 2
    and 9 of the addition of 2026-12-01 and at decision 18; and the record of the
    decisions in the working record `docs/design/s2b-report.md` §4 (x) and (ae) 2.

    Addition of 2026-12-11, the Python SDK's shapes, decided under the owner's
    delegation of 2026-12-05. The plan of group 4 of ADR-063 decision 30 lists the
    points of the Python SDK that decisions 29 to 34 leave to group 4, and the
    readings that decisions 11 to 19, 31 and 37 name for a Python contribution, and
    each is decided here by the option that keeps every written requirement whole. Each
    governs code of group 4, built after its failing case or held by a guard (ADR-063
    decision 29), and this record is made with that code, before it merges (ADR-063
    decisions 2 and 33).
    - **The layout** (decision 29; G4-D4). `python/` is flat: `pyproject.toml`,
      `_build/backend.py`, `aiops_sdk/` with the serving module at `aiops_sdk/serve.py`,
      `tests/`, `constraints.txt`, `LICENSE`, `NOTICE` and `THIRD_PARTY_LICENSES/`. Not
      chosen: a `src/` layout, which puts a second directory between the package and the
      tree that U2 reads; and a serving module named `_serve.py`, which
      `tools/register/remote_test.go:58` and ADR-054 decision 30 contradict, both naming
      `python/aiops_sdk/serve.py`.
    - **The command line of `aiops-sdk manifest`** (decision 29; the open row of
      ADR-061 decision 59; G4-D13). `aiops-sdk manifest [--out FILE] [DIR]`, with DIR
      defaulting to `.`: it writes `DIR/plugin.yaml`, or with `--out` writes FILE and
      leaves DIR as it was, and it exits 0 on success, 1 with one line per refusal on
      stderr, and 2 on a usage error. These are exactly the two calls of ADR-061
      decision 51, and `aiopsctl` starts the console script through `AIOPS_SDK` or the
      search path, a program and not an interpreter. Not chosen: a form that prints the
      document on standard output, which gives step 2 no file to compare and sends a
      document of many bytes through a pipe; and `python -m aiops_sdk manifest`, which
      makes `aiopsctl` start an interpreter and fixes the program's arguments in a
      second place.
    - **DIR first on `sys.path`** (G4-D46). The command puts DIR, and nothing else, first
      on `sys.path` before it imports the module that `plugin.toml` names, so that the
      plugin's own package and a definition module under `python/tests` are importable
      without a copy; `make python` exports `PYTHONPATH=<repository>/python/tests`, and
      `python/tests/conftest.py` sets it when absent, so every process they start
      inherits it, `aiopsctl` and its step-4 `python -m <package>`, the command, the Go
      cross tests and the harness alike, while pytest itself runs under `-I` and takes
      its paths from `conftest`. Not chosen: a generated copy of the test definition in
      each test plugin, which is one more generated file to hold at parity and one more
      import for U2 to admit.
    - **The fixture** (decision 33; G4-D14). `aiops_sdk.testing.host(plugin, *,
      against=None)` is a context manager returning a `Host` with `run_conformance()`
      and the report as read, and a `pytest11` entry point registers a fixture named
      `host` that yields the same callable, in the one module of the package that
      imports pytest. `AIOPSCTL` or the search path finds the binary, and `against`
      passes `--against`. Not chosen: a fixture only, a context manager only, and an
      environment variable for `--against`, which hides a value that a test case should
      show; `tenant`, `secrets` and `calls()` wait for S3, as decision 33 proposes.
    - **The manifest as read, and its JSON form** (ADR-048 decisions 27, 35 and 41;
      G4-D15, G4-D43). A test reads a `plugin.yaml` with boot's strict reader through the
      command that the fixture wraps: `plugin check --json` gains the manifest as read
      at step 1, in `CheckReport.Manifest`, which the library fills from
      `ManifestSummary.Manifest` of launch 0.5 (G4-D42), and the compile of
      `configSchema` is step 3's outcome. The JSON form names the keys as `plugin.yaml`
      names them, leaves an absent optional field out — an empty string reads as absent
      — sorts the sets, and holds `configSchema` as parsed, written by one function of
      `boot` from `boot.Manifest`. Not chosen: hand-written expected `plugin.yaml`
      files compared at step 2, which give the test no fields as read; a new command or
      a Go test of `boot` outside `aiopsctl`; and `encoding/json` of `boot.Manifest`,
      which carries Go field names and no tags (`boot/manifest.go:49-73`).
    - **`registration_name`** (decision 31 of ADR-048 and this ADR's decision 29;
      G4-D11). The class is called with no argument, and the config reaches the object
      through `ctx.config` and `config_updated(config)`; the name comes from
      `registration_name(self, config)` of the generated base class, whose default is
      the class name, and the template and the example return `config.name`, as the Go
      examples register under `Config.Name`. Both method names are reserved. Not
      chosen: a fourth keyword `name=` on `@contributes`, which changes ADR-048
      decision 47; and the plugin id, which cannot tell two classes of one definition
      apart.
    - **The method form** (decision 31; G4-D8). A generated base-class method takes
      `ctx`, then one parameter per request field in field-number order, named as the
      field, and returns the one result, or a tuple in field order, which the handler
      packs. Not chosen: the request message in and the reply message out, which puts
      the protocol's own types in an author's signature and hides the error's place
      that Q29 fixed.
    - **The call context** (decision 32; G4-D12). `ctx.config`, as at the start of the
      call; `ctx.time_remaining()`, in seconds or `None`; `ctx.cancelled()`;
      `ctx.activation`, `hex replica/epoch`; `ctx.log`; and one attribute per callback
      key that the plugin declares, named as the key's object in lower case, holding
      the callback envelope of decision 13 bound to that key, with `call(method,
      payload, *, handle=None) -> bytes`. An undeclared key has no attribute, so the
      call fails in the SDK. Not chosen: one generic `ctx.call(key, method, payload)`,
      which writes the key as a string at every call; and leaving the names to S3,
      which the SDK cannot do, since it ships names at S2b.
    - **The reader and the sender** (decision 31; G4-D16). The `Session` handler runs
      on its pool thread as the sender and yields from an outbound queue, while a
      reader thread per session reads the request iterator and enqueues answers, with
      at most one pending `Pong` and one pending `Result` of an unknown kind. Not
      chosen: the reader on the handler's thread with the sends from another, which
      grpcio cannot build, since it consumes the response iterator on the handler's
      thread; and the asyncio server, which is not the synchronous model of decision
      31.
    - **The exception readings** (the additions of 2026-12-04 and 2026-12-05; G4-D17).
      An `Exception` from a method, a constructor, `registration_name`, the decoder, a
      listener or `config_updated` is the plugin's own error and crosses as `UNKNOWN`
      with `str(exc)`, read inside the guard, whatever its chain holds, `RemoteError`
      included; the SDK's `Cancelled` and `DeadlineExceeded` keep their codes only when
      the call's own context has ended; `RemoteError`'s code crosses only for the SDK's
      own refusals, an unknown effect, the count and the bounds. These are read as a
      panic, giving `INTERNAL` with no reason and a log line with the traceback naming
      the code: a `BaseException` that is not an `Exception`; an exception raised while
      reading the text or the chain; and a result outside the contract. The same codes
      go into `Activated` and `ConfigUpdated` for a step, the session thread survives,
      and the activation is disposed of from a `finally`. Not chosen: a `RemoteError`
      in `__cause__` or `__context__` crossing with its code and reason, which lets
      plugin code forge the refusals of the host or of the proxy; every exception as
      `UNKNOWN`, SDK refusals included; and `SystemExit` and `KeyboardInterrupt` ending
      the process, which lets plugin code end `serve()` mid-session.
    - **The UTF-8 readings** (the additions of 2026-12-02 and 2026-12-03; G4-D18). "Not
      valid UTF-8" is a `str` that holds a lone surrogate, the one way a `str` cannot
      encode; `serve()` refuses it locally, naming the field, in every field it sends,
      the names, the version and the fields of a definition's messages, while in a
      status text each lone surrogate becomes U+FFFD and bytes from the wire decode
      strictly. Not chosen: `errors='replace'` everywhere, which writes `?` where a
      refusal names the field.
    - **Where `serve()` finds `plugin.yaml`, and what `Identify` holds** (decision 11;
      G4-D19). It is found in the parent directory of the top-level package of the
      `__main__` module that `python -m <package>` runs, and refused at start when it is
      absent, unreadable, or `__main__` has no package; `id` and `version` are read
      from the closed shape that `aiops-sdk manifest` writes; `Identify.definitions`
      holds one `name@major.minor` per definition the plugin registers with or listens
      on, at the generated module's version, and no callback-only definition;
      `features` is `[]`; and a version over 64 bytes, more than 64 definitions, or one
      over 128 bytes is refused at start. Not chosen: the working directory, which
      differs between step 4 and the image; and an argument of `serve()`, which adds an
      API that can drift from the manifest.
    - **`kernel.pem` read once at start** (ADR-061 decisions 70 and 72; G4-D20). Both
      SDKs read the key and the certificate once at start, and `sdk/remotehost` already
      does (`host.go:127`); `plugin renew-kernel` restarts the units, and a case on
      each SDK shows a dialler that holds the older kernel pair refused after the files
      change and the process restarts, a Go guard in `sdk/remotehost` that passes on its
      base and a cross case for `serve()`. Not chosen: reading them at each connection
      through grpcio's experimental dynamic credentials; and the `serve()` half alone,
      which leaves the other half of the assumption that `renew-kernel` was built on.
    - **`serve(calls=32)`, and the exit** (decision 31; G4-D35). The parameter is
      `calls`, and `serve()` returns only at shutdown: the first SIGTERM or SIGINT stops
      it accepting, waits at most 5 s, logs the calls still running, flushes, and leaves
      through `os._exit(0)`. Not chosen: `max_calls=32` with `sys.exit(0)`, which waits
      for the non-daemon pool threads and can hang past the bound.
    - **The hand-off** (decision 31; G4-D36). A Python plugin has a hand-off for
      `UpdateConfig` exactly when its config class holds a `Volatile` or a `Tenant`
      field, the same source as the manifest's marks; otherwise `UpdateConfig` is
      answered `ConfigUpdated` with `protocol`, as `sdk/remotehost` answers it. Not
      chosen: accepting it always, which reports a hand-off that the plugin does not
      make; and parsing `configSchema` out of `plugin.yaml`, which gives `serve()` a
      YAML reader that parity does not need.
    - **The diagnostics** (decision 2; G4-D34). `Hello.diagnostics` carries `sdk`
      `aiops-sdk`, the distribution name, which every log reader can look up, `sdkVersion`
      from `importlib.metadata`, and `release` empty. Not chosen: `aiops_sdk`, the import
      name, which is not what the version belongs to.
    - **The template's dependency files** (decision 34; ADR-061 decision 51; G4-D26).
      Four files: `requirements.txt` names `aiops-sdk==<v>`, `requirements-test.txt`
      names `aiops-sdk[testing]==<v>`, `constraints.txt` holds the hashed lines of the
      run-time pins and `constraints-test.txt` the hashed lines of the test pins, the
      two hashed files together equal to the package lines of `python/constraints.txt`,
      and the image installs `constraints.txt` with `--require-hashes` and then
      `requirements.txt` with `--no-deps`. Not chosen: one byte copy of
      `python/constraints.txt` with the run-time subset selected by name, which pip
      cannot do, as the reading of 2026-12-06 showed with pip 25.0.1 of the base image;
      and one file that holds every hash, which `aiops-sdk` lacks before L14.
    - **The refused `Register` during `Activate`** (decision 31; G4-D47). `serve()`
      waits for the `Result` of each `Register` before `Activated`, and on a refusal
      (gate-check-3, gate-check-9, or the 257th with its bound) it answers `Activated`
      with `UNKNOWN` and the refusal's text, the rule for the error of a Go `Apply`,
      then disposes of the activation, and the session stays until the kernel ends it.
      Not chosen: ignoring the refusal and answering `Activated` OK, which reports an
      activation that holds a registration the kernel refused.
    - **The tie of a call to its connection's `Hello`** (the case of decision 37;
      G4-D48). `serve()`
      records the peer string of each connection whose `Hello` it accepted, and refuses
      a `Session` or a definition call from any other with `protocol`; it compares
      `x509_pem_cert` with `kernel.pem` in every generated handler, not in `Hello`
      alone, as decision 55 requires; and reading 10's ceiling is recorded: two
      connections on one Unix socket cannot be told apart. Not chosen: the comparison
      in `Hello` alone with no refusal by connection, which cannot pass the case that
      decision 37 has for both SDKs.
    - **"No call" for a Python contribution** (ADR-034's S2b point 17; G4-D50).
      `config_updated(config)` is the hand-off of the committed config to each live
      contribution, the counterpart of the Go hand-off: it is no `Apply` and no
      lifecycle call, it builds no new instance and sends no second `Activate`, and a
      call in flight keeps the config it began with. Not chosen: no call at all, with
      `config_updated` gone, which leaves ADR-041's decisions 31 and 59 naming a method
      that does not exist.
    - **Unary calls only** (decision 31; G4-D53). `_calls.py` takes the unit for unary
      calls alone, L-STREAM leaves S4, and the stream path lands with the first
      definition that streams. Not chosen: keeping the stream code with a test-only
      streamed method in a new test proto, which keeps code that nothing runs.
    - **The generated-module contract** (ADR-048 decisions 31 and 37; decision 13 of
      this ADR; G4-D7 to G4-D10). The generator writes, under parity, one module per
      definition and major in `aiops_sdk/defs/`, `aiops_sdk/defs/zz_glue.py` with
      `Hello`, `Session` and `MAJORS`, and the protocol's messages in
      `aiops_sdk/_wire/`; each definition module holds the base classes, `METHODS` and
      the service glue, whose per-method functions call the one hand-written helper of
      `_calls.py`; the base classes' names follow `tools/internal/pynames`, which holds
      the keywords taken from `Lib/keyword.py` at `v3.12.16` and the fixed names
      `DEFINITION`, `METHODS` and `handler`; and `MAJORS` is what `serve()` sends and
      what `aiops-sdk manifest` writes into `requires.remoteProtocol`, read by the
      generator from `Majors` by parsing, never by importing `sdk/remote`, which U2
      refuses in `tools/`. Not chosen: no generated service glue, with every handler
      built from data tables by hand; rewriting protoc's import lines or shipping
      top-level packages that mirror the proto paths; a hard-coded keyword list in the
      package or one copy in each tool; and `adaptergen` importing `sdk/remote` to call
      `Majors()`, which needs a U2 admission for `tools/` that ADR-054 decision 57
      refuses.

    Note of 2026-12-11, group 4, lane D4 (G4-D15, G4-D42, G4-D43). The chain of the
    manifest as read is whole: boot's strict reader writes `plugin.yaml` as JSON in
    `ManifestSummary.Manifest` of `launch` 0.6, the operations library copies it to
    `CheckReport.Manifest` of `operations` 0.6 at step 1, and `plugin check --json`
    prints it, so a test that wraps the command receives the fields as read (decision
    41), in the form of G4-D43. boot's case and the suite's `operations.O45` hold the
    chain, and the compile of `configSchema` stays step 3's outcome.

    Note of 2026-12-12, group 4, lane W4, on two statements of the addition of
    2026-12-11 above, each read with the notes of this date at ADR-048 decisions 31 and
    37 and at ADR-061 decisions 30 and 47. The glue of the protocol is `python/aiops_sdk/_wire/zz_glue.py`, as the adapter
    generator writes it (`tools/adaptergen/python.go`), and not
    `aiops_sdk/defs/zz_glue.py`: the protocol's messages and its glue share `_wire/`,
    and the module of each definition and major stays under `python/aiops_sdk/defs/`.
    The manifest as read is `launch` 0.6 and not 0.5, because group 3's `launch` 0.5
    already carried the parts of that decision, so lane D4 raised the minor once more
    with `operations` 0.6, as the note of 2026-12-11 at ADR-061 decision 47 records. No
    decision, no pin and no other line moves, and the code at the head of group 4 names
    both.

    Note of 2026-12-13, group 4, decided under the owner's delegation of 2026-12-05.
    The sender measures the entire encoded `Register` with its prospective frame id.
    A local refusal consumes no frame id and gives `Activated` `RESOURCE_EXHAUSTED`
    with `bound` (decision 19). Only a refusal in the peer's `Result` follows G4-D47.
    A non-string `registration_name` is a result outside the contract (G4-D17),
    not a value to coerce to text. Plugin exceptions are classified where the SDK
    catches them, not by a flag supplied to `RemoteError`. The first termination
    signal is handled from bind onward, deferring transport shutdown until start
    completes. Waiting to install handlers until after start would expose a live
    socket before the process can honor G4-D35.

    Made with this addition: the status of this ADR, and notes of this date at ADR-034's
    S2b point 17 and at its "How the work is run", at ADR-044 decision 37, at ADR-048
    decisions 31 and 37, at ADR-054 decisions 9, 31, 38, 41, 42, 50 and 54, at ADR-061
    decisions 30, 47, 50, 51 and 59, and at ADR-063 decisions 30, 31, 36, 37, 51 and 52.
    Left, each with the commit of group 4 that it names: the code of each answer, after
    its failing case (ADR-063 decision 29); the entries of the register and the licence
    record's section 12, with the commits that first use each upstream; the cases of
    `test/remotewire` and `test/recomposition` that group 4 owes (G4-D22); and the record
    of these decisions in the working record `docs/design/s2b-report.md` §4.

    **Addition of 2026-12-14: the proxy's load deadline.** G5-D27 was
    decided under the owner's delegation of 2026-12-05 (S2b report §4 (v),
    option (b)). The proxy needs the same duration as the kernel of this run,
    not a guess from the distribution's defaults. Boot passes `LoadDeadline`
    through `Registry.Remote` after `--limits` takes effect. `Proxy`, the
    function returned by `Factory` and the check seam `Over` take that duration
    beside the manifest. The proxy keeps it beside `Timings`.

    - At load, reckon the end of the load from the start of `Apply`, once, even
      across retries. The handshake gets the smaller of `Timings.Handshake` and
      four fifths of the time left. Apply that fraction only once across the
      proxy and the kernel side. `Activate` gets what remains of the load.
    - On reconnect, `Activate` gets the full load duration, cut short at the end
      of the reconnect budget. With the release limits this caps it at 10 s,
      not the nearly 30 s that the budget alone could allow.

    Fitting the handshake by hand to each distribution misses `--limits`, and
    accepting the remaining budget alone would weaken decision 16. A new launch
    key would require a minor and a suite revision to carry one duration. Giving
    `Apply` a deadline through ADR-034 would change the kernel unnecessarily.
    V5 follows the records and a failing case, not exit phase A: groups 3 and 4
    also change boot and the generated tables. A change to `sdk/kernel` or a word
    outside boot's closed vocabulary stops this work (ADR-063 decision 33).

    **Addition of 2026-12-23: the callbacks of S3 and the travel of logs** (ADR-064
    decisions 39 and 51, group 6; each point decided under the owner's delegation of
    2026-12-05). It fixes what decisions 13, 33 and 51 left to S3: the layout of the five
    callbacks, their generated clients, the way of logs, what the kernel reads of OTLP,
    the bounds on telemetry with their defaults, and the rest of the fixture. The code
    lands after it, with the cards of that group.

    - **The callbacks.** Each definition has its own proto and major, and a reply holds
      only what is named here.

      | Definition | Call: request, reply | In-process alone |
      |---|---|---|
      | `kv` | `Get`: `key`; `value`, `found`. `Set`: `key`, `value`, `ttl_nanos`. `Delete`: `key` | `SetTx`, `DeleteTx`, `Sweep`, `Drained` |
      | `blob` | `Put`: `key`, `value`. `Get`: `key`; `value`, `found`. `Delete`: `key` | `Drained` |
      | `secrets` | `Get`: `name`; `value`, `found` | `Put`, `PutIfAbsent`, `Delete` |
      | `metrics` | `Export`: `data`, one OTLP `MetricsData`; `dropped` | `Register`, `Gather`, `Inventory` |
      | `tracer` | `Export`: `data`, one OTLP `TracesData`; `dropped` | `Record`, `Finished` |

      No call has a `handle`. No message names a tenant, a plugin or a scope: the tenant
      is the one of the connection, `default` on a single-tenant self-host, for which the
      proxy mints one handle per activation, and the scope is that of the proxy row
      (ADR-064 decisions 3 and 39). In a plugin process a method of the last column
      returns `remote.ErrNotOffered`, except those of `metrics` and `tracer`, which the
      client answers itself: it collects what `Register` and `Record` give it, and
      `Gather`, `Inventory` and `Finished` hold nothing there, since the series and the
      spans live in the kernel.
    - **Their errors.** `found: false` of `secrets` is the definition's own not-found
      error on the plugin side. Any other error of a definition crosses as `UNKNOWN` with
      its text, `kernel.ErrInactive` as `inactive`, and an ended context as decision 10
      has it. Note of 2026-12-24, under the same delegation: an error of a definition is one
      that matches an error which the definition exports. Any other one of its provider
      crosses as `UNKNOWN` with the text "the provider of `kv` failed", with the name of its
      definition, and the log of the proxy row has it in full. The process of a remote plugin
      is third-party code behind a boundary, and the error of a driver names the login, the
      database and the address of the site's store. Not chosen: to strip those from the
      text, which each driver writes in its own way; and the check in each provider, since
      one outside the release may not make it. The callbacks of `tenants`, `audit` and
      `credentials`, which later steps added, keep to it from the merge of that date, and what
      the dispatcher of `executors` says of a lease crosses with its text. No text of an error of `secrets` holds a value. An object of `blob` or a
      value of `kv` that does not fit a frame is refused with `bound` on the side that
      would send it (decision 19). Not chosen: a chunked form of `blob`, which waits for a
      plugin that needs objects over 4 MiB.
    - **The clients are generated from the proto and mapped by hand.** For a definition
      of `sdk/def` marked `callback` the adapter generator writes in Go a typed client
      over the session and a server of the callback over the service interface, beside its
      wire types, and in Python a client class with one unary method per call. The method
      takes the fields of the request in the order of their numbers and returns the one
      field of the reply, a tuple of several, or nothing; a reply of a value and `found`
      returns the value, or `None` where it is not found. So `ctx.secrets.get("api-token")`
      reads as `07` §6 sketches it. The clients of `metrics` and `tracer` have a form of
      their own over their `Export`: `ctx.metrics.counter(name, value=1, **labels)`,
      `gauge` and `histogram` with the same arguments and a value that is required, and
      `with ctx.tracer.span(name, **attrs):`. One file by hand per definition, within the
      100 lines of ADR-064 decision 54, maps the Go interface. Not chosen: a generator that
      also writes that mapping, which needs rules for byte slices, durations and methods
      with no call, for five files that the compiler checks.
    - **Logs are a session message.** `Logs` carries one OTLP `LogsData` as bytes, for the
      activation, and has no answer (decisions 8 and 9, their notes of this date). It needs
      no entry in `uses`: every plugin logs. The kernel side hands the bytes to its caller
      on the reader of the session, in the order of the frames, as it calls `Register`, so
      the hook returns well within the bound of a `Pong`, and a panic of it ends the
      session as that of another hook does. With no hook the frame is dropped. It decodes
      nothing: the proxy does. Not chosen: a call of `metrics` or `tracer` for logs, which
      a plugin that uses neither has no right to (decision 13); a definition `logger` made
      for the wire, which `serves` would have to list although no plugin provides or
      injects it; and an answer to each frame, which costs one send per batch and tells the
      plugin nothing that it could act on.
    - **Where a plugin process logs.** While it holds an activation, `sdk/remotehost` and
      `serve()` send the lines of the process to the kernel, to the newest activation where
      two sessions overlap. With none, as for a refused dialler or no common major, they
      write to standard error. This is how `serve()` "stops logging to stderr once the
      telemetry callback exists" (ADR-064 decision 39) is read: a line before the first
      session has no other way out. A logging call never waits for the network: the lines
      go through a buffer, and a failure to send one is never itself logged through that
      buffer. Not chosen: both places at once, which writes each line twice on a host that
      collects both.
    - **The buffers of the SDKs.** Each of the three streams has a buffer of 1,000
      records, which drops the oldest when it is full, and is sent once a second. What
      does not fit a frame waits for the next one. At a `Deactivate` the logs that are left
      are sent before `Deactivated`. An export is a callback, which the kernel refuses from
      its `Deactivate` on (decision 9), so the metrics and spans of at most the last second
      are lost there: the series leave with the row at that moment in any case, and a last
      log line says how many spans were left. Not chosen: a callback that is
      accepted while the plugin unloads, which lets a disposer write to `kv` after the
      kernel has ended the activation.
      Later on 2026-12-23, with the code of `aiops-sdk` and under the same delegation, as
      ADR-064 records it for the Go host: an export that the kernel refuses unread, `inactive`
      or `bound`, goes back to its buffer, before what came since, and after any other failure
      it does not, since a counter that is read twice counts twice; what the process drops is
      counted in a line of log, one a minute at most; and the lines of a step go before its
      `Activated` or `ConfigUpdated`. Of `aiops-sdk` alone: one `Logs` frame at a time waits
      for a transport that takes none, except before such an answer and at the unload, so a
      kernel that does not read costs one frame of memory. Lines that a lost session leaves go
      to standard error, as those that no activation takes do. A text over
      4,096 bytes loses its middle, with a mark that names its size: the kernel drops a longer
      log line whole at the default bound, and the two ends of a traceback say what failed and
      where. A known ceiling: an operator who raises `remoteValueBytes` does not get the middle
      back. A histogram has the default buckets of `metrics`, since the method names none.
    - **What the kernel reads of OTLP.** Of metrics: a `Sum` that is monotonic with delta
      temporality is a counter; a `Gauge` is a gauge; a `Histogram` with delta temporality,
      explicit bounds and `count` 1 is one observation of `sum`. Of traces: a finished
      span, with its ids, its parent, its name, its start and end, its attributes and the
      message of a status of error. Of logs: the severity, which maps to the four levels of
      `slog`, the body when it is a string, and the attributes. An attribute has a string
      value. Anything else, and data that does not decode, is dropped with the reason
      `form`; a field that is not named here, as a resource or the time of a log record,
      is not read. A text of the plugin is data and never a format. The attributes `plugin`
      and `tenant` are removed before the rest is read, so an instance cannot speak for
      another one. A known ceiling: one point is one observation, so a plugin that observes
      more than the bounds below admit loses the rest; `metrics` gains a method that merges
      when a remote plugin needs it.
    - **The bounds**, for one instance, over all that it sends:

      | Key of `limits.yaml` | Default | What it bounds | Reason of a drop |
      |---|---|---|---|
      | `remoteSeries` | 200 | The series of all metrics of the activation | `series` |
      | `remoteAttributeKeys` | 8 | The attributes of a point, a span or a log record | `keys` |
      | `remoteValueBytes` | 128 | The bytes of the value of an attribute and of the name of a span; 32 times as many for the body of a log record and the message of a span | `value` |
      | `remoteExportsPerSecond` | 5 | The exports of `metrics` and `tracer` and the `Logs` frames together, with a burst of twice the number | `rate` |
      | `remoteRecordsPerExport` | 1000 | The points, spans or log records of one export; the first ones are read | `records` |

      The sixth bound is the rule of a name of ADR-064 decision 18, on each metric, with
      the reason `name`. The defaults are chosen and not measured: three streams at one
      send a second leave two sends a second and the burst for a retry, and without the
      bound on records one frame of 4 MiB carries about 100,000 short log lines. An
      operator raises or lowers a bound for one row with `intercept: {metrics: {...}}`,
      whose type is `metrics.Bounds` and in which a field that is absent or zero keeps the
      default. The bundle of an installed artifact may not write `intercept`, so no
      artifact raises its own bounds. ADR-064 decision 39 says "row config of the proxy":
      the `config` of a proxy row is that of the remote plugin, checked by the plugin's own
      `configSchema`, so the row's `intercept` is where the operator's value fits. Not
      chosen: a reserved name inside that `config`, which a plugin's schema refuses or
      takes for its own; and the distribution's file alone, which gives an operator no
      way to raise one row.
    - **A drop is no failure.** What passes a bound is dropped, the rest of the export is
      taken, the callback is answered `OK` with `dropped`, and the session and the row stay.
      `aiops_remote_dropped_total`, a counter of the proxy row with the one label `reason`,
      counts each record. As every series of a row, it begins when the row's handle is bound to
      `metrics`, which happens beside the activation: a drop in the first moments of the row,
      or while `metrics` has no provider, is in the answer alone, and one of a `Logs` frame,
      which has no answer, in neither. The rate is read before anything is decoded, so an export
      refused for it, or one that does not decode, counts as one, in `dropped` as in the
      series. Not chosen: the status `bound` as for a callback over a bound of decision 19,
      which makes telemetry fail the work that it is about.
      Later on 2026-12-23, after a review and under the same delegation: a frame bounds the
      bytes of an export and not what it costs to decode, since an empty message of OTLP has
      two bytes in it and a hundred or more in the process. The proxy walks the bytes first,
      decodes only the fields that it reads of the first `remoteRecordsPerExport` records, and
      reads one export of a row at a time. A message without the record that belongs in it, as
      a metric with no point, counts as one record, with the reason `form`, or `records` past
      the first ones. Of a resource, a scope, an event or a link nothing is decoded, so what is
      wrong inside one is no drop. Not chosen: to refuse an export with more messages than the
      bounds can need, which drops the first records of an honest one with too many; and a
      lower bound on the frame, which each definition shares. An attribute of a log line named
      `time`, `level`, `msg` or `source` is written with `remote.` before it, so a line of the
      kernel has each of its fields once.
    - **The fixture.** `host(plugin, *, against=None, tenant=None, secrets=None)`. `tenant`
      is the id under which the run serves the callbacks, `default` when it is absent, and
      `secrets` maps names to values, which the fake of `secrets` holds in the scope of the
      plugin. `calls(definition)` lists the callbacks of that definition that the run
      served, in their order, each as a tuple of the tenant and the string fields of the
      request, so `h.calls("secrets") == [("acme", "api-token")]`, the line of the sketch
      of `07` §6. The report, which `h.report` holds, names the method of each. The fixture
      writes the two seeds to a file of mode 0600 that it removes and passes with
      `plugin check --seed <file>`, for remote code alone, so that no secret is on a
      command line; and no report holds a value of `secrets`. Not chosen: a flag per seed,
      which shows a secret in the list of processes, and an environment variable, which the
      plugin process would inherit.
    - **The modules.** `sdk/remotehost` encodes and the proxy decodes with
      `go.opentelemetry.io/proto/otlp`, at the pin and with the packages of the addition of
      this date to ADR-063. No OTLP `.proto` source enters the repository.
    - **The cases** (decision 37). The kernel side holds the `Logs` that reaches its
      caller, the one of another activation, the one before `Activate`, before `Activated`,
      while the plugin unloads and after `Deactivated`, the hook that is absent and the one
      that panics, and that no frame is answered. The proxy, the two SDKs, the generator
      and the fixture hold the other points of this addition.

    **Addition of 2026-12-23: the callback of `tenants`** (decision 13, its row of S4a;
    `00:224`, `07` §5; ADR-065, card T14; each point decided under the owner's delegation
    of 2026-12-05). It has the form of the callbacks of S3 above, and what is not named
    here is as for them.

    - **The layout.** `Info`, whose request has no field and whose reply is `id`, `plan`,
      `status` and `cohort`, each a string. It has no `handle`. The proxy answers it from
      `tenants` under the handle of the connection, at each call, so a plugin sees a change
      of the record at its next call. An unknown field of a request is ignored
      (decision 6), so an instance that writes a tenant there reads its own. `pool` and
      `cell` of the record say where the platform keeps the tenant, which no plugin acts on, and are not
      sent. Not chosen: the whole record; and a request with an id that the proxy compares
      with the one of the connection, a second place that says the tenant.
    - **Every other method stays in process.** In Go `Record` is the callback, and its
      `Pool` and `Cell` are empty in a plugin process. `Limits`, `List`, `Overlay`,
      `Audience` and the calls of the bindings and of the platform users return
      `remote.ErrNotOffered`, and so does `Switch`. `Enabled`, which has no error, answers true, as its definition
      has it of a provider that never read the row. In Python `ctx.tenants.info()` returns
      the four fields as a tuple.
    - **Its errors.** A tenant that the directory does not hold is an error of the
      definition, `UNKNOWN` with its text, as any other. The reply says no `found`: the
      directory holds the tenant of each connection, so its absence is a fault and no answer.
    - **One key answers.** `tenants` is the first definition marked `callback` with more
      open keys than one. A `Callback` names a definition and no key, so the key of the
      definition's own name answers it, as in the proxy since S2b. `authz` is no callback: a
      manifest that uses it builds no value, and `tenantMint`, `tenantRoots` and
      `tenants.Bound` are also denied by check 9 (ADR-048 decision 39).
    - **The form in `uses`** is `need` alone, since `tenants` is provider-bound, as
      `secrets` is. A row that uses it waits for the directory.
    - **The fixture.** The run of `plugin check` has a record of the tenant of its seed,
      whatever its id, so `h.calls("tenants")` is `[("acme",)]` for a plugin that asks once.

    **Addition of 2026-12-24: the policy side, and its ratification** (decisions 13 to 15,
    their rows of S5; ADR-066 decisions 7 and 11 and its addition on P17; each point decided
    under the owner's delegation of 2026-12-05). S5 ratifies this ADR for the callbacks
    `audit` and `credentials`, the listeners of the three gates `approval/gates`,
    `change/pre-dispatch` and `notify/pre-send`, their deadlines and their scrubbed payloads.
    Every message, reason and bound of decisions 1 to 34 holds for them as written. What is
    left of the ratification is S4b's.

    - **The deadlines of decision 15** are 2 s, 2 s and 1 s, in the order above, each the
      value of the owner of the gate. The protocol holds none (decision 47). A listener that
      hangs denies at that deadline; one whose session is lost denies at once, while the
      proxy dials again, and afterwards as a row that is absent.
    - **A listener call** is the rpc of the service of the definition that is named as the
      event of the hook: `Approval/Gates`, `Changes/PreDispatch` and `Notifier/PreSend`. Its
      request has one field for each field of the payload of the gate, by the rules of
      answer 1 and of Q29 (a): a list of entity references is a repeated string, a digest
      `bytes`, and a time `int64` in nanoseconds since 1970 with the suffix `_unix_nanos`.
      Its reply is the one field `verdict`. A word that is no verdict of the gate, the empty
      one included, denies.
    - **The payload is scrubbed in the proxy**, each string of it, under the tenant of the
      dispatch and not of the connection. A hook marked `raw` crosses as it is.
    - **The listen method** of the addition of 2026-12-01 is `On` of the gate: `sdk/remotehost`
      gives the plugin a context in which it sends the `Register`, so a listener injects no key
      of the owner. The adapter of a definition that has hooks says which, and one that has
      nothing else provides no key. The value of the probe keeps its method `Listen`.
    - **The callback of `audit`** is `Append` with `actor`, `action`, `object` and the map
      `detail`, and an empty reply. It has no handle. In Go the other methods return
      `remote.ErrNotOffered`; in Python it is `ctx.audit.append(actor, action, object,
      detail)`. It is `need` alone in `uses`.
    - **The callback of `credentials`** is `Write` with an empty request and the reply
      `value` and `expires_unix_nanos`. Its `handle` is 32 random bytes, by the note of
      decision 13 for the run handle: the kernel side keeps the digest of it beside the call,
      takes the tenant from the call, forgets it with the call, and answers a handle that it
      does not know with `inactive`, as a call that ended. No log, step or error holds it. No
      `uses` lists the key: its consumer side is bound (ADR-048 decision 39).
    - **The handle in the SDKs.** In Go it is a value of the context, `remote.WithHandle`; in
      Python `with_handle(handle)` of a client returns one that sends it. The four callbacks of
      S3 and that of `tenants` ignore it, as before.
    - **The spec of a `Register` in Python** (decision 8): what `registration_spec` of the
      contribution returns, the message `RegisterSpec` of its definition, encoded.
    - **The run of `plugin check`** has an owner for each gate of the release, which asks the
      listeners of the plugin once per hook and stage at step 4, over the fake of `pii`.
    - **At the exit of S5** the three gates and the callbacks were attacked on a running server
      (ADR-066, the addition on P20): a listener whose session is lost and whose reconnect budget
      is over denies, a disabled instance that calls back past the check of its own library is
      refused by the kernel process, and a remote row in a profile of many tenants is refused at
      boot. All of it is on one replica; several are S4b.

    **Addition of 2026-12-24: the parse half of `signals`, and errors with a name** (decisions 8,
    10, 19 and 31; `00:231`; ADR-047 decision 94; each point decided under the owner's delegation
    of 2026-12-05).

    - **The layout.** The service is `Ingest` with the one call `Parse`, from `raw` to `parsed`.
      `Routes` is no call: a contribution has the same routes for the life of its registration, so
      they cross once, in the spec of the `Register`, and no request waits for an instance. The
      proxy holds the spec to 64 KiB and its routes to `RouteList.Check`, and answers a `Register`
      that fails either with `UNKNOWN` and the text.
    - **The types.** A time is a text of RFC 3339, empty for none, since a payload may name a year
      that no count of nanoseconds holds. A reference of an entity is its text. Each message that is
      a Go type of the definition has the name of the type and one field for each field of it, in
      its order, in snake case, with `_` after a keyword of Python. The generator writes both ways
      of each such message, `zz_messages.go`, beside an adapter written by hand, and fails where the
      type and the message differ. (a) As stated; (b) a mapping by hand, as for `notifiers`. Taken:
      (a), which ADR-066 left for a later definition: nine messages do not fit the 100 lines of an
      adapter, and a field that a mapping by hand forgets is lost without a word.
    - **The names of errors**, the form that decision 10 left to the first definition that needs
      it. The proto declares the enum `Error`, whose value 0 is every other error, and a value
      `ERROR_<NAME>` for each error that its callers tell from another; `ERROR_PAYLOAD` is
      `signals.ErrPayload`. The host writes `<name>`, in lower case, into the trailer
      `aiops-error` beside `UNKNOWN` and the text, and the kernel half gives an error that matches
      the value of the definition. A name that it does not know, one of another definition and one
      on any other status are no name. In Go the value is `Err<Name>` of the definition; in Python
      the module has the class `<Name>Error`, and a class of the plugin below it counts as it. The
      definition lint and the generator hold the values to one rule.
    - **Two bounds of decision 19 on what a call of a contribution answers.** A reply stands for
      at most 65,536 messages, counted before it is decoded: 4 MiB may hold two million empty ones,
      which take the kernel some hundred times that in memory. Above it the call ends with `bound`,
      and the session stays. The text of a status is cut at 4 KiB, and a NUL and bytes that are not
      UTF-8 become U+FFFD in it, since a dispatcher logs and stores it. (a) As stated; (b) a bound
      on the memory of a decoded reply, which the library does not offer.
    - **A handover reads the spec** (decision 18). A `Register` of a new activation takes over
      the entry of its definition and name where its spec is the same bytes. With another spec the
      entry leaves the dispatcher and the new one registers, since the dispatcher read the routes
      of a parser, or the options of a notifier, from the spec before. Not chosen: the entry kept
      as it is, which serves what the instance no longer says until the row restarts.
    - **What a hostile instance reaches.** An answer that is too large, late or not in the form is
      an error of the row: the breaker of the dispatcher counts it, the payload stays, and it is
      read again. Only a refusal by its name gives a payload up. An answer in the form is held to
      `Parsed.Check`, as one of code in process is, which from this date refuses a time whose year
      JSON does not have. What it refuses of an instance is an error of the row too, where the same
      from code in process refuses the payload: an answer with no kind or no id, or with a word that
      this kernel does not know, is a fault that a restart or an update may mend. No message names a tenant, neither the request nor the answer: the
      dispatcher keeps what an answer says for the tenant whose payload it sent, and a field that
      the proto does not have is read by nobody.
    - **Every other method stays in process.** A plugin process has `Register` and `Inventory`;
      the signals, the tokens and the maps of a tenant answer `remote.ErrNotOffered`. The hooks
      `signal/admit` and `signal/normalize` have no remote listener.

    **Addition of 2026-12-24: a remote harness, with the callbacks of `llm` and `tools`** (decisions 4,
    8, 9, 13 and 19, the two rows of S8a; ADR-051 decisions 9 and 14; ADR-012 decision 1; ADR-048, the note
    of 2026-12-24 on the mark `both`; each point decided under the owner's delegation of 2026-12-05).

    - **A call may be a stream.** `Harness.Run` is one call of the service of its definition with the
      metadata of any call, and a stream in both directions. The kernel sends the request, the plugin
      a step, and the kernel answers each step before the plugin sends the next. The plugin ends the
      call after its answer, and the end of the context of the call is the cancel.

      | Option | The order of a step and of the callback that it tells of |
      |---|---|
      | (a) A stream in both directions, each step answered | Held: `Send` returns once the step is written, as it does in process, with the error of one that is refused |
      | (b) A server stream, as `07` §5 has it | Lost: the stream and the session are two streams of the connection, so a tool may be called before the kernel reads the step that names it, and a refused step is told to nobody |
      | (c) A server stream, and a callback of `harnesses` that waits for a step | Held, with a second mark for the definition and a callback for each step |

      Taken: (a). `07` §5 is edited. The statuses, the names of errors, the guard of a panic and
      the two bounds of decision 19 are those of a unary call, and each message has the bounds of
      a request or a reply. Any other call of a definition stays unary.
    - **The generator** writes both ends of such a call beside an adapter written by hand:
      the type that sends the replies in the plugin process, and the function that makes the call and
      hands each reply on. The request of it has two fields, what the call is about and the answer to a
      reply, a message of `failed` and `text`. `failed` is the name of an error of the enum `Error`, or
      `other`, whose text stays in the kernel process. In Python the method is a generator: it
      `yield`s each reply, and one that the kernel did not take is raised there.
    - **A message may stand for a type of another definition** that the definition imports, as `Usage`
      of `llmProviders`, and has the fields of a struct that its type embeds. A field of an interface
      of the definition, or of a type of the kernel, has none: a view of a run is a callback. A time that
      is zero is an empty text, as its reader already had it.
    - **The callbacks.** `tools` has `Specs` and `Invoke`, and `llm` has `Limits`, `Stream`, `Next` and
      `Stop` (ADR-012, its addition of this date, has why a stream of a model is pulled). Each has the
      run handle in `handle`. The proxy keeps the digest of a handle for as long as the call of the
      harness with it lasts, asks `Views` of `harnesses` for the two views, and calls them for the
      tenant of the run. A handle that it does not know is `inactive`, as for `credentials`. Both keys
      are `need` alone in `uses`, and a manifest that lists neither gets `gate-check-9`.
    - **The Go of both ends** is the package `runs` below `sdk/remote/def/harnesses/v0`, with a cap of
      its own, 550 lines (463 used), provisional as in ADR-064 decision 54. (a) As stated; (b) in the
      adapters of `llm`, `tools` and `harnesses`, each of which would pass the 100 lines that hold for it.
      Taken: (a).
    - **The run of `plugin check`** answers the two callbacks as a server does, from the runs of the suite.

36. **Not fixed by this ADR.**

    | Part | Where | Why |
    |---|---|---|
    | The layout of each real callback and of its handle | With its definition, by an addition to this ADR: S3, S4a, S5 and S8a (decision 13). Those of S3 and that of `tenants` are fixed by the additions of 2026-12-23, those of `audit` and `credentials` by the addition of 2026-12-24, and the run handle by the note of 2026-12-23 at decision 13 | ADR-063 decision 26; `07:74`, R16 |
    | The generated clients of a `callback` definition | S3, with the first one that ships; fixed by the addition of 2026-12-23 | Decision 13; `08:680` |
    | The issued certificate, the cell's plugin CA, the virtual key and their revocation by a leader | S4b on the test provider of `sidecars`, S9b in hosted | `00:410-411`; `03:495`; ADR-063 decision 26 |
    | Several activations of one instance; a second replica's connection | S4b | `07:1163`; ADR-063 decision 67 |
    | The handover of new remote code | S6b, with `plugin update` | ADR-063 decision 69 |
    | The definition `sidecars` beyond the report of decision 18: its key, its fake, its suite, and how a provider tells which instance a consumer waits for | The S2b part of ADR-047 (decision 39) | ADR-063 decision 39 |
    | The unit template, the endpoint table and its attempt value, the network of an instance and the rows of the home table | The S2b part of ADR-047 | ADR-063 decisions 24, 25 and 34 |
    | The command forms and the refusal texts of `plugin start`, `plugin enable`, `plugin verify` and `plugin smoke`, and the command of question Q4 (b) | The S2b parts of ADR-061 and ADR-020 | ADR-063 decision 34 |
    | Every `plugin.toml` key, how a decorator names a key and how a Python config type marks a volatile field | The S2b part of ADR-048 | ADR-063 decision 34 |
    | The register entries, the import boundary over the remote modules and `python/` | The S2b part of ADR-054 | ADR-063 decisions 34 and 42 |
    | A rate bound on session messages other than telemetry, which the addition of 2026-12-23 bounds; coroutine contributions; a file or key that sets the timings of decision 16. The trailer `aiops-error` in the generator came with `signals`, by the addition of 2026-12-24 | An addition to this ADR, when a consumer needs it | Decisions 10, 16, 19 and 31 |

### The tests

37. **Each part has a case that fails on its base** (ADR-063 decision 29). The cases of
    ADR-063 decision 28 stand; these are added, in Go and, where an SDK is named, in
    Python as well:
    - the freeze of `call.proto`, with the form that question Q2 decides;
    - `Hello` of the wrong kind, and a call of a major before `Hello`, each refused;
    - an `Identify` whose plugin id, and one whose version, differs from the kept
      manifest while its digest is right: refused with `protocol`, the proxy FAILED,
      and the row, the pin and the kept manifest the ones chosen before the dial;
    - every row of the table of decision 10, sent by one side and read by the other,
      through `sdk/remotehost` and through `serve()`;
    - a `Register` and a `Callback` that carry another activation id, and each after
      `Deactivate`, refused with the reason of decision 9;
    - two contributions of one definition, and two listeners on one hook at two stages,
      in one activation: each call reaches the registration that `aiops-effect` names,
      and a call for an effect that was unregistered is answered `inactive`;
    - a callback of a definition version that is not served, of a definition outside
      `uses` and of an unknown method, each refused with its reason;
    - a lost session that returns inside the budget: the row stays ACTIVE, calls fail
      at once in between, the entries are taken over and an entry not registered again
      is unwound; and one that does not return: the instance is reported, the row is
      PENDING and names the instance, every registration is gone, and the row is ACTIVE
      again at the next offer once the instance answers, with no command;
    - a dial at load that gets no answer: PENDING, not FAILED, reported before the load
      deadline under kernel limits of 10 s and of 1 s; and a denial at the handshake:
      FAILED, and ACTIVE after `restart-policy` retries it against an instance of the
      right image;
    - the path of steps C2 and C3: `plugin enable` before the instance listens reports
      it and rolls back; then, with the instance started, the next `plugin enable`
      dials at once and passes, also when it follows the report by less than the wait;
    - an instance that stays absent: no more than one load a minute once the wait has
      grown, and one log line for the report;
    - a peer that completes the handshake and closes, again and again: the proxy fails
      with `flapping` at the eighth loss, and a session that was held resets the wait;
    - a missing `Pong`, counted as a lost session;
    - a remote that ignores `Deactivate`: the disposer returns at its bound, under
      kernel limits of 10 s and of 1 s;
    - a reconnect whose `Activated` does not come: that attempt ends at its bound and
      the budget still ends at 30 s;
    - a dispatch with no deadline, refused, and a listener that misses its deadline on
      a gate, denied;
    - a volatile change: `sdk/remotehost` applies it through the hand-off and a
      `Volatile` field reads the new value with no new activation; `serve()` calls
      `config_updated`, a call in flight keeps its config and the next call has the new
      one; and an instance that answers with an error, or not at all, gets `Bye` and a
      new activation whose `Activate` carries the committed config, with the row ACTIVE
      throughout;
    - each bound of decision 19, in both directions; a `Hello` over each of its bounds,
      refused with nothing of its content in either log;
    - a peer whose certificate was signed by the kernel's key, and one signed by the
      instance's key, each refused by the kernel, by `sdk/remotehost` and by `serve()`;
    - the two log lines of decision 21 on a successful connection, on each side;
    - the pin and the kernel's key replaced while the process runs: the next dial uses
      the new files with no restart;
    - the pin deleted, and the pin replaced, while a session is open: the session ends
      with `revoked` within one liveness interval and the proxy is FAILED;
    - each row of the table of decision 26, among them a `plugin disable` that the site
      layer overrides: no stream is open after one liveness interval, the unit is
      stopped and the command exits 1; and a rolled-back `plugin disable`, which leaves
      the pin and the unit as they were;
    - after `plugin disable`, `plugin start` and `plugin enable`, an instance that
      still holds the old key opens no stream; `plugin start` with no pin on a unit
      that is running restarts it with the new files, on the compose target and on the
      systemd target; and `plugin enable` with no pin, refused with the exact command;
    - with question Q4 (b), the command that renews the kernel's pair: every instance
      returns inside the reconnect budget, and a dialler that holds the old key is
      refused by each;
    - the modes of decision 24, the instance's user reading its three files and failing
      to open `remote/kernel/`, another directory of the home and `run/reload.sock`, on
      each runtime and mapping that ADR-047 decision 14 admits and on the systemd
      target;
    - a line of the endpoint table that names a Unix socket, and one in any other form
      than a host and a port: the proxy fails with no byte sent;
    - `serve()` and `sdk/remotehost` in each combination of decision 23 that must not
      start, each refusing with its reason: a TCP address with no credential directory,
      a Unix socket with one, no listen address, a socket directory of another mode or
      owner, and a credential directory that lacks a file;
    - `plugin verify` on a pulled image over the Unix socket, with no network in the
      container; `plugin smoke` and the T3 boot of a remote example on pairs of a
      throwaway home, with no file of a site's home read or written and the throwaway
      home gone afterwards;
    - `serve()` with every thread of its pool busy: the next call is refused with
      `RESOURCE_EXHAUSTED` and the session, the liveness check and `Deactivate` still
      work;
    - every generated Python module imported under the pinned `protobuf`;
    - the fixture on a plugin that passes and on one that fails an obligation.

    Note of 2026-11-28, with the owner's answers of that date: four cases are read with
    decisions 54, 56, 57 and 59. The case on a peer whose certificate another key
    signed, where it reads the log of the refusal, finds the fingerprint on the kernel
    side and in `sdk/remotehost`, and for `serve()` the line of the library, with the
    reason and no fingerprint (decision 54). In the case on a full `serve()`, the call
    that is refused is call N+1, by the count of `serve()` (decision 56). The modes of
    the case on the instance's user are those of decision 57. In the case on a volatile
    change, `config_updated` is given the committed config, whole (decision 59).

    Note of 2026-11-28, with the owner's second answers of that date: one case is
    replaced and one is added (decisions 61 and 64). The first half of the case "`plugin
    verify` on a pulled image over the Unix socket, with no network in the container"
    no longer holds, and reads: `plugin verify` on a pulled image, with the container
    started as a unit on the network of ADR-047 decision 32 and the runner as a second
    container on that network. The handshake completes over mutual TLS on the pairs of
    a throwaway home. A runner that holds another pin, and one that holds another pair,
    is refused. The instance has no route out, and a process of the host does not reach
    it. No file of a site's home is read or written, and the throwaway home, both
    containers and the network are gone afterwards. The second half of the case, on
    `plugin smoke` and the T3 boot, stands. Added: a reconnect whose `Hello` or
    `Session` is answered `RESOURCE_EXHAUSTED` with no reason is dialled again, the
    proxy does not fail, and the session is back inside the budget (decision 61).

    Note of 2026-11-28, after the reading of the records of the second answers: the
    added case on a refused reconnect stands until the owner answers question Q25 of
    the section "Questions for the owner after the reading", whose option (b) withdraws
    it.

    Note of 2026-11-29, with the owner answers of that date (decision 65): the owner
    answered Q25 with (a), and the added case stands.

    Note of 2026-12-09, decided under the owner's delegation of 2026-12-05, with the note
    of that date at decision 26: the case "a `plugin disable` that the site layer
    overrides" reads as decision 26 does then: no pin is deleted, no stream is ended by
    a revocation, the unit is left, and the change names the layer. The case is
    `TestDisableUnderAnOverrideLeavesTheUnit` of the operations library.

### What was not run, and what this ADR depends on

38. **Three things this ADR writes were not run.** Each is run before the code that
    rests on it merges, and question Q14 asks whether acceptance waits for them.
    - The certificate form of decision 20 between the TLS 1.3 of the Go standard library
      and `grpcio` 1.85.4, with both sides authenticated: the kernel dialling `serve()`,
      and a dialler with a certificate signed by the kernel's key. If the library
      refuses the kernel's certificate as its own root, the fallback of decision 20
      applies and the owner is asked first.
    - The thread model of decision 31 on the same `grpcio`: that an open `Session`
      stream and a streamed call each hold one thread, and what a full pool answers.
      If it differs, the sizes and the answer of decision 31 change by a revision of
      this proposal, and no message changes.
    - The modes of decision 24 under the user mappings that ADR-047 decision 14 names,
      rootful with a given user and rootless with the user kept, on the compose target
      and on the systemd target, and with SELinux labels where the host enforces them.
      If the group does not reach the files under one of them, question Q5 is asked
      again for that mapping.
    - Note of 2026-11-27: the three were run on that date, and the section "Runs of
      decision 38, recorded 2026-11-27" at the end of this ADR holds the versions, the
      command and the result of each row.
    - Note of 2026-11-28: two rows of the third run were not run on that date. By
      decision 58 both are run before acceptance, on the modes of decision 57.
    - Note of 2026-11-28, after the runs of that date: both rows were run in a
      throwaway virtual machine, and both hold. The section "Runs after the answers of
      2026-11-28" holds the versions, the command and the result of each row.
39. **What this ADR sends to an addition that does not exist yet.** None of the
    additions below exists at the commit that proposes this ADR, so no reference into
    them can be checked. Each is a dependency that blocks the code named beside it, and
    is accepted before that code merges (ADR-063 decision 2). None blocks the acceptance
    of this ADR.

    | Addition | What this ADR needs of it | Blocks |
    |---|---|---|
    | ADR-047, its S2b part | The rows of `remote/` in the home table, with the modes of decision 24 as an exception of its decision 14; the endpoint table, whose line holds the endpoint and the attempt value that `plugin enable` replaces; the definition `sidecars` in its process form, with `Endpoint` and `Report` as decision 18 has them, and how a provider tells which instance a consumer waits for; the variables `AIOPS_REMOTE_LISTEN` and `AIOPS_REMOTE_CREDENTIALS` in the unit template | Groups 2 and 3 |
    | ADR-061, its S2b part | `plugin start`, with what it does on each target and with the pair it makes (question Q11); the refusal of `plugin enable` for an absent pin; with question Q4 (b), the command that renews the kernel's pair; the forms of `plugin verify` and `plugin smoke` for remote code | Group 3 |
    | ADR-020, its S2b part | `plugin verify` against a pulled image, on the Unix socket of decision 27 | Group 3 |
    | ADR-048, its S2b part | How a Python config type marks a field volatile, and the other Python parts of the manifest | Group 4 |
    | ADR-054, its S2b part | Whether the import boundary refuses an import of `sdk/remotehost` by an in-process plugin; the register entries of the Python packages | Groups 1 and 4 |
    | ADR-034, with question Q10 (b) only | The re-check that a provider asks for | Group 2 |

    Note of 2026-11-28, with the owner's second answers of that date (decision 64): the
    row of ADR-020 no longer names the Unix socket. It reads: `plugin verify` against a
    pulled image, on the channel of the row of `plugin verify` in the note of that date
    at decision 27, a connection that is mutually authenticated with key pairs made
    for that run, which is the second of the two channels that ADR-020 decision 34
    admits. The row of ADR-061 stands, and its forms of `plugin verify` are those of
    its decision 65 as the record of the same answer revises it.

## Consequences

- The handshake package gains a second file and, with question Q2 (a), a second frozen
  surface: one service name and one call name.
- The adapter generator writes a service per `contrib` definition, the Go stubs on both
  sides and the Python glue on the public API of `grpcio` (ADR-063 decision 45). The
  session, the activation and the callback envelope are written once, by hand, in the
  kernel side of the protocol, in `sdk/remotehost` and in `aiops-sdk`.
- The definition `sidecars` gains the report, and `sidecars-static` gains a timer and,
  with question Q10 (a), two injects, where ADR-063 decision 39 has it inject nothing.
  With question Q10 (a) the launch definition gains a second key at S2b and the count
  of consumer-bound keys is 15; with Q10 (b) the kernel changes inside its cap.
- A failed proxy returns through `restart-policy`, and a proxy whose instance does not
  answer returns when its endpoint is offered again. The activation id is the proxy's
  own.
- No module is linked for the identity: key pairs and certificates come from the
  standard library of Go, and `serve()` verifies with the standard library of Python
  and the public API of `grpcio`.
- The home gains the directory `remote/`, with one directory whose mode is not 0700 and
  three files whose mode is not 0600 per installed remote plugin (decision 24).
- `plugin start` writes a credential when the pin is absent, so it takes the write lock
  of the home; `plugin enable` writes the attempt value of the row's line and gains one
  refusal; `plugin remove` of the last remote plugin deletes the kernel's pair; and,
  with question Q4 (b), `aiopsctl` gains one command.
- A revoked session ends within one liveness interval whatever the generation did, so a
  `plugin disable` that a later layer overrides leaves a FAILED row and no open stream.
- `00` §5.4 states the lifetime, the rotation and the revocation of the two classes of
  ADR-063 decision 55, and item 25 of `02` §6 is closed.
- The supported Python is one version on one platform until a wider set is read and
  run (decision 30), and no Python dependency merges before the readings of decision 34.
- On acceptance the row of this ADR in the tables of `00` §9 and `08` §3 changes from
  open to accepted, provisional.

## Edits on acceptance

Made in the commit that records the owner's answers (`08:999`), for the options the
owner chooses. An edit of the plugin record is an amendment of it and is marked so in
the record, with the date and this ADR (ADR-063 decision 4).

Note of 2026-11-27: the owner answered on that date. The section "Owner answers of
2026-11-27" says which of these edits are made with the record of the answers and which
wait, each with the commit that makes it.

With no question:

- `00:779` and `08:1175`: the row of ADR-041 is accepted, provisional, with the date,
  and keeps its ratifications at S5 and S4b. `01:383`, `03:629`, `05:845`, `06:805`,
  community:164 and the row of ADR-041 in plugin record §18 name it as accepted for S2b.
- `07:67` (R9): the message names of `07` §5 are those of decision 8.
- `07:1127`: the call that carries `Hello` (decision 1), and that the plugin learns the
  major from the session call (decision 3). `07:1128`: the two first messages and the
  sender of each field (decision 6).
- `07:1161-1166`: `Open`, `Identify`, `Activated`, `Unregister`, `UpdateConfig` and
  `Bye` beside the three messages named there, and the metadata `aiops-effect` on a
  call. Plugin record §11, amended: the same messages, and the reason `inactive-effect`
  where it writes `INACTIVE_EFFECT`.
- Plugin record §16, amended: in the S2b row, "whose first message already carries the
  tenant binding" reads "whose connection carries the tenant binding" (`07:1128`;
  ADR-063 decision 54, reading 3).
- `07:1169`: the set grows additively inside a major (decision 13).
- `07:1196` and `03:493`: the budget of 30 s.
- `02:215`, `02:336`, `07:1195` and `08:1293`: the words "the leader can revoke" are
  scoped to the issued certificate, from S4b; for the pinned key pair the lines name
  decision 26 (ADR-063, "Left to later commits").
- `00:412`: the revocation cell gains that an open session ends at the proxy's next
  liveness check when the pin is gone. `02:483`, item 25, and `03:495`: the credentials
  are the two pairs of decision 20, and the item is closed by this ADR.
- `07:1211` and `07:1212`: the concurrency of `serve()` and the command that the
  fixture wraps (decisions 31 and 33).
- ADR-034, G13 point 10, by a dated note: the message is `UpdateConfig`, and an
  instance that does not take it is activated again (decision 16).

With question Q1 (a):

- `07:1151`, `02:213`, `02:290` and `02:336`: one connection with one session, and the
  contribution services on that connection. Plugin record §10, amended, and the row of
  ADR-036:30 with ADR-036:364 by a dated note: "holds one stream per remote row" reads
  one connection with one session while idle; a call in flight is one more stream of
  the transport.

With question Q2 (a):

- `00:267` and `07:553`: "the handshake message and its call".

With question Q3:

- (a): `07:1196`, `03:493` and plugin record §11, amended: an instance that does not
  answer leaves the row PENDING through `sidecars` and returns when the endpoint is
  offered again, and a denial leaves it FAILED for `restart-policy`. `03:113` and
  `07:1150`: the report, the offer on a timer and the attempt value. Of the cells of
  `test/failure-matrix/matrix.yaml:360-385`, three stand as written: the optional row
  at boot (PENDING), the required row at boot (a stop, PENDING) and the live
  recomposition (a failed verdict). The cell "while running" at `:381-385` keeps its
  outcome and its diagnostic, and its state reads `{fault: PENDING}`: UNLOADING is the
  transition, which lasts only while the disposer runs and which a snapshot read every
  10 ms can miss, and PENDING is where the row ends. ADR-063 decision 20 has the cells
  pass as stated, so this one edit needs the owner's word; a case of decision 37
  asserts the unload itself. The harness keeps its 30 s for each cell (decision 16).
- (b): as (a), and `08:477` with `matrix.yaml:362`: "reconnect" reads "reconnect at the
  next `plugin enable`".
- (c): `03:113`, `07:356`, `07:1150` and plugin record §10, amended: "PENDING and never
  FAILED" no longer holds for a remote instance that does not answer. The cells at
  `matrix.yaml:364` and `:371` read `{fault: FAILED}`, the cell at `:385` reads
  `{fault: FAILED}`, and the tenant-tree cell at `:392`, due at S4b, reads the same.
  The harness keeps its 30 s for each cell.

With question Q4:

- (a): `00:412` and `00:413`: the lifetime, rotation and revocation cells read as
  decisions 25 and 26 have them, in place of "fixed by ADR-041"; the cell of the
  kernel's pair says that its only renewal is to remove every remote plugin of the
  site and install each again.
- (b): the same cells, with the command in the cell of the kernel's pair.

With question Q5 (a):

- ADR-047 decisions 13 and 14, by its S2b part: the rows of `remote/` and the modes of
  decision 24.

With question Q6:

- (a): `07:1405` and harness:58: the two named entries of the dial rule beside the
  first; a dated note at ADR-062 decision 14.
- (b): `03:72`: the proxy injects `dialer` from the step that builds it.

With question Q10:

- (a): the count of consumer-bound keys, which ADR-063 decision 57 raises to 14, is 15,
  in `00:246`, `07:564`, row 45 of the dsh checklist at `08:87` and row 45 of plugin
  record §15, amended. The count of the launch keys rises by one more in the lines that
  ADR-063 leaves to the commit of its decision 57: `00:212`, `00:250`, `03:63`,
  `07:563`, `07:1367`, `08:86`, plugin record §5, row 44 of plugin record §15 and
  ADR-059 decision 35. `dist/dist.yaml` gains the line with the key. `03:113` and a
  dated note at ADR-063 decision 39: `sidecars-static` injects that key and `clock`.
- (b): a dated addition to ADR-034, and `03:113` with a dated note at ADR-063 decision
  39: `sidecars-static` injects `clock`.

With question Q11 (a):

- `00:412`, the holder cell, and `02:483`: the pair is made by `plugin install` and,
  after a revocation, by `plugin start`. `08:1293`: after a `plugin disable` the unit is
  started with `aiopsctl plugin start <id>` on every target, systemd among them. A
  dated note at ADR-063 decision 55.

With question Q12 (a):

- `07:66` (R8): the fixture's names `host`, `plugin` and `run_conformance` are fixed at
  S2b, and its seeding arguments and `calls()` at S3. `07:1236-1243` stays a sketch.

With question Q13 (a):

- Plugin record §10, amended, and ADR-036:30 by a dated note: the 2 s is the handshake,
  and the mount of a tree with remote rows within it is the budget that S4b measures.

With question Q14, if the form of decision 20 changes: a dated note at ADR-063
decision 55.

## Questions for the owner

Each question gives its options, the recommended one, why, and what the answer blocks.
An option that changes or reads a written line says so and names the line.

**Q1. Is "one stream" one connection with one session, and are contribution calls a
service per definition?** `07:1151`: the instance "serves the contribution services of
its definitions on one stream per connection". `02:213`, `02:290`, `02:336` and plugin
record §10, which ADR-036:30 quotes, hold "one stream per remote row". ADR-063 decision
34 leaves the choice to this ADR.
- (a) One connection per proxy row carries one session stream, for the activation and
  the callbacks, and each contribution call and listener call is a call of the service
  that the definition's proto declares, on that connection (decision 4). Deadlines,
  cancellation and the server stream of a harness are the transport's own. The six
  lines read "one connection, with one session", plugin record §10 is amended, and the
  budget criterion of ADR-036:30 reads: one connection with one open stream while idle,
  and one more stream of the transport per call in flight.
- (b) Every call is a message on the one stream, in an envelope that this protocol
  defines. The lines stand to the letter. The protocol then carries its own call ids,
  cancellation, deadlines, flow control and streamed answers, in Go and in Python.
- Recommended: (a). It is what the generated service glue of ADR-063 decision 45 is
  for, a hung or slow call cannot hold the stream that carries callbacks and
  `Deactivate`, and nothing the transport already does is written twice. Blocks: the
  protocol packages and the adapter generator.
- **Answered 2026-11-27: (a)**, decision 40.

**Q2. Is the handshake call frozen with the message?** `00:267` and `07:553` freeze "the
handshake message" from its first release, and ADR-060 decision 42 holds the file to
that by a test. The call of decision 1 is new, and a plugin of any later major must
find it under the same name.
- (a) Frozen-additive from the commit that adds it: the package, the service name, the
  call name and its two message types never change, a call may be added, and a freeze
  test holds the file to that. `00:267` and `07:553` say "the handshake message and its
  call".
- (b) Frozen from the first community release that ships major 0, as ADR-063 decision
  62 has it for the major. Until then the call changes by an addition to this ADR.
- Recommended: (a). The message it carries is already frozen, the call has no shape of
  its own beyond two names, and a later rename would strand every published plugin at
  the first step. Blocks: the handshake package.
- **Answered 2026-11-27: (a)**, decision 41.

**Q3. What state does an instance that does not answer leave the row in, and what
brings the proxy back?** `07:1196` and `03:493`: an exhausted budget "unloads the proxy
and every registration is unwound". `03:113`, `07:356` and plugin record §10: a consumer
of an endpoint whose instance is not ready is "PENDING and never FAILED". The matrix row
has "PENDING or FAILED; reconnect" at boot and "unload after the budget" while running
(`08:477`), and its cells state PENDING and UNLOADING
(`test/failure-matrix/matrix.yaml:360-385`). No line says how `sidecars-static`, which
reads a table, learns that an instance stopped answering, or when it offers the
endpoint again. Steps C2 and C3 of the exit need both: `plugin enable` before `plugin
start` fails on an instance that does not answer, and the next `plugin enable` must
dial again.
- (a) PENDING, through `sidecars`, with the return of decision 18. The proxy reports,
  the provider withdraws the endpoint and offers it again on a timer, from 5 s to 60 s,
  and a new `plugin enable` dials at once through the attempt value of the table line.
  C2 then C3 pass by the attempt value; the "reconnect" of the boot cell holds by the
  timer, with no command. The definition `sidecars` gains the report, `sidecars-static`
  gains a timer, and the provider needs the path of question Q10. One matrix cell is
  edited, from the transition to the end state (`matrix.yaml:385`).
- (b) As (a) without the timer: the endpoint returns only at a `plugin enable`.
  `sidecars-static` needs no `clock`, and still needs question Q10 for the withdrawal.
  C2 then C3 pass. A row that is PENDING after boot stays so until a command, so the
  "reconnect" of `08:477` and `matrix.yaml:362` is edited to say that.
- (c) FAILED for both, retried by `restart-policy`. `sidecars` gains nothing and
  question Q10 falls away. C2 then C3 pass, since each `enable` mounts a new fiber. An
  unreachable instance is then FAILED where `03:113`, `07:356`, `07:1150` and plugin
  record §10 say never FAILED, four matrix cells are edited, and after `restart-policy`
  gives up, an instance that starts is not picked up until an operator updates the row.
- (d) `sidecars-static` probes each endpoint itself and withdraws it while the instance
  does not answer. The provider then dials, and to tell a hung handshake from a healthy
  one it would need the kernel's key. It needs question Q10 as (a) does.
- Recommended: (a). It is the state that the written lines give, the one dialler stays
  the proxy, and an instance that comes back is picked up by the timer with no command.
  Its cost is real and is stated: a report and a timer in `sidecars`, the path of
  question Q10 and one cell edit. (c) is the cheapest to build and weakens four
  written lines; (b) saves a timer and leaves a row waiting for a command; (d) adds a
  second holder of the kernel's key. Blocks: the proxy, the definition `sidecars`, the
  provider and the matrix cells.
- **Answered 2026-11-27: (a)**, decision 42.

**Q4. What are the lifetime and the rotation of the two pairs?** `00:412-413` leave
both to this ADR, and ADR-063 decision 55 gives no date and no rotation. The instance's
pair is renewed by `plugin disable`, `plugin start` and `plugin enable` in every option
but (d). The options differ on the kernel's pair. A reader of the kernel's key, who may
be code inside a kernel container or the holder of a copy of the home and need not be
able to write the home, can stand in for the kernel towards every instance of the site
(`00:413`).
- (a) No expiry and no command. After a disclosure of the kernel's key the site removes
  every remote plugin and installs each again, and until then the holder of the key can
  stand in for the kernel. The revocation cell of `00:413` says so.
- (b) No expiry, and one command that renews the kernel's pair alone: it rewrites
  `kernel.pem` in every instance's directory and restarts the units, and every instance
  returns inside the reconnect budget (decision 25). Its form is the S2b part of
  ADR-061.
- (c) As (b), with a second command that renews one instance's pair and restarts its
  unit, in place of the three commands.
- (d) A validity of a fixed number of days, as the issued certificate has one day
  (`00:410`). Something must then renew before the date on a host with no leader, and
  an instance stops answering when it does not.
- Recommended: (b). The kernel's pair is the one credential whose disclosure reaches
  every instance, and without a command its only renewal is to take every remote plugin
  of the site out and in again. An instance's pair already has three commands. (d) adds
  an outage that no component is there to prevent. Blocks: `plugin install`, `start`,
  `disable` and `remove`, and with (b) the new command.
- **Answered 2026-11-27: (b)**, decision 43.

**Q5. How does the instance's user read its credential?** The unit names a user that is
neither the site user nor root and binds the one directory of the home that holds the
instance's credential (ADR-063 decision 25). ADR-047 decision 14 writes each file of
the home with mode 0600 under the site user, which that other user cannot read.
- (a) The directory is of mode 0750 and its three files of mode 0640, and the unit gives
  the instance the site user's group as its only group (decision 24). ADR-047 decision
  14 gains the exception by its S2b part.
- (b) The directory is of mode 0755 and the files of mode 0644, readable by any user,
  behind the 0700 home. The unit's user needs no group. A private key is then
  world-readable by its mode, and only the mode of the home protects it.
- (c) `plugin start` copies the three files into storage of the container runtime that
  the instance's user owns. ADR-047 decision 14 stands. The key then exists twice, the
  copy outlives a `plugin remove` unless the command also finds it, and the systemd
  target needs another mechanism.
- Recommended: (a). One file per key, readable by one group more and no new mechanism;
  on the host the home still admits the site user alone. It has not been run under each
  user mapping (decision 38). Blocks: the unit, `plugin install` and `plugin start`.
- **Answered 2026-11-27: (a)**, decision 44.

**Q6. How does the proxy dial once plugin vet refuses a dial outside `dialer`?**
`07:1405` and harness:58 give the dial rule "one named exception", the operations
plugin's `net.DialUnix`, and ADR-062 decision 14 holds every other dial to the rule. The
rule binds from the step that builds `dialer` (ADR-061 decision 38).
- (a) Two more named entries on the same list: `aiops/remote` may call the TLS dial of
  decision 28, and `aiops/operations` the Unix dial. `07:1405` and harness:58 name
  them, and ADR-062 decision 14 gains a dated note.
- (b) The proxy dials through `dialer` from the step that builds it, and its injects
  gain `dialer` (`03:72`). On a self-host this costs nothing in ranges: `dialer-guarded`
  refuses link-local addresses only by default there (`00:450`). In hosted, from S4b and
  S9b, the refused ranges are the cell's, and the address of an instance would have to
  be admitted for every caller of `dialer`. The TLS dial of decision 28 would then take
  its connection from `dialer`, and the Unix dial keeps its own entry.
- (c) Left to the step that builds `dialer`, as ADR-061 decision 38 leaves the registry
  client.
- Recommended: (a). `dialer` exists for a URL that a tenant supplied, and this endpoint
  is a line of a site file; the peer is authenticated by its pin before any byte of the
  protocol; and the proxy's injects hold no `dialer` today. (b) is sound on a self-host
  and would be decided again for hosted. Blocks: nothing before the dial rule is built;
  the answer is needed before the proxy merges, so that each dial is one function that
  a list can name.
- **Answered 2026-11-27: (a)**, decision 45.

**Q7. Which interpreters does `aiops-sdk` support at S2b?** ADR-063 decision 35 read the
wheels of one interpreter and platform, and its decision 27 admits another only after
its files are read.
- (a) CPython 3.12 on Linux x86-64 with glibc, and nothing else until more is read
  (decision 30).
- (b) CPython 3.11, 3.12 and 3.13 on the same platform. The wheels of `grpcio` for 3.11
  and 3.13 are read first, and the Python job runs three times.
- Recommended: (a). The supported set is the one whose wheels ADR-063 decision 35 read
  and that the exit runs. That reading covers the four wheels and not what is inside
  the two native extensions, the four packages that `pytest` requires, the interpreter,
  the base image or the build backend (decision 34). Widening the set later is an
  addition that changes no message. Blocks: the Python job and the package metadata.
- **Answered 2026-11-27: (a)**, decision 46.

**Q8. Does the protocol hold a deadline for a remote listener on a gate?** The ADR table
gives this ADR "deadlines for remote listeners on gate hooks" (`08:1175`), `07:450` has
"under a deadline", and the delivery record asks that a call deadline be a value of the
definition (delivery:367).
- (a) No constant: the deadline is that of the owner's dispatch, a dispatch with none
  is refused, and a miss denies on a gate (decision 15). Each product hook states its
  value at S5.
- (b) One constant of the protocol for every remote listener, 2 s.
- (c) As (a), with a ceiling of the protocol that no definition may pass.
- Recommended: (a). A definition is first-party and a core change, so its value is
  already reviewed, and one number cannot fit both a pacing check and a policy engine.
  Blocks: the listener path of the proxy.
- **Answered 2026-11-27: (a)**, decision 47.

**Q9. Does the package pin its dependencies exactly?** ADR-063 decision 52 holds the
dependency set of `aiops-sdk` to L7, each package with a register entry and a reading.
- (a) Exact versions in the package metadata, and one constraints file with hashes
  (decision 34). An author's environment then holds the files that were read and no
  other, once every package of the set is read; today four packages of the testing part
  and the insides of two native extensions are not (decision 34).
- (b) Ranges in the metadata and exact versions only in the constraints file. An
  author's installer may then pick a version that was never read.
- Recommended: (a) while nothing is published. The choice for the public package index
  is made when L14 clears, with that index (ADR-063 decision 26). Blocks: the package
  metadata and the template.
- **Answered 2026-11-27: (a), while nothing is published**, decision 48.

**Q10. How does a provider of `sidecars` ask the kernel to check availability again?**
Options (a), (b) and (d) of question Q3 need it, for the withdrawal after a report and
for the offer that follows. The kernel runs a check again only after a notification for
the key; its one entry is a method of the root, which the launcher holds, and no plugin
can reach it (`sdk/kernel/rootview.go:247-261`; `sdk/kernel/owner.go:744-750`). ADR-063
decision 3 plans no kernel change, and its decision 39 has `sidecars-static` inject
nothing.
- (a) A consumer-bound key of the launch definition, provided by boot, with one call
  that takes no argument and notifies the key `sidecars` alone. Its one consumer is
  `aiops/sidecars-static`; the test provider of S4b and `sidecars-kubernetes` join the
  list with their steps. The kernel does not change. The count of consumer-bound keys
  is 15 where ADR-063 decision 57 makes it 14, the count of the launch keys rises by
  one more, `dist/dist.yaml` gains a line, plugin record §15 is amended, and
  `sidecars-static` injects that key and `clock`, which `03:113` and ADR-063 decision 39
  then say.
- (b) An ADR-034 addition: a call on the context of a plugin by which a provider asks
  for a re-check of a key that it provides. It serves every later provider that has
  readiness. It spends lines of the 25 that the kernel has left under its cap, and it
  is verified as ADR-060 decision 3 requires, with the differential corpus, the
  property workload and the call-path gate. `sidecars-static` then injects `clock`
  alone, and no count moves.
- (c) Neither, which is possible only with question Q3 (c).
- Recommended: (a). It keeps the kernel as it is while the call-path gate still runs on
  the S2a merge (ADR-063 decision 70), it follows the key of ADR-063 decision 57, and
  the call can re-check one key and nothing else. (b) is the general form, and the
  first provider that needs it for a second key is the place to propose it. Blocks:
  `sidecars-static`, the launch definition and the proxy's return.
- **Answered 2026-11-27: (a)**, decision 49.

**Q11. Which command makes the new pair of an instance after a revocation?** A revoked
pair never returns (ADR-063 decision 23), so a plugin that is disabled and enabled
again needs a new pair. `00:412`, `02:483` and ADR-063 decision 55 have the pair "made
by `aiopsctl plugin install`", and `08:1293` starts a systemd unit with `systemctl
enable --now`.
- (a) `plugin start`, on every target: with no pin it makes the pair, writes the files
  and the pin, and starts the unit or restarts it when it is running (decision 26).
  `00:412`, `02:483` and `08:1293` are edited, with a dated note at ADR-063 decision
  55: after a `plugin disable` the operator of a systemd target also runs `aiopsctl
  plugin start <id>`.
- (b) `plugin install` alone, as written. After a `plugin disable` the way back is
  `plugin remove` and `plugin install`, and `plugin enable` refuses with those two
  commands. No line is edited. A disable is then not a pause: the artifact is fetched
  and verified again, and the row's place in the bundle list and its layer entries are
  written again.
- (c) `plugin enable`: with no pin it makes the pair, restarts the unit and then
  submits. `plugin enable` would then start and stop units, where ADR-063 decision 17
  has it refuse and print `aiopsctl plugin start <id>`, and step C2 of the exit asserts
  that.
- Recommended: (a). The instance reads its key when it starts, so the command that
  starts it is the one place where a new key cannot be missed, and disable stays a
  pause. Blocks: `plugin start`, `plugin enable` and the unit.
- **Answered 2026-11-27: (a)**, decision 50.

**Q12. Are the seeding arguments of the fixture and `calls()` fixed at S2b?** `07:66`
(R8) fixes "the method names of the Python base classes and of the test fixture ... the
Python parts at S2b". The sketch of `07:1236-1243` shows `tenant`, `secrets` and
`calls()`, which seed and read the fake of a callback definition. S2b has one such
definition, the test definition, which ships in no release (ADR-063 decision 51).
- (a) S2b fixes `host`, its argument `plugin`, and `run_conformance`. The seeding
  arguments and `calls()` are fixed at S3, with the first callback definition that
  ships, by an addition to this ADR (decision 33). `07:66` says so.
- (b) All names are fixed at S2b as the sketch has them. `tenant` and `secrets` then
  name a definition that does not exist before S3 and S4a, and at S2b they are
  accepted and do nothing.
- Recommended: (a). A name that seeds nothing is a part with no consumer (`08:680`),
  and the names of a fake belong with its definition. Blocks: the fixture.
- **Answered 2026-11-27: (a)**, decision 51.

**Q13. Does the 2 s bound the handshake or the whole mount?** Plugin record §10 and
ADR-036:30: "a tree with remote rows mounts within the handshake deadline (2 s against
a running instance ...)". A mount ends with the row ACTIVE, which is after the plugin's
own `Apply` has returned.
- (a) The 2 s bounds the handshake, up to the verdict of the gate. The activation has
  what is left of the kernel's load deadline, as an in-process `Apply` has (decision
  16). The mount within 2 s is a budget that S4b measures (ADR-036:364), and plugin
  record §10 and ADR-036:30 say so, the first by an amendment and the second by a dated
  note.
- (b) The 2 s bounds the whole of the proxy's `Apply`, to `Activated`. The two lines
  stand to the letter. A plugin whose `Apply` needs longer then fails as a remote
  plugin and passes in process, under the same suite.
- Recommended: (a). One `Plugin` value should meet one bound in both runtimes
  (`07:1198`), and ADR-036 already defers the figure to a measurement. Blocks: the
  proxy's `Apply`.
- **Answered 2026-11-27: (a)**, decision 52.

**Q14. Does acceptance wait for the three runs of decision 38?** Three things this ADR
writes were not run: the certificate form against the pinned `grpcio`, the thread model
of `serve()` on it, and the file modes under each user mapping. The owner said on
2026-11-27 that a sandbox environment can be provided. The three runs need a Go
toolchain, CPython 3.12 with the pinned wheels, and both container runtimes with
systemd.
- (a) The three are run before acceptance, as throwaway runs that commit nothing. Their
  results are recorded in this ADR by a dated note, and a result that changes a
  decision comes back as a revised proposal.
- (b) The ADR is accepted first. The cases of decision 37 make the runs with the code.
  If the certificate form is refused, the fallback of decision 20 is put to the owner
  then, with a dated note at ADR-063 decision 55; if the modes fail under a mapping,
  question Q5 is asked again.
- Recommended: (a). The certificate form is under four decisions and under the unit,
  and a refusal found after acceptance reopens the identity that ADR-063 decision 55
  settled. The runs are small. Blocks: with (a), acceptance; with (b), group 2 for the
  certificate form and group 3 for the modes.
- **Answered 2026-11-27: (a)**, decision 53.

## Owner answers of 2026-11-27

The project owner answered every question of the section "Questions for the owner" on
2026-11-27, each with its recommended option, one of them for as long as a condition
holds (decision 48). Each decision below names the question it answers. Where a decision
above leaves a point to a question, the decision here settles it. The answers do not
accept this ADR: by decision 53 it is accepted when the three runs of decision 38 are
recorded, and until then its status is "answers recorded".

Note of 2026-11-27: the runs are recorded in the section "Runs of decision 38, recorded
2026-11-27". Three rows fail and two were not run, so the ADR is not accepted by that
record, and the points go to the owner as questions Q15 to Q21 of that section.

Note of 2026-11-28: the owner answered Q15 to Q21 on that date. The section "Owner
answers of 2026-11-28" records the answers as decisions 54 to 60, and each of decisions
8, 16, 21, 24, 28, 31, 37, 38, 44 and 45 carries a note of that date.

40. **"One stream" is one connection with one session, and a contribution call is a call
    of the service of its definition** (Q1 (a)). One connection per proxy row carries
    one session stream, for the activation and the callbacks, and each contribution call
    and each listener call is a call of the service that the definition's proto
    declares, on that connection (decision 4). Deadlines, cancellation and the server
    stream of a harness are the transport's own. `07:1151`, `02:213`, `02:290` and
    `02:336` say one connection with one session. Plugin record §10 is amended (ADR-063
    decision 4), and a dated note in ADR-036 gives the budget line of ADR-036:30, and
    ADR-036:364 with it, this reading: one connection with one open stream while idle,
    and one more stream of the transport per call in flight.

41. **The handshake call is frozen with the message** (Q2 (a)). The call of decision 1
    is frozen-additive from the commit that adds it: the package, the service name, the
    call name and its two message types never change, a call may be added, and a freeze
    test holds `call.proto` to that. `00:267` and `07:553` say "the handshake message
    and its call".

42. **An instance that does not answer leaves the row PENDING, through `sidecars`, and
    the proxy returns as decision 18 has it** (Q3 (a)). The proxy reports, the provider
    withdraws the endpoint and offers it again on a timer, from 5 s to 60 s, and a new
    `plugin enable` dials at once through the attempt value of the table line. A denial
    leaves the row FAILED for `restart-policy`. The definition `sidecars` gains the
    report, `sidecars-static` gains a timer, and the provider asks for the re-check by
    the path of decision 49. `07:1196`, `03:493` and plugin record §11, which the answer
    amends, say so, and `03:113` and `07:1150` hold the report, the offer on a timer and
    the attempt value. One matrix cell is edited, from the transition to the end state:
    the cell "while running" of the row "Remote unreachable or handshake mismatch"
    (`test/failure-matrix/matrix.yaml:381-385`) keeps its outcome and its diagnostic and
    states `{fault: PENDING}`. This answer is the owner's word that the edit needs under
    ADR-063 decision 20. The three other S2b cells of the row, `08:477` and the 30 s
    that the harness gives a cell stand as written.

43. **Neither pair has an expiry, and one command renews the kernel's pair alone**
    (Q4 (b)). The lifetime and the rotation of both pairs are those of decision 25. The
    instance's pair is renewed by `plugin disable`, `plugin start` and `plugin enable`.
    The kernel's pair is renewed by one command of `aiopsctl`: under the write lock it
    makes a new pair, writes `kernel.pem` into every instance's directory, replaces
    `remote/kernel/` and restarts the units it finds running. Every instance returns
    inside the reconnect budget, and the command submits no generation. Its form is the
    S2b part of ADR-061 (decision 39). The lifetime and revocation cells of `00:412` and
    `00:413` read as decisions 25 and 26 have them, in place of "fixed by ADR-041", with
    the command in the cells of the kernel's pair.
    Note of 2026-11-28, the second set of answers of that date: the command is
    `aiopsctl plugin renew-kernel`. The owner accepted its form as decision 70 of the
    S2b part of ADR-061, with the answers (a) to questions Q20 and Q21 of that part
    (its decisions 72 and 73). "Under the write lock" is read for the writes: the
    command holds the lock while it makes the pair and writes the files, and it
    restarts the units after it has released the lock. Where a unit that ran is not
    restarted, the new pair is kept and the command exits 1 and names the unit. The
    cell of `00:413` names the command.

44. **The instance's user reads its credential through the site user's group** (Q5 (a)).
    The directory `remote/instances/<plugin id>/` is of mode 0750 and its three files
    are of mode 0640, and the unit gives the instance the site user's group as its only
    group (decision 24). ADR-047 decision 14 gains the exception, and the home table of
    its decision 13 the rows of `remote/`, by the S2b part of ADR-047. The modes have
    not been run under each user mapping. That is the third run of decision 38, and if
    the group does not reach the files under one mapping, question Q5 is asked again for
    that mapping. Note of 2026-11-28: the owner's answer to question Q18 revises this
    decision to ADR-047 decision 43 (decision 57). The directory is of mode 0755, its
    three files are of mode 0644, and the unit gives the instance the user
    `65532:65532` and no group of the host. Note of 2026-11-28, with the owner's second
    answers of that date (decision 62): the last words read "and names no group of the
    host". A runtime that keeps the user adds the site user's group to the process of
    the instance, and that group reaches no file through the one bind.

45. **The dial rule gains two named entries** (Q6 (a)). When plugin vet refuses a dial
    outside `dialer`, `aiops/remote` may call the TLS dial of decision 28 and
    `aiops/operations` the Unix dial, on the list of ADR-062 decision 14. The proxy does
    not dial through `dialer`, and its injects gain nothing (`03:72`). `07:1405` and
    harness:58 name the two entries beside the first, and ADR-062 decision 14 gains a
    dated note. Note of 2026-11-28: the owner's answer to question Q21 takes the entry
    of `aiops/operations` for the Unix dial out of this decision (decision 60). The dial
    rule gains one named entry, `aiops/remote` for the TLS dial; `07:1405` and
    harness:58 name it beside the first, and ADR-062 decision 14 gains a second dated
    note.

46. **`aiops-sdk` supports one interpreter on one platform at S2b** (Q7 (a)): CPython
    3.12 on Linux x86-64 with glibc, and nothing else until more is read (decision 30).
    No line is edited.

47. **The protocol holds no deadline for a remote listener** (Q8 (a)). The deadline is
    that of the owner's dispatch, a dispatch with none is refused, and a miss denies on
    a gate (decision 15). Each product hook states its value at S5. No line is edited.

48. **The package pins its dependencies exactly, while nothing is published** (Q9 (a)):
    exact versions in the package metadata, and one constraints file with hashes
    (decision 34). The answer holds while nothing is published. The choice for the
    public package index is made when L14 clears, with that index (ADR-063 decision 26).
    No line is edited.

49. **A provider of `sidecars` asks for the re-check through a consumer-bound key of the
    launch definition** (Q10 (a)). Boot provides the key, which carries one call that
    takes no argument and notifies the key `sidecars` alone. Its one consumer is
    `aiops/sidecars-static`; the test provider of S4b and `sidecars-kubernetes` join the
    list with their steps. The kernel does not change. `sidecars-static` injects that
    key and `clock`, which `03:113` and a dated note at ADR-063 decision 39 say. The
    count of consumer-bound keys is 15, where ADR-063 decision 57 made it 14, in
    `00:246`, `07:564`, row 45 of the dsh checklist at `08:87` and row 45 of plugin
    record §15, which the answer amends. The key is named with the minor of `launch`
    that adds it. The count of the launch keys rises by one more, and `dist/dist.yaml`
    gains the line with the key, in the commit that adds the key (listed below).
    Note of 2026-11-29, with the owner answers of that date (question Q26 (a) of the
    S2b part of ADR-047, its decision 62): `sidecars-static` also injects the key
    `cmdline` of `launch`, from which it reads the home, so it injects three keys where
    this decision and the bullet "The path of the request" of decision 18 name two.
    `cmdline` is open to every consumer, so no binding list changes. `03:113` and the
    note at ADR-063 decision 39 gain `cmdline` with the record of that answer.
    Note of 2026-12-05 (answers G2-Q2 and G2-Q11 of the owner answers of 2026-12-05 on
    group 2, in the tenth addition under decision 35): the key is `sidecarsRecheck`. No
    fake of `sidecars` is on its list: the `dist.yaml` files list
    `aiops/sidecars-static` alone, and a test moves the fake by calls and asks for the
    check through the test kernel, with `Root.Notify` of `sidecars` on the root of
    `kerneltest`, whose binding maps are off (ADR-047 decision 67, its note of that
    date). The count of consumer-bound keys stays 15.
    Note of 2026-12-06, decided under the owner's delegation of 2026-12-05 (the eleventh
    addition under decision 35): the key carries a second call from `launch` 0.4,
    `Reported`, by which the provider says which instances it holds after a report. The
    key, its one consumer and the counts do not change.

50. **`plugin start` makes the new pair of an instance after a revocation, on every
    target** (Q11 (a)). With no pin it makes the pair, writes the files and the pin, and
    starts the unit or restarts it when it is running (decision 26). After a `plugin
    disable` the operator of a systemd target also runs `aiopsctl plugin start <id>`.
    The holder cell of `00:412`, `02:483` and `08:1293` say so, and ADR-063 decision 55
    gains a dated note.

51. **S2b fixes three names of the fixture** (Q12 (a)): `host`, its argument `plugin`,
    and `run_conformance`. The seeding arguments and `calls()` are fixed at S3, with the
    first callback definition that ships, by an addition to this ADR (decision 33).
    `07:66` (R8) says so, and `07:1236-1243` stays a sketch.

52. **The 2 s bounds the handshake, up to the verdict of the gate** (Q13 (a)). The
    activation has what is left of the kernel's load deadline, as an in-process `Apply`
    has (decision 16). The mount of a tree with remote rows within 2 s is a budget that
    S4b measures (ADR-036:364). Plugin record §10 says so by an amendment and ADR-036 by
    a dated note.

53. **Acceptance waits for the three runs of decision 38** (Q14 (a)). The certificate
    form of decision 20 against the pinned `grpcio`, the thread model of decision 31 on
    it, and the file modes of decision 24 under each user mapping are run before
    acceptance, as throwaway runs that commit nothing. Their results are recorded in
    this ADR by a dated note, and this ADR is accepted only after that record. The
    answers of decisions 40 to 52 stand as given, and a run result that changes a
    decision comes back to the owner as a revised proposal. Until the runs are recorded
    the status of this ADR is "answers recorded", and its row in the tables of `00` §9
    and `08` §3 stays as it is.

The edits of the section "Edits on acceptance" are made in the commit that records these
answers (`08:999`), for the chosen options and for its list "With no question", except
the lines listed below as left. Lines are cited at `bbfd839`, as above, and no edit of
`docs/architecture/` adds or removes a line. Decisions 40 to 52 name the lines of their
questions. The edits made with no question are:

- `07:67` (R9): the message names of `07` §5 are those of decision 8;
- `07:1127` and `07:1128`: the call that carries `Hello`, how the plugin learns the
  major, and the two first messages with the sender of each field (decisions 1, 3 and
  6);
- `07:1161`, `07:1162` and `07:1164`: `Open`, `Identify`, `Activated`, `UpdateConfig`,
  `Bye` and `Unregister` beside the three messages named there, and the metadata
  `aiops-activation` and `aiops-effect` of a call (decisions 8 and 9); plugin record
  §11, amended, with the reason `inactive-effect` where it wrote `INACTIVE_EFFECT`;
- plugin record §16, amended: in the S2b row the connection carries the tenant binding,
  and the first message the activation id (decisions 6 and 22);
- `07:1169`: the callback set grows by addition inside a major (decision 13);
- `07:1196` and `03:493`: the budget of 30 s (decision 18);
- `02:215`, `02:336`, `07:1195` and `08:1293`: the words "the leader can revoke" are
  scoped to the issued certificate, from S4b, and the sentence on the pinned key pair
  names decision 26;
- `00:412`, the revocation cell: an open session ends at the proxy's next liveness check
  when the pin is gone. `02:483`, item 25, and `03:495`: the credentials are the two
  pairs of decision 20;
- `07:1211` and `07:1212`: the concurrency of `serve()` and the command that the fixture
  wraps (decisions 31 and 33);
- ADR-034, G13 point 10, by a dated note: the message is `UpdateConfig`, and an instance
  that does not take it is activated again (decision 16).

Text that restates an edited line is edited with it: the paragraph of plugin record §11
on starting a remote instance, which restates `08:1293`; `08:646`, which had
`sidecars-static` inject nothing and now has it inject none of the three keys that the
line names; and the list of amendments at the head of the plugin record.

Left to later commits, each named:

- the status of this ADR where another document states it: the rows of ADR-041 at
  `00:779` and `08:1175`; the lines that are to name it as accepted for S2b, `01:383`,
  `03:629`, `05:845`, `06:805` and community:164; the row of ADR-041 in plugin record
  §18; and the closing of item 25 of `02` §6 (`02:483`). Each waits for the commit that
  records the three runs of decision 38 and sets this ADR accepted (decision 53). Until
  then each names an ADR that is not accepted, which is the case;
- the rows of `remote/` in the home table and the exception to "each file with mode
  0600", in ADR-047 decisions 13 and 14, with the record of the owner's answers on the
  S2b part of ADR-047 (decision 44);
- the form of the command that renews the kernel's pair, with the S2b part of ADR-061,
  which names no such command at this commit; it blocks group 3 (decisions 39 and 43).
  `00:413` says what the command does and gives it no name;
- the count of the launch keys, which decision 49 raises by one more, in `00:212`,
  `00:250`, `03:63`, `07:563`, `07:1367`, `08:86`, plugin record §5, row 44 of plugin
  record §15 and ADR-059 decision 35, and the line of `dist/dist.yaml`, with the commit
  that adds the key to the launch definition, where the key gets its name. ADR-063
  leaves the same lines to the commit of its decision 57. Until then these lines count
  the launch definition as it stands, and `00:246` and `07:564` mark both keys "from
  S2b";
- the catalogue rows of `sidecars`, `00:219` and the row of plugin record §5, which
  state `Endpoint(name)` alone, with the S2b part of ADR-047, which fixes the definition
  beyond the report (decision 36);
- a dated note at ADR-063 decision 55 on the form of the kernel's certificate, only if
  the first run of decision 38 changes the form of decision 20, with the revised
  proposal that the owner then answers;
- the row of the gRPC runtime of the Python SDK in the licence record (licence:68), with
  the commit that first uses it (decision 34).

Not edited. `08:477` and the three other S2b cells of its matrix row stand under
decision 42. `03:72` stands: decision 45 gives the proxy no `dialer`. `07:1236-1243`
stays a sketch (decision 51). `03:489`, community:160-161 and `08:894` restate rows 2
and 3 of the table of `07` §5 as they stood and hold nothing that an answer changes. The
words "to 14" of ADR-063 decision 57, the heading "one named exception" of ADR-062
decision 22 and the sentences of the S2b parts of ADR-047 and ADR-061 that cite this ADR
as proposed stand as text of their date. The sections "Decision", "Consequences", "Edits
on acceptance" and "Questions for the owner" of this ADR keep the text of the proposal,
with each question marked answered. The ADR table of `08` is not edited. The community
record and the licence record are not edited: the one line of each that an answer
touches is in the list above.

## Runs of decision 38, recorded 2026-11-27

Note of 2026-11-27. The three runs that decision 53 puts before acceptance were made on
that date, as throwaway runs on the tree of commit `3dc2c41`. They committed nothing, and
every container, key and file that they made was removed. This section is the record
that decision 53 asks for: the versions, the command and the result of each row. A row
"holds" when the run showed what this ADR writes, "fails" when it showed otherwise, and
is "not run" where the host could not make it. Nothing is inferred for a row that was
not run.

**The ADR is not accepted by this record.** The certificate form of decision 20 holds,
and the fallback is not needed. Three rows fail, each on one sentence: the fourth bullet
of decision 21, and the third and the fourth bullet of decision 31. Two rows of the
third run were not run. By decision 53 a result that changes a decision comes back to
the owner, so the status stays "answers recorded", and questions Q15 to Q19 below go to
the owner, each with the lines that an option edits. Question Q20 is not from a run: it
is the point that the record of ADR-034 leaves for this ADR. Question Q21 is not from a
run either: it is a difference between decisions 28 and 45 and the owner's answer on the
S2b part of ADR-044 (its decision 45), which no record of that date named. Decisions 40
to 53 stand as the owner gave them, except where a question below names one.

### Versions

- Go `go1.26.8` on linux/amd64, with the `crypto/tls` of its standard library,
  `google.golang.org/grpc` v1.82.1 at the hash that ADR-063 records, and
  `google.golang.org/protobuf` v1.36.11.
- CPython 3.12.16 on Debian 13 with glibc 2.41, x86-64, from the image
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`.
- `grpcio` 1.85.4, `protobuf` 7.36.2 and `typing-extensions` 4.16.0, installed with `pip
  --require-hashes` against the three SHA-256 values that ADR-063 records.
- Docker Engine 29.10.0, rootful, with no remapped user namespace, on the overlay
  filesystem and under the AppArmor profile `docker-default`; Docker Compose v5.8.0;
  systemd 259. The host is Ubuntu 26.04.1 on Linux 7.0.0-43. Its site user is
  `1000:1000`; the home is of mode 0700, and `remote/kernel/*.pem` and the pin are of
  mode 0600.
- The host holds no Podman and no other second runtime, and it does not enforce SELinux.

Two throwaway programs were written for the runs and are in no commit. `probe` is a Go
program on the standard library. `probe gen` makes a home with the pairs of decision 20
(ECDSA P-256, `x509.CreateCertificate`, a serial of 128 random bits, `NotAfter`
9999-12-31T23:59:59Z, one URI name, a PKCS#8 key) and a directory of certificates that
decision 21 has to refuse. `probe dial` dials with TLS 1.3 as its lowest version and no
chain: its `VerifyConnection` accepts the peer only when the presented certificate
equals the pin and its URI name is `aiops://plugin/<id>`. `serve_tls.py` is a `grpcio`
server with `grpc.ssl_server_credentials(((key, cert),), root_certificates=kernel.pem,
require_client_auth=True)`, whose `Hello` handler compares `x509_pem_cert` of the auth
context with `kernel.pem`. `<home>` below is the throwaway home, and `<id>` is
`aiops-d38-echo`.

### Run 1: the certificate form (decisions 20 and 21)

The server of every row: `docker run -d --user 12345:1000 -v
<home>/remote/instances/<id>:/run/aiops/credentials:ro -e
AIOPS_REMOTE_LISTEN=0.0.0.0:50051 -e AIOPS_REMOTE_CREDENTIALS=/run/aiops/credentials
python@sha256:1910... python -I serve_tls.py`.

| Row | What was run | Command | Result | Observed |
|---|---|---|---|---|
| R1-A1 | The kernel in Go dials `serve()` with the certificate form of decision 20 as written: the kernel's certificate self-signed, not a certificate authority (critical), key usage digital signature alone, extended usage client authentication, and given to `grpcio` as its only root. Both sides authenticated | `probe gen -home <home> -rogue <dir> -id <id>`, then `probe dial -addr <address of the container>:50051 -key remote/kernel/key.pem -cert remote/kernel/cert.pem -pin remote/pins/<id>/cert.pem` | holds | Go: code `OK`, the reply received, TLS 1.3 with `TLS_AES_128_GCM_SHA256`, and the instance's certificate equal to the pin, with the URI name `aiops://plugin/aiops-d38-echo`. `serve()`: the presented fingerprint equal to that of `kernel.pem`; the auth context held `transport_security_type` `ssl`, the common name `aiops-kernel`, the URI `aiops://kernel` and `ssl_tls_version` `TLSv1.3`. `grpcio` 1.85.4 accepts a certificate that is not a certificate authority and has no certificate-signing usage as its own trust root. OpenSSL 3.5.5 printed the form: version 3, key usage critical, basic constraints critical with `CA:FALSE`, not after 9999-12-31 23:59:59 GMT. Go marks the key usage critical, and the table of decision 20 does not say. The row was repeated after the refusals below, with the same result |
| R1-A2 | A dialler with a certificate signed by the kernel's key, in two variants: the subject `mallory`, and the subject `aiops-kernel`, equal to the issuer | `probe dial` with each of those pairs; the server ran with `GRPC_VERBOSITY=DEBUG GRPC_TRACE=handshaker,tsi` | holds | Both were refused inside the TLS of `grpcio`, before any code of the SDK ran: no `Hello` reached the handler, and the library wrote `CERTIFICATE_VERIFY_FAILED: unable to get local issuer certificate`. The Go dialler got `Unavailable` with `error reading server preface: EOF`: its own handshake had completed, and it saw no alert and no reason. In the form as written no key of the site mints an identity by the form itself, as decision 20 and ADR-063 decision 55 say |
| R1-A4 | The other peers of decision 21 against `serve()`: another self-signed certificate of the same form, no client certificate, and plaintext | `probe dial` with the other self-signed pair; `probe dial -mode nocert`; `probe dial -mode plaintext` | holds | All three were refused by `grpcio` before any code of the SDK: `CERTIFICATE_VERIFY_FAILED: unable to get local issuer certificate`, `PEER_DID_NOT_RETURN_A_CERTIFICATE` and `WRONG_VERSION_NUMBER`. Go saw `Unavailable` with `error reading server preface: EOF` each time |
| R1-A7 | The kernel side refuses an instance by exact comparison on the Go standard library, with no chain (decision 21, first bullet): the pin is another certificate; the pin is right and the row is another plugin id | `probe dial ... -pin <the other self-signed certificate>`; `probe dial ... -pin <the right pin> -id some-other-plugin` | holds | Go: `Unavailable`, with `presented certificate is not the pin` and with `URI name is not aiops://plugin/some-other-plugin`. No `Hello` reached `serve()`, which logged `SSLV3_ALERT_BAD_CERTIFICATE` for both. The Go side accepted the instance's certificate, which is not a certificate authority, has the extended usage server authentication and expires in 9999, with no chain and no host name check |
| R1-LOG | Decision 21, fourth bullet, "the refusing side logs the fingerprint it saw", for `serve()` where the TLS of `grpcio` makes the refusal | The same server with no `GRPC_*` variable; the refused dials of R1-A2 and R1-A4; the log of the container | fails | On every refusal of R1-A2 and R1-A4 no Python code ran, so the SDK never saw the presented certificate. At the default verbosity the library wrote one line per refusal, with a reason and no fingerprint. In the form as written every dialler that `serve()` refuses is refused at that layer. Whether another interface of `grpcio` hands a refused certificate to Python was not tested. The success line of decision 21 works: `x509_pem_cert` is in the auth context of each call |
| R1-FB | The fallback of decision 20, run for the record: the kernel's certificate a certificate authority with a path length of 0, and its key usage with certificate signing | `probe gen -ca`, the same server and the same nine dials | holds | It behaves as decision 20 describes it. The kernel's pair: `OK` at TLS 1.3. Both certificates signed by the kernel's key completed the TLS handshake and were refused by the comparison in the `Hello` handler: Go got `Unauthenticated`, and `serve()` logged the refusal with the fingerprint it saw. Another self-signed certificate authority of the same form, no certificate and plaintext were refused as in R1-A4. The form as written was not refused, so the fallback is not needed |

### Run 2: the thread model (decision 31)

`threads.py` is a `grpcio` server of the synchronous interface on the same interpreter
and packages, with a client channel of `grpcio` in the same process over the loopback
address. It ran as `docker run --rm --network none --user 12345:1000 ... python -I
threads.py`. It is sized as decision 31 with 4 calls in place of 32: a
`ThreadPoolExecutor` of 6 workers, which counts the tasks that run and that wait, and
`maximum_concurrent_rpcs=6`. Its handlers are `Session`, a stream in both directions
that answers a ping and a deactivate; `Block`, a unary call that waits on an event; and
`Stream`, a server stream that yields one item and waits.

| Row | What was run | Result | Observed |
|---|---|---|---|
| R2-SESSION | An open `Session` stream holds one thread of the pool for as long as it is open, and a streamed call one for the whole of its stream | holds | Idle: no task and no thread. One `Session` open and a ping answered: one task running. A second ping 1 s later: still one task, on the same thread, so reading the requests of the stream takes no second thread. One streamed call with its stream open: a second thread, until its handler returned. Each unary call: one thread. After the release and the close of the client: none running |
| R2-FULL | What a full pool answers, and that the session, the liveness check and `Deactivate` still work (decisions 31 and 37) | holds | With 6 running and the limit at 6, the next call got `RESOURCE_EXHAUSTED` with the details `Concurrent RPC limit exceeded!` and empty trailing metadata, so no `aiops-reason`, after about 1 ms, and its handler did not run. The open `Session` answered the ping and the deactivate with the pool full. After the handlers returned the next call was `OK`. Control: with no `maximum_concurrent_rpcs` a third call on a pool of 2 waited in the queue and ended `DEADLINE_EXCEEDED` at its deadline of 1 s. The refusal comes from the transport's limit, as decision 31 sets it, and not from the pool |
| R2-PRE | "The transport makes that refusal before any code of the SDK runs" (decision 31, fourth bullet) | fails | A `grpc.ServerInterceptor` in the same server recorded each call of `intercept_service`. For each refused call the interceptor ran first, on the one thread of the server that accepts every call, and only then was the call rejected: in `grpc/_server.py` of the wheel, lines 1082-1113, `_handle_call` looks the method handler up, which runs the interceptors, before it tests the limit. No handler ran and nothing was put on the pool, and the refusal carried no trailing metadata. The sentence is therefore true only where `serve()` installs no interceptor |
| R2-SIZE | The sizes of decision 31, third bullet: "serves N calls at once", and two threads more kept for the `Session` and for a reconnect that overlaps it | fails | The limit is one counter over sessions and calls together. With one `Session` open, call N+1, the fifth, was accepted and ran, 6 of 6. With the pool then full, a second `Session`, the overlapping reconnect, was refused with `RESOURCE_EXHAUSTED`. With two sessions open the fifth call was refused, as decision 31 intends. With one session the instance therefore serves N+1 calls, and the room for a reconnect is not reserved: calls can take it. Nothing in the limit of `grpcio` can reserve it; a count of calls kept by `serve()` would |
| R2-CANCEL | A call that the kernel cancels keeps its thread until the method returns (decision 31, sixth bullet) | holds | The client saw `CANCELLED` at once. The pool still had 6 running, and the next call was still refused with `RESOURCE_EXHAUSTED`: the count of the transport falls only when the handler has returned. A method that outlives its deadline or its cancellation keeps one thread and one unit of the limit until it returns |

### Run 3: the modes (decision 24, question Q5 (a))

`modes.py` prints the user, the group and the groups of its process, reads and lists
the bound directory, tries to write into it and tries each other path of the home.

| Row | What was run | Command | Result | Observed |
|---|---|---|---|---|
| R3-DOCKER | Rootful Docker with a given user: the directory of mode 0750, the three files of mode 0640, owner and group the site user's; the instance with a user id that is neither the site user's nor 0 and the site user's group as its only group; that one directory bound read-only | `docker run --rm --network none --user 12345:1000 -v <home>/remote/instances/<id>:/run/aiops/credentials:ro python@sha256:1910... python -I modes.py`; the same with `--user 12345:12345` | holds | User 12345, group 1000, groups 1000 alone. `key.pem`, `cert.pem` and `kernel.pem` were read and the directory listed. Opening `key.pem` for writing: `Permission denied`; creating a file: `Read-only file system`. `remote/kernel/`, `remote/pins/`, the home and `run/reload.sock`, by their paths on the host: no such file, since nothing else is bound. With the group 12345: `Permission denied` on the directory and on the key, so the group is what reaches the files. In run 1 `grpcio` as `12345:1000` loaded the key of mode 0640 through the group and served TLS with it |
| R3-COMPOSE | The same on the compose target | `docker compose -f compose.yaml up`, with a service of `user: "12345:1000"`, `network_mode: none` and one bind of the directory, read-only; then `docker compose down --volumes` | holds | As R3-DOCKER: user 12345, group 1000, groups 1000; the three files read; the write refused; every other path of the home absent |
| R3-SYSTEMD | The same on the systemd target, where the unit runs the image through the container runtime of the host (ADR-063 decision 25) | `systemd-run --user --wait --collect --pipe --quiet docker run --rm --network none --user 12345:1000 -v <home>/remote/instances/<id>:/run/aiops/credentials:ro ... modes.py` | holds | The unit exited 0, with the output of R3-DOCKER. The limits of this row: it was a transient unit of the user's service manager. It was not a unit of the system, which the host could not run without the rights of root, not a unit rendered from the template, which does not exist yet, and not a systemd unit over Podman |
| R3-HOST | "On the host the 0700 home keeps every other user out of the directory, whatever their group" (decision 24), and the three paths of decision 37 that the instance's user must fail to open | A copy of the home under a parent of mode 0755, the parent bound whole; a live Unix socket of mode 0600 at `run/reload.sock`; `docker run` as `12345:1000`, as `12345:12345` and, as the control, as `1000:1000`: list the home, read the instance's key through the home, read `remote/kernel/key.pem`, list `remote/pins`, connect to the socket | holds | As `12345:1000` and as `12345:12345`: the parent listed, then `Permission denied` on the home, on the instance's key through the home, on `remote/kernel/key.pem`, on `remote/pins` and on the connect to the socket. The control as `1000:1000` read all of them and connected. On rootful Docker with no user namespace the user 12345 of the container is the user 12345 in the permission check of the host. No second login user of the host was used |
| R3-PODMAN | Rootless with the user kept, the second mapping of ADR-047 decision 14 (rootless Podman with `--userns=keep-id`), on the compose target and on the systemd target | None | not run | The host holds no Podman, and its Docker is rootful alone. Nothing is known from these runs about whether a user that is neither the site user nor 0, inside a user namespace that keeps the site user's id, has the site user's group on the bound files |
| R3-SELINUX | The binds with SELinux labels where the host enforces them | None | not run | The host does not enforce SELinux. The read-only bind and the read through the group worked under the AppArmor profile `docker-default`, which says nothing of a label of SELinux (the `z` option of ADR-047 decision 14) |

### What the results touch

- **Decision 20 and ADR-063 decision 55, the identity: no change.** `grpcio` 1.85.4
  accepts the kernel's certificate in the form as written as its own root, and refuses
  a certificate signed by the kernel's key inside TLS. The fallback is not needed, the
  owner is not asked about the form, and ADR-063 decision 55 gains no note.
- **Decision 21, fourth bullet,** does not hold for `serve()` as written (R1-LOG): a
  dialler that the TLS of `grpcio` refuses is refused where no code of the SDK runs.
  Question Q15. The same refusal reaches the kernel as `Unavailable` with no reason, so
  under decisions 10 and 18 the kernel acts on the code alone.
- **Decision 31, fourth bullet,** holds only where `serve()` installs no server
  interceptor (R2-PRE). Question Q16. The code and the empty trailers are as written,
  and no message changes.
- **Decision 31, third bullet,** does not hold as written (R2-SIZE): the two threads
  more are not kept for sessions. Question Q17. By decision 38 this is a revision of the
  sizes and of the answer of decision 31, and no message changes.
- **Decision 24 and decision 44** hold on rootful Docker with a given user, on the
  compose target and through a transient systemd unit, and Q5 is not asked again for
  that mapping. They are not determined for rootless with the user kept or under
  SELinux. The record of the owner's answers on the S2b part of ADR-047 gives the same
  directory other modes (its decision 43), and row 10 of its decision 39 holds under
  those. Questions Q18 and Q19.
- `07:1211` restates of decision 31 only that `serve()` is synchronous and runs calls on
  a pool of threads, and no option below edits it.

### Questions for the owner after the runs

Each question gives its options, the recommended one, and why. The ADR is accepted when
Q15 to Q21 are answered and the rows that the answer to Q19 requires are recorded.

**Q15. What does `serve()` log when the TLS of `grpcio` refuses a dialler?** Decision
21, fourth bullet: "the refusing side logs the fingerprint it saw". R1-LOG: in the form
as written every dialler that `serve()` refuses is refused inside the TLS of the
library, which logs a reason and no fingerprint.
- (a) The clause is revised for `serve()`. A side logs the fingerprint it saw where its
  own comparison makes the refusal: the kernel side and `sdk/remotehost` always, and
  `serve()` in its comparison of decision 21. Where the TLS of `grpcio` refuses the
  dialler first, the line of the library is the record: it holds the reason and no
  fingerprint. The refusal itself is unchanged. It edits the fourth bullet of decision
  21 and the case of decision 37 that reads that log, and no line of
  `docs/architecture/`.
- (b) The kernel's certificate takes the fallback form of decision 20, so that a
  certificate signed by the kernel's key reaches the comparison of `serve()` and its
  fingerprint is logged (R1-FB). "No key of the site can mint an identity" then holds by
  the comparison and no longer by the form, which changes the words of ADR-063 decision
  55. Another self-signed certificate, no certificate and plaintext are still refused
  inside TLS with no fingerprint.
- (c) A further run looks for an interface of `grpcio` that hands a refused certificate
  to Python, before acceptance. None was tested, and none is known to exist.
- Recommended: (a). The form as written holds and every refusal is made; only the log
  of one side differs. (b) weakens the form for one of four cases, and (c) delays the
  ADR for a log line.
- **Answered 2026-11-28: (a)**, decision 54.

**Q16. Does `serve()` install a server interceptor?** Decision 31, fourth bullet: "The
transport makes that refusal before any code of the SDK runs". R2-PRE: on `grpcio`
1.85.4 an interceptor runs before the limit is tested, on the one thread that accepts
every call.
- (a) `serve()` installs no server interceptor. The comparison of decision 21 and the
  bounds of decision 19 are made in the handlers that the SDK generates, as run 1 made
  the comparison in the `Hello` handler. The sentence then holds as written, and the
  bullet gains that condition.
- (b) `serve()` may install interceptors, and the sentence is revised: for a call that
  is then refused, the interceptors of the SDK run first, on the thread that accepts
  every call, and must not block. The code and the empty trailers stay as written.
- Recommended: (a). It keeps the sentence that the owner accepted and keeps code of the
  SDK off the one accepting thread. No message changes under either option.
- **Answered 2026-11-28: (a)**, decision 55.

**Q17. How are the sizes of decision 31 held?** Decision 31, third bullet: `serve()`
serves N calls at once, and the pool and the transport's limit hold two more, for the
`Session` and for a reconnect that overlaps it. R2-SIZE: the limit is one counter, so
with one session open N+1 calls are served, and a reconnecting session, with its
`Hello`, is then refused with `RESOURCE_EXHAUSTED`.
- (a) `serve()` counts the calls itself. The pool and the transport's limit stay at N+2,
  and `serve()` refuses the call that would be number N+1 with `RESOURCE_EXHAUSTED` and
  no `aiops-reason`, so the kernel still acts on the code alone (decision 10). The two
  units more are then kept for sessions. That refusal is code of the SDK, where the
  fourth bullet has the transport make it; with Q16 (a) the count is kept in the
  generated handlers. Whether the count keeps the two units free under load was not
  run, and is run before group 4 merges.
- (b) The text says what the transport does. The N+2 units are shared by sessions and
  calls: with one session open the instance serves N+1 calls, and a reconnect that
  finds the instance full is refused and returns inside the reconnect budget of
  decision 18. `serve()` gains no code.
- Recommended: (a). It gives what the bullet states, N calls and room for the reconnect.
  R2-CANCEL shows why the room matters: a cancelled call keeps its unit until its method
  returns, so after a lost session a full instance would refuse the session that
  replaces it for as long as its methods run. No message changes under either option.
- **Answered 2026-11-28: (a)**, decision 56.

**Q18. Which modes does the directory of an instance have?** Two answers of 2026-11-27
differ. Decision 44 (Q5 (a)): the directory of mode 0750, its files of mode 0640, and
the instance with the site user's group as its only group. ADR-047 decision 43 (its Q9
(a)): the directory of mode 0755, its files of mode 0644, and the unit's user
`65532:65532`, with no group of the host. Each ADR has the other take its answer. Run 3
holds under the first on rootful Docker, and row 10 of ADR-047 decision 39 holds under
the second on the same runtime.
- (a) ADR-047 decision 43 holds. Decisions 24 and 44 are revised to it. The key is
  readable by every user by its mode, and on the host the home and the three
  directories of mode 0700 above it are the guard, which `aiopsctl` checks and sets at
  every install of remote code and every `plugin start`. Third-party code holds no
  group of the host. The cost is the one that ADR-047 decision 43 states: a copy that
  keeps the modes and lands outside a closed directory exposes the key.
- (b) Decision 44 holds. ADR-047 decision 43, the note at its decision 14 and the user
  of its decision 30 are revised: the second number of the unit's user is the site
  user's group. The key is readable by one group. By the text of ADR-047 question Q9 it
  fails under a rootless runtime, which was not run (R3-PODMAN), and the instance holds
  the site user's group on the host for as long as it runs.
- Recommended: (a). The modes of the files of the home are ADR-047's (its decisions 13
  and 14), and ADR-063 decision 34 gives that part the credentials as rows of the home
  with the one directory a unit binds. Its option needs nothing of the user mapping and
  gives third-party code no group of the host. Either option was run on rootful Docker
  alone.
- **Answered 2026-11-28: (a)**, decision 57.

**Q19. The two rows of run 3 that were not run.** Decision 53 has the modes run "under
each user mapping" before acceptance. R3-PODMAN and R3-SELINUX were not run: the host
has neither. With Q18 (a) the question of the group falls away, and what is not run is
whether the unit's user reads the bound directory under a rootless runtime and under a
label of SELinux.
- (a) Both rows are run before acceptance, on a host that has rootless Podman and on
  one that enforces SELinux, which the owner provides. Decision 53 stands as answered.
- (b) The ADR is accepted on the mapping that was run. At S2b a unit is supported on a
  rootful runtime with a given user alone; `plugin start` refuses a runtime that
  reports a rootless mode or a remapped user namespace, and the two rows are run before
  the step that lifts that refusal. This narrows ADR-047 decision 14 for the units of
  remote code and changes decision 53, so it needs the owner's word (ADR-063 decision
  33).
- Recommended: (a). It is what the owner answered in Q14, and the ADR waits for Q15 to
  Q18 in any case. (b) is the way if no such host can be had.
- **Answered 2026-11-28: (a), in a throwaway virtual machine and on no host of the
  owner**, decision 58.

**Q20. What does `UpdateConfig` carry?** This is not a result of a run. Decisions 8, 16
and 31 have `UpdateConfig` carry what the loader's event carries: the committed config
with every reference left out and the changed leaves as `paths`, which the instance
merges. The owner's answer on the S2b part of ADR-034 (its decision 21, 2026-11-27) has
the proxy hold the committed config through a hand-off, with each reference resolved
again at that commit, and forward it whole; the proxy does not hear the loader's event.
The two cannot both be built as written.
- (a) ADR-034 decision 21 holds. `UpdateConfig` carries the committed config whole, in
  the form in which `Activate` carries the config, and the instance replaces the config
  of its activation with it. Decisions 8, 16 and 31 are revised: the field `paths` and
  the merge at `paths` leave, or `paths` stays as a hint that the revision words. The
  dated note at ADR-034 G13 point 10 on `UpdateConfig` stands.
- (b) Decisions 8, 16 and 31 hold as written, and the proxy listens to the loader's
  event. That reverses ADR-034 decision 21, which the owner gave on the same date, and
  ADR-034 is asked again.
- Recommended: (a). ADR-034 decision 21 answers a question that set both ways out, and
  this ADR put the payload to the owner in no question. Blocks: the update message, in
  group 2.
- **Answered 2026-11-28: (a)**, decision 59.

**Q21. Which package holds the Unix dial of the remote protocol?** This is not a result
of a run. Two texts whose questions the owner answered on 2026-11-27 differ, and no
record of that date named the difference. Decision 28 has the kernel-side package of
`sdk/remote` export two dial functions, the TLS dial and the Unix dial, and has the
check runner in the operations plugin call the Unix dial. Decision 45 (Q6 (a)) gives
`aiops/operations` a named entry for that dial on the list of ADR-062 decision 14; the
note of 2026-11-27 at ADR-062 decision 14, the T0 row of `07` §8.1 (`07:1405`) and
harness:58 were edited to that answer and name the entry. ADR-044 decision 45 (its Q19
(a)) says: "The kernel side of the protocol holds no Unix dial". There the Unix dial is
code of `internal/remotesuite` alone, which the import check and the builder refuse in
every server graph, the kernel-side package serves a connection that its caller made
(ADR-044 decision 32), and the suite binary alone dials the socket (ADR-044 decision
33). The note of 2026-11-27 at ADR-063 decision 9 follows that answer. Question Q19 of
ADR-044 says that this ADR "is worded to this answer". Decision 28 is not, and question
Q6 asked how the proxy dials under the dial rule, not which package holds the Unix
dial. The two cannot both be built as written.
- (a) ADR-044 decision 45 holds. Decision 28 is revised: the kernel-side package
  exports the TLS dial and no Unix dial, and the check runner brings its own connection
  from `internal/remotesuite`. That package is no plugin, and by ADR-044 decision 33
  the operations plugin makes no dial of the protocol, so the second named entry of
  decision 45, `aiops/operations` for the Unix dial, leaves; `aiops/remote` keeps its
  entry for the TLS dial. The words on that second entry leave the note at ADR-062
  decision 14, the T0 row of `07` §8.1 and harness:58, which then name two entries
  where they name three. Decision 27 and the first row of its table stand: one Unix
  socket, opened by the check runner alone.
- (b) Decisions 28 and 45 hold as written. ADR-044 decision 45 is reversed to option
  (b) of its question Q19: the kernel-side package holds the Unix dial, every server
  that links the proxy links it, and what keeps a row from it is that the proxy never
  calls it, held by a check over call sites. The fence of ADR-044 decision 32 and the
  note at ADR-063 decision 9 are revised, and the S2b part of ADR-044, accepted on
  2026-11-27, is asked again. The note at ADR-062 decision 14, the T0 row of `07` §8.1
  and harness:58 stand.
- Recommended: (a). Question Q19 of ADR-044 set both places out and the owner chose
  one; this ADR put the place of the Unix dial to the owner in no question. With (a)
  ADR-063 decision 23 holds by what a server links and not by what its code leaves
  uncalled. Blocks: the dial functions of the kernel side of the protocol, in group 2,
  and the dial of the suite binary.
- **Answered 2026-11-28: (a)**, decision 60.

**Also open, and no question of this ADR.** Decision 27 gives `plugin verify` the Unix
socket with no network, and the owner's answer to question Q15 of the S2b part of
ADR-061 (its decision 65) gives it mutual TLS as a unit. ADR-061 puts that difference to
the owner (its question Q17), and the row of decision 27 follows the answer. The form of
the command that renews the kernel's pair (decision 43) is in no text yet: the S2b part
of ADR-061 names it as an addition that blocks group 3. The endpoint table of ADR-047
decision 29 holds no attempt value and does not name `plugin enable` as a writer, which
decision 42 needs of it; the revision of that part takes both.

Note of 2026-11-28: the owner answered questions Q17 and Q18 of the S2b part of ADR-061
on that date. The section "Owner answers of 2026-11-28" says where the row of decision
27 and the two other points of this paragraph stand.

Note of 2026-11-28, with the owner's second answers of that date: the three points of
the paragraph are answered, and the section "Second owner answers of 2026-11-28" says
where each is recorded. The row of decision 27 is revised by decision 64.

### Edits made with this record, and left

Made: the status of this ADR; a note at decision 38 that points here; and this section.
The row of this ADR in the ADR table of `08` §3 says that the answers and the runs are
recorded and that the ADR waits for the owner, and its row in `00` §9 stays as it is
(decision 53). No other line is edited: an option that the owner has not chosen edits
nothing.

Added on 2026-11-27, after the records of that date were read against each other:
question Q21, the range of the questions where the status and this section name it, and
a dated note at ADR-044 decision 45 that points to the question. No line of decision 28
or 45, of ADR-062 decision 14, of `07` or of the harness record is edited for it.
Added with it: the dated note at decision 29 on the three kinds of definition that get
a generated module, which the record of the owner's answers on the S2b part of ADR-048
left to this ADR.

Left, each to the commit that records the owner's answers to Q15 to Q21: the revised
text of decisions 8, 16, 21, 24, 28, 31, 44 and 45 as the answers have it; the note at
ADR-062 decision 14, the T0 row of `07` §8.1 and harness:58, as the answer to Q21 has
them; `07:1211`, which restates decisions 25, 26 and 31, read again against the
revision; and every line that the section "Owner answers of 2026-11-27" leaves to the
commit that sets this ADR accepted.

## Owner answers of 2026-11-28

The project owner answered questions Q15 to Q21 of the section "Questions for the owner
after the runs" on 2026-11-28, each with its recommended option, and Q19 with the place
of its runs named (decision 58). Each decision below names the question it answers.
Text of 2026-11-27 is not rewritten: a decision that an answer revises keeps its words
and gains a note of 2026-11-28 that names the decision here, and where the two differ
the decision here holds. The answers do not accept this ADR. It is accepted after the
two rows of decision 58 are recorded and this record has been read against the records
of the same date on the S2b parts of ADR-047 and ADR-061, and until then its status is
"answers recorded".

54. **A side logs the fingerprint it saw where its own comparison makes the refusal**
    (Q15 (a)). The clause "the refusing side logs the fingerprint it saw" of decision
    21 is revised for `serve()`. The kernel side and `sdk/remotehost` log the
    fingerprint always, and `serve()` logs it in its comparison of decision 21. Where
    the TLS of `grpcio` refuses the dialler first, the line of the library is the
    record: it holds the reason and no fingerprint (R1-LOG). The refusal itself is
    unchanged, and so are the certificate form of decision 20 and the two log lines of
    a successful connection. The clause stands in the third bullet of decision 21,
    which the record of the runs and question Q15 cite as the fourth; that bullet
    gains the note. The case of decision 37 that reads the log of a refusal is read
    with this decision, by the note at decision 37. No line of `docs/architecture/` is
    edited.

55. **`serve()` installs no server interceptor** (Q16 (a)). The comparison of decision
    21 and the bounds of decision 19 are made in the handlers that the SDK generates,
    as the first run made the comparison in the `Hello` handler. The sentence "The
    transport makes that refusal before any code of the SDK runs" of decision 31 then
    holds as written, and its bullet gains the condition by a note. No code of the SDK
    runs on the one thread that accepts every call (R2-PRE). No message changes.

56. **`serve()` counts the calls itself** (Q17 (a)). The pool and the transport's limit
    stay at N+2, where N is the number of calls that `serve()` serves at once, 32
    unless it is given another. `serve()` refuses the call that would be number N+1
    with `RESOURCE_EXHAUSTED` and no `aiops-reason`, so the kernel still acts on the
    code alone (decision 10). The two units more are then kept for sessions: the
    `Session` stream and a reconnect that overlaps it. That refusal is code of the
    SDK, where the fourth bullet of decision 31 has the transport make it, and by
    decision 55 the count is kept in the generated handlers. Whether the count keeps
    the two units free under load was not run; it is run before group 4 merges. The
    third and the fourth bullet of decision 31 gain a note. No message changes. Note of
    2026-11-28, after the runs of that date: the count was run under load. It holds N
    calls, and the two units are kept against calls that run. They are not kept
    against calls that are being refused (row L-BURST-RECONNECT of the section "Runs
    after the answers of 2026-11-28"), so the sentence on the two units is question Q22
    of that section, and this decision is not revised until the owner answers. Note of
    2026-11-28, with the owner's second answers of that date (decision 61): the owner
    answered Q22 with (a). This decision stands, and the sentence "The two units more
    are then kept for sessions: the `Session` stream and a reconnect that overlaps it"
    reads: the two units more are kept, against calls that run, for the `Session`
    stream and a reconnect that overlaps it. A reconnect that meets calls being
    refused may get `RESOURCE_EXHAUSTED`, which is a dial that got no session, and the
    proxy dials again inside the reconnect budget of decision 18.

57. **The directory of an instance has the modes of ADR-047 decision 43** (Q18 (a),
    which is also question Q15 of the S2b part of ADR-047). ADR-047 decision 43 holds,
    and decisions 24 and 44 are revised to it.
    - `remote/instances/<plugin id>/` is of mode 0755 and its three files are of mode
      0644. The unit's user is the pair `65532:65532` of ADR-047 decision 30. Its
      second number is not the group of the site user, and third-party code holds no
      group of the host.
    - The key is readable by every user by its mode. On the host the guard is the home
      and the three directories of mode 0700 above the directory of the instance,
      `remote/`, `remote/instances/` and `remote/instances/<owner>/`, which `aiopsctl`
      checks and sets at every install of remote code and every `plugin start`
      (ADR-047 decision 30).
    - The cost is the one that ADR-047 decision 43 states: a copy that keeps the modes
      and lands outside a closed directory exposes the key.
    - Where this ADR names the modes of decision 24, in decisions 23, 37 and 38, in the
      row of ADR-047 in decision 39 and in the section "Edits on acceptance", it means
      these modes. The consequence "one directory whose mode is not 0700 and three
      files whose mode is not 0600" stands.
    - The third run of decision 38 stands as the record of the modes it ran, 0750 and
      0640 through the group. Row 10 of ADR-047 decision 39 is the run of the modes
      that hold, on rootful Docker.
    - No line of ADR-047 is edited with this record. The mark at its question Q15 is
      left to the record of the owner's answers of that date on its S2b part.
    - Note of 2026-11-28, after the runs of that date: the modes and the guard hold
      under rootless Podman and under SELinux enforcing (decision 58). The words
      "third-party code holds no group of the host" do not hold under rootless Podman
      with `--userns=keep-id`, where the runtime adds the site user's group to the
      instance. They are question Q23 of the section "Runs after the answers of
      2026-11-28", and they stand as written until the owner answers.
    - Note of 2026-11-28, with the owner's second answers of that date (decision 62):
      the owner answered Q23 with (a). The words "third-party code holds no group of
      the host" of the first bullet read "the unit names no group of the host". A
      runtime that keeps the user adds the site user's group to the process of the
      instance, and that group reaches no file through the one bind.

58. **Both rows of the third run that were not run are run before acceptance** (Q19
    (a)). Decision 53 stands as answered. R3-PODMAN, rootless Podman with
    `--userns=keep-id`, and R3-SELINUX, the binds under SELinux labels, are run as
    throwaway runs that commit nothing, and the versions, the command and the result
    of each are recorded in this ADR by a dated note before it is accepted.
    - Option (a) had the owner provide a host for each row. The owner provides none.
      The rows are run in a throwaway virtual machine, a Fedora cloud image with
      SELinux enforcing and rootless Podman, which is built for the run on the local
      machine and deleted after it.
    - With decision 57 the rows no longer ask whether a group reaches the files. They
      show whether the unit's user, `65532:65532`, reads the bound directory of modes
      0755 and 0644 under a rootless runtime that keeps the user, and under a label of
      SELinux.
    - A result that changes a decision comes back to the owner (decision 53). No
      result is recorded with these answers.
    - Note of 2026-11-28, after the runs of that date: the rows are recorded in the
      section "Runs after the answers of 2026-11-28", and both hold. Two results of
      the same runs come back to the owner, as questions Q22 and Q23 of that section.

59. **`UpdateConfig` carries the committed config whole** (Q20 (a)). ADR-034 decision
    21 holds. The proxy holds the committed config through the hand-off of that
    decision, with each reference resolved again at that commit, and forwards it whole;
    it does not hear the loader's event. `UpdateConfig` carries it in the form in which
    `Activate` carries the config, and the instance replaces the config of its
    activation with it. Decisions 8, 16 and 31 are revised, each by a note.
    - Decision 8: `UpdateConfig` has the fields `activation` 1 and `config` 2. Option
      (a) left to the revision whether the field `paths` leaves or stays as a hint. It
      leaves: the hand-off gives the proxy the committed config and no list of changed
      leaves (ADR-034, G13 points 13 and 16), so the proxy would compute a hint that
      nothing reads. Note of 2026-11-28: the option left this choice to the revision,
      and the record made it. It is put to the owner as question Q24 of the section
      "Runs after the answers of 2026-11-28"; until the answer the field leaves. Note
      of 2026-11-28, with the owner's second answers of that date (decision 63): the
      owner answered Q24 with (a). The field leaves, and no line of this decision
      changes.
    - Decision 16: the message no longer carries what the loader's event carries, and
      the instance merges nothing. The bound of 2 s stands, and so does what follows a
      `ConfigUpdated` with an error or none inside it: the kernel sends `Bye`, the
      proxy dials again, and the `Activate` of the new activation carries the committed
      config.
    - Decision 31: `serve()` replaces the config of the activation and calls
      `config_updated(config)` of each live contribution object, in the order of their
      registration; the method has no argument `paths`. `sdk/remotehost` commits the
      forwarded config, whole, on the fiber of the activation, which applies it through
      the hand-off of the plugin's own `Define` (ADR-034, G13 point 16).
    - The dated note at ADR-034 G13 point 10 on `UpdateConfig` stands. The item of
      ADR-034 that left this point to question Q20 gains a note that names this
      decision. `07` names `UpdateConfig` and no field of it, so no line of
      `docs/architecture/` is edited.

60. **The kernel side of the protocol exports the TLS dial and no Unix dial** (Q21
    (a)). ADR-044 decision 45 holds, and decision 28 is revised to it.
    - The package of the module `sdk/remote` exports one dial function, the TLS dial,
      and serves a connection that its caller made (ADR-044 decision 32). The check
      runner brings its own connection from `internal/remotesuite`, which alone holds
      the Unix dial and which the import check and the builder refuse in every server
      graph (ADR-044 decisions 33 and 45).
    - That package is no plugin, and the operations plugin makes no dial of the
      protocol. So the second named entry of decision 45, `aiops/operations` for the
      Unix dial, leaves, and `aiops/remote` keeps its entry for the TLS dial.
    - The dial rule then has two named entries where the answer of 2026-11-27 gave it
      three: the `net.DialUnix` of the operations plugin for the reload socket
      (ADR-062 decision 14), and the TLS dial of `aiops/remote`. ADR-062 decision 14
      gains a note of 2026-11-28, and the T0 row of `07` §8.1 (`07:1405`) and
      harness:58 name the two entries.
    - Decision 27 and the first row of its table stand: one Unix socket, opened by the
      check runner alone.
    - ADR-044 decision 45, whose note of 2026-11-27 put the difference to the owner,
      gains a note with the answer.

**Edits made with this record.** In this ADR: the status; the mark at each of Q15 to
Q21; the notes of 2026-11-28 at decisions 8, 16, 21, 24, 28, 31, 37, 38, 44 and 45, at
the head of the section "Owner answers of 2026-11-27" and after the paragraph "Also
open"; and this section. In other documents: the dated note at ADR-062 decision 14; the
T0 row of `07` §8.1, reworded in place with no line added or removed; harness:58,
amended and marked; the dated note at ADR-044 decision 45; and the note in the item of
ADR-034 that names question Q20 (decision 59). Two lines that state where this ADR
stands are brought to this record: its row in the ADR table of `08` §3, and the
sentence on it in the list of amendments at the head of the plugin record.

**The row of `plugin verify` in decision 27 is not revised with this record.** The
owner answered question Q17 of the S2b part of ADR-061 on 2026-11-28 with (a): its
decision 65 holds, and `plugin verify` reaches the container as a unit over mutual TLS.
Decision 27 here, ADR-044 decision 38 and the lines of ADR-020 that restate them are
then revised, and this ADR gains the dial of the check runner with a throwaway pair.
The answer has a condition, which is run first: that a process on the host reaches a
container on an internal network. If the run shows that the answer cannot be built as
worded, the point comes back to the owner and nothing is revised. Until that run the
row of decision 27, its case in decision 37 and the row of ADR-020 in decision 39
stand as text of their date.

Note of 2026-11-28, after the run of that condition: it is recorded in the S2b part of
ADR-061. On the network of ADR-047 decision 32 a process on the host does not reach the
container, so the answer cannot be built as worded. The point is back with the owner as
question Q24 of that part, and nothing is revised: the row of decision 27, its case in
decision 37 and the row of ADR-020 in decision 39 stand.

Note of 2026-11-28, with the owner's second answers of that date: the owner answered
that question with (a), a runner that is a second container on the unit's network.
Decision 64 records the answer for this ADR, and the row of decision 27, its case in
decision 37 and the row of ADR-020 in decision 39 each gain a note of that date.

Left to later commits, each named:

- the record of R3-PODMAN and R3-SELINUX, by a dated note in this ADR (decision 58);
- the revision of decision 27 for `plugin verify`, after the run of its condition, or
  the point back with the owner (the paragraph above);
- the commit that sets this ADR accepted, after both: the status, and every line that
  the section "Owner answers of 2026-11-27" leaves to it;
- the run of the count of decision 56 under load, before group 4 merges;
- the form of the command that renews the kernel's pair (decision 43), which is still
  in no text: an addition to the S2b part of ADR-061, which blocks group 3;
- the attempt value of a line of the endpoint table and `plugin enable` as its writer
  (decision 42), with the revision of ADR-047 decision 29. By the owner's answer of
  2026-11-28 to question Q18 of the S2b part of ADR-061, that decision also carries the
  rule on when `sidecars-static` reads the table again.

Not edited. The row of `serve()` in `07` §6 (`07:1211`) restates of decision 31 only
that `serve()` is synchronous and runs calls on a pool of threads, and stands. `00:412`
and `00:413` state no mode and no group, and stand. The note of 2026-11-27 at ADR-063
decision 9 follows ADR-044 decision 45, and stands. Questions Q5 and Q6 and decisions
44 and 45 keep the text of 2026-11-27, with the notes above. The lines of the S2b parts
of ADR-047 and ADR-061 that cite this ADR as not accepted stand: it is not accepted. An
option that the owner did not choose edits nothing.

Note of 2026-11-28, after the runs of that date: the section "Runs after the answers of
2026-11-28" holds the record of R3-PODMAN and R3-SELINUX and the run of the count of
decision 56 under load, the first and the fourth item of the list above. The second
item came back to the owner: the condition of ADR-061 decision 67 is not met on the
network of a unit, and the row of decision 27 is not revised. The fifth item is
proposed and not accepted: decision 70 of the S2b part of ADR-061, with its questions
Q20 and Q21. The sixth item is made by decision 53 of the S2b part of ADR-047, with a
note at its decision 29 and `plugin enable` in the row of the table of its decision
28; that part is proposed and not accepted. The third item is left. The ADR is not
accepted by that section, which says what it waits for.

Note of 2026-11-28, with the owner's second answers of that date: the second item is
made by decision 64. The fifth and the sixth are answered, each with (a), and recorded
in the S2b parts of ADR-061 and ADR-047. The third is still left, to the commit that
the status names.

## Runs after the answers of 2026-11-28

Note of 2026-11-28. Two throwaway runs were made on that date, after the owner's answers
of the same date, on the tree of commit `84c7deb`. They committed nothing, and every
machine, container, network, key and file that they made was removed. The first is the
record that decision 58 asks for: the two rows of the third run of decision 38 that
were not run, in a throwaway virtual machine. The second is the run that decision 56
leaves open: the count of `serve()` under load. A row "holds" when the run showed what
this ADR writes, "fails" when it showed otherwise, and nothing is inferred for what was
not run. The rows of the first run that bear on the systemd unit and on the network of
an instance are ADR-047's, and its S2b part records them in the section of the same
name. The run of the condition of ADR-061 decision 67 is recorded in that ADR.

**The ADR is not accepted by this record.** Both rows of decision 58 are recorded and
hold: under the modes of decision 57 the user of the unit reads the bound directory and
nothing else under rootless Podman, with the default mapping and with the user kept,
and under SELinux enforcing once the bind carries a label. The count of decision 56
holds N calls. Four points keep the ADR open, and each is the owner's (decision 53):

- the sentence of decision 56, "The two units more are then kept for sessions", does
  not hold against calls that are being refused (row L-BURST-RECONNECT): question Q22;
- the words "no group of the host" of decision 57 do not hold under rootless Podman
  with the user kept (rows R3-PODMAN-43 and R3-PODMAN-TARGETS): question Q23, which is
  also question Q22 of the S2b part of ADR-047;
- the field `paths` of `UpdateConfig`, which option (a) of question Q20 left to the
  revision and which decision 59 has leave: question Q24;
- the row of `plugin verify` in decision 27. The condition of ADR-061 decision 67 was
  run and is not met on the network of a unit, so the point is back with the owner as
  question Q24 of the S2b part of ADR-061, and nothing is revised here.

Note of 2026-11-28, with the owner's second answers of that date: the owner answered
the four points, each with (a). The section "Second owner answers of 2026-11-28"
records them as decisions 61 to 64, and no row of this section changes.

### The machine, the versions and the stand-ins

- **The virtual machine of decision 58.** Fedora Cloud Base 45, the image
  `Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2` with the SHA-256
  `50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0`, under QEMU 10.2.1
  with KVM on the local machine: user-mode networking with one port forwarded for SSH
  on a loopback address, a cloud-init seed image and no libvirt. The checksum file of
  the release carries a good signature of the Fedora 45 key
  `4F50A6114CD5C6976A7F1179655A4B02F577861E`, and the image hashes to the value in it;
  the bytes came from a mirror of the Fedora mirror list. The machine was powered off
  after the runs, and its disk, its seed image and the downloaded image were deleted.
  No host of the owner and no remote host was used, and nothing was created on a
  container runtime of the local machine.
- **In the machine,** as the image ships it and with no package update: kernel
  7.2.11-300.fc45, systemd 262-3, `selinux-policy-targeted` 45.23-1, `container-selinux`
  2.251.0-1, and Podman 6.1.3 with crun 1.29.1, netavark 2.1.0, aardvark-dns 2.1.0 and
  conmon 2.2.1. `getenforce` answered `Enforcing` with the policy `targeted`, and
  `podman info` reported a rootless runtime with SELinux enabled. Added from Docker's
  package repository for Fedora 45, whose key is
  `060A61C51B558A7F742B77AAC52FEB6B621E9F35`: Docker Engine and client 29.10.0,
  containerd 2.4.2, runc 1.5.3, the Compose plugin 5.8.1 and the build plugin 0.39.1.
  Every container ran the image
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`,
  pulled by digest in the machine.
- **Users and homes.** The machine has two unprivileged users: the site user,
  `1000:1000`, whose home directory is of mode 0700 and whose subordinate ids start at
  524288, and another local user, `1001:1001`. The throwaway home, `<home>`, is under
  the site user's home directory and has the SELinux type `user_home_t`. A second copy,
  `<second home>`, is under a parent of mode 0755 outside every home directory and has
  the type `var_t`. The home, `remote/`, `remote/instances/` and
  `remote/instances/<owner>/` are of mode 0700 and owned by the site user. The three
  credential files are PEM files made with `openssl` in the machine. They were read
  and not used: no TLS server loaded the key in these rows.
- **The load run** was made on the local machine: Ubuntu 26.04.1 on Linux 7.0.0-44,
  with Docker Engine 29.10.1, rootful, where the records of 2026-11-27 ran 29.10.0,
  containerd v2.4.2 and runc 1.5.3, under AppArmor and without SELinux. `grpcio`
  1.85.4, `protobuf` 7.36.2 and `typing-extensions` 4.16.0 were installed with `pip
  --require-hashes` against the three SHA-256 values that ADR-063 records, on CPython
  3.12.16 of the same image. The client is built with Go `go1.26.8`,
  `google.golang.org/grpc` v1.82.1 and `google.golang.org/protobuf` v1.36.11, at the
  hashes that ADR-063 records.
- **Stand-ins,** in no commit. `modes.py` is the program of the third run. `count.py`
  is a `grpcio` server of the synchronous interface, sized as decision 56 has it: a
  pool and `maximum_concurrent_rpcs` of N+2, no server interceptor (decision 55), and
  handlers written by hand in the shape of generated handlers on the public interface
  of `grpcio`. The count is a `threading.BoundedSemaphore(N)`. The wrapper of each
  handler takes one unit without blocking as its first statement, on the thread of the
  pool; where it gets none it aborts with `RESOURCE_EXHAUSTED` and no trailing
  metadata; and it gives the unit back in the `finally` of a `try` around the call of
  the plugin's method. `load` is a Go client on `grpc-go`. The generated module of the
  SDK does not exist yet, and no template renders a unit yet.

### Run 3, the two rows that were not run (decision 58)

`<id>` is the plugin id of the throwaway home, `<dir>` is `<home>/remote/instances/<id>`,
and `<image>` is the image above by its digest. Unless a row says otherwise, a container
ran with `--network none --cap-drop ALL --security-opt no-new-privileges`, and `<run>`
stands for those flags. Rows whose name starts with `R3-PODMAN` are the row R3-PODMAN
of the third run, and rows whose name starts with `R3-SELINUX` the row R3-SELINUX;
R3-SELINUX-PODMAN is of the second, on rootful Podman. R3-OTHER-USER and
R3-OTHER-INSTANCE are of neither: they were run on the same machine for the guard of
decision 57.

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| R3-PODMAN-43 | Rootless Podman as the site user, under the modes of decision 57, the directory 0755 and its files 0644, with five mappings: (1) no `--user`; (2) `--user 65532:65532`, the user of the template; (3) `--userns=keep-id`; (4) `--userns=keep-id --user 65532:65532`; (5) `--userns=keep-id:uid=65532,gid=65532`. Whether the instance process reads its three files and nothing else, which owner and mode the files show inside and outside, and which user the host sees. Each case ran with no label option, with `:z` and with `:Z` (row R3-SELINUX-ROOTLESS) | Podman 6.1.3 rootless, crun 1.29.1, SELinux enforcing | `podman run --rm -i <run> <mapping> -v <dir>:/aiops/identity:ro,Z <image> python -I - <home> <home>/remote/kernel/key.pem <dir>/key.pem < modes.py`. For the host's view the same with `-d` and a sleep, then `Uid`, `Gid` and `Groups` of `/proc/<pid>/status`, and `/proc/<pid>/uid_map` | holds | Outside: `1000:1000`, the directory 0755 and the files 0644. With a label every mapping listed the directory and read `key.pem`, `cert.pem` and `kernel.pem`; creating a file failed with `Read-only file system`; the home, `remote/kernel/key.pem` and the host path of its own key failed with `No such file or directory`. (1) Inside `0:0`, the files shown as `0:0`; the host sees `1000:1000`, the site user; opening the key for writing failed with `Read-only file system`, so the read-only bind alone stops the write. (2) Inside `65532:65532` with the one group 65532, the files shown as `0:0`; the host sees the user and the group 589819, a subordinate id of the site user, no effective capability and `NoNewPrivs` 1; a write to the key failed with `Permission denied`. (3) Inside and outside `1000:1000`, the site user. (4) Inside `65532:65532` with the groups 1000 and 65532, the files shown as `1000:1000`; the host sees the user and the group 589819 and the groups 1000 and 589819; a write failed with `Permission denied`. Under `keep-id` Podman adds the site user's group as a supplementary group for every `--user` that was tried, `12345:12345`, `--passwd=false` and `keep-id:uid=2000,gid=2000` among them. (5) Inside `65532:65532`, the files shown as `65532:65532`, and the host sees `1000:1000`, the site user. So the user of the template reads its files and nothing else under the default rootless mapping and under `keep-id`. Mappings 1, 3 and 5 are the site user on the host, which ADR-047 decision 30 has `plugin start` refuse; for mapping 5 only the read from the host shows it, since the inside shows 65532 |
| R3-PODMAN-44 | For the record, the same under the modes that decisions 24 and 44 had before decision 57: the directory 0750, its files 0640, the group of the site user | Podman 6.1.3 rootless, SELinux enforcing | `chmod` of the directory to 0750 and of the files to 0640, then the command of R3-PODMAN-43 with `<mapping>` one of `--user 65532:65532`, `--user 65532:1000`, `--user 65532:0`, `--userns=keep-id --user 65532:65532`, `--userns=keep-id --user 65532:1000` and `--userns=keep-id --user 12345:1000` | fails | Under the default rootless mapping the number of the site user's group does not reach the files: `--user 65532:65532` and `--user 65532:1000` got `Permission denied` on the directory and on each file, since group 1000 inside is a subordinate group outside. `--user 65532:0` read all three: group 0 inside is group 1000 outside, and the host saw the user 589819 with the group 1000. Under `keep-id`, `--user 65532:1000` and `--user 12345:1000` read the files, and so did `--user 65532:65532`, through the supplementary group 1000 that Podman adds. So no one number for the group gives those modes on rootful, on default rootless and under `keep-id` together: it is the site group's number on the first and the last, and 0 on default rootless. This is what ADR-047 question Q9 said of its option (b), now run, and it agrees with decision 57 |
| R3-OTHER-USER | Whether another local user reads the credentials, on the second home, under both sets of modes: "the guard is the home and the three directories of mode 0700" (decision 57) | Fedora 45; Podman 6.1.3 rootless for the other user; SELinux enforcing | As the user 1001: `ls` of the parent and of `<second home>`; `cat` of the instance's key and of `remote/kernel/key.pem`. As the user 1001 with its own Podman: `podman run --rm --network none -v <second home>/remote/instances/<id>:/aiops/identity:ro <image> ls /aiops/identity`, and the parent bound whole and read-only with `--security-opt label=disable`, then `cat` of the key through it. Control: `chmod 0755` of the home and of the three directories, then `cat` of the key as the user 1001, under each set of modes | holds | The parent listed. `Permission denied` on the home, on the instance's key and directory through the home and on `remote/kernel/key.pem`, under 0755 with 0644 and under 0750 with 0640 alike. The other user's Podman failed with `statfs ...: permission denied`; with the parent bound whole and the label disabled it got `Permission denied` on the home and on the key. Control, with the home and the three directories opened to 0755: under 0755 with 0644 the other user read the key, 241 bytes; under 0750 with 0640 it got `Permission denied`. That is the cost that decision 57 states: the mode of the key is no guard |
| R3-OTHER-INSTANCE | Whether another instance reads the credentials: two instances, each with its own directory bound, and two contrasts in which a third container is handed the first instance's directory, which no template renders | Podman 6.1.3 rootless; repeated on rootful Podman 6.1.3, with the same results (row R3-SELINUX-PODMAN) | Instance A: `podman run -d <run> --user 65532:65532 -v <dir>:/aiops/identity:ro,Z <image> sleep 600`; instance B the same with the directory of a second id; then, in B, a read of A's key by its path on the host. Contrasts: a third container with `-v <dir>:/mnt/a:ro` and a read of `/mnt/a/key.pem`, once while the directory holds the private label of `:Z` and once after a bind with `:z` | holds | Each instance read its own key. From B, the host path of A's key: `No such file or directory`. The two processes had the labels `container_t:s0:c308,c966` and `container_t:s0:c67,c607`, and each directory carried `container_file_t` with the category pair of its own instance. Contrast with the private label: `Permission denied` in the third container. The audit log held no line for it; with the `dontaudit` rules off for one run it held `avc: denied { search } ... scontext=system_u:system_r:container_t:s0:c198,c205 tcontext=system_u:object_r:container_file_t:s0:c612,c888 tclass=dir`. Contrast with the shared label of `:z`, `container_file_t:s0`: the third container read the key. So under the modes of decision 57 the mount namespace is what keeps another instance out; a private label adds a second barrier, and a shared label adds none |
| R3-SELINUX-ROOTLESS | The read-only bind of the credential directory under SELinux enforcing, with no label option, with `:z` and with `:Z`, on rootless Podman under each of the five mappings; and the denials that the audit log holds | Podman 6.1.3 rootless, `container-selinux` 2.251.0-1, `selinux-policy-targeted` 45.23-1 | `restorecon -RF <home>` before each case; the command of R3-PODMAN-43 with `-v <dir>:/aiops/identity:ro`, `:ro,z` and `:ro,Z`; then the new `avc:` lines of the audit log, and `stat -c %C` of the directory and of the key. Extras: `--security-opt label=disable` with no label option, and the same bind from the second home | holds | With no label option, under every mapping, the process ran as `container_t` with a category pair of its own; it could `stat` the directory and nothing in it, with `Permission denied` on the listing and on each file, whatever the modes. Three denials a run: `avc: denied { read } for comm="python" name="key.pem" scontext=system_u:system_r:container_t:s0:c154,c660 tcontext=unconfined_u:object_r:user_home_t:s0 tclass=file`, and the same for `cert.pem` and `kernel.pem`; where the process owns the file, mappings 1, 3 and 5, also `{ append }` for the attempt to write. For the second home the target was `system_u:object_r:var_t:s0`. The denied listing left no line, under a `dontaudit` rule. With `:z` all three were read, and the directory and its files then carry `system_u:object_r:container_file_t:s0` on the host, and keep it. With `:Z` all three were read, and they carry `container_file_t` with the category pair of that container, changed at every start. With `label=disable` the process is `spc_t`, reads with no relabel and is not confined. Only the bound directory was relabelled: the home and `remote/kernel/` kept `user_home_t`. This is what ADR-047 decisions 14 and 30 write: the bind needs a label |
| R3-SELINUX-RENDER | What a unit would have to carry so that the instance reads its files without a relabel of the home that lets another instance read them, and what breaks that label | Podman 6.1.3 rootless; repeated on rootful Podman 6.1.3, with the same results (row R3-SELINUX-PODMAN) | (a) `-v <dir>:/aiops/identity:ro,Z`. (b) `--mount type=bind,src=<dir>,dst=/aiops/identity,ro,relabel=private` of Podman. (c) No label option, after `chcon -R -t container_file_t -l s0 <dir>` run by the site user with no root; also with the type `container_ro_file_t`. (d) `chcon -R -t container_file_t -l s0:c100,c200 <dir>` with `--security-opt label=level:s0:c100,c200` and no label option. Against a running instance: a second container with `-v <dir>:/mnt/a:ro,Z`; a stand-in of the kernel container with `-v <home>:<home>:ro,z -v <home>/run:<home>/run:z`, the form of ADR-047 decisions 14 and 15, and the same with `:Z`; and `restorecon -RF <home>` | holds | (a) and (b) read, and relabel the one directory alone, to a label private to that container. (c) read with either type; the site user's `chcon` exited 0; `restorecon -R` left the type in place, and `restorecon -RF` reset it to `user_home_t`. (d) read at the fixed level, and a container of another level got `Permission denied`. What breaks a private label: a second container that binds the same directory with `:Z` takes the label, and the running instance then gets `Permission denied` on its key. A kernel stand-in that binds the home whole with `:z` relabels every file of the home to `container_file_t:s0`, `remote/kernel/key.pem` and every instance's directory among them: the running instance still reads, its private label is gone, and the kernel's key passes SELinux for every container of the host, so the closed directories and the mount namespace are then the only guard. The same bind with `:Z` gives the whole home the category pair of the kernel container, and the running instance gets `Permission denied` on its key until it is started again; started again with `:Z` it reads, and the kernel stand-in gets `Permission denied` on that one directory, which it does not read. `restorecon -RF` of the home while the instance runs: `Permission denied` on the key until the next start |
| R3-SELINUX-FORMS | Whether the bind forms that the runs of ADR-047 decision 39 recorded can carry the label: `docker run --mount type=bind,...,readonly` (its rows 4 and 9), and the long form of Compose with `create_host_path: false` (its row 7) | Docker Engine 29.10.0 with `selinux-enabled`, the Compose plugin 5.8.1, where that record ran 5.8.0; Podman 6.1.3 through its socket with the same Compose | `docker run --rm --mount type=bind,src=<dir>,dst=/aiops/identity,readonly,relabel=private ...`. `docker compose -f <fragment> up -d` with the volume as: (v0) the long form with `bind: {create_host_path: false, selinux: Z}`; (v1) the long form with `bind: {selinux: Z}`; (v2) the short form `<dir>:/aiops/identity:ro,Z`; (v3) v0 without `selinux` and the directory labelled beforehand; (v5) the short form with a source that does not exist. Then `docker compose logs`, `docker inspect` of `HostConfig.Binds` and of the mode of each mount, and `stat -c %C <dir>` | fails | `docker run --mount` refused the option: `unknown option 'relabel' in 'relabel=private'`, and the same for `bind-selinux`. The plain `--mount` form on a daemon that confines: `Permission denied` on the key, with the denial of R3-SELINUX-ROOTLESS. v0: `config -q` and `up -d` exited 0 and the label was not applied, with no message: `Binds` null, the mode of the mount empty, the directory still `user_home_t`, and the instance got `Permission denied`. The same through the socket of Podman. v1 and v2: `Binds` held `<dir>:/aiops/identity:ro,Z`, the directory was relabelled, and the instance read its key as `65532:65532`. v3: read, with `Binds` null as row 7 of ADR-047 decision 39 recorded. v5: `up -d` exited 0 and the missing source was created on the host, inside the home, as `root:root` of mode 0755, which `create_host_path: false` exists to prevent. So on Docker and Compose the label and `create_host_path: false` cannot both be rendered, and the `--mount` form of the systemd unit cannot carry a label at all; the `--mount` of Podman can |
| R3-SELINUX-PODMAN | Rootful Podman under SELinux enforcing: the same bind with no label option, with `:z` and with `:Z`, under both sets of modes | Podman 6.1.3 rootful, crun 1.29.1 | `sudo podman run --rm -i <run> --user 65532:65532 -v <dir>:/aiops/identity:ro <image> python -I - ... < modes.py`, and with `:ro,z` and `:ro,Z`; also with no `--user`, with `--user 1000:1000` and with `--security-opt label=disable`; under 0750 with 0640, with `--user 65532:65532` and `--user 65532:1000` | holds | As the host sees it the first process is `65532:65532` with the one group 65532, an identity `uid_map`, no effective capability, `NoNewPrivs` 1 and a label `container_t` with a category pair. The files are shown as `1000:1000` inside and outside. With no label option: `Permission denied`, with `avc: denied { read } ... scontext=system_u:system_r:container_t:s0:c408,c578 tcontext=unconfined_u:object_r:user_home_t:s0 tclass=file` for each of the three files. With `:z` and with `:Z` the three files were read and the write refused, with the labels of the rootless rows. The runtime made the bind through the three directories of mode 0700. Under 0750 with 0640: `65532:65532` got `Permission denied`, by the modes, and `65532:1000` read with `:Z` and was denied with no label option. The cases of R3-OTHER-INSTANCE and R3-SELINUX-RENDER gave the same results here |
| R3-SELINUX-DOCKER | Rootful Docker under SELinux enforcing: the same bind, on the daemon as its package installs it, and with `selinux-enabled` set in the `daemon.json` of the machine | Docker Engine and client 29.10.0, containerd 2.4.2, runc 1.5.3, the overlay snapshotter of containerd, cgroup v2 | `sudo docker run --rm -i <run> --user 65532:65532 -v <dir>:/aiops/identity:ro <image> python -I - ... < modes.py`, and with `:ro,z` and `:ro,Z`; `docker info --format '{{json .SecurityOptions}}'`; then `{"selinux-enabled": true}` in the `daemon.json` of the machine, a restart of the daemon, and the same runs | holds | As installed, `docker info` lists seccomp and the cgroup namespace and no SELinux. Every container ran as `spc_t`: the files were read with no label option, `:z` and `:Z` changed no label, and no denial was logged. On that daemon the enforcing host does not confine the instance at all. With `selinux-enabled`, `docker info` lists `name=selinux`, and the results are those of Podman: with no label option `Permission denied`, with a denial as in R3-SELINUX-PODMAN; with `:z` and with `:Z` the files were read; `label=disable` gives `spc_t`. The host sees `65532:65532` with an identity `uid_map` under both settings. Under 0750 with 0640, `65532:1000` reads, with `:Z` where the daemon confines, and `65532:65532` does not. The daemon that does not confine accepts the `Z` option and ignores it |
| R3-PODMAN-TARGETS | The row R3-PODMAN on its two targets: a unit of the user's service manager over rootless Podman, in the form of R3-SYSTEMD, and a compose fragment run by `docker compose` against the socket of the site user's rootless Podman | systemd 262, Podman 6.1.3 rootless, the Compose plugin 5.8.1 | `systemd-run --user --wait --collect --pipe --quiet podman run --rm -i <run> --user 65532:65532 -v <dir>:/aiops/identity:ro,Z <image> python -I - <home> < modes.py`, and the same with `--userns=keep-id`. `systemctl --user start podman.socket`, then `docker compose -f <fragment> up -d` with `DOCKER_HOST` naming that socket; the fragment has `user: "65532:65532"`, `cap_drop: [ALL]`, `no-new-privileges`, the one bind and the network of row 7 of ADR-047 decision 39; once more with `userns_mode: keep-id` | holds | The transient unit exited 0 under both mappings and read the three files; under `keep-id` the groups were 1000 and 65532 again. Compose against the socket of Podman created the container and the network. With a label that takes effect, the short form or the long form without `create_host_path: false`, the instance read its key as `65532:65532`, and the host saw the user and the group 589819, with the groups 1000 and 589819 under `userns_mode: keep-id`. The modes hold on both targets. Two things differ from Docker, and both are recorded in the S2b part of ADR-047: the label of the long form with `create_host_path: false` is dropped here too, and the network that Podman made from the fragment reported `internal` with a gateway address and its resolver on, so the two gateway-mode options of Docker change nothing on Podman. Not run: a unit of the system's service manager over Podman, since the template names the program `docker` |

### The count of decision 56 under load

The server of every row: `docker run -d --network <network of the run> --user 12345:12345
--cap-drop ALL --security-opt no-new-privileges -e N=<N> ... <image> python -I ...
count.py`, on a bridge network made for the run, over gRPC without TLS. The client:
`load -addr <address of the container> -n <N> -burst 10s -tries 200 -w
1@100ms,1@10ms,1,8,64` for N of 32, the default of decision 31, and with `-burst 5s
-tries 100` for N of 4. The widths are the senders of calls that are all refused: one
every 100 ms, one every 10 ms, and 1, 8 and 64 in a tight loop. Every row ran at the
versions of the load run above.

| Row | What was run | Versions | Result | Observed |
|---|---|---|---|---|
| L-SIZE | Decision 56 as worded: N long calls in flight and the session open; call N+1 is refused with `RESOURCE_EXHAUSTED` and no `aiops-reason`, and its method does not run | As above | holds | N of 32: 32 methods running; call 33 got `RESOURCE_EXHAUSTED` with the message `call limit reached` after 1.1 ms; 32 bodies ran and the count made one refusal; the open session answered its ping. The only trailer that `grpc-go` reports is the content type of a reply that is trailers alone, so no `aiops-reason`. N of 4 gave the same for call 5. Control with the count switched off, the transport's limit alone: 33 methods ran with one session open, which is R2-SIZE again |
| L-OVERLAP | A second session that overlaps the first during a reconnect, a new connection with `Hello`, the `Session` stream and one ping, is accepted while N calls are in flight; and what a third dialler gets | As above | holds | N of 32 and of 4: with N methods running the second session was accepted, and both sessions answered a ping. With N calls and two sessions open, N+2 units, the `Hello` of a third dialler and a further call were refused by the transport: `RESOURCE_EXHAUSTED` with `Concurrent RPC limit exceeded!` and no `aiops-reason`. So a refusal has one of two messages, from the count or from the transport, with the same code and no reason, as the note at decision 31 has it. After the methods returned the 32 calls ended `OK`, the next call was `OK` and the count was 0 |
| L-CANCEL | Cancelled calls whose method has not returned keep their unit, and the session that replaces a lost one is still accepted; the same after the old connection is closed outright | As above | holds | N of 32: the client saw `CANCELLED` for all 32 within 290 microseconds; 300 ms later 32 methods were still running, and a new call on the old connection got `RESOURCE_EXHAUSTED` from the count. The replacing session on a new connection was accepted and answered its ping; a call on the new connection was refused, as it must be while the units are held. After the old connection was closed: one session, 32 methods still running, and the new session still answered. After the methods returned a call on the new connection was `OK` and the count was 0. The same at N of 4 |
| L-RAISE | A handler that raises, or that aborts, gives its unit back | As above | holds | N of 32, 320 calls with at most 32 at once, half whose method raises `RuntimeError` and half whose method calls `context.abort`: 160 ended `UNKNOWN` and 160 `FAILED_PRECONDITION`, 320 bodies ran and none was refused. Then 32 blocked calls all ran at once and call 33 was refused, so no unit was lost. The `finally` of the wrapper runs on a return, on an exception of the method and on `context.abort`, which raises. `BoundedSemaphore` raises `ValueError` on a unit given back twice, and none was raised in any run |
| L-STREAM | A streamed call holds its unit for the whole of its stream, also when it is cancelled while its method is blocked, and gives it back when the method raises in the middle of the stream | As above | holds | N of 32: with 31 calls and one open server stream the next call was refused. After the client cancelled the stream the count was still 32 at 300 ms and the next call was still refused; after the methods returned the next call was `OK`. A stream whose method raises after its first item ended `UNKNOWN`, and 32 calls then ran at once. The wrapper of a streamed handler is a generator: the unit is taken at the first item and given back in a `finally` around `yield from`. On a cancellation `grpcio` does not close the generator: the `finally` ran when `grpcio` dropped it after the method yielded, which rests on the reference counting of CPython |
| L-CHURN | The count under a load of short calls: never more than N methods at once, every excess call refused with the code and no reason, the count back at 0, the session alive | As above | holds | N of 4, 16 senders for 5 s, each call a method of 5 ms, with a ping of the session every 10 ms: 3485 `OK` and 26662 `RESOURCE_EXHAUSTED`, 6787 by the count and 19875 by the transport's limit, no other code and none with a reason; at most 4 methods at once; the count 0 at the end; 466 pings, none failed, the slowest 7.2 ms. N of 32, 128 senders for 10 s: 19523 `OK`, 66 refused, at most 32 methods at once, the count 0 at the end, 847 pings and none failed. At N of 32 the Python server was the limit, at about 2000 calls a second, so that run pressed the count far less than the run at N of 4 |
| L-BURST-SESSION | Many refused calls in a burst do not starve the open session: N calls in flight, and 1 to 64 senders of calls that are all refused, on the connection of the session | As above | holds | N of 32, 10 s a burst, at 10, 85, 1967, 6927 and 7454 refused calls a second: 873 to 938 pings a burst on the open session, none failed, the median 0.46 to 0.63 ms and the slowest 11.7 ms. Never more than 32 methods ran, and no refusal carried a reason. An open `Session` stream holds its thread and its unit, so refusals cannot take them |
| L-BURST-RECONNECT | "The two units more are then kept for sessions" (decision 56), for a reconnect, a new connection with `Hello` and `Session`, that arrives while calls beyond N are being refused: 200 reconnects spread over each burst of 10 s, with N of 32 in flight and one session open | As above | fails | A call that the count refuses is first admitted by the transport, and it holds one unit of the transport and one thread of the pool until its handler has aborted: `grpc/_server.py` of the wheel, lines 1271-1287, counts a call up when it is dispatched and down when its task on the pool ends. With one session open there is one spare unit, so the `Hello` or the `Session` of the reconnect was refused by the transport, with `RESOURCE_EXHAUSTED` and `Concurrent RPC limit exceeded!`. N of 32, reconnects refused: 4 of 200 at 10 refused calls a second; 23 of 200 at 85 a second; 187 of 200 with one sender in a tight loop, 1967 a second; 189 of 200 with 8 senders; 182 of 200 with 64. N of 4: none of 100 at 10 a second, 12 of 100 at 81 a second, and 92, 88 and 98 of 100 for the three tight widths. Each refused call holds its unit for about 1.5 ms. With no such calls the reconnect was always accepted (L-OVERLAP, L-CANCEL) |
| L-V1 | A variant, not decision 56 as worded: the pool and the transport's limit at N+2+8, and `serve()` counts sessions too, at most 2. The same bursts | As above | fails | Reconnects accepted: 200 of 200 at 81 refused calls a second, with one tight sender and with 8; with 64 senders the transport's limit refused 7 of 194. Spare units hold only against as many refusals at once as there are spare units. L-SIZE, L-CANCEL and L-CHURN held |
| L-V2 | A variant, not decision 56 as worded: no limit of the transport, a pool of N+3, and `serve()` counts calls, N, and sessions, 2, with `Hello` not counted. The same bursts, then a third session | As above | holds | Reconnects accepted: 199 of 199 at 87 refused calls a second, and 200 of 200 with 1, 8 and 64 tight senders, up to 3743 refused calls a second. The time to an accepted reconnect: a median of 2.1 ms with one sender and 36 ms with 64, the slowest 55 ms in the bursts and one of 179 ms in the paced run. Every excess call was refused by the count and none by the transport, with the code and no reason; no ping of the session failed; never more than 32 methods ran. A third session was refused by the count of sessions, with `RESOURCE_EXHAUSTED` and `session limit reached`. L-SIZE, L-CANCEL and L-CHURN held. Here an excess call waits in the queue of the pool until the one spare thread refuses it, where decision 31 has it refused before any code of the SDK runs. The queue of the pool has no bound, and it was not sized against a flood |
| L-LOCK | Whether the count needs a lock | CPython 3.12.16 of the image, the standard library alone | holds | It needs one. `docker run --rm --network none ... python -I lock.py`, 64 threads of 20000 takes each at N of 4: a test of the count followed by an add, with one call between the two, admitted up to 51 at once and ended at a negative count. The same lines with nothing between them showed no excess on this interpreter, which is a property of where CPython 3.12 switches threads and no guarantee. `threading.BoundedSemaphore(N)` taken without blocking admitted at most 4 and ended at 0, in every run and in every row above |

### What the results touch

- **Decision 58: both rows are recorded, and both hold.** Under the modes of decision
  57 the user of the unit, `65532:65532`, reads its three files and no other path of
  the home under rootless Podman with the default mapping and with `--userns=keep-id`,
  on a transient unit of the user's service manager and through Compose on the socket
  of Podman (R3-PODMAN-43, R3-PODMAN-TARGETS). Under SELinux enforcing it reads them
  once the bind carries a label, on rootless Podman, rootful Podman and a Docker daemon
  that confines, and is denied without one, as ADR-047 decisions 14 and 30 write
  (R3-SELINUX-ROOTLESS, R3-SELINUX-PODMAN, R3-SELINUX-DOCKER). The answers to Q18 and
  Q19 are met for the read.
- **Decisions 24 and 44 as they stood before decision 57** do not hold under the
  default rootless mapping (R3-PODMAN-44). Decision 57 already revises them, and no
  decision changes.
- **Decision 57, the guard,** holds: another local user reads nothing through the home
  and the three closed directories, and the control shows the cost that the decision
  states (R3-OTHER-USER). Another instance is kept out by its mount namespace
  (R3-OTHER-INSTANCE).
- **Decision 57, the words "third-party code holds no group of the host",** and the
  same words in the notes at decisions 24 and 44, do not hold under rootless Podman
  with `--userns=keep-id`: the runtime adds the site user's group to the process of
  the instance, whatever `--user` the unit names (R3-PODMAN-43, mapping 4;
  R3-PODMAN-TARGETS). The read of the credentials is not affected, and in the runs the
  group reached nothing. The cause was not read in the source of Podman. Question Q23.
- **The label of the bind is ADR-047's.** The forms in which the runs of ADR-047
  decision 39 wrote the bind cannot carry a label on Docker and Compose
  (R3-SELINUX-FORMS), and a bind of the whole home with a label option relabels the
  credential directories with it (R3-SELINUX-RENDER). Both touch ADR-047 decisions 14
  and 30 and no decision of this ADR; they are questions Q20 and Q21 of its S2b part.
  The network of a unit on Podman is its question Q23.
- **Decision 56, the count,** holds: `serve()` serves N calls and refuses call N+1 with
  the code and no reason; a cancelled call, a handler that raises or aborts and a
  streamed call keep and give back their unit as decision 31 has it; and refusals do
  not starve an open session (L-SIZE, L-CANCEL, L-RAISE, L-STREAM, L-CHURN,
  L-BURST-SESSION). The room for a reconnect holds against calls that run, cancelled
  or not (L-OVERLAP, L-CANCEL).
- **Decision 56, the sentence "The two units more are then kept for sessions",** does
  not hold as worded with the pool and the transport's limit at N+2
  (L-BURST-RECONNECT). A call that the count refuses holds a unit of the transport
  until its handler has aborted, and a reconnect that arrives then is refused by the
  transport. Question Q22.
- **Readings for the code of `serve()`, and no decision.** The count needs a lock, and
  a semaphore of the standard library taken without blocking is one (L-LOCK). The unit
  of a cancelled streamed call is given back when the interpreter drops the generator,
  which is true of CPython and was run on no other; decision 30 supports CPython 3.12
  alone at S2b.
- **Decision 27, the row of `plugin verify`,** is not revised. The run of the condition
  of ADR-061 decision 67 is recorded in that ADR: on the network of ADR-047 decision 32
  a process on the host does not reach the container, so the answer to question Q17 of
  that part cannot be built as worded, and the point is back with the owner as its
  question Q24. The row, its case in decision 37 and the row of ADR-020 in decision 39
  stand as text of their date until the owner answers.

### Limits of the runs

- One distribution and one machine for the third run: Fedora Cloud Base 45 with the
  packages of the image, the targeted policy, in one guest. No policy of another
  distribution, no MLS policy, no host under AppArmor and no second kernel was run.
  Each case was run once, some twice.
- The rows of the third run read the files with the Python of the image. `grpcio`, the
  Go module of gRPC and the pinned registry were not used in the machine.
- Not run: rootless Docker; Docker with a remapped user namespace; a unit of the
  system's service manager over Podman, the shim that gives Podman the name `docker`,
  and `podman-compose`; a home on a network file system or under another SELinux type
  than `user_home_t` and `var_t`.
- Denials under a `dontaudit` rule left no line in the audit log. One was shown once
  with those rules off, and the rules were restored.
- The Docker daemon of the machine enables no SELinux as its package installs it. The
  results on a daemon that confines come from `selinux-enabled` set in the machine
  alone.
- The load rows ran over gRPC without TLS, from one client process and, for calls, one
  connection. The comparison of decision 21 and the bounds of decision 19 were not
  part of them. Only the churn at N of 4 pressed the count hard.
- L-V1 and L-V2 were run to show what an option gives, and neither is a proposal of
  this record.
- `pip` fetched the three wheels from the public index and checked them with
  `--require-hashes`. The build of the client left what it fetched in the module cache
  and the build cache of the Go toolchain of the local machine.

### Questions for the owner after the runs of 2026-11-28

Each question gives its options, the recommended one, and why. The ADR is accepted when
Q22 to Q24 are answered, the answers are recorded as the records above were, and the
row of `plugin verify` in decision 27 follows the owner's answer to question Q24 of the
S2b part of ADR-061.

**Q22. How is the room for a reconnect kept while calls are being refused?** Decision
56: "The two units more are then kept for sessions". L-BURST-RECONNECT: with the pool
and the transport's limit at N+2, a call that the count refuses holds a unit of the
transport for about 1.5 ms, and a reconnect that arrives then is refused with
`RESOURCE_EXHAUSTED`: 2% of the reconnects at 10 refused calls a second, 12% at 85 a
second, and over 90% under one sender in a tight loop.
- (a) Decision 56 stands, and the sentence is reworded: the two units are kept against
  calls that run. A reconnect that meets calls being refused may get
  `RESOURCE_EXHAUSTED` from the transport; that is a dial that got no session, not a
  denial, and the proxy dials again inside the reconnect budget of decision 18.
  `serve()` gains no code beyond the count. It edits the sentence of decision 56 and
  the note at the third bullet of decision 31.
- (b) `serve()` counts sessions as well, at most 2, sets no limit of the transport and
  has a pool of N+3 (L-V2). Every reconnect was accepted at the four widths that the
  row reports, the slowest in 55 ms in the bursts and one in 179 ms in the paced run.
  This revises "the pool and the transport's limit stay at N+2" of decision 56 and the
  fourth bullet of decision 31: every refusal is then code of the SDK, and an excess
  call waits in the queue of the pool until a thread refuses it. That queue has no
  bound and was not sized against a flood.
- (c) The pool and the limit gain spare units beyond N+2, and `serve()` counts
  sessions (L-V1). It holds only against as many refusals at once as there are spare
  units: 8 spare units lost 7 of 194 reconnects under 64 senders.
- (d) A rule of the kernel side: the proxy sends no call on a connection while the
  connection that replaces it dials. It was not run, and it is a new sentence of
  decision 18.
- Recommended: (a). The calls that an instance refuses come from the one kernel that
  dials it, and by decision 18 a proxy that lost its session marks its contributions
  unavailable before it dials again, so calls fail in the kernel and few reach the
  instance while a reconnect is in flight; that is read in decision 18 and was not
  run. A reconnect that is refused once is tried again after 250 ms, well inside the
  30 s. (b) gives the sentence as worded and gives up the refusal before any code of
  the SDK runs, with a queue that has no bound; (c) does not hold; (d) adds a rule
  where (a) needs none. No message changes under any option. Blocks: `serve()`, in
  group 4.
- **Answered 2026-11-28, in the second answers of that date: (a)**, decision 61.

**Q23. What do the words "no group of the host" mean under a rootless runtime that
keeps the user?** This is also question Q22 of the S2b part of ADR-047, and one answer
settles both. Decision 57: "third-party code holds no group of the host". ADR-047
decision 49: "the instance holds no group of the host". ADR-047 decision 43 says of
the group only that the second number of the unit's pair "is not the group of the site
user", which the runs do not contradict. R3-PODMAN-43 and R3-PODMAN-TARGETS: under
rootless Podman 6.1.3 with `--userns=keep-id` the runtime adds the site user's group
to the process of the instance as a supplementary group, whatever `--user` is given,
and the host sees the groups 1000 and 589819. The read of the credentials is not
affected. In the runs the group reached nothing: the directory of the instance is the
one bind, and no other path of the home has a mode with group bits.
- (a) The sentence is reworded to "the unit names no group of the host", in decision
  57, in the notes at decisions 24 and 44 and in ADR-047 decision 49, with a note that
  a runtime that keeps the user adds the site user's group and that the group reaches
  no file through the one bind. ADR-047 decision 43 keeps its sentence.
- (b) `plugin start` reads the groups of the first process of the instance with its
  uid, as the host sees them (ADR-047 decision 30), and refuses an instance that holds
  the site user's group. That refuses `--userns=keep-id` for units.
- (c) A unit is refused on every rootless runtime at S2b. That is option (b) of
  question Q19, which the owner did not choose.
- Recommended: (a). What decision 57 protects is that the instance reads nothing of
  the home but its one directory, and the runs show that under this mapping too. (b)
  refuses a mapping that ADR-047 decision 14 names as one that qualifies, for a group
  that opens no file. Blocks: the unit templates and `plugin start`, in group 3.
- **Answered 2026-11-28, in the second answers of that date: (a)**, decision 62.

**Q24. Does the field `paths` of `UpdateConfig` leave?** This is not a result of a run.
Option (a) of question Q20, which the owner chose, left one point to the revision: "the
field `paths` and the merge at `paths` leave, or `paths` stays as a hint that the
revision words". Decision 59 has the field leave: `UpdateConfig` carries `activation`
and `config` alone, and the method of the Python SDK is `config_updated(config)`. The
choice was made by the record and not by the owner, so it is put here.
- (a) The field leaves, as decision 59 and the notes at decisions 8, 16 and 31 have
  it. No line changes.
- (b) The field stays as a hint. The proxy computes the changed leaves by comparing
  the committed config with the one that it held, the instance still replaces its
  config whole, and `config_updated(config, paths)` keeps its second argument.
  Decision 59, the three notes and the note of 2026-11-28 in ADR-034 that restates
  them are reworded.
- Recommended: (a). Under ADR-034 decision 21 the hand-off gives the proxy the
  committed config whole and no list of changed leaves, so a hint is code of the proxy
  for a field that nothing has to read. Nothing of major 0 is published, and a field
  can be added later inside the major if a consumer needs it. Blocks: the update
  message, in group 2.
- **Answered 2026-11-28, in the second answers of that date: (a)**, decision 63.

### Edits made with this record, and left

Made, in this ADR: the status; this section; and notes of 2026-11-28 that point here,
at decision 38, at decisions 56 to 59, in the notes of decision 59 at decisions 8 and
31, after the paragraph on the row of `plugin verify` and after the list "Left to
later commits" of the section "Owner answers of 2026-11-28". In ADR-034: the pointer to
question Q24 in the note of the item that names question Q20. No decision is revised:
an option that the owner has not chosen edits nothing. Two lines that state where
this ADR stands are brought to this record: its row in the ADR table of `08` §3, and
the sentence on it in the list of amendments at the head of the plugin record. Its row
in `00` §9 stays as it is (decision 53).

Left, each to the commit that records the owner's answers to Q22 to Q24 and to
question Q24 of the S2b part of ADR-061: the sentence of decision 56 and the notes at
decision 31, as the answer to Q22 has them; the words on the group in decisions 24, 44
and 57, as the answer to Q23 has them; decision 59, its three notes and the note of
2026-11-28 in the item of ADR-034 that names question Q20, with Q24 (b) alone; the row
of `plugin verify` in decision 27, its case in decision 37 and the row of ADR-020 in
decision 39; and every line that the section "Owner answers of 2026-11-27" leaves to
the commit that sets this ADR accepted. Still left: the form of the command that
renews the kernel's pair, the fifth item of the list "Left to later commits" of the
section "Owner answers of 2026-11-28", which the S2b part of ADR-061 proposes as its
decision 70 and its questions Q20 and Q21; and the definition `sidecars` beyond
`Endpoint` and `Report`, which is no item of that list: the S2b part of ADR-047 lists
it as left in its own record of 2026-11-28.

Note of 2026-11-28, with the owner's second answers of that date: the edits that this
list leaves to the record of the answers to Q22 to Q24 and to question Q24 of the S2b
part of ADR-061 are made, and the section below lists them. With Q24 (a), decision 59,
its three notes and the note in ADR-034 keep their words. The lines that the section
"Owner answers of 2026-11-27" leaves to the commit that sets this ADR accepted are
still left to it.

## Second owner answers of 2026-11-28

Later on 2026-11-28 the project owner answered every point that the records of that
date had left open, in this ADR and in the S2b parts of ADR-047 and ADR-061. These are
the second answers of that date. The first are those of the section "Owner answers of
2026-11-28", and a note that names "the second answers" means these. This section
records the four that this ADR words: questions Q22 to Q24 of the section "Runs after
the answers of 2026-11-28", each answered with (a), its recommended option, and
question Q24 of the S2b part of ADR-061, answered with (a), its recommended option,
which the row of `plugin verify` in decision 27 follows. Each decision below names the
question it answers. Text of an earlier record is not rewritten: a decision that an
answer revises keeps its words and gains a note of 2026-11-28 that names the decision
here, and where the two differ the decision here holds. This record does not set the
ADR accepted.

61. **The two units are kept against calls that run, and a reconnect that is refused
    is a dial that got no session** (Q22 (a)). Decision 56 stands: `serve()` counts the
    calls itself, the pool and the transport's limit stay at N+2, and `serve()` gains
    no code beyond the count. Its sentence "The two units more are then kept for
    sessions" is reworded.
    - The two units more are kept against calls that run. With N calls in flight,
      cancelled or not, the `Session` stream and a reconnect that overlaps it are
      accepted (L-OVERLAP, L-CANCEL).
    - They are not kept against calls that are being refused. A call that the count
      refuses holds one unit of the transport until its handler has aborted, so the
      `Hello` or the `Session` of a reconnect that arrives then may be refused by the
      transport with `RESOURCE_EXHAUSTED` (L-BURST-RECONNECT).
    - That refusal is a dial that got no session, and no denial. The proxy does not
      fail: it stays ACTIVE with its contributions unavailable and dials again with
      the waits of decision 18, inside the reconnect budget, which still ends 30 s
      after the loss. No session was opened, so none is lost, and the count of
      decision 18 that ends in `flapping` does not move.
    - The refusal carries no `aiops-reason`. A bound of decision 19 that ends a session
      carries the reason `bound` (decision 10) and still fails the proxy at once, as
      the last bullet of decision 18 has it.
    - The option names two edits, and both are made by a note: the sentence of
      decision 56, and the note at the third bullet of decision 31. Decision 37 gains
      the case that ADR-063 decision 29 asks of the kernel side, by the note of this
      date. That case is added by this record: the option names none.
    - No message changes. Options (b), (c) and (d) are not chosen: `serve()` counts no
      session, the sizes do not grow, and decision 18 gains no rule.
    - Note of 2026-11-28, after the reading of the records of the second answers: the
      sentence on `flapping` in the third bullet, the fourth bullet, which tells the
      refusal from a bound, and the case that the fifth bullet adds to decision 37 go
      beyond the two edits that option (a) of Q22 names. They stand until the owner
      answers question Q25 of the section "Questions for the owner after the reading",
      whose option (b) withdraws them.
    - Note of 2026-11-29, with the owner answers of that date (decision 65): the owner
      answered Q25 with (a). This decision and the note at decision 37 stand as
      written.

62. **The unit names no group of the host** (Q23 (a), which is also question Q22 of
    the S2b part of ADR-047). The words "third-party code holds no group of the host"
    of decision 57 read "the unit names no group of the host".
    - The unit names the pair `65532:65532` of ADR-047 decision 30, whose second number
      is not the group of the site user. That is what `aiopsctl` renders, on every
      runtime.
    - A runtime that keeps the user adds the site user's group to the process of the
      instance as a supplementary group, whatever user the unit names. Rootless Podman
      with `--userns=keep-id` did so in the runs (R3-PODMAN-43, mapping 4;
      R3-PODMAN-TARGETS). The cause was not read in the source of Podman.
    - That group reaches no file through the one bind: the directory of the instance
      is the one bind, and no other path of the home has a mode with group bits. What
      decision 57 protects stands, that the instance reads its three files and nothing
      else of the home.
    - Options (b) and (c) are not chosen: `plugin start` refuses no instance for that
      group, and a unit is not refused on a rootless runtime.
    - Edits, each by a note: decision 57, and the notes of 2026-11-28 at decisions 24
      and 44. ADR-047 decision 49 holds the same words, and the option has them
      reworded there too. That edit is made by the record of the same answer in the
      S2b part of ADR-047, and this record edits no line of ADR-047. ADR-047 decision
      43 keeps its sentence.

63. **The field `paths` of `UpdateConfig` leaves** (Q24 (a)). Decision 59 and the
    notes of 2026-11-28 at decisions 8, 16 and 31 hold as they are written:
    `UpdateConfig` carries `activation` and `config` alone, the instance replaces the
    config of its activation with the committed config, and the method of the Python
    SDK is `config_updated(config)`. The choice that the record of decision 59 made is
    now the owner's.
    - No line of a decision changes. The three notes that call the question open, at
      decision 8, at the seventh bullet of decision 31 and in decision 59, each gain a
      note that it is answered, and so does the note in the item of ADR-034 that names
      question Q20.
    - Option (b), the field as a hint, is not chosen. A field is added inside the
      major, by an addition to this ADR, if a consumer needs one (decision 35).

64. **`plugin verify` reaches the container as a unit, from a second container of the
    run on the unit's network, over mutual TLS with throwaway pairs** (question Q24
    (a) of the S2b part of ADR-061). The row of `plugin verify` in the table of
    decision 27 is replaced, by the note of this date at that decision.
    - **The container under check** is started as a unit, from the image by its
      digest, on a network of its own that is the network of ADR-047 decision 32. It
      gets what a unit gives an instance: the instance's directory of a throwaway home
      bound read-only, `AIOPS_REMOTE_CREDENTIALS` naming it, and `AIOPS_REMOTE_LISTEN`
      with a TCP address on port 7443. It listens in the TLS form of decision 23. The
      Unix form is left to `plugin check` and the fixture, and no SDK gains a form or
      an option.
    - **The runner** is a second container of the run on that network. The binary that
      runs the suites is its first process, and it dials the unit name on port 7443,
      as a kernel container does (row VC-C of the S2b part of ADR-061). No process of
      the host dials the container: on the network of a unit none reaches it (row
      VC-A2). No port is published.
    - **The identity** is the pairs of a throwaway home. The function that install
      uses makes the kernel's pair, the instance's pair and the pin in it (decision
      27), and the runner container holds the kernel's pair and the pin through its
      one bind, the run directory. Both sides make the comparison of decision 21, so
      a runner that holds another pin or another pair is refused, and only the
      container that holds the instance's key of that run can answer the runner. The
      pairs serve one run and are deleted with it, and neither the kernel's pair of a
      site nor the pin of an installed instance is used. That is the second channel
      of ADR-020 decision 34, "a connection that is mutually authenticated with a key
      pair made for that run".
    - **The dial** is the TLS dial of decision 28, the one dial function that the
      kernel-side package exports (decision 60), given the unit name and port 7443 as
      its endpoint, the throwaway kernel pair and the throwaway pin. It returns a
      connection only after decision 21 has passed. No dial function is added.
      `internal/remotesuite` keeps the Unix dial, for `plugin check` alone, and holds
      no TLS dial of its own. ADR-061 decision 67 left to this revision which package
      makes the dial. The record chooses nothing there: one implementation serves a
      server and `plugin check`, and the dial of that package is the mutual-TLS dial
      (ADR-063 decision 9, with its note of 2026-11-27), so a second TLS dial would be
      a second implementation of decision 21. This is the dial of the check runner
      with a throwaway pair, which decision 59 of that part lists as open. The binary
      is no plugin, so the dial rule of plugin vet and the list of ADR-062 decision 14
      are not touched (decision 60).
    - **What this ADR does not word.** What the runner container gets beyond its
      channel, the step names and the texts are ADR-061's, in its decision 65 as the
      record of the same answer revises it. The words of ADR-044 decisions 33 and 38
      and of ADR-020 decision 34 that the option names are revised by that record
      too, and this record edits no line of the three ADRs.
    - **The image of the runner container is not answered.** The answer names no image
      that the runner runs from on the host of an operator, and the run used a
      stand-in. The point is put to the owner by the record of the same answer in the
      S2b part of ADR-061, with options and a recommendation. The row names no image
      and does not change with that answer. `Verify` of remote code is not written
      before the image is named, as the option has it.
    - **What was run.** Row VC-C ran the channel once, on rootful Docker, with
      stand-ins for `serve()` and for the suite binary and one call named `Hello`. It
      was not run on Podman. The network of a unit on Podman is ADR-047's, and by the
      owner's answer (b) to question Q23 of its S2b part a rendering of its decision 32
      for Podman is found and run before that part is accepted. The case of decision
      37, by the note of this date, proves the channel on the runtime of the exit.
    - Edits, each by a note: the row in decision 27, the case in decision 37, and the
      row of ADR-020 in decision 39. Options (b) to (e) are not chosen: the runner
      does not join the network namespace of the instance, no relay is added, the
      Unix socket is not used for `plugin verify`, and the network is not weakened.
    - Note of 2026-11-28, after the reading of the records of the second answers: the
      owner's answer names the runner and no package. Which package makes the dial, in
      the bullet "The dial", is the reading of this record from decision 60 and ADR-063
      decision 9, and it stands until the owner answers question Q26 of the section
      "Questions for the owner after the reading".
    - Note of 2026-11-29, with the owner answers of that date: the owner answered Q26
      with (a) (decision 66), and the bullet "The dial" stands as written. The owner
      answered question Q25 of the S2b part of ADR-061 with (d), the image of the kernel
      container that `image.yaml` of the home names, with the suite binary bound in
      read-only; ADR-061 records it. The bullet "The image of the runner container is
      not answered" no longer holds, and the row still names no image (decision 67). In
      the bullet "The identity", "through its one bind, the run directory" is read as
      the note of this date at decision 27 reads it.

**The other answers of the set** are recorded in their own ADRs, and none edits a line
of this ADR.

- Questions Q20 and Q21 of the S2b part of ADR-061, each with (a): the command that
  renews the kernel's pair is `plugin renew-kernel`, and where it could not restart a
  unit it keeps the new pair, goes on and exits 1. Decisions 25 and 43 stand as
  written. The cell of `00:413` gains the name with that record.
- The attempt value of ADR-047 decision 53, with (a), and its question Q19, with (a):
  a line of the endpoint table holds an attempt value of 32 lower-case hexadecimal
  digits, and `sidecars-static` reads the table at each availability check and at each
  `Endpoint(name)`. Decisions 18 and 42 stand as written.
- Questions Q20 and Q21 of the S2b part of ADR-047, each with (a), on the SELinux
  label of the instance's directory and of the bind of the home. The modes and the
  guard of decision 57 stand.
- Question Q23 of the S2b part of ADR-047, with (b): units on Podman stay in S2b, and
  the rendering of its decision 32 for Podman is found and run before that part is
  accepted. The rows R3-PODMAN of this ADR stand as recorded.
- Questions Q22 and Q23 of the S2b part of ADR-061, each with (a), on `plugin smoke`.
  The row of `plugin smoke` in decision 27 stands.

**Edits made with this record.** In this ADR: the status; the mark at each of Q22 to
Q24; notes of 2026-11-28 that name the second answers, at decisions 8, 24, 27, 31, 37,
39, 44, 56, 57 and 59, after the paragraph "Also open", after the paragraph on the row
of `plugin verify` and after the list "Left to later commits" of the section "Owner
answers of 2026-11-28", and at the head and at the end of the section "Runs after the
answers of 2026-11-28"; and this section. In ADR-034: a note in the item that names
question Q20, that Q24 is answered. Two lines that state where this ADR stands are
brought to this record: its row in the ADR table of `08` §3, reworded in place with no
line added or removed, and the sentence on it in the list of amendments at the head of
the plugin record. Its row in `00` §9 stays as it is (decision 53). No line of ADR-020,
ADR-044, ADR-047 or ADR-061 is edited.

Left, each named:

- the commit that sets this ADR accepted: the status, and every line that the section
  "Owner answers of 2026-11-27" leaves to it. It follows the reading of this record
  against the records of the same answers in the S2b parts of ADR-047 and ADR-061;
- in ADR-047 decision 49, the words of decision 62, with the record of the same answer
  in that ADR;
- in ADR-061 decision 65, ADR-044 decisions 33 and 38 and ADR-020 decision 34, the
  words that question Q24 (a) of the S2b part of ADR-061 names, with the record of
  that answer;
- the image of the runner container of `plugin verify`, which is with the owner
  (decision 64);
- the definition `sidecars` beyond `Endpoint` and `Report`, which the S2b part of
  ADR-047 lists as left.

Not edited. The rows and the readings of the sections "Runs of decision 38, recorded
2026-11-27" and "Runs after the answers of 2026-11-28" stand as records of what was
run. Questions Q22 to Q24 keep their text, with each marked answered. An option that
the owner did not choose edits nothing.

Note of 2026-11-28, after the reading of the records of the second answers: the first
item of the list "Left" waits for the owner on questions Q25 to Q27 of the section
below. The second and the third items are made by the records of the same answers in
the S2b parts of ADR-047 and ADR-061. The fourth is question Q25 of the S2b part of
ADR-061. The fifth is the addition that the S2b part of ADR-047 proposes, with its
questions Q24 to Q28.

Note of 2026-11-29, with the owner answers of that date: the first item now waits for
the commit that the section "Owner answers of 2026-11-29" names. The fourth is answered
by question Q25 (d) of the S2b part of ADR-061, and the fifth by questions Q24 to Q28 of
the S2b part of ADR-047, each with (a); each is recorded in its own ADR.

## Reading of the records of the second answers, 2026-11-28

Note of 2026-11-28. The status of this ADR had it set accepted by the commit that reads
the records of the second answers of 2026-11-28 in this ADR and in the S2b parts of
ADR-047 and ADR-061 against each other, if that reading leaves nothing. This section is
that reading. It was made after the run of ADR-047 decision 59 on Podman, which the S2b
part of ADR-047 records in its section "Run of decision 59 on Podman, recorded
2026-11-28", and it reads that run as well. It revises no decision. It leaves three
questions to the owner, so the ADR is not set accepted.

**What the three records agree on.**

- Questions Q15 to Q24 are each answered and recorded: Q15 to Q21 as decisions 54 to
  60, and Q22 to Q24 as decisions 61 to 63.
- The name of the set. The S2b parts of ADR-047 and ADR-061 name the same answers "the
  second set" of 2026-11-28, and this ADR names them "the second answers" of that date.
  The two names are one set of answers, and no heading is renamed.
- Decision 62 and ADR-047 decision 49. The record of the same answer in ADR-047 made the
  edit that decision 62 leaves to it: decision 49 there reads "the unit names no group
  of the host", with the note on a runtime that keeps the user (ADR-047 decision 58).
- Decision 64 and the records of ADR-061 decision 76 in ADR-061, ADR-044 and ADR-020.
  ADR-061 decision 76, with its notes at decisions 54, 65 and 67, the notes at ADR-044
  decisions 33 and 38 and the note at ADR-020 decision 34 say what decision 64 says, on
  each point that decision 64 words: the binary dials with the mutual-TLS dial that the
  kernel-side package exports, and the Unix dial of `internal/remotesuite` stays the
  dial of `plugin check`; it dials the unit name on port 7443; the throwaway kernel pair
  and the pin reach the runner container through its one bind, the run directory, as
  copies of mode 0600; and the network of the run holds the container under check and
  the runner container and nothing else, with no port published and no process of the
  host dialling.
- Decision 43 and ADR-061 decisions 70, 72 and 73. The command that renews the kernel's
  pair is `plugin renew-kernel`. The note at decision 43 names it, ADR-047 decision 60
  writes it into the table of the home, and `00:413` names it.
- Decision 42 and ADR-047 decisions 53 to 55. A line of the endpoint table holds an
  attempt value of 32 lower-case hexadecimal digits, and `plugin enable` replaces it.
- The image of the runner. Decision 64 names no image, and no sentence of this ADR
  depends on one. The point is question Q25 of the S2b part of ADR-061, with five
  options, and the one question is ADR-061's.

**The run on Podman.** No decision of this ADR rests on what the run of ADR-047 decision
59 shows. Decision 64 places the container under check and the runner on the network of
ADR-047 decision 32 and names no runtime, and the runner starts on that network and is
not attached from the no-network mode, so row P2-ATTACH of that run does not bear on it.
Rows R3-PODMAN-43 and R3-PODMAN-TARGETS stand. Row P4-UNIT of that run ran the unit of
the system's service manager over Podman, which row R3-PODMAN-TARGETS left not run, and
the instance read its key there under the user of the template.

**What the reading leaves.**

- Decision 61 adds to what option (a) of Q22 names: the case of decision 37, and two
  sentences, that a reconnect refused with `RESOURCE_EXHAUSTED` and no `aiops-reason`
  does not move the count of decision 18 that ends in `flapping`, and that it is told
  from a bound of decision 19 by the missing reason. Question Q25.
- Decision 64 words which package makes the dial as a reading of decision 60 and of
  ADR-063 decision 9, where ADR-061 decision 67 left the point to the revision of
  decision 27. The records agree, and the owner's answer names the runner and no
  package. Question Q26.
- The status of 2026-11-28 tied the acceptance of this ADR to the row of `plugin
  verify`, which decision 64 now holds, while the image of the runner and the network
  of a unit on Podman are still with the owner. Question Q27.
- Not a question, and due by a dated note in this ADR before the code of ADR-061
  decision 70 merges: ADR-061 decisions 70 and 72 take as an assumption that
  `sdk/remotehost` and `serve()` read `kernel.pem` when the instance starts and not
  again while it runs, and say that this ADR fixes what each SDK reads and when.
  Decisions 25 and 43 imply it, since the renewal restarts the units that it finds
  running, and no sentence of this ADR says it. The case of a dialler that holds the
  old kernel pair, which ADR-061 decision 70 asks of decision 37, is due with that note.

### Questions for the owner after the reading

Each question gives its options, the recommended one, why, and what it blocks.

**Q25. Does decision 61 hold as recorded, beyond the two edits that option (a) of Q22
names?** Option (a) of Q22 named two edits: the sentence of decision 56, and the note at
the third bullet of decision 31. The record of the answer added a case to decision 37,
since ADR-063 decision 29 asks a case of each part, and two sentences: a reconnect
refused with `RESOURCE_EXHAUSTED` and no `aiops-reason` does not move the count of
decision 18 that ends in `flapping`, and it is told from a bound of decision 19, which
carries the reason `bound` (decision 10) and fails the proxy at once, by the missing
reason.
- (a) Yes: decision 61 and the note at decision 37 stand as written.
- (b) Only the two edits that the option names stand. The sentence on `flapping`, the
  distinction from a bound and the added case are withdrawn by a dated note.
- Recommended: (a). The option says that the refused reconnect is "a dial that got no
  session" and is dialled again inside the budget. Without the distinction by the
  reason, the last bullet of decision 18 fails the proxy at once on a
  `RESOURCE_EXHAUSTED`, as on a bound, and the reconnect is not dialled again; the case
  is the one that ADR-063 decision 29 asks of every part. No message changes under
  either option. Blocks: the acceptance of this ADR, and with it the proxy and
  `serve()`.
- **Answered 2026-11-29, in the owner answers of 2026-11-29: (a)**, decision 65.

**Q26. Is the dial of `plugin verify` the existing TLS dial of the kernel-side package,
as decision 64 words it?** ADR-061 decision 67 left to the revision of decision 27 and of
ADR-044 decision 38 which package makes the dial. Decision 64: the TLS dial of decision
28, the one dial function that the kernel-side package exports (decision 60), given the
unit name and port 7443, the throwaway kernel pair and the throwaway pin;
`internal/remotesuite` keeps the Unix dial for `plugin check` alone. The note of the
same answers at ADR-044 decision 38 says the same.
- (a) Yes: the one TLS dial of decisions 28 and 60.
- (b) No: `internal/remotesuite` gains a TLS dial of its own for `plugin verify`.
  Decision 64 and the note at ADR-044 decision 38 change, and a second implementation of
  decision 21 is written.
- Recommended: (a). One implementation of decision 21 then serves a server and the
  check runner, as decision 60 and ADR-063 decision 9 have the kernel side, and the
  records of this ADR and of ADR-061 agree on it. Blocks: `Verify` of remote code, and
  the acceptance of this ADR.
- **Answered 2026-11-29, in the owner answers of 2026-11-29: (a)**, decision 66.

**Q27. Does the acceptance of this ADR wait for the image of the runner of `plugin
verify`, or for the answers on a unit on Podman?** The status of 2026-11-28 tied the
acceptance to the row of `plugin verify`, which decision 64 now holds. The image is
question Q25 of the S2b part of ADR-061, and a unit on Podman is questions Q29 to Q31 of
the S2b part of ADR-047.
- (a) No. The ADR is accepted once Q25 and Q26 are answered and the three records still
  agree. No sentence of this ADR names the image or a runtime: decision 64 names
  neither, and decision 36 leaves the forms of commands to ADR-061 and ADR-020.
  `Verify` of remote code waits for the image (ADR-061 decision 76), and the S2b part
  of ADR-047 for its own answers.
- (b) Yes. The ADR stays not accepted until the image is named and the channel of
  `plugin verify` has been run on a rendering of ADR-047 decision 32 for Podman.
- Recommended: (a). The ADR is then held only by what it words, and the code that rests
  on the image or on Podman waits by the texts that own those points. (b) holds
  `sdk/remote`, `sdk/remotehost`, the proxy and every command that reads or writes a
  credential for points that change no line of this ADR.
- **Answered 2026-11-29, in the owner answers of 2026-11-29: (a)**, decision 67.

### Edits made with this record, and left

Made: the status of this ADR; a note after the list "Left" of the section "Second owner
answers of 2026-11-28"; notes of this date at decisions 37, 61 and 64 that name
questions Q25 and Q26; and this section. The row of this ADR in the ADR table of `08`
§3 and the sentence on it at the head of the plugin record are brought to this record.
Its row in `00` §9 stays as it is (decision 53). In ADR-044, a note of this date at
decision 38 names question Q26. No other line of another ADR is edited.

Left, each named:

- the owner's answers to Q25 to Q27, by dated notes where an answer revises a line;
- after them, the commit that sets this ADR accepted: the status, and every line that
  the section "Owner answers of 2026-11-27" leaves to it;
- the dated note on when each SDK reads `kernel.pem`, with the case of a dialler that
  holds the old kernel pair, before the code of ADR-061 decision 70 merges.

Note of 2026-11-29, with the owner answers of that date: the first item is made by the
section "Owner answers of 2026-11-29". The second is the commit named there, whose
list "What the commit that sets this ADR accepted owes" gives each line with its file.
The third is still left.

## Owner answers of 2026-11-29

On 2026-11-29 the project owner answered every point that the records of 2026-11-28
had left open, in this ADR and in the S2b parts of ADR-047 and ADR-061, each with its
recommended option. A note that names "the owner answers of 2026-11-29" means this
set. This section records the three that this ADR words: questions Q25 to Q27 of the
section "Questions for the owner after the reading", each answered with (a). Each
decision below names the question it answers. Text of an earlier record is not
rewritten: a decision that an answer touches keeps its words and gains a note of
2026-11-29 that names the decision here. This record does not set the ADR accepted.

65. **Decision 61 stands as recorded** (Q25 (a)). Decision 61 and the note of
    2026-11-28 at decision 37 stand as written.
    - The two edits that option (a) of Q22 named stand: the sentence of decision 56, and
      the note at the third bullet of decision 31.
    - So do the three points that the record of that answer added. A reconnect refused
      with `RESOURCE_EXHAUSTED` and no `aiops-reason` does not move the count of
      decision 18 that ends in `flapping`. It is told by the missing reason from a
      bound of decision 19, which carries the reason `bound` (decision 10) and fails the
      proxy at once. Decision 37 holds the case of a reconnect whose `Hello` or
      `Session` is answered so: it is dialled again, the proxy does not fail, and the
      session is back inside the budget.
    - The notes of 2026-11-28 at decisions 37 and 61 that have these stand until the
      answer each gain a note that it is answered. No message changes. Option (b) is
      not chosen, so nothing is withdrawn.

66. **The dial of `plugin verify` is the one TLS dial of decisions 28 and 60** (Q26
    (a)). The bullet "The dial" of decision 64 stands as written: the runner dials with
    the TLS dial that the kernel-side package exports (decision 60), given the unit
    name on port 7443 as its endpoint, the throwaway kernel pair and the throwaway pin,
    and it gets a connection only after decision 21 has passed.
    - `internal/remotesuite` gains no TLS dial. It keeps the Unix dial, for `plugin
      check` alone (decision 60; ADR-044 decision 45), so the kernel side has one
      implementation of decision 21, which a server and the check runner share.
    - The note of 2026-11-28 at decision 64 that has the bullet stand until the answer,
      and the note of the same date at ADR-044 decision 38 that names this question,
      each gain a note that it is answered. The note of the second answers at ADR-044
      decision 38 holds as written.
    - Option (b) is not chosen: decision 64 and the note at ADR-044 decision 38 do not
      change, and no second implementation of decision 21 is written.

67. **The acceptance waits for Q25 and Q26 alone** (Q27 (a)). This ADR is accepted
    once Q25 and Q26 are answered and the three records still agree: this record and
    the records of the same answers in the S2b parts of ADR-047 and ADR-061. It does
    not wait for the image of the runner of `plugin verify` or for the answers on a
    unit on Podman.
    - No sentence of this ADR names the image or a runtime. Decision 64 names neither,
      and decision 36 leaves the forms of commands to ADR-061 and ADR-020. `Verify` of
      remote code waits for what ADR-061 decision 76 has it wait for, and the
      acceptance of the S2b part of ADR-047 is that part's own.
    - Both points were answered in this set, by question Q25 (d) of the S2b part of
      ADR-061 and questions Q29 to Q31 of the S2b part of ADR-047. The list below says
      what each changes here, and neither holds the acceptance.
    - Q25 and Q26 are answered by decisions 65 and 66. The three records of this set are
      written on the same base, each in its own text, so the reading of them against
      each other is made by the commit that sets this ADR accepted, and not by this
      record. That commit owes the edits of the list "What the commit that sets this ADR
      accepted owes" below.
    - Option (b) is not chosen: the ADR is not held until the image is named and the
      channel of `plugin verify` has been run on a rendering of ADR-047 decision 32 for
      Podman.
    - Note of 2026-11-29, after the acceptance: the sentence "No sentence of this ADR
      names the image or a runtime" does not hold as worded, and it is read so: no
      decision and no row of this ADR depends on the image of the runner or on a choice
      of runtime. The notes of 2026-11-29 at decisions 27 and 64 name the image; each
      names it as the answer to question Q25 of the S2b part of ADR-061, which ADR-061
      decision 78 records, and decides nothing here. Decision 64 names rootful Docker
      and Podman in its bullet "What was run" alone, and decisions 38, 57, 58 and 62
      name rootful Docker and rootless Podman with the user kept as the runtimes and
      mappings of runs and of their rows; what decision 62 decides holds on every
      runtime, and the case of decision 37 on the modes runs on each runtime and mapping
      that ADR-047 decision 14 admits. ADR-061 decision 78 lists the row of `plugin
      verify` in decision 27 among its words that change: the change is its note at
      decision 27, and the row keeps its words, as "do not change for it" in the list
      below has it. The section "Reading of the records of the owner answers of
      2026-11-29, and acceptance" reads the image half of the sentence the same way. The
      condition of this decision holds as it did, and the acceptance stands.

**The other answers of the set** are recorded in their own ADRs. What each changes in
this ADR:

- Question Q25 of the S2b part of ADR-061, with (d): the runner container of `plugin
  verify` runs from the image of the kernel container that `image.yaml` of the home
  names, with the suite binary bound in read-only. Nothing is added to a release, and
  a host whose home names no image gets `not-run`. The one point that was not run for
  it, a bound binary in the place of the entry point of an image with no base layer,
  is run before `Verify` is written. The row of decision 27 and decision 64 name no
  image and do not change for it (decision 67). One phrase of both, that the
  throwaway kernel pair and the pin reach the runner container "through its one bind,
  the run directory", is read with the answer: the pair and the pin reach it through
  the run directory, and what else is bound into the runner container is ADR-061's.
  Edits, each by a note of this date: decisions 27 and 64.
- Question Q24 of the S2b part of ADR-047, with (a): `sidecars-static` holds each name
  that a check refused for want of a line and asks for the check again on the waits of
  decision 18, through the key of decision 49. The option adds a case to "what clears a
  report" of decision 18, which gains a note of this date.
- Question Q25 of the S2b part of ADR-047, with (a): a consumer says in its need which
  instance it waits for, by an intercept config type that lists instance names, and the
  provider reads the names; the kernel does not change. The option asks this ADR,
  which owns the proxy, for the need of the proxy: the plugin id of its artifact. The
  same note at decision 18 says it, and that the point was read and not run.
- Question Q26 of the S2b part of ADR-047, with (a): `sidecars-static` reads the home
  from the key `cmdline` of `launch` and injects three keys. Decision 49 gains a note
  of this date. `03:113` and the note at ADR-063 decision 39 gain `cmdline` with the
  record of that answer.
- Questions Q27 and Q28 of the S2b part of ADR-047, each with (a): a table that cannot
  be read or is not the closed form leaves no instance ready at that answer, and the
  proposed values of the definition, `ErrNotReady` among them, are accepted. A proxy
  whose instance is not ready is PENDING, as decision 18 has it, and no line changes.
  What the proxy does when `Endpoint` returns `ErrNotReady`, which decision 62 of that
  part asks of this ADR, is no answer of the set, and it is left below.
- Questions Q29 to Q31 of the S2b part of ADR-047, with (a), (a) and (b), on a unit on
  Podman: the rootless Podman of the site user for remote code, rootful Podman refused
  by name, the kernel container on an internal network of its own, and two rendered
  systemd units per id. The case of decision 37 on the modes runs on each runtime and
  mapping that ADR-047 decision 14 admits, so it follows the narrowing with no edit.
  Decision 64 names no runtime. The rows of the section "Runs after the answers of
  2026-11-28", those on rootful Podman among them, stand as records of what was run.
  No line changes.
- ADR-063 decision 36, whose cap for `sdk/testkit/expectfail` is 150 lines, and the
  two exceptions to ADR-063 decision 29 that the owner did not accept: no line of this
  ADR names either.

**What the commit that sets this ADR accepted owes.** Lines are cited here at commit
`62675bd`, the base of this record, and each was read there. These are the edits that
the records of 2026-11-27 and 2026-11-28 leave to that commit: the first item of the
list "Left to later commits" of the section "Owner answers of 2026-11-27", which takes
its edits from the list "With no question" of the section "Edits on acceptance" and
from the last item of "Consequences"; and the status, with the two lines that each
later record brought to where this ADR stands. Each line of `docs/architecture/` and
of the community record below is the line that the section "Owner answers of
2026-11-27" cites at `bbfd839`. The plugin record,
`docs/design/plugin-system-2026-11.md`, is cited by section, with its line at
`62675bd` in words.

- `docs/adr/ADR-041-remote-protocol.md`, lines 3 to 62: the status reads accepted,
  with the date, provisional by its row and ratified at S5 and S4b as decision 35 has
  it.
- `docs/architecture/00-decisions.md:779`, the row of ADR-041 in `00` §9: accepted,
  provisional, with the date, and its ratifications at S5 and S4b kept (decision 53).
- `docs/architecture/08-profiles-roadmap-adrs.md:1175`, the row of ADR-041 in the ADR
  table of `08` §3: from open to accepted, provisional, with the date, and its
  ratifications at S5 and S4b kept, reworded in place with no line added or removed.
- The lines that are to name ADR-041 as accepted for S2b:
  `docs/architecture/01-c1-system-context.md:383`,
  `docs/architecture/03-c3-kernel.md:629`, `docs/architecture/05-c3-pillars.md:845`,
  `docs/architecture/06-c3-chatops-oncall.md:805` and
  `docs/design/community-first-2026-11.md:164`.
- `docs/design/plugin-system-2026-11.md` §18, the row of ADR-041, which is line 651 of
  the plugin record at `62675bd`: amended and marked with the date and this ADR
  (ADR-063 decision 4).
- `docs/architecture/02-c2-containers.md:483`, item 25 of `02` §6: the item is closed,
  and its last words, "the item closes when ADR-041 is accepted", say that it closed,
  with the date.
- The sentence on ADR-041 in the list of amendments at the head of the plugin record,
  before its §1, which is line 17 of the plugin record at `62675bd`: it is brought to
  the acceptance, as each record of this ADR has brought it to where the ADR stood.

Not that commit's, from the same list, each with the commit that the list names: the
count of the launch keys and the line of `dist/dist.yaml`, with the commit that adds
the key of decision 49; the catalogue rows of `sidecars`, `00:219` and plugin record
§5, with the S2b part of ADR-047; and the row of the gRPC runtime of the Python SDK in
the licence record, with the commit that first uses it. Made since: the rows of
`remote/` in the home table and the exception to the mode 0600, by decisions 28 and 43
of the S2b part of ADR-047 with a note at its decision 14; and the command that renews
the kernel's pair, `plugin renew-kernel`, by the note at decision 43 and by `00:413`.
The dated note at ADR-063 decision 55 is not due: the first run of decision 38 left the
form of decision 20 as written.

**Edits made with this record.** In this ADR: the status; the mark at each of Q25 to
Q27; notes of 2026-11-29 at decisions 18, 27, 37, 49, 61 and 64, after the list "Left"
of the section "Second owner answers of 2026-11-28" and after the list "Left" of the
section "Reading of the records of the second answers, 2026-11-28"; and this section.
In ADR-044: a note of this date at decision 38, that question Q26 of this ADR is
answered. Two lines that state where this ADR stands are brought to this record: its
row in the ADR table of `08` §3, reworded in place with no line added or removed, and
the sentence on it in the list of amendments at the head of the plugin record. Its row
in `00` §9 stays as it is until the commit that sets the ADR accepted. No line of
ADR-047 or ADR-061 is edited: no answer recorded here names one.

Left, each named:

- the commit that sets this ADR accepted, after it has read the records of the owner
  answers of 2026-11-29 in this ADR and in the S2b parts of ADR-047 and ADR-061
  against each other: the edits of the list above. Two points are for that reading.
  The S2b part of ADR-061 names the image as an edit of the row of decision 27
  (`docs/adr/ADR-061-commands.md:4560-4561` and `:4680-4681` at `62675bd`), where
  decisions 64 and 67 have the row name no image. The note of this date at decision
  18 makes what the list "What this record asks of the other texts" of the second set
  in the S2b part of ADR-047 asks of this ADR with its questions Q24 and Q25, and the
  note at decision 49 states the third inject of its question Q26. Where the record
  of those answers in ADR-047 makes the same notes, one of each is kept;
- what the proxy does when `Endpoint` of `sidecars` returns `ErrNotReady`, which
  decision 62 of the S2b part of ADR-047 asks of this ADR: an addition to decision 18,
  proposed and accepted as decision 35 has it, before the proxy merges;
- whether a fake of `sidecars` is on the list of the key of decision 49, with the minor
  of `launch` that adds that key (decision 61 of the S2b part of ADR-047);
- the point that question Q25 (a) of the S2b part of ADR-047 read and did not run, that
  the proxy can declare its need of `sidecars` with the plugin id of its artifact,
  before the proxy merges;
- the dated note on when each SDK reads `kernel.pem`, with the case of a dialler that
  holds the old kernel pair, before the code of ADR-061 decision 70 merges.

Not edited. Decisions 56, 61 and 64 keep their words, with the notes above, and the
rows and readings of the sections of runs stand as records of what was run. Questions
Q25 to Q27 keep their text, with each marked answered. The lines of the S2b parts of
ADR-047 and ADR-061 that cite this ADR as not accepted stand: it is not accepted. An
option that the owner did not choose edits nothing.

Note of 2026-11-29, after the reading of the three records of that date: the first item
of the list "Left" above is made by the section "Reading of the records of the owner
answers of 2026-11-29, and acceptance" below. The other items are still left.

## Reading of the records of the owner answers of 2026-11-29, and acceptance

Note of 2026-11-29. By decision 67 this ADR is accepted once questions Q25 and Q26 are
answered and the three records of the owner answers of 2026-11-29 still agree: this
record and the records of the same answers in the S2b parts of ADR-047 and ADR-061. The
three were written on the same base, each in its own text, and decision 67 leaves the
reading of them against each other to the commit that sets this ADR accepted. This
section is that reading. It was made with the three records on one tree, and after the
runs of the same date that those two parts record: the section "Run of decision 79,
recorded 2026-11-29" of the S2b part of ADR-061, and the section "Runs on Podman after
the answers of 2026-11-29, recorded 2026-11-29" of the S2b part of ADR-047. It revises
no decision. It finds that the three records agree and that no result of those runs
touches a decision of this ADR, so the ADR is accepted.

**What the three records agree on.**

- Questions Q25 to Q27 are each answered and recorded, as decisions 65 to 67, and no
  question of this ADR is open. The S2b part of ADR-061 records its answer to its
  question Q25 as decisions 78 and 79, and the S2b part of ADR-047 records its answers
  to its questions Q24 to Q31 as decisions 63 to 70.
- The row of `plugin verify` in decision 27 and the image of the runner. The record in
  ADR-061 names that row among the words that its answer changes (ADR-061 decision 78),
  and it changes them by a dated note at decision 27, which follows the note of this
  record there; neither record edits the row. Both notes keep the transport and the
  identity of the row as decision 64 has them. Both read "through its one bind, the run
  directory" the same way: the throwaway kernel pair and the pin reach the runner
  container through the run directory, its one writable bind, and its other bind holds
  the suite binary, read-only, which this record leaves to ADR-061 and ADR-061 decision
  78 fixes. The note of ADR-061 at decision 27, like the note of this record at decision
  64, names the image as ADR-061 decision 78 has it. The sentence of decision 67, "No
  sentence of this ADR names the image or a runtime", is read with both notes: no
  decision and no row of this ADR names the image or depends on one, and the dated notes
  at decisions 27 and 64 that name it cite ADR-061 decision 78 and decide nothing here.
  The point that the list "Left" of the section "Owner answers of 2026-11-29" leaves to
  this reading is closed with no edit of a decision.
- Question Q26 and the dial. Decision 66 has the runner dial with the one TLS dial of
  decisions 28 and 60. The record in ADR-061 says that the answer settles the package of
  the dial where its decision 67 left it, and that no line of that part changes for it.
  ADR-044 decision 38 holds two notes of this date, one from each record: the one of
  this record says that Q26 is answered, and the one of ADR-061 names the image of the
  runner. They answer two questions, and both stand.
- Questions Q24 and Q25 of the S2b part of ADR-047. The note of this date at decision 18
  makes what ADR-047 decisions 63 and 64 and its list "What this record asks of the
  other texts" ask of this ADR: a name with no line is held and the check is asked again
  on the waits of decision 18, 5 s doubling to 60 s, through the key of decision 49; and
  the proxy declares its need of `sidecars` with the plugin id of its artifact, read and
  not run. The record in ADR-047 edits no line of this ADR, so decision 18 holds one
  note of this date and not two.
- Question Q26 of the S2b part of ADR-047. The note of this date at decision 49 and
  ADR-047 decision 65 say the same: `cmdline` is the third inject of `sidecars-static`,
  no binding list changes and the count of consumer-bound keys stays as decision 49 has
  it. `03:113` and the note at ADR-063 decision 39 name `cmdline` by the record in
  ADR-047, and this ADR holds one note on it.
- Questions Q27 and Q28 of the S2b part of ADR-047. `ErrNotReady` is a value of the
  definition `sidecars`, accepted with ADR-047 decision 67. What the proxy does when
  `Endpoint` returns it is an addition to decision 18 that ADR-047 decision 62 asks of
  this ADR; both records leave it, before the proxy merges, to be proposed and accepted
  as decision 35 has it.
- Questions Q29 to Q31 of the S2b part of ADR-047. Rootful Podman is refused by name for
  remote code, and decision 14 of that part is narrowed for it. Decision 64 names no
  runtime, and the case of decision 37 on the modes runs on each runtime and mapping
  that ADR-047 decision 14 admits, so it follows the narrowing with no edit. The record
  in ADR-047 says that by Q27 (a) the acceptance of this ADR does not wait for those
  answers, and the record in ADR-061 that `Verify` of remote code waits for the
  acceptance of this ADR by its decision 69. Both agree with decision 67.
- ADR-063 decision 36, whose cap for `sdk/testkit/expectfail` is 150 lines, and the two
  exceptions to ADR-063 decision 29 that the owner did not accept name no line of this
  ADR in any of the three records.

**The runs of the same date touch no decision of this ADR.** The run of ADR-061 decision
79 completed the mutual TLS of decision 20 from the runner container by the unit name on
port 7443 of the network of a unit, on rootful Docker and on the rootless Podman of the
site user, with the stand-ins of row VC-C (rows RD-TLS and PV-R1-RUNNER of that part).
Both comparisons of decision 21 refused a wrong pin, another id and a dialler that holds
a pair the instance does not trust (rows RD-PIN and PV-R1-PIN), as rows VC-PIN, R1-A4
and R1-A7 did. On every handshake `grpcio` logged that the server name that the dialler
sends, the unit name, matches no name of the certificate of the instance, which names no
host: its one URI name is `aiops://plugin/<plugin id>` (decision 20); no handshake was
refused for it, and decision 21 compares the pin and builds no chain. The four points
that the run brings back are questions Q26 to Q29 of the S2b part of ADR-061, on the
user, the condition of `not-run`, the paths and the label of the runner container, and
each names words of ADR-061 and ADR-044 and none of this ADR. The runs on Podman of the
S2b part of ADR-047 bring back its questions Q33 and Q34, on its decisions 51 and 36,
and the record of its decision 70 its question Q32; none names a line of this ADR.

**The ADR is accepted on 2026-11-29** (decision 67). Q25 and Q26 are answered (decisions
65 and 66), and the three records agree. The ADR is provisional by its row in the ADR
table of `08` §3: it is ratified at S5 for the policy callbacks and at S4b for one
tenant per connection and activations across replicas (decision 35). It is accepted
before the code of groups 1 to 3 of ADR-063 decision 30 and of the exit harness merges
into `main`, as ADR-063 decision 2 has it. Each piece of code that this ADR blocked
still merges only once every other text that governs it is accepted, the S2b part of
ADR-047 among them (ADR-063 decision 2; ADR-061 decision 69).

**Edits made with this record.** In this ADR: the status; a note after the list "Left"
of the section "Owner answers of 2026-11-29"; and this section. The edits that the list
"What the commit that sets this ADR accepted owes" of that section gives, each in place
and with no line added or removed where the list says so:

- `docs/architecture/00-decisions.md:779`, the row of this ADR in `00` §9: accepted
  2026-11-29, provisional, with its ratifications at S5 and S4b kept, and the path of
  this ADR;
- `docs/architecture/08-profiles-roadmap-adrs.md:1175`, its row in the ADR table of `08`
  §3: accepted 2026-11-29, provisional, with its ratifications kept;
- `docs/architecture/01-c1-system-context.md:383`,
  `docs/architecture/03-c3-kernel.md:629`, `docs/architecture/05-c3-pillars.md:845`,
  `docs/architecture/06-c3-chatops-oncall.md:805` and
  `docs/design/community-first-2026-11.md:164`: each names this ADR as accepted for S2b
  and provisional, the last marked as amended;
- `docs/architecture/02-c2-containers.md:483`, item 25 of `02` §6: the item closed on
  2026-11-29, when this ADR was accepted;
- `docs/design/plugin-system-2026-11.md`, the row of this ADR in §18, amended and marked
  with the date and this ADR (ADR-063 decision 4), and the sentence on this ADR in the
  list of amendments at the head of the record, brought to the acceptance.

In ADR-061, a dated note at the acceptance order of its S2b part, where decision 69 has
code wait for the acceptance of this ADR. No other line of ADR-061 and no line of
ADR-047 or ADR-044 is edited.

Not that commit's, as the same list names them, each with its own commit: the count of
the launch keys and the line of `dist/dist.yaml`, with the commit that adds the key of
decision 49; the catalogue rows of `sidecars`, `00:219` and plugin record §5, with the
S2b part of ADR-047; and the row of the gRPC runtime of the Python SDK in the licence
record, with the commit that first uses it.

Left, each named:

- what the proxy does when `Endpoint` of `sidecars` returns `ErrNotReady`, which ADR-047
  decision 62 asks of this ADR: an addition to decision 18, proposed and accepted as
  decision 35 has it, before the proxy merges;
- whether a fake of `sidecars` is on the list of the key of decision 49, with the minor
  of `launch` that adds that key (ADR-047 decision 61);
- the point that question Q25 (a) of the S2b part of ADR-047 read and did not run, that
  the proxy can declare its need of `sidecars` with the plugin id of its artifact,
  before the proxy merges;
- the dated note on when each SDK reads `kernel.pem`, with the case of a dialler that
  holds the old kernel pair, before the code of ADR-061 decision 70 merges;
- the ratification at S5 and at S4b (decision 35).

Not edited. The decisions of this ADR keep their words, with their notes, and the rows
and readings of the sections of runs stand as records of what was run. The lines of the
S2b parts of ADR-047 and ADR-061 that cite this ADR as not accepted are dated text and
stand as of their dates; the note of this date in ADR-061 says that it is accepted.

Note of 2026-11-29: open item O11 of the community record §9, the instance identity of a
remote plugin on a single-tenant self-host, is the point of item 25 of `02` §6, and the
edits of the list above did not name it. It is closed with the same date and marked as
amended, as `docs/design/community-first-2026-11.md:164` is.

Note of 2026-11-30, with the acceptance of the S2b part of ADR-047 on that date (its
section "Acceptance of the S2b part, 2026-11-30"): the code that this ADR blocked no
longer waits for that part, which the paragraph "The ADR is accepted on 2026-11-29"
above names among the texts that govern it. Of the list "Not that commit's" above, the
catalogue rows of `sidecars` in `00:219` and plugin record §5 were left to that part;
its edits on acceptance do not name them, and they are still left. The items of the list
"Left" above are still left.

Note of 2026-11-30, after the acceptance of the S2b part of ADR-047: the catalogue rows
of `sidecars` in `00:219` and plugin record §5 are edited, each with `Report(name,
attempt)` beside `Endpoint(name)` (decision 18), as the note of that date at the end of
the section "Acceptance of the S2b part, 2026-11-30" of ADR-047 records. Of the list
"Not that commit's" above, the count of the launch keys, the line of `dist/dist.yaml`
and the row of the gRPC runtime of the Python SDK in the licence record are still left,
each with its own commit.

Note of 2026-12-05: the owner answers of 2026-12-05 on group 2, which the tenth addition
under decision 35 records, answer the first two items of the list "Left" above and the
same two items of the list "Left" of the section "Owner answers of 2026-11-29": what the
proxy does when `Endpoint` of `sidecars` returns `ErrNotReady` (answers G2-Q1 and
G2-QD), and whether a fake of `sidecars` is on the list of the key of decision 49, which
no fake is (answer G2-Q2). The point that question Q25 (a) of the S2b part of ADR-047
read and did not run is still left: it is the first case of the proxy value in group 2,
and if it fails the work stops (ADR-063 decision 33). The other items are still left.

## Questions for the owner after the addition of 2026-11-30

Note of 2026-11-30. The addition of that date under decision 35 records the owner
answers of 2026-11-30 on group 1. Two points that those answers do not settle are put
to the owner here. Each question gives its options, the recommended one, why, and what
the answer blocks. An option that changes a written line names the line. Nothing was
run for them.

**Q28. How does the version that `Identify.version` carries reach `Serve`?** Answer 4
has the `main` of a remote Go plugin, which the remote Go form of the template writes
in group 3, pass that version, and it gives the signature
`remotehost.Serve(ctx, plugin, manifest []byte, adapters ...remote.Adapter) error`.
The signature names no parameter for the version, and the `kernel.Plugin` that the
question of answer 4 proposed for `plugin` holds none (`sdk/kernel/root.go:21-31`). By
decision 6, `Identify.version` is the `version` of the `plugin.yaml`, and the kernel
compares it with the `version` of the kept manifest.
- (a) `Serve` takes the version as a parameter of its own, after `plugin`:
  `remotehost.Serve(ctx, plugin kernel.Plugin, version string, manifest []byte,
  adapters ...remote.Adapter) error`. The `main` passes the `version` of its
  `plugin.yaml`.
- (b) `plugin` is a value of a type of `sdk/remotehost` that holds the `kernel.Plugin`
  and the version, and the signature of answer 4 stands as written.
- (c) `Serve` reads the version from the manifest bytes, with the reader of the
  volatile marks of answer 4, and the `main` passes it nowhere else. The signature of
  answer 4 stands as written, and its words that the `main` passes the version change.
- Words that change, by a dated note: the bullet "The entry of `sdk/remotehost`" of
  the addition of 2026-11-30 under decision 35.
- Recommended: (a). The `main` passes the version, as answer 4 has it, with one
  parameter and no new type, and `plugin` stays the `kernel.Plugin` that
  `plugin.Define` returns. By decision 6 a version that differs from the `version` of
  the kept manifest gets `Bye` with `protocol` at `Identify`, with both values logged,
  so a `main` out of step with its `plugin.yaml` fails at its first session. (c) keeps
  one source for the version and the digest, at the cost of words of answer 4.
  Blocks: the commit of `sdk/remotehost` that fixes the signature of `Serve` (ADR-063
  decision 33), and the remote Go form of the template in group 3.
- **Answered 2026-12-01, in the owner answers of 2026-12-01 on group 1: (a)**, the
  addition of that date under decision 35. The `main` keeps the version in step with
  its `plugin.yaml`, and `plugin check` and `Identify` catch a drift.

**Q29. Which numbers do the fields of the messages of a definition's proto carry?**
Answer 1 gives the messages of a method, `<Method>Request` and `<Method>Reply`, with
one snake_case field per Go parameter after the context and per result before the
error, and it has the record fix the names of unnamed results. It gives no field a
number. A field number is on the wire, and by decision 35 a field changes only by a
dated addition, so the addition of 2026-11-30 does not fix one. The adapter generator
reads the proto and the Go interface of a definition, and its cases and the protos of
`echoers` and `stampers` at their `contrib` minor need the numbers.
- (a) Each message numbers its fields from 1 in the order of the Go signature: the
  request in the order of the parameters after the context, the reply in the order of
  the results before the error. The adapter generator refuses a definition proto whose
  numbers differ. `EchoRequest.msg`, `StampRequest.body`, `EchoReply.result` and
  `StampReply.result` are each field 1.
- (b) The author of each definition proto writes its numbers, and the adapter
  generator takes them from the descriptor and does not check them against the Go
  signature.
- Words that change, by a dated note: the bullet "The proto of a definition" of the
  addition of 2026-11-30 under decision 35.
- Recommended: (a). The proto then follows from the Go interface, so the generator
  checks one against the other and no number is chosen by hand. A change to the
  parameters or results of a method breaks its Go callers and implementers, so it
  needs a new major of the definition, and the numbers hold within a major. Blocks:
  the cases of the adapter generator that write the adapter of a `contrib` definition,
  and the protos and generated Go of `echoers` and `stampers` at their `contrib` minor
  (ADR-063 decisions 14 and 44).
- **Answered 2026-12-01, in the owner answers of 2026-12-01 on group 1: (a)**, the
  addition of that date under decision 35.

**Edits made with this section.** In this ADR: this section; the status, at its list
of answers, its count of open questions and its sentence on the addition of
2026-11-30; and in that addition, the bullet "The proto of a definition", which no
longer numbers the fields, and the bullet "The entry of `sdk/remotehost`", which names
Q28. No other line of this ADR is edited.
