# ADR-067: Scope of S6a (the plugin manager and the index in their single-site form)

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point marked **[D]** would have
  been a question to the owner and is decided under that delegation, with its options. Each decision was read against
  the architecture texts and the ADRs that hand it here; the section "What the reading changed" lists where the plan
  of the step did not hold.
- Scope: roadmap step S6a (`08-profiles-roadmap-adrs.md` §2.2). It also decides the S6a part of ADR-048, the index
  format 1.0, and carries out decisions 15 and 25 of ADR-062, the end of the enable socket.
- Builds on: ADR-020, ADR-042, ADR-044, ADR-047, ADR-048, ADR-060, ADR-061, ADR-062, ADR-064, ADR-065. It reads
  ADR-066, which is proposed, and changes one sentence of its decision 19.
- Citations: `00`, `02`, `03`, `07` and `08` are the files of `docs/architecture/` with those numbers, by section.

## Context

`08` §2.2, "Rows, S6a" and "Exit, S6a", and `00` §7.2 fix what is built and the exit. ADR-060 decision 41, ADR-061
decisions 17, 19, 32 and 38, ADR-047 decision 13 and ADR-062 decision 15 leave points to "the ADR of S6a". The common
rules (definition shape, test first, line caps, review rounds) are those of ADR-064 decisions 6, 44, 45 and 52.

Two texts disagree. ADR-062 decisions 15 and 25, answers of the owner, have the commit that moves the four commands to
`admin-api` remove `reload-socket`, its consumer binding, its vet entries and its wire types. `02` §2.3 has every
plugin operation reach `kernel-api` as an "HTTPS API with an OIDC subject or service token". Decision 19 of the
proposed ADR-066 gives a site with no identity issuer no credential, and so asks S6a to keep the socket there.
`aiops-only` composes no `auth` either, so no service token is minted in it (`03` §10 A13). Without a decision such a
site would lose the live `enable` that ADR-060 decision 48 brought to it. Decisions 9 to 12 settle it.

## Decision

### The manager

1. **Where the rows sit [D].** The row `operations` joins `aiops-selfhost`. (a) `aiops-core`; (b) `aiops-base`; (c)
   `aiops-selfhost`. Taken: (c). It links upstream modules, which ADR-054 decision 23 keeps out of `aiops-core`, and
   `aiops-base` takes such a row only from the base provider allow-list. The file-backed manager is the self-host
   form. `plugin-manager`, `plugin-index` and `plugin-inventory` stay in `aiops-core` (`00` §4.4); where no
   `operations` is composed the first two are PENDING and say so. `aiops-cli` disables `plugin-manager`, as it
   disables `reload-socket`.
2. **Who writes the files [D].** With no process on the home, `aiopsctl` writes them. With one that answers, the
   manager writes them in the kernel and submits, through the same library, which then submits in process. (a)
   `aiopsctl` always writes, and the manager only submits; (b) as stated. Taken: (b): it keeps "every plugin operation
   goes through `plugin-manager`" (`02` §2.3) for the write as well as for the submission, and the offline path of
   `08` §1.5. In a container the manager needs these paths of the home writable, and no other: `profiles/`,
   `bundles/`, `content/`, `verified/`, `remote/`, `snapshot/`, `index/` and `write.lock`. `trust.yaml` and
   `operator/` stay read-only, so no kernel adds a signer, an index or an operator to those it trusts; `trust add`,
   `index add` and `dist use` stay commands of `aiopsctl` alone. The binds are read-write ones of those directories
   over the read-only home, as `run/` is bound today, and one of the file `write.lock`, which nothing replaces.
   `sidecars.json`, which a rename replaces in the home itself, moves to `remote/sidecars.json` in the commit that
   builds the manager, and is read at the old path where the new one is absent. That commit edits the table of ADR-047
   decision 13.
3. **The write lock.** The manager takes the same `flock` of `write.lock` for the whole of an operation (ADR-061
   decision 19). `aiopsctl` holds no lock while it asks the manager.
4. **Artifacts and registry credentials [D].** No registry credential reaches the kernel (`00` §3.3, §5.4). (a) The
   kernel reads them; (b) anonymous pulls only; (c) `aiopsctl` pulls with the caller's credentials. Taken: (c), and
   (b) for a caller that is not on the host. `aiopsctl` writes the artifact and its referrers as an OCI layout into
   `incoming/sha256-<hex>/` of the home and names the digest in its request; the manager reads that directory, by the
   digest and never by a path of the request, and verifies it as it verifies a pull. `aiopsctl` removes the directory
   when the request ends, and a leftover at its next run, so the kernel mounts `incoming/` read-only. A pull of the
   manager itself, and its reading of an index, goes through `dialer`, with no credential; with no `dialer` the
   manager takes a layout alone.
5. **Stopping a unit [D].** `Unit` of the toolbox is not carried in a server. `disable` and `remove` of remote code
   return `not-stopped` with the command, and `aiopsctl` runs it when it asked. (a) Carry the container runtime in the
   server; (b) as stated. Taken: (b): the kernel launches and stops no plugin process (`08` §4.1). The label of an
   instance's directory (ADR-047 decision 56) is written by `plugin start` as today, and not by the manager. After an
   install `aiopsctl` writes it too (the note of 2026-12-25).
6. **What the manager may name.** The profile of its own process alone (ADR-061 decision 17). It refuses to disable or
   remove itself, a required row, the last provider of a bound key, and, for the same reason, a row that the requests
   of the site need: `admin-api`, `http-server`, `identity`, and the last enabled row that vouches for a caller, of
   `identity-oidc` or `identity-site-operator` (made one rule on 2026-12-24: the last `identity-oidc` could be disabled). The refusals are those of ADR-061 decision 17, and the text that names `reload-socket` leaves with the
   row.
7. **`plugin-manager/changed` [D].** The definition `pluginManager` owns it: an event, access open, not remote. The
   manager emits it after each completed operation. An operation of `aiopsctl` with no process has no listener to
   tell.
8. **Audit.** The manager writes one row per operation, after its outcome: the caller, the operation, the target, the
   digest and the outcome. A write that `aiopsctl` made with no process is in no chain at that moment; the digest and
   the signers of the generation that the next boot commits are (`08` §1.5).

### The host path once the socket goes

9. **The site operator is a caller of its own, and the site is its issuer [D].** `aiopsctl` on the host proves that it
   runs as the site user, by a service token that the site issues to itself.
   - **The key.** `aiopsctl` makes an ECDSA P-256 key pair in `<home>/operator/`, `site.key` and `site.pub`, at the
     first of the four commands that finds none. The directory has mode 0700 and the files 0600, in a home that the
     site user owns (ADR-047 decision 14). `aiopsctl` refuses a home of another owner, root included. So who may use
     the key is who may open the socket today (ADR-062 decision 5), and "What the checks leave" there holds word for
     word.
   - **The token.** A JWT, ES256, made for one request and sent as a bearer token: `iss` is `aiops-site:<key id>`,
     `sub` is `site-operator`, `aud` is the SHA-256 of the certificate of the listener that it is sent to (decision
     10), and `exp` is at most 60 s after `iat`. It is written nowhere.
   - **The verifier.** A new row `identity-site-operator` of `aiops-selfhost`, a contribution to `identities`. It
     reads `site.pub` at each request, as the proxy reads a pin at each dial, and rejects a token of any other key,
     audience, algorithm or time. `identity-service-token` goes on rejecting every token where no `auth` is composed
     (`03` §10 A13; `07` §8.2). Hosted composes no `aiops-selfhost`, so it has no such caller.
   - **What it may do.** The caller is of the tenant `default`, the one tenant of `aiops-selfhost` (`00` §4.4), and is not
     one that is verified for approvals. `authz`
     gives it one permission, `platform.plugins`, which this decision adds and which the role `platform-admin` holds
     too: the routes of decision 10. It reads and writes no binding, platform user, secret or tenant data. An OIDC
     subject that is spelled `site-operator` is another caller: `Caller` says which verifier made it, and `authz`
     reads that.
   - **Rotation and revocation.** Remove `operator/`: the next request with the old key is rejected, and the next
     command makes a pair. The key has no expiry, as the other key pairs of a single-tenant self-host.
   - The class enters the table of `00` §5.4 before the row is built:

     | Credential | Holder | Lifetime | Revocation | Blast radius |
     |---|---|---|---|---|
     | Site operator key pair of a self-host (S6a; ADR-067 decision 9) | `aiopsctl` as the site user: a key pair in `operator/` of the home, made at first need. The kernel verifies with the public key. Each request carries a token of at most 60 s, bound to the certificate of the running process | no expiry; rotated by removing it | remove `operator/` of the home; read at every request | the plugin operations of that one site, which its holder, the owner of the home, can already make by its files. It approves nothing |

   Options: (a) as stated; (b) the socket stays as the host's path to the manager, with the peer check in place of a
   token; (c) such a site writes files and restarts; (d) the release ships an OIDC issuer for it; (e) a client
   certificate on the listener; (f) one long-lived token in a file. Taken: (a). (b) is answer (b) of ADR-062 question
   Q7, which the owner did not take. (c) takes the live `enable` of ADR-060 decision 48 away. (d) adds an upstream,
   and its subject would count as an approver. (e) is a way to authenticate that `02` §2.3 does not write. (f) is a
   secret that works wherever it is copied to.
10. **The route [D].** `/v1/admin/plugins/*` on the internal listener, over HTTPS, as `02` §2.3 and `03` §8.8 write.
    - From this step the internal listener serves TLS. With no certificate in its row config, `http-server` makes a
      self-signed one in memory at each start and writes it, with the port that it opened, to `run/admin.json`, mode
      0600. Only the site user can write in `run/`. `aiopsctl` dials the loopback at that port and accepts that
      certificate and no other, so nothing else that holds the port is taken for the kernel, or learns a token that
      the kernel takes.
    - A kernel in a container joins the routed network of ADR-047 decision 15 from this step, not from S7, and its
      internal listener is published on the loopback of the host, at the same port.
    - The requests are these, each with a body of at most 4,096 bytes and no field that names a tenant:

      | Request | Body | Answers |
      |---|---|---|
      | `GET /v1/admin/plugins`, `POST .../inspect`, `POST .../search` | none; a spec; a query | the listing of the inventory; what the library answers |
      | `POST .../enable`, `POST .../disable` | the row | the result of the generation |
      | `POST .../install` | the spec or the digest under `incoming/`, and the index where one is named | the verdict of the gate, and the result |
      | `POST .../remove`, `POST .../purge` | the id of the artifact or the plugin | the result; the namespaces |
      | `GET .../operations/<id>` | none | the result of that operation, once it is final |
      | `GET .../drained` | none | the members of ADR-062 decision 28 |

    - A result is the rendering of ADR-062 decision 7, field for field, written twice as it is on the socket: as it
      stands once it has an id, and final. Its types move from the wire of `reload` to the definition `pluginManager`;
      the type that reads `status.json` stays in `reload`.
    - An operator with an issuer sends an OIDC token to the same routes, from any host that reaches them; the
      permission is `platform.plugins`, by the role `platform-admin`.
    - The outcomes are those of the table of ADR-062 decision 11, row for row. `run/process.lock` and `status.json`
      decide whether a process runs the profile (decisions 9 and 24 there). With none, `aiopsctl` writes and answers
      `not-running`. A process that runs it and opens no connection within `--connect-wait` leaves it to `aiopsctl` to
      write the files and to answer `restart-required`. The refusals before an id exists keep their causes in the body
      of the answer: 401 and 403 stand for `peer`, 429 for `busy`, 400 for `request`. The manager restores the
      snapshot where the table restores it. An `await` names the id again after a lost connection, as today.
    - A site whose PostgreSQL is down does not lose a path here: from S4a the committer takes no submission without
      its lock (ADR-065 decision 9), over the socket or over this route.
11. **`reload-socket` leaves in the commit that moves the commands,** as ADR-062 decisions 15 and 25 have it: the row
    in `aiops-core`, the plugin, its place among the consumers of `reload` and `durablePurge`, `net.ListenUnix` and
    `net.DialUnix` in the lists of plugin vet, and the types of the wire in `sdk/def/reload/v0`. No row listens on a
    Unix socket after it. The same commit moves the read-only `drained`, which `profile render` asks for at `GET
    /v1/admin/plugins/drained` once and with no wait, and `purge` (ADR-062 decisions 28 and 29), and records the
    operator of `--accept-loss` from the caller where the peer check gave it. It is made only when decisions 9 and 10
    are built and proven on a profile with no issuer, so no commit has a site with neither path. The count of
    `aiops-core` and the figure `02-plugin-distribution` do not change (ADR-062 decision 25). The commit edits `00`
    §4.4 and §5.4, `02` §2.3, `03` §2.1, §8.8 and §9, `07` §8.1 and §9, and `08` §1.1 (row 64), §1.4 and §1.5, the
    lines that "Edits on acceptance" of ADR-062 lists.
12. **What a site with no issuer has and has not.** It runs `install`, `enable`, `disable` and `remove` live, `list`,
    `inspect` and `search`, and is told of every outcome as today. It approves nothing, since a decision needs an OIDC
    subject who is not the requester (`03` §8.3). `plugin purge` is a tier L2 operation from S5 (ADR-042 decision 9),
    so there it is refused, with the reason that no approver exists, until an issuer is configured. That rule is of S5
    and not of the socket: this decision neither adds it nor lifts it. ADR-066 decision 19 keeps its first sentences;
    its last one, that S6a must not remove the socket path of such a site, is replaced by a reference here.

### The index, format 1.0

13. **The document [D].** The fields are those of `07` §9, "Index". What the texts leave open:
    - **Encoding.** JSON, UTF-8, the keys of every object sorted, two spaces of indent, a line feed at the end. (a)
      YAML; (b) JSON. Taken: (b): the signature is over exact bytes, one content has one form, and a third party's
      reader needs no YAML library. The entry files of the repository are YAML, as the other files that people write.
    - **An entry** also has `title`, `description`, `source` and `support` of `plugin.yaml` of the newest version:
      `07` §2 names the index as the reader of the four, and search matches the title.
    - **`manifestDigest`** is the SHA-256 of `plugin.yaml`, the digest that the handshake states (ADR-048 decision
      40). `artifact` names the OCI manifest, by digest, which is what `plugins.lock` holds.
    - **`attestations`** is a list of `{type, digest, level}`: the predicate type, the digest of the bundle and, for a
      harness, `replay` or `live`. **`compat`** is a list of `{release, status, suite, scenario, checked}`: `suite` is
      the revision per definition, `scenario` is `<name>@<version>`. **`yanked`** is the reason.
    - **Order.** `plugins` by id, `versions` and `compat` newest first by semantic version, each once.
    - **Frozen-additive** from the first release that ships it. A reader of 1.0 ignores a field it does not know at a
      higher minor, refuses it at 1.0, in `requires` too, and refuses another major. At 1.0 it also refuses bytes
      that are not the one form of their content: with a member twice, or a name in another case, two readers of the same signed bytes would read two serials. The values of `compat[].status` are closed within
      the major.
14. **Reading.** The detached signature is a blob bundle of ADR-020 decision 2, at the document's URL with
    `.sigstore.json` after it. A client verifies the raw bytes with the key of the entry of `trust.yaml` and only then
    parses them; bytes that do not verify never reach the parser. The document states the name that the entry has, and
    one of another name is refused before its serial is judged: one key may sign several indexes, and a server that hands out
    another of them would replace this one, and freeze it by the higher serial. It keeps `index/<name>.json` of the home, the last
    document it accepted, and refuses a lower serial than that one and a document that has expired. A version that was
    taken down is skipped, and refused when it is asked for by name. A rename is followed once and is said, and the id
    that it leads to is held to the patterns of the index as the one asked for. The kernel contacts an index on an
    operator's manager command only, and none is configured by default. With two indexes that list one id the request
    names one; an index that does not list an id never falls through to another.
15. **Composing [D].** `index compose` reads `index.yaml`, with `name`, `lifetime` and, for the project index,
    `project: true`, and `plugins/<owner>/<name>.yaml`. It raises the serial by one over the document before it, which
    it verifies as a client does but takes when it has expired, so that an index that lapsed goes on. `compat` is the
    composer's and no entry states it: a version keeps what the document before says of it, and what the release under
    check found is put over it. A version that was published keeps its digests, at whatever registry; new bytes take a
    new version. So a published id or version stays in the repository, taken down with `yanked` or renamed with `renamedTo`: once it were gone, the
    document after the next would not know its digests, and it could come back with other bytes. The composition refuses a removal. (a) A flag of `compose` for the checks of a pull request; (b) a command of its own. Taken: (a),
    `--check`: the same code, writing nothing, so CI and a contributor run one path. The order of versions is that of
    `golang.org/x/mod/semver`, which both binaries link already.
16. **The lint of an entry [D].** It refuses, naming one rule for each finding: a breach of the format; a file that is
    not that of its id; `aiops/*` or `contrib/*` outside the project index; no `source` or no `support`; `credential:
    broader`; a plugin that is not under an open licence by ids of the SPDX list, or a driven process that is not; a
    deny-listed mark in the id, the title or a content path; "official", "certified" or "compliant", and a product
    tier in the name of a plugin for another vendor's system; the name form of T7 (`08` §5.2); a `plugin.json` of the
    dashboard server; an artifact that is not named by digest; two entries whose rows mount under one group (ADR-047
    decision 6); a rename to an id that the index does not list; and a published version that changed.
    - **An open licence** is one that the SPDX License List marks as approved by the OSI or as free by the FSF. An
      `OR` needs one open side, an `AND` both. The list is copied from the data that `aiopsctl` embeds already, at its
      pin. Options: (a) this; (b) the allow-list of L7, which is for code that a binary links and refuses the AGPL and
      the creative licences of a content pack. Taken: (a).
    - In an index that is not the project's, the rules of content warn, since such an index sets its own (T7). The
      format, the reserved owners, the group, the rename, a changed version and the `plugin.json` refuse everywhere.
    - `launch` gains the name rule of T7 as functions, so that `plugin check` and the index lint hold one. The marks
      and the tiers name upstreams, which the operations plugin does not: the launcher's toolbox hands them to it, in
      the minor that adds the index commands.

### Trust

17. **`indexes` of `trust.yaml` [D].** `{name, url, key, ids, requireAttestations}`, each name once.
    - `key` is a PEM public key or the word `release`, as under `distributions`. The patterns `aiops/*` and
      `contrib/*`, and an id of either owner, are read only beside `key: release`. So no other key shadows a reserved
      owner (ADR-048 decision 14), and `boot` compares no key to say so.
    - `url` is `https`, or `http` to the loopback, which an air-gapped site and a test use; it has no user, query or
      fragment. A credential for an index has no place in the file.
    - Two indexes may cover one id. No command rewrites an entry that an operator wrote.
18. **`requireAttestations` [D].** A set of predicate types, on a signer and on an index (ADR-020 decision 47).
    - Install and `plugin verify` verify each attestation bundle of the artifact with the key of its signer, and the
      type counts that the verified statement states, not the annotation of the referrer. Install records them in
      `record.yaml` as `attestations`, beside `attestation.json`, which stands for the conformance attestation.
    - Every entry of `signers` that covers the artifact with the key counts: a second entry of a key never takes away
      what the first asks. (a) Every covering entry; (b) one of them is enough. Taken: (a).
    - An artifact that `allowUnsigned` admitted has no verified attestation, so an index that requires one does not
      admit it.
    - A signer that starts to require a type denies, at the next boot, what was installed without it. Install again.
19. **Check 5 [D].** `record.yaml` states `index: <name>` when the spec of an install came through an index. Boot, and
    every entry point that reads `trust.yaml`, denies a row of the artifact with the rule `index` when `trust.yaml`
    does not name that index or its patterns do not cover the id, and with the rule `required-attestation` when the
    record lacks a type that the signer's entries or that index require. `plugin start` holds a unit to the same, and refuses of `trust.yaml`
    what boot refuses, an unknown field among it, so that a demand which is misspelt starts no unit. The two have a reader each, since a
    plugin imports nothing of `boot`, and one table of files, `boot/testdata/trust-verdicts.yaml`, holds both to one verdict; the limit of the size is boot's alone. (a)
    Check 5; (b) check 10, as option (a) of ADR-020 question Q8 had it. Taken: (a): what is missing is the trust that
    a file of the site asks for, and check 10 judges what the statement says. An index is not a signer: an artifact
    that it lists still needs one. An index that is removed from `trust.yaml` therefore detaches what came through it;
    to keep an artifact, install it by its OCI reference.
20. **The release key and `contrib/*` packs.** The release key signs the data packs under `contrib/` that release CI
    publishes (ADR-020 decision 17), and the project index lists them. The gate admits a pack under `contrib/` whose
    verified signer is that key, and install and `plugin verify` verify it, and remote code under a reserved owner,
    with it (ADR-020 decisions 31 and 39). It is built with the checks of the index repository, whose release writes
    the first such pack; until then check 5 denies one, as today.

### The other parts

21. **Contrib modules.** `dist/contrib.yaml` extends the release input with the Go modules under `contrib/`, each at
    the release version. It holds no binding, sealed hook, required row or accepted licence, and a module of it raises
    no pin of the release (`08` §4 and L16). An id `contrib/<name>` comes from the module `contrib/<name>` alone.
    ADR-044 states the form with the code that builds it.
22. **`epoch` in the inventory [D].** `08` §1.5 and `03` §2 list it, and the kernel exports none. (a) A read of it
    added to `sdk/kernel`; (b) the fiber id and the count of activations that the inventory saw. Taken: (b): the
    kernel is closed to additions in this step, and the two tell a restart in place from a new fiber, which is what a
    reader asks. The epoch itself waits for the next change of the kernel.

## What the reading changed

| Decision | The plan | The text it met |
|---|---|---|
| 2 | `trust.yaml` not named among the paths that stay read-only | ADR-020 decisions 11 and 18: the kernel mounts it read-only. `verified/` becomes read-write, since the manager writes what it verified |
| 2 | No word on `remote/` and `sidecars.json` | ADR-047 decision 28: install of remote code writes both, and a file that a rename replaces cannot be bound by itself (decision 15 there) |
| 4 | The manager deletes `incoming/` | It would need a write there that nothing else asks for |
| 9 to 12 | An operator token "minted by the S4a or S5 bootstrap", or the socket stays | Neither step has one (ADR-066 decision 19), and ADR-062 decision 25 has the socket go |
| 13 | No title, source or support in an entry | `07` §2 names the index as their reader; the lint of `source` and `support` needs them |
| 15, 16 | An entry file with `compat`; content paths stated by the entry | `08` §2.5: CI writes `compat`. The content paths are read from the artifact, which cannot say less than it carries |
| 16 | Every rule refuses in every index | T7: in a third party's index the lint warns |
| 17 | Reserved patterns allowed "when the key is the release key", as PEM | The reader of `trust.yaml` holds no release key; the word `release` says the same |
| 20 | An addition to ADR-020 with no card | ADR-020 decision 39 asks for the verification at S6a at the latest; it is given to the card of the index repository |

## Order

| Group | Cards | May start before S5 closes |
|---|---|---|
| 1 | S6A-01, this text; S6A-02, the format, its composition and its lint; S6A-03, `trust.yaml` and check 5; S6A-04, contrib modules; S6A-05, inventory and health | yes |
| 2 | S6A-06, the index commands and `install --index`; S6A-07, `plugin-index`; S6A-08, the index repository, with decision 20 | yes |
| 3 | S6A-09, `plugin-manager`; S6A-10, decisions 9 to 11 | no: `admin-api` (S4a), `identities`, `audit` and `dialer` (S5) |
| 4 | S6A-11, `self-host-full` on `aiops-contrib`, and the exit | no |

S6A-10 touches rows that S5 leaves: `http-server` (TLS on the internal listener and `run/admin.json`), `authz` (the
permission) and `identities` (`Caller` says its verifier).

## Exit, made checkable

The exit of `08` §2.2, on both runtimes, and for decisions 9 to 12, each on a profile with no `identity-oidc` row: the
outcome table of ADR-062 decision 11 on the new route, once with a kernel on the host and once in a container; a token
of another key, of another audience, past its time and with `alg: none`, each 401 and nothing written; the site
operator's token on `/v1/admin/bindings` and on an approval, each refused; another process on the port, which
`aiopsctl` does not take for the kernel; `operator/` removed and made again; and no row that listens on a Unix socket.
For decision 14: a document with a wrong signature, with a lower serial and past its expiry, each refused, the first
before the parser is reached.

## Consequences

- The site layer of a self-host gains one row and one directory, and loses a socket and a wire format.
- Every client of the internal listener speaks TLS from S6a, an optional external harness and an orchestrator's probe
  among them.
- `plugins/operations/internal/index` is held to 900 lines, from its first commit, and is a library: it dials nothing,
  verifies nothing and reads no home, so the commands and the tests of a third party's index use it alike.
- `08` §1.6, check 5, gains the clause of decision 19 and `07` §9 the fields of decision 13 with this record. The
  edits of decision 11 wait for its commit.

## Note of 2026-12-23: the index commands

Decided under the owner's delegation of 2026-12-05. The forms of the commands are in the note of
the same date at ADR-061 decision 88.

- **Decision 14, the home.** A document that is the last one accepted, byte for byte, is not
  written again and takes no `write.lock`, so `plugin search` does not wait for an install. A new
  one is judged again under the lock. A kept document that does not read is refused and named,
  since it alone says which serial is too low; the operator removes it to start again, as for an
  index that another publisher took over under the same name.
- **Decision 14, the fetch.** A document has at most 16 MiB and its signature 64 KiB, both within
  two minutes. No credential is sent. A redirect is followed to https, or on the host asked. An
  index that does not answer is an error: the kept document is not used in its place, since no text
  gives a client that and it would hide an index that is held back until it expires.
- **Decision 16, the words.** `Tools` of `launch` 0.9 gains `DenyList`, the marks and the tiers of
  `aiopsctl`. Where the toolbox carries none, `index compose` fails and does not lint less.
- **Decision 19, the gate.** `GateRequest` of `launch` 0.9 gains `Index`, so check 5 judges at
  install the record that install then writes. The operations library asks the same before the gate,
  and at `plugin verify`, which has none.
- **Caps, provisional.** The operations library stood 100 lines under its cap. Three parts of it
  are now packages of their own under `plugins/operations/internal`: `signing`, the bundles of
  ADR-020, 300 lines; `submit`, the client of the socket of `reload-socket`, which leaves with it,
  500; and `served`, what an activation provides, 200. The caps of the library, 8,500, and of the
  row, 200, stay. `sdk/def/operations/v0` rises from 1,100 to 1,400 lines, its fake from 2,100 to
  2,400 and its suite from 2,400 to 2,800, for the six methods, the rules of a request that the row
  and the fake share, and seven cases. `plugins/command-index` has 300.

## Note of 2026-12-23: `pluginIndex` and the index repository

Decided under the owner's delegation of 2026-12-05. S6A-07 and S6A-08 are built: the definition
`pluginindex` 0.1, the row `plugin-index`, the checks of a repository in `index compose`, the
skeleton `templates/index`, and decision 20.

- **Decision 1, the rows.** `plugin-index` joins `aiops-core` and `operations` joins
  `aiops-selfhost`, both in the role `worker`, where `03` section 9 has the two rows of the manager.
  In a profile without `aiops-selfhost`, as that of `plugin smoke`, `plugin-index` is PENDING and
  waits for `operations`.
- **`pluginIndex`** is `Resolve(ctx, id, version, index)` and `Search(ctx, query)`, and answers with
  `Found` of `operations`. Options: (a) that; (b) types of its own. Taken: (a): its one reader, the
  manager, hands what it found to `operations`, and (b) says the same fields twice.
  `ErrNoIndex` is the answer where `trust.yaml` names none.
- **Decision 4, the dialer.** `Caller` of `operations` 0.8 gains `Dial`. A row of the kernel hands its
  dialer over, and the library then reaches a registry and an index through it alone, with no proxy
  of the environment. `plugin-index` runs without a dialer and refuses each dial, by an error that
  says so. Options: (a) that; (b) a `Need` of `dialer`, which leaves the row PENDING in each profile
  until S5 puts the dialer into one, and a manager that needs it unable to take a layout; (c) the
  library asks for the key itself, which `aiopsctl` does not have, so that a kernel with none would
  dial by itself. Taken: (a).
- **Decision 2, the mounts.** A kernel in a container writes the document that it accepts to
  `index/` of the home, which is bound read-write by the commit that builds the manager. Until then
  a search there is refused where the document is a new one.
- **Decision 15, the checks run in every composition,** with `--check` or without: an artifact is
  read when the document before does not list its version, or when anything changed of what the entry
  says of the plugin or of that version. So a change of the keys of a publisher verifies each
  version again.
- **Decision 16, the rules that need the artifact:**

  | Rule | Refuses |
  |---|---|
  | `artifact` | One that is not there, or is not that of the entry. For a version that the document before lists as it is, it warns: a registry that is gone stops no index |
  | `manifest` | An entry that says of the licence, the runtimes, `requires` or `integrates`, or for the newest version of the title, the description, the source or the support, what `plugin.yaml` does not. Without it the rules on licences would judge what the publisher writes and not what it ships |
  | `signature` | An artifact that no key of `publisher.keys` signed. Under `aiops/` and `contrib/` that key is the release key which this `aiopsctl` carries |
  | `attestation` | No conformance attestation, one of another subject, and an entry of `attestations` whose type, digest or level is not that of a statement that the same key verifies |
  | `tool-text` | A file under `content/` or `fixtures/` with an object `inputSchema`, which the protocol gives each tool of a server, where `integrates` does not state an open licence for each process. A rule of content, so it warns in an index that is not the project's |
  | `dashboard-plugin` | A `plugin.json` under `fixtures/` too |
  | `gate` | A new version that no release named by `--against` admits. Where one admits it, and for what was listed before, a denial is a warning and `compat` says `incompatible` |

  On `gate`: (a) every release must admit a new version; (b) the current one must; (c) one of them.
  Taken: (c). A definition at `0.y` needs the exact minor, so under (a) no pull request would pass
  after a release that changed one, and under (b) nobody could list a fix for the sites of the
  minor before.
- **What a person decides** is a line `review`, a warning: the `allow` list of a row of
  `aiops/tool-mcp`, and keys of a publisher that are not those that the index held. What is not
  evaluated is said and refuses nothing: the scenario of a pack where the `aiopsctl` does not carry it (from
  S8b it is run, ADR-047 decision 97), the previous minor release
  where `--against` names none, and each clause that the gate leaves open for a new version.
- **Decision 20.** Check 5 admits a pack under `contrib/` whose signer is the release key, and
  denies one under `aiops/`, since the text gives the key the packs of `contrib/` alone. `install`
  and `plugin verify` try that key on an artifact with no module whose id is under a reserved owner,
  and the record names its id. `trust.yaml` gains nothing for it.
- **The skeleton is run by its test.** `test/index` copies `templates/index` as its README says into a
  repository of Git and runs each step of the two workflows with their shell, so its test files read
  YAML, by the entry `go-yaml` of the register.
- **Caps, provisional.** Two more parts of the operations library are packages of their own:
  `layers`, the canonical tars and the SBOM, 250 lines, and `seed`, 200. `sdk/def/pluginindex/v0`
  has 100 lines, its fake 150 and its suite 250, and `plugins/plugin-index` 150.

## Note of 2026-12-24: the plugin manager

Decided under the owner's delegation of 2026-12-05. S6A-09 is built: the definition `pluginmanager` 0.1,
the row `plugin-manager` of `aiops-core` in the role `worker`, which `aiops-cli` disables, and the routes of
decision 10 in `admin-api`, for the permission `platform.plugins`. Until S6A-10 they answer an OIDC subject alone,
the listener serves no TLS, and `aiopsctl` goes on over the socket.

- **Decision 2, how the library submits in process.** `Caller` of `operations` 0.8 gains `Reload`, `Told` and
  `Purger`, which the manager hands over as it does its dialer. Options: (a) that; (b) the row `operations` takes
  `reload` in a `When`. Taken: (a). In a process of `aiopsctl` that composes `reload` too, (b) would submit a change
  of the server to the queue of `aiopsctl` itself. `Mounts` of `operations` names the directories of decision 2.
- **Decision 2, `snapshot/`.** The library renamed a snapshot into place in the home itself, which a container cannot
  write. A snapshot is one now while `snapshot/paths.json` is there: written last, removed first. No command removes
  the directory, or a container would go on with a mount of a directory that is gone.
- **An operation that restarts the manager.** The generation that it submits may replace a provider that the
  manager needs. Nothing on the way may wait for it then, or the unload and the operation would wait for each other. So
  the operation ends with its id and no verdict, the files and their snapshot stay, and the next activation of the
  row waits for the verdict, has the library restore the files where the table of ADR-062 decision 11 does (`Settle`
  of `operations`), and writes the audit row. A client asks again by the id. A process that ends first leaves the
  files, as today.
- **Decision 4, the request.** `install` takes `digest`, the artifact under `incoming/`, alone or beside the `spec` that it
  came from. Remote code needs both, since its unit names the repository of its image. The manager refuses a spec that is a path.
- **Decision 5.** `disable` and `remove` end as done, with `not-stopped`, the unit and the command in the change.
- **Decision 5, the label (2026-12-25).** Decided under the owner's delegation of 2026-12-05. An install through the
  manager left the directory of the instance with no label until somebody ran `plugin start`, where ADR-047 decision 56
  has `aiopsctl` write it at the install too. On a host with SELinux enforcing, root could copy and enable the unit for
  Podman in between, and the instance ended with status 1, since it could not read its credential: the case of
  `make systemd-units` that does so failed on it. (a) `aiopsctl` writes the label once the manager answers that the
  install passed; (b) the manager writes it, whose container need not see the SELinux of its host; (c) the operator runs
  `plugin start` before root enables the unit, which changes the written order. Taken: (a). A label that is refused
  leaves the artifact installed, which the error says, and the command exits 1. An install whose end nobody heard gets
  its label from `plugin start`, as does one that did not come through `aiopsctl`.
  `TestAiopsctlLabelsWhatTheManagerInstalled` holds it.
- **Decision 6.** The refusal of the rows that a request needs is in the rule that `aiopsctl` keeps too, by the ids
  of the plugins. `aiopsctl` therefore does not disable them either, and the profile layer is edited by hand.
- **Decision 7.** The event follows the audit row, and names the operation, the target, the outcome, the digest and
  the id, and no person. An operation completed when its files were kept; one that was refused or restored has a row and no event.
- **Decision 8, the chain.** The rows are on the chain of the platform, in a transaction of `platformSql`, of which the
  manager is a bound consumer. Options: (a) that; (b) the chain of the tenant of the caller. Taken: (a): the permission is of the
  platform, and so is what it changes, and the verdicts of the committer are on the same chain. The actions are `plugin.install`,
  `plugin.enable`, `plugin.disable`, `plugin.remove` and `plugin.purge`. An operation waits 5 s for its row; one that is late is tried
  until it lands, in order, and the operation is answered meanwhile.
- **Decision 10, the statuses.** An operation that has an id answers 200, and its last line says how it ended. Before
  that: 400 `request`, 403 `peer`, 404 `unknown`, 409 for what the rules refuse, for `rebuild-required` and for an approval
  that is missing, 429 `busy` and `queue-full`, 503 where the queue takes nothing or no manager is there. A result is as ADR-062
  decision 7 has it; the last line adds the change of the library. Eight requests are open at most.
- **Decision 10, where the types are.** They are aliases of the wire of `reload` until decision 11 moves them.
  `operations` names them in `Change`, and `pluginmanager` imports `operations`, so they go to a package below
  `sdk/def/pluginmanager/v0` that both import.
- **Decision 12, the approval of a purge.** The manager asks `approval` for a ticket of tier L2 and the action
  `plugin-purge`, on a digest of the scope, the tenant and the names that were cleared by hand. The first request opens the
  ticket and is refused with its id; the same request by the same person passes once another one approved it, in the time
  of the ticket, and uses it up. The ticket is taken where it is checked, before the purge waits for the write lock, so of
  purges that are asked for at once one has it, and a purge that fails gives it back, since the same one finishes it. With no enabled row of `aiops/identity-oidc` it is refused, and no ticket is opened. A ticket
  that was used stays used, over a restart too (the note on the end of the socket, below).
- **`operations` 0.8** also has `InstallRequest.Incoming`, `Change.Artifact` and names for the fields of its answers.
- **Caps, provisional.** `sdk/def/pluginmanager/v0` has 250 lines, its fake 400 and its suite 350, `plugins/plugin-manager` with `internal/core` 800, and the
  routes, `plugins/admin-api/internal/plugins`, 250. No other cap changed.

## Note of 2026-12-24: S6A-11, the part that needs no container runtime

`contrib/blob-dir` is the first module of `dist/contrib.yaml`; ADR-044 says how its row ships and is bound.
The release ships `self-host-full` in its first form, `aiops-core`, `aiops-base` and `aiops-selfhost`. S7 adds
`aiops-stack` with `agent-base`. `aiops-datasources` and `aiops-pillars-mvp` of S8b follow with `casefile`: without it
`correlate` waits, so `aiops-base` holds no `signal-core` yet, for which the rows of the two wait. `make s6a-exit-host`
runs `TestS6aExitOnTheHost` of `test/contrib`: X1 builds both images as the release pipeline does; X2 boots
`self-host-full` on the server of each and compares the rows; X3 runs the T3 of `aiops`, the boot of the shipped `dev`,
on both; X4 swaps `blob-s3` for `contrib/blob-dir` and back in the running process, each way refused while the store
that leaves holds an object; X5 and X6 compose, sign and publish an index, install from it by id and version, and see a
wrong key, a lower serial and an expired document refused. The servers run there as processes of the host.

The steps that need a container runtime, the plugin manager and the site operator are in the note on the exit, the
last one here.

## Note of 2026-12-24: the end of the socket

Decided under the owner's delegation of 2026-12-05. S6A-10 is built: decisions 9 to 12. The commands `install`,
`enable`, `disable`, `remove` and `purge` of `aiopsctl` ask the plugin manager of the process that runs the profile, and
no row listens on a Unix socket.

- **Decision 9, who a caller is.** `Caller` of `identities` says which row verified it, by the composed id of the row, and
  `authz` gives `platform.plugins` to the caller of `identity-site-operator` and nothing else. The rule sits in the provider of
  `authz`. Options: (a) that; (b) a role that a binding gives; (c) the subject. Taken: (a). (b) needs a binding that a site
  without an issuer has nobody to make, and (c) is what an issuer could spell.
- **Decision 9, when the key is made.** At the first command that finds a process to ask. With no process the files are
  written and no key is made. `profile render` writes nothing, so it makes none either, and says that `Drained()` was not
  read until one of the commands has made the pair. Half a pair, as a command that was killed leaves it, is made anew.
- **Decision 10, the certificate.** `http-server` has `internalTLS` for one that a site gives, and writes `run/admin.json` for
  that one too, since `aiopsctl` accepts what the file has. The file goes when the row unloads. A home with no `run/` gets none.
- **Decision 10, a container.** The internal listener has the address of the routed network alone (ADR-047, the note of this
  date). On the rootless Podman of the site user `listen.internal` is `%self` with the port (ADR-047, the same section, the
  note of 2026-12-25).
- **Decision 9, a site whose tenant is not made.** The caller is of the tenant `default`, which the saga of ADR-065 makes, and
  it waits where a row such as `stack-provisioning` waits: for a dialer that the operator has to enable. `http-server` refuses a
  caller whose tenant is not in the directory. So it lets the site operator in before that, asks the rows of the process alone
  on `http/request`, each of them, an expected one that is away among them, and `authz` decides as ever. Options: (a) that; (b) the command waits for the tenant, which on such a
  site never comes; (c) the caller is of no tenant, which decision 9 does not say. Taken: (a). A purge needs the tenant.
- **Decision 10, what is asked again.** A route that nobody serves yet, 404 or 503, counts as no connection, until
  `--connect-wait` is over. Where the first answer was lost and the second request is
  refused, the outcome is `verdict-unknown`: what the first one asked for may be the cause of the refusal.
- **Decision 4, the hand-over.** `aiopsctl` pulls and verifies the artifact, leaves it under `incoming/` and removes it once the
  operation ended. It resolves a spec of an index in the document that it keeps, so the manager needs no route to an index.
- **Decision 10, the types** are in `sdk/def/pluginmanager/v0/wire`: the bodies of the route, and the token of the site
  operator, which `aiopsctl` makes and the row checks. The names of the commands and the type of `status.json` stay in `reload`.
- **Decision 12, a used approval stays used.** Which tickets were used was in memory. It is now one unit of a kept lease of
  `limiter`, named after the ticket, with a limit of one. Options: (a) that; (b) an entry of `kv` under a lock; (c) a table of
  the manager; (d) a state `used` of `approval`. Taken: (a). `limiter` counts for every process on one database and keeps a
  lease over the end of the process that holds it (ADR-064 decision 24), which is the whole need. (b) has no way to take an
  entry once, (c) gives the manager a schema and migrations for one bit, and (d) adds a state to a definition for one consumer.
  A purge that is refused or fails gives the approval back. A process that ends during a purge has used it, since a
  part may be gone. With no `limiter` a purge is refused.
- **Files and answers.** An operation asked for by its id answers once the library has kept or restored the files, so a command
  that ends finds the home as it says.
- **`Reload.Audit`** has no caller since the manager records a purge itself. It left the definition, its fake and its suite on
  2026-12-24, inside 0.4, which no release has: what a person does beside the queue is recorded by the row that does it.
- **Exit, a condition.** Decision 11 wants the route proven on a site with no issuer, for a kernel on the host and for one in a
  container. The first is `TestEnableOutcomesOnARunningProcess`. The second is the S2a and the S2b exit and the cases of the
  unit, which need a container runtime.
- **Caps, provisional.** `sdk/def/pluginmanager/v0/wire` has 500 lines, `plugins/identity-site-operator` 150 and
  `sdk/testkit/managertest`, the process that a test scripts, 200. The plugin manager rises from 800 to 900, for the use of an approval,
  and `plugins/operations/internal/submit`, now the client of the route, from 500 to 600. Those of `reload-socket` are gone.
  Later that day `wire` rises to 550: the reader of `run/admin.json` and the TLS that takes its one certificate moved there
  from `submit`, since `command-signals` calls the internal listener by them too (ADR-047, the commands over decision 88).

## Note of 2026-12-24: the exit

Decided under the owner's delegation of 2026-12-05. `test/contrib` holds "Exit, made checkable" on the two images of the
release, with the profile `self-host-full`, in which `identity-oidc` is disabled. One list of steps runs three times on one
build: `TestS6aExitOnTheHost` with a kernel as a process of the host, and `TestS6aExit` with a kernel in a container, on
Docker and on the rootless Podman of the pinned machine of `make systemd-units`. `make s6a-exit` runs the three.

- **The container** has the form of decision 10: the home read-only but for `run/`, `write.lock` and the directories of
  decision 2; the network of the stores, with no route out; and the routed one, on which alone it has the internal
  listener, published on the loopback of the host at the same port. `aiopsctl` runs on the host. The T3 of `aiops` boots the
  image itself, on the network of the host, since that test brings its own stores and home.
- **The manager and the index.** X4 and X5 go over `/v1/admin/plugins`. Beside `aiopsctl plugin search`, X5 and X6 ask the
  search of the manager, which reads the index itself through the dialer: it finds the pack too, and refuses each of
  the three documents that `aiopsctl` refuses. An index on the loopback, the one place where decision 17 takes `http`, is for a container
  its own loopback, so there a second container in the network of the kernel serves the same files.
- **The outcomes of ADR-062 decision 11.** The exit shows those that a process of a release gives: `passed` with the change shown and not
  shown, `rejected`, `rolled back` with the listener that carried the request among the rows that restarted, a refusal
  before an id by the rules and by the verifier, `restart-required` and `not-running`. A lost connection, a full queue, a
  second submission and a `--wait` that elapsed need a process that a test scripts, and stay with the cases of
  `plugins/operations/internal/operations`. Options: (a) that; (b) a proxy in the exit that cuts connections, which shows the client alone, as
  those cases do. Taken: (a).
- **Approvals.** The surface of the approvals is on the public listener, which has no TLS of its own, and a token of the
  site operator is for the certificate of the internal one. So the refusal there is that of a token of another
  listener. That the caller itself approves nothing is `TestTheSiteOperatorApprovesNothing`.
- **Another process on the port.** The exit has `run/admin.json` name the port of another listener with the certificate of the kernel, as
  the file reads once the kernel lost its port. `aiopsctl` ends the handshake, sends nothing, writes the files and says
  `restart-required`.
- **What the merge of S7 left open for decision 10, closed here.** The compose file of `self-host-full` published no
  internal listener and mounted only `run/` to be written, so `aiopsctl` had no way to the kernel there; it is now as that of `dev`. The
  readiness probe of the server chart asked `/healthz` in clear text, which no pod answers since the listener speaks TLS; it asks over HTTPS.
  In a pod nobody has the home on the host, so a site on a cluster runs its operations as an OIDC subject (decision 10).
- **2026-12-25: `reload-watch-files` in `dev`.** `00` section 4.4, `03` sections 2 and 9 and `08` section 1.3 have the row on in `dev`, and until this day nothing provided it. It is
  `plugins/reload-watch-files`, a row of `aiops-dev`; ADR-062 decision 32 has its form and the alternatives. Cap, provisional: 200 lines (133 used).

## Note of 2026-12-24: the strict review before the merge to `main`

Decided under the owner's delegation of 2026-12-05.

- **Decision 9, the gate before the tenant is made.** No row was asked at all: the gate drops a row that is not enabled for the tenant, and the
  directory enables none for a tenant that it does not hold. So a rate limit or a freeze that a site adds on `http/request` was open for the
  site operator until the tenant came, which on `self-host-full` is when the operator enables the dialer. In that one case every row of the
  process counts as enabled now.
- **Decision 4 (b), a pull of the manager.** It ran under `write.lock`, with a bound for each read and none for all of them, so a registry that
  sent a byte now and then shut every other operation out, an emergency disable included. The artifact is now read and verified before the lock
  is taken, within five minutes, and verified again under it, as is one that `aiopsctl` pulls. Options: (a) that; (b) a bound alone, which still
  shuts the site for as long. Taken: (a).
- **An operation with no id yet ends with its caller**, who could ask nobody how it ended. Once it is submitted it goes on, as before.
  A purge has no id and goes on: it holds the one use of an approval, and the audit chain has its end. The definition `pluginmanager` says so, and
  its suite asks each provider for it (2026-12-25): O5 for the id, with a registry that answers nothing, and O9 for the purge, whose caller leaves while
  the stores drop. Until O9 nothing held the second half, and the fake lost the event of such a purge. (a) As stated; (b) a provider may do either, which leaves a
  consumer with no rule. Taken: (a). It joins 0.1 of the definition, which no release has.
- **Decision 10, an operation that restarts its own route (2026-12-25).** A generation that swaps a provider below `admin-api`, as one of `events`
  or `sql`, unloads that row, and `http-server` ends the context of its requests three seconds later. The route answered the end of the context as the failure of
  the operation, so `aiopsctl` said that it failed while it passed. The socket had cut the connection there. An answer whose request ended first has no last line now and
  the connection is cut, which is the end of ADR-062 decision 10: `aiopsctl` asks for the operation by its id once the route is back, within `--connect-wait`
  and `--wait`. A purge has no id, and ends as `verdict-unknown`. Options: (a) that; (b) a last line that says that the end was not heard, which a request that was never submitted
  has no id for; (c) no end of the context for these routes, or a later one: the unload would wait for the answer and the answer for the unload. Taken: (a).
  A 401 on the way back is the row of the key that is not there yet, so a client whose request a handler had taken asks again within the same window; one that had none taken ends
  at once, as before. `TestAnOperationOutlivesTheRowsOfItsRoute` restarts each row in the path of the route in turn, and holds what `aiopsctl` says to the audit chain,
  which has each operation once.
  A request could end between the submission and the word of the id. The manager returned at once then, so the client knew no id and asked for the operation a second time: a
  second install or remove is refused, and the first, which passed, ended as `verdict-unknown`. The manager tells the id first now, for which it waits one second at most, or gives
  the answer of an operation that ended meanwhile. The connection is open still, since the end of a context does not close it.
- **Decision 15, a registry that is slow.** `index compose` read each artifact with no bound of its own, so one publisher could keep a project from
  signing its next document until the last one had expired for every client. The bound of an artifact holds there too. A version that is listed is
  a warning then, a new one is refused, and what else is on that registry is not waited for again in that run.
- **Decision 14, the document that the home keeps** is one file that one rename replaces, so it takes no snapshot. It dropped that of an operation
  whose verdict was still out, whose files then stayed though the process had rolled them back.
- **Decision 9, two first commands at once.** The key pair is made, and half a pair repaired, under a lock on the home. One command could take the
  pair of the other for half of one, and remove it.
- **The search of the manager** answers what the other indexes list with the error of the one that did not answer, as `operations` says.
- **An index may be called `true`.** Its name is quoted in the record of an artifact, which boot else refused to read.
- **`contrib/blob-dir`** syncs the directories behind each rename and each removal, so an object that `Put` reported is there after a loss of power.
- **Caps, provisional.** The suite `sdk/def/pluginmanager/v0/conformance` rises from 350 lines to 400 and the fake from 400 to 450,
  for a purge whose caller leaves (2026-12-25).

## Note of 2026-12-29: the publishing of the project index

Status: decided under the owner's delegation of 2026-12-05, on the owner's choice of the release key for the index. It builds the project index that
decision 20 speaks of, adds no field to format 1.0 and changes no client. [`docs/plugin-index.md`](../plugin-index.md) is the page for who runs it.

- **The key.** The release key signs the document (ADR-020 decision 48), in a job of this repository in the environment `release`, which a person
  approves. An index key of its own would need a change of the three readers that ask for `release` where an index may list `contrib/*`, and every
  site would have to pin it.
- **Two repositories.** `aiops-plugin-index` holds the entries, their review and the check of a pull request, and has no secret, no key and no
  document. `plugin-index.yml` of this repository composes, shows, signs and publishes. No file of the other repository is run by it, and the job
  with the key does not check it out.
- **The address** is `https://raw.githubusercontent.com/mutex-solutions/aiops-platform/plugin-index/index.json`: the branch `plugin-index` of this
  repository, which holds the document and its signature and nothing else. The token of the job writes there, so no secret crosses a repository. One
  commit replaces both files, its parent is the publication that the candidate follows, and the history of the branch is that of the index.
  The two files are fetched one after the other and each is cached for five minutes, so for up to that long after a publication a
  client may get one old and one new file. It then refuses the signature, reads nothing, and the next try passes.
  Alternatives: files of a GitHub release, which are replaced one at a time and leave no history; GitHub Pages, which keeps each file for ten
  minutes and takes a setting and two more rights; the index repository fetches the pair and serves it, a second job that can stop without a word, since GitHub
  ends the schedules of a public repository after 60 days without activity.
- **What the approver sees** is the page of the job `review`, which runs before the approval on a machine that met no artifact of a publisher: the
  SHA-256 of the exact candidate, the serial and the end before and after, the commit of the entries, each changed field on a line of its own, what the
  composition found, and the difference to the last publication. The text of an entry stays on its line, and a character that nobody sees is
  written as its code. Changes or findings that do not fit end the run, and a difference that is cut says so at the top. The job behind the approval signs the bytes with that SHA-256 or nothing.
- **Continuity.** The document follows the one on the branch, whose signature is verified first, one that lapsed too. A remote that does not answer, a branch that is
  gone or a signature that does not verify ends the run: a serial that starts again locks out every site that has seen a higher one. Only a person who starts the
  workflow with `first` publishes serial 1, and only where there is no branch. The job with the key judges for itself, beside the composition: the
  name, the serial one above the last, an end 28 to 46 days ahead, and no published version gone or changed.
- **The tools** are those of the newest stable release, `aiopsctl` and the manifests of that release and of the last one of the minor before. Each file is
  held to the sums of its release and those to `docs/release.pub`, so nobody raises a version or a digest by hand. For the project a
  scenario that is not evaluated is a refusal.
- **The rhythm.** A document lasts 1080 hours, 45 days. The workflow makes a candidate on the 1st and the 15th, so there are two approvals a month and one that is
  missed leaves 14 days or more. With the 720 hours of the skeleton it would not: from the 1st of a month to that of the next can be 31 days. What the longer life costs: whoever
  serves an old document, or keeps the new one back, can hide a version that was taken down from a site for up to 45 days instead of 30. Alternative: 30 days and four approvals
  a month. A new candidate replaces one that waits, and one that waited may be approved until then, with 28 days left at least. A merge in the index
  repository publishes nothing by itself, since telling this repository would take a secret: a person starts the workflow for what cannot wait, as a version that is taken down. `plugin-index-watch.yml` reads the address each day as a site does, with no key, and
  opens an issue when fewer than 14 days are left or the pair does not verify.
- **A plugin from outside** comes by pull request to the index repository, whose check has no secret, reads the artifact and runs no code of it. The owner of its id is that
  of its publisher, `publisher.keys` holds the public keys, and a change of them asks for a review. `aiops/` and `contrib/` stay with the release key. Listing gives no trust: a site
  adds the publisher with `trust add`.
- **The first document** follows release 0.2.0, the first that publishes packs of `contrib/` and whose `aiopsctl` replays them. Before that there is nothing to list.
  No chart, no Compose file and no profile names the index (decision 14: none is configured by default): a site adds it with one command.

What it leaves open. Whoever may write to this repository can push an older signed pair to the branch, or remove it. A site that saw the newer serial refuses the older one, and a site that did not is
held back. A run and the daily watch read the serials of the whole branch, which count up by one from 1, so an older pair in a new commit ends the run and opens the issue. A branch that was
forced back to an older commit looks whole: only a ruleset against deletion and forced pushes prevents that. The address names the host and the repository: to move it, every site adds the index again.
