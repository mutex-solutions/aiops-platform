# ADR-047: Vendor-neutral connectors, S2a part (the artifact, the install and the home)

- Status: **accepted 2026-11-23 by the project owner, for the S2a part.** The owner
  answered all seven questions on the same date with the recommended option of each; the
  section "Owner answers of 2026-11-23" records them as decisions 16 to 22. The rest of
  ADR-047 stays for S8a start, as the scope below says.
- S2b part: **accepted 2026-11-30 by the project owner. Answers recorded 2026-11-27,
  twice on 2026-11-28, on 2026-11-29 and on 2026-11-30, the runs of decision 39
  recorded 2026-11-27, all ten rows holding, the runs after the answers recorded
  2026-11-28, the run of decision 59 on Podman recorded 2026-11-28, and the runs on
  Podman after the answers recorded 2026-11-29; questions Q8 to Q34 of the part and of
  its addition on the definition `sidecars` are answered, and the section "Acceptance
  of the S2b part, 2026-11-30" marks the part accepted.** The section
  "S2b part" at the end of this file holds it, with decisions 23 to 41 and questions Q8
  to Q14 (ADR-063 decisions 2 and 34). The owner answered the seven questions on
  2026-11-27 with the recommended option of each, Q11 on its condition; the section
  "Owner answers of 2026-11-27" records them as decisions 42 to 48. By decision 48 the
  part stayed proposed until each row of decision 39 had a recorded result; the section
  "Runs of decision 39, recorded 2026-11-27" records them, with the four questions that
  the runs raised, Q15 to Q18. The owner answered those four on 2026-11-28 with the
  recommended option of each; the section "Owner answers of 2026-11-28" records them as
  decisions 49 to 52, and its decision 53 adds to the endpoint table what the owner's
  answer of the same date on the S2b part of ADR-061 puts there. That record does not
  mark the part accepted. It puts one question to the owner, Q19, which is needed before
  `sidecars-static` merges. The section "Runs after the answers of 2026-11-28" records
  the runs that those answers left: the check of the systemd unit holds, and the bound
  of decision 51 is 5 s. The same runs raise four questions, Q20 to Q23, on the label
  of a bind under SELinux, on the group of an instance under rootless Podman and on a
  unit on Podman. The owner answered Q19 to Q23 later on 2026-11-28, in a second set
  of answers of that date: (a) for Q19 to Q22 and for the attempt value of decision
  53, and (b) for Q23, which is not the option that the record recommended. The
  section "Owner answers of 2026-11-28, the second set" records them as decisions 54
  to 59, and its decision 60 writes into the table of decision 28 the writers that the
  owner's answers on ADR-041 and ADR-061 name. By decision 59 units on Podman stay in
  S2b, and the part stays proposed until a rendering of decision 32 for Podman has
  been found and run. The same section proposes an addition on the definition
  `sidecars`, decisions 61 and 62, which waits for the owner on questions Q24 to Q28
  and blocks `sidecars-static` and the proxy. The section "Run of decision 59 on
  Podman, recorded 2026-11-28" records that run. One rendering of decision 32 holds,
  on the rootless Podman of the site user and under a reading that the owner has to
  accept; on rootful Podman none holds. The kernel container cannot be attached from
  the no-network mode on Podman, and the Docker form of the systemd unit does not run
  there. Those three results come back to the owner as questions Q29 to Q31, and the
  part is not marked accepted. The owner answered Q24 to Q31 on 2026-11-29, each with
  the recommended option: (a) for Q24 to Q30 and (b) for Q31. The section "Owner
  answers of 2026-11-29" records them as decisions 63 to 70. With them the addition on
  the definition `sidecars` is accepted. On Podman a unit runs on the rootless Podman of
  the site user under the reading of the run, and rootful Podman is refused by name for
  remote code, which narrows decision 14; the kernel container joins from an internal
  network of its own; and install renders a second systemd unit, for Podman. That
  record does not mark the part accepted. Until the owner accepts the part, nothing
  above changes but the dated notes that the answers to Q8, Q9, Q20, Q21, Q29 and Q30
  add, at decisions 1, 14 and 15. The section "Runs on Podman after the answers of
  2026-11-29, recorded 2026-11-29" records the run of the Go probe that decision 69
  asks for and Compose against the rootless Podman of the site user. By the answer to
  Q30 the run of the probe decides the wait of decision 51 on Podman: `plugin start`
  returns after the first connect with no wait. The runs raise question Q34, on what
  `plugin start` reads as the image of an instance on Podman, which is needed before
  `plugin start` merges and does not hold the acceptance. The path of the unit for
  Podman, which decision 70 proposes to be accepted with the part, is question Q32:
  the owner has not accepted it, so the part is not marked accepted before its answer.
  The owner answered Q32 to Q34 on 2026-11-30, each with the recommended option, (a);
  the section "Owner answers of 2026-11-30" records them as decisions 71 to 73. The
  path of the unit for Podman is accepted as decision 70 proposes it, `plugin start`
  returns after the first connect on Podman with no wait, and on Podman it reads the
  image of an instance by its manifest digest and its repository. That record does not
  mark the part accepted: the commit that marks it accepted follows it. The section
  "Acceptance of the S2b part, 2026-11-30" marks the part accepted on that date, with
  the edits of the section "Edits on acceptance of the S2b part" and the dated notes
  that it names at decisions 1, 2, 10, 11, 13 and 14. No question that the owner
  answers of 2026-11-30 left open names a decision of the part.
- S8a part (the definitions): **accepted 2026-12-23 under the owner's delegation of
  2026-12-05.** The section "Addition of 2026-12-23 (S8a start): the definitions" at the end
  of this file holds it, with decisions 74 to 84. It answers the list of the scope below that
  was left for S8a start.
- Scope: the S2a part of ADR-047 only, "the pack artifact form and the insert-only rule of
  gate check 8" (`00:781`; `08:1178`; community:438), with every point ADR-060 decision 33
  lists for it.
  - Two parts of the written artifact rule are built at S3 on what this ADR records: the
    secret scope and the purge key of the rows under an artifact's group (`00:478`;
    `08:391`; `07:1817`; community:298), with `secret:` in the artifact's own scope
    (ADR-060 decision 57) and `purge` with `durable` (ADR-060 decisions 29 and 47). Both
    read the origin-artifact record of decision 5.
  - The third-party naming rules apply at S2a as written: the name lint of `plugin check`
    step 1 checks the forms of `00:657` and T7 (`08:1363`; ADR-060 decision 23), and
    decision 12 writes them.
  - The rest of ADR-047 stays for S8a start (`08:1178`; `07:72` R14, `07:73` R15): the
    read contract, `tools` as the read seam, `tool-mcp` and the digest of its recorded
    tool list with the config keys of its rows, the `signals` fields and busy reply, the
    `dialer-guarded` ranges on self-host, what T7 leaves UNVERIFIED (each vendor's naming
    rules, and counsel's review of reading a plugin id as a technical identifier;
    `08:1363`), the context pack footer, the refusals of a default label map, playbooks
    without query text, and whether a `signals` contribution may supply its own signature
    verifier. That part is proposed to the owner at S8a start as an addition to this ADR.
  - `evidenceSources`, which the ADR-047 rows also list (`00:781`; `08:1178`), is fixed at
    P2 start under ADR-028 as ADR-047 re-scopes it (`07:70` R12; `08:1159`), and the S8a
    part says so.

  This ADR changes no decision of `00-decisions.md`; where an answer edits a line of `00`
  or elsewhere, the question or the section "Edits on acceptance" names it.
- Citations: `00`, `02`, `03`, `07` and `08` are the files of `docs/architecture/` with
  those numbers, and `08:391` is line 391 of `08` at commit `8e1f7b9`. "community" and
  "licence" are `docs/design/community-first-2026-11.md` and `licence-audit-2026-11.md`,
  cited the same way. The plugin record, `docs/design/plugin-system-2026-11.md`, is cited
  by section, as the document lint requires, and `dsh-architecture` §n is section n of
  `docs/research/dsh-architecture.md`. "Decision n" alone is a decision of this ADR; a
  decision of another ADR carries its number. An outside module is cited as
  `module@version`, read in that module at that version.

## Context

ADR-060 decision 19 fixes what one artifact holds: the module path, version and sum of
in-process code, or nothing for a pack; `plugin.yaml`; a bundle of rows, all disabled; for
a pack its content and fixtures; the signed attestation; an SBOM (`08:391`; `07:1838`;
plugin record §11). Reading that text and the S1 code against the S2a exit leaves seven
gaps:

- **No layout.** No OCI layout and no media type is written. The files of `07` §8.4 are
  sketches fixed under ADR-047 at S2a (`07:72` R14). The layout is documented for third
  parties with the attestation type (`08:935`; community:203; ADR-060 decision 18) and made
  public only after L14 (`08:1343`).
- **No content digest.** Content is unpacked under `$AIOPS_HOME/content/<plugin id>/`
  (`07:1328`, `:1843`; `08:395`, `:1288`; community:298; `02:313`), "its digest is part of
  the generation digest", and "a changed runbook or label map is a new generation like any
  other change" (`08:1288`). No document says what is digested, or whether anything reads
  the unpacked tree again after install. The `content` row that serves it is S8b (ADR-060
  decision 29).
- **Two homes for `plugins.lock`.** `07:1841` calls it a "Site file". `install` takes
  `--profile`, and a failure restores "a snapshot of the profile definition, `plugins.lock`
  and the profile patch" (`08:374`, `:395`). dsh keeps its manifest, its lockfile and the
  profile patch in one profile directory (dsh-architecture §3.1, §3.2, §4.2) and restores
  the manifest and the lockfile from one snapshot, which leaves the patch out (§4.2).
  ADR-060 decision 26 leaves the choice here.
- **One name, two owners.** "A row id is `<pack name>:<row>` and two packs cannot collide"
  (`08:391`; `07:1817`; community:298), and the group is "named by the artifact"
  (`00:478`). A plugin id is `<owner>/<name>` and a row id is kebab-case (`00:657`), so
  `acme/connector-x` and `beta/connector-x` both name the group `connector-x` (ADR-060
  decision 19).
- **An open template.** ADR-060 decision 24 fixes that `plugin new connector` names no
  plugin id, writes rows of an instantiable plugin of the release it runs against with a
  config from the examples of that plugin's `configSchema`, and runs at S2a against the
  test release, whose one instantiable plugin is the toy echoer. Which plugins, the row
  ids, `roles` (which every server row states, `08:156`) and the other files stay open. The
  worked bundle of `07` §8.4 holds an `${env:}` reference (`07:1697`), which check 8 now
  refuses in the bundle of an installed artifact (ADR-060 decision 57).
- **No home contract for a container.** `$AIOPS_HOME` is the root of layers 2 and 3
  (`00:460-461`; `08:122-123`). At `8e1f7b9` the server takes `--home` or `$AIOPS_HOME`,
  reads `profiles/<p>/` and, by default, `bundles/<name>/` from it, lets a file of the home
  win over one shipped in the binary, and writes `<home>/run/status.json`
  (`internal/serve/serve.go`; `internal/runfile/runfile.go`; ADR-059 decision 31). The test
  control rows read and write their files in `<home>/run/` too (`test/dist/plugins`). D-2
  runs `kernel` from an image that `dist use` rolls (`02:314`), and the exit's clean machine
  holds `aiopsctl` and a container runtime only (ADR-060 decision 30). Whether a `kernel`
  that runs as a container mounts the same host directory is not stated (`02:483`, item
  26).
- **An open field list in check 8.** The installed-artifact clause denies a bundle that
  changes an existing row, inserts a row enabled, or inserts a row of a plugin that is
  neither its own nor instantiable (`08:504`; `07:1891`), and ADR-060 decision 57 adds the
  `${env:}` and `${file:}` references. It says nothing of the other fields an inserted row
  may set, while a bundle layer may raise `required` and set `intercept` on a
  provider-bound key (`08:146`, `:148`), and a required row that is disabled stops boot
  (`08:459`).

## Decision

### The artifact

1. **One OCI image manifest per artifact.** `plugin pack` writes one OCI image manifest
   (`application/vnd.oci.image.manifest.v1+json`) whose `artifactType` is
   `application/vnd.aiops.plugin.v1` and whose `config` is the empty descriptor
   `application/vnd.oci.empty.v1+json`, the form the image specification gives an artifact
   with no config of its own (`github.com/opencontainers/image-spec@v1.1.1`, `manifest.md`,
   "Guidance for an Empty Descriptor" and "Guidelines for Artifact Usage"). The prefix
   `vnd.aiops` is question Q5. The digest of this manifest is the artifact digest: the spec
   `oci://<registry>/<repo>@sha256:<digest>` names it (`07:1852`), `plugins.lock` records it
   (decision 8), and `plugin sign` signs it (ADR-020). Its layers, in this order:

   | Layer | Title annotation | Media type | Present in |
   |---|---|---|---|
   | The manifest | `plugin.yaml` | `application/vnd.aiops.plugin.manifest.v1+yaml` | Every artifact |
   | The bundle | `bundle.yaml` | `application/vnd.aiops.plugin.bundle.v1+yaml` | Every artifact |
   | The module | `module.json` | `application/vnd.aiops.plugin.module.v1+json` | In-process code |
   | The content | `content.tar` | `application/vnd.aiops.plugin.content.v1.tar` | An artifact with a `content/` directory |
   | The fixtures | `fixtures.tar` | `application/vnd.aiops.plugin.fixtures.v1.tar` | A pack, and remote code with a `fixtures/` directory (note of 2026-12-24) |
   | The SBOM | `sbom.spdx.json` | `application/spdx+json` | Every artifact |
   | The attestation | as ADR-020 fixes | as ADR-020 fixes | Every artifact, as a layer or an OCI referrer (ADR-060 decision 18) |

   - The title annotation is `org.opencontainers.image.title`, so a generic OCI client
     lists the layers by file name. Each type appears at most once.
   - Note of 2026-11-27 (review round over the whole step, round 2): ADR-060 decision 19
     gives content to a pack, whose lock entry carries the content digest into the
     generation digest (decision 8). In-process code has no lock entry, so an artifact
     with a `content/` directory is a pack: `plugin pack` refuses in-process code with
     one, install refuses an in-process artifact with a content layer, and boot denies
     one that a home holds, naming ADR-060 decision 19.
   - A reader, `install` and the gate included, ignores a layer type it does not know and
     fetches no blob of it, as a reader of `plugin.yaml` ignores an unknown field of a
     higher minor; `plugin check` refuses one, as it refuses an unknown field (`07:120`).
     The `v1` of a type changes only with a break of that layer's container format; the
     schema of `plugin.yaml` keeps its own `manifestVersion` (ADR-048). Whether the layout
     is a frozen-additive contract is question Q7.
   - The module layer holds `{"path", "version", "sum"}`, the entry form of `plugins` in
     the site's `dist.yaml` (`08:401`), so install prints the `dist.yaml` lines of `08:397`
     from it.
   - The image reference of a remote plugin arrives at S2b with the remote runtime
     (ADR-060 decision 29), as one more layer type under the same `artifactType`. Note
     of 2026-11-30, with the acceptance of the S2b part (decision 23): the layer is
     `image.json`, of the media type `application/vnd.aiops.plugin.image.v1+json`,
     after the module layer in the order of the table. It holds the descriptor of the
     plugin image's manifest and names no registry, repository or tag, and its
     descriptor carries the annotation `aiops.plugin.image.digest`.
   - The SBOM is an SPDX 2.3 document in its JSON form, which `aiopsctl` writes itself
     with the standard library's `encoding/json`: `plugin pack` of a pack runs where
     `aiopsctl` is alone, with no builder image and no container runtime (ADR-060
     decision 30, P1), and the SBOM of the builder's images is ADR-044's, not this one.
     Writing it adds no linked module, so ADR-060 decision 34 asks nothing more. SPDX
     matches the SPDX expression of the manifest's `license` (`08:1345`) and the SPDX list
     data that `aiopsctl` embeds (ADR-060 decision 23).
   - A pack's SBOM lists the files of its content and fixtures layers with their digests
     and the pack's `license`. That of in-process code lists the build list of its module,
     each module with its path, version and sum, read with `go list -m -json all` from the
     author's toolchain, which code needs for `plugin check` (`07:1529`); it states no
     licence of those modules (`NOASSERTION`), since the licence scan of a build list is
     the builder's (`08:1345`; check 6).
   - If ADR-020 makes the attestation a layer, its subject cannot be the artifact digest,
     which would contain it; the subject per kind of artifact is ADR-020's.

   **On disk.** `plugin pack` writes the artifact as an OCI image layout
   (`github.com/opencontainers/image-spec@v1.1.1`, `image-layout.md`): the directory
   `artifact/` beside `plugin.yaml`, or the one `--out` names, holding `oci-layout`,
   `blobs/sha256/` with every blob of the table above, and `index.json`, whose descriptor
   of the image manifest carries `org.opencontainers.image.ref.name` set to the manifest's
   `version`. `plugin pack` refuses a directory that exists and is not empty, so a layout
   holds one artifact; `plugin check` step 7 packs into a directory of its own and removes
   it (`07:1573`). `plugin sign` reads that layout and writes into it what ADR-020 fixes
   (the signature, and the attestation where it is a referrer). `plugin push` reads it and
   copies the image manifest, every blob it names and what `sign` added to the registry,
   and prints the spec by digest (`07:1852`). A local-path spec (`07:1852`) names such a
   directory: `inspect`, `gate --against`, `install` and `verify` read it as they read a
   registry, and refuse a layout whose `index.json` does not name exactly one manifest of
   `artifactType` `application/vnd.aiops.plugin.v1`. The layout is written and read with
   the store of `oras-go` (decision 4), package `content/oci`, which implements that
   specification. Note of 2026-11-27 (the owner's answer to question Q8, decision 42):
   install and verify of remote code take a registry spec. Each refuses a local-path
   spec of remote code, names the reason and `plugin push`, and writes nothing;
   `inspect` and `gate --against` read a local path of remote code as they read any
   other. Note of 2026-11-30, with the acceptance of the S2b part (decision 47, the
   answer to question Q13 of that part): for remote code `index.json` also names the
   manifest of the plugin image, with `org.opencontainers.image.ref.name` set to
   `image-` and the 64 hexadecimal digits of its digest, and `plugin push` tags the
   image so. The rule above stands: exactly one manifest of the `artifactType`
   `application/vnd.aiops.plugin.v1`.

   Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the sixth
   repair round of group 3, S2b report §4 (av) 2). The tag of the artifact in the registry
   is the version that the descriptor above carries, so a version that a registry holds as
   no tag is refused by `plugin pack`, before it writes the layout, and by `plugin push`,
   before it writes the repository, `ErrRefused` naming the version and the form a
   registry takes, `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`. A version that is Semantic
   Versioning 2.0.0 may carry build metadata, as `0.1.0+build.1`, and may run past 128
   bytes, and a registry holds neither; the version stays Semantic Versioning 2.0.0
   (ADR-048 decision 1, its note of 2026-12-10). Not chosen: a documented encoding of the
   tag that the version does not fix, with the version kept in `plugin.yaml`, which would
   change decisions 1 and 25.

2. **What each command fetches and verifies.** Every blob is checked against the digest of
   its descriptor before it is used. A command that verifies the signature over the image
   manifest, as ADR-020 fixes, fetches the image manifest and the signature first and uses
   no other blob until the signature verifies.
   - `plugin inspect` fetches the image manifest, `plugin.yaml` and the bundle, and never
     the content, module or image (ADR-060 decision 58; `08:373`; `07:1853`). It verifies
     no signature, since it installs and runs nothing: it prints the artifact digest and
     that no signer was verified, and `install` verifies the signature over that same
     digest. The content paths it prints come from the annotation
     `aiops.plugin.content.paths` (its prefix is question Q5) on the content layer's
     descriptor, a JSON array of the paths in the layer in the order of decision 3. `plugin
     pack` writes it, and install refuses an artifact whose content layer holds other
     paths.
   - `plugin gate --against` fetches what `inspect` fetches and the attestation, and
     verifies no signature: it does not evaluate check 5 (ADR-060 decision 17).
   - `plugin install` verifies the signature, then fetches `plugin.yaml`, the bundle, the
     module and content layers and the attestation; it never fetches the fixtures or the
     SBOM.
   - `plugin verify` verifies the signature and fetches what install fetches and the
     fixtures (`07:1512`); from S6a an index fetches the fixtures too (community:192).
   - Note of 2026-11-30, with the acceptance of the S2b part (decision 25): for remote
     code, `plugin push` copies the image before the artifact, into the same
     repository; `plugin inspect` prints the image reference from the annotation of
     the image layer and fetches no blob of the image; `plugin install` also fetches
     `image.json` and nothing of the image; and `plugin verify` has the container
     runtime pull the image by the reference that a unit names, only after the
     signature and the attestation hold.

3. **The content layer and the content digest.**
   - `plugin pack` writes the artifact's `content/` directory as one uncompressed tar in a
     canonical form: one entry per regular file, sorted by path in byte order; each path
     relative to `content/`, slash-separated, valid UTF-8 and already clean (no empty, `.`
     or `..` component and no leading `/`); mode 0644, user and group 0 with empty names,
     modification time 0; a ustar header, with a pax header only for a path that the ustar
     fields cannot hold; no other entry type and no extended attribute; the two zero blocks
     that end an archive and nothing after them. A directory is implied by the paths in it.
   - The content digest is the digest of that layer's descriptor. Since the form is
     canonical, writing an unpacked tree again in it gives the same bytes, so one digest
     serves the pull and every later check of the tree (question Q3), and no compressor's
     output has to stay stable across versions. Content is text (`07:1328`), so little is
     lost without compression.
   - Install refuses, before it writes anything, a content layer that is not in that form
     (writing back the entries it read must give the same bytes), that holds a link, a
     device or a directory entry, or that holds a path outside the rules above. It unpacks
     into a staging directory beside `$AIOPS_HOME/content/<plugin id>/` and renames the
     staging directory to that path, which no tree occupies then: decision 7 never
     replaces a tree that a profile names, and install removes a leftover one first
     (decision 10). A reader sees no tree or the whole one.
   - Note of 2026-12-24, decided under the owner's delegation of 2026-12-05: remote code has
     the layer too. The suite of `signals` reads payloads of the sender, and `plugin verify`
     has no plugin directory, the case that ADR-020 decision 34 names. The digest of the
     artifact covers it, as it does that of a pack.
   - The fixtures layer has the same form; nothing unpacks it into the home. The name lint
     of `plugin check` step 1 already covers content paths (`07:1567`).

4. **The OCI client** that `plugin pack`, `sign`, `push`, `inspect`, `gate --against`,
   `install` and `verify` use is
   `oras.land/oras-go/v2@v2.7.0`, which `08:1403` and licence:43 already list among the
   linked libraries (as ORAS, Apache-2.0, without a version). The operations plugin links it
   (ADR-060 decision 41), and with it both binaries of the release table (`08:359`); `boot`
   links no OCI code. Its register entry (ADR-060 decision 51) and its entry in the licence
   record land with the first commit that links it (ADR-060 decision 34).

   Read in `oras.land/oras-go/v2@v2.7.0` (tag `v2.7.0`, published 2026-10-23): `LICENSE` is
   the Apache License 2.0 with "Copyright 2021 ORAS Authors", and the module has no
   `NOTICE` file. Its `go.mod` requires `go 1.26.0`, as the root module does, and three
   modules, and its packages import only these, each read in that module at that version:
   - `github.com/opencontainers/image-spec@v1.1.1`, the packages `specs-go` and
     `specs-go/v1`: `LICENSE` is the Apache License 2.0 with "Copyright 2016 The Linux
     Foundation". Its `go.mod` also requires two modules that only its `schema` package
     imports, and no package of `oras-go` imports `schema`. They enter the module graph
     and `go.sum` but not the package graph. Both licences are on the L7 allow-list
     (`08:1336`), so the scan passes whether it reads the package graph (L7; licence:204)
     or the build list (L16, `08:1345`):
     - `github.com/russross/blackfriday@v1.6.0`: `LICENSE.txt` is the Simplified BSD
       License (BSD-2-Clause) with "Copyright © 2011 Russ Ross"; its `go.mod` requires
       nothing.
     - `github.com/santhosh-tekuri/jsonschema/v5@v5.3.1`: `LICENSE` is the text of the
       Apache License 2.0, sections 1 to 9, with no copyright line, and the module has no
       `NOTICE` file; its `go.mod` requires nothing.
   - `github.com/opencontainers/go-digest@v1.0.0`: `LICENSE` is the Apache License 2.0
     with "Copyright 2019, 2020 OCI Contributors" and "Copyright 2016 Docker, Inc.". Beside
     it, in the directory of the package `digest`, `LICENSE.docs` is the text of Creative
     Commons Attribution-ShareAlike 4.0 International, and the module's `README.md` says
     that `README.md` and `CONTRIBUTING.md` are under "the Creative Commons Attribution
     4.0 International License" set forth in that file. How the licence scan treats that
     file is question Q6.
   - `golang.org/x/sync@v0.24.0`, the packages `errgroup` and `semaphore`: `LICENSE` is
     BSD-3-Clause with "Copyright 2009 The Go Authors", with the Go `PATENTS` grant. The
     root module already requires it at that version.

   **The exit's registry.** The layout needs from a registry what the image specification
   1.1 adds to a manifest: `artifactType`, an empty config blob, and layer types outside
   the image layer types, all stored byte for byte. It needs the referrers API only if
   ADR-020 makes the signature or the attestation an OCI referrer, and `oras-go` falls
   back to the referrers tag schema where a registry has none (`registry/remote`,
   `SetReferrersCapability`). The exit runs the registry program of
   `github.com/distribution/distribution/v3@v3.1.2` (tag `v3.1.2`, published 2026-09-24),
   read at that version: `LICENSE` is the Apache License 2.0 with its appendix left as the
   template, so it carries no copyright line of its own, and the module has no `NOTICE`
   file. Its handler of an OCI manifest keeps the pushed bytes and checks only that the
   blob of each descriptor exists, whatever its media type (`manifest/ocischema`,
   `registry/storage/ocimanifesthandler.go`), and the module has no referrers API, so the
   exit reaches a referrer form, if ADR-020 picks one, through the tag schema. The image
   that runs it is pinned by digest, with its register entry and the licences of its
   layers, in the commit that adds the `s2a-exit` job, before S2a ends (ADR-060 decision
   34). Note of 2026-11-25: it is pinned ahead of that job. The register entry
   `distribution-registry`, mode `tool`, pins the Docker Official Image
   `registry:3.1.2@sha256:82f6ff4a7f982960c8aa51617fea3aabc485df6e55cce80d22deb1de36f1bc3c`,
   whose `/bin/registry` reports v3.1.2; the module's licence was read again that day,
   and the licences of the layers, Alpine 3.24.4 packages, in the image's
   `/lib/apk/db/installed`, as the licence record row "Test registry of the S2a exit"
   lists them. The layers hold GPL-2.0 packages, so the image is pulled in CI only and
   never shipped (L5).

### The install

5. **The files install keeps, and the group.**
   - Install writes the image manifest, `plugin.yaml` and the bundle, byte for byte, into
     `$AIOPS_HOME/bundles/<plugin id>/` as `artifact.json`, `plugin.yaml` and
     `bundle.yaml`, and appends the plugin id to the profile's bundle list as a direct
     bundle at its end (`07:1855`; `08:121`; plugin record §11). A bundle carried by an
     artifact is addressed by its plugin id (community:296; `00:658`). The attestation and
     the verified signer are kept where ADR-020 puts them, in that directory unless ADR-020
     names another path under the home.
   - A bundle name that holds `/` is a plugin id and never the name of a first-party
     bundle, which is `aiops-<name>` (`00:658`). Boot reads such a bundle, and the
     `plugin.yaml` beside it, from the home only, never from `--bundles` or the bundles
     shipped in the binary (`internal/serve/serve.go`), and applies the installed-artifact
     clause of check 8 to exactly those bundles (decision 11). Upgrade note of 2026-11-26
     (review round over the whole step): S1 read a bundle named `<owner>/<name>` from
     `--bundles` or the home like any other, so an S1 home whose profile lists one boots
     under S2a with each of its rows denied by check 5 and, where they are required, exits
     3. Such a bundle has to be renamed without `/`, in the profile and under `bundles/`,
     before the upgrade; the denial of an artifact with no `artifact.json` and no lock
     entry says so.
   - Boot mounts the rows of that bundle under one `core:group` row that it adds itself,
     whose id is the `<name>` segment of the plugin id, so a row id is `<name>:<row>`
     (`08:159`; `08:391`; `07:1817`). The group row is enabled, holds only the bundle's
     rows, and states every role that one of them states, so it mounts wherever a child
     does. A bundle can neither name its group nor place a row outside it. The loader
     records the plugin id as the origin artifact of each row under the group (ADR-060
     decision 19).
   - `plugin enable <name>:<row>` writes `{id, enabled: true}` for that id into the
     profile layer (`07:1737`; `08:375`).

6. **A second artifact of the same name under another owner** is question Q2. Whatever
   the answer, install decides it before it writes anything (`08:374`). At boot, a group
   whose id equals the id of a row composed before it, such as a first-party row that a
   later release adds under that id, is a denial of check 8 on the bundle of that
   installed artifact, which may insert new ids only (`08:143`, `:504`): boot inserts none
   of that artifact's rows, names the artifact, both ids and check 8 at boot and in the
   dump (`08:508`), and composes the rest of the profile. A composition error, the S1
   handling of an existing id (`boot/compose.go`), would instead stop the boot of every
   profile that holds the artifact after such an upgrade.

7. **One digest per plugin id per site.** The content directory `content/<plugin id>/` is
   one path per site (`07:1843`; `02:313`), and from S2b a remote plugin has one shared
   instance per site (`08:386`; `02:312`), so a site holds one digest of a plugin id. This
   departs from dsh, which installs with pnpm inside each profile directory, so that each
   profile can hold its own version of a package (dsh-architecture §4.2). Install into a
   profile of an id that another profile names, with its kept files (decision 5) at the
   same digest, appends that profile's bundle list and reuses them. Install of an id that
   a profile names at another digest refuses, names the kept digest and the profiles that
   name the id, and writes nothing. A
   new version arrives by `update` at S6b (`08:377`), or by `remove` and `install`. A
   `profile rollback` at S6b that would return a lock to another digest of an id
   (`08:378`) is bound by this rule or needs content kept per digest; S6b chooses, and its
   step names the choice.

8. **`plugins.lock`.** Where it lives is question Q1. It is YAML, read by `boot` and
   written by the operations plugin (ADR-060 decisions 6 and 41), replaced by a rename,
   and holds one entry per locked artifact, sorted by id:

   ```yaml
   lockVersion: 1
   artifacts:
     - id: acme/connector-x
       digest: sha256:<digest of the image manifest>
       content: sha256:<digest of the content layer>   # absent without a content layer
   ```

   In-process code is pinned by the signed distribution manifest and has no entry
   (`07:1841`; `00:478`). Where the verified signer of each digest is kept is ADR-020's
   (`07:1841`, R17; ADR-060 decision 26); this ADR adds no field for it. The locks section
   of the generation digest (`boot/digest.go`; `08:184`) holds, per entry that the composed
   profile reads, the pair (id, digest) and, where the entry has content, the pair
   (`content/<id>`, content digest). A plugin id holds one `/` and `content/<id>` two, so
   the names never meet, and the encoding of `boot/digest.go` does not change.

9. **What install kept, at boot,** is question Q3.

10. **Remove.** `remove <id> --profile <p>` (ADR-060 decision 47) takes the id out of the
    profile's bundle list and drops its lock entry as question Q1 places the lock. In the
    profile layer it drops the `enabled` field of every item whose id is under the
    artifact's group, and an item left with its id alone, so that a later install leaves
    those rows disabled (`00:478`). It keeps every other field there, such as a config or
    a credential reference that the operator set, and prints each item it kept: a later
    install of the same id finds them again, and until then boot warns on each as an
    unknown id (`08:160`). `bundles/<plugin id>/` and `content/<plugin id>/` go when no
    profile names the id. Install writes those directories before it changes the lock and
    the bundle list, and remove deletes them after, so a failure that restores the
    snapshot of `08:374` never leaves a lock entry without its files. A failure between
    those steps can leave either directory with no profile that names the id; install
    removes such a leftover, and says so, after the checks of decision 7 and before it
    writes. Note of 2026-11-23: `remove` deletes the two directories only after a final
    result that shows the change, or when no process runs the profile, and keeps them
    where the verdict stays unknown (ADR-062 decision 11). Note of 2026-11-30, with the
    acceptance of the S2b part (decisions 35 and 37): for remote code, install writes
    the files of decision 28 in the same write as the kept files, before the lock and
    the bundle list change. `disable` and `remove` delete the pin first, before the
    submission that unloads the proxy. When no profile names the id, `remove` deletes
    the unit files, the directory of the instance and the line of the endpoint table
    with the two directories above, under the same note of 2026-11-23, and it stops a
    unit that still runs before it deletes the unit files. `disable` stops a shared
    unit when no enabled row of any profile names its plugin, after a result that shows
    the change.

### The gate rule

11. **Check 8 on the bundle of an installed artifact.** As written (`08:504`; `07:1891`;
    plugin record §12) and with ADR-060 decision 57, check 8 denies the bundle of an
    installed artifact that holds anything but `insert` items; that inserts a row whose
    `enabled` is not `false`; that inserts a row whose `plugin` is neither the artifact's
    own id nor a first-party plugin whose manifest in the module table says
    `instantiable: true` (`07:132`; ADR-060 decision 19); or that holds an `${env:}` or
    `${file:}` reference. A `core:group` or `core:include` row is not a row of such a
    plugin, so the clause denies it: the group is the launcher's (decision 5), and an
    include would mount a file the artifact does not carry. Which other fields such a row
    may set is question Q4. Each entry point that evaluates check 8 (ADR-060 decision 17)
    evaluates this clause on the bundle it reads. Note of 2026-11-30, with the
    acceptance of the S2b part (decision 27): for remote code the clause is narrower.
    The bundle holds exactly one row, and that row's `plugin` is the artifact's own id;
    a first-party plugin marked `instantiable` is not open to it. A remote bundle with
    no row, with a second row or with a row of another plugin is refused by `plugin
    check` and denied under check 8, and the one gate text gains the three with the
    commit that builds the clause (`08:506`).

### The connector template

12. **What `aiopsctl plugin new connector` writes** (`07:1526`, `:1549`):
    - `plugin.yaml`: the hand-written half that ADR-048 requires of a pack, with the id
      the command is given, `<publisher>/connector-<system>` or, with `--contrib`,
      `contrib/connector-<system>` (`00:657`; `08:407`), `version: 0.1.0`,
      `license: Apache-2.0`, `publisher.id` equal to the owner segment,
      `stability: experimental`, `scope` set to process in the form ADR-048 fixes, a list
      or one value (`07:94`, `:128`; ADR-060 decision 33), and `runtimes: []` (`07:129`;
      `08:387`); then the generated half that `plugin check --write` derives,
      `requires.definitions` of the registries the rows feed and no `pluginApi` (`07:139`).
    - `bundle.yaml`: one `insert` item with one row per instantiable plugin of the release
      it runs against (`--against`, by default the release this `aiopsctl` was built from;
      ADR-060 decision 24), or per plugin that `--plugin <id>` names, a flag that may be
      repeated. Each row has `id` the plugin's name, which a row id defaults to (`00:657`);
      `plugin` the plugin's id; `roles: [api, worker]`, as in the worked pack (`07:1694`),
      and never `edge`, so that no row lands in the internet-facing role by omission
      (`08:156`); `enabled: false`; and `config` the first entry of the root `examples` of
      the `configSchema` that the release's signed manifest carries for that plugin
      (ADR-060 decision 20). Against a release that serves no instantiable plugin, as the
      shipped release at S2a, the command fails with that reason and writes nothing.
    - `fixtures/` with a README that names the cases that step 5 and the scenario read,
      and no case. Step 5 runs, for each registry the pack's rows feed, that registry's
      suite on the pack's rows (`07:1571`; ADR-060 decision 46), and for a pack each
      obligation of the suite takes its recorded case from the pack's fixtures, at the
      path the suite fixes for that obligation: `fixtures/<registry>/<obligation id>.json`
      for `echoers` at S2a. An obligation whose case is missing fails with its id and the
      path it read. So a fresh pack fails step 5 with one line per obligation (`07:1561`;
      `08:1264`; ADR-060 decisions 24 and 30, P1), and the fixture of P1 holds one case per
      obligation. The files of the echo scenario sit beside them, in the layout that
      scenario fixes (ADR-060 decision 49).
    - `README.md`: what the pack connects to, the `plugin enable <name>:<row>` lines, and
      the profile-layer patch with which an operator sets a row's config, since a patch
      replaces the whole config (`08:157`) and the bundle may hold no `${env:}` or
      `${file:}` reference (ADR-060 decision 57). `LICENSE`, Apache-2.0, and a CI workflow
      with one job that runs `aiopsctl plugin check ./`, as the Go template has
      (`07:1559`).
    - No `content/` and no `testenv/`: content is optional (`07:1838`), and the test
      environment against which an author records is the author's (`07:1658`).

    The examples are the files `testdata/config/*.json` of the instantiable plugin, which
    step 3 of `plugin check` already validates against the derived schema (`07:1569`):
    `plugingen` writes them, in the byte order of their names, as the root `examples` of
    the `configSchema` it derives, so the release's signed manifest carries them (ADR-060
    decisions 11 and 20), and "the first entry" is the first of them. `examples` is a
    keyword of JSON Schema 2020-12, so this adds no field to the manifest. Two rules follow
    for an instantiable plugin, and `plugin check` enforces them: it has at least one such
    file, and no file holds an `${env:}` or `${file:}` reference, so a pack written from
    it passes check 8. At S2a the template job and step P1 write one row of the toy
    instantiable echoer of the test release (ADR-060 decisions 24 and 38); from S8a the
    same command writes rows of `tool-mcp`, `signal-ingest-generic-json` and
    `notifier-webhook` with no change here.

### The home

13. **The paths of `$AIOPS_HOME` and how a `kernel` mounts them.** `aiopsctl` runs on the
    host and writes the home; a `kernel` reads it, as a binary on the host or as a
    container (`02:294`, `:307`, `:314`):

    | Path under `$AIOPS_HOME` | Written by | The kernel mounts it | Source |
    |---|---|---|---|
    | `profiles/<p>/profile.yaml`, the bundle list | `aiopsctl` `profile init`, `install`, `remove` | Read-write from S6a | `08:121`; ADR-060 decision 27 |
    | `profiles/<p>/aiops.patch.yml`, layer 2 | The operator; `aiopsctl` `enable`, `disable`, `remove` (decision 10) | Read-write from S6a | `08:122`, `:375`; ADR-060 decision 57 |
    | `aiops.patch.yml`, layer 3 | The operator | Read-only | `08:123` |
    | `plugins.lock`, where question Q1 puts it | `aiopsctl` `install`, `remove` | Read-write from S6a | `07:1841` |
    | `bundles/<plugin id>/` | `aiopsctl` `install`, `remove` | Read-write from S6a | Decision 5 |
    | `content/<plugin id>/` | `aiopsctl` `install`, `remove` | Read-write from S6a | `07:1843`; `02:313` |
    | `trust.yaml` | `aiopsctl` `trust add` | Read-only | `07:1840`; ADR-060 decision 26 |
    | The records of `dist use` and of install: the verified signer and the digest | `aiopsctl` `dist use`, `install` | Read-write from S6a; their names and form are ADR-020's, under the home and outside `run/` | ADR-060 decisions 26 and 33 |
    | `image.yaml`: one field, `image`, the reference by digest of the image that `dist use` verified | `aiopsctl` `dist use` | Read-only, and the kernel does not read it: the host starts the container from it (decision 15) | ADR-060 decision 22 |
    | `write.lock`, the one write lock of the home | `aiopsctl`: every method of the operations library that writes the home holds it | Read-write from S6a, as a file, which the plugin manager locks; at S2a the kernel does not read it | ADR-061 decision 19 |
    | `snapshot/`: a copy of every file a write replaces or deletes and the list of the paths it creates | `aiopsctl`: every method of the operations library that writes the home, which removes it after the submission or restores it | Read-write from S6a, and no command removes the directory itself; the kernel does not read it at S2a | ADR-061 decisions 17 and 19 |
    | `run/` | The kernel: `status.json`, `stores.json` with the plugins that keep the data of each profile (ADR-064 decision 30, its note of 2026-12-24), the files of the test control rows, and from S6a `admin.json`, the port and the certificate of the internal listener (ADR-067 decision 10); until then `reload.sock` and `reload.lock` of `reload-socket` (ADR-062) | Read-write | ADR-059 decision 31; `internal/runfile/runfile.go` |

    At S2a the kernel writes nothing outside `run/`. Later paths join the table with their
    step: `tenants/` at S4b and `profiles/<p>/compatibility.yaml` at S6b (`08:508`). From
    S6a `plugin-manager` writes the profile files from inside the kernel (`08:369`;
    `03:71`), so the step that builds it changes the mount of the paths it writes.
    Note of 2026-11-30, with the acceptance of the S2b part (decisions 28 and 60). At
    S2b the rows of remote code join the table: `sidecars.json`,
    `remote/units/<plugin id>/`, `remote/kernel/`, `remote/pins/` and
    `remote/instances/<plugin id>/`, with the writers of the table of decision 28,
    among them `plugin start`, `plugin enable` and `plugin renew-kernel`, which ADR-041
    and the S2b part of ADR-061 add. The kernel mounts each read-only and still writes
    nothing outside `run/`.
    Note of 2026-12-24 (S6a; ADR-067 decisions 2 and 4). The plugin manager works in the
    kernel, so a container that runs it mounts read-write, over the read-only home,
    `profiles/`, `bundles/`, `content/`, `verified/`, `remote/`, `snapshot/`, `index/`, the file
    `write.lock` and `run/`, and nothing else. `trust.yaml`, `operator/`, `image.yaml`, the site
    layer `aiops.patch.yml` and `incoming/` stay read-only. The endpoint table is
    `remote/sidecars.json`; a home that has none there is read at `sidecars.json`, and its next
    write puts the table in the new place. Every write of a home makes the directories that are
    missing, so a home that `aiopsctl` has written has each source of a mount.

14. **Ownership.** One user of the host, the site user, owns the home and everything in
    it. `aiopsctl` creates the home and `run/` with mode 0700, writes each file with mode
    0600 and replaces it by a rename in its directory, except `write.lock`, which it
    creates once with mode 0600 and never renames or deletes, since the lock binds to one
    inode (ADR-061 decision 19), and refuses to write into a home whose owner is not its
    effective user, so a run as another user cannot leave a file that the kernel cannot
    read. The kernel, as a binary or as a container, runs with the uid and gid of the
    home's owner as the host sees them. For a container that is a property of the
    runtime's user mapping, not of the image: the container runtime of the exit's clean
    machine (ADR-060 decision 30) is rootful Docker, run with `--user <uid>:<gid>` of the
    owner, and any other runtime and mode qualifies whose mapping gives the same, such as
    rootless Podman with `--userns=keep-id`. A mapping to a subordinate uid of the host
    cannot read a 0600 file of the home, and boot then fails on the first file it reads.
    On a host with SELinux enforcing, each bind of decision 15 also needs a label the
    container may read (the `z` option of the bind in Docker and Podman), which the exit
    does not test. Only the site user can then read `operator/site.key`, by which `aiopsctl` is
    known to the kernel from S6a (ADR-067 decision 9; until then, open `run/reload.sock`, the socket of
    ADR-062), and no other unprivileged user of the host reads or changes a file of the
    home between install and boot. Any protection of the records of install and `dist use`
    beyond that is ADR-020's (`07:75` R17). Note of 2026-11-27 (review round over the
    whole step, round 2): the server holds the home to the same rule. It refuses a home
    or a `run/` whose owner is not its effective user, before it creates
    `run/process.lock`, and names a lock file it cannot open instead of calling it held
    by another process. A `run/` of another mode, as the S1 server created it with mode
    0755, is set to 0700 at the start of the server and at a write of `aiopsctl`, each of
    which says so (upgrade note of the S2a report). Note of 2026-11-27 (the owner's
    answer to question Q9, decision 43): one directory is a stated exception of the mode
    0600. The directory of an instance of remote code, `remote/instances/<plugin id>/`,
    has the mode 0755 and its files the mode 0644, so that the user of a unit reads the
    one directory the unit binds; the home and the three directories above that one are
    of mode 0700, which `aiopsctl` checks and sets at every install of remote code and
    every `plugin start` (decision 30). Note of 2026-11-28 (the second set of the
    owner's answers of that date, to questions Q20 and Q21; decisions 56 and 57): the
    sentence on SELinux is read with its effect. The label that the `z` option gives is
    the shared one: on a host with SELinux every file of the home then carries a label
    that every container of the host may read, the credential directories among them.
    SELinux adds no separation between instances or between an instance and the
    kernel's key, and the guard is the closed directories and the mount namespace, as
    on a host without SELinux. The option `Z` is never written on a bind of the home.
    The directory of an instance gets its label from no bind: `aiopsctl` writes it, at
    install of remote code and at every `plugin start` (decision 30). Note of 2026-11-29
    (the owner answers of that date, to question Q29; decision 68): for remote code on
    Podman this decision is narrowed, and the owner accepts the narrowing with the
    answer. A unit runs on the rootless Podman of the site user alone, and so does the
    kernel container of a site with remote code on Podman, since the kernel and the
    instances are containers of one runtime (ADR-063 decision 27). `plugin start` and
    the systemd unit for Podman refuse rootful Podman by name. For the kernel container
    of a site with no remote code, rootful Podman with the user of the home qualifies
    as written. Note of 2026-11-30, with the acceptance of the S2b part (decision 30):
    `aiopsctl` creates `remote/`, `remote/instances/` and `remote/instances/<owner>/`
    with mode 0700. Install of remote code, `plugin start` and `plugin renew-kernel`
    read the owner and the mode of the home and of those three, refuse one that the
    site user does not own, and set one of another mode to 0700 and say so, as this
    decision has `run/` set.

15. **The container form.** A `kernel` container gets the home bound at the same path it
    has on the host, read-only; `run/` bound over it at the same path, read-write; the
    user of decision 14; and these variables of the environment that starts it:
    `AIOPS_HOME` set to that path; every `AIOPS_REF_*` variable, which `${env:}` reads
    (`08:162`) and which an operator's profile or site layer may name for a pack row
    (ADR-060 decision 57); and `AIOPS_AGENTS_PAUSED` and `AIOPS_TELEMETRY_DISABLED` where
    they are set, which boot reads (`08:126`). The form needs no other variable. `run/`
    exists before the container starts, since `aiopsctl` creates it with the home. The
    same path on both sides lets every dump, status and message name one path, and it is
    the Helm form of `02:313` ("mounted into `kernel` at the same path"). Directories are
    bound and never single files, because `aiopsctl` replaces a file by a rename, which a
    bind of one file does not follow. The directory of `--refs-dir`, and the directory of
    each file that `--patch` or `--limits` names, given by an absolute path, are bound
    read-only at their own paths, outside the home (`internal/serve/serve.go`). On the
    exit's clean machine the test starts the image that `image.yaml` names in this form
    (decision 13; ADR-060 decisions 22 and 30), on the home of step C3, whose files are
    0600, and step C4 passes only when the kernel has composed `dev` from those files and
    written `run/status.json`, which the host sees owned by the home's owner. How a chart
    delivers the home to a cluster, and to several replicas, stays with `deploy/helm` and
    ADR-038 (`02:479`, item 22). Note of 2026-11-29 (the owner answers of that date, to
    question Q30; decisions 45 and 69): the networks of a kernel container at S2b. On
    Docker it starts with no network, and from the first `plugin start` its only networks
    are those of instances (decision 45). On Podman it starts on an internal network that
    holds it alone, which the operator makes on the rootless Podman of the site user
    before starting it, and `plugin start` connects it to the network of each instance
    with no restart.
    - Note of 2026-12-11, decided under the owner's delegation of 2026-12-05 (the tenth
      repair round of group 3, S2b report §4 (ay) 1). The form passes a variable that
      carries a value of the site to the runtime by its name alone, `-e KEY`, which docker
      and podman resolve from the environment of `aiopsctl`: every `AIOPS_REF_*`, and
      `AIOPS_AGENTS_PAUSED` and `AIOPS_TELEMETRY_DISABLED` where they are set, reach the
      environment of the container as the form says, and no value of the site is on argv,
      which `/proc` makes readable to every user of the host (decision 14). `AIOPS_HOME`
      keeps its value, the path of the home and no secret. Not chosen: the values on
      argv, which the form names but which expose them.

    Note of 2026-12-19 (S3, group 1; ADR-064 decision 36, recorded in the addition of
    that date below): the kernel container gains two networks for S3. The store network
    holds the kernel container and the bundled database and object store and has no
    route out, or, with the operator's own database or S3-compatible endpoint, is an
    operator-named network that routes to those endpoints; the routed network carries
    the kernel's listeners and outbound dials from S7. The kernel container starts on
    the store network in place of the no-network mode of Docker decision 45 and the
    internal network that held it alone on Podman decision 69, and `plugin start`
    connects it to an instance's network with no detach on both runtimes. The networks
    of remote instances stay as S2b made them. The state of the implementation is
    recorded in the addition below.

## Consequences

- The S2a code gains, in the operations plugin, the writer and reader of decisions 1 to 3
  on `oras-go`, for a registry and for the local layout of decision 1, and the checks of
  decisions 3, 6, 7 and 10 at install. `boot` gains the reader of `bundles/<plugin id>/`,
  the group row of decision 5, the boot rule of decision 6, the clause of decision 11 and
  the lock entries of decision 8; the bundle names of `profile.yaml` admit a plugin id;
  `internal/serve` creates `run/` with mode 0700 and finds it present under a read-only
  home.
- The exit gains the container case of decision 15: the kernel reads the 0600 files of
  the home and writes `run/` under the user mapping of decision 14.
- A site cannot hold two digests of one plugin id, and, with question Q2 (a), two
  artifacts of one name in one profile, so two publishers' packs for one system never
  share a profile.
- The exit's pack fixture of step P1 carries at least one content file, so that step C1
  prints a content path and step C3 unpacks one (ADR-060 decision 30).
- The layout, the media types and the annotation key are documented in the repository for
  third parties with the attestation type (ADR-060 decision 18). Their first publication
  waits for L14 (`08:1343`); with question Q7 (a) they are frozen-additive from then.
- The root module gains `oras-go` and two modules through it, and two more in its module
  graph and `go.sum` only; `golang.org/x/sync` is already in its graph. The licence report
  of both binaries lists them (ADR-060 decision 36). The release builds pass only once
  question Q6 is answered and the scanner follows the answer.
- The exit runs a registry of Distribution v3.1.2, whose image is pinned with the job.
- At S6a the read-only mount changes for the paths `plugin-manager` writes (decision 13).

## Edits on acceptance

Made in the commit that records the owner's answers, as `08:996` has an ADR's edits land
in the same change:

- `02:483` (item 26): settled by decisions 13 to 15. `02:313`: in D-2 the directory is
  bound into a `kernel` container at the same path, read-only.
- `07:72` (R14): this ADR fixes the artifact form, the local layout, the layer forms of
  the content and the fixtures, and the path of a pack's conformance case per obligation
  (decisions 1, 3 and 12). A `bundle.yaml` is a bundle layer (`08:143-148`) with the
  clause of decision 11. The rest of the fixture directory is fixed with the scenario
  that reads it, the echo scenario at S2a (ADR-060 decision 49) and the connector
  scenario at S8a start, and the config keys of `tool-mcp` rows stay for S8a start.
- `07:1650-1660` and `07:1690-1708`: the layout of decisions 1 and 3, and a bundle with no
  `${env:}` reference at `07:1697`, whose endpoint the operator sets in the profile layer
  as decision 12 describes.
- `07:1841`, as question Q1 is answered.
- `08:121` (layer 1) and `08:430` (profile files): the bundle of an installed artifact is
  `$AIOPS_HOME/bundles/<plugin id>/bundle.yaml`.
- The one gate text of ADR-060 decision 16: the clause of decision 11, the boot rule of
  decision 6, and the clauses that the answers to questions Q3 and Q4 add.
- The lines that the chosen option of question Q2 names.
- The lines that the chosen option of question Q6 names, and with question Q7 (a) `00:266`
  and the table of `08:912-920`.

## Questions for the owner

Each question gives its options, the recommended one, why, and when the answer is needed.

**Q1. Is `plugins.lock` one file per site or one per profile?** `07:1841` says "Site
file". `install --profile` and its restore rule treat it as a file of the profile
(`08:374`, `:395`), as dsh does: its lock sits in the profile directory and is restored
with the profile's manifest from one snapshot (dsh-architecture §4.2), the install that
`08:76` (row 34) adapts. Either way one site holds one digest per plugin id, and an S6b
rollback that changes a lock digest is bound by that rule (decision 7).
- (a) One per site, `$AIOPS_HOME/plugins.lock`, as `07:1841` has it. A profile's
  generation digest takes the entries whose id its bundle list names, and an entry goes
  when no profile names the id.
- (b) One per profile, `$AIOPS_HOME/profiles/<p>/plugins.lock`, beside the two files it is
  restored with. A profile's generation digest takes its own file whole. Install reads
  the other profiles' locks for the rule of decision 7. `07:1841` becomes "Profile file".
- Recommended: (b). It is the dsh shape for the lockfile, the snapshot of `08:374` becomes
  one profile's three files, and a lock has the scope of the generation digest it feeds;
  the cost is one edited line of `07` and a read of the other locks at install and
  remove. Needed before the first commit that writes `plugins.lock` merges.
- **Answered 2026-11-23: (b)**, decision 16.

**Q2. What does install do when an artifact of the same name under another owner enters
a profile?** The group of `acme/connector-x` and that of `beta/connector-x` are both
`connector-x` (`08:391`; `00:657`). The naming rule makes this the common case for packs:
every third-party pack for one system is named `connector-<system>` or `<contribution
noun>-<system>` (`00:657`; T7, `08:1363`), so two publishers' packs for VictoriaLogs are
both `connector-victorialogs`. dsh names a bundle by its scoped package name
(`@deepseek-ai/dsh-base`; dsh-architecture §3.1, §3.2), so two owners' bundles of one
short name coexist there as packages, and a profile here names a bundle by its plugin id
under every option (community:296). dsh mounts no group per bundle (§3.2), so the group,
and a clash of its id, depart from dsh under every option (`00:478`).
- (a) Install composes the target profile with the artifact's bundle appended, as boot
  would, and refuses when the group id equals the id of any row of that composition, the
  group of the other artifact included. It names both, writes nothing and exits 1 with the
  reason (ADR-060 decision 23). "Two packs cannot collide" then reads "two artifacts of
  one name never compose together: the second install is refused", so two publishers'
  packs for one system never share a profile; the operator removes one or installs the
  other into another profile. A first-party row that a later release adds under a group's
  id is caught at boot by decision 6, which leaves the artifact's rows out and names the
  clash, and the operator then removes the artifact. Edits `08:391`, `07:1817` and
  community:298 to that reading.
- (b) The group carries the owner, with a separator outside kebab-case so that no two ids
  meet, for example `acme.connector-x:logs`. Two publishers' packs for one system share a
  profile, and no first-party row id, which is kebab-case, can take a group's id. Edits
  `00:657` (a row id is kebab-case), `08:391`, `07:1737`, `07:1817` and community:298.
- (c) `install --as <group>` names the group when the default is taken, and the profile
  records the alias. Departs from "one group named by the artifact" (`00:478`).
- Recommended: (a). It keeps the written row id `<pack name>:<row>` and the `plugin enable
  <name>:<row>` lines of the worked pack (`07:1737`), and adds no name form and no flag.
  Its cost is the one stated above: two packs for one system never share a profile, and a
  release that takes a group's id leaves that artifact's rows out until the operator
  acts. (b) removes both costs and edits `00:657`. Needed before `install` merges.
- **Answered 2026-11-23: (a)**, decision 17.

**Q3. Does boot check what install kept against the locked digest?** Install verifies
every blob it pulls against its descriptor, and the signature over the image manifest. The
kept files then sit in the home until boot, and nothing in the documents reads them
against a digest again, while a generation "also pins plugin and pack versions" (`08:184`)
and the content digest "is part of the generation digest" (`08:1288`).
- (a) At every composition, boot hashes `bundles/<plugin id>/artifact.json` and compares
  it with the digest in `plugins.lock`, then hashes `plugin.yaml`, `bundle.yaml` and the
  content tree in the form of decision 3 and compares each with its descriptor in that
  manifest. A mismatch detaches every row of the artifact as disabled and names check 5,
  since the files are not those whose signer install verified; the clause enters check 5
  of the one gate text (ADR-060 decision 16). For in-process code, which has no lock
  entry, the same check starts from the digest that install recorded (ADR-020). ADR-020
  then has only `plugins.lock` and the records of install to protect until boot.
- (b) Install alone verifies. The read-only mount and the ownership of decisions 13 and 14
  keep the files; a change made to them in place runs, undetected, under the generation
  digest of the lock it no longer matches.
- Recommended: (a). With it, no tree that differs from the lock runs under that lock's
  generation digest, so `08:184` holds for what runs and not only for what was installed.
  The cost is hashing a few small files per artifact at each composition. Needed before
  the boot reader of `plugins.lock` merges.
- **Answered 2026-11-23: (a)**, decision 18.

**Q4. Which fields may a row of an installed artifact's bundle set?** Check 8 restricts
`enabled`, `plugin` and references (decision 11). A bundle layer may also raise
`required`, which no layer can lower (`08:146`), and a required row that is disabled stops
boot (`08:459`); it may set `inject`, `isolate` and `group` (`08:147`), and `intercept` on
a provider-bound key (`08:148`).
- (a) Only `id`, `plugin`, `roles`, `enabled: false` and `config`. Check 8 denies
  `required`, `inject`, `intercept`, `isolate` and `group` on such a row; an operator who
  wants one sets it in the profile or site layer, which the operator writes, as ADR-060
  decision 57 leaves credential references to the operator.
- (b) As written: those fields follow the bundle layer's column of `08:143-148`.
- Recommended: (a). An artifact a third party wrote then cannot stop a site's boot or
  change what another row's needs resolve to, and the clause sits in the check that holds
  the insert-only rule. The rows of a data pack set none of these fields (`07:1690-1708`).
  Needed before the installed-artifact clause of check 8 merges.
- **Answered 2026-11-23: (a)**, decision 19.

**Q5. Which prefix do the media types and the annotation key take?** They are written into
every artifact, and question Q7 asks whether they then stay frozen. The image
specification says that annotation keys "SHOULD be named using a reverse domain notation"
and reserves the prefix `org.opencontainers` (`github.com/opencontainers/image-spec@v1.1.1`,
`annotations.md`).
- (a) `application/vnd.aiops.plugin.*` and `aiops.plugin.content.paths`: the id of the
  system and of its binaries (`00:198`), the first-party owner (`00:657`), and the prefix
  of the digest encoding in the code (`aiops/composition/v1`, `boot/digest.go`). The key
  departs from that SHOULD: the documents name no domain of the project, and only
  `aiopsctl` reads the key, which a SHOULD leaves room for with a stated reason.
- (b) `application/vnd.mutex-solutions.aiops.plugin.*`, and the key in reverse-domain form
  of the module path that the owner chose (ADR-057),
  `com.github.mutex-solutions.aiops.plugin.content.paths`. It follows the SHOULD and no
  other producer uses it, and it writes the host of the repository into every artifact.
- Recommended: (a). It matches every other id of the platform. Neither prefix is
  registered, and nothing is published before L14 (`08:1343`), so the answer can change at
  no cost until then. Needed before `plugin pack` merges.
- **Answered 2026-11-23: (a)**, decision 20.

**Q6. How does the licence scan treat `LICENSE.docs` of
`github.com/opencontainers/go-digest@v1.0.0`?** The directory of the package `digest`,
which `oras-go` links, holds `LICENSE` (Apache-2.0) and `LICENSE.docs`, a
Creative Commons Attribution-ShareAlike 4.0 text for two documentation files (decision 4).
No file under that text is compiled into a binary. L7 denies CC-BY-SA "until reviewed and
recorded by name" and runs per directory (`08:1336`; licence:203, :204); check 6 and L16
deny on the licence the scan detects, and the release distributions `aiops` and
`aiops-contrib` take no acceptance (`08:502`, `:1345`). ADR-044 picks the scanner
(`08:1381`), so what it reports for that directory is not read yet; if it reports
CC-BY-SA-4.0, both release binaries fail their build, and no register entry can pass them.
- (a) Record it by name in L7 among the licences allowed with a recorded condition:
  CC-BY-SA-4.0 in `LICENSE.docs` of `github.com/opencontainers/go-digest`, for
  documentation that enters no artifact. The record is an entry of the allow-list, as the
  MCP composite is, and not an acceptance of a distribution; the scanner honours it, and
  check 6 and L16 cite it. A case of the scanner's tests under ADR-044 scans that module.
  Edits `08:1336` and licence:202.
- (b) A general rule: per directory, the scan reads the licence files that cover the files
  compiled into the binary, and records without scanning a licence file that the module's
  own `LICENSE` or `README.md` limits to documentation. Edits `08:1336`, `:1345` and
  licence:204. It covers the next module laid out the same way, and it narrows the
  per-directory scan that exists to catch a second licence beside code.
- Recommended: (a). The per-directory scan stays whole and admits one named file, so any
  other CC-BY-SA file still fails the build. Needed before the first commit that links
  `oras-go` merges (ADR-060 decision 34).
- **Answered 2026-11-23: (a)**, decision 21.

**Q7. Is the artifact layout a frozen-additive contract?** Decision 1 has a reader ignore
a layer type it does not know and `plugin check` refuse one, and changes the `v1` of a
type only with a break of its container format. `00:266` (ADR-040) names the
frozen-additive contracts, the manifest schema, the index format and the handshake
message, and the versioned things of `08:912-920` do not list the layout, while `08:935`
publishes it for third parties at S2a.
- (a) Frozen-additive from its first publication, after L14 (`08:1343`): a later release
  may add a layer type, a media type or an annotation, and changes the layout otherwise
  only under a new `artifactType`, which a reader of `v1` refuses. Edits `00:266` and
  adds a row "Artifact layout" to the table of `08:912-920`.
- (b) No promise before platform 1.0: the layout may change at a minor release with a
  migration note, as the author API may (`08:918`), and `artifactType` names its version.
- Recommended: (a). A third party that publishes packs, or runs an index, needs the
  layout as fixed as the manifest it carries; the readers of decision 1 already behave so,
  and the edit is one clause of `00` and one row of `08`. Needed before `plugin pack`
  merges.
- **Answered 2026-11-23: (a)**, decision 22.

## Owner answers of 2026-11-23

The project owner accepted this ADR, the S2a part of ADR-047, on 2026-11-23 and answered
every question of the section "Questions for the owner" on the same date, each with its
recommended option. Each decision below names the question it answers. Where a decision
above leaves a point to a question, the decision here settles it.

16. **`plugins.lock` is one file per profile** (Q1 (b)):
    `$AIOPS_HOME/profiles/<p>/plugins.lock`, beside the profile definition and the profile
    patch, the two files it is restored with, so the snapshot of `08:374` is one
    profile's three files. In the table of decision 13 its path is
    `profiles/<p>/plugins.lock`. A profile's generation digest takes its own file whole.
    Install reads the other profiles' locks for the rule of decision 7. `07:1841` reads
    "Profile file".

17. **Two artifacts of one name never compose together** (Q2 (a)). Install composes the
    target profile with the artifact's bundle appended, as boot would, and refuses when
    the group id equals the id of any row of that composition, the group of the other
    artifact included. It names both, writes nothing and exits 1 with the reason (ADR-060
    decision 23). Two publishers' packs for one system never share a profile; the
    operator removes one or installs the other into another profile. A first-party row
    that a later release adds under a group's id is caught at boot by decision 6, which
    leaves the artifact's rows out and names the clash, and the operator then removes the
    artifact. "Two packs cannot collide" reads "two artifacts of one name never compose
    together: the second install is refused" in `08:391`, `07:1817` and community:298.
    Note of 2026-11-27 (review round over the whole step, round 2): "as boot would"
    includes the server rule of `08:156`. Install, enable, disable, remove and profile
    sanitize render a profile other than `cli` in server mode, and the gate composes it
    so at install; at `plugin check` and offline it composes a pack's bundle so, since a
    pack installs into server profiles only (ADR-061 decision 40). A pack row that
    states no roles is then denied by check 8 where the author and the installer see it.

18. **Boot checks what install kept against the locked digest** (Q3 (a)). At every
    composition, boot hashes `bundles/<plugin id>/artifact.json` and compares it with the
    digest in `plugins.lock`, then hashes `plugin.yaml`, `bundle.yaml` and the content
    tree in the form of decision 3 and compares each with its descriptor in that manifest.
    A mismatch detaches every row of the artifact as disabled and names check 5, since the
    files are not those whose signer install verified; the clause enters check 5 of the
    one gate text (ADR-060 decision 16). For in-process code, which has no lock entry, the
    same check starts from the digest that install recorded (ADR-020). ADR-020 then has
    only `plugins.lock` and the records of install to protect until boot.

19. **A row of an installed artifact's bundle sets only `id`, `plugin`, `roles`,
    `enabled: false` and `config`** (Q4 (a)). Check 8 denies `required`, `inject`,
    `intercept`, `isolate` and `group` on such a row, in the clause of decision 11; an
    operator who wants one sets it in the profile or site layer, which the operator
    writes.

20. **The media types and the annotation key take the prefix `aiops`** (Q5 (a)): the
    `artifactType` `application/vnd.aiops.plugin.v1` and the layer types
    `application/vnd.aiops.plugin.*` of decision 1, and the annotation key
    `aiops.plugin.content.paths` of decision 2. The key departs from the reverse domain
    notation that the image specification says annotation keys SHOULD use, since the
    documents name no domain of the project and only `aiopsctl` reads the key.

21. **`LICENSE.docs` of `go-digest` is recorded by name in L7** (Q6 (a)). CC-BY-SA-4.0 in
    `LICENSE.docs` of `github.com/opencontainers/go-digest`, for documentation that enters
    no artifact, is among the licences allowed with a recorded condition. The record is
    an entry of the allow-list, as the MCP composite is, and not an acceptance of a
    distribution; the scanner honours it, and check 6 and L16 cite it. A case of the
    scanner's tests under ADR-044 scans that module. `08:1336` and licence:202 hold the
    record.

22. **The artifact layout is frozen-additive from its first publication** (Q7 (a)), after
    L14 (`08:1343`). A later release may add a layer type, a media type or an annotation,
    and changes the layout otherwise only under a new `artifactType`, which a reader of
    `v1` refuses. `00:266` names it among the frozen-additive contracts, and the
    table of `08:912-920` gains the row "Artifact layout".

**Edits made with this record.** `00` is edited in the commit that records the answers
(`08:996`), and that commit makes the edits that the chosen options and the section
"Edits on acceptance" name: `00:266`; `02:313`, and `02:483` (item 26), settled by
decisions 13 to 15; `07:72` (R14), `:1650-1660` (the layout of decisions 1 and 3),
`:1690-1708` (a bundle with no `${env:}` reference, whose endpoint the operator sets in
the profile layer), `:1817` and `:1841`; `08:121`, `:391`, `:430`, `:1336` and the table
of `:912-920`; community:298; and licence:202. Two texts restate an edited one and are
edited with it: `07:546`, which restates `00:266`, and the table of community:146-154,
which restates that of `08:912-920`. Left to the commit that builds the gate and writes
the one gate text of ADR-060 decision 16: the clause of decision 11 with the fields of
decision 19, the boot rule of decision 6 and the check 5 clause of decision 18 in that
text, and the copies of checks 5 and 8 that the commit checks against it (ADR-060
decision 16 names those of check 8): `00:478`; `07:1318`, `:1386`, `:1816`, `:1866`,
`:1888` and `:1891`; and `08:143`, `:501` and `:504`. Left to the commit that marks the
ADRs accepted on 2026-11-23 in the ADR table of `08` §3: the row of ADR-047. An option
the owner did not choose edits nothing.

**In-process code has no entry in `plugins.lock`** (owner, 2026-11-23). Decision 8 gives
in-process code no entry in `plugins.lock`, and decision 18 starts its check of that code
from the digest that install recorded, since the code has no lock entry. As accepted,
ADR-020 decision 10 gave in-process code an entry that pins nothing, through which boot
found the record of a row with no origin artifact (ADR-020 decision 12). The owner was
asked which holds and answered on 2026-11-23: in-process code gets no entry, as
decisions 8 and 18, `07:1841` and `00:478` state, so decisions 8 and 18 stand as written.
ADR-020 decisions 10 and 12 change: boot finds the record of an in-process row by its
plugin id in the records install wrote under `$AIOPS_HOME/verified/`, whose
`record.yaml` carries the plugin id, and not through the lock. `07:1841` and `:1855`, the
row `Lock` and the relationship from `Install` to `Lock` in `07` §9, say that in-process
code has no entry; `00:478` locks only a remote plugin or a pack with no code and is not
edited for this point.

## S2b part: the artifact of remote code, its rows of the home and its network

- Status: **accepted 2026-11-30 by the project owner. Answers recorded 2026-11-27,
  twice on 2026-11-28, on 2026-11-29 and on 2026-11-30, the runs of decision 39
  recorded 2026-11-27, all ten rows holding, the runs after the answers recorded
  2026-11-28, the run of decision 59 on Podman recorded 2026-11-28, and the runs on
  Podman after the answers recorded 2026-11-29; questions Q8 to Q34 of the part and of
  its addition on the definition `sidecars` are answered, and the section "Acceptance
  of the S2b part, 2026-11-30" marks the part accepted.** This part is
  an addition to ADR-047, written as ADR-063 decision 2 has the S2b parts of accepted
  ADRs written, and it is accepted before the code it governs merges into `main`. The
  owner answered the seven questions, Q8 to Q14, on 2026-11-27, each with its
  recommended option, Q11 on its condition; the section "Owner answers of 2026-11-27"
  records the answers as decisions 42 to 48. By decision 48 the part stayed proposed
  until each row of decision 39 had a recorded result. The section "Runs of decision 39,
  recorded 2026-11-27" holds the results: every row holds, and the condition of decision
  45 is met. After the runs the part stayed proposed for two points. Decision 43 and the
  answer recorded on ADR-041 gave the directory of an instance different modes (Q15),
  and row 7 showed that the order of decision 33 lets an instance start on a network
  that is not the network of decision 32 (Q16). The owner answered both on 2026-11-28,
  with the two smaller points of the runs, Q17 and Q18, each with its recommended
  option; the section "Owner answers of 2026-11-28" records the four answers as
  decisions 49 to 52. Its decision 53 adds to the endpoint table of decision 29 what the
  owner's answer of the same date to question Q18 of the S2b part of ADR-061 puts there.
  That record does not mark the part accepted, and it puts one question to the owner,
  Q19, which is needed before `sidecars-static` merges. The section "Runs after the
  answers of 2026-11-28" at the end of this part records the runs that those answers
  left. The systemd unit's check of an existing network (decision 50) holds in a service
  manager, and the bound of decision 51 is read: 5 s. The modes of decision 43 hold
  under rootless Podman and under SELinux enforcing once the bind carries a label. Four
  results come back to the owner as questions Q20 to Q23: the bind forms of decision
  39 cannot carry that label on Docker and Compose (Q20), the `z` option of decision
  14 relabels the credential directories with the home (Q21), under rootless Podman
  with the user kept the instance holds the site user's group (Q22), and on Podman
  the internal network gave the host an address in it, in one reading (Q23). The
  owner answered Q19 to Q23 in a second set of answers on 2026-11-28, with the form of
  the attempt value that decision 53 proposed; the section "Owner answers of
  2026-11-28, the second set" records the answers as decisions 54 to 59. Q19 to Q22
  and the attempt value have their option (a). Q23 has (b), which the record did not
  recommend: units on Podman stay in S2b, decision 14 is not narrowed, and the part is
  marked accepted after a rendering of decision 32 for Podman has been found and run,
  with the unit of the system's service manager over Podman (decision 59). If no
  rendering holds, the point comes back to the owner. Decision 60 of that section
  writes into the table of decision 28 the writers that the owner's answers on ADR-041
  and ADR-061 name. The section also proposes an addition, decisions 61 and 62 on the
  definition `sidecars` and its static provider, with questions Q24 to Q28; it is due
  before `sidecars-static` and the proxy merge. The section "Run of decision 59 on
  Podman, recorded 2026-11-28" holds that run. On rootful Podman no setting gives the
  network of decision 32. On the rootless Podman of the site user the plain internal
  network gives the instance no route out and no listener of the host, and it holds
  under one reading: the gateway address of the network lies in the network namespace
  of the runtime and not in that of the host. On Podman a kernel container that started
  with no network cannot be attached, and the systemd unit runs only in a shape that
  names the site user. The run leaves three questions to the owner, Q29 to Q31, and
  decisions 31 to 33 and 36 stand as written until they are answered. The owner
  answered Q24 to Q31 on 2026-11-29, each with the recommended option, (a) for Q24 to
  Q30 and (b) for Q31; the section "Owner answers of 2026-11-29" records the answers as
  decisions 63 to 70. Decisions 61 and 62 are accepted with them. The owner accepts the
  rootless reading for a unit on Podman, and with it a limit of decision 14: remote
  code is refused by name on rootful Podman. On Podman the kernel container starts on
  an internal network of its own, and install renders a second systemd unit for the
  rootless Podman of the site user. That record does not mark the part accepted: the
  commit that marks it accepted follows it (decision 59). The section "Runs on Podman
  after the answers of 2026-11-29, recorded 2026-11-29" records the run of the Go probe
  that decision 69 asks for and Compose against the rootless Podman of the site user,
  and by the answer to Q30 that run decides that `plugin start` does not wait after the
  first connect on Podman (decision 51). The section raises question Q34, on what
  `plugin start` reads as the image of an instance on Podman, needed before `plugin
  start` merges, and it puts to the owner, as question Q32, the path of the unit for
  Podman that decision 70 proposes to be accepted with the part, which the owner has
  not accepted; the part is not marked accepted before that answer. The owner answered
  Q32 to Q34 on 2026-11-30, each with the recommended option, (a), Q33 though that
  section had withdrawn it; the section "Owner answers of 2026-11-30" records the
  answers as decisions 71 to 73. With them no question of the part and no value of it
  waits for the owner, and the commit that marks the part accepted follows that record.
  The section "Acceptance of the S2b part, 2026-11-30" at the end of this part marks
  the part accepted on that date and makes the edits of the section "Edits on
  acceptance of the S2b part". Decisions 1 to 22 stand as accepted; where a decision of
  this part adds to one of them, it names it.
  - No behaviour of a container runtime was run for the proposal of this part, and the
    project pins no container runtime yet. Decision 39 lists what was read, at which
    version, and what a run has to show; question Q14 asks whether the part is accepted
    before those runs, and decision 48 holds the answer: it is not. The runs were made
    on 2026-11-27, after the answers.
  - Values that no written line gives are proposed here, and the owner accepts them
    with the part: the depth of the SBOM of remote code (decision 26); the port 7443
    (decision 29); the path `/aiops/identity`, the numeric user 65532 and the absence
    of a restart policy in both templates (decisions 30 and 31); the options of the
    network of an instance (decision 32). Note of 2026-11-28: the record of that date
    proposes one more such value, the name and the form of the attempt value of a line
    of the endpoint table (decision 53). Note of 2026-11-28, the second set of the
    owner's answers of that date: the owner accepted that value as proposed (decision
    55). The values that the addition on the definition `sidecars` proposes are listed
    in its question Q28. Note of 2026-11-29, the owner answers of that date: the owner
    accepted those values as proposed (decision 67). The record of that date proposes
    one more value of this part, the path of the systemd unit for Podman under
    `remote/units/<plugin id>/` (decision 70). Note of 2026-11-29, after the runs of
    that date: the owner has not accepted that value, and it is question Q32. Note of
    2026-11-30, the owner answers of that date: the owner accepted that value as
    proposed (decision 71). Note of 2026-11-30, with the acceptance of the part on that
    date: the values of this list are accepted with the part.
- Scope: what ADR-063 decision 34 lists for this part, with what its decisions 25 and 27
  leave to it: the layer and media type of the image reference; the image and its digest
  (ADR-063 decision 61); the SBOM of remote code; the one row of a remote bundle (ADR-063
  decision 67); the unit files, the endpoint table and the credentials as rows of the
  home table of decision 13, with the one directory a unit binds; the network of an
  instance and of a kernel container, and how `aiopsctl` names the kernel container.
  - It blocks `plugin pack`, `push` and `install` of remote code, the rendered compose
    fragment and systemd unit, the endpoint table that `sidecars-static` reads, `plugin
    start`, and steps C2 and C3 of the S2b exit (ADR-063 decision 27).
  - ADR-063 decision 25 renders a unit from a fixed template and names no part for the
    constants of that template. This part fixes those that bear on the home and on the
    network: the paths, the one bind, the image reference, the user, the capabilities
    and the network (decisions 30 to 32). The variables of the environment that tell an
    entrypoint its listener and its credential directory are ADR-041's.
  - Settled by the other S2b parts and by ADR-041 (ADR-063 decision 34), and only named
    here: the form of each identity, the names of the files of a credential directory,
    their lifetime and rotation, the mechanism of the revocation and the command that
    makes a new key pair after one (ADR-041); whether `plugin.yaml` carries
    `entrypoint`, the grammar of that field and of the id, and what a manifest that
    lists both `inproc` and `remote` packs and installs (ADR-048); the record of a
    remote artifact, how `plugin verify` obtains and runs a pulled image and
    `allowUnsigned` for the runtime `remote` (ADR-020); `plugin start`, `plugin verify`
    and `plugin smoke` as commands, and the text of each refusal (ADR-061). Decision 40
    lists what this part asks of each.
  - This part changes no decision of `00-decisions.md`. Where an answer would edit a
    written line, the question names the line, and the section "Edits on acceptance of
    the S2b part" names the rest.
- Citations: in this part `00`, `02`, `03`, `07` and `08` are the files of
  `docs/architecture/` with those numbers, and `08:393` is line 393 of `08` at commit
  `bbfd839`, which holds the acceptance of ADR-063. The part above cites those files at
  `8e1f7b9`, so its line numbers differ. A path with a line, as
  `boot/manifest.go:582`, is a file of the repository at `bbfd839`. "Decision n" alone
  is a decision of this ADR, of the part above or of this one; a decision of another
  ADR carries its number. The plugin record is cited by section, and an outside module
  as `module@version`, read in that module at that version. A program that is run and
  not linked is cited by its repository and release tag, as `moby/moby` at
  `docker-v29.10.0`, read in the source tree of that tag. The S2b parts of ADR-020,
  ADR-048 and ADR-061 and ADR-041 are proposed beside this one and are cited by ADR
  number, as proposed on 2026-11-27; none is accepted, so each such citation holds
  only until that text changes.

### Context of the S2b part

ADR-063 fixes what S2b builds and leaves to this part the points that touch the artifact
and the home (ADR-063 decisions 25, 27 and 34). Reading its decisions against decisions 1
to 22 and the code at `bbfd839` leaves ten gaps:

- **No image layer.** The layer table of decision 1 has none: decision 1 says only that
  the image reference arrives at S2b "as one more layer type under the same
  `artifactType`". `plugin check`, `pack` and `install` refuse the runtime `remote`
  (`plugins/operations/internal/operations/author.go:248`, `artifact.go:90`,
  `install.go:122`).
- **An image that no line describes.** `plugin pack` builds the plugin image, "writes
  the image beside the artifact as an OCI layout and records the digest of that image",
  and `plugin push` "pushes the image and then the artifact" (ADR-063 decision 61). No
  line says which file is built, from which inputs, over which bytes the digest is
  taken, where the layout puts the image, or in which repository a unit finds it. An
  artifact is fixed at `pack` and signed before `push` names a registry, and a local
  path is a spec too (`07:1864`; decision 1).
- **`inspect` prints what it may not fetch.** Step C1 has `plugin inspect` print the
  image reference and fetch no image (ADR-063 decision 27), and decision 2 lets it fetch
  the artifact's manifest, `plugin.yaml` and the bundle only (`07:1865`).
- **An SBOM for two kinds only.** Every artifact carries an SBOM (`08:393`), and decision
  1 says what it lists for a pack and for in-process code.
- **One row, of which plugin.** The bundle of a remote artifact holds exactly one row
  (ADR-063 decision 67; `08:506`), and the row of an installed remote artifact names the
  artifact's own id (ADR-063 decision 41), while check 8 also admits a row of an
  instantiable first-party plugin (decision 11).
- **No row of the home for a remote plugin.** Install renders a unit, writes "a line in
  the `sidecars-static` table" (`08:1293`; `02:313`) and makes key pairs (ADR-063
  decision 55; `00:412-413`). The table of decision 13 has a path for none of them, and
  the endpoint table has no file, no format and no name. Its reader in the kernel is a
  row that injects nothing (`03:113`).
- **One owner, two users.** Decision 14 gives the home one owner and every file the mode
  0600. A unit names "a user that is neither the site user nor root" and binds one
  directory of the home, the one that holds its instance's credential (ADR-063 decision
  25). No line says how that user is chosen, and the code holds an existing home to its
  owner only: it creates a missing home with mode 0700 and never reads the mode of one
  that exists (`plugins/operations/internal/operations/home.go:167-195`;
  `internal/serve/serve.go:216-231`).
- **No network in the container form.** Decision 15 names no network, and the S2a exit
  starts the kernel with `--network none` (`test/authoring/exit_test.go:1063`). At S2b
  `plugin start` creates the network of an instance and attaches the instance and the
  kernel container to it; how `aiopsctl` names that container, and what the same step
  does for a kernel that runs as a binary on the host, are left to this part (ADR-063
  decision 27). The runtime of an S2a environment runs with no bridge and no packet
  filter (`test/internal/exitenv/machine.go:216-222`).
- **No stop.** `plugin disable` stops a shared unit when no enabled row of the site
  names its plugin, and `remove` deletes what install rendered (ADR-063 decision 68;
  `07:1195`; `03:495`). No line says what becomes of the container, of the network and
  of the kernel's attachment.
- **No way to the container runtime.** The operations library runs no program: every
  outside tool is a part of `Tools`, which answers `ErrNotCarried` in `aiops`
  (`sdk/def/launch/v0/toolbox.go:18-20`, `:44-64`). The one part that runs a container
  runtime is the builder (`internal/builder/image.go:417`).

### Decision of the S2b part

#### The artifact of remote code

23. **The image reference is one more layer.** An artifact of remote code, one whose
    `plugin.yaml` lists the runtime `remote` (`07:134`), carries the layer below under
    the same `artifactType`, after the module layer in the order of decision 1 (ADR-063
    decision 17):

    | Layer | Title annotation | Media type | Present in |
    |---|---|---|---|
    | The image reference | `image.json` | `application/vnd.aiops.plugin.image.v1+json` | Remote code |

    - The prefix is that of decision 20. The layer is one JSON object with exactly three
      members, named as the three required properties of an OCI content descriptor
      (`github.com/opencontainers/image-spec@v1.1.1`, `descriptor.md`): `mediaType`,
      always `application/vnd.oci.image.manifest.v1+json`; `digest`, `sha256:` and 64
      lower-case hexadecimal digits, the digest of the plugin image's manifest (decision
      24); and `size`, the length of that manifest in bytes. `aiopsctl` writes it with
      the standard library's `encoding/json`.
    - It names no registry, no repository, no tag and no URL. An artifact is fixed by
      `plugin pack` and signed before `plugin push` names a registry (`07:1864`), so it
      cannot hold one, and no host name from a third party's artifact reaches a unit
      (ADR-063 decision 25). Decision 31 says which repository a unit names.
    - The layer's descriptor in the artifact's manifest carries the annotation
      `aiops.plugin.image.digest`, set to the same digest, as the content layer's
      descriptor carries its paths (decision 2). The manifest that `plugin sign` signs
      then holds the image digest itself, `plugin inspect` prints it with no other
      fetch (decision 25), and the kept `artifact.json` of decision 5 holds it for
      `plugin start` (decision 36).
    - `plugin pack` writes the layer exactly when `runtimes` holds `remote`. Install
      refuses, before it writes anything: an artifact whose manifest lists `remote` and
      that has no such layer; one that has the layer and does not list `remote`; a layer
      that is not the closed form above, read under the bound that the library sets on
      `plugin.yaml` (`plugins/operations/internal/operations/oci.go:146-153`); and an
      annotation that differs from the layer. What an artifact carries whose manifest
      lists both `inproc` and `remote` is the S2b part of ADR-048 (ADR-063 decision 34).
    - A reader that does not know the type ignores it and fetches no blob of it
      (decision 1), so an `aiopsctl` of S2a reads such an artifact as far as its own
      refusal of the runtime `remote`. Boot does not read the layer: it reads the kept
      files of decision 5 and ignores a layer of a type it does not read
      (`boot/install.go:79-80`). A layer type and an annotation are what decision 22
      lets a release add, and nothing is published before L14 (`08:1349`).

24. **The plugin image and its digest** (ADR-063 decision 61).
    - **The build file** is `Containerfile` at the root of the plugin directory, a name
      that names no runtime. Each remote template writes it (ADR-063 decision 19), and
      `plugin pack` refuses remote code that has none.
    - **The container runtime at hand** is the program `docker` of the caller's `PATH`,
      the one that the image path of the builder already runs
      (`internal/builder/image.go:417`), reached through the part `Image` of decision
      38. Another runtime qualifies when it takes the same commands and gives what
      decision 39 lists. Without one, `plugin pack` of remote code refuses and names
      what it lacks, and step 7 of `plugin check` is reported as not run (`07:1570`;
      ADR-063 decision 17).
    - **The inputs of the build** are the build file and the build context, and nothing
      else. `plugin pack` passes no build argument, no secret, no key of the caller and
      no second context. The context is the plugin directory without the directory that
      this pack writes and without any directory that holds an `oci-layout` file, so
      the default output `artifact/` (decision 1) never enters an image and a second
      pack builds from the same bytes as the first.
    - **What the build file names is the author's.** The build has the network that the
      runtime gives a build, and `plugin pack` adds no option to it. A base image and a
      package source are resolved as the `Containerfile` names them: the Python
      template names its base image by digest (ADR-063 decision 19), and an author
      whose machine reaches a registry and a package directory of its own, as in steps
      G2 and P2 of the exit (ADR-063 decision 27), writes those into the file. `plugin
      pack` rewrites no line of it.
    - **The Go template compiles nothing in the build.** Its `Containerfile` copies one
      static binary onto no base layer (ADR-063 decision 19), so the binary exists
      before the build. Which command compiles it is the S2b part of ADR-061, with the
      form of a remote Go plugin and step 4 of `plugin check` (ADR-063 decisions 34 and
      60); this part fixes that it is compiled for the platform of the build.
    - **One image manifest, one platform.** The platform is that of the runtime that
      builds: `plugin pack` reads it from the runtime and names it to the build, and it
      asks for no attestation of the build, since a build that attaches one exports an
      index and not one manifest (decision 39, row 1). It refuses an export that is not
      exactly one `application/vnd.oci.image.manifest.v1+json`: an image index, or a
      manifest of another type. The S2b exit runs linux/amd64 alone (ADR-063 decision
      27). An image for several platforms arrives with its first consumer (`08:680`),
      in a form that decision 22 lets a release add.
    - **What pack does.** It runs the runtime's build on that file and that context,
      takes the result out of the runtime as an OCI image layout
      (`github.com/opencontainers/image-spec@v1.1.1`, `image-layout.md`) and copies the
      image manifest, its config and its layers into `blobs/sha256/` of the layout of
      decision 1. That is "the image beside the artifact as an OCI layout": one
      directory holds the artifact and its image, so `--out`, `plugin sign`, `plugin
      push` and a local-path spec name one directory, as at S2a. Whether `index.json`
      also names the image manifest is question Q13. `plugin pack` creates no tag in
      the store of the runtime, and no command reads the image from that store: what a
      build leaves there is the runtime's own cache.
    - **The digest** is the SHA-256 of the bytes of that image manifest as the layout
      holds them. It is never an identifier that the runtime's own store gives an
      image. `plugin push` copies those bytes unchanged (decision 25), so the digest in
      the artifact is the digest under which the registry serves the image (ADR-063
      decision 27, step G2) and by which the runtime of the clean machine pulls and runs
      it (step C3).
    - **What does not change.** `plugin sign` signs the artifact's manifest and nothing
      else: the image has no signature of its own, because the artifact's own field pins
      it (ADR-020 decision 9). `plugins.lock` keeps the form of decision 8: the lock
      names the artifact's digest, which fixes `image.json`, so a generation digest pins
      the image through it (`08:185`). The blobs of the image are copied as streams by
      `pack` and `push` and by no other command, so the bounds that the library sets on
      a blob it reads into memory do not bind them
      (`plugins/operations/internal/operations/oci.go:46-47`).
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D16 and
      G3-D40 of the plan of group 3 of ADR-063 decision 30).
      - **The build context.** `Image` copies the plugin directory, without `artifact/`
        and without any directory that holds an `oci-layout` file, into a temporary
        directory, writes the static binary of `./cmd/<name>` there at the path of the
        first word of `entrypoint`, and builds from that directory as the one context.
        It compiles `./cmd/<name>` from the plugin directory, inside whatever Go module
        holds it (ADR-061 decision 51, its note of this date), with `CGO_ENABLED=0`,
        `GOOS=linux`, the architecture of the runtime, `-trimpath` and
        `-tags=grpcnotrace`. "The build writes the binary at that path" of ADR-048
        decision 28 is read as the path inside the context, and nothing is written into
        the author's directory. Not chosen: a second build context, which the bullet
        "The inputs of the build" refuses; and the binary compiled into the plugin
        directory, which `plugin check` without `--write` may not write (ADR-061
        decision 51).
      - **On Podman.** The build command is `docker buildx build` with
        `--provenance=false` and `--output type=oci`. Where `buildx` cannot build against
        the socket of the invocation, as against Podman's compatible API, `Image`
        returns `ErrNoRuntime` naming `docker buildx` and its error: that runtime does
        not take the same commands, in the words of the second bullet. Not chosen:
        `podman build` and `podman save` as a second build program; and a refusal of
        `plugin pack` and `plugin smoke` on Podman by name.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 7). The refusal of a plugin directory of
      remote code with no build file, `Containerfile`, at its root is made by one function
      that `plugin pack` and the image of step 7 of `plugin check` both call before
      `Image`, so step 7 fails such a directory with the words of `plugin pack` on every
      host, one with no container runtime among them, where `not run` would have passed it
      (ADR-061 decision 53). Not chosen: the check left to `plugin pack` alone, under
      which `plugin check` exits 0 for a directory that can never be packed, as one whose
      build file is named `Dockerfile`.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fifth
      review round of group 3, S2b report §4 (au) 1). On Docker with the classic image
      store the `docker` driver of `buildx` refuses an export of type `oci` before any
      step of the build file ("OCI exporter is not supported for the docker driver"):
      `buildx` cannot build against the socket of the invocation there, in the words of
      the note of 2026-12-07 and of G3-D40, so `Image` returns `ErrNoRuntime` naming
      `docker buildx` and that refusal, and step 7 of `plugin check` is `not run`. A
      failed build of the author's file on Docker stays an error. Not chosen: the classic
      store refused by name, which the note of 2026-12-10 at decision 73 does not take for
      `Unit` either; and a build through a builder of the `docker-container` driver,
      which changes the build command that the note of 2026-12-07 fixes.
    - Note of 2026-12-14, decided under the owner's delegation of 2026-12-05 (G5-D36
      of the plan of group 5 of ADR-063 decision 30). The exit's author runtime drops
      `--bridge none`, and only that flag: `--iptables=false`, `--ip6tables=false` and
      `--userland-proxy=false` stand. The exit must check that the build's bridge
      reaches nothing beyond the daemon's namespace and that the environment's own
      network reaches only the registry, the proxy and the package directory.
      The clean machine keeps S2a's flags. The run of this date is the evidence: with
      `--bridge none` a build stopped at its first `RUN` step with `network bridge not
      found`, and on a fresh daemon of the same image with only that option removed the
      step printed `python 3.12.16`. Not chosen: `--network=none` passed to every
      build, a production change against the bullet "What the build file names is the
      author's" that also breaks an author whose build fetches; `RUN --network=none` in
      the template's `Containerfile`, which changes the file an author owns; and keeping
      `--bridge none` and letting the Python build fail.

25. **What each command does with the image.** This adds to decision 2.
    - `plugin push` copies the image manifest and every blob it names to the repository
      that the command names, then the artifact, then what `sign` added (ADR-063
      decision 61). A registry therefore holds no artifact of remote code without its
      image, and holds both in one repository. Whether the image gets a tag there is
      question Q13.
    - `plugin inspect` fetches what decision 2 lists and prints the image reference from
      the annotation of decision 23: the repository of the spec with the digest, or the
      digest alone for a local path. It fetches neither `image.json` nor a blob of the
      image, so `07:1865` stands as written (ADR-063 decision 27, step C1).
    - `plugin gate --against` fetches what decision 2 lists.
    - `plugin install` fetches `image.json` beside what decision 2 lists and makes the
      checks of decision 23. It fetches no manifest, config or layer of the image, asks
      the registry nothing about them, pulls nothing and runs nothing (ADR-063 decision
      17; step C2). An image that the repository does not hold shows at `plugin start`,
      as the runtime's own error.
    - `plugin verify` fetches of the artifact what install fetches, with the fixtures
      of decision 2. The image is not a blob of the artifact: `plugin verify` has the
      container runtime pull it, by the reference that a unit names (decision 31), only
      after the signature and the attestation hold, and the runtime checks what it
      pulls against that digest. How the command runs that image, and what fences the
      container, are the S2b parts of ADR-020 and ADR-061 (ADR-063 decision 34).
    - Step 7 of `plugin check` packs into a directory of its own, which builds the
      image, verifies the signature and runs the gate on that layout, and removes the
      directory (decision 1; `07:1580`). It pulls no image and runs none.
    - `plugin smoke` starts from a plugin directory and packs it (`07:1583`; ADR-063
      decision 17). What it does with the result is the S2b part of ADR-061.
    - A local-path spec names no repository, so neither `plugin install` nor `plugin
      verify` nor `plugin smoke` finds there an image that a runtime can pull. What
      each does is question Q8.

26. **The SBOM of remote code** has the form of decision 1: an SPDX 2.3 document in JSON
    that `aiopsctl` writes itself with `encoding/json`, so it adds no linked module and
    ADR-060 decision 34 asks nothing more. ADR-063 decision 34 leaves its content to
    this part, and no written line defines it, so its depth is a choice that the owner
    accepts with the part.
    - It lists the plugin image as one package: the plugin id and version, and the
      digest of the image manifest as its checksum. Its declared licence is the
      manifest's `license`, with the comment that this is what the publisher declares
      for the plugin's own code; its concluded licence is `NOASSERTION`. Under it, it
      lists the image's config and each layer as files, each with the SHA-256 and the
      size that the image manifest gives it and with `NOASSERTION` as its licence.
    - It is not an inventory of what the image contains. It lists no package of an
      operating system or of an interpreter: `aiopsctl` unpacks no image layer and links
      no scanner of image contents, as the builder writes its own SBOM and holds no SBOM
      tool (ADR-044 decision 15).
    - That is enough for an image that a third party conveys: the licence scan of the
      gate is over code linked into a binary (check 6, `08:504`), and a remote plugin is
      a separate program whose own licence is unrestricted (L16, `08:1351`).
    - It is not enough for a plugin image that the project itself conveys. Such an
      image falls under L5 (`08:1340`: a published image needs an SBOM and the
      corresponding source, or a written offer, for every GPL, LGPL and AGPL package
      in its layers) and under L13 for its base layers (`08:1348`), and ADR-063
      decisions 35 and 52 hold what a shipped artifact links, and the dependency set
      of `aiops-sdk`, to L7 (`08:1342`); licence:68 lists the Python gRPC runtime as
      "ship in a plugin image". The SBOM of this decision meets none of them. S2b
      conveys no plugin image: the images of the exit and of the examples exist only
      inside the test (ADR-063 decision 32), and nothing is published before L14
      (`08:1349`). The inventory of a first-party plugin image is written before the
      first such image leaves the test, in the ADR of that step, with the register
      entries of its base image and of its packages in the forms that the S2b part of
      ADR-054 fixes (ADR-063 decision 34). The base image of the Python template is
      read under ADR-063 decision 35 before the template merges, whatever this SBOM
      lists.
    - The rule is by layer: the files of a content layer and of a fixtures layer, the
      build list of a module layer (decision 1), and the image of an image layer.

27. **The bundle of a remote artifact holds exactly one row, the proxy row** (ADR-063
    decisions 41 and 67). This narrows decision 11 for remote code.
    - Its `insert` items hold, together, exactly one row, and that row's `plugin` is the
      artifact's own id. The other plugin that decision 11 admits, a first-party plugin
      marked `instantiable`, is not open to it: a remote artifact with no row of its own
      plugin would start an instance that no row dials.
    - The row sets the fields of decision 19 and no other. It states its roles (`08:157`),
      and only replicas of those roles dial the instance (`03:571`). It mounts under the
      group of decision 5, so its id is `<name>:<row>`, the id that `plugin enable`
      takes.
    - `plugin check` refuses a remote bundle with no row, with a second row or with a
      row of another plugin, and names the rows. The gate denies each of the three
      under check 8 at every entry point that evaluates check 8 (ADR-060 decision 17).
      The clause of `08:506` says only "inserts another"; the commit that builds the
      clause writes all three into the one gate text (section "Edits on acceptance of
      the S2b part").
    - Several rows of one remote plugin are the work of S4b, where the question can be
      reopened with the replicas (ADR-063 decision 67).

#### The home

28. **The rows of the home that a remote plugin adds.** This adds to the table of
    decision 13.

    | Path under `$AIOPS_HOME` | Written by | The kernel mounts it | Source |
    |---|---|---|---|
    | `remote/sidecars.json`, the endpoint table (decision 29; `sidecars.json` before S6a) | `aiopsctl` `install`, `remove`; and `plugin start`, which writes a missing line (ADR-061 decisions 45 and 60, its question Q10 (a), answered 2026-11-27); and `plugin enable`, which replaces the attempt value of a line (decision 53, recorded 2026-11-28; ADR-041 decisions 18 and 42) | Read-only; the row `sidecars-static` reads it | `08:1293`; `02:215`; ADR-063 decisions 17 and 39 |
    | `remote/units/<plugin id>/`: `compose.yaml`, the compose fragment, and `<unit name>.service`, the systemd unit (decision 31); and a second systemd unit, for the rootless Podman of the site user, beside `<unit name>.service` for Docker, at the path that decision 70 proposes and that waits for the owner on question Q32 (decision 70, recorded 2026-11-29); note of 2026-11-30 (decision 71): that path is `remote/units/<plugin id>/podman/<unit name>.service`, and root copies the file into the service manager as `<unit name>.service`, the same unit name as on Docker | `aiopsctl` `install`, `remove` | Read-only, and the kernel does not read it: the host starts the instance from it | ADR-063 decisions 25 and 50 |
    | `remote/kernel/`: the key pair and the certificate of the kernel | `aiopsctl` `install`, on first need; what deletes it is ADR-041's; `plugin renew-kernel` replaces the pair, and the `remove` of the site's last remote plugin deletes the directory (decision 60, recorded 2026-11-28; ADR-041 decisions 25 and 43; ADR-061 decision 70) | Read-only; the proxy reads it | ADR-063 decisions 23 and 55; `00:413` |
    | `remote/pins/`: the pin of the certificate of each installed instance, one entry per plugin id | `aiopsctl`: `install` writes it, `disable` and `remove` delete it; the command that writes a pin again after a revocation is ADR-041's; it is `plugin start`, which writes the pin of a new pair for an id that has none (decision 60, recorded 2026-11-28; ADR-041 decisions 26 and 50) | Read-only; the proxy reads it at every dial | ADR-063 decision 55; `00:412` |
    | `remote/instances/<plugin id>/`: the key pair and the certificate of that instance, and the certificate of the kernel | `aiopsctl` `install`; `remove` deletes it; the command that replaces a revoked pair is ADR-041's; it is `plugin start`, which replaces the three files where it makes a new pair, and `plugin renew-kernel` writes the certificate of the kernel there again (decision 60, recorded 2026-11-28; ADR-041 decisions 26, 43 and 50; ADR-061 decision 70) | Read-only, and the kernel does not read it: it is the one directory that the unit of that instance binds (decision 30) | ADR-063 decisions 25 and 55 |

    - A plugin id holds one `/`, so `<plugin id>` is two path segments, as under
      `bundles/` and `content/` (decision 5).
    - Every row is of the site and not of a profile: a site holds one digest and one
      shared instance per plugin id (decision 7; `08:388`).
    - Whichever command writes one of them writes it through the operations library,
      under `write.lock` and with the snapshot of decision 13 (ADR-061 decisions 17 and
      19). The kernel writes none of them: it still writes nothing outside `run/`.
    - This part does not close the list of writers. ADR-041, as proposed, has `plugin
      start` make a new key pair and write the pin for a plugin that has none, and the
      S2b part of ADR-061, as proposed, has `plugin start` write a missing line of the
      endpoint table. The edits on acceptance write into this table what the owner
      accepts there. A revoked certificate is never pinned again: ADR-063 decision 23
      has the kernel refuse a stream that the old credential opens on every later dial,
      so whatever restores a pin after a revocation makes a new pair. Note of
      2026-11-28 (decision 60): the table names those writers, `plugin start` after a
      revocation and `plugin renew-kernel`, as the owner's answers on ADR-041 and on
      the S2b part of ADR-061 have them.
    - Note of 2026-11-28, the second set of answers of that date (ADR-041 decision 43;
      decisions 70, 72 and 73 of the S2b part of ADR-061, which the owner accepted with
      the answers (a) to questions Q20 and Q21 of that part). `aiopsctl plugin
      renew-kernel` is a writer of two rows of the table. It replaces the key pair and
      the certificate in `remote/kernel/`, and it writes the new certificate of the
      kernel as `kernel.pem` into `remote/instances/<plugin id>/` of every installed
      remote plugin. It writes them through the operations library, under `write.lock`
      and with the snapshot, as the third bullet has every writer do, and it writes
      no pin, no pair of an instance, no line of the endpoint table and no unit file.
    - The kernel's private key is in `remote/kernel/` and nowhere else, and
      `remote/instances/<plugin id>/` holds no private key but that instance's, so the
      kernel's key is in no file that a unit gives an instance (ADR-063 decision 23).
    - The names of the files in the three credential directories, their form, their
      lifetime and their rotation are ADR-041's (ADR-063 decisions 23 and 34). This
      part fixes the directories and who may read them.

29. **The endpoint table** is `$AIOPS_HOME/sidecars.json`: one JSON object with
    `tableVersion`, which is 1, and `endpoints`, a list sorted by `name` of objects with
    the two members `name` and `address`.
    - It is JSON and not YAML because its reader in the kernel is a row, a plugin under
      `plugins/` that injects nothing (`03:113`): it reads the file with the standard
      library and adds no importer to the register entry of the YAML library
      (`tools/upstream-components.yaml:124-132`).
    - A home with no such file has an empty table. `dev` lists `aiops-selfhost`, and
      with it the row `sidecars-static`, before any remote plugin is installed (ADR-063
      decisions 22 and 39), so the row reads an absent file as no endpoint and not as
      an error. The first install of remote code creates the file.
    - `aiopsctl` writes the file whole and replaces it by a rename (decision 14). The
      home is bound as a directory (decision 15), so a running kernel container sees
      the new file.
    - `name` is, for a remote plugin, its plugin id. A name that holds `/` is a plugin
      id and never the role name of an upstream process, such as `harness-sidecar`,
      which holds none (`00:664`; `02:310`). Those names enter the table with their
      plugins.
    - `address` is `<host>:<port>`. For an instance that a unit starts, the host is the
      unit name of decision 31 and the port is 7443, the one port on which every unit
      has its instance listen (decision 32).
    - Install writes the line with the unit (`08:1293`). Between install and `plugin
      start` the endpoint is therefore listed and does not answer, and `plugin enable`
      fails by the server's verdict; `aiopsctl` reads this file for its own refusal of
      an endpoint that is missing (ADR-063 decision 17; step C2). `remove` deletes the
      line (decision 35).
    - How the row learns the path of the file, when it reads it again and what it calls
      ready are the row's, with the `sidecars` definition (ADR-063 decision 39).
    - Note of 2026-11-28 (decision 53). An object of `endpoints` gains a third member,
      `attempt`, and `plugin enable` is a writer of the file. When the row reads the
      file again is no longer left to the row: by the owner's answer to question Q18 of
      the S2b part of ADR-061 this decision carries that rule, and decision 53 words it.
      How the row learns the path of the file and what it calls ready stay the row's.
    - Note of 2026-11-28 (the second set of the owner's answers of that date;
      decisions 54 and 55). The member `attempt` is accepted as decision 53 proposed
      it. `sidecars-static` keeps no copy of the table: it reads the file at each
      availability check and again at each `Endpoint(name)`. How the row learns the
      path and what it calls ready are proposed in decision 62, with questions Q26
      and Q27.
    - Note of 2026-11-29 (the owner answers of that date; decisions 65 to 67).
      Decision 62 is accepted. The row reads the home from the key `cmdline` of
      `launch` and joins the file name `sidecars.json`, a constant of the definition
      package. An instance is ready as decision 62 says, and none is ready at an answer
      whose read finds a file that the row cannot read or that is not the closed form.
      An absent file stays an empty table.

30. **The one directory a unit binds, and the user of a unit.** The unit of an instance
    binds `remote/instances/<plugin id>/` of the home, read-only, at `/aiops/identity`
    in the container: the same path in every unit, under no path of the home, so that
    no path inside an instance is a path of the home.
    - It binds nothing else: no other path of the home, not `run/`, no socket of the
      container runtime and no other path of the host (ADR-063 decision 25).
    - The directory is bound, never its files one by one, for the reason of decision 15.
      On a host with SELinux enforcing the bind needs the label of decision 14. Note of
      2026-11-28 (the owner's answer to question Q20, in the second set of that date;
      decision 56): the bind carries no label option. Where the host has SELinux,
      `aiopsctl` labels the directory itself, with the type `container_file_t`, at
      install of remote code and at every `plugin start`, and both templates keep the
      bind in the forms that the runs of decision 39 recorded.
    - **The user is a number of the template.** Both templates name the user as the
      numeric pair `65532:65532`, written by the template and never taken from the
      artifact or from a name of the image (ADR-063 decision 25). With question Q9 (b)
      the second number is the group of the site user.
    - **"Neither the site user nor root" is judged as the host sees it** (ADR-063
      decision 25). The reload socket admits a peer by the uid that the host sees
      (ADR-062 decision 5), and decision 14 makes the identity of a container a
      property of the runtime's user mapping. Install refuses to render a unit when the
      uid of the site user is 65532, and names both: under a mapping that changes no
      uid the instance would run as the site user. `plugin start` reads from the
      runtime the uid under which the host sees the first process of the instance, and
      where that is 0 or the uid of the site user it stops the instance, refuses and
      names the uid (decision 36).
    - **No capability and no privilege gain.** Both templates drop every capability and
      forbid a process of the instance to gain a privilege, so the user of the unit
      stays that user. The instance listens on a port above 1023, which needs no
      capability.
    - Decision 14 gives every file of the home the mode 0600 and the site user as its
      owner. How the user of a unit reads this one directory is question Q9. Whatever
      the answer, decision 14 holds for every other path, and the three directories
      above this one hold to the rule below.
    - **The directories above it are closed, and that is checked.** `aiopsctl` creates
      `remote/`, `remote/instances/` and `remote/instances/<owner>/` with mode 0700.
      Install of remote code and `plugin start` read the owner and the mode of the home
      and of these three: they refuse one that the site user does not own, and they set
      one of another mode to 0700 and say so, as decision 14 has `run/` set. A home
      made by hand or carried over from S1 with a wider mode is thereby closed before
      a key is written into it or read from it. The bind does not need those
      directories open: the container sees the bound directory at its own path.
    - Note of 2026-11-28, the second set of answers of that date (decisions 70 and 72
      of the S2b part of ADR-061): `aiopsctl plugin renew-kernel` makes the check of
      the bullet above as install of remote code and `plugin start` make it, before
      it writes a key under those directories.

31. **The unit files, and the image a unit names.**
    - **The unit name** is formed from the role name of the container, `remote-plugin`
      (`00:138`, `:664`), and the two segments of the plugin id. It names the container
      of the instance, its network and its host on that network (decision 32), and the
      systemd unit file, so it has to resolve as one DNS label of at most 63 bytes. The
      S2b part of ADR-048, as proposed, bounds a segment of an id at 128 bytes and
      leaves the naming of the unit to this part. How a name of 63 bytes is formed from
      an id that may be longer is question Q12.
    - **Both targets are rendered at install** (ADR-063 decision 50), into
      `remote/units/<plugin id>/`: `compose.yaml` and `<unit name>.service`. They name
      the same container and the same network, so one of them runs at a time, which is
      the one shared instance of `08:388`. Note of 2026-11-29 (the owner answers of that
      date, to question Q31; decision 70): install also renders a second systemd
      unit under the same directory, for the rootless Podman of the site user, at the
      path that decision 70 proposes and that waits for the owner on question Q32. It
      names the same container and the same network, and the operator copies the
      systemd unit for the runtime of the site. Note of 2026-11-30 (the owner answers
      of that date, to question Q32; decision 71): the path is `podman/<unit
      name>.service` under that directory, and root copies the file into the manager's
      own directory as `<unit name>.service`, the same unit name as on Docker.
    - **The compose fragment** is a Compose file of one service and one network.
      `plugin start` runs it with the Compose plugin of the program `docker` (`docker
      compose`), which is "what `plugin start` needs" on the clean machine (ADR-063
      decision 27): that machine holds `aiopsctl`, the program `docker` with its
      Compose plugin, and a daemon that creates the network of decision 32. Compose is
      read and pinned before its first use (ADR-063 decisions 35 and 50; decision 39).
    - **The systemd unit** is a unit of the system's service manager that root
      installs by copying the file out of the home into the manager's own directory
      and enabling the copy (`08:1293`: "a unit and `systemctl enable --now`"). It is
      never enabled by its path in the home and never linked from it: the home belongs
      to the unprivileged site user, and a file that root's service manager runs must
      not be one that this user can rewrite. `aiopsctl` runs no command of the service
      manager. The unit creates the network where it is absent and runs the same image
      by digest through the program `docker` (ADR-063 decision 25). After a new install
      the operator copies the new file again; `plugin start` refuses to attach an
      instance that differs from the rendered unit (decision 36). Note of 2026-11-28
      (the owner's answer to question Q16, decision 50): where a network of the unit
      name exists, the unit checks, before it runs the container, that the network is
      internal and that its gateway mode is `isolated`, and it fails to start on a
      network that is not. Note of 2026-11-28, after the run of decision 59: Podman's
      command line refuses the line that creates the network with the two gateway-mode
      options, and a unit that root's Podman runs is not the runtime that `plugin
      start` uses and leaves the host reachable (rows P2-GATEWAY-MODE-OPTIONS and
      P4-ROOTFUL). A unit over Podman runs in one shape, which names the site user
      (row P4-UNIT). This bullet stands as written until the owner answers question
      Q29 and question Q31. Note of 2026-11-29 (the owner answers of that date, to
      questions Q29 and Q31; decisions 68 and 70): this bullet holds for the unit for
      Docker, `<unit name>.service`. The unit for Podman is the second file, in the
      shape of row P4-UNIT: it runs the rootless Podman of the site user, names that
      user in `User=` and `Group=`, sets that user's runtime directory and depends on
      that user's manager. It creates the network with no gateway-mode option, and in
      the place of the gateway mode it checks the fields of decision 68. Root copies it
      into the manager's own directory under its own name, `<unit name>.service`, and on
      Podman turns lingering on for the site user, with `loginctl enable-linger <site
      user>`, beside `systemctl enable --now` of the copy: with lingering off the unit
      stops at the last logout of the site user (row P4-REBOOT).
    - **Neither template restarts a container by itself at S2b.** The fragment sets no
      restart policy and the unit file no restart directive, so a container that
      `aiopsctl` stops through the runtime stays stopped (decision 37). After a reboot
      of the host the operator starts the instance as the first time, or the service
      manager starts an enabled unit. A restart policy arrives with `deploy/compose` at
      S7, where the kernel is a compose service (ADR-063, Context).
    - **The image reference** of a unit is `<registry>/<repository>@sha256:<digest>`:
      the repository from which install read the artifact, and the digest of
      `image.json`. It holds no tag (ADR-063 decision 25). That repository is where
      `plugin push` put the image (decision 25). The runtime pulls it with the registry
      credentials of the site, which the orchestrator holds and the kernel never does
      (`00:416`). A site that copies artifacts into a registry of its own copies the
      artifact and its image into one repository and installs from there; question Q13
      says what such a copy needs. Of the three inputs that ADR-063 decision 25 lets an
      artifact give a unit, the image reference by digest is thus the digest that the
      signed artifact pins; the repository is the operator's, through the spec.
    - **A local-path spec** names no repository. What install of remote code does with
      one is question Q8.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D19 of
      the plan of group 3 of ADR-063 decision 30; ADR-048 decisions 30 and 41).
      - **The renderer and its encoders.** One pure renderer,
        `plugins/operations/internal/unit`, renders the three files from the three
        inputs of ADR-063 decision 25 and the uid and the gid of the site user, for
        install, for the byte comparison of `plugin start` and for the throwaway home of
        `plugin verify` (ADR-061 decision 65). It gives the unit name of decision 46 and
        refuses the uid 65532 (decision 30). `compose.yaml` is written by the encoder of
        `go.yaml.in/yaml/v3` from a fixed structure, and each systemd unit by an encoder
        of systemd's syntax written for it; no value is spliced into a text.
      - **The recorded forms.** The fragment is in the form of row 7 of decision 39: a
        top-level `name` equal to the unit name, so that the ids `a/x` and `b/x` never
        share a Compose project, which otherwise takes the base name of the directory;
        one service with `container_name` the unit name, the image by digest, `user:
        "65532:65532"`, `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`,
        the two variables of ADR-041 decision 23, one read-only bind in the long form
        with `create_host_path: false` and no label option, no port and no restart
        policy; and one network named by the unit name, with the driver `bridge`,
        `internal: true`, `enable_ipv6: false` and the two options of the gateway mode.
        `<unit name>.service` for Docker and `podman/<unit name>.service` for the
        rootless Podman of the site user are in the forms of rows N-UNIT and P4-UNIT,
        with the bind in the `--mount` form, no label option and never `Z`, and in the
        unit for Podman the check of decision 68 in the place of the gateway mode. The
        command lines name bare programs, which systemd resolves by its search path.
      - **The entrypoint** (ADR-048 decision 30). The first word is the value of the
        entrypoint of the container: `entrypoint: [<first>]` in the fragment and
        `--entrypoint <first>` on a command line. The later words are its command:
        `command: [...]` in the fragment, and after the image reference on a command
        line. No word of the `ENTRYPOINT` or the `CMD` of the image runs.
      - **What each target reads inside a value** (ADR-048 decision 41), read in the
        sources at the pins:
        - Compose v5.8.1, through `compose-go` v2.17.0 (`template/template.go`): every
          string of the file is interpolated, `$NAME` and `${NAME}` with the forms
          `:-`, `-`, `:?`, `?`, `:+` and `+`, and `$$` is a literal `$`; the reader of
          YAML removes the quoting of YAML.
        - systemd 262 (`man/systemd.syntax.xml`, "Quoting"; `man/systemd.service.xml`,
          "Command lines"; the specifiers of `systemd.unit(5)`): a line that ends in
          `\` is joined to the next, and a line that starts with `#` or `;` is a
          comment; in a command line `"` and `'` wrap a word and are removed, `\` starts
          a C-style escape, `%` starts a specifier and `%%` is a literal `%`, `$NAME`
          and `${NAME}` are substituted and `$$` is a literal `$`, a word that is `;`
          alone is written `\;`, and the first word may carry the prefixes `@`, `-`,
          `:`, `+`, `!` and `|`.
        - The command line of `docker` 29.10.0 (`opts/mount.go`;
          `cli/command/container/run.go` and `opts.go`): the value of `--mount` is read
          as one record of `encoding/csv`, in which `,` separates the fields, `"` quotes
          a field and `""` is a quote inside it, and each field is cut at its first `=`;
          the parse of flags stops at the image reference (`SetInterspersed(false)`), so
          each later word is an argument of the process, read as written; and
          `--entrypoint` takes one word as written.
        - The command line of `podman` 6.1.3 (`pkg/specgenutilexternal/mount.go`;
          `pkg/specgenutil/volumes.go` and `specgen.go`;
          `cmd/podman/containers/run.go`): the value of `--mount` is read as
          `encoding/csv` and each field is cut at `=`; the parse of flags stops at the
          image reference; and `--entrypoint` is read as a JSON array of strings where
          it parses as one, and as one word otherwise.

        The grammar of ADR-048 decision 28 holds none of `$`, `%`, `"`, `'`, `\`, `,`,
        `;`, `#`, `[` or white space inside a word, and its first word starts with a
        letter, a digit, `.` or `/`, so it carries no prefix of systemd and parses as no
        JSON array. `:` and `=` are read by none of the four where a word stands. The
        segments of the id hold none of them either. A value that is not of the
        grammar, as the path of the home, is written by the encoder of each target with
        each such character escaped in the target's own syntax.
      Not chosen: the renderer inside the operations library, which install, `plugin
      start` and `plugin verify` would then share untested alone; and `text/template`
      with spliced values, against ADR-063 decision 25.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the second
      review round of group 3, S2b report §4 (ar) 1). Compose ranks the variable
      `COMPOSE_PROJECT_NAME` of its environment above the top-level `name` of the
      fragment, and `COMPOSE_FILE` and `COMPOSE_PROFILES` above what the command line
      and the file give. No variable `COMPOSE_*` of the environment of `aiopsctl` reaches
      a program that the toolbox runs, so the project of a unit is its unit name
      whatever the shell of the operator sets. Not chosen: `-p <unit name>` on each
      command of Compose, which the reader of the fragment, `docker compose config`,
      would have to take from the file it reads, and which leaves the other variables.

#### The network

32. **The network of an instance** (ADR-063 decision 24).
    - Each instance has one network of the container runtime, named by the unit name
      and created by the unit: the compose fragment declares it, and the systemd unit
      creates it before it starts the container.
    - It is an internal network in which the host holds no address. On the engine read
      for this part (decision 39) those are two settings of a bridge network: the
      network is internal, and its gateway mode is `isolated` for IPv4 and for IPv6,
      with IPv6 off. The second matters: on an internal network in the default mode
      that engine gives the bridge of the host the gateway address of the network, an
      address of the host inside the network (decision 39, row 4). Note of 2026-11-28
      (the owner's answer to question Q23, in the second set of that date; decision
      59): these are the settings on Docker. In one reading they did not give this
      network on Podman (row N-PODMAN), and a rendering of this decision for Podman is
      found and run before this part is accepted. Note of 2026-11-28, after the run of
      decision 59: on Podman every network on which the runtime resolves the unit name
      has a gateway address. On rootful Podman the host holds it and every listener of
      the host answers there, whatever setting is given; on the rootless Podman of the
      site user it lies in the network namespace of the runtime, where only the
      resolver of the runtime listens, and points 1 to 3 hold from inside the instance
      (section "Run of decision 59 on Podman, recorded 2026-11-28"). Whether that
      reading is this decision on Podman is question Q29, and the decision stands as
      written until the answer. Note of 2026-11-29 (the owner answers of that date, to
      question Q29; decision 68): on Podman the network of an instance is the network
      that `podman network create --internal <unit name>` makes on the rootless Podman
      of the site user: the driver `bridge`, the resolver on, IPv6 off and no option.
      On the rootless Podman of the site user the gateway address of the network is
      held in the network namespace of the runtime, where only the resolver of the
      runtime listens, and not in that of the host; a process that the site user or
      root places in that namespace reaches the instance, as a process that root places
      anywhere does. On rootful Podman no setting gives this network, and remote code
      is refused there by name (decision 36).
    - Its members are the instance and the kernel container of decision 33, and nothing
      else. The instance joins no other network and publishes no port. Its name on the
      network is the unit name, and it listens on port 7443 of that network alone.
      Note of 2026-11-28, the second set of answers of that date (question Q24 (a) of
      the S2b part of ADR-061, its decision 76; ADR-041 decision 64): for `plugin
      verify` the network of the unit of the artifact has the settings above and
      points 1 to 4 below, with point 4 read of the runner container, and its members
      are the container under check and the runner container of ADR-061 decision 76,
      which listens on nothing and dials the unit name on port 7443 as the kernel
      container does. `plugin verify` attaches no kernel container. On a site the
      members stay as written.
    - What the network has to give, each point asserted on the runtime of the exit
      (ADR-063 decision 27, step C3; decision 28), from inside the instance:
      1. no connection reaches an address outside the network, the registry or another
         instance;
      2. no connection reaches a listener of the host, on the gateway address of the
         network or on any other address of the host;
      3. the runtime's resolver answers for no name outside the network;
      4. of the kernel the instance reaches only the stream that the kernel opened.
    - Point 4 holds at S2b because the kernel listens on no network: the row
      `reload-socket` listens on a Unix socket in `run/` (ADR-062 decision 3), and no
      row that S2b ships opens a network listener. The step that builds the first row
      with a network listener keeps that listener off the networks of instances, or
      shows that an instance cannot reach it, in the ADR of that step.
    - Decision 39 says what was read of points 1 to 3 and what a run has to show. The
      runtime of an S2a environment runs with no bridge and no packet filter
      (`test/internal/exitenv/machine.go:216-222`), and ADR-063 decision 27 changes it only
      as far as this network needs, so the run is made on the settings that the clean
      machine of the exit then has. A point that the runtime of the exit does not give
      stops the work and goes to the owner (ADR-063 decision 33); it is never recorded
      as built.
    - The fence does not rest on the runtime of the exit alone: on every host `plugin
      start` checks the network it uses and refuses one that is not this network
      (decision 36).
    - A remote manifest that lists a `network` entry is refused at install (ADR-063
      decision 56), so every unit of S2b has this network and no other.
    - Note of 2026-12-14, decided under the owner's delegation of 2026-12-05 (G5-D11
      of the plan of group 5 of ADR-063 decision 30). On the exact daemon image of the
      exit, with S2a's flags, points 1 to 3 hold once the engine's embedded resolver
      can start. The clean daemon image holds the pinned programs and `exitnet` alone,
      and the resolver reported `iptables not found` and started for neither instance.
      The runner's Ubuntu Noble `iptables` 1.8.10-3ubuntu2 is therefore bound read-only
      into the disposable daemon containers: the program, the loader, `libc`, `libm`,
      `libxtables`, `libmnl`, `libnftnl`, `libnetfilter_conntrack`, `libnfnetlink`,
      the 116 xtables extension objects and their six aliases. It is not baked into an
      image and not installed on the host; its register entry and its reading in the
      licence record, §11.4, were written before first use. The flags are otherwise
      S2a's: `--bridge none`, `--iptables=false`, `--ip6tables=false` and
      `--userland-proxy=false`, and each instance network is internal with the gateway
      mode `isolated` for IPv4 and IPv6 and IPv6 off. Not chosen: recording S2a's flags
      from the earlier `dind` runs, an image other than the exit's and so not evidence;
      turning the packet filter on with the host's programs and a GPL row before any
      probe; and using the `dind` image as the daemon.

33. **The kernel container.**
    - **How `aiopsctl` names it.** It gives the kernel container no name and reads none
      from a file: it finds it. The kernel container of a home is the running container,
      on the runtime that `plugin start` uses, that has a read-write bind whose source
      and target are both `<home>/run`. That is the form of decision 15, and no other
      container has it, since one server process runs on a home until S4b (ADR-062
      decision 2, note of 2026-11-26). The form of decision 15 therefore needs no new
      flag, label or file, a kernel container started as at S2a is found, and two homes
      on one host name two containers. Where two running containers have that bind,
      `plugin start` refuses and names both.
    - **Its networks at S2b.** ADR-063 decision 27 has the kernel container start with
      no network, as at S2a (`test/authoring/exit_test.go:1063`), and `plugin start
      <id>` attach it to the network of that instance. On the engine read for this
      part the attachment of a container that started in the no-network mode is
      refused as it stands (decision 39, row 6), so how the kernel container joins is
      question Q11. At S2b its only networks are those of instances. That is a state
      of S2b and not a standing rule: the step that gives the kernel a network of its
      own, S3 with the database, writes that network into decision 15. Note of
      2026-11-28, after the run of decision 59: on Podman 6.1.3 a container that started
      in the no-network mode is neither attached nor detached from that mode (row
      P2-ATTACH), so decision 45 does not hold there. How the kernel container joins
      on Podman is question Q30. Note of 2026-11-29 (the owner answers of that date, to
      question Q30; decision 69): on Podman the kernel container starts on an internal
      network that holds it alone, and its networks at S2b are that network and those
      of instances. Step 4 below connects it to the network of the instance with no
      detach. On Docker decision 45 stands.
    - The kernel and the instances are containers of one runtime (ADR-063 decision 27).
    - **What `plugin start` does,** in this order, after any write that ADR-041 or the
      S2b part of ADR-061 gives it:
      1. It reads the rendered fragment of the id and refuses one whose image digest
         is not the digest of the annotation `aiops.plugin.image.digest` in the kept
         `artifact.json`, read against the lock as decision 18 reads it. A unit is
         thereby read against the artifact at every start.
      2. It looks for a container of the unit name. With none, it runs the fragment,
         which creates the network and the container. One that runs and agrees with
         the rendered unit in its image reference by digest, its user, its one bind
         and its network is left as it is, whichever target started it. One that is
         stopped or differs is replaced by the run of the fragment when the fragment
         made it, and is refused, with the difference named, when it did not.
      3. It makes the checks of decision 36 on the network and on the instance.
      4. It finds the kernel container and attaches it to the network unless it is
         attached, as question Q11 decides.
    - Note of 2026-11-28 (the owner's answers to questions Q16, Q17 and Q18; decisions
      50 to 52). Before step 2, `plugin start` reads a network of the unit name that
      already exists and refuses one that fails a network check of decision 36, so the
      fragment never runs on such a network; the checks of step 3 follow as written. In
      step 2, "replaced by the run of the fragment" reads "started again or replaced by
      the run of the fragment": a stopped container of an unchanged fragment is started
      again as the same container. After an attach of step 4 that takes the kernel
      container out of the no-network mode, `plugin start` waits before it returns.
    - Note of 2026-12-11, decided under the owner's delegation of 2026-12-05 (the
      seventh repair round of group 3, S2b report §4 (aw) 1). `docker compose config`
      writes every `$` of the fragment as `$$`, the form that the renderer escaped it to
      (ADR-048 decision 41), while the run of the fragment mounts and pulls the single
      `$`: `Unit` reads the values that the tool gives back un-escaped, the volume source
      and the image, so that the bind of the container of the fragment is the bind of
      the home, and a home whose path holds a `$` starts and stops its unit. Not chosen:
      the escape of the runtime's values instead, which would report a bind that no path
      names.
    - **It is idempotent.** A second run starts nothing and attaches nothing. A kernel
      container that the operator starts or replaces after the instance, as after
      `dist use`, is attached by the same command, which is the exact command that
      `plugin enable` prints (ADR-063 decision 17).
    - **On the systemd target** the service manager starts the instance, and the
      kernel container joins by the same command: after `systemctl enable --now` the
      operator runs `aiopsctl plugin start <id>`, which finds the instance running
      from the rendered unit, starts nothing, makes the checks of decision 36 and
      attaches the kernel container. Without that step the instance is on a network
      that no kernel has joined, and no row dials it. The systemd job of ADR-063
      decision 50 runs it and asserts, with the points of that decision, that the
      network holds the instance and the kernel container and nothing else and that
      `plugin enable` then passes as in step C3.
    - **Where it finds no kernel container,** `plugin start` starts the instance,
      attaches nothing and says that no kernel container of this home runs on this
      runtime and that the same command attaches one that starts later.
    - **Names are per runtime, not per home.** A container of the unit's name that does
      not bind `remote/instances/<plugin id>/` of this home is not this site's
      instance: `plugin start` refuses and names it.
    - Until `deploy/compose` exists (S7; ADR-063, Context) the operator starts the
      kernel container by hand in the form of decision 15. The step that builds
      `deploy/compose` says how a kernel that is a compose service joins the networks of
      instances.

34. **A kernel that runs as a binary on the host** is question Q10. Whatever the answer,
    no unit gets a wider network than decision 32 gives it, and the server dials only
    the address that the endpoint table names.

#### Install, start, stop and remove of remote code

35. **The order of the writes.** This adds to decision 10.
    - Install writes `remote/units/<plugin id>/`, `remote/instances/<plugin id>/`, the
      pin, `remote/kernel/` on first need and the line of the endpoint table before it
      changes the lock and the bundle list, in the one write of the home that holds the
      kept files of decision 5. A failure that restores the snapshot therefore leaves no
      lock entry without its files, and a denial writes nothing (ADR-063 decision 17).
    - Install into a second profile of an id that the site holds at the same digest
      reuses the unit files, the directory of the instance and the line of the endpoint
      table and writes none again (decision 7). Where the pin is absent then, because a
      `disable` in the first profile revoked it, that install restores none: it never
      pins the revoked certificate again, and the row of the second profile cannot be
      enabled until the command that ADR-041 names has made a new pair.
    - Where `disable` or `remove` revokes the credential (ADR-063 decision 68), it
      deletes the pin first, in the changes that precede the submission that unloads
      the proxy (ADR-063 decision 23; `00:412`). When no profile names the id, `remove`
      deletes the unit files, the directory of the instance with its key, and the line
      of the endpoint table, with the kept files of decision 10 and under its note of
      2026-11-23: only after a final result that shows the change, or when no process
      runs the profile (ADR-063 decision 68).
    - `remote/kernel/` is the site's and not a plugin's, and its lifetime is ADR-041's.
      As proposed there, the `remove` of the site's last remote plugin deletes it;
      where that is accepted, the deletion follows the order above, after the files of
      the plugin.
    - A file that a write deletes lies in `snapshot/` until that write drops its
      snapshot (ADR-061 decision 17). A key is deleted once the command has returned
      without a restore.

36. **What `plugin start` requires of the runtime it finds.** ADR-063 decision 24 has
    install render no unit whose instance has a wider network than its manifest lists.
    A rendered file does not fence an instance: the runtime does, and an operator's
    runtime is not the runtime of the exit. So `plugin start` checks what it uses, on
    every host and on both targets, and refuses what it cannot show. It never trusts an
    object of the runtime by its name.
    - **The network.** Before it attaches the kernel container, it reads the network of
      the unit name as the runtime reports it and refuses, naming the network and the
      point: a network that is not internal; one in which the host holds an address;
      and one with a member that is neither the instance nor the kernel container of
      this home. After the attachment it reads the members again. Note of 2026-11-28
      (the owner's answer to question Q16, decision 50): where a network of the unit
      name exists before the fragment runs, the three points are read on it first, and
      a refusal then starts nothing. Note of 2026-11-28, after the run of decision 59:
      Podman reports no field from which "the host holds an address in it" can be
      read, so as this bullet stands `plugin start` refuses every network of Podman
      (row P3-CHECK). What it would read there in its place is question Q29. Note of
      2026-11-29 (the owner answers of that date, to question Q29; decision 68): on
      Podman the point "one in which the host holds an address" is read as the list of
      decision 68: the runtime is rootless (`host.security.rootless`) with the network
      backend `netavark`, and the network has the driver `bridge`, `internal` true,
      `ipv6_enabled` false, `dns_enabled` true, exactly one subnet and an empty map of
      options. `plugin start` refuses rootful Podman by name. The point on the members
      stands as written.
    - **The instance.** It never keeps a running container of the unit name whose
      image reference is not the reference by digest of the rendered unit, whose user
      is not the user of the template, or whose binds are not the one bind of decision
      30: such a container is replaced or refused as decision 33 says, with the
      difference named. A container left from an earlier version of the plugin
      therefore never serves: a new version arrives by `remove` and `install` (ADR-063
      decision 69), and `remove` stops the old container (decision 37). Note of
      2026-11-29, after the runs of that date (row PV-R3-IMAGEREF of the section "Runs
      on Podman after the answers of 2026-11-29, recorded 2026-11-29"): for a container
      that Compose made through the compatible API of Podman, `ImageName` and
      `Config.Image` hold a tag of the same repository where the image carries one, and
      not the reference by digest. What `plugin start` reads as the image reference on
      Podman is question Q34 of that section; this bullet stands as written. Note of
      2026-11-30 (the owner answers of that date, to question Q34; decision 73): on
      Podman `plugin start` reads the image of the container as its manifest digest,
      `ImageDigest` with `RepoDigests`, and its repository, against the reference by
      digest of the rendered unit, and compares neither `ImageName` nor
      `Config.Image`. An image that the store holds under two manifests may be refused
      while it is good: the check fails closed. No word of this bullet changes.
    - **The user as the host sees it,** as decision 30 says.
    - **The directories** of decision 30, their owner and their mode.
    - A refusal after the fragment ran stops what this run started and leaves the
      kernel container unattached. Each refusal is a case of the tests (decision 41),
      and its text is the S2b part of ADR-061.
    - On a runtime where a check cannot be made, because the runtime does not report
      the point, `plugin start` refuses. An operator who runs an instance on another
      runtime by hand, from the rendered file, is outside these checks: the fence of
      that instance is then the operator's.

37. **Stopping a unit and removing it.** `plugin disable` stops a shared unit when no
    enabled row of any profile of the site names its plugin, and `remove` deletes what
    install rendered when no profile names the id (ADR-063 decision 68; `07:1195`;
    `03:495`).
    - **The order of `disable`** is the one of ADR-063 decision 23: the pin is deleted,
      the generation that unloads the proxy is submitted, and only after a result that
      shows the change is the unit stopped. A refused or failed generation restores the
      pin and stops nothing.
    - **Stopping** is three steps through the container runtime, on both targets: the
      container of the unit name that binds `remote/instances/<plugin id>/` of this home
      is stopped and removed; the kernel container of this home is detached from the
      network of the unit; and that network is removed. A later `plugin start` creates
      all three again. The kernel container is detached before the network is removed,
      since a network with a member cannot be removed.
    - **`remove` of an id whose unit still runs** stops it in the same three steps
      before it deletes the unit files, so no container outlives the files that
      describe it.
    - **On the systemd target** the same three steps stop the instance, and the unit
      does not start it again by itself (decision 31). The copy of the unit file that
      root installed stays enabled in the service manager: removing a unit from an
      orchestrator stays the operator's (ADR-063 decision 68), and `disable` and
      `remove` say so where the container they stopped was not made by the fragment.
      An enabled unit that the service manager starts again holds a revoked key and
      opens no stream (ADR-063 decision 28).
    - **Where the command cannot reach a container runtime,** as in a server process,
      whose toolbox carries no such part (decision 38), the revocation stands and the
      unit is not stopped; the command says so (`07:1195`: `disable` "run on the host
      also stops it").
    - The kernel container keeps no attachment to the network of a plugin that is
      disabled or removed. A kernel container that the operator replaces starts with no
      attachment at all and gains each by `plugin start` (decision 33).
    - Note of 2026-12-11, decided under the owner's delegation of 2026-12-05 (the eleventh
      repair round of group 3, S2b report §4 (az) 1). On the systemd target the service
      manager stops the unit, but only where the file that it loads is the one that install
      rendered: a unit that it loads from another file is the unit of another site of the
      same id, and that one command is skipped. The three steps above go on either way,
      the container of the unit name that binds the instance of this home, the detach of
      the kernel container and the network, since no container outlives the files that
      describe it; the state is ordinary, since decision 31 re-renders the unit file with
      the new digest and leaves the old container running until the operator copies the
      file again. Not chosen: the stop held back whole where the loaded file differs,
      which leaves this home's instance and network behind while the command says the
      unit is stopped and its caller deletes the unit files.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D13 of
      the plan of group 3 of ADR-063 decision 30). The line by which `disable` and
      `remove` say so on the systemd target, where the container that they stopped was
      not made by the fragment, is `the copy of <unit name>.service that root installed
      stays enabled in the service manager`. Not chosen: the words fixed in cases
      alone, with no note.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the second
      review round of group 3, S2b report §4 (ar) 4). The kernel container is detached
      from the network of the unit whether it runs or not: a stopped container keeps the
      networks that it names, which the members of a network do not list, and does not
      start again once one of them is gone. So the stop reads every container that names
      the network, a stopped one too, detaches each kernel container of the home, found
      by its bind of `<home>/run`, and only then removes the network; where another
      container still names it, the network stays and the stop says so, naming that
      container. Not chosen: the detach left to the operator, with no line that tells
      them.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 2). The unit name is a function of the
      id alone (decision 46), so on an engine that two homes share a container of the unit
      name may be the instance of the other home. A container of the name that binds no
      directory `remote/instances/<plugin id>/` of this home is no unit of this home: the
      stop of `Unit` leaves it and its network and reports no error, `plugin disable` and
      `plugin remove` give `not-running` with no command, `plugin remove` deletes the
      files of the unit, and `plugin renew-kernel` gives `not-running`; `plugin start`
      refuses it as row 4 of ADR-061 decision 45 has it. The operations library counts a
      container of the name as the unit of this home only where it binds that directory,
      which the binds of the report of `state` say. Not chosen: a field of that report
      that marks such a container, which adds to `launch` 0.5 what its binds already
      report; and the refusal of the stop as before, under which a home whose unit never
      ran prints a stop or a restart of the instance of another home.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fourth
      review round of group 3, S2b report §4 (at) 9). The stop reads every container
      that names the network of the unit, a stopped one too, before it stops, removes or
      detaches anything. Beside a container that is neither the instance nor a kernel
      container of the home it does none of them and names that container: the
      instance runs on, so `plugin disable` and `plugin remove` report `not-stopped`
      with a stop that works, and `plugin renew-kernel` `not-restarted` with a restart
      that works. Not chosen: the instance removed and the network kept, with a report
      that says so, which needs a field of `launch` and a third outcome in each command.

38. **The parts of the toolbox that reach the container runtime.** The minor that
    `launch` gains at S2b adds two parts to `Tools`
    (`sdk/def/launch/v0/toolbox.go:44-64`). `cmd/aiopsctl` implements both, each
    answers an error that matches `ErrNotCarried` in `aiops`, as every part of `Tools`
    does, and each answers the error that the S2b part of ADR-061 names where the host
    has no container runtime.
    - `Image` builds the plugin image of decision 24 from a build file and a context
      and returns it as an OCI image layout. `plugin pack`, step 7 of `plugin check`
      and `plugin smoke` reach the build through it.
    - `Unit` is the part that the S2b part of ADR-061, as proposed, names for starting
      and stopping the compose fragment of a plugin id and for reporting whether its
      container runs. This part asks of it every other step of decisions 33, 36 and
      37: to report of a container its image reference, its user, its binds and the
      uid of its first process as the host sees it; to report of a network whether it
      is internal, whether the host holds an address in it and which members it has;
      to find the kernel container of a home by its bind; to attach it to a network
      and to detach it from one, the no-network mode included; and to stop and remove
      a container and a network. Note of 2026-11-29 (the owner answers of that date;
      decisions 68 and 69): on Podman, in the place of whether the host holds an
      address in a network, it reports whether the runtime is rootless, its network
      backend, and of the network the fields that decision 68 lists; and it connects
      the kernel container to the network of an instance from the network of its own,
      with no detach.
    - No server process builds an image, starts or stops a unit or changes a network,
      whoever consumes `operations` there (`08:447`, `:1293`).
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D39 and
      G3-D10 of the plan of group 3 of ADR-063 decision 30). `state` of `Unit` reports
      facts and judges nothing: of the container its image reference and digest, on
      Podman `ImageDigest` with `RepoDigests` (decision 73), its user, its binds, the uid
      of its first process as the host sees it, its networks, its published ports and
      its address; of the network whether it is internal, whether the host holds an
      address in it or on Podman the fields of decision 68, and its members; and the
      kernel containers that its read-write bind of `<home>/run` finds, and whether one
      is attached. `start` of `Unit` makes the checks of decision 36 itself, in the
      order of decision 33, before its attach: a network of the unit name that exists
      is read first (decision 50), then the fragment or the service manager runs, then
      the network and the container are checked, and only then is the kernel container
      attached. A failed check returns `launch.UnitRefusal`, which carries the point,
      the object and what the run did and no text, and the command words it (ADR-061
      decision 45, its note of this date). So "before it attaches the kernel container"
      of decision 36 holds, and a refusal leaves the kernel container unattached. The
      programs that `Unit` runs are those of ADR-061 decision 47, its note of this
      date. Not chosen: `Unit` reporting alone, with the library judging the facts
      after `start`, under which the attach happens before any check; and a fifth
      action of `Unit`, against the four actions of ADR-061 decision 47.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 3). `state` judges nothing, the shape of
      the fragment among it: it reads the fragment through Compose as far as it goes, and
      a fragment with an added mount, a renamed container or no service `instance` is
      refused by `start`, `stop` and `pull`, which run it, naming the file. `plugin start`
      then reaches its own refusal of the unit files, row 3 of ADR-061 decision 45, and
      `plugin renew-kernel` reads the state of every other unit (ADR-061 decision 73, its
      note of this date). Not chosen: a typed error of the shape of the fragment from
      `state`, which every caller of `state` would have to tell apart from the facts.

39. **What was read of the container runtime, and what a run has to show.** No program
    below is pinned by the project, and none has a register entry
    (`tools/upstream-components.yaml` holds none; licence:60 lists Compose with no
    pin). Each is run and never linked, is baked into no image that the project ships
    (`08:1375`), and gets its register entry, mode `tool`, and its row of the licence
    record in the commit that first uses it, with a new reading if the pin moved
    (ADR-063 decision 35): the engine, its command-line client, the build plugin of
    that client and Compose, each by name. What follows was read on 2026-11-27 and
    prepares those entries; it replaces none.

    | Program and tag | Where read | What it holds |
    |---|---|---|
    | The engine, `moby/moby` at `docker-v29.10.0` | `LICENSE` and `NOTICE` at the root of the tree | The Apache License 2.0, "Copyright 2013-2018 Docker, Inc."; the notice names two works under the BSD 3-Clause licence and one under the MIT licence |
    | The client, `docker/cli` at `v29.10.0` | `LICENSE` and `NOTICE` | The Apache License 2.0, "Copyright 2013-2017 Docker, Inc."; the notice names one work under the MIT licence |
    | The build plugin, `docker/buildx` at `v0.39.1` | `LICENSE` | The Apache License 2.0 with its appendix left as the template, so no copyright line of its own; no `NOTICE` was read |
    | Compose, `docker/compose` at `v5.8.0` | `LICENSE` and `NOTICE` | The Apache License 2.0 with its appendix left as the template; the notice reads "Copyright 2020 Docker Compose authors" |

    Not read: the licences of the modules that each of the four links, and of what a
    binary release of each bundles. Each is read with its register entry, before its
    first use.

    The behaviours that the decisions above need of the runtime, with what the source
    of those tags says of each. None was run for the proposal. Note of 2026-11-27: each
    row was run once on that date (decision 48). The two last columns hold the version
    and the result, and the section "Runs of decision 39, recorded 2026-11-27" holds
    the commands and what was observed.

    | # | Behaviour, and the decision that needs it | Read | A run has to show | If the runtime does not give it | Version run on 2026-11-27 | Result |
    |---|---|---|---|---|---|---|
    | 1 | A build exports exactly one image manifest (decision 24) | Build plugin, `docs/reference/buildx_build.md`: the output type `oci` writes "the result image or manifest list" as an OCI image layout tarball, and "By default, a minimal provenance attestation will be created for the build result", which `--provenance=false` disables | The layout of a build with no attestation names one `application/vnd.oci.image.manifest.v1+json` and no index | `plugin pack` refuses (decision 24); the work stops on the point | Build plugin v0.39.1 on the default builder (driver `docker`, BuildKit v0.35.0), engine 29.10.0 with the containerd image store | Holds: one image manifest and no index |
    | 2 | The registry serves the pushed manifest byte for byte, and the runtime pulls and runs the image by that digest (decisions 24 and 31; steps G2 and C3) | The registry keeps the pushed bytes of a manifest (decision 4). The pull of the engine was not read | The digest of `image.json` is the digest that the registry serves and that the runtime pulls | The work stops on the point | The pinned registry 3.1.2; engine 29.10.0, containerd v2.4.2, runc 1.5.3 | Holds: the registry served the pushed bytes under the digest of the layout, and the runtime pulled and ran the image by it |
    | 3 | A container reports the reference by digest from which it was created (decisions 33 and 36; step C3) | Not read | The runtime reports that reference for a running container | The work stops on the point | Engine 29.10.0 with the containerd image store; Compose v5.8.0 | Holds: `Image` is the manifest digest; `Config.Image` is the string that the creator passed |
    | 4 | An internal network gives the instance no route out and the host no address in it (decision 32, points 1 and 2) | Engine, `daemon/libnetwork/drivers/bridge/setup_ipv4_linux.go`, `setupBridgeIPv4`: the bridge of the host is given the address of the network unless the gateway mode is `isolated` or an option inhibits the address, and the gateway of the containers is set only when the network is not internal. `bridge_linux.go`: the mode `isolated` "can only be used for an internal network" | Points 1 and 2 of decision 32, from inside an instance, on the daemon settings of the exit's clean machine | The work stops on the point | Engine 29.10.0 with its default settings, and a nested engine 29.10.0 with the flags of the S2a exit | Holds on both, with the gateway mode `isolated` |
    | 5 | The resolver answers the instance for no name outside its network (decision 32, point 3) | Engine, `daemon/libnetwork/sandbox.go`, `hasExternalAccess`, `sandbox_dns_unix.go`, `startResolver`, and `resolver.go`, `forwardExtDNS`: a container whose only networks are internal gets a resolver that does not forward a request from the namespace of the host | Point 3 of decision 32 | The work stops on the point | As row 4 | Holds on both: `SERVFAIL` for every name outside the network |
    | 6 | The kernel container, started in the no-network mode, joins the network of an instance and resolves the unit name there (decision 33) | Engine, `daemon/container_operations.go`, `updateNetworkSettings`: a connect is refused while one of the container's networks is `none`, with "container cannot be connected to multiple networks with one of the networks in private (none) mode". `DisconnectFromNetwork` in the same file detaches a running container from a network and has no exception for `none` | A running container is detached from the no-network mode and then attached, without a restart, and resolves the name of the instance | Question Q11 (b) | As row 4 | Holds on both: detached from `none` and attached with no restart, and the unit name resolved, 2.6 s after the first attach. The condition of decision 45 is met |
    | 7 | Compose runs the fragment: it takes the keys that the template writes, starts nothing on a second run, replaces a container whose fragment changed, and leaves alone a container that it did not create on its network | Not read | Each of the four, and what Compose does with a network or a container of the unit name that it did not create | The work stops on the point (ADR-063 decision 50) | Compose v5.8.0, engine 29.10.0 | Holds, the four. Compose uses a network of the unit name that it did not create, with a warning: question Q16 |
    | 8 | The runtime reports the uid of a container's first process as the host sees it (decisions 30 and 36) | Not read | The report, under the mapping of the exit | `plugin start` refuses a runtime that reports a rootless mode or a remapped user namespace, where the number of the template is not the uid on the host | Engine 29.10.0, rootful, with no remapped user namespace; and the nested engine | Holds: the first process has the user 65532 as the host sees it |
    | 9 | The systemd unit, copied by root, creates the network and runs the container, and a container stopped through the runtime is not started again (decisions 31 and 37) | Not read | Both, in the systemd job | The work stops on the point (ADR-063 decision 50) | systemd 259 as the first process of an unprivileged container, with the client and the socket of engine 29.10.0 | Holds: the unit made the network and ran the container, and a container stopped through the runtime was not started again |
    | 10 | The user of the unit reads the bound directory (decision 30; question Q9) | Not read | The instance opens its key under the answer to Q9, and no file of the home | The owner is asked again with Q9 | Engine 29.10.0, rootful, with no remapped user namespace | Holds under Q9 (a): the unit's user reads the key and no file of the home. Question Q15 |

    The exit proves rows 1 to 8 and 10 in steps G2, C2 and C3 and the systemd job
    proves row 9. A row whose last column stops the work goes to the owner with the
    lines an answer would edit (ADR-063 decision 33). The owner said on 2026-11-27 that
    an isolated sandbox can be provided for this work; whether the rows are run there
    before this part is accepted is question Q14. The runs of 2026-11-27 were throwaway
    runs before any code of this part: the exit and the systemd job still prove the
    rows on what is built.

    Note of 2026-12-14, decided under the owner's delegation of 2026-12-05
    (G5-D35). The run below settles the settings, not the exit. Its subtests
    still have to prove the rows on the release under test:

    - G2 and P2: one manifest and the registry's copy by digest (rows 1 and 2).
      C2 checks the rendered fragment and its read-only identity bind. C3 checks
      the pulled image and running reference (rows 2 and 3), isolation, lookup
      and attachment without restart (4 to 6), the user and file access (8 and
      10). Match the nested pid to the first process through `NSpid` and read
      its uid on the host; the daemon image lacks `ps`. Row 9 stays with the
      systemd job.
    - C3 also proves all of row 7. Check the running fragment's keys and the
      kernel's continued attachment. Start each id again: the container ids and
      start times must not change. Outside the home, give a labelled copy of
      the echoer's fragment fresh project, container and network names and an
      empty bind source. Run it twice unchanged, then with an environment entry
      added: only the last run replaces the container. Check the cases of a
      pre-existing container and network of those names, then remove the copy.
      A group 3 test alone would not prove this on the exit's runtime; changing
      the installed fragment would make `plugin start` refuse it.

40. **What this part asks of the other S2b parts** (ADR-063 decision 34). Each is
    proposed with its own ADR, and the texts are made one before any of them goes to
    the owner.
    - ADR-041: its decision on the modes of the instance's directory follows the answer
      to question Q9, which is asked here and nowhere else; it names the command that
      makes a new pair and writes the pin after a revocation, and this part's table of
      decision 28 takes that writer; it fixes the lifetime of `remote/kernel/`
      (decision 35); and it names the variables that the template sets for the
      listener and the credential directory, which is `/aiops/identity` (decision 30).
    - ADR-048: the bound of an id's segment, with the unit name that question Q12
      forms from it; and what an artifact carries whose manifest lists `inproc` and
      `remote`.
    - ADR-020: its decision on `plugin verify` rests on decision 25: the image is
      pulled only after the signature and the attestation hold.
    - ADR-061: `plugin start` leaves alone an instance that the systemd unit started
      and attaches the kernel container to it (decision 33); the part `Unit` carries
      the steps of decision 38; `disable` and `remove` stop a unit as decision 37
      says; the command that compiles the binary of a remote Go plugin compiles it for
      the platform of the build (decision 24); with question Q8 (a), `plugin smoke` of
      remote code is given a repository; and whether `plugin start` writes a missing
      line of the endpoint table.
    - ADR-054: the register entries of the four programs of decision 39, by name,
      before their first use.

41. **Cases.** Beside the cases of ADR-063 decision 28, each of these has a test that
    fails on its base (ADR-063 decision 29):
    - `plugin pack` of remote code with an `artifact/` directory in the plugin
      directory builds the same image as without it; a build that exports an index is
      refused.
    - A remote bundle with no row, with two rows and with a row of another plugin, each
      refused by `plugin check` and denied under check 8 at every entry point.
    - An absent `sidecars.json` is an empty table for `sidecars-static`.
    - Install on a home whose `remote/` has a wider mode sets it to 0700 and says so;
      install where the site user's uid is the number of the template renders nothing.
    - `plugin start` refuses, each time with the object named: a network of the unit
      name that is not internal, one in which the host holds an address, and one with
      a third member; a running container of the unit name with another image digest,
      another user or another bind; a container of the unit name that binds another
      home; a fragment whose digest differs from the kept `artifact.json`. Note of
      2026-11-28 (decision 50): where the network exists before the run, each of the
      three refusals of a network is made before the fragment runs, and the case
      asserts that no container of the unit name was started. Note of 2026-11-29
      (decision 68): on Podman the refusal of a network in which the host holds an
      address is a refusal of each point of the list of decision 68, each with the
      point named: a rootful runtime, named as such; another network backend; another
      driver; IPv6 on; the resolver off; a count of subnets other than one; and an
      option on the network.
    - From inside an instance no connection reaches a listener that the test opens on
      the host, on the gateway address of the network and on another address of the
      host (decision 32, point 2).
    - After `plugin disable` and after `plugin remove` the container and the network
      of the unit are gone and the kernel container is attached to neither; a second
      `plugin start` creates them again.
    - On the systemd target, `plugin start` after `systemctl enable --now` starts
      nothing and attaches the kernel container.

### Consequences of the S2b part

- The operations plugin gains the writer and the reader of `image.json`, the build and
  the export through the part `Image`, the push of an image before its artifact, the
  paths of decision 28 with the writer of `sidecars.json`, the checks of decisions 30
  and 36, and in `plugin start`, `disable` and `remove` the steps of decisions 33 and
  37 through the part `Unit`. `plugins/sidecars-static` reads `sidecars.json`. `boot`
  gains from this part only the wording of the one-row clause of check 8 (decision 27).
- `plugin pack` of remote code needs a container runtime, and `plugin install` needs
  none. `plugin start`, and the stop of a unit, need the program `docker` with its
  Compose plugin.
- An artifact of remote code and its image live in one repository, and a unit names the
  repository that the operator's spec named.
- The SBOM of remote code says which image the artifact ships and not what is inside
  it. A site that needs an inventory of an image runs a scanner of its own on it, and
  a plugin image that the project conveys needs an inventory that this part does not
  write (decision 26).
- Boot checks none of the files of decision 28 against a digest: decision 18 covers the
  kept files of decision 5. The units, the endpoint table and the credentials are as
  strong as `trust.yaml`, which the ownership of the home protects (ADR-020 decision
  11). `plugin start` reads the image digest of a unit against the kept `artifact.json`
  at every start (decision 33); nothing reads a systemd unit that root copied out of
  the home until `plugin start` compares the running container with it.
- One container runtime serves the instances of one home per plugin id, since the unit
  names carry no home (decision 33).
- A site whose container runtime does not report what decision 36 checks cannot use
  `plugin start`, and the fence of an instance that its operator runs by hand is the
  operator's.
- An instance does not come back by itself after it exits or after a reboot of the
  host (decision 31).
- With question Q8 (a), remote code installs from a registry only and `plugin smoke` of
  remote code needs a repository. With Q9 (a), one directory per instance holds files
  that others may read, under three directories that others cannot enter. With Q10
  (a), a kernel that runs as a binary on the host reaches no instance that a unit
  starts, on either target, until the step that adds the host form. With Q12 (b), the
  name of a unit carries a digest of the plugin id.
- The media type and the annotation key of decision 23 enter the artifact layout that
  decision 22 freezes at its first publication. The unit name, the port, the user and
  the path `/aiops/identity` are constants of the unit template and are not part of
  that layout.

### Edits on acceptance of the S2b part

Made in the commit that marks this part accepted, which by decision 48 follows the
recorded results of decision 39. The lines that the chosen option of a question names
are edited before that, in the commit that records the owner's answers; the section
"Owner answers of 2026-11-27" of this part lists what that commit edits and what it
leaves:

- This file: the status of this part; dated notes that name the decisions of this part
  at decision 1 (the layer of decision 23, and the answer to question Q13), decision 2
  (decision 25), decision 10 (decisions 35 and 37), decision 11 (decision 27: for
  remote code the one row is a row of the artifact's own plugin), decision 13 (the rows
  of decision 28, with the writers that ADR-041 and the S2b part of ADR-061 add),
  decision 14 (the closed directories of decision 30, and the answer to question Q9)
  and decision 15 (the networks of a kernel container at S2b; decision 33 and the
  answer to question Q11).
- `07:1850` (`Artifact`) and `08:393`: for remote code the one row is a row of the
  artifact's own plugin; the image digest is in the layer `image.json`, and the image
  is in the artifact's repository. `07:1865`: for remote code `plugin inspect` prints
  the image reference from the artifact's manifest.
- `07:1854` (`Unit`), `08:1293` and `02:313`: the fragment and the unit are under
  `remote/units/<plugin id>/` of the home, and the table is `sidecars.json`; root
  copies the systemd unit out of the home and enables the copy; on the systemd target
  `aiopsctl plugin start <id>` attaches the kernel container after `systemctl enable
  --now`. `08:432` (profile files) and `02:316` (composition source): the units, the
  endpoint table and the credential directories are files of the home.
- The row of ADR-047 in the ADR table of `08` §3 (`08:1181`): the S2b part and its date.
- The lines that the chosen option of each question names.

Note of 2026-11-29 (the owner answers of that date; decisions 69 and 70). The item on
decision 15 is made by the note of that date there. `08:1293` gains, with the edits
above, that install renders a second systemd unit, for the rootless Podman of the site
user, which root copies as the other, and that on Podman root turns lingering on for
the site user beside `systemctl enable --now`.

Note of 2026-11-30, with the acceptance of the part on that date: the section "Acceptance
of the S2b part, 2026-11-30" makes the edits above, `08:1293` with the second unit and
the step of lingering as the note of 2026-11-29 has them, and names where each lies in
its file now. The item on `08:506` below stays left.

Left to the commit that builds the clause in the one gate text (ADR-060 decision 16):
`08:506` says that the bundle of a remote artifact is denied when it holds no row, when
it holds a second row and when its row is not a row of the artifact's own plugin
(decision 27).

Note of 2026-12-07, with lane G3 of group 3 of ADR-063 decision 30: the commit that
builds the clause in `boot` makes this edit. The row of check 8 is now `08:508`, and it
names the three cases, the row of a first-party plugin marked `instantiable` among the
rows of another plugin.

### Questions for the owner on the S2b part

Each question gives its options, the recommended one, why, and when the answer is
needed. An option that changes or defers a written line says so and names the lines.

**Q8. What do `plugin install`, `plugin verify` and `plugin smoke` of remote code do
where the spec is a local path?** A spec is an OCI reference, an `<id>@<version>`
through an index, or a local path (`07:1864`), and decision 1 has `inspect`, `gate
--against`, `install` and `verify` read a local layout "as they read a registry". A unit
names its image in a repository by digest (decision 31), install pulls no image and runs
none (ADR-063 decision 17), and a layout on disk is no repository that a container
runtime pulls from. No step of the S2b exit installs remote code from a local path, and
the `plugin verify` cases of ADR-063 decision 28 read the artifacts that G2 and P2
pushed. `plugin smoke` is the one consumer: it starts from a plugin directory
(`07:1583`), and the S2b part of ADR-061, as proposed, has it pack and then install on a
throwaway home, with no registry.
- (a) Remote code runs from a registry only. `plugin install` and `plugin verify` of
  remote code refuse a local-path spec: each names the reason and `plugin push`, and
  writes nothing. `inspect` and `gate --against`, which fetch no image, read a local
  path of remote code as they read any other. `plugin smoke` of remote code pushes its
  throwaway artifact to a repository that the author names, in a form that the S2b part
  of ADR-061 fixes. This narrows two written lines for one kind of artifact: decision 1
  and `07:1864` gain "install and verify of remote code take a registry spec", and
  `07:1583` gains "and, for `remote`, a repository" beside the container runtime.
- (b) The image is loaded from the layout into the store of the container runtime at
  hand, by the command that has a runtime: `plugin start`, `plugin verify` and `plugin
  smoke`. Install still pulls nothing and runs nothing; it records the path of the
  layout beside the unit, and the unit names the image by its digest alone, which the
  runtime resolves in its own store. No written line changes. It adds a file of the
  home and a step to `plugin start`, the systemd unit of such an install finds its
  image only after a `plugin start` has loaded it, and it rests on two behaviours that
  were read in no source and would join decision 39: that the runtime loads an OCI
  layout and keeps the digest of its manifest, and that it runs an image by that digest
  with no repository.
- (c) Install takes the repository from the operator, who pushed the image there with
  another tool. This adds a flag to the S2b part of ADR-061 and a second place where an
  image may be, beside the artifact's repository, and does nothing for `plugin smoke`.
- Recommended: (a). It rests on no behaviour of a runtime that nobody has read, it keeps
  install free of a container runtime and a unit to one form of image reference, and an
  author who publishes remote code has a repository to push to. Its cost is the two
  narrowed lines and a repository for `plugin smoke`, which the S2b part of ADR-061 has
  to take up before either part is accepted. Needed before `plugin install` of remote
  code and `plugin smoke` of remote code merge.
- **Answered 2026-11-27: (a)**, decision 42.

**Q9. How does the user of a unit read the one directory it binds?** Decision 14 gives
every file of the home the mode 0600 and the site user as its owner, and `aiopsctl`
runs as that user and cannot give a file to another. ADR-063 decision 25 has a unit
name a user that is neither the site user nor root and bind
`remote/instances/<plugin id>/` read-only. As written, the two leave that user unable
to read its own key, so no option keeps both to the letter. ADR-041, as proposed, needs
the same answer for the directory of an instance. The point is one question: it is
asked here, because the answer amends decision 14, and ADR-041 takes the answer
(decision 40). Under every option the home and the three directories above this one
are of mode 0700, owned by the site user and checked at install and at `plugin start`
(decision 30).
- (a) The directory has the mode 0755 and its files the mode 0644, as a stated
  exception of decision 14. Inside the container the bind is readable to whatever user
  the unit names, under every user mapping that decision 14 admits, and install needs
  to know nothing of the runtime. On the host the guard is not the mode of the key: it
  is the three directories of mode 0700 above it, which `aiopsctl` checks and sets at
  every install of remote code and every `plugin start`. Every other file of the home
  is guarded by its own mode 0600 as well; this one is not. The cost: a copy that keeps
  the modes and lands outside a closed directory, as an archive, a backup of `remote/`
  or `cp -a`, exposes the key to every user who reads the copy, and so does whatever
  opens the three directories between two commands of `aiopsctl`.
- (b) The directory has the mode 0750 and its files 0640, and the unit names the group
  of the site user as the only group of its user. The key is then readable by one group
  and not by every user. It holds only under a mapping that carries that group into the
  container: it does under a mapping that changes no id, and it does not under a
  rootless runtime, where the group of the template is a subordinate group on the host
  and the instance cannot read its key. Install has no runtime and cannot tell which
  mapping `plugin start` will find, so such a site fails at `plugin start`. The
  instance holds the group of the site user on the host for as long as it runs.
- (c) Decision 14 to the letter, and the unit names the site user. This changes ADR-063
  decision 25 and the assertion of step C2. The instance then runs as the one user that
  `run/reload.sock` serves (ADR-062 decision 5), and only the missing bind keeps it from
  the socket and the home.
- (d) `plugin start` copies the files of the directory into storage of the container
  runtime that the user of the unit owns, and decision 14 stands. The key then exists
  twice, the copy outlives a `plugin remove` unless that command also finds it, and the
  systemd target needs another mechanism.
- Recommended: (a). It is the one option that works under every mapping with no input
  from the runtime, it keeps the user of ADR-063 decision 25 and gives third-party code
  no group of the host, and its guard is checked by the commands that write and use the
  key. (b) is narrower by one mode bit on the host and fails on a rootless runtime.
  ADR-041, as proposed, recommends (b) in its own question on the point; the two texts
  are made one before either goes to the owner, who answers once. Needed before the
  unit and `plugin install` of remote code merge.
- **Answered 2026-11-27: (a)**, decision 43.

**Q10. What does `plugin start` do for a kernel that runs as a binary on the host?**
ADR-063 decision 27 leaves the point here. The network of an instance has no route out,
publishes no port and holds no address of the host (ADR-063 decision 24; decision 32),
and the endpoint that install writes is a name that the runtime resolves on that network
(ADR-063 decision 27), so a process on the host is not served by it. The clean machine
of the exit runs the kernel as a container (ADR-063 decision 27); the T3 of a remote
example and the stubs of the failure matrix start their instances as processes, with no
unit (ADR-063 decisions 31 and 64). The deployment view D-2 runs the `aiops` binary on
the VM beside a remote plugin from a unit (`02:295`, `:313`, `:336`), and `02:191` places
the remote-plugin container at S2b.
- (a) At S2b a unit's instance is reached by a kernel container only, on the compose
  target and on the systemd target alike: the systemd unit of ADR-063 decision 50 is
  built and run, and what dials its instance is a kernel container that `plugin start`
  attached (decision 33). For a kernel on the host `plugin start` does what decision 33
  says where it finds no kernel container, and says that a kernel on the host does not
  reach the network of a unit. The host form is an addition to this ADR, due with
  `deploy/compose` at S7 (ADR-063, Context) and before the first community release,
  with a mechanism shown on a pinned runtime to keep point 2 of decision 32: the host
  dials the instance, and the instance reaches no listener of the host. This defers
  part of a written view. Every line that draws or words the host form gains "for a
  kernel that runs as a container; for a kernel on the host from S7": `02:295`,
  `02:313`, `02:336`, `07:1854` and `08:1293`.
- (b) The host form is built at S2b. The host then needs an address in the network of
  the instance, which point 2 of decision 32 forbids: the network takes the default
  gateway mode, and a rule of the packet filter has to keep the instance from every
  listener of the host. `plugin start` reads the address that the runtime gave the
  instance and writes it into the line of the endpoint table, which then holds an
  address that changes at every start. Neither the rule nor the reach of the host was
  read for any runtime; if the pinned runtime gives only one, the work stops (ADR-063
  decision 33).
- (c) The unit of such a site publishes the port of the instance on the loopback
  interface of the host. The instance then has a way to the host that ADR-063 decision
  24 does not give it, and whether a runtime publishes a port of an internal network
  was read in no source, so this weakens that decision or cannot be built.
- Recommended: (a). The exit and every case of S2b run a kernel container or no unit,
  so nothing at S2b consumes the host form (`08:680`), and (b) trades the one property
  of the network that was read in a source, no address of the host, for a rule that
  nobody has read. The owner decides, because `02:295` draws the host form. Needed
  before `plugin start` merges.
- **Answered 2026-11-27: (a)**, decision 44.

**Q11. How does a kernel container that started with no network join the network of an
instance?** ADR-063 decision 27: "The kernel container starts with no network, as at
S2a", and `plugin start` attaches it. The S2a exit starts it with `--network none`
(`test/authoring/exit_test.go:1063`). On the engine read for this part a container in
that mode cannot be connected to a network as it stands: the connect is refused while
`none` is one of its networks (decision 39, row 6). The kernel that serves step C4 is
the process that booted before step C2 (ADR-063 decision 27), so `plugin start` cannot
start the kernel container again.
- (a) `plugin start` detaches the kernel container from the no-network mode, once, and
  then attaches it to the network of the instance. ADR-063 decision 27 and the
  container form of decision 15 stand as written: the container starts with no
  network, and from the first `plugin start` its only networks are those of instances.
  The source of that engine has a detach of a running container with no exception for
  `none`; that the attachment then works without a restart, and that the kernel
  resolves the unit name after it, was not run (decision 39, row 6).
- (b) The kernel container starts on an internal network of its own, in which the host
  holds no address and which has no other member, and `plugin start` attaches the
  networks of instances beside it. The operator creates that network before the kernel
  container, a step more in what the operator does by hand until `deploy/compose`.
  This changes a written line: ADR-063 decision 27 reads "starts on a network that
  holds it alone", and decision 15 names that network.
- Recommended: (a), on a condition. It keeps the written line and the S2a form of the
  kernel container, and adds one step to `plugin start`. The condition: row 6 of
  decision 39 is run on the pinned runtime before `plugin start` merges. If the run
  fails, (b) is the other way and the owner is asked again with the two lines (ADR-063
  decision 33). Needed before `plugin start` merges.
- **Answered 2026-11-27: (a), on its condition**, decision 45.

**Q12. How is the name of a unit formed from a plugin id that may be too long for it?**
The unit name is the host of the instance on its network (decision 31), so it is one DNS
label of at most 63 bytes. An id is two kebab-case segments (`00:657`;
`boot/manifest.go:582-590`) with no bound in the code, and the S2b part of ADR-048, as
proposed, bounds a segment at 128 bytes. The plain name
`remote-plugin-<owner>--<name>`, joined by two hyphens, which no kebab-case segment
holds, leaves 47 bytes for both segments. Ids are published, and a rule on them is one
of the items that has to be right before plugins are published (`08:680`).
- (a) The plain name, and an id whose unit name is longer than 63 bytes is refused for
  the runtime `remote`, at `plugin check` and at install, with no unit rendered. A pack
  or an in-process plugin of the same id still installs. This narrows the ids of remote
  code below the grammar of the id: `00:657` and the S2b part of ADR-048 gain the bound
  of 47 bytes for the two segments of a remote plugin.
- (b) One derived form for every id: `remote-plugin-`, then `<owner>--<name>` cut to its
  first 32 bytes with any hyphen at its end removed, then `-` and the first 16 hexadecimal
  digits of the SHA-256 of the plugin id; at most 63 bytes. Every id that the grammar
  admits installs. The name is a function of the id alone, an operator reads the start
  of the id in it, and install refuses an id whose unit name another installed id of
  the site already has, so two ids never share a unit. No written line changes.
- Recommended: (b). No id that the manifest schema admits is refused for one runtime,
  and a bound on published ids is not introduced by the length of a host name. The cost
  is a name that is longer than it has to be for a short id. Needed before the unit
  renderer merges.
- **Answered 2026-11-27: (b)**, decision 46.

**Q13. Does `index.json` name the plugin image, and does `plugin push` tag it?** ADR-063
decision 61: `plugin pack` "writes the image beside the artifact as an OCI layout", and
`plugin push` "pushes the image and then the artifact". Decision 24 puts the blobs of
the image into the layout of the artifact. The image specification lets a layout hold a
blob that `index.json` does not name
(`github.com/opencontainers/image-spec@v1.1.1`, `image-layout.md`, "Blobs"), and the
reader of S2a counts in `index.json` only the manifests of the `artifactType` of
decision 1 that have no subject, so it reads a layout whose index also names an image
(`plugins/operations/internal/operations/artifact.go:298-318`).
- (a) `index.json` names the image manifest beside the artifact's manifest, with
  `org.opencontainers.image.ref.name` set to `image-` and the 64 hexadecimal digits of
  its digest, and `plugin push` pushes the image under that tag. A tool that copies a
  layout or a repository by its index or its tags then copies the image with the
  artifact, and a registry that collects untagged manifests keeps it. The rule of
  decision 1 stands as the code reads it: exactly one manifest of the `artifactType`
  `application/vnd.aiops.plugin.v1`. No unit and no command of `aiopsctl` reads the
  tag: a unit names the image by digest (ADR-063 decision 25).
- (b) The image is in `blobs/sha256/` only, and a reader finds it by the digest in
  `image.json`. In the registry it is a manifest with no tag that no manifest refers
  to. A site that copies an artifact to a registry of its own then needs `aiopsctl` or
  two copies by digest, and a registry that collects untagged manifests may drop the
  image under an artifact that still names it.
- Recommended: (a). It is the reading of "beside the artifact" that an OCI tool
  understands, and it costs one descriptor and one tag. Needed before `plugin pack` of
  remote code merges.
- **Answered 2026-11-27: (a)**, decision 47.

**Q14. Is this part accepted before the runs of decision 39?** The decisions of this
part rest on ten behaviours of a container runtime. Four were read in the source or the
documentation of one release, one in part, five nowhere, and none was run. ADR-063
decision 33 stops the work where a written line cannot be built, and steps G2, C2 and
C3 would find each point, but only after the code that rests on it is written. The
owner said on 2026-11-27 that an isolated sandbox can be provided for this work.
- (a) The part stays proposed until each row of decision 39 has a recorded result: the
  programs are pinned, each row is run once in an isolated environment, and the table
  gains the version and the result. A row that fails is settled, by its last column or
  by a question, before the owner accepts. The recommendations of Q8, Q10 and Q11 are
  then read against results.
- (b) The part is accepted on the readings. The exit proves each row, and a row that
  fails stops the work and returns to the owner (ADR-063 decision 33).
- Recommended: (a). The reading of row 6 alone turned a step of decision 33 into
  question Q11, the runs are small, and a failure found after acceptance reopens an
  accepted decision and the code built on it. The owner decides, because (a) waits for an
  environment that only the owner can provide. Needed before this part is accepted.
- **Answered 2026-11-27: (a)**, decision 48.

### Owner answers of 2026-11-27

The project owner answered every question of the section "Questions for the owner on the
S2b part" on 2026-11-27, each with its recommended option, Q11 on its condition. By the
answer to Q14 the part is not accepted on that date: it stays proposed until each row of
decision 39 has a recorded result (decision 48). Each decision below names the question
it answers. Where a decision of this part leaves a point to a question, the decision
here settles it.

42. **Remote code runs from a registry only** (Q8 (a)). `plugin install` and `plugin
    verify` of remote code refuse a local-path spec: each names the reason and `plugin
    push`, and writes nothing. `inspect` and `gate --against`, which fetch no image, read
    a local path of remote code as they read any other. `plugin smoke` of remote code
    pushes its throwaway artifact to a repository that the author names, in a form that
    the S2b part of ADR-061 fixes. Two written lines are narrowed for one kind of
    artifact: decision 1 and `07:1864` gain "install and verify of remote code take a
    registry spec", and `07:1583` gains "and, for `remote`, a repository" beside the
    container runtime. This settles the last point of decision 25 and the local-path
    spec of decision 31.

43. **The directory of an instance has the mode 0755 and its files the mode 0644** (Q9
    (a)), as a stated exception of decision 14. Inside the container the bind of
    `remote/instances/<plugin id>/` is readable to whatever user the unit names, under
    every user mapping that decision 14 admits, and install needs to know nothing of the
    runtime. On the host the guard is not the mode of the key: it is the three
    directories of mode 0700 above it, which `aiopsctl` checks and sets at every install
    of remote code and every `plugin start` (decision 30). Every other file of the home
    is guarded by its own mode 0600 as well; this one is not. The cost stands as the
    option states it: a copy that keeps the modes and lands outside a closed directory,
    as an archive, a backup of `remote/` or `cp -a`, exposes the key to every user who
    reads the copy, and so does whatever opens the three directories between two
    commands of `aiopsctl`. The user of a unit stays the pair `65532:65532` of decision
    30, and its second number is not the group of the site user. ADR-041 takes this
    answer for the directory of an instance (decision 40), and row 10 of decision 39 is
    run under it. Note of 2026-11-28, after the runs of that date: the modes and the
    guard hold under rootless Podman and under SELinux enforcing once the bind carries
    a label. Under rootless Podman with `--userns=keep-id` the runtime adds the site
    user's group to the instance, which is question Q22 of the section "Runs after the
    answers of 2026-11-28"; the label is its questions Q20 and Q21. Note of 2026-11-28
    (the second set of the owner's answers of that date, to questions Q21 and Q22;
    decisions 57 and 58): on a host with SELinux the files of the home carry a label
    that every container of the host may read, so SELinux adds no separation between
    instances or between an instance and the kernel's key, and the guard is the closed
    directories and the mount namespace, as on a host without SELinux. The sentence on
    the second number of the unit's pair stands as written. The unit names no group of
    the host; a runtime that keeps the user adds the site user's group, and that group
    reaches no file through the one bind.

44. **At S2b a unit's instance is reached by a kernel container only** (Q10 (a)), on the
    compose target and on the systemd target alike: the systemd unit of ADR-063 decision
    50 is built and run, and what dials its instance is a kernel container that `plugin
    start` attached (decision 33). For a kernel on the host `plugin start` does what
    decision 33 says where it finds no kernel container, and says that a kernel on the
    host does not reach the network of a unit. The host form is an addition to this ADR,
    due with `deploy/compose` at S7 (ADR-063, Context) and before the first community
    release, with a mechanism shown on a pinned runtime to keep point 2 of decision 32:
    the host dials the instance, and the instance reaches no listener of the host. This
    defers part of a written view. Every line that draws or words the host form gains
    "for a kernel that runs as a container; for a kernel on the host from S7": `02:295`,
    `02:313`, `02:336`, `07:1854` and `08:1293`. This settles decision 34.
    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D13 of
    the plan of group 3 of ADR-063 decision 30): `plugin start` says it in the line that
    it prints where no kernel container of the home runs, which gains the clause `a
    kernel that runs on the host does not reach the network of a unit` (ADR-061
    decision 45, its note of this date).

45. **`plugin start` detaches the kernel container from the no-network mode, once, and
    then attaches it to the network of the instance** (Q11 (a), on its condition).
    ADR-063 decision 27 and the container form of decision 15 stand as written: the
    container starts with no network, and from the first `plugin start` its only
    networks are those of instances. The condition: row 6 of decision 39 is run on the
    pinned runtime before `plugin start` merges. If the run fails, option (b) of Q11 is
    the other way, and the owner is asked again with the two lines it changes, ADR-063
    decision 27 and decision 15 (ADR-063 decision 33). This settles step 4 of `plugin
    start` in decision 33. Note of 2026-11-27: row 6 was run on that date on Docker
    Engine 29.10.0 and holds, so the condition is met, Q11 stays (a) and the owner is not
    asked again. What the run shows of the resolver after the first attach is question
    Q17. Note of 2026-11-28, after the run of decision 59: row 6 was run on Podman 6.1.3,
    rootful and rootless, and does not hold there (row P2-ATTACH). On Docker the
    condition stays met. For a unit on Podman the owner is asked again, as this decision
    says, with option (b) of Q11 among the options: question Q30. Note of 2026-11-29 (the
    owner answers of that date, to question Q30; decision 69): on Podman option (b) of
    Q11 is taken. The kernel container starts on an internal network that holds it
    alone, and `plugin start` connects it to the network of each instance with no
    restart (row P2-ATTACH (a)). On Docker this decision stands.
    Amended 2026-12-19 (S3, group 1; ADR-064 decision 36): on both runtimes the
    kernel container starts on the store network of decision 15's note of that date,
    and `plugin start` connects it to an instance's network with no detach. The
    one-detach step on Docker is superseded; the addition of that date records the
    state.

46. **The name of a unit is one derived form for every id** (Q12 (b)): `remote-plugin-`,
    then `<owner>--<name>` cut to its first 32 bytes with any hyphen at its end removed,
    then `-` and the first 16 hexadecimal digits of the SHA-256 of the plugin id; at
    most 63 bytes. Every id that the grammar admits installs, and no bound on the ids of
    remote code enters `00:657` or the S2b part of ADR-048. The name is a function of
    the id alone, an operator reads the start of the id in it, and install refuses an id
    whose unit name another installed id of the site already has, so two ids never share
    a unit. No written line changes. This settles the unit name of decision 31.

47. **`index.json` names the plugin image, and `plugin push` tags it** (Q13 (a)).
    `index.json` names the image manifest beside the artifact's manifest, with
    `org.opencontainers.image.ref.name` set to `image-` and the 64 hexadecimal digits of
    its digest, and `plugin push` pushes the image under that tag. A tool that copies a
    layout or a repository by its index or its tags then copies the image with the
    artifact, and a registry that collects untagged manifests keeps it. The rule of
    decision 1 stands as the code reads it: exactly one manifest of the `artifactType`
    `application/vnd.aiops.plugin.v1`. No unit and no command of `aiopsctl` reads the
    tag: a unit names the image by digest (ADR-063 decision 25). This settles the points
    that decisions 24, 25 and 31 leave to Q13.

48. **This part stays proposed until each row of decision 39 has a recorded result** (Q14
    (a)). The programs are pinned, each row is run once in an isolated environment, and
    the table of decision 39 gains the version and the result. A row that fails is
    settled, by its last column or by a question, before the owner accepts. The
    recommendations of Q8, Q10 and Q11, which decisions 42, 44 and 45 record as
    answered, are then read against results.

**Edits made with this record.** The commit that records the answers makes the edits
that the chosen options name, and no line of `00` among them: the two dated notes in
this file, at decision 1 (decision 42) and at decision 14 (decision 43); `07:1583` and
`07:1864` (decision 42); and `02:295`, `02:313`, `02:336`, `07:1854` and `08:1293`
(decision 44). Lines that restate an edited one are edited with it: the spec forms of
`02:205`, of `01:222` and `01:306` (`01` is the file of `docs/architecture/` with that
number, at the same commit) and of plugin record §11, which restate `07:1864`; what
smoke needs in the row `Smoke` of `07:1537` and in plugin record §14, which restate
`07:1583`; and the start of a remote instance per target in plugin record §11, which
restates `08:1293`. `00:305` and `01:279` name the container runtime as the condition
on which smoke is run and do not list what smoke needs, so they stand. The figure of
`02` §4.2 is not redrawn: its dashed dial to a unit names no form of the kernel. An
option the owner did not choose edits nothing.

Left to later commits, each named:

- the commit that marks this part accepted, once each row of decision 39 has a recorded
  result (decision 48): every edit of the section "Edits on acceptance of the S2b part"
  that no chosen option names. In this file those are the dated notes at decisions 1
  (the layer of decision 23, and decision 47), 2, 10, 11, 13 and 15, and at decision 14
  the closed directories of decision 30. Elsewhere they are `07:1850`, `07:1865` and
  `08:393`; in `07:1854`, `08:1293` and `02:313` the paths under `remote/units/`, the
  name `sidecars.json`, root's copy of the systemd unit and `plugin start` on the
  systemd target; `08:432` and `02:316`; and the row of ADR-047 in the ADR table of
  `08` §3;
- the commits that record the runs of decision 39: the version and the result of each
  row in its table, and for row 6 the condition of decision 45;
- the commits that record the owner's answers on ADR-041, ADR-048, ADR-020 and ADR-061:
  what decision 40 asks of each, in the text of that ADR. As proposed on 2026-11-27,
  four of those texts differ from the answers above, and this record edits none of
  them:
  - ADR-041 decision 24 and option (a) of its question Q5, which it recommends, give
    the instance's directory the mode 0750, its files the mode 0640 and the unit the
    site user's group. That is option (b) of Q9 here, and decision 43 records (a), the
    modes 0755 and 0644 with no group of the host. Decision 40 has ADR-041 take the
    answer to Q9, and ADR-041 has this part take the modes of its decision 24. Where
    the answer recorded on ADR-041 differs from decision 43, the owner is asked which
    holds before either part is accepted;
  - the S2b part of ADR-020 has `plugin verify` read the image of a local-path spec
    from the layout, and decision 42 has the command refuse such a spec of remote code;
  - the S2b part of ADR-061 has `plugin smoke` of remote code pack and install on a
    throwaway home, with no registry, and lists as open what `plugin verify` of remote
    code does with a local-path spec; decision 42 gives smoke a repository, whose form
    that part fixes;
  - the S2b part of ADR-048 asks this part for a unit name that is an injective
    function of the id. The name of decision 46 is a function of the id that two ids
    can share, and install refuses the second of them;
- the commit that builds the clause in the one gate text (ADR-060 decision 16): `08:506`,
  as the section "Edits on acceptance of the S2b part" says.

### Runs of decision 39, recorded 2026-11-27

Note of 2026-11-27. Each row of decision 39 was run once on that date, as a throwaway
run on the tree of commit `3dc2c41`. The runs committed nothing, and every container,
network, image and file that they made was removed. The table of decision 39 holds the
version and the result of each row; this section holds the commands, what was observed
and what the results touch. All ten rows hold, and no row is listed as not run.

**The part stays proposed for two points only**, questions Q15 and Q16 below. Q15 is
the one that the record of the owner's answers already leaves to the owner: decision 43
and the answer recorded on ADR-041 give the directory of an instance different modes.
Q16 comes from row 7: as decision 33 orders the steps, an instance can start on a
network that is not the network of decision 32. Questions Q17 and Q18 are smaller
points of the runs and block `plugin start`, not the part. Decisions 42 and 44 to 47
stand as the owner gave them, and the condition of decision 45 is met: row 6 holds, so
Q11 stays (a), and ADR-063 decision 27 and decision 15 stand as written.

#### Versions and stand-ins

- The client and the engine of `docker` 29.10.0, with containerd v2.4.2 and runc 1.5.3,
  on the containerd image store with the overlay snapshotter; the build plugin v0.39.1
  on the default builder, whose driver is `docker`, with BuildKit v0.35.0; Compose
  v5.8.0; systemd 259. These are the versions that the first table of decision 39
  read. The host is Ubuntu 26.04.1 on Linux 7.0.0-43, linux/amd64, with AppArmor and
  without SELinux, and its engine is rootful with no remapped user namespace.
- The registry is the one that the project pins,
  `registry:3.1.2@sha256:82f6ff4a7f982960c8aa51617fea3aabc485df6e55cce80d22deb1de36f1bc3c`.
  The base image of the plugin image is
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`.
- Rows 4, 5, 6 and 8 were run twice: on the engine of the host with its default
  settings, and on a nested engine,
  `docker:29.10.0-dind@sha256:4bbc7223f81db790097c6dea42fb93e05b8fead4f0431fbe6ccaba6e8473201c`,
  started with the flags of the S2a exit, `--bridge none --iptables=false
  --ip6tables=false --userland-proxy=false`. The two agree. The settings of the clean
  machine of the S2b exit are not in the repository yet.
- Stand-ins. The instance is a small Python listener on port 7443, and the kernel is
  one static Go process (`go1.26.8`) as the first process of a container in the S2a
  form: `--network none`, the user of the site, the home bound read-only and `run/`
  read-write. The compose fragment, the systemd unit and the push are renderings of
  decisions 24 and 30 to 32 made for the runs, since the repository holds no template
  and no `plugin push` of remote code yet. The names of the credential files are
  stand-ins too: ADR-041 fixes them.
- Limits. Row 9 ran systemd as the first process of an unprivileged container that
  held the client of `docker` and the socket of the host's engine. It is not a host
  whose service manager is systemd, and root there is the root of that container. Not
  run: a rootless runtime or one with a remapped user namespace; an image store other
  than the containerd one; SELinux.

#### Commands and what was observed

| # | Command | Observed |
|---|---|---|
| 1 | `docker buildx build --platform linux/amd64 --provenance=false -f ctx/Containerfile --output type=oci,dest=a.tar ctx`, then `index.json` of the layout. Contrasts: the same build with no `--provenance` flag, and with `--provenance=true` | `index.json` named one descriptor of the media type `application/vnd.oci.image.manifest.v1+json`, for linux/amd64, and no index. Its blob is 1244 bytes and hashes to its digest, `sha256:ad0139412b40d065427b7e686edd35e2b599357a8c7537e50d7f4b1cb173d86b`. The build made no image and no tag in the store. With no `--provenance` flag this builder exported the same one manifest with no attestation, so the default that the row quotes from the documentation was not added here. With `--provenance=true` it exported an index of the image manifest and an attestation manifest, the case that `plugin pack` refuses |
| 2 | Each blob of the layout was uploaded and the bytes of the manifest were `PUT` to `/v2/<repository>/manifests/sha256:ad01...` of the registry, then read back with `GET`. Then `docker pull <registry>/<repository>@sha256:ad01...` and `docker run -d ... <registry>/<repository>@sha256:ad01...`, and a second image run with no pull before it | The `PUT` answered 201 and the `GET` 200, both with `Docker-Content-Digest: sha256:ad0139412b40...`. The served body was the 1244 bytes of the layout, with that hash. `docker pull` printed that digest, and `docker image inspect` gave it as the id and in `RepoDigests`. Both containers ran from their reference by digest, and the nested engine pulled and ran the image by digest as well. The push was a script of the run and not `plugin push` |
| 3 | `docker inspect <unit> --format '{{.Config.Image}} {{.Image}}'` and `docker ps --no-trunc`. Extra: a tag of the same image, and a container created from the tag | For the containers made by `docker run`, by Compose and by the systemd unit, `Config.Image` was the reference by digest and `Image` the manifest digest, and `docker ps` showed the same reference. The container made from a tag reported the tag in `Config.Image` and the manifest digest in `Image`. `Config.Image` is the string that the creator passed; `Image` is the manifest digest on the containerd image store |
| 4 | `docker network create --internal --ipv6=false -o com.docker.network.bridge.gateway_mode_ipv4=isolated -o com.docker.network.bridge.gateway_mode_ipv6=isolated <unit>`; `docker run -d --name <unit> --network <unit> --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=<home>/remote/instances/<id>,dst=/aiops/identity,readonly <reference>`; then TCP dials from inside the instance, with a listener on every address of the host | The network reported `Internal=true`, a subnet and no gateway. The bridge of the host held no IPv4 address, only an IPv6 link-local address, which `docker network inspect` does not report. Inside the instance the one route was its own subnet with no gateway, and IPv6 was off on its interface. From inside: its own name on port 7443 connected; the default bridge of the host, the address of the host on its local network and on its overlay network, the registry, the other instance on port 7443, a public address on port 443 and the link-local address of the bridge all failed with `Network is unreachable`. Controls: the same dials connected from a container on a network that is not internal, and the host reached its own listener on the link-local address. Contrast: on an internal network in the default gateway mode the bridge held the gateway address of the network and the instance connected to the listener of the host there, as the row read in the source |
| 5 | From inside the instance, `getaddrinfo` and a raw `A` query to the name server of `/etc/resolv.conf`, for its own name, the other unit, the registry container, two public names and `host.docker.internal` | `resolv.conf` named the resolver of the runtime. The instance's own unit name answered with its address. Every other name answered `SERVFAIL` with no answer. Once the kernel container had joined, its name resolved from the instance, as a member. Control: on a network of the same daemon that is not internal a public name resolved. The kernel container, whose only networks are internal, got `SERVFAIL` for a public name too |
| 6 | `docker run -d --name K --network none ...`; `docker network connect <unit> K`; `docker network disconnect none K`; `docker network connect <unit> K`; `docker inspect K`; `docker logs K`. Extras: a second network, the stop steps of decision 37, an attach from no network at all, `docker restart K` | The connect in the no-network mode failed with the message that the row quotes. The disconnect from `none` succeeded and left no network. The connect then succeeded with no restart: the same process, the same start time, a restart count of 0. The process that booted before the attach resolved the unit name and read the instance's line on port 7443. Two limits. Started in the no-network mode, the kernel container's `resolv.conf` named the upstream of the host; the attach rewrote it to the resolver of the runtime, and the running Go process took 2.6 s to use it, while a later attach of a second network resolved in under 1 s. And `HostConfig.NetworkMode` still read `none` afterwards: `NetworkSettings.Networks` alone shows the networks. Extras: the kernel on two networks of instances dialled both and reached nothing else, and the first instance could not reach the second through it; removing a network with the kernel attached failed with `has active endpoints`, and succeeded after the disconnect; after `docker restart` the container kept the network of the instance |
| 7 | `docker compose -f <home>/remote/units/<id>/compose.yaml config -q`; `up -d` a first time, again unchanged, after a change of the image digest and after `docker stop`, each with a kernel container attached; `down`; `up -d` after `docker run` of a container of the unit name; `up -d` after `docker network create` of the unit name, isolated and then plain | The fragment: a top-level name; one service with `container_name`, the image by digest, `user: "65532:65532"`, `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]` and one read-only bind with `create_host_path: false`; one network with its name, the driver `bridge`, `internal: true`, `enable_ipv6: false` and the two options of the gateway mode; no restart policy and no port. The four hold. The container had every key of the fragment. A second run printed `Running`, with the same container. A changed digest printed `Recreate`: a new container on the same network, which the kernel process dialled, and the kernel container kept its process and its attachment throughout. Not created by Compose: with a container of the unit name, running or stopped, `up` failed with `Conflict. The container name ... is already in use` and left it untouched; with a network of the unit name, `up` printed a warning, `exists but was not created by compose`, used it and exited 0. On a plain network of that name, not internal, the instance started on it, connected to a public address and resolved a public name. Other: a stopped container that the fragment made is started again as the same container, not replaced; `down` with the kernel attached removed the container and left the network (`Resource is still in use`, exit 0); Compose adds the service name as a second name on the network; the bind is reported under `Mounts`, and `HostConfig.Binds` is null |
| 8 | `docker info --format '{{json .SecurityOptions}}'`; `docker inspect <unit> --format '{{.State.Pid}}'`; `Uid` of `/proc/<pid>/status` and `/proc/<pid>/uid_map`; `docker top <unit>` and `docker top <unit> -eo uid,gid,pid,args` | The security options listed AppArmor, seccomp and the cgroup namespace, with no rootless and no user namespace entry. `/proc/<pid>/status` of the first process showed the user and the group 65532, no effective capability and `NoNewPrivs` 1, and the `uid_map` was the identity. `docker top` showed the user 65532. On the nested engine, whose host has the `ps` of busybox, `docker top <unit> -eo uid` failed: `docker top` runs the `ps` of the host |
| 9 | `install -o root -g root -m 0644 <home>/remote/units/<id>/<unit>.service <the unit directory of the service manager>`; `systemctl daemon-reload`; `systemctl enable --now <unit>.service`; `docker inspect`; then `docker stop -t 5 <unit>`, `docker network disconnect <unit> K`, `docker network rm <unit>`, and `systemctl show` 20 s later | The unit file: `ExecStartPre=-docker network create` with the options of row 4, `ExecStart=docker run --rm` with the flags of the template and the image by digest, `ExecStop=docker stop`, no `Restart=`, `WantedBy=multi-user.target`. `enable --now` exited 0, and the unit was active and enabled with `Restart=no`. It created the network, internal with both isolated options and no gateway, and ran the container with the manifest digest, the user 65532:65532, every capability dropped, no privilege gain and the one read-only bind. The instance read its key and reached nothing outside, and the kernel container attached and dialled it. After `docker stop` the unit was `failed` (exit status 137: the stand-in ignores the termination signal), and 20 s later it was unchanged: no restart, no container, no network. Extras: `systemctl start` made the network and the container again; a start while the network existed worked, because the unit ignores a failed network create; `systemctl stop` left the network in place |
| 10 | The home of mode 0700; `remote/`, `remote/instances/` and `remote/instances/<owner>/` of mode 0700; the directory of the instance of mode 0755 with files of mode 0644, bound read-only at `/aiops/identity`; reads and writes from inside the instance as `65532:65532` with every capability dropped. Contrasts: the whole home bound into a container of the same user; the directory of mode 0700 with a file of mode 0600; the directory of mode 0755 with a file of mode 0600 | The instance listed `/aiops/identity` and read the key and the two certificates. A write failed with `Read-only file system`. No path of the home existed in the container, and its one bind was the directory of the instance, read-only. The daemon made the bind although the three directories above are of mode 0700. With the whole home bound, the user 65532 got `Permission denied` on the home, on the key through the closed directories and on `plugins.lock`. Contrasts: decision 14 to the letter, 0700 and 0600, gave `Permission denied` on the directory and on the key; 0755 with a key of mode 0600 listed the directory and gave `Permission denied` on the key. The same read worked on the nested engine and from the container that the systemd unit started |

#### What the results touch

- **Q11 stays (a).** Row 6 holds on Docker Engine 29.10.0, on the engine of the host
  and on a nested engine with the flags of the S2a exit. The condition of decision 45
  is met, and option (b) is not needed.
- **Decision 33, the order of steps 2 and 3, with decisions 31 and 36** (row 7).
  Compose uses a network of the unit name that it did not create, with a warning and
  exit 0, and on a plain network of that name the instance had a route out. As written,
  the fragment runs before the network is checked, so third-party code would run with a
  route out until the check stops it, against ADR-063 decision 24. The systemd unit of
  decision 31 has the same gap: it creates the network where it is absent, checks
  nothing of one that exists, and starts the instance before any `plugin start`.
  Question Q16.
- **Decision 43** (row 10) holds on rootful Docker, and so do the modes of ADR-041
  decision 24 there (the third run of ADR-041 decision 38). Question Q15.
- **Decision 33 with `plugin enable`** (row 6). After the first attach of a kernel
  container that started in the no-network mode, the running process kept its old
  resolver for 2.6 s. A `plugin enable` that follows `plugin start` at once can
  therefore fail its dial, and step C4 of the exit follows step C3. Question Q17.
- **Decision 33, step 2** (row 7). A stopped container that the fragment made is
  started again as the same container, where the step says "replaced". Question Q18.
- **What the part `Unit` reads** (decisions 33, 36 and 38; rows 3, 6, 7 and 8). These
  are readings of the runtime and change no decision; the code of `Unit` takes them.
  The networks of a container are read from `NetworkSettings.Networks`, since
  `HostConfig.NetworkMode` keeps `none`. The image is read from `Image`, the manifest
  digest, since `Config.Image` is the creator's string. A bind is read from `Mounts`.
  The user as the host sees it is read from the process id of the container and
  `/proc/<pid>/status`, since `docker top` depends on the `ps` of the host.
- **Decisions 32 and 36, "the host holds no address"** (row 4). In the gateway mode
  `isolated` the bridge has no IPv4 address and the network reports no gateway, and the
  bridge still carries an IPv6 link-local address that the runtime does not report and
  the instance cannot reach. Points 1 and 2 of decision 32 hold. The check of decision
  36 reads what the runtime reports: no gateway, and the gateway mode `isolated`.
- **Row 1.** On the default builder a build with no `--provenance` flag exported one
  manifest with no attestation. Decision 24 does not change: `plugin pack` asks for no
  attestation and refuses an index.
- **Decision 37 needs no change.** `docker compose down` with the kernel container
  attached leaves the network behind, so the three steps through the runtime are the
  way to stop. A unit stopped that way ends `failed` in the service manager, which
  `disable` and `remove` may say to the operator.
- **The programs are not pinned by the project yet.** The rows ran at the versions that
  the first table of decision 39 read. Each program still gets its register entry and
  its row of the licence record in the commit that first uses it (decision 39).

#### The run of 2026-12-14 on the exit's daemon image

The earlier nested engine came in a `dind` image. This run tested the smaller
environment of ADR-063 decision 27 on Ubuntu 26.04.1, Linux 7.0.0-48-generic,
linux/amd64. Two static Go listeners stood for instances, and a Go process
started without a network stood for the kernel. The host of the listeners
below is the nested engine's network namespace, not the developer's machine.

Four invocations were made, each with a fresh scratch directory and a fresh label.
Every one removed all 17 outer objects that it created: seven containers, four
networks, three volumes and three images. Each ledger ends with `closed` and an empty
error list, and each invocation deleted its scratch directory. Nothing without the
run's label was stopped, removed or reconfigured; the shared outer engine was not
stopped or reconfigured.

**Versions.** The outer client and engine were Docker 29.10.2. The static
archive `docker-29.10.0.tgz` matched `DOCKER_SHA256`. Its client used a private
socket for each nested engine: `dockerd` 29.10.0, containerd v2.4.2, runc 1.5.3
and the overlayfs driver. The build used buildx v0.39.1 on the `docker` driver.
The client reported Compose v5.8.1; the run did not exercise Compose.
The daemon image holds `bin/dockerd`, `bin/containerd`,
`bin/containerd-shim-runc-v2`, `bin/runc` and `/exitnet` and nothing else; the
resolver inputs of decision 32 are bound read-only into it and are not part of it. The
base image is `docker.io/library/python` at
`sha256:4a68d3169325c47e1bafbb86425220f03fbdff6f079a419e8d39407183288217`, the
linux/amd64 manifest.

**The registry fixture.** The mirror was served by a small local program that held
exactly one manifest, one config and four layer blobs, checked by digest at start, and
that ran read-only and listened on no port of the host. It served only those six
blobs. It is not the Distribution registry: this run proves the mirror mechanism and
the digest-addressed requests, not Distribution's own serving. The registry of
decision 4 is pulled in CI only, and the full exit run follows in E5. The outer
networks of the fixture and daemon were internal and published no port.

**The diagnostic runs.** Run 01 was made at `e1adb4ba`, before the tool was recorded.
The resolver started for neither instance (`iptables not found`), so row 5's
positive control failed. The next three runs used `20e8a3b7` and the read-only
files of licence record 11.4. Run 02 expected `SERVFAIL` for a single-label
name, where the resolver returned `NOERROR` with no answer. That is
a defect of the check, not a network finding: zero answers is not an address. The
check now accepts `NOERROR` with no answer for a single label and still requires a DNS
message with an answer count of zero. In run 03 a host control reported
`cannot assign requested address`. Run 04 waited for that link-local address
to answer before testing isolation. Only run 04 completed all four rows.

**The commands and what was observed.** The tables name the program and the shape of
each command, not the addresses the run printed.

| # | Command | Observed |
|---|---|---|
| 4 | `docker network create --internal --ipv6=false` with both gateway modes `isolated`; `docker run` of the listener as 65532:65532 with all capabilities dropped; read the routes and dial from each instance | No gateway or IPv4 address on either bridge. Each instance had one IPv4 route to its own subnet and no IPv6 path. Its own name on port 7443 connected. Dials to the registry, the other instance and the host listener on its environment address and the bridge's IPv6 link-local address all gave `network is unreachable`. The host controls connected on both addresses. |
| 5 | From inside the instance, an `A` and an `AAAA` query on the raw wire and a Go lookup, for its own name, the other unit, the registry and a name with a dot outside the network | The runtime's resolver answered the instance's own name with its address. Every outside name got one DNS message per query type with an answer count of zero: `SERVFAIL` for the dotted name and `NOERROR` with no answer for the single-label names, and the Go lookup was negative in every case (`nxdomain` or `servfail`). No name outside the network got an address. Point 3 holds. |
| 6 | A kernel container started with `--network none`; a connect while it was in that mode; a disconnect from `none`; a connect to the instance; then the container's id, start time, pid and restart count, its logs, and the resolver it uses | The connect in the no-network mode was refused with the message that decision 39 quotes. The detach succeeded, and the later attach started nothing again: the id, start time, pid and restart count 0 were unchanged. The running process resolved the unit name and dialled port 7443 about 5.0 s after the first attach, and its resolver was then the runtime's. It joined a second instance's network, both memberships were exact, and neither instance reached the other. Row 6 holds. |
| 8 | `docker info` security options; the first process of the instance found through its namespace id on the outer daemon; the uid, gid, capability and no-new-privileges fields of `/proc/<pid>/status`; its uid map | The security options listed seccomp and the cgroup namespace, with no rootless and no user namespace. The first process had the user and group 65532, no effective capability, `NoNewPrivs` 1, and an identity uid map. Row 8 holds. |

**The build and the mirror.** Each author engine started with an empty image
store and build cache, `--registry-mirror=http://<registry>` and
`--insecure-registry=<registry>`. `docker buildx build --platform linux/amd64
--provenance=false -f Containerfile --output type=oci,tar=false,dest=<out> <context>`
used the template's `FROM` line unchanged and one offline `RUN` step that
checked the interpreter version. Both author daemons requested the
same six blobs from the fixture and got them, each with a 200 at its exact digest
path: the manifest (1746 bytes), its config (5664 bytes), and the four layers (248,
1290225, 12122319 and 29842182 bytes). The first author, with S2a's flags, resolved
the `FROM` by digest through the mirror and then stopped at the `RUN` step with
`network bridge not found`. A fresh author of the same image with only `--bridge none`
removed, the packet filter and the userland proxy still off and the mirror flags
unchanged, built the same file: its `RUN` step printed `python 3.12.16` and exported
one OCI image manifest,
`sha256:72f23930244b5d22e60b75be6b3bfe831edb291bbfd5af0f2f39515b18de27fb`,
with five layers. The first four diff ids matched the pinned base image.

**Limits.** Only the fixture's endpoints and names were used as test targets.
No public dial, other image store, rootless or remapped runtime, SELinux,
Compose behaviour, real credential bind or release artifact was tested here.

#### Questions for the owner after the runs

Each question gives its options, the recommended one, and why.

**Q15. Which modes does the directory of an instance have?** Decision 43 (Q9 (a)): the
directory of mode 0755, its files of mode 0644, the unit's user `65532:65532` and no
group of the host. ADR-041 decision 44 (its Q5 (a)), recorded on the same date: the
directory of mode 0750, its files of mode 0640, and the site user's group as the only
group of the instance, which is option (b) of Q9. Decision 40 has ADR-041 take the
answer to Q9, and ADR-041 has this part take its decision 24. Row 10 holds under the
first and the third run of ADR-041 decision 38 under the second, both on rootful Docker
alone. The question is the same as question Q18 of ADR-041, and one answer settles
both.
- (a) Decision 43 holds, and ADR-041 decisions 24 and 44 are revised to it.
- (b) ADR-041 decision 44 holds. Decision 43, the note at decision 14 and the user of
  decision 30 are revised: the second number of the unit's user is the group of the
  site user. By the text of Q9 it does not hold under a rootless runtime, which was not
  run.
- Recommended: (a), for the reasons of Q9: it needs nothing of the user mapping, gives
  third-party code no group of the host, and its guard, the three closed directories,
  is checked by the commands that write and use the key. Its cost stands as decision 43
  states it. Needed before the unit and `plugin install` of remote code merge, and
  before this part or ADR-041 is accepted.
- **Answered 2026-11-28: (a)**, decision 49.

**Q16. When is a network of the unit name that already exists checked?** Decision 33
runs the fragment in step 2 and makes the checks of decision 36 in step 3, and decision
31 has the systemd unit create the network "where it is absent". Row 7 and row 9: on
both targets a network of the unit name that something else made is used as it is.
- (a) The check comes first, on both targets. `plugin start` reads a network of the
  unit name before it runs the fragment and refuses, with the point named, one that
  fails the network checks of decision 36; with none, the fragment creates it and the
  checks follow as written. The systemd unit checks the same two settings of a network
  that it finds before it runs the container, and fails to start on one that does not
  have them. It edits steps 2 and 3 of decision 33, the systemd bullet of decision 31,
  decision 36 and one case of decision 41. That the unit can make this check in the
  service manager was not run, and is shown in the systemd job.
- (b) Neither template creates the network. The fragment names it as an external
  network, `plugin start` creates it through `Unit` after it has shown that none of
  that name exists, and the systemd unit starts only on a network that `plugin start`
  made. This changes "created by the unit" of decision 32 and the first start of a
  systemd unit in decision 33 and `08:1293`, which then needs `plugin start` before
  `systemctl enable --now`.
- (c) The order stands as written. An instance can then run with a route out between
  its start and the check, and on the systemd target until the first `plugin start`.
  This weakens ADR-063 decision 24 and needs the owner's word (ADR-063 decision 33).
- Recommended: (a). It closes the gap on both targets, keeps the network a thing of the
  unit and keeps the flow of `08:1293`. Needed before this part is accepted and before
  `plugin start` and the templates merge.
- **Answered 2026-11-28: (a)**, decision 50.

**Q17. What follows the first attach of the kernel container?** Row 6: for 2.6 s after
the first attach from the no-network mode the running kernel process still asked its
old resolver, so the dial that a `plugin enable` causes at once can fail. The bound of
that lag was read in no source.
- (a) Nothing in the product changes. The text of `plugin start` says that the first
  `plugin enable` after the first start may be refused once, and the exit waits between
  steps C3 and C4.
- (b) After an attach that takes the kernel container out of the no-network mode,
  `plugin start` waits before it returns, for a bound that is read in the source of the
  Go resolver before the code is written. Later attaches do not wait.
- (c) Option (b) of Q11: the kernel container starts on an internal network of its own,
  and its resolver is the runtime's from the start. This changes ADR-063 decision 27
  and decision 15.
- Recommended: (b). The command that `plugin enable` prints is then true the first time
  it is followed, and no written line changes. Needed before `plugin start` merges; it
  is the S2b part of ADR-061 that words the command.
- **Answered 2026-11-28: (b)**, decision 51.

**Q18. Is a stopped container that the fragment made started again or replaced?**
Decision 33, step 2: "One that is stopped or differs is replaced by the run of the
fragment when the fragment made it". Row 7: Compose starts a stopped container of an
unchanged fragment again as the same container.
- (a) The step says "started again or replaced": a stopped container of an unchanged
  fragment is started again, and the checks of decision 36 are made on it as on any
  other.
- (b) `plugin start` forces a new container at every start of a stopped one.
- Recommended: (a). The checks of decision 36 hold the container to the rendered unit
  either way, and (a) is what the runtime does. Needed before `plugin start` merges.
- **Answered 2026-11-28: (a)**, decision 52.

**Also taken by the revision of this part,** from answers that the owner gave on other
ADRs on 2026-11-27, and no question here:
- the endpoint table of decision 29 gains the attempt value of a line, and `plugin
  enable` as its writer (ADR-041 decision 42);
- the text that carries the rule on when `sidecars-static` reads the table again is
  question Q18 of the S2b part of ADR-061, whose recommended option is decision 29;
- the table of decision 28 names `plugin start` as the command that makes a new pair
  and writes the pin after a revocation (ADR-041 decision 50), and the command that
  renews the kernel's pair when the S2b part of ADR-061 has named it (ADR-041 decision
  43).

Note of 2026-11-28: decision 53 takes the first two. The third stays with the commit
that marks this part accepted, with the other writers of the table of decision 28.

Note of 2026-11-28, after the second set of the owner's answers of that date: decision
60 takes the third, since the S2b part of ADR-061 has named the command that renews the
kernel's pair.

#### Edits made with this record, and left

Made: the status of this part; the two columns and a note in the table of decision 39;
a note at decision 45; and this section. The row of ADR-047 in the ADR table of `08` §3
names the S2b part as open with the owner. The edits of the section "Edits on acceptance
of the S2b part" that no chosen option names are not made: they stay with the commit
that marks the part accepted, after the answers to Q15 and Q16.

### Owner answers of 2026-11-28

The project owner answered the four questions of the section "Questions for the owner
after the runs" on 2026-11-28, each with its recommended option: (a) for Q15, Q16 and
Q18, and (b) for Q17. On the same date the owner answered question Q18 of the S2b part
of ADR-061 with its option (a): this part carries, in its decision 29, the rule on when
`sidecars-static` reads the endpoint table again. Decisions 49 to 52 each name the
question they answer, and decision 53 writes what that fifth answer puts into decision
29. This record does not mark the part accepted, and it holds the result of no run.

49. **The directory of an instance keeps the modes of decision 43** (Q15 (a)). Decision
    43 holds as the owner gave it on 2026-11-27: the directory `remote/instances/<plugin
    id>/` has the mode 0755 and its files the mode 0644, the user of a unit is the pair
    `65532:65532`, the instance holds no group of the host, and the guard on the host is
    the three directories of mode 0700 above it, which `aiopsctl` checks and sets
    (decision 30). The answer is one with the owner's answer to question Q18 of ADR-041,
    option (a): ADR-041 decisions 24 and 44, which gave the directory the mode 0750, its
    files the mode 0640 and the instance the site user's group, are revised to decision
    43, in the record of that answer in ADR-041. No line of this part changes: decision
    43, the dated note at decision 14 and the user of decision 30 stand, and the cost
    stands as decision 43 states it. That revision is what decision 40 asks of ADR-041
    on these modes. Row 10 of decision 39 was run under these modes on rootful Docker
    alone. A rootless runtime with the user kept and a host that enforces SELinux are
    rows of the third run of ADR-041 decision 38, and by the owner's answer to question
    Q19 of ADR-041 they are run before that ADR is accepted. Their record is ADR-041's,
    and a row that these modes do not pass comes back to the owner (ADR-041 decision
    53). Note of 2026-11-28, after the runs of that date: both rows were run and the
    modes pass them. The words "the instance holds no group of the host" do not hold
    under rootless Podman with the user kept, and they stand as written until the
    owner answers question Q22 of the section "Runs after the answers of 2026-11-28".
    Note of 2026-11-28 (the owner's answer to question Q22, in the second set of that
    date; decision 58): "the instance holds no group of the host" reads "the unit
    names no group of the host". A runtime that keeps the user adds the site user's
    group to the process of the instance, and that group reaches no file through the
    one bind.

50. **A network of the unit name that already exists is checked before anything runs on
    it, on both targets** (Q16 (a)).
    - **`plugin start`.** Before it runs the fragment, `plugin start` reads a network of
      the unit name as the runtime reports it and refuses, with the network and the
      point named, one that fails a network check of decision 36: a network that is not
      internal, one in which the host holds an address, and one with a member that is
      neither the instance nor the kernel container of this home. That refusal starts
      nothing. With no network of that name the fragment creates it, and the checks of
      step 3 of decision 33 follow as written, as they do on a network that existed and
      passed.
    - **The systemd unit.** Before it runs the container, the unit checks a network of
      the unit name that it finds for the two settings of decision 32: that the network
      is internal, and that its gateway mode is `isolated`. It fails to start on a
      network that does not have them, and it still creates the network where none
      exists. That a unit can make this check in the service manager was not run, and
      the systemd job of ADR-063 decision 50 shows it. The members of the network are
      read by `plugin start`, which the operator runs after `systemctl enable --now`
      (decision 33). Note of 2026-11-28, after the runs of that date: the check was
      run in a unit of a system's service manager and holds (rows N-UNIT and N-BAD-NET
      of the section "Runs after the answers of 2026-11-28"). The systemd job still
      proves it on the rendered unit.
    - An instance that `plugin start` or the systemd unit starts is then never on a
      network of the unit name that gives it a route out or an address of the host,
      which ADR-063 decision 24 needs and which the written order did not give (rows 7
      and 9 of decision 39). The network stays a thing of the unit (decision 32), and
      the flow of `08:1293` stands.
    - The answer edits steps 2 and 3 of decision 33, the systemd bullet of decision 31,
      the network check of decision 36 and one case of decision 41. Each gains a dated
      note, and no line of `docs/architecture/` changes.
    - Note of 2026-11-29 (the owner answers of that date, to questions Q29 and Q31;
      decisions 68 and 70). On Podman both checks read, in the place of "one in which
      the host holds an address" and of the gateway mode, the list of decision 68: the
      runtime is rootless with the network backend `netavark`, and the network has the
      driver `bridge`, `internal` true, IPv6 off, the resolver on, one subnet and no
      option. The systemd unit for Podman makes that check in one line before it runs
      the container, as row P4-UNIT ran it, and fails to start on a network that does
      not pass it (row P4-BAD-NET) and on rootful Podman (row P4-ROOTFUL). As on Docker
      it reads no member of the network.

51. **After an attach that takes the kernel container out of the no-network mode,
    `plugin start` waits before it returns** (Q17 (b)). Row 6 of decision 39: for 2.6 s
    after the first attach, the kernel process that started with no network still asked
    its old resolver, so the dial that a `plugin enable` causes at once could fail. After
    an attach that first detached the kernel container from the no-network mode
    (decision 45), `plugin start` therefore waits for a bound and then returns. The
    bound is read in the source of the Go resolver before the code of `plugin start` is
    written. This record holds no value for it: the reading is recorded by a dated note
    at this decision, with the file and the toolchain that were read. An attach of a
    kernel container that already holds a network of an instance does not wait. The
    command that `plugin enable` prints is then true the first time it is followed, and
    step C4 of the exit, which follows step C3, rests on that. No written line changes:
    ADR-063 decision 27, decision 15 and decision 45 stand. What `plugin start` prints
    while it waits is the S2b part of ADR-061's. This adds to step 4 of decision 33.
    Note of 2026-11-28 (the reading, recorded in the section "Runs after the answers of
    2026-11-28", rows G-SRC to G-GRPC): the bound is 5 s.
    - It was read in `net/dnsclient_unix.go` of Go `go1.26.8`, the toolchain that
      `go.mod` names: `tryUpdate` of the resolver's configuration checks `resolv.conf`
      again at most once in 5 s, and only a lookup makes the check. The released
      binary is built with `CGO_ENABLED=0` and always holds that resolver.
    - The 5 s count from the rewrite of `resolv.conf`, which the connect of the
      runtime makes before it returns. So `plugin start` waits a fixed 5 s after the
      connect that takes the kernel container out of the no-network mode has
      returned, and then returns. The lag itself is anywhere from nothing to just
      under 5 s, by when the process last looked a name up; the 2.6 s of row 6 of
      decision 39 is one sample.
    - The hosts file and `nsswitch.conf` have checks of 5 s of their own and do not
      hold the name of an instance.
    - The wait covers the standard resolver. It does not cover a channel of `grpc-go`
      that is already in the backoff of its `dns` resolver, which was read and not
      run. A generation that is submitted after `plugin start` has returned dials
      after the wait and does not meet that case.
    - The value is that of `go1.26.8`.
    - Note of 2026-11-29 (the owner answers of that date, to question Q30; decision 69):
      on Podman the kernel container starts on a network of its own, so no attach takes
      it out of the no-network mode, and this decision as worded makes no wait there.
      Whether `plugin start` waits after the first connect on Podman is decided by a
      run of the Go probe of row G-POLL on Podman before `plugin start` merges, and that
      run is recorded by a dated note here. On Docker this decision stands.
    - Note of 2026-11-29, after the runs of that date (rows PV-R2-POLL, PV-R2-PRIME-IDLE
      and PV-R2-RESOLVER of the section "Runs on Podman after the answers of
      2026-11-29, recorded 2026-11-29"): the run that the note above asks for is made,
      with Podman 6.1.3 and aardvark-dns 2.1.0. In 30 of 30 repeats the first lookup
      that the resolver of Go made after `podman network connect` returned was answered
      at once, and in 12 of 12 polling repeats the unit name resolved before the
      connect returned, since the resolver of the kernel container's own network
      answers it. By the answer to Q30, option (a), that run decides the point: on
      Podman under decision 69, `plugin start` returns after the first connect with no
      wait. This decision as worded makes no wait there, and no word of it changes. The
      fixed 5 s stay for the attach on Docker that takes the kernel container out of the
      no-network mode. The bullet on a channel of `grpc-go` above holds on Podman as
      written, and that case was not run there. What `plugin start` prints for the wait
      on each runtime is ADR-061 decision 45's. Question Q33 of that section, which put
      the point to the owner, is withdrawn.
    - Note of 2026-11-30 (the owner answers of that date, to question Q33; decision
      72): the owner answered the withdrawn question with (a), which is the point that
      the note above records from the run. On Podman under decision 69, `plugin start`
      returns after the connect with no wait. The 5 s wait of this decision stays for
      the attach that leaves the no-network mode, which only Docker has. No word of
      this decision changes.

52. **A stopped container that the fragment made is started again or replaced** (Q18
    (a)). Step 2 of decision 33 reads "started again or replaced" where it says
    "replaced". Compose starts a stopped container of an unchanged fragment again as the
    same container (row 7 of decision 39) and replaces one whose fragment changed, and
    `plugin start` forces no new container. The checks of decision 36 are made on a
    container that was started again as on any other, so it is held to the rendered unit
    in its image reference by digest, its user, its one bind and its network either way.
    A container that the fragment did not make is refused as written.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fifth
      review round of group 3, S2b report §4 (au) 2). On the systemd target the service
      manager starts the unit, not Compose, and the `docker run --rm --name` of its unit
      file fails on the name of a container that the fragment made, as a reboot leaves
      the unit of the compose target, once `systemctl start` has returned. There such a
      container, one that carries the project label of the fragment and binds the
      instance of this home, is replaced: `Unit` removes it with `docker rm -f` once the
      file that the service manager loads is the one that install rendered, and then
      starts the unit through the service manager (ADR-061 decision 48). Not chosen: a
      refusal that names the container and the conflict, which leaves to the operator a
      step that this decision gives to `plugin start`.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05, corrected
      2026-12-11 (the sixth and seventh repair rounds of group 3, S2b report §4 (av) 4 and
      (aw) 8). The fragment has a second form on the systemd target, the unit file that
      install renders from it, and its `docker run` writes `--rm`, which the runtime
      reports as `HostConfig.AutoRemove`. What that field admits is this: a stopped
      container of the unit name that binds the instance of this home and carries it is
      removed before the service manager starts the unit, as the container that the
      compose fragment made is. It does not tell a container that the unit file made from
      one that an operator made, since both runtimes admit `docker create --rm` and
      `podman create --rm`, which write it. A stopped container that carries neither that
      field nor the project label of Compose is no container of this fragment, and `Unit`
      refuses it with the difference named, on the systemd target as on the compose
      target, instead of asking the service manager, whose `docker run --name` fails on
      that name and leaves every later start the same. The two forms of the fragment are
      both the fragment's: the sentence above that refuses a container the fragment did
      not make stands. Not chosen: the refusal of every container outside the project
      label of Compose, under which a home whose engine stopped the container of its unit
      could never start it again.

53. **The endpoint table: the attempt value of a line, its writers, and when
    `sidecars-static` reads the file again.** This adds to decision 29. The owner's
    answer to question Q18 of the S2b part of ADR-061, option (a), has decision 29 carry
    the rule on when `sidecars-static` reads the endpoint table again. ADR-041 decision
    42, with its decisions 18 and 39, needs two things of the table: an attempt value in
    each line, and `plugin enable` as a writer.
    - **The line.** An object of `endpoints` has three members: `name` and `address`, as
      decision 29 has them, and `attempt`, a string of 32 lower-case hexadecimal digits
      that its writer takes from the random source of the system. `tableVersion` stays
      1, since no code reads or writes the file yet. The name and the form of `attempt`
      are values that no written line gives: they are proposed here, and the owner
      accepts them with the part. That the value is random is ADR-041 decision 18, and
      it has to be: a `plugin enable` that is rolled back restores the old value, so a
      counter would give the next `plugin enable` the value of the one that was rolled
      back, and the report made against that value would still hold.
    - **What reads the value.** `Endpoint(name)` of the definition `sidecars` returns
      the address and the attempt value of the line, a consumer that got no answer says
      so with `Report(name, attempt)`, and the provider holds a report only against the
      attempt value that it names (ADR-041 decision 18). A reader compares the value
      for equality and reads nothing else in it. `aiopsctl` writes it and never reads
      it.
    - **The writers.** Install writes the line with a first value. `plugin start`
      writes a missing line, with a new value, and leaves a line that exists as it is
      (ADR-061 decision 60), so it clears no report by itself (ADR-041 decision 18).
      `plugin enable` of a remote row replaces the value in the line of the row's
      plugin before it submits (ADR-041 decisions 18 and 42). It writes the file whole,
      under `write.lock` and with the snapshot, as every writer of the table does
      (decisions 28 and 29), so a `plugin enable` that is rolled back restores the line
      with the other files (ADR-062 decision 23). `remove` deletes the line (decision
      35). The row of the table in decision 28 names `plugin enable`. How `Enable` makes
      the write, and whether it makes it while no process runs the profile (ADR-061
      decision 66), is the S2b part of ADR-061's.
    - The table is of the site (decision 28), so a `plugin enable` in one profile
      replaces the value that the processes of every profile of the site read. A
      process of another profile that holds a report against the old value dials once
      more at its next check.
    - **When the row reads the file again.** `sidecars-static` reads the file after
      boot, "at every generation or at every lookup, and not once at boot" (ADR-061
      decision 60). What that answer and ADR-041 decision 42 require together is fixed
      here, and it does not depend on the point that question Q19 leaves open:
      1. The row reads the file each time the kernel runs the availability check of
         `sidecars` for a consumer: the check that a generation runs, and the check
         that the row itself asked for when it offers an endpoint again on its timer
         (ADR-041 decisions 18 and 49). It answers that check from that read and from
         no earlier one.
      2. A write of the table that returned before a command submitted a generation is
         therefore in every answer that the row gives for that generation, in a
         process that booted before the write: the kernel that serves step C4 of the
         exit booted before install wrote the line in step C2 (ADR-063 decision 27).
      3. At that check the row compares the attempt value of the line with the value
         of a report that it holds for the instance, so the generation of a new
         `plugin enable` dials at once (ADR-041 decision 42).
      4. The row opens the path at each read and keeps no open file from one read to
         the next. `aiopsctl` replaces the file by a rename (decision 29), and a file
         held open would be the one that was replaced. An absent file is an empty
         table at every read, and not at the first alone.
      5. The row does not watch the file. A write that no generation and no check
         follows is read at the next check.
    - Whether `Endpoint(name)` reads the file again or answers from the read of the
      check is question Q19 below. The owner's answer names both points and chooses
      neither, and nothing above needs the choice.
    - Of the three things that the last bullet of decision 29 leaves to the row, this
      decision takes the second. How the row learns the path of the file and what it
      calls ready, with what it answers on a file that it cannot read or parse, stay
      the row's, with the definition `sidecars` (ADR-063 decision 39).
    - **Cases,** beside those of decision 41, each with a test that fails on its base
      (ADR-063 decision 29): a server process that booted on a home whose table lacked
      a line answers from that line at the generation that follows its write; `plugin
      enable` of a remote row leaves the line with another attempt value; and a `plugin
      enable` that is rolled back leaves the value that the line had before it.
    - Note of 2026-11-28 (the second set of the owner's answers of that date;
      decisions 54 and 55). The owner accepted the name and the form of `attempt` as
      proposed above, and answered question Q19 with (a): `Endpoint(name)` reads the
      file again, and the row keeps no copy of the table. How the row learns the path
      and what it calls ready are proposed in decision 62.
    - Note of 2026-11-29 (the owner answers of that date; decisions 63 to 67). Point 1
      also covers the check that the row asks for, on the waits of ADR-041 decision 18,
      for a name that a check refused for want of a line (decision 63). How the row
      learns the path of the file, what it calls ready and what it answers on a file
      that it cannot read or that is not the closed form are fixed by decision 62, which
      is accepted with those answers.

#### Question for the owner after the answers of 2026-11-28

The question gives its options, the recommended one, and why.

**Q19. Does `Endpoint(name)` read the endpoint table again, or answer from the read of
the availability check?** The owner's answer to question Q10 of the S2b part of ADR-061
(its decision 60) has `sidecars-static` read the table "at every generation or at every
lookup, and not once at boot". It names two points and chooses neither. Decision 53
fixes the first, which ADR-041 decision 42 needs in any case: the row reads the file at
every availability check of `sidecars`, and a generation runs that check. The lookup,
`Endpoint(name)`, is open.
- (a) At every answer. The row keeps no copy of the table: it reads the file at each
  availability check and again at each `Endpoint(name)`. A consumer that looks an
  endpoint up long after its check gets the line as the file then has it. The cost is
  one read of a small file for each lookup. Where a write falls between a check and the
  lookup that follows it, the two see different files; the report then names the
  attempt value that the lookup gave, so the report still holds against the right
  value.
- (b) At the availability check alone. `Endpoint(name)` answers from the read of the
  check that admitted the consumer, so the address and the attempt value that a
  consumer gets are the ones that the check judged. The row holds a copy of the table
  from one check to the next, and a consumer that looks an endpoint up again later gets
  the line of its check.
- Recommended: (a). The row then holds nothing of the table that can be out of date,
  and needs no rule on when a copy is dropped. It is both halves of the answer as the
  owner worded it, and its cost is the read of one small file. Needed before
  `sidecars-static` merges; it blocks no other code of this part.
- **Answered 2026-11-28, in the second set of answers of that date: (a)**, decision 54.

#### Edits made with this record, and left

Made, in this file: the status of this part, at the head of the file and at the head of
the part, with a dated note at its list of proposed values; in the table of decision 28,
`plugin enable` in the row of `sidecars.json`; dated notes at decision 29 (decision 53),
at the systemd bullet of decision 31 (decision 50), at the steps of `plugin start` in
decision 33 (decisions 50 to 52), at the network check of decision 36 (decision 50) and
at the case of the refusals of `plugin start` in decision 41 (decision 50); the answer
under each of the questions Q15 to Q18; a note at the list "Also taken by the revision
of this part"; and this section. The row of ADR-047 in the ADR table of `08` §3 names
the record of 2026-11-28 and no longer says that the part awaits the owner on two
points. No other line of `docs/architecture/` is edited: no chosen option names one.

Not edited here, each with the record that edits it:

- ADR-041 decisions 24 and 44, which the answer to Q15 has revised to decision 43: the
  record of the owner's answer to question Q18 of ADR-041, in that ADR;
- the sentence of ADR-061 decision 60 on the rule "until a text carries" it, and the
  row of ADR-061 decision 59 on when `sidecars-static` reads the endpoint table: the
  record of the owner's answer to question Q18 of that part, in that ADR;
- ADR-061 decision 45, which follows decisions 50 to 52 for `plugin start`, with the
  texts of the refusals of decision 50 and what the command prints while it waits: a
  dated note in that ADR before `Start` merges, as its section "Points for the owner
  after the records of 2026-11-27" says.

Left to later commits, each named:

- the commit that marks this part accepted: every edit of the section "Edits on
  acceptance of the S2b part" that no chosen option names, as the record of 2026-11-27
  lists them; and, in the table of decision 28, the writers that the owner's answers on
  ADR-041 add, which are `plugin start` as the command that makes a new pair and writes
  the pin after a revocation (ADR-041 decision 50) and the command that renews the
  kernel's pair, once the S2b part of ADR-061 has named it (ADR-041 decision 43);
- the bound of decision 51, by a dated note there, before the code of `plugin start` is
  written;
- the answer to question Q19, before `sidecars-static` merges;
- the definition `sidecars` beyond `Endpoint` and `Report`: its key, its fake, its
  suite, how a provider tells which instance a consumer waits for, how the row learns
  the path of the file and what it calls ready. ADR-041 decisions 36 and 39 send those
  points to this part, decision 29 leaves the last two to the row, and no text fixes
  them yet. They are an addition to this part, due before `sidecars-static` and the
  proxy merge.

Note of 2026-11-28, after the runs of that date: the section "Runs after the answers of
2026-11-28" holds the bound of decision 51 and the run of the systemd unit's check of
decision 50, the two points that this record left to a reading and to a run. It also
holds four questions that the runs raise, Q20 to Q23.

### Runs after the answers of 2026-11-28

Note of 2026-11-28. Two throwaway runs were made on that date, after the owner's answers
of the same date, on the tree of commit `84c7deb`. They committed nothing, and every
machine, container, network, image and file that they made was removed. The first was
made in the throwaway virtual machine of ADR-041 decision 58 and shows what decision 50
left unrun: that the systemd unit can check a network that it finds, in a service
manager. The second is the reading that decision 51 asks for, the bound of the Go
resolver, with runs that reproduce it. A row "holds" when the run showed what this part
writes, "fails" when it showed otherwise, and nothing is inferred for what was not run.
The rows of the first run that bear on the modes of the directory of an instance are
recorded in ADR-041, in its section of the same name, and are cited here by their names
there.

**The part is not marked accepted by this record.** The owner's answer to Q16 can be
built on the systemd target as worded, and the answer to Q17 can be built as worded:
the bound is 5 s. The modes of decision 43 hold under rootless Podman and under SELinux
enforcing once the bind carries a label (ADR-041, rows R3-PODMAN-43 and
R3-SELINUX-ROOTLESS). Five points keep the part proposed, and each is the owner's:

- question Q19, on the lookup of `sidecars-static`, which is not answered yet;
- the label of SELinux cannot be written into the bind forms that the runs of decision
  39 recorded, so an instance on an enforcing host whose runtime confines cannot read
  its key as those forms stand: question Q20;
- the `z` option of decision 14 on the kernel container's bind of the home relabels
  the credential directories with the rest of the home: question Q21;
- the words "no group of the host" of decision 49 do not hold under rootless Podman
  with the user kept: question Q22, which is also question Q23 of ADR-041;
- on Podman the internal network of a unit gave the host an address in it, in one
  reading: question Q23.

#### Versions and stand-ins

- **The first run** used the machine that the section "Runs after the answers of
  2026-11-28" of ADR-041 describes: Fedora Cloud Base 45 under QEMU with KVM, SELinux
  enforcing with the targeted policy, kernel 7.2.11-300.fc45, and systemd 262-3 as the
  first process of the machine, where row 9 of decision 39 ran systemd 259 as the
  first process of a container. Docker Engine and client 29.10.0, containerd 2.4.2 and
  runc 1.5.3, with `selinux-enabled` set in the machine and with the default network
  settings of the daemon, not the flags of the S2a exit. Podman 6.1.3 with netavark
  2.1.0 and aardvark-dns 2.1.0, for the last row.
- **The instance** of the first run is a stand-in: an image built in the machine from
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`, with
  a listener on port 7443 that reads its key at its start, run by its local digest.
  The pinned registry was not used. The unit name is the form of decision 46 for an id
  made for the run.
- **The unit** is the unit of row 9 with one line more, rendered by hand: no template
  exists yet. `Requires=docker.service` and `After=docker.service`; a first
  `ExecStartPre=-/usr/bin/docker network create --internal --ipv6=false -o
  com.docker.network.bridge.gateway_mode_ipv4=isolated -o
  com.docker.network.bridge.gateway_mode_ipv6=isolated <unit>`, whose failure is
  ignored; a second `ExecStartPre`, the check; `ExecStart=/usr/bin/docker run --rm
  --name <unit> --network <unit> --user 65532:65532 --cap-drop ALL --security-opt
  no-new-privileges -v <home>/remote/instances/<id>:/aiops/identity:ro,Z <image by its
  digest>`; `ExecStop=/usr/bin/docker stop <unit>`; no `Restart=`; and
  `WantedBy=multi-user.target`.
- **The check** is a shell line. It reads `docker network inspect --format
  '{{.Driver}}/{{.Internal}}/{{.EnableIPv6}}/{{range $k, $v :=
  .Options}}{{$k}}={{$v}};{{end}}/{{range .IPAM.Config}}{{if
  .Gateway.IsValid}}{{.Gateway}}{{end}}{{end}}' <unit>` and compares the result with
  the one string of a bridge network that is internal, has IPv6 off, has exactly the
  two gateway-mode options and has no gateway. On a difference it writes `network
  <unit> is not the network of the unit: <what it read>` and exits 1.
- **The second run** was made on the local machine: Ubuntu 26.04.1 on Linux 7.0.0-44,
  Docker Engine 29.10.1, rootful, where the runs of decision 39 used 29.10.0, under
  AppArmor and without SELinux. The source read is the package `net` of Go `go1.26.8`,
  the toolchain that `go.mod` names. The probe is a Go program on the standard library
  alone, built with the environment and the flags of `internal/builder/build.go`:
  `CGO_ENABLED=0` and `go build -trimpath -tags=grpcnotrace`. It ran in the root
  filesystem of the Python image above, Debian 13 with `hosts: files dns` in its
  `nsswitch.conf`, and not in the site image that `dist build` writes.

#### The systemd unit and the check of its network (decision 50)

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| N-UNIT | A unit of the machine's service manager, copied by root, creates the network where it is absent, checks the network that it finds, and starts the instance | systemd 262-3 as the init of Fedora 45; Docker Engine 29.10.0 with `selinux-enabled` | `install -o root -g root -m 0644 <home>/remote/units/<id>/<unit>.service <the unit directory of the service manager>`; `systemctl daemon-reload`; `systemctl enable --now <unit>.service` | holds | `systemd-analyze verify` had no complaint. The file in the home is the site user's, of mode 0600 and type `user_home_t`; root's copy is `root:root`, of mode 0644 and type `systemd_unit_file_t`. With no network of the name: `enable --now` exited 0, and the unit was active and enabled. The network was internal, with IPv6 off, both gateway modes `isolated`, a subnet, no gateway and one member. The container ran from the digest of the image with the user `65532:65532`, every capability dropped, no privilege gain and one read-only bind of mode `ro,Z`; the host saw its first process as `65532:65532` with no effective capability, `NoNewPrivs` 1 and a label `container_t` with a category pair; and the journal held the line of the instance that it read its key. With a network of the unit's settings made by hand beforehand: the create line failed with `already exists`, which the unit ignores, the check passed and the unit started. With a stand-in of the kernel container attached, started with `--network none`, detached from `none` and connected, the stand-in dialled the instance; `systemctl restart` with that member on the network passed the check and started, and the stand-in dialled again. The check needs a shell in the unit, and the unit name is written into the shell line. Not tested: the time between the check and `docker run`, which names the network by its name again. The unit does not read the members of the network |
| N-BAD-NET | The unit fails to start on a network of its name that exists before the start and is not the network of decision 32: one that is not internal; one that is internal in the default gateway mode, where the host holds the gateway address; and one that is `isolated` for IPv4 alone, with IPv6 on. Contrast: the unit of row 9 as recorded, with no check | systemd 262-3; Docker Engine 29.10.0 | `docker network create <unit>`; `systemctl start <unit>.service`; `systemctl show <unit>.service -p ActiveState -p SubState -p Result`; `docker ps -a --filter name=<unit>`; `journalctl -u <unit>.service`. The same after `docker network create --internal <unit>`, and after `docker network create --internal --ipv6 -o com.docker.network.bridge.gateway_mode_ipv4=isolated <unit>`. Contrast: the unit without its second `ExecStartPre` line, on the first two networks, then dials from inside the instance | holds | All three: `systemctl start` exited 1, the unit was `failed` with the result `exit-code`, no container was created and `ExecStart` did not run. The journal held the reason each time, the line of the check with what it read: a network that is not internal, with a gateway; one that is internal with no option and a gateway; and one that is internal with IPv6 on, the one option and a gateway for IPv6; then `Control process exited, code=exited, status=1/FAILURE` and `Failed to start`. Contrast, the unit with no check: on the plain network it started, and from inside the instance a listener on the address of the machine, a listener on the address of the default bridge and a public address on port 443 all connected, and a public name resolved; on the internal network in the default gateway mode it started and connected to a listener of the host on the gateway address of the network. This is the gap that question Q16 names, shown on a real init, and the check closes it |
| N-NO-ROUTE | The instance that the unit starts on a good network has no route out (decision 32, points 1 to 3) | Docker Engine 29.10.0 with its default network settings | A listener of the host on every address, port 8099. `docker exec <unit> python -I probe.py` with dials to its own name on port 7443, to the address of the default bridge and the address of the machine on port 8099 and to a public address on port 443, and lookups of its own name, of a public name and of `host.docker.internal`; the addresses of the bridge of the network on the host. Control: the same dials from a container on a network that is not internal | holds | Inside the instance the one route is its own subnet with no gateway, and `resolv.conf` names the resolver of the runtime. Its own name on port 7443 connected, and its name resolved. The address of the default bridge, the address of the machine and the public address: `Network is unreachable`. The public name and `host.docker.internal`: no answer, `Temporary failure in name resolution`. The bridge of the network held no IPv4 address on the host and one IPv6 link-local address, as row 4 of decision 39 recorded. Control: from a container on a plain network the same three dials connected and the public name resolved, and the host reached its own listener |
| N-UNIT-SELINUX | The same unit with the bind in the `--mount` form that rows 4 and 9 of decision 39 recorded, on a daemon that confines; and with the directory labelled beforehand | systemd 262-3; Docker Engine 29.10.0 with `selinux-enabled` | The unit with `--mount type=bind,src=<home>/remote/instances/<id>,dst=/aiops/identity,readonly` in its `ExecStart`; `systemctl start <unit>.service`. Then `chcon -R -t container_file_t -l s0 <home>/remote/instances/<id>` and `systemctl start` again | fails | With the `--mount` form the check passed and the container started; the instance could not read its key and exited 3. The journal held its line with `Permission denied`, the unit ended `failed`, and the audit log held `avc: denied { read } for comm="python" name="key.pem" scontext=system_u:system_r:container_t:s0:c289,c971 tcontext=unconfined_u:object_r:user_home_t:s0 tclass=file`. `systemctl start` itself exited 0, since the failure comes after the start. With the directory labelled beforehand the same unit started and read the key, and with the form `-v ...:ro,Z` of N-UNIT it started and read the key. The form that the runs of decision 39 recorded for the unit does not work on an enforcing host whose runtime confines |
| N-PODMAN | Outside decision 50, one reading: whether an internal network of Podman gives the host an address that an instance reaches (decision 32, point 2) | Podman 6.1.3, netavark 2.1.0, aardvark-dns 2.1.0, rootful and rootless | `sudo podman network create --internal <network>`; `sudo podman run --rm --network <network> <image> python -I -c <dials to the gateway address of the network and to the address of the machine on port 8099, and to a public address on port 443>`, with a listener of the host on every address, port 8099; the same without `sudo` | fails | Both networks reported `internal`, the driver `bridge`, their resolver on and a gateway address. Rootful: the dial to the gateway address connected to the listener of the host; the address of the machine and the public address failed with `Network is unreachable`. Rootless: the gateway address answered `Connection refused`, since that address exists in the network namespace of the rootless runtime, where the listener of the host is not; the two other dials failed with `Network is unreachable`. The network that Podman made from the compose fragment of the run reported the same, a gateway address with its resolver on, so the two gateway-mode options of the fragment change nothing on Podman (ADR-041, row R3-PODMAN-TARGETS). No setting of Podman that removes the address was looked for |

#### The bound of the resolver (decision 51)

`<unit>` is the network and the instance of the run, made with the options of row 4 of
decision 39 and the flags of the unit. Each run row repeats this twelve times: `docker
run -d --network none --user <uid of the site user>:<its gid> -e MODE=<mode> ... <image>
/probe <unit>`, then `docker network disconnect none <container>` and `docker network
connect <unit> <container>`, as row 6 of decision 39.

| Row | What was run | Versions | Result | Observed |
|---|---|---|---|---|
| G-SRC | The bound, read in the source of the Go resolver: `net/dnsclient_unix.go`, `dnsconfig_unix.go`, `dnsconfig.go`, `conf.go`, `hosts.go`, `nss.go` and `cgo_stub.go` | Go `go1.26.8`, the toolchain of `go.mod`; the files are the same bytes in the installed toolchain and in the module `golang.org/toolchain@v0.0.1-go1.26.8.linux-amd64` | holds | The process first reads `resolv.conf` at its first lookup, not at its start (`resolverConfig.init`). Only a lookup reads it again: `getSystemDNSConfig` calls `tryUpdate`, which returns at once if the last check was less than 5 s ago (`dnsclient_unix.go:402`), and otherwise reads the modification time of the file and parses the file again only if that time changed. There is no timer and no watch of the file. The option `no-reload` of `resolv.conf` turns the re-read off. So a lookup that starts less than 5 s after the last check uses the old servers, and every lookup that starts 5 s or more after the rewrite uses the new ones; one that races the lookup that reloads may still take the old configuration. A process that made no lookup in the 5 s before the rewrite has no lag. A lookup already in flight keeps its configuration, for up to 5 s an attempt and two attempts a server and a search name if the old server is silent. The hosts file has its own expiry of 5 s (`hosts.go`), and `nsswitch.conf` its own check of 5 s (`nss.go:59`). The longest time after the rewrite at which a lookup can still start on the old configuration is just under 5 s |
| G-BUILD | Which resolver the released binary holds | `internal/builder/build.go` at `84c7deb`; Go `go1.26.8` | holds | The builder sets `CGO_ENABLED=0` and the one tag `grpcnotrace`, and no tag `netgo`. With cgo off `net/cgo_stub.go` is compiled, so the process always uses the resolver written in Go, with the order files and then DNS, and `GODEBUG=netdns=cgo` is ignored. The probe built with the same environment and flags reports `go1.26.8`, `-tags=grpcnotrace`, `-trimpath=true` and `CGO_ENABLED=0` and is a static executable |
| G-POLL | Row 6 of decision 39 again: a Go process that looks the name of the instance up every 20 ms from its start, in a container started with `--network none` and then attached to the network of decision 32; twelve repeats, the attach after 1 to 9 s chosen at random | The probe above; Docker Engine 29.10.1 | holds | 12 of 12 resolved with no restart. The first lookup that succeeded came 1.87 to 4.62 s after the connect returned: 1.87, 1.94, 2.40, 3.11, 3.16, 3.50, 3.56, 3.98, 4.00, 4.29, 4.40 and 4.62 s. The 2.6 s of row 6 is one sample of this spread. In every repeat the success came 5.005 to 5.033 s or 10.006 to 10.033 s after the first lookup of the process, which is the check of `tryUpdate`. Started with no network, `resolv.conf` named the upstream server of the host; the connect rewrote it to the resolver of the runtime, 32 to 44 ms after the connect started and before it returned, and the connect took 76 to 110 ms. Lookups on the old configuration failed in under 3 ms with `connect: network is unreachable` |
| G-PRIME | The worst case of the bound: one lookup just before the attach, and none after it until the connect has returned; twelve repeats | As G-POLL | holds | 12 of 12: the first success came 4.909 to 4.935 s after the connect returned, 4.958 to 4.982 s after the rewrite of `resolv.conf`, and 5.001 to 5.019 s after the one earlier lookup. About 240 lookups failed in between, each in under 2 ms. This is the bound as read: just under 5 s after the rewrite |
| G-IDLE | A process that makes no lookup before the attach; twelve repeats | As G-POLL | holds | 12 of 12: the first lookup succeeded, 6 to 14 ms after the connect returned and 49 to 92 ms after the rewrite. There is no lag: the process reads `resolv.conf` for the first time at that lookup |
| G-GRPC | What a channel of `grpc-go` adds to the standard resolver when its first resolution falls inside the window | `google.golang.org/grpc` v1.82.1, read in `internal/resolver/dns/dns_resolver.go`, `backoff/backoff.go` and `dialoptions.go` | not run | Read alone. `grpc.NewClient` takes the `dns` scheme by default. The resolver of that scheme resolves again after a failure on its own backoff, from 1 s by a factor of 1.6 to 120 s, and no sooner than 30 s after a success. ADR-041 names no target scheme for the dial of the proxy. A channel whose first resolution failed inside the 5 s can therefore succeed later than 5 s after the attach. A wait in `plugin start` before any dial avoids the case |

#### What the results touch

- **Decision 50, the systemd unit: no change.** A unit of the system's service manager
  checks a network that it finds before it runs the container, and fails to start on
  one that is not the network of decision 32, with the reason in the journal and no
  container created (N-UNIT, N-BAD-NET). The instance that it starts on a good network
  has no route out (N-NO-ROUTE). The point that decision 50 left to the systemd job is
  shown on a real init; the job still proves it on the rendered unit.
- **Decision 50 and ADR-063 decision 25.** The check of the run is a shell line with
  the unit name written into it. ADR-063 decision 25 has every input of a template
  written by an encoder and never spliced into text. The name that the line holds is
  the derived name of decision 46 and no input of the artifact as it stands. Whether a
  shell line with that name fits ADR-063 decision 25, or the check takes another form,
  is for the text of the template in the S2b part of ADR-061; it is named here so that
  the template does not take the line of the run unread.
- **Decision 51: the bound is 5 s.** It is the interval at which the Go resolver of
  the pinned toolchain checks `resolv.conf` again, and only a lookup makes the check
  (G-SRC). The released binary always holds that resolver (G-BUILD). The lag after
  the first attach is anywhere from nothing to just under 5 s, by when the process
  last looked a name up (G-POLL, G-PRIME, G-IDLE), so the 2.6 s of row 6 is a sample
  and no bound. The decision gains the value by a dated note, and no option of Q17 is
  reversed. A poll in place of the fixed wait would need a new way to ask the kernel
  process to look a name up, and the fixed wait is already the worst case.
- **Decision 30 with decision 14, the label of the bind** (ADR-041, rows
  R3-SELINUX-ROOTLESS and R3-SELINUX-FORMS; N-UNIT-SELINUX). Under SELinux enforcing,
  on a runtime that confines, the instance reads its directory only when the bind or
  the directory carries a label, as decisions 14 and 30 write. The forms in which the
  runs of decision 39 wrote the bind cannot carry it on Docker 29.10.0 and Compose
  5.8.1: `docker run --mount` has no option for it, and the long form of Compose drops
  `selinux: Z`, with no message, when `create_host_path: false` is set. As recorded,
  an instance on such a host cannot read its key. Question Q20.
- **Decision 14, "the `z` option", with decision 43** (ADR-041, row
  R3-SELINUX-RENDER). The bind of the home whole with `:z` can be built, and the
  kernel reads. Its effect is in no text: it relabels every file of the home to the
  shared label, the kernel's key, the pins and every instance's directory among them,
  so SELinux then separates no instance from another's key or from the kernel's, and
  a private label of a running instance is removed. The same bind with `:Z` makes
  every running instance lose its key until it is started again. Question Q21.
- **Decision 49, "the instance holds no group of the host"** (ADR-041, rows
  R3-PODMAN-43 and R3-PODMAN-TARGETS). Under rootless Podman with `--userns=keep-id`
  the runtime adds the site user's group to the process of the instance. The read is
  not affected, and the group reached nothing. The words are those of decision 49 and
  of the recommendation of Q9, and decision 43 does not hold them: its sentence, that
  the second number of the unit's pair is not the group of the site user, holds under
  this mapping too, since the runtime adds the group and the unit names none.
  Question Q22.
- **Decisions 14, 32 and 33, a unit on Podman** (N-PODMAN; ADR-041, row
  R3-PODMAN-TARGETS). Decision 14 has rootless Podman with the user kept qualify for
  the kernel container, and decision 33 has the kernel and the instances be
  containers of one runtime. On Podman 6.1.3 an internal network has a gateway
  address, a rootful instance connected to a listener of the host on it, and the two
  gateway-mode options of the template change nothing. By decision 36 `plugin start`
  refuses that network, so as the texts stand a site whose kernel container runs on
  Podman can start no unit. The modes of decision 43 hold on Podman; the network of a
  unit there is shown by no run. This is one reading. Question Q23.
- **Decision 36 reads no setting of SELinux.** Docker as its package installs it on
  Fedora 45 enables no SELinux in the daemon: every container runs unconfined, and the
  enforcing host does not confine the instance at all (ADR-041, row
  R3-SELINUX-DOCKER). No check of decision 36 reads that setting of the runtime, and
  no decision asks it to. It is recorded for the answer to question Q20.
- **Decision 43, the guard, and decision 30, the user as the host sees it: no
  change.** Another local user reads nothing through the closed directories (ADR-041,
  row R3-OTHER-USER). Under three rootless mappings the instance is the site user on
  the host, and under one of them the inside shows 65532, so the read from the host
  that decision 30 gives `plugin start` is what finds it (ADR-041, row R3-PODMAN-43).

#### Limits of the runs

- The limits of the first run are those that the section of ADR-041 lists: one
  distribution, one machine, one policy, each case run once or twice.
- The renderings are stand-ins. No template, no `plugin start` of remote code and no
  kernel image of the exit was used; the kernel container is a sleeping container
  bound to the home.
- Not run: a reboot of the machine with the unit enabled; a unit of the system's
  service manager over Podman; a nested engine with the flags of the S2a exit; the
  check of decision 50 on the compose target, which is `plugin start`'s and has no
  code yet.
- The public targets of the dials were one public address on port 443 and one public
  name.
- The resolver was not run for: a lookup in flight against an old server that drops
  packets without an answer, where the source gives up to 5 s an attempt and two
  attempts; a second attach to a further network; a channel of `grpc-go` inside the
  window (G-GRPC). That a root filesystem with no `nsswitch.conf` gives the same
  order, files and then DNS, was read in `conf.go` and not run.

#### Questions for the owner after the runs of 2026-11-28

Each question gives its options, the recommended one, and why. Question Q19 above is
still open.

**Q20. How does the bind of an instance's directory get its label under SELinux?**
Decision 30: "On a host with SELinux enforcing the bind needs the label of decision
14." ADR-041 row R3-SELINUX-FORMS and row N-UNIT-SELINUX: the forms that the runs of
decision 39 recorded, and that decisions 31 and 33 will render, cannot carry a label on
Docker and Compose, and on an enforcing host whose runtime confines the instance then
cannot read its key.
- (a) `aiopsctl` labels the directory of the instance itself, with the type
  `container_file_t`, at install and at every `plugin start`, where the host has
  SELinux, and both templates keep the forms of decision 39. The site user can set the
  label with no root. `restorecon -R` keeps it; `restorecon -RF` removes it, and the
  instance then fails to read its key until the next `plugin start`. The label is the
  shared one, so SELinux adds no separation between instances for this directory,
  unless a fixed level per instance is also rendered with `--security-opt
  label=level`, which read correctly in the run. It was run with `chcon` by hand and
  not by a command of `aiopsctl`.
- (b) Both templates write the bind in the form that carries the option, `-v
  <dir>:/aiops/identity:ro,Z` in the unit and the short form in the fragment. The
  label is private to the container and renewed at each start, and the runtime does
  the relabel. `create_host_path: false` is lost: in the run a missing source was
  created inside the home as `root:root` of mode 0755. `HostConfig.Binds` is no longer
  null. A daemon that does not confine accepts the option and ignores it. A private
  label is taken by any other container that binds the directory with `:Z`, and by
  the kernel container's bind of the home with a label option (question Q21).
- (c) S2b supports no unit on a runtime that reports SELinux confinement: `plugin
  start` refuses it and says so, and the label is settled in a later step. This defers
  the sentence of decision 30 and needs the owner's word (ADR-063 decision 33).
- Each of the three edits decision 30 and the sentence on SELinux of decision 14.
- Recommended: (a). Both templates stay as they were run for decision 39, with
  `create_host_path: false` in the fragment, and the label does not depend on which
  container started last. Its label is the one
  that the `z` option of decision 14 gives the whole home in any case, and what keeps
  another instance out is then, as under the modes of decision 43, the mount namespace
  and the closed directories. The cost is one write of a label by `aiopsctl`, and a
  host on which an operator resets labels by force until the next `plugin start`.
  Needed before the templates, install of remote code and `plugin start` merge.
- **Answered 2026-11-28, in the second set of answers of that date: (a)**, decision 56.

**Q21. Which label does the kernel container's bind of the home carry?** Decision 14:
"each bind of decision 15 also needs a label the container may read (the `z` option of
the bind in Docker and Podman), which the exit does not test". ADR-041 row
R3-SELINUX-RENDER: with `:z` every file of the home takes the shared label, the
credential directories among them, and with `:Z` every running instance loses its key
until it is started again.
- (a) The shared label is accepted everywhere. Decisions 14 and 43 gain a sentence:
  on a host with SELinux, the files of the home carry a label that every container of
  the host may read, SELinux adds no separation between instances or between an
  instance and the kernel's key, and the guard is the closed directories and the mount
  namespace, as on a host without SELinux. The option `Z` is never written on a bind
  of the home.
- (b) The directory of an instance has a private label, and the kernel container's
  bind of the home is written with no label option, on a home that `aiopsctl` labelled
  once. Decision 15 gains that rule, and `aiopsctl` gains the labelling of the home.
- (c) The kernel container runs with `label=disable`, which removes its confinement by
  SELinux.
- Not run for any option: what the kernel image of the exit needs.
- Recommended: (a). It is decision 14 as written, with its effect said. The texts
  claim no separation by SELinux today: the guard of decision 43 is the closed
  directories. (b) adds a second mechanism that one bind with a label option undoes,
  and (c) gives up the confinement of the kernel container. With question Q20 (a) the
  two answers are one rule: one shared label, written by the bind of the kernel
  container or by `aiopsctl`. Needed before the container form of decision 15 is
  documented for an enforcing host; it blocks no code of the exit, which does not
  test SELinux.
- **Answered 2026-11-28, in the second set of answers of that date: (a)**, decision 57.

**Q22. What do the words "no group of the host" mean under a rootless runtime that
keeps the user?** This is question Q23 of ADR-041, and one answer settles both.
Decision 43: the user of a unit is `65532:65532`, "and its second number is not the
group of the site user"; decision 49: "the instance holds no group of the host". Under
rootless Podman 6.1.3 with `--userns=keep-id` the runtime adds the site user's group to
the process of the instance as a supplementary group, whatever `--user` is given. The
read of the credentials is not affected, and in the runs the group reached nothing:
the directory of the instance is the one bind, and no other path of the home has a
mode with group bits. The cause was not read in the source of Podman.
- (a) The sentence is reworded to "the unit names no group of the host", in decision
  49 and in ADR-041 decision 57 and the notes at its decisions 24 and 44, with a note
  that a runtime that keeps the user adds the site user's group and that the group
  reaches no file through the one bind. Decision 43 keeps its sentence, which the
  runs do not contradict, and its note of 2026-11-28 names the answer.
- (b) `plugin start` reads the groups of the first process of the instance with its
  uid, as the host sees them (decision 30), and refuses an instance that holds the
  site user's group. That refuses `--userns=keep-id` for units.
- (c) A unit is refused on every rootless runtime at S2b. That is option (b) of
  question Q19 of ADR-041, which the owner did not choose.
- Recommended: (a). What decision 43 protects is that the instance reads nothing of
  the home but its one directory, and the runs show that under this mapping too. (b)
  refuses a mapping that decision 14 names as one that qualifies, for a group that
  opens no file. Needed before the templates and `plugin start` merge.
- **Answered 2026-11-28, in the second set of answers of that date: (a)**, decision 58,
  with option (a) of question Q23 of ADR-041.

**Q23. Does a unit run on Podman at S2b?** Decision 14 has rootless Podman with the
user kept qualify for the kernel container, decision 33 has the kernel and the
instances be containers of one runtime, and decision 32 has the host hold no address
in the network of an instance. N-PODMAN, in one reading: an internal network of Podman
6.1.3 has a gateway address that the host holds, a rootful instance connected to a
listener of the host on it, and the gateway-mode options of the template are Docker's
and change nothing there. Both templates name the program `docker` (decision 31), and
every row of decision 39 was run on Docker. `plugin start` refuses the network that
Podman makes (decision 36), so no instance runs unfenced under any option.
- (a) At S2b a unit runs on Docker alone. `plugin start` says so on Podman, decision
  14 gains that limit for a site with remote code, and the network of a unit on Podman
  is an addition to this part with runs of its own. This narrows decision 14 for
  remote code and needs the owner's word (ADR-063 decision 33).
- (b) A rendering of decision 32 for Podman is found and run before the part is
  accepted, with the unit of the system's service manager over Podman, which was not
  run either.
- (c) Nothing changes, and decision 36 refuses at run time. An operator on Podman
  learns the limit from the refusal of one network.
- Under every option the reading is run again by itself before it is recorded as a
  result.
- Recommended: (a). The fence holds either way, so the choice is where the limit is
  written. No run shows a unit on Podman: the network fails in this reading, the
  system unit was not run, and the templates name another program. A limit that every
  site on Podman meets belongs in the text that the operator reads and in the words of
  `plugin start`, not in the refusal of one network. (b) is the way if units on Podman
  are wanted at S2b; it holds the acceptance of this part until a rendering is found.
  Needed before this part is accepted.
- **Answered 2026-11-28, in the second set of answers of that date: (b)**, decision 59.
  The recommended option was (a).

#### Edits made with this record, and left

Made, in this file: the status of this part, at the head of the file and at the head of
the part; this section; the value of the bound, by a dated note at decision 51; and
notes of 2026-11-28 that point here, at decisions 43, 49 and 50 and after the list
"Left to later commits" of the section "Owner answers of 2026-11-28". No decision is
revised but in the value that decision 51 left to its reading: an option that the owner
has not chosen edits nothing. The row of ADR-047 in the ADR table of `08` §3 names this
record and the questions that the part waits on.

Left, each to the commit that records the owner's answers to Q19 to Q23: decision 30 and
the sentence on SELinux of decision 14, as the answers to Q20 and Q21 have them; the
words on the group in decision 49 and the note at decision 43, as the answer to Q22 has
them; decision 14 and the words of `plugin start`, with Q23 (a); and the lookup of
decision 53, as the answer to Q19 has it. Left to the commit that marks this part
accepted, after those answers: every edit of the section "Edits on acceptance of the S2b
part", as the records of 2026-11-27 and of 2026-11-28 list them. Still left as the
section "Owner answers of 2026-11-28" lists it: the definition `sidecars` beyond
`Endpoint` and `Report`, an addition due before `sidecars-static` and the proxy merge.

Note of 2026-11-28, after the second set of the owner's answers of that date: the
section "Owner answers of 2026-11-28, the second set" records the answers to Q19 to Q23
and makes the edits that the answers to Q19 to Q22 name. It makes no edit of decision
14 or of the words of `plugin start` for Q23: the owner chose (b), and the part waits
for a run. It writes the writers of the table of decision 28, and it proposes the
definition `sidecars` as an addition, with questions Q24 to Q28.

### Owner answers of 2026-11-28, the second set

The project owner answered a second time on 2026-11-28, after the answers that the
section "Owner answers of 2026-11-28" records and after the runs of the section "Runs
after the answers of 2026-11-28". This set answers every point that the part waited on:
questions Q19 to Q23, and the form of the attempt value that decision 53 proposed. The
answers are (a) for Q19, Q20, Q21 and Q22 and for the attempt value, and (b) for Q23,
where the record recommended (a). The answer to Q22 is one with the owner's answer of
the same set to question Q23 of ADR-041, option (a). Decisions 54 to 59 each name the
question they answer. Decision 60 writes into the table of decision 28 the writers
that the owner's answers on ADR-041 and on the S2b part of ADR-061 name, which the
first record of this date left to a later commit.

**The part is not marked accepted by this record, and the record holds the result of
no run.** By decision 59 the part stays proposed until a rendering of decision 32 for
Podman has been found and run. The addition at the end of this section, decisions 61
and 62, is a proposal to the owner with questions Q24 to Q28. It holds the points that
the first record of this date lists as left for the definition `sidecars`, and where
the owner has not chosen, it chooses nothing.

54. **`sidecars-static` keeps no copy of the endpoint table** (Q19 (a)). The row reads
    the file at each availability check of `sidecars` and again at each
    `Endpoint(name)`, and it answers each from the read that it made for it.
    - Between two answers the row holds nothing of the table. What it holds is not in
      the file: the reports that it was given, each with the attempt value that it
      names and its wait (ADR-041 decision 18).
    - A consumer that looks an endpoint up long after its check gets the line as the
      file then has it. Where a write falls between a check and the lookup that
      follows it, the two see different files. The report then names the attempt
      value that the lookup gave, so it holds against the value that was dialled.
    - Points 4 and 5 of decision 53 hold for the read of a lookup as for the read of a
      check: the row opens the path at each read, keeps no open file from one read to
      the next, and does not watch the file.
    - The cost is one read of a small file for each lookup.
    - What `Endpoint(name)` answers where the read of a lookup finds no line of the
      name, because a `remove` or a restored file took it after the check, is not
      fixed by the answer. Decision 62 proposes it. Note of 2026-11-29: decision 62 is
      accepted with that answer (decision 67).
    - Option (b), under which the row held a copy from one check to the next, is not
      chosen, so no rule on when a copy is dropped is written.
    - This settles the bullet of decision 53 that left the lookup open. Decisions 29
      and 53 each gain a dated note.
    - **Cases,** beside those of decision 53, each with a test that fails on its base
      (ADR-063 decision 29): a line whose attempt value was replaced after the check
      of a consumer is returned by the next `Endpoint(name)` with the new value, in a
      process that ran no check in between; and a file that was replaced by a rename
      between a check and a lookup is read at the lookup as the new file.

55. **The attempt value of a line is as decision 53 proposed it** (the owner's answer
    on the form of that value, option (a)). An object of `endpoints` has three
    members: `name`, `address` and `attempt`, a string of 32 lower-case hexadecimal
    digits that its writer takes from the random source of the system. `tableVersion`
    stays 1. The name and the form of `attempt` no longer wait for the owner with the
    part. Every other line of decision 53 stands as written: what reads the value, its
    writers, and when the row reads the file again.

56. **`aiopsctl` labels the directory of an instance itself** (Q20 (a)). Where the
    host has SELinux, `aiopsctl` gives `remote/instances/<plugin id>/` and the files
    in it the type `container_file_t`, at install of remote code and at every `plugin
    start`. Both templates keep the bind in the forms that the runs of decision 39
    recorded: the `--mount` form in the unit, and in the fragment the long form with
    `create_host_path: false`. Neither carries a label option.
    - The site user writes the label, with no root (ADR-041, row R3-SELINUX-RENDER).
    - It is the shared label, with no category of its own, so SELinux adds no
      separation between instances for this directory. No level is rendered for an
      instance: both templates stay as recorded, and the `--security-opt label=level`
      that the option names as a further step is not written.
    - `restorecon -R` keeps the label. `restorecon -RF` removes it, and the instance
      then fails to read its key until the next `plugin start`, which writes the label
      again. That is the cost that the option states, and it stands.
    - The label does not depend on which container started last. No bind takes it
      away, since no bind of the home is written with `Z` (decision 57).
    - `aiopsctl` writes the label wherever the host has SELinux. A daemon that does
      not confine its containers needs no label and is not affected by one (ADR-041,
      row R3-SELINUX-DOCKER), and no check of decision 36 reads that setting of the
      runtime, as before.
    - This edits two sentences, each by a dated note: "On a host with SELinux
      enforcing the bind needs the label of decision 14", in decision 30, and the
      sentence on SELinux of decision 14.
    - **Not run.** The label was set by hand, with `chcon -R -t container_file_t -l
      s0`, and not by a command of `aiopsctl` (row N-UNIT-SELINUX). Decision 14 has the
      exit test no SELinux, so no job of the project shows the label on an enforcing
      host.
    - **Not fixed by the answer,** and due by a dated note before install of remote
      code and `plugin start` merge: how `aiopsctl` finds that the host has SELinux;
      by which call it writes the label, since the operations library runs no program
      outside `Tools` (Context of this part; ADR-061 decision 47); what the command
      does where the write of the label is refused; and which test holds the label,
      with no enforcing host in a job. The texts of the commands are the S2b part of
      ADR-061's.
    - Note of 2026-11-28, after the run of decision 59 (rows P5-LABEL and
      P5-RESTORECON). A program on the standard library of Go, run as the site user
      with no capability, wrote the type on the directory and its three files, and the
      instance then read its key through the `--mount` form under rootless and rootful
      Podman. The answer holds as worded, and no line changes. One point joins the
      list above for the same dated note: the write of the labels is not one step over
      the directory and its files, and a run cut off part-way left the directory
      labelled and its files not, so the note says how `aiopsctl` makes the write safe
      against a run that is cut off, by the order of the writes, the files first, or
      by reading the labels back.
    - Two commands write into the directory of an instance beside install: `plugin
      start`, where it makes a new pair, and `plugin renew-kernel`, which writes
      `kernel.pem` there (decision 60). `plugin start` labels at every run. Whether a
      file that `plugin renew-kernel` puts into a labelled directory by a rename
      carries the label was not run, and the answer names install and `plugin start`
      alone. The list of what this record asks of the S2b part of ADR-061 holds the
      point.
    - Options (b) and (c) are not chosen: no template writes `Z`, and no unit is
      refused for the confinement of its runtime.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D12 of
      the plan of group 3 of ADR-063 decision 30). It fixes the points of the list "Not
      fixed by the answer" and of the note of 2026-11-28 above.
      - **Detection.** The host has SELinux where selinuxfs is mounted at
        `/sys/fs/selinux`, read by `statfs` and its magic number, so an empty directory
        of that name does not count.
      - **The call.** `aiopsctl` writes the label with `syscall.Setxattr` on
        `security.selinux`, and runs no program for it: the current context of each
        path with the type `container_file_t` and the level `s0`, as row P5-LABEL wrote
        it.
      - **The order and the read-back.** The files are labelled first, then the
        directory, and then every label is read back with `syscall.Getxattr`, so a run
        that is cut off leaves what the next read-back finds.
      - **A refusal.** A write that is refused, or a label that reads back otherwise,
        fails the command and names the path and the error: install restores its
        snapshot, and `plugin start` starts nothing. `plugin start` labels in its write
        phase, under the lock, after the files, and prints `<path>: labelled
        container_file_t` for each path that it labels (ADR-061 decision 45, its note
        of this date).
      - **The other writers.** `plugin renew-kernel` labels the `kernel.pem` that it
        writes into the directory of each instance in the same way, and `Suite` labels
        its two directories (ADR-061 decision 83).
      - **The test.** The cases of the operations library and of `internal/container`
        run through a seam of the two calls, and the systemd job of ADR-063 decision
        50, on its machine with SELinux enforcing, holds the label on a host. The helper
        exists twice, in the operations library and in `internal/container`, since
        neither package may import the other, and each copy has its own case.
      Not chosen: `chcon` through `Tools`, a program run for a write of the home; and
      the label on the directory alone, which leaves its files unread.

57. **The shared label is accepted everywhere** (Q21 (a)). On a host with SELinux the
    files of the home carry a label that every container of the host may read: the
    `z` option on the kernel container's binds of decision 15 gives it to the home
    whole, the credential directories among them (ADR-041, row R3-SELINUX-RENDER).
    SELinux adds no separation between instances or between an instance and the
    kernel's key. The guard is the closed directories and the mount namespace, as on
    a host without SELinux.
    - The option `Z` is never written on a bind of the home: not on the kernel
      container's binds of decision 15, and not on the bind of a unit (decision 56).
      With `Z` on the bind of the home every running instance loses its key until it
      is started again (the same row).
    - Decisions 14 and 43 each gain the sentence by a dated note. Decision 14 stands
      as written, with its effect said. No text claimed a separation by SELinux: the
      guard of decision 43 was the closed directories, and it still is.
    - With decision 56 the two answers are one rule: one shared label, written by the
      bind of the kernel container or by `aiopsctl`.
    - Not run for this answer: what the kernel image of the exit needs under SELinux.
    - Options (b) and (c) are not chosen: no directory of the home has a private
      label, `aiopsctl` labels no other path of the home, and the kernel container
      keeps its confinement.

58. **"The unit names no group of the host"** (Q22 (a), which is question Q23 of
    ADR-041, answered with its option (a) in the same set). The sentence of decision
    49, "the instance holds no group of the host", reads "the unit names no group of
    the host".
    - A runtime that keeps the user adds the site user's group to the process of the
      instance. Under rootless Podman with `--userns=keep-id` it is a supplementary
      group, whatever `--user` is given (ADR-041, rows R3-PODMAN-43 and
      R3-PODMAN-TARGETS). That group reaches no file through the one bind: the
      directory of the instance is the one bind, and no other path of the home has a
      mode with group bits.
    - Decision 43 keeps its sentence, that the second number of the unit's pair is
      not the group of the site user, which the runs do not contradict. Its note of
      this date names the answer.
    - `plugin start` reads no group of an instance and refuses no mapping for one:
      options (b) and (c) are not chosen, and rootless Podman with the user kept stays
      a mapping that qualifies (decision 14).
    - In ADR-041 the same words stand in decision 57 and in the notes at its decisions
      24 and 44. The record of the owner's answer to question Q23 of that ADR rewords
      them, and this record edits no line of ADR-041.
    - The recommendations of questions Q9 and Q15 and the list "Left to later
      commits" of the section "Owner answers of 2026-11-27" hold the words "no group
      of the host" as text of their date. They are read with this decision.

59. **A unit runs on Podman at S2b, and a rendering of decision 32 for Podman is found
    and run before this part is accepted** (Q23 (b)). The record recommended (a), and
    the owner chose (b).
    - Units on Podman stay in S2b. Decision 14 is not narrowed: rootless Podman with
      the user kept qualifies as written, for a site with remote code as for any
      other, and `plugin start` states no limit for Podman.
    - **What the part waits for.** A rendering of the network of decision 32 for
      Podman is found, and it is run, with the unit of the system's service manager
      over Podman, which was not run either (ADR-041, row R3-PODMAN-TARGETS). The part
      is not marked accepted before that run is recorded and holds.
    - **What the run has to show,** by the texts that it serves:
      1. the reading of row N-PODMAN again, by itself: under every option of Q23 that
         reading is run again before it is recorded as a result;
      2. a network of an instance on Podman in which the host holds no address that
         the instance reaches, with points 1 to 3 of decision 32 asserted from inside
         the instance. The two gateway-mode options of the template are Docker's and
         change nothing on Podman (row N-PODMAN), so the rendering names settings of
         Podman;
      3. what Podman reports of that network. `plugin start` and the systemd unit
         judge a network by what the runtime reports, and `plugin start` refuses
         where a point is not reported (decisions 36 and 50);
      4. the unit of the system's service manager over Podman: it creates the network
         where it is absent, checks a network that it finds, starts the instance, and
         fails to start on a network that is not the network of decision 32, as rows
         N-UNIT and N-BAD-NET show on Docker.
    - **What the answer does not name.** Every row of decision 39 was run on Docker,
      both templates name the program `docker`, and install renders both targets with
      no container runtime at hand (decisions 25 and 31). Decision 24 holds the rule
      for another runtime: it qualifies when it takes the same commands and gives
      what decision 39 lists. The record of the run says which rows of decision 39 it
      made on Podman, and this part claims of a unit on Podman only what a recorded
      row shows.
    - **If no rendering holds,** the point comes back to the owner, with the lines
      that an answer would edit (ADR-063 decision 33). A rendering that holds only
      where a written line changes, as the program that a template names or the one
      template for every runtime, is put to the owner in the same way. The record of
      the run does not make that change.
    - Until the run, decisions 32, 33 and 36 stand as written. `plugin start` refuses
      the network that Podman makes from the template as it stands (decision 36), so
      no instance runs unfenced meanwhile.
    - No line is edited for this answer but the status of the part and a dated note
      at decision 32. The edit that option (a) named, of decision 14 and of the words
      of `plugin start`, is not made.
    - The run is recorded in a dated section of this part, as the two sections of
      runs above are. The commit that follows it marks the part accepted or brings
      the point back to the owner.
    - Note of 2026-11-28: the run is recorded in the section "Run of decision 59 on
      Podman, recorded 2026-11-28". A rendering holds only on rootless Podman, under a
      reading that the owner has to accept, and two written lines do not hold on
      Podman as they stand: the attach of decision 45 and the program and the shape of
      the systemd unit of decision 31. By the bullet "If no rendering holds" the
      points come back to the owner as questions Q29 to Q31, and the part is not
      marked accepted.
    - Note of 2026-11-29 (the owner answers of that date, to questions Q29 to Q31;
      decisions 68 to 70). The owner accepted the reading of the run, and with it a
      limit of decision 14 for remote code on rootful Podman, against the words of the
      first bullet above that decision 14 is not narrowed (ADR-063 decision 33). A unit
      on Podman runs on the rootless Podman of the site user, the kernel container
      joins from an internal network of its own, and the systemd unit for Podman is a
      second file in the shape of row P4-UNIT. The part is not marked accepted by that
      record; the commit that marks it accepted follows it.

60. **The writers of the home that the owner's answers on ADR-041 and on the S2b part
    of ADR-061 name.** This adds to the table of decision 28, whose last bullets left
    three writers to those texts. The first record of this date left the edit to the
    commit that marks the part accepted. The command that renews the kernel's pair
    has a name since this set of answers, so the edit is made here. This part chooses
    nothing in it: each writer is the owner's answer on the ADR that owns the command.
    - **`plugin start`, after a revocation** (ADR-041 decisions 26 and 50, its
      question Q11 (a); ADR-061 decision 45). For an id whose pin is absent it makes a
      new pair, replaces the three files of `remote/instances/<plugin id>/` and writes
      the pin under `remote/pins/`, in its write phase and under the write lock. With
      a pin it writes none of them. It is what decision 28 calls "the command that
      writes a pin again after a revocation" and "the command that replaces a revoked
      pair", and it is the command of decision 35 after which a row of a second
      profile can be enabled again.
    - **`plugin renew-kernel`** (ADR-041 decision 43, its question Q4 (b); ADR-061
      decision 70, and the owner's answer of this set to its question Q20, option (a),
      which names the command). Under the write lock it replaces `remote/kernel/` and
      writes the new certificate of the kernel as `kernel.pem` into
      `remote/instances/<plugin id>/` of every installed remote plugin. It writes no
      pin, no pair of an instance, no line of the endpoint table and no unit file.
    - **What deletes `remote/kernel/`** is the `remove` of the site's last remote
      plugin (ADR-041 decision 25), in the order of decision 35.
    - Each writes through the operations library, under `write.lock` and with the
      snapshot, as decision 28 has every writer write. Each gives a file the mode of
      its path: 0600 under `remote/kernel/` and `remote/pins/` (decision 14), and 0644
      in the directory of an instance (decision 43).
    - `plugin enable` writes no credential. Of these paths it writes the attempt
      value of one line of the endpoint table (decision 53).
    - The table then names every writer that ADR-041 and the S2b part of ADR-061 give
      a path of the home at this date. The sentence "This part does not close the
      list of writers" stands for a text that adds one later, which enters by a dated
      note.
    - ADR-041 is not accepted at this record. The rows cite it as the head of this
      part says, and hold only until that text changes.

#### Addition proposed 2026-11-28: the definition `sidecars` and its static provider

- Status: **proposed 2026-11-28; accepted 2026-11-29 by the project owner**, with the
  owner answers of that date: (a) to each of questions Q24 to Q28 below, which the
  section "Owner answers of 2026-11-29" records as decisions 63 to 67. Decisions 61 and
  62 were proposed to the owner and waited on those questions. The word "Proposed" in
  their headings and the words "the text below uses its option (a)" are of the
  proposal, and the text stands as it was proposed. The status of the S2b part does not
  change with the addition, and the rule of the bullet "What they rest on" on ADR-041
  stands. They are the points that the first record of this date lists as left: the
  definition `sidecars` beyond `Endpoint` and `Report`, which ADR-041 decisions 36 and
  39 send to this part and which no text fixed. One more point is put with them, the
  case of a row that is enabled and PENDING because the table held no line of its
  instance when the process booted (question Q24).
- What they block: the definition package `sdk/def/sidecars/v0`, the row
  `sidecars-static` and the proxy, in groups 2 and 3 of ADR-063 decision 30. The part
  itself waits for the run of decision 59.
- What they rest on: ADR-063 decision 39, which builds the definition and the row at
  S2b; ADR-041 decisions 18, 42 and 49, which fix the two methods, the report, the
  timer and the path by which a provider asks for a check again; and decisions 29, 53
  and 54 of this part. ADR-041 is not accepted, and where its accepted text differs
  from what is assumed here, the decision is corrected by a dated note before its code
  merges.
  Note of 2026-11-29, with the acceptance of ADR-041 on that date (its section "Reading
  of the records of the owner answers of 2026-11-29, and acceptance"): ADR-041 is
  accepted, provisional. That reading read its record of the owner answers of
  2026-11-29 against the record of the same answers here, decisions 63 to 70, and
  found no difference, so no decision of this part is corrected for it. The lines of
  this part that cite ADR-041 as not accepted, in the citations at the head of the
  part, at decision 60 and in this bullet, are dated text and stand as of their dates.
- What was run and what was read. Nothing was run for this proposal. Read at
  `bbfd839`: `sdk/kernel/key.go:158`, `:236`, `:272`, `:320` and `:381`,
  `sdk/kernel/root.go:406` and `:442`, `plugins/reload-socket/plugin.go:82-88`, and the
  `definition.yaml` of each definition under `sdk/def/`.
- Where a point is a choice, the decision names its question and uses the words of the
  recommended option, as ADR-061 decision 70 does. Nothing is chosen by this record.

61. **Proposed: the definition `sidecars`, in its process form.** ADR-063 decision 39
    builds it at S2b "with its fake, its suite and its `definition.yaml`", ADR-041
    decision 18 fixes its two methods, and `03:113` holds its contract. What follows
    is the rest.
    - **The package and its file.** `sdk/def/sidecars/v0`, in the layout of ADR-060
      decision 7: `key: sidecars`; `version: "0.1"`; `class: {provider: open, consumer:
      open}`, the class `-` of `03:113`; `remote: "no"`, since a remote plugin provides
      no key (`03:493`) and the consumer is a row in the process; `suite: 1`; and no
      hook. `stability` is `preview`. No written line gives that value: every
      definition of the tree has it but the two toy registries, which are
      `experimental` (ADR-060 decision 39). It is one of the values of question Q28.
    - **The process form alone.** The bound view `sidecars.Bound`, the leader and an
      instance per tenant stay with their steps (ADR-063 decision 39; ADR-041 decision
      36).
    - **The interface** has the two methods of ADR-041 decision 18 and no third.
      `Endpoint(name)` returns the address and the attempt value of the line of that
      name. `Report(name, attempt)` returns nothing. The definition holds one error,
      proposed under the name `ErrNotReady`: `Endpoint` returns an error that matches
      it for a name that is not ready at that lookup. A provider dials or probes
      nothing on either call.
    - **Which instance a consumer waits for** is question Q25, and the text below
      uses its option (a). The key declares an intercept config type that holds a
      list of instance names. A consumer declares its need of `sidecars` with that
      config (`NeedWith`, `07:193`), and the provider reads it from the caller that
      the kernel hands its availability check (`Available`, `07:186`; `Intercepts`,
      `07:195`). The check admits a consumer while every instance that it names is
      ready, so a consumer whose instance is not ready is PENDING and never FAILED
      (`03:113`). The provider provides a view for each consumer (`ProvideFor`,
      `07:190`), and `Endpoint` and `Report` of a name that the consumer did not
      declare are refused, so no consumer reaches an endpoint past its check. A
      consumer that names no instance is admitted while the provider is ACTIVE and
      can look nothing up.
    - **"Ready" is the provider's word.** The definition says that a provider admits
      a consumer while each instance that it names is ready, and that it asks for the
      check again by the path of ADR-041 decision 49. What `sidecars-static` calls
      ready is decision 62.
    - **The fake** is a static table (`07:1456`), in memory. A test sets and removes
      its lines, each with an attempt value, and reads the reports that it was given.
      It holds a report against the attempt value that the report names, as a
      provider does. It runs no timer and reads no file: a test moves it by calls.
    - **The suite,** revision 1, runs against a provider that the factory of the test
      mounts, as the suites of the other definitions do, and the fake passes it. Its
      cases:
      1. a consumer that names an instance with a line is admitted, and `Endpoint`
         returns the address and the attempt value of that line;
      2. a consumer that names an instance with no line is PENDING and not FAILED, and
         it is admitted at the check that follows the line;
      3. after `Report(name, attempt)` with the attempt value of the line, the
         consumer is not admitted at the next check, and it is admitted again once
         the line holds another attempt value;
      4. a report that names an attempt value other than the line's withdraws
         nothing;
      5. of two consumers that name two instances, a report on one leaves the other
         admitted;
      6. `Endpoint` of a name that is not ready returns an error that matches
         `ErrNotReady`, and `Endpoint` of a name that the consumer did not declare is
         refused.
    - **What the suite does not hold.** It moves no clock. The waits of the timer,
      from 5 s to 60 s (ADR-041 decision 18), are cases of `sidecars-static` on the
      fake of `clock` (decision 62).
    - **Not fixed here.** How the fake, and the factory of the suite, ask the kernel
      to run the check again. The key of ADR-041 decision 49 is bound to
      `aiops/sidecars-static` alone and is named with the minor of `launch` that adds
      it. Whether a fake of `sidecars` joins that list, or a test asks through the
      test kernel, is fixed with that minor, before the definition merges.

62. **Proposed: what `sidecars-static` reads, and what it calls ready.** Decision 29
    left three things to the row. Decision 53 took when it reads the file, and
    decision 54 the lookup. The two others follow, with two cases that no text holds
    yet.
    - **The path** is question Q26, and the text below uses its option (a). The row
      reads the home from the key `cmdline` of `launch`, as `reload-socket` does for
      `run/` (`plugins/reload-socket/plugin.go:82-88`), and joins the file name
      `sidecars.json`, a constant of the definition package. A kernel container has
      the home bound at its own path and `AIOPS_HOME` set to it (decision 15), so the
      path is the same for both forms of the kernel. With no home the row fails at
      its load and names what it lacks. The row then injects three keys: `clock`, the
      key of ADR-041 decision 49, and `cmdline`. `03:113` and the note at ADR-063
      decision 39 name the first two.
    - **Ready.** At a check or at a lookup an instance is ready when the table, as
      read for that answer (decisions 53 and 54), holds a line of its name, and the
      row holds no report against the attempt value of that line, or holds one whose
      wait has passed (ADR-041 decision 18). The row reads nothing else: no pin, no
      unit file, no container and no listener. It never dials or probes.
    - **The closed form of the file.** The row accepts one JSON object with exactly
      the members `tableVersion`, which is 1, and `endpoints`. Each object of
      `endpoints` has exactly three members: a `name` that no other line has, an
      `address` of the form `<host>:<port>` (decision 29), and an `attempt` of the
      form of decision 55. `aiopsctl` writes no other form.
    - **A file that it cannot read, or that is not the closed form,** is question
      Q27, and the text below uses its option (a). At that answer no instance is
      ready. The row stays ACTIVE, every consumer that names an instance is PENDING,
      the row logs the path and the fault once for each fault, and it reads the file
      again at the next answer. An absent file stays an empty table and is no fault
      (decision 29).
    - **A name with no line** is question Q24, and the text below uses its option
      (a). The row holds each name that a check refused for want of a line, as it
      holds an instance that was reported, and asks the kernel for the check again on
      the waits of ADR-041 decision 18: 5 s after the refusal, doubling to 60 s while
      the line stays missing. Each request costs one read of the file and, while the
      line is missing, no load and no dial. A line that `plugin start` writes for a
      row that is already enabled is then answered within a minute, with no command
      and no new start of the process.
    - **A lookup that finds no line.** By decision 54 a lookup reads the file again,
      and a `remove` or a restored file may have taken the line since the check.
      `Endpoint` then returns the error `ErrNotReady`, and the row asks the kernel for
      the check again, which refuses the consumer. What the proxy does with that
      error is ADR-041's, and the list below asks it.
    - **What it logs.** A report and a return once each (ADR-041 decision 18), a name
      with no line once, and a fault of the file once for each fault.
    - **Cases,** beside the suite and the cases of decisions 41, 53 and 54, each with
      a test that fails on its base (ADR-063 decision 29): the waits of the timer on
      the fake of `clock`, as ADR-041 decision 18 has them; with question Q24 (a), a
      process that booted with a row enabled and no line of its instance admits the
      row within one wait after the line is written, with no command; a file that is
      not the closed form leaves every such row PENDING and none FAILED, and the
      answer that follows its repair admits; and the row with no home fails at its
      load.

#### Questions for the owner after the second set of answers

Each question gives its options, the recommended one, why, and what it blocks. None
holds the run of decision 59.

**Q24. What makes the kernel check again for a row whose instance had no line in the
table?** A process runs a profile in which a remote row is enabled, and at its boot the
endpoint table held no line of that row's instance. The availability check of
`sidecars` refused the proxy, and the row is PENDING. Nothing was dialled, so no report
exists, and the timer of ADR-041 decision 18 runs after a report alone. The operator
runs `plugin start <id>`, which writes the missing line (ADR-061 decision 60) and
reaches no running process (ADR-062 decision 15). The kernel runs a check again only
after a notification for the key (ADR-041 decision 18), and the row does not watch the
file (decision 53, point 5). `plugin enable` of a row that is already enabled changes
no composition (ADR-041 decision 18). As the texts stand, nothing asks for the next
check, and the row stays PENDING until the process is started again. The commands
alone do not make this state: install writes the line with the unit, and `remove`
deletes it only when no profile names the id (decision 35). It follows a table that
was lost, restored from an older copy or edited by hand, which is the case that
ADR-061 decision 60 gives `plugin start` its write for.
- (a) The timer of the row covers it. `sidecars-static` holds each name that a check
  refused for want of a line and asks the kernel for the check again on the waits of
  ADR-041 decision 18, 5 s doubling to 60 s, through the key of ADR-041 decision 49.
  Each request is one read of a small file, with no load and no dial while the line is
  missing. A line that comes back is answered within a minute with no command. It
  adds a case to "what clears a report" of ADR-041 decision 18, which gains a dated
  note, and `03:113` gains the words. The row gains no inject. An enabled row whose
  instance never gets a line costs one request and one read a minute for as long as
  the process runs.
- (b) Nothing is added, and the case is recorded as a known ceiling beside the one of
  ADR-041 decision 18. The operator starts the process again, or disables the row,
  starts the instance and enables the row, which makes a new pair. The note `the
  endpoint of <id> was written again` of `plugin start` (ADR-061 decision 45) gains
  the sentence that a process which already runs the row reads the line at its next
  start.
- (c) `plugin start` tells the running process to check again, by a new request on the
  reload socket. ADR-062 decision 15 keeps the socket to the submissions of four
  commands until S6a, so this changes that decision and the wire of `reload`.
- (d) The row watches the file. This reverses point 5 of decision 53 and adds a
  watcher of the host to a row that reads one file.
- Recommended: (a). It uses the timer and the key that the owner accepted for an
  instance that does not answer, and changes no wire and no kernel code. A line that
  comes back is then "picked up within a minute with no command", as ADR-041 decision
  18 has it for an instance that comes back. (b) leaves a row PENDING with
  no way back but a restart, after the command that `plugin enable` prints has been
  followed. Blocks: `sidecars-static`.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 63.

**Q25. How does a provider of `sidecars` tell which instance a consumer waits for?**
ADR-041 decisions 36 and 39 send the point here. The kernel hands an availability check
the context of the consumer and nothing else (`sdk/kernel/key.go:236`;
`sdk/kernel/root.go:442`), and no call of the SDK gives a provider the plugin id of its
caller.
- (a) The consumer says it in its need. The key declares an intercept config type
  (`sdk/kernel/key.go:158`), a list of instance names. A consumer declares its need
  with `NeedWith` (`:320`), and the provider reads the names with `Intercepts` (`:381`)
  from the caller of its check and of its view (`sdk/kernel/root.go:406`). The kernel
  does not change. A name is whatever the table holds: a plugin id, or the role name
  of an upstream process (decision 29). One thing was read and not run: that the
  proxy, a row built from the manifest at install (`03:490`), can declare its need
  with the plugin id of its own artifact. ADR-041 owns the proxy and is asked for it.
- (b) The kernel tells the provider the plugin id of the caller, by a new read of the
  caller's context. That is an addition to ADR-034, against "no kernel change is
  planned" (ADR-063 decision 3). The name of an instance is then always a plugin id,
  which the role name of an upstream process is not.
- (c) The check is not per instance: the provider admits every consumer, and
  `Endpoint` returns an error for an instance that is not ready. A consumer then fails
  or holds itself back, so "its consumer is PENDING and never FAILED" of `03:113` is
  weakened, and the unload by the check of ADR-041 decision 18 is lost. It needs the
  owner's word (ADR-063 decision 33).
- Recommended: (a). It is the one way that the SDK already gives, it serves the names
  of both kinds, and it keeps the PENDING of `03:113`. Blocks: the definition, in
  group 2, with `sidecars-static` and the proxy.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 64.

**Q26. How does `sidecars-static` learn the path of the endpoint table?** Decision 29
leaves it to the row. The table is `$AIOPS_HOME/sidecars.json` (decision 29), and a
kernel container has the home at the same path as the host (decision 15).
- (a) From the home, as `reload-socket` learns `run/`
  (`plugins/reload-socket/plugin.go:82-88`): the row injects the key `cmdline` of
  `launch`, reads the home from it, and joins a constant file name of the definition
  package. `cmdline` is open to every consumer, so no binding list changes. The row
  then injects three keys, and `03:113` and the note at ADR-063 decision 39, which
  name `clock` and the key of ADR-041 decision 49, gain `cmdline`.
- (b) From the config of the row: a required key `path`, set where the row is listed.
  A bundle is the same on every host and cannot hold the home, and `${env:}` reads the
  `AIOPS_REF_*` variables alone (decision 15), so an operator sets a variable or a
  site layer on each host, and a wrong value reads another file with no refusal.
- (c) From boot, by a new field of a key of `launch`. It is a third thing in the minor
  of `launch` at S2b, for one consumer.
- Recommended: (a). A row of the release already learns a path of the home this way,
  and nothing is added to `launch` or to a bundle. Its cost is the third inject and
  two lines that list the injects. Blocks: `sidecars-static`.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 65.

**Q27. What does `sidecars-static` answer on a table that it cannot read, or that is
not the closed form?** Decision 53 leaves it to the row. `aiopsctl` writes the file
whole, in one form, and replaces it by a rename (decision 29), so such a file was
edited by hand or damaged. The row reads it at an answer and not at its load
(decisions 53 and 54), so the fault is found while the row is ACTIVE.
- (a) No instance is ready at that answer. The row stays ACTIVE, every consumer that
  names an instance is PENDING, the row logs the path and the fault once for each
  fault, and the next answer reads the file again. A repaired file is answered at the
  next check, which with Q24 (a) comes within a minute.
- (b) The row fails. It is FAILED, `restart-policy` retries it, and its consumers are
  PENDING for want of an ACTIVE provider. A fault found at an answer has to fail a row
  that is ACTIVE, and of an ACTIVE fiber that fails, ADR-041 decision 18 says that no
  test shows it yet. The fault of one file then shows as a failed row of the release.
- (c) The row skips a line that it cannot read and answers from the others. A fault is
  then answered as a missing line, and a table that was half edited serves in part.
- Recommended: (a). The file has one writer and one form, so any other form is
  refused whole and no address of a damaged file is dialled. The PENDING of `03:113`
  holds, and the row needs no way to fail outside its load. Blocks: `sidecars-static`.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 66.

**Q28. Are the values of the definition accepted as proposed?** No written line gives
them, and decisions 61 and 62 propose each: `stability: preview`, the version `0.1`
and the suite revision 1; the error name `ErrNotReady`; the file name of the table as
a constant of the definition package; the fake as decision 61 has it; the six cases of
the suite; and the closed form of the file in decision 62.
- (a) As proposed.
- (b) The owner names another value, and the decision takes it by a dated note.
- Recommended: (a). `preview` is the stability of every definition of the tree but
  the two toy registries, and the rest follows the two methods that ADR-041 decision
  18 fixes and the form that decisions 29 and 55 give the file. Blocks: the
  definition package, in group 2.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 67.

#### What this record asks of the other texts

No line of ADR-041 or ADR-061 is edited with this record. Each point below is made by
the record of that text, or by a dated note there before the code that it governs
merges.

- ADR-041, by the record of the owner's answer to its question Q23: "the unit names
  no group of the host" in its decision 57 and in the notes at its decisions 24 and
  44 (decision 58).
- ADR-041, with question Q24 (a): a dated note at "what clears a report" of its
  decision 18, that the provider also asks for the check again for a name with no
  line. With question Q25 (a): that the proxy declares its need of `sidecars` with
  the plugin id of its artifact. With decisions 54 and 62: that the proxy treats
  `ErrNotReady` from `Endpoint` as an instance that is not answering, with no report,
  and never as a denial. With the minor of `launch` that adds the key of its decision
  49: whether a fake of `sidecars` is on the list of that key (decision 61).
- The S2b part of ADR-061, at its decision 45: that `plugin start` writes the label of
  decision 56 at every run, with the points that decision 56 lists as not fixed. At
  its decision 70: whether `plugin renew-kernel` labels the `kernel.pem` that it
  writes, or its restart labels the directory as `plugin start` does. For decision
  59: no sentence of `plugin start` on a limit for Podman, since option (a) of Q23 is
  not chosen.
- ADR-063 decision 39 and `03:113`, with question Q26 (a): `cmdline` among the injects
  of `sidecars-static`.

#### Edits made with this record, and left

Made, in this file: the status of this part, at the head of the file and at the head
of the part, with a note at its list of proposed values; in the table of decision 28,
the writers of decision 60 in the rows of `remote/kernel/`, `remote/pins/` and
`remote/instances/<plugin id>/`, with a note at the bullet on the list of writers;
dated notes at decision 14 (decisions 56 and 57), decision 29 (decisions 54 and 55),
decision 30 (decision 56), decision 32 (decision 59), decision 43 (decisions 57 and
58), decision 49 (decision 58) and decision 53 (decisions 54 and 55); the answer under
each of the questions Q19 to Q23; a note after the list "Also taken by the revision of
this part" and after the last list of the section "Runs after the answers of
2026-11-28"; and this section. The row of ADR-047 in the ADR table of `08` §3 names
this record and what the part waits for. No other line of `docs/architecture/` is
edited: no chosen option names one, and no line there states the label of a bind or
the group of an instance.

Not made, since the owner chose another option: the limit of decision 14 for a site
with remote code and the words of `plugin start` on Podman (Q23 (a)); a label option
in either template (Q20 (b)); and a copy of the table in the row (Q19 (b)).

Left, each named:

- the record of the run of decision 59, as a dated section of this part, and after it
  the commit that marks the part accepted or brings the point back to the owner. That
  commit makes every edit of the section "Edits on acceptance of the S2b part" that
  no chosen option names, as the records of 2026-11-27 and of 2026-11-28 list them;
- the points that decision 56 lists as not fixed, by a dated note before install of
  remote code and `plugin start` merge;
- the owner's answers to questions Q24 to Q28, and with them decisions 61 and 62 as
  the answers have them, before `sidecars-static` and the proxy merge;
- what the list above asks of ADR-041, of the S2b part of ADR-061, of ADR-063 decision
  39 and of `03:113`, each in its own text.

Note of 2026-11-28, after the run of decision 59: the first item of the list above is
made by the section "Run of decision 59 on Podman, recorded 2026-11-28". The part is
not marked accepted: the run brings three points back to the owner, questions Q29 to
Q31 of that section.

Note of 2026-11-29: the owner answers of that date make the third item of the list
above. Q24 to Q28 are answered with (a), and decisions 61 and 62 are accepted as they
were proposed (decisions 63 to 67). The items of the list "What this record asks of
the other texts" stand, with the options that they name now chosen; the item on
ADR-063 decision 39 and `03:113` is made by that record.

### Run of decision 59 on Podman, recorded 2026-11-28

Note of 2026-11-28. A throwaway run was made on that date, after the second set of the
owner's answers, on the tree of commit `c6cd3f5`. It is the run that decision 59 asks
for: the reading of row N-PODMAN again by itself, a rendering of the network of decision
32 for Podman with points 1 to 3 asserted from inside the instance, what Podman reports
of that network, and the unit of the system's service manager over Podman. It also ran
the label of decision 56 with a program in the place of `chcon`. Everything ran in one
throwaway virtual machine. The run committed nothing and edited no file of the
repository. The machine, with every container, network, unit, user and file of the run
in it, was removed with its disk; nothing was made on the container runtime of the
local machine; and the one thing left there is what the build of the label program put
in the local build cache of Go. A row "holds" when the run showed what its second
column asks, "fails" when it showed otherwise, and "not run" where only a generator ran;
nothing is inferred for what was not run. The rows are named by the point of decision 59
that they serve: P1 the reading again, P2 a network for a unit, P3 what Podman reports,
P4 the unit, and P5 the label of decision 56.

**The part is not marked accepted by this record.** One rendering of decision 32 holds,
and only on the rootless Podman of the site user, under a reading that the owner has to
accept: the network has a gateway address, which the resolver of the runtime needs, and
that address lies in the network namespace of the runtime and not in that of the host.
On rootful Podman no setting of the runtime holds. Two written lines do not hold on
Podman as they stand: a kernel container that started in the no-network mode cannot be
attached (decision 45), and the systemd unit runs only in a shape that names the site
user (decision 31). By decision 59 the three points come back to the owner:

- the network of a unit on Podman, and what `plugin start` and the systemd unit check
  on it: question Q29;
- how the kernel container joins the network of a unit on Podman: question Q30;
- how the two templates are rendered for Podman: question Q31.

The answers to Q20 and Q21 hold as worded (rows P5-LABEL and P5-RESTORECON). Until the
owner answers, decisions 31 to 33, 36 and 45 stand as written, and `plugin start`
refuses every network that Podman makes, since Podman reports no point from which it can
read that the host holds no address in it (decision 36; row P3-CHECK). No instance runs
unfenced meanwhile.

#### Versions and stand-ins

- **The machine.** Fedora Cloud Base 45, the image
  `Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2` with the SHA-256
  `50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0`, equal to the
  value in the checksum file of the release, which carries a good signature of the
  Fedora 45 release key, fingerprint `4F50A6114CD5C6976A7F1179655A4B02F577861E`. QEMU
  10.2.1 with KVM on the local machine, Ubuntu 26.04.1 on Linux 7.0.0-44, with
  user-mode networking, one SSH port forwarded on the loopback address and a cloud-init
  seed, and no libvirt.
- **In the machine, as the image ships it.** Kernel 7.2.11-300.fc45; systemd 262-3 as
  its init; SELinux enforcing with the policy `targeted`, `selinux-policy-targeted`
  45.23-1 and `container-selinux` 2.251.0-1; Podman 6.1.3, netavark 2.1.0,
  aardvark-dns 2.1.0, crun 1.29.1, conmon 2.2.1 and pasta 0^20260728.gf8df3f1-2;
  nftables 1.1.6-4. The firewall backend of netavark is nftables, which writes the
  table `inet netavark`; firewalld and iptables are not installed. `podman info` lists
  the drivers bridge, macvlan and ipvlan, and no plugin of netavark is installed.
- **Users.** Root; the site user, who owns the home and runs rootless Podman with pasta
  as its network command; and another local user. The rows after P1-ROOTLESS ran with
  lingering on for the site user, but P4-REBOOT.
- **Listeners of the host,** on every address of IPv4 and IPv6: root's on port 8099,
  the site user's on 8098 and the other user's on 8097.
- **Stand-ins.** The instance is an image built in the machine from
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`,
  with a listener on port 7443 that reads its key at its start and a probe that dials
  and looks names up, run by its local id. The kernel container is a sleeping container
  of the same image, bound to the home in the form of decision 15. No TLS ran. No
  template, no `aiopsctl`, no `plugin start` and no Compose was used. The check of row
  3 is a Python program on the standard library that calls `podman` and `ip -j addr`
  and writes nothing; the check of the unit is a shell line with the unit name written
  into it; and the label of row 5 is written by a Go program of about 60 lines on the
  standard library, `syscall.Getxattr` and `syscall.Setxattr` on `security.selinux`,
  built on the local machine with Go `go1.26.8` and `CGO_ENABLED=0 go build -trimpath`.
  The forms of the templates are the renderings that rows 7 and 9 of decision 39 and
  row N-UNIT record.
- **Targets outside.** One public address on port 443 and one public name.

#### The reading again, and a network of a unit on Podman (decision 32)

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| P1-ROOTFUL | The reading of row N-PODMAN again by itself, rootful: an internal network of Podman has a gateway address that the host holds, and an instance on it reaches a listener of the host on that address | Rootful Podman 6.1.3, netavark 2.1.0, aardvark-dns 2.1.0; the stand-in image | `sudo podman network create --internal <unit>`; `sudo podman network inspect <unit>`; `sudo podman run -d --name <unit> --network <unit> --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges -v <home>/remote/instances/<id>:/aiops/identity:ro,Z <image>`; `sudo podman exec <unit> python -I /app/probe.py show` with dials to `<unit>:7443`, to the gateway address on ports 8099, 8098 and 8097, to the link-local address of the bridge on 8099, to the address of the machine on 8099, to the public address on 443 and to the gateway address on 53, and lookups of `<unit>`, of the public name and of `host.containers.internal`; `ip -br addr`; `sudo nft list ruleset`; `sudo ss -lntup`. Control: the same dials from a container on `sudo podman network create <plain network>` | holds | The reading is reproduced. The network reports the driver `bridge`, `internal` true, `dns_enabled` true, `ipv6_enabled` false, one subnet and a gateway. In the network namespace of the host the bridge `podman1` holds the gateway address and an IPv6 link-local address, and aardvark-dns, run by root, listens on the gateway address, port 53, UDP and TCP. From inside the instance the gateway address connected to all three listeners of the host, root's, the site user's and the other user's, and the link-local address of the bridge connected to root's; the address of the machine and the public address failed with `Network is unreachable`; the one route is the instance's own subnet with no gateway; its own name resolved and connected on 7443; the public name did not resolve; `/etc/hosts` of the instance maps `host.containers.internal` and `host.docker.internal` to the gateway address. The ruleset of nftables was empty with the internal network alone: netavark writes no rule for it. Control: from a plain network the address of the machine connected, the public name resolved, and the table `inet netavark` appeared. On rootful Podman point 2 of decision 32 fails, as N-PODMAN recorded |
| P1-ROOTLESS | The same reading, rootless, as the site user | As P1-ROOTFUL; rootless Podman 6.1.3 with pasta as its network command | `podman network create --internal <unit>`; the instance as in P1-ROOTFUL without `sudo`; `podman unshare --rootless-netns ip -br addr`, `ss -lntup` and `nft list ruleset`; `systemd-run --user podman unshare --rootless-netns python3 -I <run directory>/lst.py 8096 rootless-netns`; the dials of P1-ROOTFUL from the instance, and to the gateway address and the link-local address of the bridge on 8096, and to the address that pasta maps to the host on 8099 | holds | The reading is reproduced. The network reports the same fields as the rootful one, a gateway address among them. The bridge and the gateway address are not in the network namespace of the host: `ip -br addr` on the host shows no such interface. They are in the rootless network namespace of the site user, where the one listener is the site user's aardvark-dns on the gateway address, port 53, and the ruleset of nftables is empty. From inside the instance the gateway address and the link-local address of the bridge answered `Connection refused` on the ports of the three listeners of the host; the address of the machine, the address that pasta maps to the host and the public address failed with `Network is unreachable`; the public name did not resolve; its own name resolved and connected. A listener that the site user starts inside the rootless network namespace was reached on the gateway address and on the link-local address. `/etc/hosts` maps `host.containers.internal` to the address that pasta maps to the host, which the instance cannot reach. With lingering off for the site user the container was killed, exit 137, when the last session of that user ended; the later rows ran after `loginctl enable-linger` |
| P1-ROOTLESS-HOST | What "the host" is for a rootless network: whether a process of the host, of the site user or of another user reaches the instance | As P1-ROOTLESS | `sudo python3 -I <run directory>/probe.py dial=<address of the instance>:7443`; the same as the site user; `ip route get <address of the instance>`. As the other user: the same dial, `ls /run/user/<uid of the site user>`, `nsenter -t <pid of the site user's aardvark-dns> -n true`, `nsenter -t <pid> -U -n true`, and the dial from that user's own `podman unshare --rootless-netns`. As the site user: `podman unshare --rootless-netns python3 -I <run directory>/probe.py` with dials to the instance on 7443, to the address that pasta maps to the host on 8099 and to the public address on 443. `sudo nsenter -t <pid> -n python3 -I <run directory>/probe.py dial=<address of the instance>:7443` | holds | From the network namespace of the host, as root and as the site user: `timed out`; the route to the address of the instance is the default route of the machine, out of its outward interface. The other user: `timed out`; `Permission denied` on the runtime directory of the site user, of mode 0700; `Operation not permitted` for both forms of `nsenter`; and `timed out` from that user's own rootless namespace. The site user through `podman unshare --rootless-netns`: connected to the instance, and from there the listener of the host on the address that pasta maps and the public address connected too, so that namespace has a way out and the instance does not. Root through `nsenter`: connected. For a rootless network "the host" is therefore the rootless network namespace of the site user. What runs there is the resolver of the runtime and whatever the site user or root puts there on purpose; no other user and no process in the namespace of the host reaches the instance or is reached by it |
| P2-BRIDGE-OPTIONS | The bridge driver with the resolver on and the options `isolate=strict`, `isolate=true` and `no_default_route=true` | As P1-ROOTFUL, rootful and rootless | `podman network create --internal -o isolate=strict <unit>`; the same with `-o isolate=true`, and with `-o no_default_route=true`. On each, the instance of P1-ROOTFUL and a kernel stand-in started on the network, `podman run -d --name <kernel> --network <unit> --user <uid>:<gid> -v <home>:<home>:ro,z -v <home>/run:<home>/run:z <image> sleep 3600`, with `--userns=keep-id` in the place of `--user` when rootless; the dials of P1-ROOTFUL from both | fails | No option changes the reading. With each of the three the network reports a gateway and the bridge holds it. Rootful: the instance connected to root's listener of the host on the gateway address and on the link-local address, and so did the kernel stand-in, and the host connected to the instance on 7443. Rootless: as P1-ROOTLESS, only a listener inside the rootless namespace answered. In every case the kernel stand-in resolved the unit name and connected on 7443, the instance resolved the kernel stand-in as a member, and neither had a route out. `isolate` concerns traffic between bridge networks, `strict` is already the default at this version, and `no_default_route` removes a route that an internal network does not have |
| P2-NO-RESOLVER | A bridge network with no gateway, by `--disable-dns` and by `--ipam-driver none`, and what then resolves the unit name | As P1-ROOTFUL, rootful and rootless | `podman network create --internal --disable-dns <unit>`; `podman network create --internal --ipam-driver none <unit>`; the instance, the kernel stand-in and the dials of P2-BRIDGE-OPTIONS | fails | `--disable-dns`: the network reports no gateway and `dns_enabled` false; the bridge holds no IPv4 address and one IPv6 link-local address; the instance has its subnet route alone and takes the first address of the subnet. The listeners of the host on IPv4 cannot be dialled, but the link-local address of the bridge connected to root's listener of the host when rootful, and to the listener inside the rootless namespace when rootless: the interface of the instance keeps IPv6, unlike Docker's mode `isolated`. Nothing resolves the unit name: the kernel stand-in got `Temporary failure in name resolution`, its `resolv.conf` names the upstream server of the machine, which it cannot reach, and its `/etc/hosts` holds its own name alone; by address it connected on 7443. The instance resolves its own name from its own `/etc/hosts`. Rootful, the host no longer reached the instance. `--ipam-driver none`: no subnet, no address in either container, nothing resolves and nothing connects over IPv4; the link-local address of the bridge still connected to the listener of the host |
| P2-UNMANAGED | The bridge mode `unmanaged`, on a bridge made beforehand with no address at all | As P1-ROOTFUL, rootful | `sudo ip link add <bridge> type bridge`; `sudo ip link set dev <bridge> addrgenmode none`; `sudo ip link set <bridge> up`; `sudo podman network create --internal -o mode=unmanaged --interface-name <bridge> <unit>`; the same with `--disable-dns`; the instance, the kernel stand-in and the dials of P2-BRIDGE-OPTIONS | fails | With the resolver on, no container starts: `netavark: bridge '<bridge>' in unmanaged mode has no usable IP addresses. Aardvark-dns requires at least one address (should not be an IPv6 link-local address) to bind to. Please add an IP address or disable DNS for this network (--disable-dns).` That is netavark's own statement of the limit: the resolver of the runtime needs an address on the bridge, in the namespace where the networks live. With `--disable-dns` the containers start, the bridge holds no address of any family, the instance has no route out and no address of the host to dial, the host does not reach the instance, the kernel stand-in connects by address, and the unit name does not resolve |
| P2-VRF | The bridge option `vrf`: the bridge in a routing domain of its own, so that a listener of the host on every address would not answer on the gateway address | As P1-ROOTFUL, rootful; `net.ipv4.tcp_l3mdev_accept` and `udp_l3mdev_accept` are 0 | `sudo ip link add <vrf> type vrf table 4242`; `sudo ip link set <vrf> up`; `sudo podman network create --internal -o vrf=<vrf> <unit>`; `sudo podman run -d --name <unit> --network <unit> ...` | fails | The network is created and reports the option. No container starts on it: `netavark: error while applying dns entries: aardvark-dns failed to start: Error starting server failed to bind udp listener on <gateway address>:53: IO error: Cannot assign requested address (os error 99)`. The resolver cannot bind an address that lies in the other routing domain. Without the resolver the case is P2-NO-RESOLVER |
| P2-MACVLAN-IPVLAN | The drivers macvlan and ipvlan, internal, on a dummy parent | As P1-ROOTFUL, rootful and rootless | `sudo ip link add <dummy> type dummy`; `sudo ip link set <dummy> up`; `sudo podman network create -d macvlan --internal -o parent=<dummy> --subnet <subnet> <unit>`; the same with `-d ipvlan`, mode l2; the instance, the kernel stand-in and the dials of P2-BRIDGE-OPTIONS. Rootless: the dummy made with `podman unshare --rootless-netns ip link add <dummy> type dummy`, then `podman network create ...` as the site user, and again from inside `podman unshare --rootless-netns` | fails | Rootful, both drivers: the network reports `internal` true, `dns_enabled` false and no gateway; the dummy holds an IPv6 link-local address alone, and a dial from the instance to it timed out; the address of the machine and the public address failed with `Network is unreachable`; the host did not reach the instance; the kernel stand-in connected on 7443 by address. The host holds no address that the instance reaches, and nothing resolves the unit name: these drivers have no resolver (the manual of the version: "for other drivers it is always disabled"). Rootless: `podman network create` fails with `netavark: parent interface <dummy> does not exist`, because it looks for the parent in the namespace of the host while the dummy is in the rootless one; created from inside `podman unshare --rootless-netns` it behaves as the rootful one, with no name resolved. The dummy is an interface that has to be made before the network, and in the rootless case it lasts only as long as the rootless namespace. Not run: ipvlan in the modes l3 and l3s |
| P2-SHARED-NETNS | A shared network namespace, and a pod, as decisions 32 and 33 would have to allow them | As P1-ROOTFUL, rootful and rootless | (a) `podman run -d --name <unit> --network none --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges -v <dir>:/aiops/identity:ro,z <image>`; `podman run -d --name <kernel> --network container:<unit> ... sleep 3600`; `podman exec <kernel> python -I /app/probe.py look=<unit> dial=<unit>:7443`; `podman network connect <second unit> <kernel>`; a listener of the kernel stand-in on its loopback address, dialled from the instance; `podman rm -f <unit>`. (b) `podman pod create --name <pod> --network none`, with `--userns=keep-id` when rootless; the instance and the kernel stand-in with `--pod <pod>`; the same probes; `podman network connect <second pod> <kernel>` | fails | (a) The instance has the loopback interface alone and no route out. The kernel stand-in does not resolve the unit name, `Temporary failure in name resolution`: the name is in the instance's `/etc/hosts`, not in the joiner's. It cannot join a second instance: `Error: "" is not supported: invalid network mode`. The instance connected to the listener on the kernel stand-in's loopback address, so point 4 of decision 32 does not hold. The instance cannot be removed while the kernel stand-in exists: `has dependent containers which must be removed before it`. (b) In the pod the kernel stand-in connects on the loopback address, port 7443, and does not resolve the unit name; a container is in one pod, a running container cannot join one, and `--userns=keep-id` is refused on a container that joins a pod, `cannot set user namespace mode when joining pod with infra container`. Neither form lets one kernel container reach two instances, or lets `plugin start` attach a kernel container that already runs |
| P2-STATIC | What would resolve the name on a network with no resolver: a fixed address of the instance, and a hosts entry written when the kernel container is created | As P1-ROOTFUL, rootful and rootless | `podman network create --internal --disable-dns --subnet <subnet> <unit>`; the instance of P1-ROOTFUL with `--ip <address> --sysctl net.ipv6.conf.all.disable_ipv6=1`; `podman run -d --name <kernel> --network <unit> --add-host <unit>:<address> ... sleep 3600`; the dials of P2-BRIDGE-OPTIONS; `podman run --rm --network none --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --sysctl net.ipv6.conf.all.disable_ipv6=1 <image> python -I -c <write 0 to /proc/sys/net/ipv6/conf/all/disable_ipv6>` | holds | Rootful and rootless alike: the bridge holds no IPv4 address; with IPv6 off in the instance the dial to the link-local address of the bridge fails with `Cannot assign requested address`; the instance has its subnet route alone and no route out; the host does not reach the instance; the kernel stand-in resolves the unit name from its `/etc/hosts` and connects on 7443. The instance cannot turn IPv6 on again, `Read-only file system`. This holds as a network and is not what the decisions describe: the name is resolved by a line that exists only if the kernel container is created after the address of the instance is known, Podman has no command that adds a hosts entry to a running container, each unit needs a subnet and an address chosen beforehand, and the fence against the link-local address rests on a setting of the container and not of the network. It would change decision 29, "a name that the runtime resolves", decision 33 and ADR-063 decision 27 |
| P2-FILTER | Outside netavark, rootful: the plain internal network with its resolver, and a filter table of the unit on the bridge of the network | As P1-ROOTFUL, rootful; nftables 1.1.6-4 | `sudo podman network create --internal --interface-name <bridge> <unit>`; a second container, `sudo podman run -d --name <published> -p 8095:7443 ... <image>`, on the default network; the instance and the kernel stand-in; then `sudo nft -f -` with `table inet <table of the unit> { chain input { type filter hook input priority -10; policy accept; iifname "<bridge>" ip daddr <gateway address> meta l4proto { tcp, udp } th dport 53 accept; iifname "<bridge>" counter drop; } }`; the dials of P1-ROOTFUL and one to the gateway address on 8095, before and after the table | holds | Before the table root's listener of the host connected on the gateway address. After it the gateway address and the link-local address of the bridge timed out for the instance and for the kernel stand-in, port 53 of the gateway address still connected, the unit name and the member's name resolved, the public name did not, the kernel stand-in connected on 7443, the host no longer reached the instance, and the counter of the drop rule counted 13 packets. The published port of the other container timed out on the gateway address with and without the table, and connected from the host. The host still holds the gateway address, so the words of decision 32 are not met: only its point 2 is. The table is no setting of netavark, needs root, is keyed to an interface name that the unit has to choose, has to exist before the container starts, and cannot be read by the site user, so `plugin start` could not check it. It ran once, by hand, and not from a unit |
| P2-RENDERING-ROOTLESS | The rendering that holds: the rootless Podman of the site user, the plain internal bridge network with the resolver on; and what else of the same user the instance can reach | As P1-ROOTLESS | `podman network create --internal <unit>`; the instance of P1-ROOTFUL; `podman network create --internal <kernel network>`; `podman run -d --name <kernel> --network <kernel network> -p <loopback address>:8093:8093 --userns=keep-id -v <home>:<home>:ro,z -v <home>/run:<home>/run:z ... <listener on 8093>`; `podman network connect <unit> <kernel>`; a second instance on `podman network create --internal <other network>`; a container of the same user with `-p 8095:7443` on the default rootless network. From the instance: dials to the gateway address on 8093 and 8095, to the address of the kernel stand-in on the unit's network and on its own network on 8093, to the other instance on 7443 and to the gateway address of the other network on 53, and lookups of the other instance and of the kernel stand-in; `python -I dnsq.py <gateway address> <public name>` | holds | With P1-ROOTLESS and P1-ROOTLESS-HOST: the network namespace of the host holds no address of the network; the instance has no route out; the kernel stand-in, connected with no restart, resolves the unit name and connects on 7443. The published ports of the kernel stand-in and of the other container connected from the host and answered `Connection refused` on the gateway address from the instance. The other instance, the gateway address of its network and the kernel stand-in's address on its own network failed with `Network is unreachable`, and the other instance's name did not resolve. The resolver answered `NXDOMAIN` for the public name. The listener of the kernel stand-in connected on its address in the unit's network, as the listener of a member does on Docker: point 4 of decision 32 rests on the kernel listening on no network, as the decision says. What remains inside the reading: the gateway address and the link-local address of the bridge exist in the rootless network namespace, and a process that the site user or root places there is reached |
| P2-GATEWAY-MODE-OPTIONS | What Podman makes of the two gateway-mode options that both templates write for Docker | As P1-ROOTLESS; the Docker-compatible socket of the site user's Podman 6.1.3. Compose was not installed and not run | `podman network create --internal -o com.docker.network.bridge.gateway_mode_ipv4=isolated -o com.docker.network.bridge.gateway_mode_ipv6=isolated <unit>`. Then `systemctl --user start podman.socket` and `curl --unix-socket <socket of the site user's Podman> -X POST http://d/v1.41/networks/create` with the body `{"Name":"<unit>","Driver":"bridge","Internal":true,"EnableIPv6":false,"Options":{<the two options>},"Labels":{...}}`; `podman network inspect <unit>`; the instance on it; the check of P3-CHECK | fails | The command line refuses the options, `Error: netavark: unsupported bridge network option: com.docker.network.bridge.gateway_mode_ipv6`, and makes no network, so the line of the systemd template that creates the network cannot be one line for Docker and Podman. Through the compatible socket the network is created with a warning, `"com.docker.network.bridge.gateway_mode_ipv6: isolated" is not a recognized option`, and the options are dropped: the network reports the driver `bridge`, `internal` true, `dns_enabled` true, a gateway and an empty map of options, which is the network of P2-RENDERING-ROOTLESS, and the check of P3-CHECK passes on it. So the compose fragment as recorded yields that network on rootless Podman, by a silent drop of the two options; ADR-041 row R3-PODMAN-TARGETS ran Compose 5.8.1 against the same socket and recorded a network with a gateway and the resolver on |

#### The kernel container, what Podman reports, and the unit (decisions 31, 33, 36 and 50)

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| P2-ATTACH | How the kernel container joins on Podman: started with no network, as ADR-063 decision 27 and decision 45 have it, and two other ways | As P1-ROOTFUL, rootful and rootless, with the same results | `podman run -d --name <kernel> --network none ... sleep 3600`; `podman network connect <unit> <kernel>`; `podman network disconnect none <kernel>`; `podman network connect <unit> <kernel>`. Then (a) `podman network create --internal <kernel network>`; `podman run -d --name <kernel> --network <kernel network> ...`; `podman network connect <unit> <kernel>`; `podman inspect <kernel>`; `python -I dnsq.py <gateway address of the kernel network> <unit>` from the kernel stand-in before and after the connect. (b) `podman run -d --name <kernel> --network <throwaway network> ...`; `podman network disconnect <throwaway network> <kernel>`; `podman network rm <throwaway network>`; `podman network connect <unit> <kernel>`. Then the stop steps of decision 37 | fails | A container started with `--network none` cannot be attached: `podman network connect` and `podman network disconnect none` both answer `Error: "" is not supported: invalid network mode`, exit 125, and the container keeps the mode `none`. Row 6 of decision 39 does not hold on Podman 6.1.3. (a) Started on an internal network of its own, the connect exits 0 with no restart, the same process id and start time and a restart count of 0; `resolv.conf` then lists the resolvers of both networks, the unit name resolves and 7443 connects, and the kernel stand-in has no route out. The resolver of the kernel's own network answered `NXDOMAIN` for the unit name before the connect and the address of the instance right after it, so a process that still asks its first resolver gets the name. (b) After the disconnect the container reports the mode `bridge` with no network and a `resolv.conf` with no server; the connect then exits 0 with no restart, and the name resolves and connects. Stop steps: removing the network with the kernel stand-in attached fails with `network is being used`, and succeeds after the disconnect. `HostConfig.NetworkMode` reads `bridge` throughout, and `NetworkSettings.Networks` shows the networks |
| P3-CHECK | What `plugin start` would read on Podman in the place of each check of decision 36, on the network of P2-RENDERING-ROOTLESS | As P1-ROOTLESS; the check is the stand-in program | `python3 -I check.py <unit> <home> <id> <kernel>`, which reads `podman info --format json`, `podman network inspect <unit>`, `ip -j addr`, `podman inspect <unit>`, and `status` and `uid_map` of `/proc/<State.Pid>`. Also `podman top <unit> huser hgroup user group`, and `podman inspect --format '{{.ImageName}} {{.ImageDigest}} {{.Config.Image}}'` of a container created from the stand-in's base image by digest | holds | The network. "Not internal": the field `internal`. "The host holds an address in it" has no field: `subnets[].gateway` is always set while the resolver is on, and the bridge exists only while a container is on the network, so its interface cannot be the test either. What can be read: `host.security.rootless` true and `host.networkBackend` netavark of `podman info`; of the network the driver `bridge`, `ipv6_enabled` false, `dns_enabled` true, one subnet and an empty map of `options`, with no `mode`, `vrf` or `isolate`; and, with no privilege, that no interface of the name in `network_interface` exists in the namespace of `plugin start`. "A member that is neither": the names in `containers`, read again after the attach. The instance. The reference: `ImageName` and `Config.Image` are the string that the creator passed, the reference by digest, and `ImageDigest` is the manifest digest. The user: `Config.User`. The binds: `Mounts[]` with `Type`, `Source`, `Destination` and `RW`; `HostConfig.Binds` holds one entry on Podman even for the `--mount` form, where Docker reports null. Also `NetworkSettings.Networks`, `NetworkSettings.Ports`, `EffectiveCaps`, and `no-new-privileges` in `HostConfig.SecurityOpt`. The user as the host sees it: `Uid` of `/proc/<State.Pid>/status`, or `podman top <unit> huser hgroup`, which printed the subordinate id of the site user beside 65532. On the rendering the check printed `network ok` and `instance ok`, with no network, with the network alone, and with the instance and the kernel stand-in as members |
| P3-BAD | A bad network of the unit name and a bad instance are refused by the check of P3-CHECK | As P3-CHECK | The check after each of: a third container on the network; `podman network create <unit>`; `podman network create --internal --ipv6 <unit>`; `--internal --disable-dns`; `--internal -o isolate=false`; `--internal -o mode=unmanaged --interface-name <bridge>`; the instance with `--user 65532:<gid of the site user>`; with a second bind; with `--userns=keep-id:uid=65532,gid=65532`; and, by root, `sudo podman network create --internal <unit>` on rootful Podman | holds | Each was refused with the network or the container and the point named: `it has a member that is neither the instance nor the kernel container: <third>`; `it is not internal`; `IPv6 is on`; `the resolver of the runtime is off, so the unit name does not resolve`; `it has options the unit does not write: {'isolate': 'false'}` and `{'mode': 'unmanaged'}`; `its user is 65532:<gid>`; `its binds are not the one read-only bind of the instance directory`; and, for the mapping that shows 65532 inside, `the host sees its first process as uid of the site user`, which only the read from the host finds. On rootful Podman a network with the settings of the rendering is refused by `host.security.rootless` false: `the runtime is rootful: the gateway address of the network is an address of the host`. The site user's Podman does not see a network or a container of root's Podman at all: the two are separate stores |
| P4-UNIT | The unit of the system's service manager over Podman, in the shape of the systemd template, with the check of Q16 (a) before the start: copied by root, it runs the site user's rootless Podman | As P1-ROOTLESS; systemd 262-3 as the init of the machine | The unit, rendered by hand: `Requires=user@<uid>.service` and `After=user@<uid>.service`; `User=<uid>`, `Group=<gid>` and `Environment=XDG_RUNTIME_DIR=/run/user/<uid>`; `ExecStartPre=-/usr/bin/podman network create --internal <unit>`; `ExecStartPre=/bin/sh -c 'r="$$(/usr/bin/podman info --format {{.Host.Security.Rootless}}/{{.Host.NetworkBackend}}) $$(/usr/bin/podman network inspect --format "{{.Driver}}/{{.Internal}}/{{.IPv6Enabled}}/{{.DNSEnabled}}/{{len .Subnets}}/{{.Options}}" <unit>)"; [ "$$r" = "true/netavark bridge/true/false/true/1/map[]" ] \|\| { echo "network <unit> is not the network of the unit: $$r"; exit 1; }'`; `ExecStart=/usr/bin/podman run --rm --name <unit> --network <unit> --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=<home>/remote/instances/<id>,dst=/aiops/identity,readonly <image by its local id>`; `ExecStop=/usr/bin/podman stop <unit>`; no `Restart=`; `WantedBy=multi-user.target`. `install -o root -g root -m 0644 <home>/remote/units/<id>/<unit>.service <the unit directory of the service manager>`; `systemd-analyze verify`; `systemctl daemon-reload`; `systemctl enable --now <unit>.service`; the check of P3-CHECK as the site user; `podman network connect <unit> <kernel>`; `systemctl restart`; `podman stop <unit>`; a start on a good network made by hand | holds | `systemd-analyze verify` had no complaint; root's copy is `root:root`, of mode 0644 and type `systemd_unit_file_t`. With no network of the name `enable --now` exited 0, and the unit was active and enabled with `Restart=no`. The site user's Podman lists the network and the container, so the unit and `plugin start` use one runtime: the check of P3-CHECK passed on what the unit made, and the kernel stand-in of the site user was connected, resolved the unit name and connected on 7443, and again after `systemctl restart`. The instance read its key through the `--mount` form with the label of P5-LABEL; the host sees its first process as a subordinate id of the site user with one group, no effective capability, `NoNewPrivs` 1 and the label `container_t` with a category pair. Stopped through the runtime, the unit ended `failed`, exit status 137 since the stand-in ignores the termination signal, and was not started again. With a good network made by hand the create line failed, which the unit ignores, and the unit started. Where it differs from the Docker unit: the lines `User=`, `Group=` and `Environment=` and the dependency on the user manager; `$` doubled in the check line; and the output of the instance is not in `journalctl -u <unit>`, because the control group of the container is under the user manager: `podman logs <unit>` as the site user shows it |
| P4-BAD-NET | The unit fails to start on a network of its name that is not the network of the rendering | As P4-UNIT | For each of `podman network create <unit>`, `podman network create --internal --ipv6 <unit>`, `podman network create --internal --disable-dns <unit>` and `podman network create --internal -o isolate=false <unit>`: `systemctl start <unit>.service`; `systemctl show <unit>.service -p ActiveState -p SubState -p Result`; `podman ps -a --filter name=<unit>`; `journalctl -u <unit>.service` | holds | All four: `systemctl start` exited 1, the unit was `failed` with the result `exit-code`, no container was created, and the journal held the line of the check with what it read, then `Control process exited, code=exited, status=1/FAILURE`. What it read: `true/netavark bridge/false/false/true/1/map[]`, `true/netavark bridge/true/true/true/2/map[]`, `true/netavark bridge/true/false/false/1/map[]` and `true/netavark bridge/true/false/true/1/map[isolate:false]`. The unit does not read the members of the network, as on Docker |
| P4-NO-ROUTE | The instance that the unit starts on a good network has no route out | As P4-UNIT | `podman exec <unit> python -I /app/probe.py show` with dials to `<unit>:7443`, to the gateway address on 8099 and 8098, to the link-local address of the bridge on 8099, to the address of the machine and to the address that pasta maps to the host on 8099, to the public address on 443 and to `host.containers.internal:8099`, and lookups of the public name and of `host.containers.internal`; `ip -br addr` on the host; `sudo python3 -I probe.py dial=<address of the instance>:7443` | holds | The one route is the instance's own subnet with no gateway, and `resolv.conf` names the resolver of the runtime. Its own name on 7443 connected. The gateway address and the link-local address of the bridge: `Connection refused` on the ports of the listeners of the host. The address of the machine, the address that pasta maps to the host and the public address: `Network is unreachable`. The public name did not resolve; `host.containers.internal` resolved from `/etc/hosts` to the address that pasta maps, and the dial to it failed with `Network is unreachable`. The host held no interface of the network, and root's dial from the host to the instance timed out |
| P4-ROOTFUL | The same unit with no `User=` line, so that root's Podman runs it: the template with `podman` written for `docker` | As P1-ROOTFUL, rootful; systemd 262-3 | The unit of P4-UNIT without `User=`, `Group=`, `Environment=` and the dependency on the user manager; `systemctl start <rootful unit>.service`; `systemctl show`; `sudo podman ps -a`; `journalctl -u`. Contrast: the same without its check line, then `sudo podman exec <unit> python -I /app/probe.py` with dials to the gateway address on 8099 and 8098 and to the public address on 443; `podman ps -a --filter name=<unit>` as the site user | fails | With the check the unit fails to start, as it should: exit 1, `failed`, no container, and the journal holds `network <unit> is not the network of the unit: false/netavark bridge/true/false/true/1/map[]`; the network that its first line made is internal with a gateway. Contrast, with no check: the unit started, the instance read its key as `65532:65532` under `container_t`, and from inside it the gateway address connected to root's and to the site user's listener of the host; the public address failed with `Network is unreachable`. The site user's Podman lists no such container, so `plugin start` run by the site user could neither check this instance nor attach a kernel container to it. A unit that root's Podman runs is therefore no rendering: the host is reached, and it is another runtime than the one that `plugin start` uses |
| P4-REBOOT | A reboot of the machine with the unit of P4-UNIT enabled and lingering off for the site user | As P4-UNIT | `loginctl disable-linger <site user>`; `systemctl reboot`; then `systemctl show <unit>.service -p ActiveState -p SubState -p Result`, `podman ps` and `podman logs <unit>`; the same after the SSH session ended; `journalctl -b -u <unit>.service` | fails | After the boot the unit was active with no login: the dependency on `user@<uid>.service` started the user manager, and the instance ran and read its key, so the label of P5-LABEL survived the reboot. About 20 s later, when the first session of the site user ended, the service manager stopped the user manager and with it the unit: `Stopping <unit>.service`, then `Failed with result 'exit-code'`, status 137, and it stayed failed. With lingering off the unit does not outlive the last logout of the site user. With `loginctl enable-linger <site user>`, a step of root, the containers and the unit of the other rows outlived every session. Not run: a reboot with lingering on |
| P4-QUADLET | A note only: whether Podman's own form of a unit would be the natural shape | The quadlet generator of Podman 6.1.3, run with `-dryrun`; no unit was started from it | `QUADLET_UNIT_DIRS=<directory> /usr/libexec/podman/quadlet -dryrun -user` on a `<unit>.network` with `NetworkName=<unit>` and `Internal=true`, and a `<unit>.container` with `ContainerName=`, `Image=<reference by digest>`, `Network=<unit>.network`, `User=65532`, `Group=65532`, `DropCapability=ALL`, `NoNewPrivileges=true` and `Mount=type=bind,src=<dir>,dst=/aiops/identity,readonly` | not run | The generator wrote two services. The network one runs `podman network create --ignore --internal <unit>`: it uses a network of the name that it finds and checks nothing, which is the gap of question Q16 again, so a check line would still be needed in the `[Service]` part of the container file. The container one runs `podman run --name <unit> --replace --rm --cgroups=split --network <unit> --sdnotify=conmon -d --security-opt=no-new-privileges --cap-drop all --user 65532:65532 --mount ... <reference>`, with `Type=notify`, `Delegate=yes` and `ExecStop=podman rm -v -f -i <unit>`: it replaces a container of the name and removes it at stop, where decision 33 leaves a matching container alone, and it puts the container in the unit's own control group, which the hand-written unit does not. For a rootless instance a quadlet is a unit of the user's service manager, not a unit of the system's that root copies and enables (decision 31), and the directory for per-user quadlets owned by root does not exist in the image. It is a second template with other semantics, not a rendering of the present one |

#### The label of decision 56

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| P5-LABEL | The answer to Q20 (a): a program run as the site user writes the type `container_file_t` on the directory of the instance with no root, and the instance then reads its credentials under rootless and rootful Podman | As P1-ROOTFUL, SELinux enforcing; the label program of the stand-ins, called `selabel` below | `restorecon -RF <home>`; `podman run --rm --network none --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=<home>/remote/instances/<id>,dst=/aiops/identity,readonly <image> python -I -c <read the three files, try a write, print the label of the process>`, and the same with `sudo`; `ausearch -m avc -ts recent`; `selabel <home>/remote/instances/<id>` as the site user; `stat -c '%C %a %U'` of the home, of the three directories above, of the directory, of its key and of `remote/kernel/key.pem`; the two runs again; `selabel` a second time; `selabel` as the other user; `selabel` with a file of root's in the directory; `selabel` while an instance runs; a third container that binds the directory; a container that binds `remote/kernel/` | holds | With no label, rootless and rootful: `Permission denied` on each of the three files, the process `container_t` with a category pair, and `avc: denied { read } ... tcontext=unconfined_u:object_r:user_home_t:s0 tclass=file`. The program, with the effective uid of the site user and no capability, exited 0 and wrote `unconfined_u:object_r:container_file_t:s0` on the directory and its three files: it keeps the user and the role and sets the type and the level `s0`. The home, the three directories of mode 0700 above and `remote/kernel/key.pem` kept `user_home_t`. The instance then read all three files under rootless and under rootful Podman through the `--mount` form with no label option, and a write failed with `Read-only file system`. A second run wrote nothing, `kept`. Run while an instance was up, it changed nothing and the instance kept reading. The other user: `permission denied` on the directory, exit 1. A file of another owner in the directory: `operation not permitted` for that file. With the shared label a third container that binds the directory reads the key, the effect that Q21 (a) states; a container that binds `remote/kernel/` gets `Permission denied` on the kernel's key. The label survived a reboot (P4-REBOOT), and the system unit of P4-UNIT read its key with it |
| P5-RESTORECON | `restorecon -R` keeps the label, and `restorecon -RF` removes it until the next run of the program | As P5-LABEL | `restorecon -R -v <home>`; `stat -c %C`; the two runs of P5-LABEL. Then `restorecon -RF <home>`; the rootless run; `selabel <dir>`; the rootless and the rootful run | holds | `restorecon -R -v` printed, for the directory and each file, `not reset as customized by admin to unconfined_u:object_r:container_file_t:s0`, exited 0 and left the type; the instance read its key under rootless and rootful Podman. `restorecon -RF` reset the four to `user_home_t`, and the instance got `Permission denied`; the next run of the program wrote the four labels again and both instances read. A run of the program that was cut off part-way, once, when its output pipe was closed early, left the directory labelled and its files not |

#### The rendering that the run leaves

One rendering of decision 32 holds on Podman, under one reading that the owner has to
accept, and only on rootless Podman. It is the site user's rootless Podman, which is the
runtime that decision 14 names for the kernel container, with the network of a unit made
by `podman network create --internal <unit>`: the driver `bridge`, the resolver on, IPv6
off and no option. On it the instance has its own subnet as its one route; it reaches no
address of the machine, no public address, no other network of the same user and no
published port, and the resolver answers `NXDOMAIN` for every name outside the network
(P1-ROOTLESS, P2-RENDERING-ROOTLESS, P4-NO-ROUTE). A kernel container that started on an
internal network of its own and is joined by `podman network connect`, with no restart,
resolves the unit name and dials port 7443 (P2-ATTACH). No process in the network
namespace of the host and no other user reaches the instance (P1-ROOTLESS-HOST).

The reading: the network still has a gateway address, since aardvark-dns has to bind one
(P2-UNMANAGED, P2-VRF), but the bridge and that address lie in the rootless network
namespace of the site user and not in that of the host, and the one listener there is
the resolver of the runtime. A process that the site user or root puts into that
namespace is reached. Under that reading decision 32 holds as its four points; its
words, "an internal network in which the host holds no address", hold only if the
namespace of the runtime is not "the host".

What `plugin start` can read for it with no privilege (P3-CHECK, P3-BAD): that the
runtime is rootless with the backend netavark, and of the network the driver `bridge`,
`internal`, IPv6 off, the resolver on, one subnet, an empty map of options, no interface
of its name in the namespace of `plugin start`, and its members. The systemd unit
checks, in one line before it runs the container, that the runtime is rootless with the
backend netavark, and of the network the driver, `internal`, IPv6, the resolver, the
count of subnets and the map of options. As on Docker it reads neither the members nor
the interface (P4-UNIT, P4-BAD-NET).

On rootful Podman no setting of netavark holds. With the resolver on, every listener of
the host answers on the gateway address, and `isolate`, its strict form and
`no_default_route` change nothing (P1-ROOTFUL, P2-BRIDGE-OPTIONS), while `vrf` keeps the
resolver from starting (P2-VRF). Every form with no gateway, the resolver off, no
address management, an unmanaged bridge, macvlan or ipvlan, and every shared namespace,
a pod or `--network container:`, leaves the unit name unresolved (P2-NO-RESOLVER,
P2-UNMANAGED, P2-MACVLAN-IPVLAN, P2-SHARED-NETNS). A filter table of the host holds point
2 alone and is no setting of the runtime (P2-FILTER).

The systemd unit over Podman holds in one shape: a unit of the system's service manager
that root copies, that runs the site user's Podman with `User=`, `Group=`, the runtime
directory of that user and a dependency on the user manager, and that needs lingering on
for the site user (P4-UNIT, P4-REBOOT). A good network starts, four bad networks and a
rootful runtime fail to start with the reason in the journal, and the instance has no
route out (P4-BAD-NET, P4-ROOTFUL, P4-NO-ROUTE).

#### What the results touch

- **Decision 32, and the network checks of decisions 36 and 50** (rows P1 and P2, P3-CHECK,
  P3-BAD, P4-BAD-NET). Podman has no gateway mode, and every network on which the
  runtime resolves the unit name has a gateway address where the networks live; netavark
  states the limit itself (P2-UNMANAGED). `podman network inspect` has no field that
  tells whether the host holds that address. As written, decision 32 cannot be built on
  Podman, `plugin start` refuses every network of Podman by the last bullet of decision
  36, and the check of the systemd unit, which reads the gateway mode, cannot pass there.
  Question Q29.
- **Decision 45, with decisions 15 and 33 and ADR-063 decision 27** (P2-ATTACH). Row 6 of
  decision 39 does not hold on Podman 6.1.3, rootful or rootless: a container started
  with `--network none` is neither attached nor detached from that mode. Decision 45 has
  the owner asked again where its condition fails, with option (b) of Q11 as the other
  way. On Docker the condition stays met. Question Q30.
- **Decision 31, both templates, with decision 33 and ADR-063 decisions 25 and 50**
  (P2-GATEWAY-MODE-OPTIONS, P4-UNIT, P4-ROOTFUL, P4-REBOOT, P4-QUADLET). The line of the
  systemd unit that creates the network is refused by Podman's command line. A unit that
  root's Podman runs is another runtime than the site user's, which `plugin start` does
  not see, and it leaves the host reachable. The shape that holds names the site user in
  `User=` and `Group=`, sets the runtime directory of that user, depends on the user
  manager, and needs lingering on for the site user, a step of root that no text asks
  for. The uid and the gid of the site user then become inputs of the systemd template.
  They are the owner of the home and no input of the artifact, so the rule of ADR-063
  decision 25 on the inputs of an artifact holds, but its list of what the template
  writes changes. The compose fragment as recorded yields the network of the rendering
  through the compatible socket, by a silent drop of the two gateway-mode options.
  Question Q31.
- **Decision 14 is not narrowed by the run.** The rendering holds on rootless Podman
  with the user kept, the runtime that decision 14 names. Decision 14 also admits rootful
  Podman with the user of the home for the kernel container, and on it no rendering
  holds; option (a) of Q29 refuses a unit there, which narrows decision 14 for remote code
  on rootful Podman and is the owner's word.
- **Decision 30, the user as the host sees it: no change.** Under
  `--userns=keep-id:uid=65532,gid=65532` the inside shows 65532, and only the read from
  the host finds the site user (P3-BAD), as ADR-041 row R3-PODMAN-43 recorded.
- **What the part `Unit` reads on Podman** (decisions 33, 36 and 38; P3-CHECK,
  P2-ATTACH). These are readings of the runtime and change no decision: a bind is read
  from `Mounts`, since `HostConfig.Binds` holds an entry on Podman where Docker reports
  null; the networks from `NetworkSettings.Networks`, since `HostConfig.NetworkMode`
  reads `bridge`; the image from `ImageDigest`, since `ImageName` and `Config.Image` are
  the creator's string; and the user as the host sees it from `/proc/<State.Pid>/status`
  or `podman top <unit> huser hgroup`.
- **Decision 51 on Podman: not settled.** Under option (a) of Q30 the resolver of the
  kernel's own network answered the unit name right after the connect, so the wait may
  not be needed on Podman. That was read with a raw query of the resolver and not with a
  Go process.
- **Decisions 56 and 57: no change** (P5-LABEL, P5-RESTORECON). The label is written by a
  program of the site user with no root, the forms of both templates then read under
  rootless and rootful Podman, `restorecon -R` keeps it, and the shared label lets
  another container that binds the directory read it, as Q21 (a) states. The write is
  not one step over the directory and its files, so the dated note that decision 56
  leaves due says how `aiopsctl` makes the write safe against a run that is cut off,
  by the order of the writes or by reading the labels back (note of this date at
  decision 56).
- **The S2b part of ADR-061.** The words of the three refusals of a network and the line
  of the wait in its decision 45, the program of its decision 47 and the runner
  container of its decision 76 follow the answers to Q29 to Q31 where they change a
  word. No line of that part is edited by this record.
- **ADR-041.** No decision of ADR-041 rests on the rendering: its decision 64 places the
  runner of `plugin verify` on the network of decision 32 and names no runtime.

#### Limits of the run

- One machine, one distribution and one set of versions: Fedora Cloud Base 45 with
  Podman 6.1.3, netavark 2.1.0, aardvark-dns 2.1.0 and pasta. The manual of this version
  says that the strict isolation is the default only from Podman 6 and netavark 2; no
  older Podman was run. Each case was run once or twice.
- Everything is a stand-in, as listed above. The check of row 3 is a Python program and
  the check of the unit a shell line with the unit name written into it, which ADR-063
  decision 25 may not allow as it stands, the point that row N-UNIT already raised. The
  label program is a stand-in for what `aiopsctl` would do.
- Not run: Compose against Podman, for which one call of the Docker-compatible socket
  stood in for the network of the fragment; the firewalld backend of netavark, which is
  not installed; a plugin of netavark; the bridge option `vlan`; ipvlan in the modes l3
  and l3s; a quadlet beyond the dry run of its generator; a reboot with lingering on;
  the lag of the Go resolver after a connect on Podman; the filter table of P2-FILTER
  from a unit; a host that already runs a firewall; rootless Podman with slirp4netns in
  the place of pasta.
- The rootless reading rests on what was observed in the rootless network namespace at
  this version: one listener, the resolver. Whether another version of Podman or
  another network command places a further listener there was not read in source.
- During the network rows the kernel stand-in bound the home with the option `z`, which
  gave the whole home the shared label, the effect that Q21 (a) states. The home was
  reset with `restorecon -RF` before row 5, so row 5 started from `user_home_t`.
- On the rootless shape the output of the instance does not appear under the unit in
  the journal, and the container is not in the control group of the unit. What that
  means for stopping and for the accounting of resources was not looked at further.

#### Questions for the owner after the run of decision 59

Each question gives its options, the recommended one, why, and what it blocks. An option
that changes a written line names the lines. Questions Q24 to Q28 of the addition on the
definition `sidecars` are still open and are not repeated here.

**Q29. What is the network of a unit on Podman, and what do `plugin start` and the
systemd unit check on it?** Decision 32: "an internal network in which the host holds no
address"; decision 36 refuses "one in which the host holds an address"; decision 50 has
the unit check that "its gateway mode is `isolated`". On Podman every network on which
the runtime resolves the unit name has a gateway address, no field reports whether the
host holds it, and Podman has no gateway mode. On rootful Podman every listener of the
host answers on that address; on the rootless Podman of the site user it lies in the
namespace of the runtime and points 1 to 3 hold (section "The rendering that the run
leaves").
- (a) The rootless reading. On Podman the network of a unit is the network of `podman
  network create --internal <unit>` of the site user's rootless Podman: the driver
  `bridge`, the resolver on, IPv6 off and no option. Decision 32 gains a dated sentence:
  on rootless Podman the gateway address is held in the network namespace of the
  runtime, where only its resolver listens, and not in that of the host; a process that
  the site user or root places in that namespace reaches the instance, as a process that
  root places anywhere does. On Podman the network checks of decisions 36 and 50 read
  `host.security.rootless`, the network backend, the driver, `internal`, `ipv6_enabled`,
  `dns_enabled`, one subnet and an empty map of options, and `plugin start` and the unit
  refuse rootful Podman by name (P3-CHECK, P3-BAD, P4-BAD-NET, P4-ROOTFUL). It edits
  decisions 32, 36 and 50 and the case of decision 41, and the words of the refusals in
  ADR-061 decision 45. Decision 14 admits rootful Podman for the kernel container, so
  this narrows decision 14 for remote code on rootful Podman, against the words of the
  answer to Q23 that decision 14 is not narrowed (ADR-063 decision 33).
- (b) As (a), and rootful Podman too, by a filter table of the unit on the bridge of its
  network (P2-FILTER). The table holds point 2 alone: the host still holds the address.
  It needs root, a fixed name of the bridge per unit and a table that exists before the
  container starts, and the site user cannot read it, so `plugin start` cannot check it.
  It needs runs from a unit and a decision of its own.
- (c) A network with no resolver, and the unit name given by a hosts entry that is
  written when the kernel container is created (P2-STATIC). It holds on rootful and
  rootless Podman, and it changes decision 29, "a name that the runtime resolves",
  decision 33 and ADR-063 decision 27: each unit needs a subnet and an address chosen
  beforehand, the kernel container is created after every instance that it dials, and
  the fence against the link-local address rests on a setting of the container.
- (d) Option (a) of Q23 after all: at S2b a unit runs on Docker alone, `plugin start`
  says so on Podman, and decision 14 gains that limit for a site with remote code.
- Recommended: (a). It is the one rendering that holds every point of decision 32 from
  inside the instance on a runtime that decision 14 names, it needs no root, and
  `plugin start` and the unit read every point that it rests on with no privilege. Its
  cost is the reading itself and a limit on rootful Podman, both of which the owner
  states with the answer. (b) leaves the host holding the address and adds a fence that
  no command can check; (c) changes three accepted lines and the order in which an
  operator starts containers; (d) reverses the answer to Q23. Needed before this part is
  accepted; it blocks the templates and `plugin start`.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 68.

**Q30. How does the kernel container join the network of a unit on Podman?** Decision 45
(Q11 (a), on its condition), with decision 15 and ADR-063 decision 27: the kernel
container starts in the no-network mode, and `plugin start` detaches it from that mode
once and attaches it. On Podman 6.1.3, rootful and rootless, `podman network connect` and
`podman network disconnect none` on such a container both answer `invalid network mode`
(P2-ATTACH). Decision 45 says that where the condition fails, option (b) of Q11 is the
other way and the owner is asked again with the two lines that it changes. On Docker the
condition stays met.
- (a) Option (b) of Q11, for Podman. On Podman the kernel container starts on an
  internal network of its own with no other member, and `plugin start` connects it to
  the network of each unit, with no restart (P2-ATTACH (a)). On Docker decision 45
  stands. ADR-063 decision 27 reads, for Podman, "starts on a network that holds it
  alone", decision 15 names that network for Podman, and "its only networks are those
  of instances" of decision 33 gains it. Under Q29 (a) that network has its gateway
  address in the rootless namespace, as the network of a unit has. The operator makes
  the network before starting the kernel container, one step more by hand until
  `deploy/compose`. Whether `plugin start` still waits after the first attach on Podman
  (decision 51) is fixed by a run of the Go probe of row G-POLL before `plugin start`
  merges: right after the connect the first resolver of the kernel container already
  answered the unit name.
- (b) The kernel container starts on a throwaway network that the operator disconnects
  and removes before the first `plugin start`; the container then reports the mode
  `bridge` with no network and accepts a later connect (P2-ATTACH (b)). "Its only
  networks are those of instances" holds as written, at the cost of three steps of the
  operator at every start of the kernel container, and of a state of the runtime that
  no text or manual describes.
- (c) `plugin start` creates the kernel container again, attached. That is a restart of
  the kernel, which the record of Q11 ruled out: the kernel that serves step C4 is the
  process that booted before step C2 (ADR-063 decision 27).
- (d) No unit on Podman at S2b, as Q29 (d).
- Recommended: (a). It is the way that decision 45 already names, it ran rootful and
  rootless with no restart, and the state that it leaves is one that the runtime
  reports and keeps. (b) rests on a state reached by a sequence that the operator has
  to repeat; (c) breaks step C4. Needed before `plugin start` merges and before this
  part is accepted.
- **Answered 2026-11-29, in the owner answers of that date: (a)**, decision 69.

**Q31. How are the two templates rendered for a unit on Podman?** Decision 31: both
templates name the program `docker`, and the systemd unit is a unit of the system's
service manager that root copies and enables. Install renders both targets with no
container runtime at hand (decisions 25 and 31; ADR-063 decision 50). Podman's command
line refuses the network line of the systemd template, and a unit that root's Podman
runs is not the runtime of `plugin start` and leaves the host reachable
(P2-GATEWAY-MODE-OPTIONS, P4-ROOTFUL). The shape that holds names the site user in
`User=` and `Group=`, sets that user's runtime directory, depends on `user@<uid>.service`,
checks the fields of Q29 (a), and needs lingering on for the site user, a step of root
(P4-UNIT, P4-REBOOT). Under every option the compose fragment as recorded yields the
network of Q29 (a) through the compatible socket only because Podman drops its two
gateway-mode options with a warning, which a later version may refuse; and a quadlet is
a second template with other semantics, not a rendering of this one (P4-QUADLET).
- (a) Install renders the systemd unit for the runtime that it is told, by a setting of
  the home or a flag of install, and the file names the program. Install still needs no
  runtime at hand. It edits decision 31 and ADR-063 decisions 25 and 50, and adds an
  input to install.
- (b) Install renders two systemd units for every id: `<unit name>.service` for Docker,
  as recorded, and a second file for the site user's rootless Podman, in the shape of
  P4-UNIT; the operator copies the one for the runtime of the site. Lingering for the
  site user is written beside `systemctl enable --now` as a step of root on Podman. It
  edits the row of `remote/units/<plugin id>/` in decision 28, decision 31, and the list
  of what the template writes in ADR-063 decision 25, and ADR-063 decision 50 runs the
  systemd job on both.
- (c) On Podman only the compose target runs at S2b, and the systemd unit stays
  Docker's. That narrows "both targets" of ADR-063 decision 50 for Podman and needs the
  owner's word (ADR-063 decision 33).
- Recommended: (b). Install keeps no input beyond what decision 31 has and needs no
  runtime at hand; `plugin start` judges the running container and not the file
  (decision 36), so a second file adds nothing to trust; and the one step of root that
  Podman needs is named where the operator reads it. Its cost is a third file per id
  and a second systemd job. (a) adds an input that install has to be told; (c) leaves
  Podman with one target where Docker has two. Needed before the templates merge and
  before this part is accepted.
- **Answered 2026-11-29, in the owner answers of that date: (b)**, decision 70.

#### Edits made with this record, and left

Made, in this file: the status of this part, at the head of the file and at the head of
the part; dated notes at decision 31 (its systemd bullet), decision 32, decision 33 (its
networks at S2b), decision 36 (its network check), decision 45, decision 56 and decision
59, and after the list "Left" of the section "Owner answers of 2026-11-28, the second
set"; and this section. The row of ADR-047 in the ADR table of `08` §3 names this run
and the questions that the part waits on. No decision is revised for Podman: an option
that the owner has not chosen edits nothing, and the rendering is not written into
decisions 32 and 36.

Left, each named:

- the owner's answers to Q29 to Q31, with the lines that the chosen options name, and a
  run of what a chosen option needs that this run did not show;
- after them, the commit that marks the part accepted, with every edit of the section
  "Edits on acceptance of the S2b part" that no chosen option names, as the records of
  2026-11-27 and of 2026-11-28 list them;
- the owner's answers to Q24 to Q28, before `sidecars-static` and the proxy merge;
- the points that decision 56 lists as not fixed, with how the write of the labels is
  made safe against a run that is cut off, by a dated note before install of remote
  code and `plugin start` merge.

Note of 2026-11-29: the owner answers of that date make the third item of the list
above, and the first but for the run that decision 69 asks for, which is due before
`plugin start` merges (decisions 63 to 70). The second and the fourth stand, and the
section "Owner answers of 2026-11-29" lists what is left.

### Owner answers of 2026-11-29

The project owner answered on 2026-11-29 every question that this part and its addition
on the definition `sidecars` waited on: questions Q24 to Q28 of the section "Owner
answers of 2026-11-28, the second set", and questions Q29 to Q31 of the section "Run of
decision 59 on Podman, recorded 2026-11-28". This record names that set "the owner
answers of 2026-11-29". Each answer is the option that the record recommended: (a) for
Q24 to Q30, and (b) for Q31. Decisions 63 to 70 each name the question they answer.
With decisions 63 to 67 the addition, decisions 61 and 62, is accepted as it was
proposed.

In the same set the owner answered questions Q25 to Q27 of ADR-041 and question Q25 of
the S2b part of ADR-061, and each is recorded in its own ADR. Two of those answers bear
on this part and edit no line of it. By question Q27 of ADR-041, option (a), the
acceptance of ADR-041 does not wait for the answers on a unit on Podman. By question Q25
of the S2b part of ADR-061, option (d), the runner container of `plugin verify` runs
from the image of the kernel container; decision 33 finds the kernel container by its
read-write bind of `<home>/run`, which the runner container does not have (ADR-061
decision 76).

**The part is not marked accepted by this record, and the record holds the result of
no run.** By decision 59 the commit that follows the record of the run of decision 59
marks the part accepted or brings the point back to the owner. The owner has answered
the points that the run brought back, so the commit that marks the part accepted
follows this record, with every edit of the section "Edits on acceptance of the S2b
part" that no chosen option names. The run that decision 69 asks for is due before
`plugin start` merges, and not before the part is accepted.

63. **`sidecars-static` asks for the check again for a name with no line** (Q24 (a)).
    The bullet "A name with no line" of decision 62 stands as written.
    - The row holds each name that a check refused for want of a line of the endpoint
      table, as it holds an instance that was reported, and asks the kernel for the
      check again through the key of ADR-041 decision 49, on the waits of ADR-041
      decision 18: 5 s after the refusal, doubling to 60 s while the line stays
      missing.
    - Each request costs one read of the file and, while the line is missing, no load
      and no dial. A line that `plugin start` writes for a row that is already enabled
      is then answered within a minute, with no command and no new start of the
      process.
    - The cost stands as the option states it: an enabled row whose instance never
      gets a line costs one request and one read of the file a minute for as long as
      the process runs.
    - The row gains no inject for it. Point 1 of decision 53 gains a dated note: the
      check that the row asks for is also asked for a name with no line.
    - `03:113` gains the words, by this record. The case is added to "what clears a
      report" of ADR-041 decision 18 by a dated note in ADR-041 (the list below).
    - The case of decision 62 stands: a process that booted with a row enabled and no
      line of its instance admits the row within one wait after the line is written,
      with no command.
    - Options (b), (c) and (d) are not chosen: the note of `plugin start` in ADR-061
      decision 45 gains no sentence, the reload socket keeps the submissions of ADR-062
      decision 15, and the row does not watch the file (decision 53, point 5).

64. **A consumer names the instances that it waits for in its need of `sidecars`** (Q25
    (a)). The bullet "Which instance a consumer waits for" of decision 61 stands as
    written.
    - The key declares an intercept config type that holds a list of instance names
      (`sdk/kernel/key.go:158`). A consumer declares its need with `NeedWith` (`:320`),
      and the provider reads the names with `Intercepts` (`:381`) from the caller of
      its check and of its view (`sdk/kernel/root.go:406`).
    - The kernel does not change (ADR-063 decision 3).
    - A name is whatever the table holds: a plugin id, or the role name of an upstream
      process (decision 29).
    - **Read and not run:** that the proxy, a row built from the manifest at install
      (`03:490`), can declare its need with the plugin id of its own artifact. ADR-041
      owns the proxy, and the list below asks it of that text.
    - Options (b) and (c) are not chosen: ADR-034 gains no read of the plugin id of a
      caller, and the check stays per instance, so "its consumer is PENDING and never
      FAILED" of `03:113` holds.

65. **`sidecars-static` learns the home from the key `cmdline`** (Q26 (a)). The bullet
    "The path" of decision 62 stands as written.
    - The row injects the key `cmdline` of `launch` and reads the home from it, as
      `reload-socket` learns `run/` (`plugins/reload-socket/plugin.go:82-88`), and joins
      the file name `sidecars.json`, a constant of the definition package. A kernel
      container has the home bound at its own path and `AIOPS_HOME` set to it
      (decision 15), so the path is the same for both forms of the kernel.
    - With no home the row fails at its load and names what it lacks.
    - `cmdline` is open to every consumer, so no binding list changes, and the count of
      consumer-bound keys stays as ADR-041 decision 49 has it.
    - The row injects three keys: `clock`, the key of ADR-041 decision 49, and
      `cmdline`. By this record `03:113` names `cmdline` among the injects of the row,
      and ADR-063 decision 39 gains a dated note that names it.
    - Options (b) and (c) are not chosen: the row has no config key `path`, and `launch`
      gains no field for it.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G5-D25 of the
    plan of group 5 of ADR-063 decision 30; `docs/design/s2b-report.md` §4 (t)): no text
    said how the row mounts in its generated cycle test, whose fake of `launch` had no
    home, since the row fails its load with none and has no config key that names a path
    in its place.
    - Decided, by the option that keeps every written requirement whole: as built in
      `429d637` and `ac74363`. The cycle test that the generator writes for a plugin
      whose Spec injects `cmdline` sets the flag `home` of the fake of `launch` to a
      directory of the test once it makes the fake, as every launcher has a home, from
      `--home` or `AIOPS_HOME`. The cycle test of any other plugin is unchanged, and a
      plugin whose config names its directory, as that of `reload-socket` does, keeps
      reading its config. The cycle tests of the eleven plugins that inject `cmdline`
      changed with it.
    - Not chosen: a home of its own that the fake of `launch` gives every launcher, which
      changes what the fake answers in every test that mounts it; and a config key of the
      row that names the path, option (b) of Q26, which this decision did not choose.

66. **A table that the row cannot read, or that is not the closed form, makes no
    instance ready** (Q27 (a)). The bullet of decision 62 on such a file stands as
    written.
    - At that answer no instance is ready. The row stays ACTIVE, every consumer that
      names an instance is PENDING, the row logs the path and the fault once for each
      fault, and it reads the file again at the next answer. With decision 63 a repaired
      file is answered within a minute.
    - An absent file stays an empty table and is no fault (decision 29).
    - The case of decision 62 stands: a file that is not the closed form leaves every
      such row PENDING and none FAILED, and the answer that follows its repair admits.
    - Options (b) and (c) are not chosen: the row does not fail for the file, and no
      line of a damaged file is answered.

67. **The values of the definition are accepted as proposed** (Q28 (a)): `stability:
    preview`, the version `0.1` and the suite revision 1; the error `ErrNotReady`; the
    file name `sidecars.json` as a constant of the definition package; the fake as
    decision 61 has it; the six cases of the suite; and the closed form of the file in
    decision 62.
    - With decisions 63 to 66, decisions 61 and 62 are accepted as written. The status
      of the addition says so, and the list of proposed values at the head of this part
      gains a dated note.
    - What decision 61 leaves "Not fixed here" stays open: how the fake and the factory
      of the suite ask the kernel to run the check again. It is fixed with the minor of
      `launch` that adds the key of ADR-041 decision 49, before the definition merges.
    - Option (b) is not chosen: no value changes.

    Note of 2026-12-05 (the owner answers of 2026-12-05 on group 2, answers G2-Q3, G2-Q2
    and G2-Q1; the addition of that date on group 2 under ADR-041 decision 35 lists
    where each answer of the set is recorded):
    - The suite of decision 61 holds eight cases at revision 1. The review that held
      back the first build of the definition found two faults in code that passed the
      six cases (`docs/design/s2b-report.md` §2), and they are cases 7 and 8 (answer
      G2-Q3):
      7. the value that a consumer resolved at the first activation of the provider,
         kept after a restart of the provider, answers `kernel.ErrInactive`, while a new
         consumer resolves a working value;
      8. a line that leaves the table between the check and `Apply` leaves the consumer
         PENDING and never FAILED: `Endpoint` answers `ErrNotReady`, and the provider
         asks the kernel for the check again.
    - What a consumer does with `ErrNotReady` in `Apply` (answer G2-Q3): it holds that
      instance as not ready, makes no call to it, returns no error for it and waits. The
      check that the provider asked for refuses the consumer and the kernel unloads it,
      so the consumer is PENDING, as `03:113` has it; a consumer that returned the error
      would be FAILED. The proxy does so by answer G2-Q1, and within its handshake wait
      it looks the endpoint up again (ADR-041 decision 35, the addition of that date on
      group 2).
    - What decision 61 leaves "Not fixed here", and the second bullet of this decision,
      are fixed (answer G2-Q2). No fake of `sidecars` is on the list of the key of
      ADR-041 decision 49, which is `sidecarsRecheck`: the `dist.yaml` files list
      `aiops/sidecars-static` alone. A test moves the fake by calls and asks the kernel
      for the check again through the test kernel, with `Root.Notify` of the key
      `sidecars` on the root of `kerneltest`, whose binding maps are off, and the
      factory of the suite asks in the same way. The gate never mounts a fake, and the
      count of consumer-bound keys stays 15.

    Note of 2026-12-06, on the third confirmation round of group 2 (ADR-063 decision 30)
    and the decisions of that date under the owner's delegation of 2026-12-05 (the
    eleventh addition under ADR-041 decision 35):
    - Case 6 reads, at a lookup, an instance that a report holds as not ready, as
      decision 62 has it, besides one whose line left. The suite adds that test inside
      the minor, so its revision is 2 (ADR-060 decision 10), and the attestation of
      `sidecars-static` names it.
    - `sidecars-static` says through `Reported` of `sidecarsRecheck`, from `launch` 0.4,
      which instances a report holds until they are offered again, each with the time
      of the report on its clock, and the launcher names each in the status of the row
      whose plugin is that instance (ADR-041 decision 18, *The report*).
    - The closed form of decision 62 is read as one JSON object with nothing but white
      space after it, in which no object names a member twice.

68. **On Podman the network of a unit is the rootless reading** (Q29 (a)).
    - **The network.** On Podman the network of a unit is the network that `podman
      network create --internal <unit name>` makes on the rootless Podman of the site
      user: the driver `bridge`, the resolver on, IPv6 off and no option (section "The
      rendering that the run leaves").
    - **The sentence of decision 32,** by a dated note there: on the rootless Podman of
      the site user the gateway address of the network is held in the network
      namespace of the runtime, where only the resolver of the runtime listens, and not
      in that of the host; a process that the site user or root places in that
      namespace reaches the instance, as a process that root places anywhere does.
      Points 1 to 4 of decision 32 stand, and on Podman they are read with that
      sentence.
    - **The checks on Podman.** In the place of "one in which the host holds an
      address" of decision 36, and of "its gateway mode is `isolated`" of decision 50,
      `plugin start` and the systemd unit for Podman read: `host.security.rootless`
      true; the network backend `netavark`; and of the network the driver `bridge`,
      `internal` true, `ipv6_enabled` false, `dns_enabled` true, exactly one subnet and
      an empty map of options. `plugin start` refuses a runtime or a network that fails
      one, naming the network and the point (rows P3-CHECK and P3-BAD). The unit for
      Podman checks the same in one line before it runs the container, and fails to
      start where one fails, with what it read in the journal (rows P4-UNIT and
      P4-BAD-NET). The check of the members in decision 36 stands on Podman, and the
      unit reads no member on either runtime (decision 50).
    - **Rootful Podman is refused by name for remote code.** On rootful Podman no
      setting gives the network of decision 32 (rows P1-ROOTFUL, P2-BRIDGE-OPTIONS,
      P2-NO-RESOLVER, P2-UNMANAGED, P2-VRF and P2-MACVLAN-IPVLAN). `plugin start`
      refuses a rootful Podman and says that it is rootful (row P3-BAD), and the unit
      for Podman fails to start on it (row P4-ROOTFUL). The words of the refusal are
      ADR-061 decision 45's.
    - **Decision 14 is narrowed for remote code on rootful Podman,** and the owner
      accepts the narrowing with the answer (ADR-063 decision 33). A site with remote
      code on Podman runs its units and its kernel container on the rootless Podman of
      the site user, since the kernel and the instances are containers of one runtime
      (ADR-063 decision 27). For the kernel container of a site with no remote code,
      rootful Podman with the user of the home qualifies as written. This revises the
      words of the answer to Q23 that decision 14 is not narrowed (decision 59).
    - **What `Unit` reports** on Podman (decision 38): whether the runtime is rootless,
      its network backend, and of a network the fields of the checks above.
    - **The limits of the run of decision 59 stand.** The reading rests on one version
      of Podman with pasta, and whether another version or another network command
      places a further listener in the rootless network namespace was not read in
      source.
    - Edits: dated notes at decisions 14, 32, 36, 38, 41, 50 and 59. The words of the
      refusals in ADR-061 decision 45 are that text's (the list below). No chosen
      option names decision 38. Its note follows from the checks of decisions 36 and
      50 above (Q29 (a)) and from the connect of decision 69 (Q30 (a)), since decision
      38 lists what `Unit` does and reports for the steps of decisions 33, 36 and 37;
      it changes that list and no other word of decision 38.
    - Options (b), (c) and (d) are not chosen: no filter table of the host, no network
      without a resolver and no hosts entry, and units on Podman stay in S2b.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fourth
      review round of group 3, S2b report §4 (at) 7). `host.security.rootless` is read
      of the engine that `docker` and `docker compose` act on, the socket of the
      invocation. `podman info` reads the store of the user that runs it, which may be
      another engine: on a socket of rootful Podman that the site user reaches, it
      reported the rootless store of that user, and `plugin start` ran the instance on
      the rootful engine, whose network leaves the gateway address with the host. Podman
      is rootless only where `podman info` says so and the info of the socket holds the
      security option `name=rootless`, which the rootless Podman of the runs reports
      through its compatible API; where they disagree the runtime is rootful, `Unit`
      reads no other fact of Podman and its `start`, `stop` and `pull` refuse it with
      the words of ADR-061 decision 45, as `Boot` and the runner do. Not chosen: every
      call of `podman` sent to the socket of the invocation with `--url`, whose endpoint
      would be read from the context of `docker`, which changes each call of `podman`
      and its answers for one fact; and `podman info` alone, as before.

69. **On Podman the kernel container starts on an internal network of its own** (Q30
    (a), which is option (b) of Q11 for Podman).
    - On Podman the kernel container starts on an internal network that holds it alone,
      on the rootless Podman of the site user. The operator makes that network before
      starting the kernel container, one step more by hand until `deploy/compose`.
      `plugin start` connects the kernel container to the network of each unit with no
      restart and detaches it from nothing (row P2-ATTACH (a)). Under decision 68 the
      network of the kernel container has its gateway address in the rootless network
      namespace, as the network of a unit has.
    - On Docker decision 45 stands: the kernel container starts in the no-network mode,
      and the first `plugin start` detaches it once and attaches it (row 6 of decision
      39).
    - Decision 15 names that network for Podman, "its only networks are those of
      instances" of decision 33 gains it, and decision 45 gains the answer, each by a
      dated note. ADR-063 decision 27 reads, for Podman, "starts on a network that
      holds it alone", by a dated note there. The exit's clean machine runs rootful
      Docker (decision 14), so no step of the exit changes.
    - **The wait of decision 51 on Podman.** No attach on Podman takes the kernel
      container out of the no-network mode, so decision 51 as worded makes no wait
      there. Right after the connect the first resolver of the kernel container
      already answered the unit name, read with a raw query and not with a Go process
      (row P2-ATTACH). Whether `plugin start` waits after the first connect on Podman
      is decided by a run of the Go probe of row G-POLL on Podman before `plugin start`
      merges, and the run is recorded by a dated note at decision 51. This record holds
      no result of it. Note of 2026-11-30 (the owner answers of that date, to question
      Q33; decision 72): the run is recorded in the section "Runs on Podman after the
      answers of 2026-11-29, recorded 2026-11-29", and by it and the owner's answer
      `plugin start` returns after the first connect on Podman with no wait (decision
      51).
    - **Not fixed by the answer,** and due by a dated note before `plugin start`
      merges: the name of the network of the kernel container, which two homes on one
      host cannot share (decision 33), and the words of the step by which the operator
      makes it.
    - Options (b), (c) and (d) are not chosen: the operator removes no throwaway
      network, `plugin start` creates no kernel container, and units on Podman stay in
      S2b.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D11 and
      G3-D40 of the plan of group 3 of ADR-063 decision 30). It fixes the two points of
      the list "Not fixed by the answer". The network of the kernel container of a home
      on Podman is `aiops-kernel-` followed by the first 16 hexadecimal digits of the
      SHA-256 of the absolute path of the home, so two homes never share it (decision
      33). Where `plugin start` on Podman finds no kernel container of the home, it
      prints the step by which the operator makes that network, `podman network create
      --internal aiops-kernel-<hash>`, with the hash written out. `Boot` of `plugin
      smoke` on Podman creates the network of that name for its throwaway home, starts
      the kernel container on it and removes it at `stop` (ADR-061 decision 47, its note
      of this date), so step 5 of ADR-061 decision 55 can connect it. Not chosen: a name
      that the operator chooses, kept in a file of the home, which adds a file; and one
      name for every home, which two homes on one host would share.
    Amended 2026-12-19 (S3, group 1; ADR-064 decision 36): the store network takes
    the place of the internal network that held the kernel alone, and `plugin start`
    connects the kernel container to an instance's network with no detach on Podman
    as on Docker. The addition of that date records the state.

70. **Install renders two systemd units for every id** (Q31 (b)).
    - Install renders into `remote/units/<plugin id>/` the compose fragment
      `compose.yaml`; `<unit name>.service`, the systemd unit for Docker, as recorded;
      and a second systemd unit, for the rootless Podman of the site user, in the shape
      of row P4-UNIT. Both units name the same container and the same network. Install
      still needs no container runtime at hand and is told no runtime.
    - **The path of the second file** is a value that no written line gives, proposed
      here and accepted with the part (the head of this part):
      `podman/<unit name>.service`, under `remote/units/<plugin id>/`. Root copies it
      into the manager's own directory under its own name, `<unit name>.service`, so the
      unit has the unit name in the service manager on either runtime, which is the
      name by which ADR-061 decision 48 finds the target of an id. Note of 2026-11-29,
      after the runs of that date: the owner has not accepted this value, and it is
      question Q32 of the section "Runs on Podman after the answers of 2026-11-29,
      recorded 2026-11-29". The part is not marked accepted before the answer. Note of
      2026-11-30 (the owner answers of that date, to question Q32; decision 71): the
      owner accepted the value as proposed. Install writes the unit for Podman at
      `remote/units/<plugin id>/podman/<unit name>.service`, and root copies it into
      the service manager as `<unit name>.service`, the same unit name as on Docker.
    - **The shape of row P4-UNIT.** The unit for Podman differs from the unit for Docker
      in that it names the uid and the gid of the site user in `User=` and `Group=`;
      sets the runtime directory of that user in its environment; has `Requires=` and
      `After=` on the user manager of that user, `user@<uid>.service`; runs the program
      `podman`; creates the network with `--internal` and no gateway-mode option; and
      checks the list of decision 68 in the place of the gateway mode. It runs the image
      by digest with the user `65532:65532`, no capability, no gain of privilege and the
      one bind in the `--mount` form, as the unit for Docker does, and sets no restart
      directive (decision 31). The output of the instance is read with `podman logs` as
      the site user and is not in the journal of the unit (row P4-UNIT).
    - **Lingering is a step of root on Podman.** With lingering off the unit stops at
      the last logout of the site user and stays failed (row P4-REBOOT). On Podman root
      turns lingering on for the site user, with `loginctl enable-linger <site user>`,
      beside the copy and `systemctl enable --now`. The step is written where `systemctl
      enable --now` is written: in decision 31, by a dated note, and in `08:1293` and in
      ADR-061 decision 48, which the lists below name. A reboot with lingering on was
      not run (limits of the run of decision 59).
    - **The inputs of the template.** The uid and the gid of the site user become inputs
      of the unit for Podman. They are the owner of the home and no input of the
      artifact, so the three inputs of ADR-063 decision 25 stand, and its list of what
      the template writes gains them, by a dated note there. The user of the container
      stays the number of the template (decision 30), and install's refusal where the
      uid of the site user is 65532 holds for both units.
    - **The compose fragment** stays one file for both runtimes, as recorded. On Podman
      it yields the network of decision 68 through the Docker-compatible socket only
      because Podman drops its two gateway-mode options with a warning, which a later
      version may refuse (row P2-GATEWAY-MODE-OPTIONS). `plugin start` reads that
      network as decision 68 says before it attaches anything. Which program `plugin
      start` runs on Podman is ADR-061 decision 47's.
    - **ADR-063 decision 50 runs the systemd job on both units:** the job starts each on
      a runner whose init is systemd and asserts of each what steps C2 and C3 assert of
      the fragment. If no job can run the unit for Podman, the work stops on that point
      and the owner is asked (ADR-063 decisions 33 and 50).
    - `plugin start` judges the running container and not the file (decision 36), so the
      second file adds nothing to trust.
    - Edits: the row of `remote/units/<plugin id>/` in decision 28; dated notes at
      decision 31, at its bullet on both targets and at its bullet on the systemd unit;
      and dated notes at ADR-063 decisions 25 and 50.
    - Options (a) and (c) are not chosen: install gains no input that names a runtime,
      and Podman keeps both targets.

#### What this record asks of the other texts

No line of ADR-041 or ADR-061 is edited with this record. Each point below is made by
the record of that text, or by a dated note there before the code that it governs
merges. The items of the list of the same name in the section "Owner answers of
2026-11-28, the second set" stand, with the options that they name now chosen; its item
on ADR-063 decision 39 and `03:113` is made by this record. Its two items on ADR-041
that Q24 (a) and Q25 (a) name are now due: the dated note at "what clears a report" of
ADR-041 decision 18 (decision 63), and the need of the proxy declared with the plugin
id of its artifact (decision 64). Beside them:

- the S2b part of ADR-061, at its decision 45: the words of the refusals on Podman,
  each point of the checks of decision 68 and a rootful Podman named as such; and the
  line of the wait after the first connect on Podman, once the run of decision 69 is
  recorded;
- the S2b part of ADR-061, at its decision 47: the program by which `plugin start`
  reaches the rootless Podman of the site user;
- the S2b part of ADR-061, at its decision 48: the copy of the unit for Podman under
  its own name, and the step of lingering, `loginctl enable-linger <site user>`, as a
  step of root beside `systemctl enable --now` on Podman (decision 70);
- the S2b part of ADR-061, at its decision 76: what the step `suites` of `plugin
  verify` does on rootful Podman, where no network of decision 32 exists (decision
  68).

#### Edits made with this record, and left

Made, in this file: the status of this part, at the head of the file and at the head of
the part, with a note at its list of proposed values; the status of the addition on the
definition `sidecars`; in the table of decision 28, the unit for Podman in the row of
`remote/units/<plugin id>/`; dated notes at decision 14 (decision 68), decision 15
(decision 69), decision 29 (decisions 65 to 67), decision 31 (its bullets on both
targets and on the systemd unit; decisions 68 and 70), decision 32 (decision 68),
decision 33 (its networks at S2b; decision 69), decision 36 (its network check;
decision 68), decision 38 (decisions 68 and 69), decision 41 (decision 68), decision 45
(decision 69), decision 50 (decisions 68 and 70), decision 51 (decision 69), decision 53
(decisions 63 to 67), decision 54 (decision 67) and decision 59 (decisions 68 to 70);
a note after the list of the section "Edits on acceptance of the S2b part"; the answer
under each of the questions Q24 to Q31; notes after the last lists of the sections
"Owner answers of 2026-11-28, the second set" and "Run of decision 59 on Podman,
recorded 2026-11-28"; and this section.

Made, elsewhere: in `03:113`, `cmdline` among the injects of `sidecars-static`
(decision 65) and the request for a name with no line (decision 63); dated notes at
ADR-063 decisions 25 and 50 (decision 70), 27 (decision 69) and 39 (decision 65); and
the row of ADR-047 in the ADR table of `08` §3, which names this record. No line of
ADR-041 or ADR-061 is edited.

Not made, since the owner chose another option: a limit of units to Docker (Q29 (d) and
Q30 (d)), a filter table of the host (Q29 (b)), a network with no resolver (Q29 (c)),
an input of install that names a runtime (Q31 (a)), and a sentence of `plugin start` on
a row that stays PENDING (Q24 (b)).

Left, each named:

- the commit that marks this part accepted, with every edit of the section "Edits on
  acceptance of the S2b part" that no chosen option names, as the records of
  2026-11-27, of 2026-11-28 and of this date list them, `08:1293` among them;
- the run of the Go probe of row G-POLL on Podman, and the dated note at decision 51
  that records it, before `plugin start` merges (decision 69);
- the name of the network of the kernel container on Podman and the words of the
  operator's step, by a dated note before `plugin start` merges (decision 69);
- how the fake and the factory of the suite ask for the check again, with the minor of
  `launch` that adds the key of ADR-041 decision 49 (decision 67);
- the points that decision 56 lists as not fixed, with how the write of the labels is
  made safe against a run that is cut off, by a dated note before install of remote
  code and `plugin start` merge;
- what the list above asks of ADR-041 and of the S2b part of ADR-061, each in its own
  text;
- not run: a reboot with lingering on (limits of the run of decision 59). The systemd
  job of ADR-063 decision 50 proves the unit for Podman on what is built.

Note of 2026-11-29, after the runs of that date (section "Runs on Podman after the
answers of 2026-11-29, recorded 2026-11-29"): the first item waits for the owner's
answer to question Q32, the path of the unit for Podman. The second is made by that
section and by the note of this date at decision 51, which records what the run
decides for decision 51 under the answer to Q30. The others are still left, and with
them question Q34, before `plugin start` merges.

Note of 2026-11-29, with the acceptance of ADR-041 on that date: of the sixth item, what
the list above asks of ADR-041 is made by the note of that date at ADR-041 decision 18,
the case of a name with no line (decision 63) and the need of the proxy declared with
the plugin id of its artifact (decision 64). ADR-041 leaves, before the proxy merges,
that the proxy can so declare its need, which was read and not run, and what the proxy
does when `Endpoint` returns `ErrNotReady` (decision 62). What the list asks of the S2b
part of ADR-061 is still left.

Note of 2026-11-30 (the owner answers of that date): the owner answered question Q32
(decision 71), so the first item waits for nothing but its commit. Question Q34, which
the first note above names, is answered (decision 73), and the code of `Unit` carries
the answer before `plugin start` merges. The others are left as the section "Owner
answers of 2026-11-30" lists them.

### Runs on Podman after the answers of 2026-11-29, recorded 2026-11-29

Note of 2026-11-29. A throwaway run was made on that date, after the owner answers of
2026-11-29, on the tree of commit `62675bd`, in one throwaway virtual machine built as
the run of decision 59 built it. The S2b part of ADR-061 records the machine, the image
of the kernel container and the first row of the run in its section "Run of decision 79,
recorded 2026-11-29" (rows PV-MACHINE, PV-IMAGE and PV-R1-RUNNER to PV-R1-ENV). This
section records the other two rows: row 2, the run of the Go probe that decision 69 asks
for before `plugin start` merges, and row 3, Compose against the rootless Podman of the
site user, which the run of decision 59 left not run. The run committed nothing and
edited no file of the repository. The machine, with every container, network, image, the
registry and the throwaway homes of the run in it, was shut down and removed with its
disk, and nothing was made on the container runtime of the local machine. A row "holds"
when the run showed what its second column asks, "fails" when it showed otherwise, and
"not run" where nothing ran; nothing is inferred for what was not run.

**What the run shows.**

- Row 2. On Podman under decision 69, the first lookup of the unit name that the
  resolver of Go makes after `podman network connect` has returned is answered at once,
  in 30 of 30 repeats, and in 12 of 12 polling repeats the name already resolved before
  the connect returned. The resolver of the kernel container's own network answers the
  unit name once the container is a member of both networks, so the 5 s of decision 51
  do not arise there. By the answer to Q30 the run decides the point: on Podman `plugin
  start` returns after the first connect with no wait (decision 51).
- Row 3. Through the Docker-compatible socket of the site user's Podman, the compose
  fragment as recorded yields the network of decision 68, with its two gateway-mode
  options dropped, and the checks of decisions 36, 50 and 68 accept that network and
  refuse each bad one that was made, rootful Podman among them. Compose uses a network
  of the unit name that exists before the fragment runs, whatever it is, and only the
  check of decision 50 closes that gap, as on Docker. A stopped container is started
  again as the same container (decision 52). One reading of the run of decision 59 does
  not hold: through the compatible API Podman reports as the image of a container a tag
  of the same repository, in the place of the reference by digest that the fragment
  wrote. What follows for the check of the instance in decision 36 is question Q34.
- Beside the runs, one value of decision 70, the path of the systemd unit for Podman, is
  a value that the owner has not accepted: question Q32.

**The part is not marked accepted by this record.** Q32 holds the acceptance: decision
70 has its value accepted with the part, and the owner has not accepted it. Q34 is
needed before `plugin start` merges, with the code of `Unit`, and it does not hold the
acceptance.

#### Versions and stand-ins

- **The machine and the image of the kernel container:** rows PV-MACHINE and PV-IMAGE of
  the section of ADR-061 named above. Fedora Cloud Base 45, the image and the package
  versions of the run of decision 59: Podman 6.1.3, netavark 2.1.0, aardvark-dns 2.1.0,
  crun 1.29.1 and pasta, SELinux enforcing, lingering on for the site user. The image is
  the server image that the release builder writes, of the manifest
  `sha256:6f0928bc62460a70b14e160af5d855585014bfa4fec7a876b2bd7a5c1e627855`.
- **The probe `look`** is a stand-in on the standard library alone, built as the
  repository builds the kernel binary, `CGO_ENABLED=0 go build -trimpath
  -tags=grpcnotrace` with Go `go1.26.8`; its first line reports `-tags=grpcnotrace`,
  `-trimpath=true` and `CGO_ENABLED=0`. It looks the unit name up with the resolver of
  Go every 20 ms from its start, or as its flags `-prime-at`, `-loop-from` and
  `-idle-until` say, and prints the time and the answer of each lookup. It runs bound
  read-only as the entry point of the kernel image, in the place of `/aiops`.
- **The kernel container** in the form of decision 15 with the mapping that keeps the
  user, on an internal network of its own (decision 69): `podman network create
  --internal <kernel network>`; `podman run -d --name <kernel> --network <kernel
  network> --userns=keep-id --user <uid>:<gid> -v <home>:<home>:ro,z -v
  <home>/run:<home>/run:z -e AIOPS_HOME=<home> --mount type=bind,src=<probe
  directory>/look,dst=/aiops-probe/look,readonly --entrypoint /aiops-probe/look <kernel
  image> -name <unit> -for <time>`.
- **The instance** is the stand-in of row VC-C of the S2b part of ADR-061, as in row
  PV-R1-RUNNER there, with its directory labelled by `chcon` as decision 56 has it; the
  network of the unit for row 2 is `podman network create --internal <unit>` (decision
  68).
- **Compose.** Docker Compose v5.8.1, the release binary `docker-compose-linux-x86_64`
  with the SHA-256 `cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359`,
  equal to its release `.sha256`, installed as the CLI plugin of `docker-cli` 29.9.3
  from the packages of Fedora 45. That package pulled in `moby-engine` 29.9.3 as a
  dependency, whose daemon was not started. Compose reached the site user's Podman
  through `systemctl --user start podman.socket` and `DOCKER_HOST` naming the socket in
  the runtime directory of the site user; the compatible API of Podman 6.1.3 is version
  1.44.
- **The fragment,** rendered by hand in the form of row 7 of decision 39: a top-level
  `name`, `<unit>`; one service with `container_name` `<unit>`, the image by digest,
  `user: "65532:65532"`, `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`,
  the two variables `AIOPS_REMOTE_*`, one bind of `<home>/remote/instances/<id>` at
  `/aiops/identity` with `read_only: true` and `create_host_path: false`, no restart
  policy and no port; and one network `<unit>` with the driver `bridge`, `internal:
  true`, `enable_ipv6: false` and the two `driver_opts` of the gateway mode set to
  `isolated`.
- **The check,** `check.sh <unit> <kernel>`, is a shell stand-in of the line of row
  P4-UNIT with the names of the members read from `podman network inspect`. It prints
  `network ok: <what it read>`, or the point that fails with what it read.
- **A registry in the machine,** `docker.io/library/registry:3` (distribution 3.1.2),
  reached over plain HTTP on the loopback address, for rows PV-R3-RESTART and
  PV-R3-IMAGEREF.

#### Row 2: the wait after the first connect on Podman (decisions 51 and 69)

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| PV-R2-POLL | The kernel container started on an internal network of its own with no other member, with a Go probe that looks the unit name up every 20 ms from its start; then `podman network connect` to the network of the unit after 1 to 9 s chosen at random; measured from the return of the connect to the first answer; twelve repeats | As above | `podman network create --internal <kernel network>`. Each repeat: the kernel container as listed above with `-for 17s`; a wait of 1 to 9 s; `date +%s%N`; `podman network connect <unit> <kernel>`; `date +%s%N`; `stat -c %.9Y` of the container's `resolv.conf` (`podman inspect --format {{.ResolvConfPath}}`) and of the file `<unit>%int` of aardvark-dns under the runtime directory of the site user; `podman wait`; `podman logs <kernel>`; `podman rm -f <kernel>` | holds | 12 of 12 resolved with no restart. In every repeat the first answer came before `podman network connect` returned, 3.9 to 124.3 ms before (3.9, 6.0, 8.5, 15.8, 17.0, 19.4, 22.2, 22.7, 34.5, 34.7, 83.6 and 124.3 ms), so the lag after the return was nothing. One trial repeat before the series: 154 ms before the return, with a connect of 1289 ms. The connect took 166.6 to 908.1 ms. The file of aardvark-dns for the unit network was rewritten 142 to 856 ms after the connect began, and `resolv.conf` 158 to 890 ms after, which is 7.7 to 79 ms before the connect returned. The address that resolved was the instance's. From the first lookup of the probe to its first answer: 1.634 to 9.514 s, with no grouping at 5.0 or 10.0 s. On Docker every answer of row G-POLL fell 5.005 to 5.033 s or 10.006 to 10.033 s after the first lookup, the check of `tryUpdate`, and its lag was 1.87 to 4.62 s after the connect returned |
| PV-R2-PRIME-IDLE | The worst case and the case with no lookup, as rows G-PRIME and G-IDLE: one lookup just before the connect and none until it has returned, twelve repeats; and no lookup before the connect, six repeats | As PV-R2-POLL | As PV-R2-POLL, with `look -prime-at <t> -loop-from <t+2 s>` and the connect at `<t+0.2 s>`; and with `look -idle-until <t+6 s>` and the connect at about `<t+4 s>` | holds | Prime, 12 of 12: the prime lookup got `no such host` from the resolver of the kernel network, and the connect took 167.5 to 243.9 ms and returned before the loop began. The first lookup after the return came 2.0 s after the prime lookup, inside the 5 s of `tryUpdate` and so on the old configuration, which lists only the resolver of the kernel network, and it was answered within 1.4 to 2.2 ms. Row G-PRIME on Docker: 4.909 to 4.935 s. Idle, 6 of 6: the connect took 160.6 to 310.3 ms, and the first lookup after the return was answered within 4.9 to 5.8 ms |
| PV-R2-RESOLVER | How aardvark-dns and the `resolv.conf` of the kernel container change on the connect | As PV-R2-POLL | Before and after `podman network connect <unit> <kernel>`: the container's `resolv.conf`; the files `<unit>%int` and `<kernel network>%int` of aardvark-dns; `podman unshare --rootless-netns ss -lnup` and `ss -lntp`; `pgrep -a aardvark`; `podman inspect <kernel>`, its networks and `RestartCount` | holds | `resolv.conf` before: `search dns.podman .` and the gateway of the kernel network as the resolver; after, the gateway of the unit network first, then the gateway of the kernel network. The files of aardvark-dns are named `<network>%int` for an internal network; each holds the gateway in its first line, then one line per member with the container id, its address and its names. On the connect the file of the unit network gains the line of the kernel container, with its address there and the names `<kernel>` and its short id; the file of the kernel network does not change. One process of aardvark-dns, run with `--config <its directory> -p 53 run`, listens on both gateways on UDP and TCP port 53 in the rootless network namespace, and it answered the unit name on the listener of the kernel network once the kernel container was a member of both networks. The Go process gets the name from the resolver it already asks, so the check of `resolv.conf` at most once in 5 s does not matter. The container kept its process, with `RestartCount` 0 |

#### Row 3: Compose against the rootless Podman of the site user (decisions 31, 36, 50, 52 and 70)

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| PV-R3-NET | Compose against the socket of the site user's rootless Podman. The compose program that the texts name is the Compose plugin of the program `docker` (decision 31; ADR-063 decisions 27, 35 and 50). Whether the network of the fragment comes out as decision 68 has it: internal, the resolver on, IPv6 off and no option | As above | `systemctl --user start podman.socket`; `DOCKER_HOST` naming the socket; `docker compose -f <home>/remote/units/<id>/compose.yaml config -q`; `docker compose -f ... up -d`; the same without the `driver_opts`; `podman network inspect <unit>`; `podman inspect <unit>`; `podman top <unit> huser hgroup user group`; a raw `POST /v1.44/networks/create` with each option set | holds | With the recorded fragment and without its `driver_opts` alike: the driver `bridge`, `internal` true, `ipv6_enabled` false, `dns_enabled` true, one subnet and `options` `map[]`, with the labels `com.docker.compose.config-hash`, `.network`, `.project` and `.version` (5.8.1). The two gateway-mode options are dropped: the compatible API answers `networks/create` with `"com.docker.network.bridge.gateway_mode_ipv6: isolated" is not a recognized option`, naming one of the two, and Compose prints no warning. The container has the user `65532:65532` with a subordinate id of the host, one bind in `Mounts`, read-only, no capability, `no-new-privileges`, the restart policy `no` and no port; its aliases on the network are `<unit>`, the name of the service and its short id. The instance read its key from the directory that `chcon` had labelled; the long form of the bind carried no label option |
| PV-R3-CHECK | The checks of decisions 36 and 50 as decision 68 lists them, `host.security.rootless`, the backend, the driver, `internal`, `ipv6_enabled`, `dns_enabled`, one subnet, an empty map of options, and the members, accept the network that Compose made and refuse a bad one | As PV-R3-NET | The check after `up -d` of the recorded fragment, with the instance alone and with the kernel container connected. Then `up -d` of fragments with `internal: false`, with `enable_ipv6: true` and with the `driver_opts` `isolate: "false"`, each followed by the check and `docker compose down`. `podman run -d --name <third> --network <unit> ...`; `podman network create --internal -o isolate=false <unit>`; as root, `sudo podman network create --internal <rootful network>` and the same check run by root | holds | Accepted: `network ok: true/netavark bridge/true/false/true/1/map[]`, with the instance alone and with the instance and the kernel container. Refused, naming what it read: `internal: false` gave `true/netavark bridge/false/false/true/1/map[]`; `enable_ipv6: true` gave `true/netavark bridge/true/true/true/2/map[]`; a third container gave `has a member that is neither the instance nor the kernel container: <third>`; the network made on the command line with `-o isolate=false` gave `...map[isolate:false]`; root's Podman gave `false/netavark bridge/true/false/true/1/map[]`. The fragment with `isolate: "false"` came out with `options` `map[]`: the compatible API dropped that option too, again with a warning that Compose does not show, and the check accepted the network. No network that carries an option comes from a fragment through Compose |
| PV-R3-PREEXIST | Decision 50: a network of the unit name that exists before the fragment runs | As PV-R3-NET | `podman network create <unit>`; the check; `docker compose -f <fragment> up -d`; `podman network inspect <unit>`; `docker compose down`; `podman network rm <unit>`. The same with `podman network create --internal <unit>` | holds | The plain network: the check refused it, `is not the network of the unit: true/netavark bridge/false/false/true/1/map[]`, before anything ran. Run anyway, Compose printed `a network with name <unit> exists but was not created by compose. Set 'external: true' to use an existing network`, exited 0 and started the instance on that network, which is not internal. This is the gap of question Q16 on Podman, and only the check of decision 50 closes it. The internal network made by hand: the check accepted it with no member, and Compose used it with the same warning |
| PV-R3-RESTART | Decision 52: whether a stopped container is started again or replaced, with the kernel container attached as decision 69 has it | As PV-R3-NET; the image by digest from the registry in the machine, in the form of decision 31 | `docker compose -f <fragment> up -d`; `podman network connect <unit> <kernel>`, the kernel container of row 2 with `-for 600s`; `up -d` again unchanged; `podman stop -t 2 <unit>`, then `up -d`; `docker stop -t 2 <unit>` through the socket, then `up -d`; a fragment with one more variable, then `up -d`; `podman inspect <unit> --format '{{.Id}} {{.Created}} {{.State.StartedAt}} {{.State.Status}} ...'` and the check after each; `podman logs <kernel>`; `podman inspect <kernel>`, `RestartCount` and its networks; with the kernel container disconnected, `docker compose down` | holds | Unchanged: `Running`, the same container. After `podman stop` and after `docker stop`: `Starting`, `Started`. The container keeps its id and its time of creation, gets a new start time and runs again, so it is started again and not replaced. It got a new address on the network at each start, and the probe of the kernel container resolved each new address; while the instance was stopped the name answered `no such host`. The changed fragment: `Recreate`, `Recreated`, a new id. The kernel container stayed on both networks with `RestartCount` 0 throughout, and the check passed after each step. `down` removed the network once the kernel container was disconnected |
| PV-R3-IMAGEREF | Beside decision 52: what Podman reports as the image of a container that Compose created through the compatible API, against the reading of the run of decision 59 that `ImageName` and `Config.Image` are the string that the creator passed (row P3-CHECK) | As PV-R3-RESTART | `podman inspect <unit> --format '{{.ImageName}} {{.Config.Image}} {{.ImageDigest}}'` after `up -d` with the image `<instance image>@sha256:e938c041...`; the same after `docker create <reference>`, after `podman create <reference>` and after a raw `POST /v1.44/containers/create` with `{Image: <reference>}`; then with the image pushed to and pulled from the registry in the machine as `<registry>/<repository>@sha256:17b6dfda...` | fails | The reading does not hold. For an image that carries a tag in the same repository, `<instance image>:1`, Compose, `docker create` and a raw call of the compatible API all left `ImageName` and `Config.Image` as the tag, and not as the reference by digest that the fragment wrote; only the native `podman create` kept the reference by digest. With the reference of the registry, whose repository has no tag in the store, the compatible API kept the reference by digest, and `ImageDigest` was `sha256:e938...`, the manifest digest of the local build, because the pull stored the same image, with the same id, under a second manifest. Untagged, a local image was `image not known` by `<name>@<digest>` |
| R23-NOTRUN | What rows 2 and 3 did not run | None | None | not run | (1) The systemd target of decision 70, the unit for Podman under the service manager, and a reboot with lingering on. (2) A channel of `grpc-go` and its `dns` resolver, row G-GRPC. (3) The real `/aiops` as the process of the kernel container: the probe ran in its place. (4) `aiopsctl`, `plugin start`, `Unit` and a rendered template: the fragment was written by hand and the check is a shell stand-in. (5) `dist use` from a registry. (6) slirp4netns in the place of pasta. (7) Another version of Podman, among them one that refuses the two gateway-mode options |

#### What the results touch

- **Decision 51 on Podman** (PV-R2-POLL, PV-R2-PRIME-IDLE, PV-R2-RESOLVER). The run that
  decision 69 asks for is made, and it shows no lag on Podman under decision 69. By the
  answer to Q30 it decides the point: `plugin start` returns after the first connect
  with no wait on Podman, by the note of this date at decision 51.
- **Decision 69 and ADR-063 decision 27 for Podman.** The kernel container started on an
  internal network of its own, was connected to the network of the unit with no restart,
  kept `RestartCount` 0 and stayed on both networks across a stop, a start and a
  replacement of the instance (PV-R2-POLL, PV-R2-RESOLVER, PV-R3-RESTART). They hold.
  The name of that network and the words of the operator's step are still due (decision
  69).
- **Decision 70, the compose fragment.** As decision 70 has it, the network of decision
  68 comes out through Compose by the drop of the two gateway-mode options. The
  compatible API answers with a warning that names one of the two, and Compose prints
  none, so the operator sees nothing (PV-R3-NET). The compatible API drops every option
  of a fragment, `isolate` among them, so no network with an option comes from a
  fragment through Compose (PV-R3-CHECK). No line changes: `plugin start` reads that
  network as decision 68 says before it attaches anything.
- **Decisions 36, 50 and 68, the checks of the network on Podman** (PV-R3-CHECK). The
  list of decision 68 accepts the network that Compose made, with the instance alone and
  with the kernel container, and refuses a network that is not internal, one with IPv6,
  one with an option, one with a third member and the network of rootful Podman. They
  hold.
- **Decision 50 on Podman** (PV-R3-PREEXIST). Compose uses a network of the unit name
  that it did not make, with a warning and exit 0, even one that is not internal, and
  the check of decision 50 refuses it before anything runs. It holds as the answer to
  Q16 has it.
- **Decision 52 on Podman** (PV-R3-RESTART). A stopped container of an unchanged
  fragment is started again as the same container, and a changed fragment replaces it.
  It holds.
- **Decision 30, the user as the host sees it** (PV-R3-NET). The container that Compose
  made has the user 65532 inside and a subordinate id of the host, as row P3-CHECK read.
  No change.
- **Decision 36, "The instance"** (PV-R3-IMAGEREF). Question Q34.
- **The program.** Compose ran as the plugin of the program `docker` against the socket
  of the site user's Podman, with `DOCKER_HOST` naming it. Which program `plugin start`
  runs on Podman is ADR-061 decision 47's, which the list "What this record asks of the
  other texts" of the section "Owner answers of 2026-11-29" names.

#### Limits of the run

- One machine, one distribution and one set of versions: Fedora Cloud Base 45 with
  Podman 6.1.3, netavark 2.1.0, aardvark-dns 2.1.0, crun 1.29.1 and pasta, as in the run
  of decision 59. Row 2 ran 12 polling, 12 prime and 6 idle repeats; each case of row 3
  ran once.
- Row 2 used a probe on the standard library alone, run as the entry point of the kernel
  image and not as `/aiops`. That aardvark-dns answers, on the listener of one network,
  the names of every network that the asker belongs to was observed and not read in
  source. No channel of `grpc-go` was driven.
- Compose ran as the CLI plugin of `docker-cli` 29.9.3 from Fedora, whose package pulled
  `moby-engine` 29.9.3 in; its daemon stayed inactive. The registry in the machine was
  reached over plain HTTP on the loopback address. The pulled image of the instance
  merged with the local build under one id, which is why `ImageDigest` showed the
  manifest of the local build.
- The fragment was written by hand in the form of row 7 of decision 39, and the check is
  a shell stand-in of the line of row P4-UNIT with the names of the members.

#### Questions for the owner after the runs of 2026-11-29

Each question gives its options, the recommended one, why, and what it blocks. An option
that changes a written line names the lines.

**Q32. Where does install write the systemd unit for Podman?** Decision 70 proposes the
path of the second file, a value that no written line gives, to be accepted with the
part: `podman/<unit name>.service` under `remote/units/<plugin id>/`, which root copies
into the manager's own directory under the name `<unit name>.service`, so that the unit
has the unit name in the service manager on either runtime. The owner answered Q31 with
(b) and named no path, so this is the one value of the part that the owner has not
accepted.
- (a) As proposed: a subdirectory `podman/`, with the same unit name in the service
  manager on both runtimes.
- (b) A file beside the unit for Docker with a suffix, such as `<unit
  name>.podman.service`, which root renames when it copies it.
- (c) Another path or name that the owner gives.
- Recommended: (a). ADR-061 decision 48 finds the target of an id by a unit of the unit
  name in the service manager, and the commands that it prints use `systemctl` with
  `<unit name>`, so the same name on both runtimes changes none of them. With (b) the
  operator renames the file on copy, and where the rename is forgotten the target is
  taken as compose. Needed before this part is accepted; it blocks install of remote
  code, the templates and the systemd job of ADR-063 decision 50.
- **Answered 2026-11-30, in the owner answers of that date: (a)**, decision 71.

**Q33. Does `plugin start` wait after the first connect on Podman?** Decision 51 waits a
fixed 5 s after an attach that takes the kernel container out of the no-network mode,
and by decision 69 a run of the Go probe of row G-POLL on Podman decides whether `plugin
start` waits after the first connect there. In that run the first lookup made after
`podman network connect` returned was answered at once in 30 of 30 repeats, and in 12 of
12 polling repeats the name already resolved before the return, where the lag on Docker
was 1.87 to 4.62 s (PV-R2-POLL, PV-R2-PRIME-IDLE). The resolver of the kernel
container's own network, which the Go process already asks, answers the unit name once
the container is a member of both networks (PV-R2-RESOLVER).
- (a) A dated note at decision 51: on Podman under decision 69, `plugin start` returns
  after the connect with no wait. The decision keeps its wait for the attach that leaves
  the no-network mode, which only Docker has. ADR-061 decision 45 words the line of the
  wait on each runtime.
- (b) A fixed 5 s on both runtimes, for one path of the code, at a cost of 5 s for each
  first attach on Podman.
- Recommended: (a). It is what the run shows on the runtime that decision 68 admits, and
  decision 51 as worded already makes no wait there, so no word of it changes but the
  dated note. The case of row G-GRPC, a channel of `grpc-go` already in the backoff of
  its resolver, was not run on Podman either, and a generation that is submitted after
  `plugin start` has returned does not meet it (decision 51). Needed before `plugin
  start` merges; it does not hold the acceptance of this part.
- **Withdrawn 2026-11-29.** The owner's answer (a) to question Q30 has the run of the Go
  probe on Podman decide whether `plugin start` waits after the first connect there,
  and the run is recorded above. It decides the point as option (a) words it, and the
  note of this date at decision 51 records it. No answer of the owner is asked.
- **Answered 2026-11-30, in the owner answers of that date: (a)**, decision 72. The
  answer is the point that the run decides, which the note of 2026-11-29 at decision 51
  records.

**Q34. What does `plugin start` read as the image of an instance on Podman?** Decision
36 never keeps a running container of the unit name "whose image reference is not the
reference by digest of the rendered unit". The run of decision 59 read the image on
Podman from `ImageDigest`, "since `ImageName` and `Config.Image` are the creator's
string", on a container that `podman create` made (row P3-CHECK). For a container that
Compose made through the compatible API, `ImageName` and `Config.Image` hold a tag of
the same repository wherever the image carries one, in the place of the reference by
digest that the fragment wrote, and where the store holds one image under two manifests,
`ImageDigest` reports one of them (PV-R3-IMAGEREF). Such a tag can come from a pull of
the tag `image-<hex>` of decision 47. A check that compares `Config.Image` refuses a
good instance.
- (a) On Podman the check reads the manifest digest, `ImageDigest` with `RepoDigests`,
  and the repository, as the record of the run of decision 59 reads it. One edge
  remains: a store that holds one image under two manifests reports one of them, in the
  run the local build's, and the check then refuses a good instance; it fails closed.
- (b) The check keeps reading `Config.Image` and refuses a tag, and the operator removes
  the tag.
- No line of decision 36 changes under either option; what does not hold is the reading
  of the run of decision 59 that `ImageName` and `Config.Image` are the creator's
  string.
- Recommended: (a). It refuses only where the store cannot show the digest of the unit,
  which leaves no instance unfenced, and it asks nothing of the operator in the common
  case. (b) refuses every good instance whose image the store also holds by a tag of its
  repository, after each pull of the artifact's tag. Needed before `plugin start`
  merges, with the code of `Unit`; it does not hold the acceptance of this part.
- **Answered 2026-11-30, in the owner answers of that date: (a)**, decision 73.

#### Edits made with this record, and left

Made, in this file: this section; the status of this part, at the head of the file and
at the head of the part, with a note at its list of proposed values; dated notes at
decisions 36, 51 and 70; and a note after the list "Left" of the section "Owner answers
of 2026-11-29". Elsewhere: the row of ADR-047 in the ADR table of `08` §3. No line of
ADR-041 or ADR-061 is edited.

Left, each named:

- the owner's answer to Q32, and after it the commit that marks this part accepted, with
  every edit of the section "Edits on acceptance of the S2b part" that no chosen option
  names, `08:1293` among them;
- the owner's answer to Q34, by a dated note at decision 36, before `plugin start`
  merges. Q33 is withdrawn, and the note of this date at decision 51 records what the
  run decides;
- the items of the list "Left" of the section "Owner answers of 2026-11-29" but the
  first two: the first waits for Q32, and the second is made by this section.

Note of 2026-11-30 (the owner answers of that date): the owner answered Q32 (decision
71), and the first item waits for nothing but the commit that marks this part accepted.
The owner's answer to Q34 is recorded by the note of that date at decision 36 (decision
73), and the answer to Q33, which this record withdrew, by the note of that date at
decision 51 (decision 72). The third item stands, and the section "Owner answers of
2026-11-30" lists what is left.

### Owner answers of 2026-11-30

The project owner answered on 2026-11-30 the three questions of the section "Runs on
Podman after the answers of 2026-11-29, recorded 2026-11-29", Q32 to Q34. This record
names that set "the owner answers of 2026-11-30". Each answer is the option that the
record recommended, (a), and decisions 71 to 73 each name the question they answer. Q33
was withdrawn on 2026-11-29, since by the answer to Q30 the run of the Go probe on
Podman decides the point, and the note of that date at decision 51 records what it
decides. The owner answered it all the same, with the option that words that point, and
decision 72 records the answer.

In the same set the owner answered questions Q26 to Q30 of the S2b part of ADR-061,
which that ADR records, and point 10.5 (d) of the licence record, which a dated note at
ADR-063 decision 45 records, since section 10 of the licence record stands on the branch
`s2b/integration` and not in this tree. None of those answers edits a line of this
part.

**The part is not marked accepted by this record.** With these answers every question of
the part and of its addition on the definition `sidecars` is answered, and no value of
the part waits for the owner. By decision 59 the commit that marks the part accepted
follows this record, with every edit of the section "Edits on acceptance of the S2b
part" that no chosen option names. Decisions 72 and 73 govern `plugin start`, and
neither held the acceptance.

71. **Install writes the systemd unit for Podman under `podman/`** (Q32 (a)).
    - Install writes the systemd unit for the rootless Podman of the site user at
      `remote/units/<plugin id>/podman/<unit name>.service`, beside the compose
      fragment and `<unit name>.service`, the unit for Docker, in
      `remote/units/<plugin id>/`. Root copies it into the manager's own directory as
      `<unit name>.service`, the same unit name as on Docker. The value that decision 70
      proposes is accepted as proposed, and it was the one value of this part that the
      owner had not accepted (the head of this part).
    - The unit has the unit name in the service manager on either runtime. ADR-061
      decision 48 finds the target of an id by a unit of that name, and the commands
      that it prints use `systemctl` with `<unit name>`, so none of them differs between
      the runtimes.
    - Install is told no runtime (decision 70), so every home with remote code holds
      both systemd units under `remote/units/<plugin id>/`, and root copies the one for
      the runtime of the site. Neither is enabled by its path in the home or linked from
      it (decision 31).
    - Edits: dated notes at the row of `remote/units/<plugin id>/` in the table of
      decision 28, at the bullet of decision 31 on both targets, at the bullet of
      decision 70 on the path of the second file, and at the list of proposed values at
      the head of this part.
    - Options (b) and (c) are not chosen: no unit file carries a suffix that root
      renames on copy, and no other path or name is given.

72. **On Podman `plugin start` returns after the connect with no wait** (Q33 (a)).
    - On Podman under decision 69, `plugin start` returns after the connect with no
      wait. The fixed 5 s of decision 51 stay for the attach that takes the kernel
      container out of the no-network mode, which only Docker has. Decision 51 as
      worded makes no wait on Podman, so it gains a dated note and no word of it
      changes.
    - The answer is the point that the run of the Go probe on Podman decides (rows
      PV-R2-POLL, PV-R2-PRIME-IDLE and PV-R2-RESOLVER), and the note of 2026-11-29 at
      decision 51 records it. The note of this date adds the answer and changes nothing
      that the note of 2026-11-29 states.
    - The case of a channel of `grpc-go` that is already in the backoff of its `dns`
      resolver stays read and not run, on Podman as on Docker (decision 51).
    - Edits: dated notes at decision 51 and at the bullet of decision 69 on the wait of
      decision 51 on Podman. The line of the wait on each runtime is ADR-061 decision
      45's (the list below).
    - Option (b) is not chosen: `plugin start` does not wait 5 s after the first connect
      on Podman.

73. **On Podman `plugin start` reads the image of an instance by its manifest digest and
    its repository** (Q34 (a)).
    - On Podman the image check of `plugin start` reads the manifest digest of the
      container's image, `ImageDigest` with `RepoDigests`, and its repository, against
      the reference by digest of the rendered unit,
      `<registry>/<repository>@sha256:<digest>` (decision 31). It compares neither
      `ImageName` nor `Config.Image`: for a container that Compose made through the
      compatible API they hold a tag of the same repository wherever the image carries
      one (row PV-R3-IMAGEREF).
    - The check fails closed. A store that holds one image under two manifests reports
      one of them, in the run the manifest of the local build, and where that is not the
      digest of the rendered unit `plugin start` refuses a good instance, with the
      difference named (decision 36). No container whose image the store cannot show as
      the image of the unit is kept.
    - Step 2 of decision 33, which compares the image reference by digest of a running
      container with the rendered unit, reads it in the same way on Podman, and what
      `Unit` reports of a container as its image reference (decision 38) is on Podman
      that digest and that repository. No word of either changes.
    - No line of decision 36 changes. Its bullet "The instance" gains a dated note that
      says how the image is read on Podman. The reading of the run of decision 59 that
      `ImageName` and `Config.Image` are the creator's string does not hold for a
      container that Compose made, and that record is not rewritten.
    - On Docker nothing changes.
    - Edits: a dated note at the bullet "The instance" of decision 36.
    - Option (b) is not chosen: the check does not read `Config.Image`, and the operator
      removes no tag.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 4). An image is held under a reference
      by digest where an entry of its `RepoDigests` names the same repository and digest
      in the full form of the name: a name whose first part has no dot or colon and is not
      `localhost` is on `docker.io`, `index.docker.io` is `docker.io`, and a name of one
      part there is under `library/`. Docker reports an image of Docker Hub in the short
      form, `alpine@<digest>`, and Podman in the full one, so the step image of `plugin
      verify` and `plugin smoke`, the label of `Boot` that says what it pulled, the `Held`
      of `Unit` `pull` and the preflight of the runner read both. Not chosen: a module
      that parses references, which would enter the register for what twelve lines of the
      standard library do.
    - Note of 2026-12-11, decided under the owner's delegation of 2026-12-05 (the eighth
      repair round of group 3, S2b report §4 (ax)). The form of a reference that the
      preflight of the runner reads admits one optional tag on the last name segment
      before the digest, as the grammar of a registry and Docker do:
      `registry.test/site/aiops:2026.12.0@sha256:<digest>` is a reference of a registry
      by digest, and a home whose `image.yaml` names it runs the step `suites`. The
      reference part after `@` stays `sha256:` and 64 lower-case hexadecimal digits; a
      tag in place of the digest is refused, as a path is. Not chosen: the shape of the
      seventh round, which refused a tag and narrowed the accepted set without a written
      refusal.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fourth
      review round of group 3, S2b report §4 (at) 8). "On Docker nothing changes" is read
      for the image store that the runs of this record held, the store of containerd,
      whose container inspect reports the manifest digest as `.Image`. The classic store
      of Docker, an engine before 29 and one upgraded to it, reports there the id of the
      image. On Docker the state of `Unit` also reads the `RepoDigests` of the image of
      the container, each in the form of the reference of the unit where the full names
      agree, and the image is the pinned one where the container reports the pinned
      digest, or where the runtime holds its image under the reference by digest of the
      unit, which only a pull by that digest gives it. The check still fails closed: an
      image held under no such reference is refused. Not chosen: the classic store
      refused by name, which turns away every Docker engine that has not moved its store.

#### What this record asks of the other texts

No line of ADR-041, ADR-061 or ADR-063 is edited with this record. The items of the list
of the same name in the section "Owner answers of 2026-11-29" stand, each made in its
own text before the code that it governs merges. With these answers the words of two of
them are fixed, and one point joins the item on decision 45:

- the S2b part of ADR-061, at its decision 45: the line of the wait after the first
  connect on each runtime, the fixed 5 s on Docker after the attach that leaves the
  no-network mode and no wait on Podman (decision 72); and the words of the refusal of
  an instance on Podman whose manifest digest or repository is not that of the rendered
  unit, with the difference named (decision 73);
- the S2b part of ADR-061, at its decision 48: the copy of
  `remote/units/<plugin id>/podman/<unit name>.service` into the manager's own directory
  as `<unit name>.service` (decision 71), with the step of lingering beside `systemctl
  enable --now` on Podman (decision 70).

#### Edits made with this record, and left

Made, in this file: this section; the status of this part, at the head of the file and
at the head of the part, with a note at its list of proposed values; dated notes at the
row of `remote/units/<plugin id>/` in the table of decision 28 (decision 71), at
decision 31, its bullet on both targets (decision 71), at decision 36, its bullet "The
instance" (decision 73), at decision 51 (decision 72), at decision 69, its bullet on the
wait of decision 51 (decision 72), and at decision 70, its bullet on the path of the
second file (decision 71); the answer under each of the questions Q32 to Q34; and notes
after the lists "Left" of the sections "Owner answers of 2026-11-29" and "Runs on Podman
after the answers of 2026-11-29, recorded 2026-11-29". Elsewhere: the row of ADR-047 in
the ADR table of `08` §3, which names this record. No line of ADR-041, ADR-061 or
ADR-063 is edited.

Not made, since the owner chose another option: a unit file with a suffix that root
renames on copy (Q32 (b)), a wait of 5 s after the first connect on Podman (Q33 (b)),
and a check of `Config.Image` that refuses a tag (Q34 (b)).

Left, each named:

- the commit that marks this part accepted, with every edit of the section "Edits on
  acceptance of the S2b part" that no chosen option names, as the records of 2026-11-27,
  of 2026-11-28 and of 2026-11-29 list them, `08:1293` among them;
- the code of `Unit` that reads the image on Podman as decision 73 says, before `plugin
  start` merges;
- the name of the network of the kernel container on Podman and the words of the
  operator's step, by a dated note before `plugin start` merges (decision 69);
- how the fake and the factory of the suite ask for the check again, with the minor of
  `launch` that adds the key of ADR-041 decision 49 (decision 67);
- the points that decision 56 lists as not fixed, with how the write of the labels is
  made safe against a run that is cut off, by a dated note before install of remote
  code and `plugin start` merge;
- what the lists "What this record asks of the other texts" of the section "Owner
  answers of 2026-11-29" and of this section ask of the S2b part of ADR-061, each in its
  own text, and what ADR-041 leaves before the proxy merges, as the note of 2026-11-29
  after the list "Left" of that section names it;
- not run: the unit for Podman under the service manager and a reboot with lingering on
  (row R23-NOTRUN). The systemd job of ADR-063 decision 50 proves the unit for Podman on
  what is built.

Note of 2026-11-30, with the acceptance of the part on that date: the first item is made
by the section "Acceptance of the S2b part, 2026-11-30". The others are still left, and
that section names them again.

### Acceptance of the S2b part, 2026-11-30

Note of 2026-11-30. By decision 59 the commit that follows the record of the run of
decision 59 marks the part accepted or brings the point back to the owner. The owner
answered the three points that the run brought back on 2026-11-29 (decisions 68 to 70),
and on 2026-11-30 the three questions that the runs of 2026-11-29 raised, Q32 to Q34
(decisions 71 to 73). The path of the unit for Podman, the one value of the part that
the owner had not accepted, is accepted as decision 70 proposes it (decision 71). No
question of the part or of its addition on the definition `sidecars`, and no value that
the head of the part lists, waits for the owner.

In the same set the owner answered questions Q26 to Q30 of the S2b part of ADR-061,
which that ADR records, and point 10.5 (d) of the licence record, which a dated note at
ADR-063 decision 45 records. The record of those answers in ADR-061 puts one question to
the owner, Q31 of that part, on the error and the words by which `Suite` reports a
binary that does not fit the image and a run that did not happen (ADR-061 decisions 81
and 84). It leaves the write of the answer to point 10.5 (d) into the licence record to
a commit on the branch `s2b/integration`, since section 10 of that record stands there
and not in this tree (its list "Left to later commits"). Neither names a decision or a
value of this part, so neither holds the acceptance. The points that this part leaves
before `plugin start`, install of remote code or `Verify` of remote code merges are due
before that code and not before the acceptance, as the sections "Owner answers of
2026-11-29" and "Owner answers of 2026-11-30" say.

**The part is accepted on 2026-11-30**, with decisions 23 to 73 as they stand with their
notes, the addition on the definition `sidecars` among them, and with the values that
the head of the part lists. It is accepted before the code that it governs merges into
`main`, as ADR-063 decision 2 has it. Each piece of that code still merges only once
every other text that governs it is accepted, and the points left below are due before
the code that each names.

**Edits made with this record.** In this file: the status of the part, at the head of
the file and at the head of the part, with a note at its list of proposed values; dated
notes at decision 1 (the layer of decision 23, and decision 47 for question Q13),
decision 2 (decision 25), decision 10 (decisions 35 and 37), decision 11 (decision 27),
decision 13 (the rows of decision 28, with the writers that decision 60 takes from
ADR-041 and from the S2b part of ADR-061) and decision 14 (the closed directories of
decision 30); notes after the lists of the sections "Edits on acceptance of the S2b
part" and "Owner answers of 2026-11-30"; and this section. Made before: the item on
decision 15, by its note of 2026-11-29 (decision 69); the answer to question Q9 at
decision 14, by its note of 2026-11-27 (decision 43); and the writers in the table of
decision 28, by decision 60 and by the notes of 2026-11-29 and 2026-11-30 in its row of
`remote/units/<plugin id>/`.

Elsewhere, the lines that the section "Edits on acceptance of the S2b part" cites at
`bbfd839`, each at its line in the tree of this record:

- `07:1850`, the row `Artifact`, now `07:1855`, and `08:393`, at the same line: the
  image digest of remote code is in the layer `image.json` and the image in the
  artifact's own repository (decisions 23 and 25), and the one row of remote code is a
  row of the artifact's own plugin (decision 27);
- `07:1865`, now `07:1870`: for remote code `plugin inspect` prints the image reference
  from the artifact's manifest (decision 25);
- `07:1854`, the row `Unit`, now `07:1859`, and `08:1293` and `02:313`, both at the same
  line: the fragment and the units under `remote/units/<plugin id>/` of the home, the
  table `sidecars.json`, root's copy of the systemd unit out of the home and the enable
  of the copy, and on the systemd target `aiopsctl plugin start <id>`, which attaches
  the kernel container after `systemctl enable --now` (decisions 28, 29 and 31).
  `08:1293` also gains the second unit, for the rootless Podman of the site user, at
  `podman/<unit name>.service` and copied as `<unit name>.service`, and lingering, which
  root turns on for the site user on Podman (decisions 70 and 71, and the note of
  2026-11-29 after the list of the section "Edits on acceptance of the S2b part");
- `08:432` (profile files) and `02:316` (composition source), both at the same line: the
  units, the endpoint table and the credential directories are files of the home
  (decision 28);
- `08:1181`, the row of ADR-047 in the ADR table of `08` §3: the S2b part, accepted
  2026-11-30.

Lines that state where this ADR stands, kept in agreement with its status: its row in
`00` §9, `00:785`, which gains the S2b part and its date; `03:633`;
`docs/design/community-first-2026-11.md:439`, now line 440, marked as amended; and the
plugin record, whose sections on publishing and on the start of a remote instance in §11
restate `08:393` and `08:1293` and are edited with them, marked as amended, and whose
list of amendments at its head gains a sentence on this acceptance. In ADR-041 and in
the S2b part of ADR-061, which wait for this acceptance, a dated note each.

Not edited:

- `08:506`, which stays with the commit that builds the clause in the one gate text
  (ADR-060 decision 16), as the section "Edits on acceptance of the S2b part" says;
- `00` beyond its row in §9: this part changes no decision of `00`. The catalogue rows
  of `sidecars` in `00:219` and in plugin record §5 state `Endpoint(name)` alone;
  ADR-041 leaves them to this part (the list "Not that commit's" of its section of
  acceptance), and the section "Edits on acceptance of the S2b part" does not name them;
- the decisions of the part, which keep their words with their notes, and the sections
  of runs, which stand as records of what was run. The lines of ADR-041, ADR-061 and
  ADR-063 that cite this part as proposed are dated text and stand as of their dates.

Left, each named, none of which holds the acceptance:

- the code of `Unit` that reads the image on Podman as decision 73 says, before `plugin
  start` merges;
- the name of the network of the kernel container on Podman and the words of the
  operator's step, by a dated note before `plugin start` merges (decision 69);
- how the fake and the factory of the suite of `sidecars` ask for the check again, with
  the minor of `launch` that adds the key of ADR-041 decision 49 (decision 67);
- the points that decision 56 lists as not fixed, with how the write of the labels is
  made safe against a run that is cut off, by a dated note before install of remote code
  and `plugin start` merge. The detection of SELinux of ADR-061 decision 83 follows that
  note, and `Verify` of remote code waits for it;
- what the lists "What this record asks of the other texts" of the sections "Owner
  answers of 2026-11-29" and "Owner answers of 2026-11-30" ask of the S2b part of
  ADR-061, at its decisions 45, 47, 48 and 76, each by a dated note there before the
  code that it governs merges; and what ADR-041 leaves before the proxy merges, as the
  note of 2026-11-29 after the list "Left" of the section "Owner answers of 2026-11-29"
  names it;
- `08:506`, and the catalogue rows of `sidecars` in `00:219` and plugin record §5, each
  by a commit that names its lines;
- not run: the unit for Podman under the service manager and a reboot with lingering on
  (row R23-NOTRUN). The systemd job of ADR-063 decision 50 proves the unit for Podman on
  what is built.

Note of 2026-11-30, after this record: the catalogue rows of `sidecars` in `00:219` and
in plugin record §5, which ADR-041 leaves to this part, are edited, since `00` wins over
the files that state both methods (`07:3`). Each gains `Report(name, attempt)` beside
`Endpoint(name)`, the two methods that ADR-041 decision 18 fixes and decision 61 keeps,
in the words of `03:113`, and each cites ADR-041 decision 18 and decision 61. The row of
plugin record §5 is marked as amended, and the sentence on this acceptance in the list
of amendments at the head of the plugin record names it. No other line of `00` beyond
its row in §9 is edited. Of the item of the list "Left" above on these rows, `08:506` is
still left.

## Addition of 2026-12-19 (S3, group 1; ADR-064 decision 36)

Status: dated addition of 2026-12-19 under the owner's delegation of 2026-12-05,
accepted before the S3 group-1 code merges (ADR-064 decision 2 and decision 51). It
amends decision 15 and supersedes the Docker one-detach of decision 45 and the Podman
kernel-only internal network of decision 69 for the kernel container. It names the
state of the implementation and weakens no written requirement.

- **Two networks.** The kernel container's network form gains two operator-nameable
  networks. The *store network* holds the kernel container and the bundled database and
  object store and has no route out. With the operator's own database or S3-compatible
  endpoint (the equal path of licence:53 and DR-15), it is an operator-named network
  that routes to those endpoints. The *routed network* carries the kernel's listeners
  and outbound dials: `dialer` for tenant-supplied URLs (S5), `identity-oidc`,
  `notifier-email` and the model endpoint (S5, S8a), and the public listener of
  `http-server` (S7 compose and Helm chart). The CI jobs and the S3 exit run with the
  store network alone, since no S3 row serves or dials outside the process.
- **Kernel start and `plugin start`.** The kernel container starts on the store
  network instead of the no-network mode of decision 45 on Docker and the internal
  network that held it alone of decision 69 on Podman. `plugin start` connects the
  kernel container to an instance's network with no detach on both runtimes. The
  networks of remote instances stay as S2b made them. Decision 51's wait after an
  attach that left the no-network mode has no case on either runtime; the other rules
  of decision 51 stand.
- **Test containers and exits.** `kernel-db` (PostgreSQL 16.15 by the register's
  digest) and `object-store` (SeaweedFS, pinned by digest from group 4) run as test
  containers, not service containers. The container support starts the stores on an
  internal network of the run (or a given network), publishes ports on the host
  loopback, and removes the container and any network it created at the end. The S2a
  and S2b exits' clean machines install into `dev`, so they gain the database and
  object-store containers, the bootstrap file of ADR-064 decision 23 and the key file
  of decision 14, and their kernel containers start on the store network instead of
  `--network none` with the credential and key files mounted and `--refs-dir` naming
  their directory (ADR-064 decision 36).
- **State on the group-1 line.** Decided here; the implementation is partial and no
  full implementation is claimed. Landed: `internal/container` has the store action
  `StartStore`/`StopStore`/`CleanStores` for PostgreSQL by digest on an internal
  network with loopback publish, readiness wait and cleanup, with its fake-runtime
  tests; `tools/teststores` is the entry point of `test-stores` and reports the
  loopback DSN and the container-network name and DSN, and `Makefile`/CI wire
  `test-stores`, `test-stores-clean` and the store environment. `launch` 0.7/suite 7
  adds the `Store(ctx, StoreRequest) (StoreState, error)` action to `Tools`
  (`NoTools` returns `ErrNotCarried`; fake and conformance cover it), and
  `internal/authoring.Tools.Store` wires start/stop/clean to
  `internal/container`. The S2a and S2b exit kernels now start on the store network:
  `test/internal/exitenv/stores.go` starts the store through that action, writes the
  bootstrap, key and credential files into the references directory, applies the
  bootstrap through `docker exec -i ... psql` in the harness, and `KernelArgs` mounts
  the references directory and passes `--refs-dir`; `test/internal/exitenv/kernel.go`
  and `test/remote/clean_test.go` use it, covered by structural tests with a fake
  runtime.

  Later on 2026-12-19, `plugin start` attaches the kernel container by `network
  connect` alone on Docker and rootless Podman, with no detach from `none`, and reads
  the network and container members again; a post-attach read or network-check error
  disconnects the kernel from the instance's network under a detached context as
  cleanup, and a refused connect runs no disconnect. The wait after an attach that
  left `none` has no case (no `FromNone` is reported). Fake-runtime tests cover this
  in `internal/container/unit_test.go`, `cmd/aiopsctl/units_test.go`,
  `cmd/aiopsctl/systemd_test.go` and `test/remote/running_test.go` structure.

  Later on 2026-12-19, `Boot` of `internal/container/run.go` starts the kernel
  container on the store network on both Docker and rootless Podman. `launch.BootRequest`
  gains `Network`, `DSN` and `RefsDir`. Where `Network` is non-empty it is joined and
  neither created nor removed; where it is empty `Boot` creates the internal network
  `aiops-kernel-<hash>` (the per-home kernel name) and records it in the container label
  `org.aiops.boot.network`, so `stop` and the undo of a failed start remove only a
  network that start created. `--network none` is refused before anything is pulled,
  created or run. A non-empty `RefsDir` must be an absolute path to an existing
  directory (refused before any pull, network creation or container run), is bound read-only at its own path and is
  passed to the kernel as `--refs-dir`; a non-empty `DSN` is forwarded to the container
  as `-e AIOPS_TEST_DSN`, by its name, with the value in the environment of the client
  (corrected on 2026-12-24, by decision 15). Neither appears when the field is empty.
  `internal/authoring.Tools.Boot` reads neither from the environment: a start that names no
  network and no references directory gets stores of its own, as `plugin smoke` of remote
  code does (replaced on 2026-12-23; ADR-061 decision 55). Fake-runtime tests in
  `internal/container/run_test.go` cover network selection and the `--network none`
  refusal, DSN environment forwarding and the read-only refs mount with `--refs-dir`.
  Note of 2026-12-23: what this list still held open is built, with the object store beside
  the database from group 4, but for two things (2026-12-24: the third was a run on a real
  container runtime; `s2a-exit`, `s2b-exit` and `s3-exit`, which run `Boot`, the attach with
  no detach and the exits, are jobs of the CI runs 51338962207 and 51355345389 of S3). The
  exit harness still applies the bootstrap file with `docker exec`, not as an init file of
  the store. The network wiring of compose and Helm is S7's. The path of the builder to the
  stores is recorded in ADR-044, in its additions of 2026-12-19 and 2026-12-22.

## Addition of 2026-12-20 (S3, group 1; ADR-064 decisions 26, 36 and 51)

Status: dated addition of 2026-12-20 under the owner's delegation of 2026-12-05,
accepted before the S3 group-1 code merges (ADR-064 decision 2 and decision 51). It
records the group-1 artifact bundles and the disabled-row reading of check 8; it
weakens no accepted requirement.

- **Disabled artifact bundle rows and check 8.** An artifact's bundle carries its
  rows disabled by design (ADR-060 decision 19). `plugins/sql-postgres`,
  `plugins/sql-platform` and `plugins/durable` now carry their one-row `bundle.yaml`,
  all disabled with their roles and placeholder config; step 7 of `plugin check`
  packs it and a distribution composes its own row. In check 8's last-provider
  clause, `boot/gate.go` treats a disabled row whose origin is an installed
  artifact bundle (`installedBundle(r) != "" && !r.Enabled`) as a bundle
  placeholder, not as a profile disabling the provider of a bound key. A row that
  a layer enabled, and any disabled row of the profile itself, still counts and
  denies when every provider is disabled. `TestLastProviderIgnoresDisabledArtifactRows`
  in `boot/coverage_g1_test.go` covers the admitted artifact row and the denied
  profile row.
- **State and pending.** `boot/gate.go` and `boot/coverage_g1_test.go` carry the
  clause and its tests; the SQL providers and `durable` carry their disabled
  bundles.

## Addition of 2026-12-23 (S3, group 4; ADR-064 decisions 3, 26, 33 and 51): the scope of an artifact's rows

Status: dated addition under the owner's delegation of 2026-12-05. It says how the two parts
that the scope of this ADR leaves to S3, the secret scope and the purge key, read the origin
record of decision 5. It weakens no accepted requirement.

- **One scope.** The scope of a row is the id of the artifact whose group it mounts under,
  and the plugin id for every other row. It keys the row's secrets, its `kv` entries, its
  objects under `aiops/<tenant>/<scope>/` and the namespaces that the registry of `durable`
  records. So two packs that instantiate one first-party plugin share none of these, and
  the rows of several plugins under one artifact share the scope of that artifact.
- **Where it is read.** The loader writes the origin of a row into `loader.OriginScope`, and
  nested children inherit it. A provider reads the entry and the origin of its consumer
  once, when it resolves the consumer's view, and `moduleTable` answers with the scope. No
  method takes it as an argument. For a `secret:` reference the launcher writes both values
  into the reference, and the resolver of `secrets` maps them the same way (ADR-064
  decision 38).
- **What stays the plugin's.** A schema, its roles and its job kinds are the plugin's, since
  the rows of several artifacts would share them. An `instantiable` plugin therefore
  declares none of them: only a `kv` prefix, a `blob` prefix and a secret scope (ADR-048,
  addition of 2026-12-19). A manifest of remote code is held to the same three, by gate
  check 9, and the proxy row of a remote plugin has the scope of its artifact.
- **The purge key.** `aiopsctl plugin purge <artifact id>` drops the namespaces of that scope
  and no other, and is refused while a row under the artifact, a disabled one included, is
  in the composition (ADR-042 decisions 2 and 3).
- **Tests.** The suites of `kv` and `secrets` mount one instantiable plugin under two
  artifacts, on the real rows, and hold each to its own data and a purge to one of them. The
  cases that run two packs of the test release on the built binary are those of ADR-064
  decisions 33 and 43, and land with the artifact-scope part of group 4.

## Note of 2026-12-23 (S6a; ADR-067 decisions 2, 4 and 9)

Decision 13 has the step that builds `plugin-manager` change the mount of the paths that it
writes. ADR-067 names those paths, the two that stay read-only, `trust.yaml` and
`operator/`, and the new ones: `incoming/`, `index/` and `operator/`, with the move of
`sidecars.json` into `remote/`. The table of decision 13 changed with the commit that built
the manager (its note of 2026-12-24).

## Note of 2026-12-24 (S6a; ADR-067 decision 10): the internal listener of a kernel container

- **Decision 13** gains two paths of the home that `aiopsctl` alone writes: `operator/`, the key pair of the
  site operator, and `incoming/`, the artifacts that it leaves for the plugin manager. The kernel reads both
  and writes neither.
- **Decision 15.** The container joins the routed network from S6a. Its internal listener is published on the
  loopback of the host, at the same port, and `run/admin.json` names that port.
- **Decision 32, point 4,** asks the step that builds a network listener to keep it off the networks of
  instances. The container has a name on the routed network alone, `kernel-admin` in the compose file, and
  `listen.internal` is that name with the port, so the listener has the address of that network and no other.
  An instance, on whose network the kernel container is too, gets no connection. Options: (a) that; (b)
  `0.0.0.0`, as a published port is mostly served, which every instance would reach; (c) a rule of the packet
  filter, which the home cannot carry. Taken: (a), under the owner's delegation of 2026-12-05. The cases of the
  unit dial the port from inside an instance.
- **Decision 32, point 4, on rootless Podman (note of 2026-12-25).** Decided under the owner's delegation of
  2026-12-05. There (a) works by chance. The forwarder of a published port runs in the network namespace of the
  container and dials one address of it, of any network that the container is on: Podman takes the first that a
  map of the networks gives, anew at each start and after each `podman network disconnect`, which `disable` and
  `remove` run (`GetRootlessPortChildIP` of the pinned 6.1.3). A kernel container is on two networks at the least.
  Of ten containers with a listener on one of two networks five could not be reached from the host at their start,
  on the pinned machine, and `aiopsctl` then says `no-answer` after a minute and writes the files for the next start.
  Taken: (d), `listen.internal` is `%self` with the port: a listener on every IPv4 address of the container, which
  closes a connection whose source is not the very address that it dialled. The forwarder is always such a source,
  and an instance never is, since Linux takes no packet from elsewhere that has an address of the host as its source.
  Fourteen of fourteen containers were reached, at the start, with two units attached and after one had left.
  **It is less than (a) in one point:** an instance that dials the port is answered by the TCP of the kernel of the
  host and then cut off, with no byte read and none written, where under (a) it is refused. It learns that the port
  is open and can cost an accept, and reaches no TLS, no token and no route. The decision asks for a listener that is
  off those networks or that an instance is shown not to reach, and this is the second. On Docker (a) stays.
  Not taken: (e) the other forwarder of Podman, `rootless_port_forwarder = "pasta"`, by which none of ten was
  reached at a port published on the loopback, and which Podman calls experimental; (f) a listener on each address
  that the container has at its start, which misses that of a unit, taken by the forwarder in three of fourteen;
  (g) a socket bound to the loopback device, which was reached by none of ten; (h) a filter on the socket that drops
  the first packet, the strict form, which the pinned kernel refused to the site user and to a container without
  added capabilities, and gave with `CAP_NET_ADMIN` and `CAP_NET_RAW`: the kernel container gets neither. `TestAListenerForThisHostAlone` holds the form, and
  `make systemd-units` that `aiopsctl` gets in on both runtimes and an instance on neither.

## Addition proposed 2026-12-23 (S5): the network allow-list of a remote plugin

Status: proposed on 2026-12-23 under the owner's delegation of 2026-12-05, ahead of the scope
record of S5, which is not accepted yet and decides it. It builds the allow-list side of
`capabilities.network` that ADR-063 decision 56 leaves to S5 at the latest, and ends the
refusal of that decision. It amends decisions 31, 32, 36 and 37 for a unit whose manifest
lists a `network` entry; the unit of every other manifest stays byte for byte as it was.

- **The decision.** The unit of a manifest that lists entries gains a second container, of the
  `aiops` image, that runs `aiops egress`: a proxy that serves `CONNECT` alone, admits only
  the listed `<host>:<port>`, and holds the only route out. (a) This proxy; (b) the refusal
  kept; (c) a proxy of a third party. Taken: (a). (b) breaks "S5 at the latest" of ADR-063
  decision 56, and (c) adds an upstream to read, register and follow for what one small
  package of the release does.
- **What the proxy checks.** The name in the request line is matched before anything is
  looked up, so no resolver is asked for a name that the list lacks. The address is checked
  once the name is resolved, on the dial itself, so no second answer passes; an IPv4 address
  in its IPv6 form is read as the IPv4 address, one that NAT64 (`64:ff9b::/96`) or 6to4
  carries is refused with it, by the check that `dialer-guarded` uses, a NAT64 prefix of a
  site's own being for its list, and the unspecified address is refused under
  every list, since the system takes it for its own loopback address. It answers 403 for a host, a port or an
  address that it refuses, 405 for every other method, a plain `GET` among them, 502 where the
  target does not answer and 503 beyond 512 open tunnels, and logs each refusal.
- **The networks.** The proxy is the third member of the network of the unit, under the alias
  `egress`, and the one member of a second network, `<unit name>-egress`, a bridge with a route
  out and no IPv6. The instance keeps the network of decision 32 alone, points 1 to 4 of
  which hold for it as written, and is told of the proxy in `HTTPS_PROXY`. The proxy forwards
  no packet (`net.ipv4.ip_forward=0`), binds nothing, publishes nothing, and runs as the user
  of the unit with no capability.
- **The image** is the one that `image.yaml` of the home names by digest, from which the kernel
  container runs (decision 13; ADR-061 decision 78). A home that names none is refused at
  install, before anything is written. A server that `dist build` writes serves the
  subcommand as the release does.
- **The entries.** An entry is a host with its port, and 443 where it names none, the port of
  `CONNECT` for HTTPS; any other port is written in the manifest. A `config:` entry is
  resolved by `plugin enable` from the config of the row, or from the default of the config
  schema: a URL, a host with an optional port, or a list of them. One instance serves every
  profile of the site, so the list is that of every enabled row of the plugin. A value that is
  a reference, which the server alone resolves, or no address is refused, and the row is not
  enabled.
- **When the unit is rendered again.** `plugin enable`, `plugin disable`, `plugin remove` and
  `plugin start` render it again where the list, the refused ranges or the image differ from
  what the home gives, and only there: any other difference is refused as before (ADR-061
  decision 45). `enable` does it before the row reaches the instance, with the lock released
  before the container runtime is asked, and puts the former list back where the row is not
  enabled. On the compose target the proxy alone is replaced; on the systemd target the
  command says that root copies the files again.
- **The refused ranges** are those that `refuse` of the enabled `aiops/dialer-guarded` row
  names, in every profile that names the plugin together, and link-local, `169.254.0.0/16` and
  `fe80::/10`, for a profile whose row names none or that has no such row (`00` section 5.7).
  A range in the IPv4-mapped form, which would match nothing, is refused, as that row refuses
  it.
- **The systemd target** has a second unit file beside each of the two of decision 70,
  `<unit name>-egress.service`. The unit of the instance requires it and starts after it, and
  it stops and restarts with that unit (`PartOf=`). Root copies both, and enables the first
  alone. Not chosen: the proxy started by `ExecStartPre=` of the one file, which the service
  manager ends before the next command of the unit wherever the runtime has no daemon.
- **What `plugin start` checks** (decision 36). A member of the network of the unit may be the
  proxy. The routed network is a bridge that is not internal, has no IPv6 and holds the proxy
  alone. The proxy has the image, the user and the uid checks of the instance, no mount, the two
  networks and the command of the fragment. A run that is refused stops what it started.
  `plugin disable` and `plugin remove` stop and remove both containers and both networks
  (decision 37).
- **`plugin verify` and `plugin smoke`.** `verify` reads no row of the home, so its unit admits
  the hosts that the manifest itself lists; `smoke` runs the proxy from the released image,
  with the row that it enables. Step 1 of `plugin check` no longer warns of an entry.
- **Limits.** A client that reads no `HTTPS_PROXY` has no way out. A plugin that dials with
  another protocol than TLS asks the proxy with `CONNECT` itself. A target that has IPv6
  addresses alone is not reached. Until root copies the files again, a running unit of the
  systemd target keeps its former list.
- **Tests.** `internal/egress` runs the binary; `internal/container` and the operations library run
  every check on a fake runtime; and `TestRemoteEgress` of `test/remote` runs the rendered files
  on Docker, with Compose and with the unit files, and on rootless Podman with the unit files:
  a refused host, port, resolved address and plain `GET`, and no route without the proxy. That
  case has run on neither runtime when this was written.

## Addition of 2026-12-23 (S8a start): the definitions

Status: accepted under the owner's delegation of 2026-12-05. It closes what the scope of this
record left for S8a start. Each point that was a choice names its options. The parts on `signals`
are built with their definition at S8b, and the rest at S8a.

74. **The read contract has two layers, and a check holds the line between them.** A first-party
    plugin outside a connector pack or a stack bundle asks a registry whose request is typed, and
    holds no query text. Query text is only in a plugin that injects `metricsQuery` or
    `logsQuery`, or that has a client of its own for one store. The check is the one that
    community section 6.2 asks for: `profile render` and the tests of the bundles fail when a row
    of `aiops-base` or of a pillar bundle has `metricsQuery` or `logsQuery` in the `uses` of its
    plugin. A text search for query languages was the other option; it finds words and not
    queries. The methods, the endpoint and the credential of the two keys are ADR-028.

75. **`tools` is the read seam, and a tool says what it covers in three texts.** `Signal` is
    `metrics`, `logs`, `traces`, `profiles` or `platform`; several tools may have the same.
    `Dialect` and `ScopeNote` are texts to show, one line of printable characters and at most 40
    and 120 bytes, and `Register` refuses others. No code compares or reads them. Which pillars a
    tool joins is the field `pillars` of its row config, a list of pillar ids, and not a field of
    the spec: the operator decides it, and the author gives the default.

76. **The config of a `tool-mcp` row:**

    | Key | Meaning |
    |---|---|
    | `endpoint`, `ca`, `timeout`, `maxBytes` | As the query rows have them (ADR-028) |
    | `auth: {secret, scheme}` | The name of a secret in the scope of the pack, read for each call, and how it is sent. The sample of `07` section 8.4 had a `${secret:}` reference with "read per call" beside it; a reference is resolved once, so it is a name. With none named, the row serves the tenant `default` alone (ADR-028 decision 5) |
    | `signal`, `dialect`, `scopeNote`, `pillars` | Decision 75 |
    | `allow` | The names of the tools that are offered. None other is, whatever the server lists |
    | `describe` | For each name a description of the publisher's own, which the model sees in place of the server's. Needed where the server's licence is not open |
    | `toolListDigest`, `toolDigests` | Below, and decision 96 |
    | `effects` | `read`, the one value. It says that the pack asserts it, and boot prints it |
    | `reads` | The names of `allow` that only read though their name or annotations say otherwise (decision 85). Boot prints them |
    | `runbook` | The host runbook of the pack, by its path in the content |

    Text parts of an answer are passed on. A picture, a sound or an embedded resource is left out
    and the result says so. An answer that the server marks as an error is a failed call.

    **The digest** is `sha256:` over the whole recorded list: for each tool its name, title,
    description, input and output schema and annotations, sorted by name, as JSON with sorted keys
    and no blanks. Other fields reach no model and are not in it. The row compares when it
    connects, when the server says that its list changed, and at each new session; it is FAILED when
    they differ, names the tools that do, and offers none.

    | Option | A server that adds a tool | A server that changes the text of an allowed one |
    |---|---|---|
    | (a) The whole list, as `05` section 5.5 and harness section 5.3 have it | Fails until the pack is updated | Fails |
    | (b) The allowed tools alone | Goes on | Fails |

    Taken: (a). (b) would be kinder, and the text asks for the list. The pack names the versions of
    the system that it was recorded against, so an update of the server is an update of the pack.
    A site that cannot wait records the list again and puts the digest in its profile layer.

    The bounds that a first-party read tool holds, a time range and a limit, are not enforced here:
    the arguments are the server's own, and no code of ours reads them. What holds is `timeout`,
    `maxBytes`, the lease on concurrent calls, the cap and the scrub.

77. **The footer of the first message lists, for each offered tool that names a signal,** the
    signal, the name of the tool, its dialect and its scope note, and once the runbook of the
    pack whose logs tool is offered. `context-pack` reads them from `tools` for the pillar and the
    tenant of the run, and never calls `Invoke`, so no endpoint, credential or name of a secret can
    get into it (`09` A11). The lines are ADR-030 decision 7. The texts come from a pack, so they
    stand inside the fence of the block like any other data.

78. **The names of `signals` are those of `07` section 4.6**: `Parsed{Signals, Truncated,
    CompleteSnapshot}`, `Signal{Kind, State, SourceID, Labels, Targets, ...}` and `Route{Suffix,
    Family, Auth, Busy, DefaultLabelMap}`. Added to the sketch:

    - `Busy` is 429 or 503, and 0 is 429. Both answers have `Retry-After`. Another value is refused
      at `Register`.
    - `Auth` is a value and no text: `signals.Bearer()`, or `signals.HMAC(...)` with the fields of
      decision 80.
    - `DefaultLabelMap` is a list of rules `{To, From, Kind, StripPort}`: `To` is a canonical label,
      or empty where `Kind` names an entity kind; `From` is the list of source labels, of which the
      first that is not empty wins. It is the form of a tenant's label map, so one reader serves
      both.
    - The suite takes a firing and a resolved fixture under one `SourceID`. A sender that sends no
      resolve says so on its route (`NoResolve`), and `verify-alert-cleared` then gives
      `uncertain` with `no_data` instead of waiting for what cannot come.

79. **What a label map may not do**, in the default map of a family and in a tenant's map alike
    (`09` A12). `Register` and the API refuse:

    | Refused | Why |
    |---|---|
    | `job` or the name of the alert as a source of identity | Neither is one thing in two places |
    | `cluster`, `namespace`, `env` as the source of `service` or of a host | They say where something is and not what |
    | `severity`, `priority` or a text annotation as the source of an identity | They change while the thing does not |
    | `rule_id`, `rule_pack`, `signal_type` or `pillar` as a target | They are lifted from a rule of ours, and a mapped one would claim the priority of a rule that nobody shipped |
    | The key-only kinds | No sender names them |

    One rule differs. `instance` as a host, with the port taken off, is allowed in a tenant's map
    and refused in a default map: whether `instance` is a machine is known for one source and not
    for a family of senders, and in a default map it would make each exporter of each customer a
    host.

80. **A `signals` contribution brings no verifier of its own.** It picks one of two that
    `signal-core` has and gives its values.

    | Option | Reaches | Costs |
    |---|---|---|
    | (a) Bearer, and HMAC-SHA-256 with values: the header of the signature, a prefix, hex or base64, the header of the time and the window | The senders that sign with a shared secret, the dashboard server and the GitOps controllers of the roadmap among them | A sender with a signature of another form waits for an addition here |
    | (b) A function of the contribution | Every sender | Code of a third party sees each request of the internet, before a tenant is known and before a limit, and says who sent it. A remote one would add a call to the one path that has 250 ms |

    Taken: (a). `00` section 4.1 gives a contribution the parse half only. The signed text is the
    body, or the time, a colon and the body where a header of the time is named. A sender that signs
    no time can be replayed, and what holds then is the check for a repeated body. A public key
    scheme joins as a third value with the first sender that needs one.

81. **A playbook holds no query text of a store** (`09` A13). It names the signal and what to look
    for, and points at the runbook of the bound pack, which does hold queries. The content lint
    refuses a fenced block in a playbook of `aiops-pillars-mvp` whose language is none of `text`,
    `sh` and `yaml`, and a reviewer reads the rest: no lint tells a query from prose.

82. **The ranges that `dialer-guarded` refuses on a self-host are the link-local ones by default**,
    and a site adds to them in the row config, as it is built. A customer's stores stand on
    private addresses, so refusing those would refuse the profile. In hosted the bundle of that
    profile names the ranges of the cell. The names of the hosts that a pack asks for are printed by
    `plugin inspect` and are no allow-list in the process (`00` section 5.7).

83. **`evidenceSources` is fixed at the start of P2**, in part 2 of ADR-028, with the shape that
    this record's design gave it: a typed request, typed lines, and what could not be seen. Nothing
    of S8a depends on it.

84. **The fixture directory of a pack**, `fixtures/<system>-<version>/`, is read by the connector
    scenario:

    | File | Holds |
    |---|---|
    | `scenario.yaml` | The family of the alert, the entity that its incident is keyed on, the signals that the footer has to list, and one call for each offered tool |
    | `alert-firing.json`, `alert-resolved.json` | The two payloads, as the sender sent them |
    | `tool-list.json` | The recorded list that the digest is over, for a server under an open licence; else the names alone |
    | `calls/<tool>.json` | For each call the arguments and the answer |
    | `model.cassette.jsonl` | The turns of the model, in the form of `llm-provider-replay`, by hand or from weights of ADR-027 decision 12 |

    The scenario fails when a file holds a credential by the patterns of the content lint, or when a
    call that the harness makes has no recorded answer.

The next decision was made on the same day as those on `signals` below, which have 85 to 95.

96. **What building `tool-mcp` settled** (2026-12-24, decided under the owner's delegation of
    2026-12-05).

    - **Whose credential reads the list.** The row is of process scope, and the secret of its
      `auth.secret` is of a tenant. So the row connects as the tenants of the site, one after the other,
      until one has a session, and `tenantMint` lists `aiops/tool-mcp`. With no secret named it connects
      as `default`.

      | Option | |
      |---|---|
      | (a) As above | The digest says that the list is the recorded one, whoever read it, so one session is enough to register the tools for all |
      | (b) At the first call of a tenant | No run is offered a tool that is not registered, so there is no first call |
      | (c) With no credential | Fails at each server that asks for one |

      Taken: (a). Each tenant has a session of its own for its calls, and each is compared before its
      first call. A tenant with no credential lacks a prerequisite of the tools and is not offered
      them.
    - **A server that is away is no failure of the row.** The activation waits four seconds for the
      first session. After that the row is ACTIVE and offers nothing, says so in the log and tries again
      after one second, and then ever less often up to once a minute. FAILED is for what no later try
      mends: another list, a name of `allow` that the list has not, a tool whose name or annotations say
      that it writes, and a name that another row has taken.
    - **The verbs of change** (extended 2026-12-25, after the review of the release) have those of alerting, incident and cluster servers beside those of files and
      issues: `acknowledge`, `resolve`, `mute`, `snooze`, `rollback`, `drain`, `cordon`, `evict`, `reboot`, `run`, `sync`, `edit`, `grant` and their like. For a server
      whose licence is not open the name is the only check that needs nobody's word. A read that has one of them, such as `get_run`, is named
      in `reads`, and the boot warns of it. A `readOnlyHint` that a server writes down as `false` looks like one that is absent in what the library
      decodes, so it counts for nothing by itself.
    - **A list that differs for one tenant** (added after the review of 2026-12-24). A server may list
      tools by what a token allows, and the row is of process scope: failing it for the token of one
      tenant takes its tools from all. One tenant speaks for the row, the first whose session had the
      recorded list. Where its list differs, the others are compared at once, however new their sessions
      are, and the next one with the recorded list speaks for the row. The row is FAILED when each tenant
      with a credential was reached and none gets the recorded list, at boot as later. While one of them is
      not reached, for which a refused credential counts too, nobody knows what it would get: the row stays
      ACTIVE and tries again. A tenant whose list differs is answered `unavailable`, with no call sent, the
      log names it with the tools that differ, and it is compared again at its next call. The first
      time that a tenant gets a new list, the one that speaks for the row is compared at once, and every other
      tenant before its next call.

      | Option | |
      |---|---|
      | (a) As above | A narrow token harms its own tenant alone, whichever that is. A real change fails the row within seconds where every tenant is reached; where one is not, no call is sent by the other list, and the row fails once that one is reached or has no credential any more |
      | (b) Any list that differs fails the row, as it was built | One tenant can switch a pack off for the site |
      | (c) The allowed tools alone are compared for a tenant | Decision 76 took the whole list, for reasons that hold for each session |
      | (d) The list of the tenant that speaks for the row fails it, as it was built at first | That tenant can switch a pack off for the site, and so can any one whose list is the only one read at boot |

      Taken: (a).
    - **What says that a tool writes.** `readOnlyHint` false with a `destructiveHint` of either value or
      an `idempotentHint`, which by the protocol have a meaning for a tool that writes alone; and any
      word of its name that is a verb of change, not only the first. That refuses some tools that read,
      such as `get_last_update`: `reads` names them, and boot prints the names, since it is the word of
      the publisher as `effects` is.
    - **No text of the server holds the credential.** An error, a refusal and an answer pass through
      `secrets.Hide` with every form of what was sent: the token, and for `basic` the pair, the password
      and their base64. In an answer that is data a credential of fewer than eight characters stays, since
      cutting such a word out of each line would show it.
    - **When it compares.** At each new session, when the server says that its list changed, and before the
      next call once the stream on which it would say so has ended. A session is used for ten minutes at most, so a server that
      tells nobody, or that has no sessions, is compared at least that often while the row is up. A
      session that the server forgot is opened again, once for a call.
    - **`toolDigests`**, a new and optional key: the digest of each tool of the recorded list by its name.
      `toolListDigest` alone says that a list differs and not where, and the row has to name the tools.
      Without the key it names them by the list that matched last, and where there was none it says
      that it cannot. The row writes both values of a list that it refuses to its log, which is where a
      publisher or a site takes them from. The other option, the list that matched last kept in `kv`,
      says nothing at the first start, which is when a pack most often meets another version of its
      server.
    - **The text under the digest.** Each tool is an object with `name`, `title`, `description`,
      `inputSchema`, `outputSchema` and `annotations`, each where the server gives it and is not empty. In
      `annotations` a hint that is absent is written with the default of the protocol (`readOnlyHint` and
      `idempotentHint` false, `destructiveHint` and `openWorldHint` true). A tool of the list that the
      library leaves out for its own reasons is in the text all the same. The digest of one tool is over
      its object.
    - **The parameters.** A tool of the platform is refused with a keyword that nobody checks (ADR-052
      decision 2), and servers use more. A `$ref` is replaced by what it refers to, `const` by an `enum`,
      and an alternative with `null` by its other side. Every other rule goes into the description of the
      value that it is about, as "the server also holds it to": the model reads it, and the server
      checks it. A reference to a schema that it stands in ends there with a sentence that says so, and a
      tool whose parameters are longer than 32 KiB is refused by its name, since each request carries them. The alternatives are to refuse such a tool, which most servers have, and to drop the
      rule unsaid.
    - **The name** that the model sees has an underscore for each character that a model server does not
      take in a function, such as a dot. `allow`, `describe` and `toolDigests` have the name of the server.
    - **How a call ends** (ADR-053 decision 19). An answer that the server marks as an error is `failed`,
      as decision 76 has it. An error of the protocol for invalid parameters is `refused`, since the call
      is at fault. A reference holds the arguments as its query.
    - **A redirect is not followed**, the row has no other transport and no other endpoint, and the client
      says to the server that it has neither sampling nor elicitation nor roots.

**Still open, by name.** The naming rules of the vendors that publish none, and a lawyer's reading of
a plugin id as a technical identifier (T7 of `08` section 5.2): both are due before the first pack of
such a vendor is listed, and neither holds a definition back. The composite licence of the MCP SDK was
read at its pin, v1.9.1, on 2026-12-24 (L13).

**What it changes elsewhere.** `07` section 8.4 has the name of a secret in its sample row, and `07`
R12, R14 and R15 and `09` A11, A12 and A13 point here.

## Addition of 2026-12-24 (S8b): `signals` as built

Status: accepted under the owner's delegation of 2026-12-05. Decisions 78 to 80 are built as they
stand, in `sdk/def/signals/v0`, `signal-core` and four `signal-ingest-*` rows. The points below
came up in the building; each that was a choice names its options.

85. **A payload that comes again is a repeat for 30 seconds, and news after that**
    (`signal-core`, `repeat`). `00` section 2.1 row 5 answers a repeated body with 200 and writes
    nothing, and gives no time. The alert router sends the same bytes for as long as nothing
    changes, so without one the beat of the dead-man watch would be read once in the 30 days that
    a payload is kept, and an alert that still fires after a person resolved its incident would
    never open another.

    | Option | A retry after a lost answer | The beat each minute (ADR-021) |
    |---|---|---|
    | (a) A repeat for as long as the payload is kept | Absorbed | Lost after the first |
    | (b) A repeat for a time below the shortest interval of a sender | Absorbed | Read each time |
    | (c) No check, and the key of each signal alone | Read twice, to no effect | Read each time |

    Taken: (b). There is still one row for one payload: its time moves, and its job runs again. A
    signal has the id of its row, its idempotency key and its state, so what is read again is the
    same signal with a new time, and the event says so again. A subscriber is idempotent on that id.

    What this asks of the row (addition of 2026-12-24):

    - **The key has the route**: `(tenant, row, suffix, sha256(body))`, where `00` section 2.1 row 5 has
      the row alone. A sender that was pointed at the wrong route sends the same bytes to the right one
      once it is mended, and by the row alone they were a repeat of what was refused.
    - **A group that waits has a job that will see it.** One that was not read yet has its job. One
      that was read gets a new job with no key, since a queue may count the last one as running after
      its end was committed, and an enqueue under its key then inserts nothing. A job ends its group
      only for the time that it read; when the payload came again meanwhile, it runs once more.
    - **What a group said stays readable** while it waits to be read again, since the event of the last
      reading may still be on its way.
    - **The later payload counts, whichever is read last.** A job holds the row of each signal and joins
      what it read with what is stored: the time, the group and the texts are of the payload that came
      later, and the targets of a change are those of every notice of it.

    A note of 2026-12-26, decided under the owner's delegation of 2026-12-05, records the repairs at the review: the job of a new
    group is unique on its id while the group waits to be read, and one payload that lists a change twice unions the targets of
    both items before it is stored, as two jobs do.
    2026-12-26 — Decided under the owner's delegation of 2026-12-05: a group reports what its own payload said about a finding.

86. **The event `signal.received` is one for each group**, with the id of the group and how many
    alerts, changes and findings it has. The consumer reads the group. One for each signal was the
    other option: a listing of findings may have thousands, and one that is empty has none, though
    an empty listing that is complete is what closes the findings of its scope (ADR-018).
    `Parsed` therefore has a `Snapshot` beside `CompleteSnapshot`: the cluster, the scanner, the
    scope and the time of the listing, and for the index the scopes.

87. **A token names its tenant**: `aiops-in.<tenant>.<32 random bytes>`, kept as its SHA-256, as the
    keys of ADR-012 and ADR-068 are. No table of all tenants is read to find whose it is. Every
    route asks for one. The signature of decision 80 stands beside it, under a secret of the tenant
    in the scope of `signal-core` whose name is `signing-key.<row>` and the suffix of the route.

88. **The routes of an operator are `/v1/admin/signals/tokens` and `/v1/admin/signals/maps/{kind}`**,
    on the internal listener beside those of `admin-api`, and owned by `signal-core`, whose tables
    they write. They ask for `secrets.write`: a token is a secret, and a map says which entity an
    alert is of. A permission of their own was the other option, for a role that no profile has.
    A map is written on the version that it was read at, and an older one is refused.

89. **A map that comes later changes no signal that is stored**, though the signal is sent again:
    it keeps its labels, the versions that made them and the criticality of its key. Only its
    placement is asked for again, since the incident may have ended.

90. **`correlator` is asked for alerts alone**, one at a time, and answers a `Placement`: the key,
    the fingerprint, the rule, the priority with its basis, and the policy. It gets the criticalities
    of the tenant as a function, since the priority needs that of the key, which it alone knows.
    The count of a cut payload goes with the first alert of the group that is no `Watchdog`, since that
    one is not shown to the storm. A placement with no key says
    that the alert belongs to no incident, which is what `Watchdog` gets.

91. **What bounds a tenant beside the bucket** is in the config of the row where
    `tenants.Limits.Ingest` says nothing: 5,000 payloads that wait and 4 GiB in a day. Above either
    the answer is the busy one. A payload that has waited for an hour counts no more, so a sender
    that fails holds up no other one.

92. **A shed request is counted under the label `row`.** `03` section 10, A11, wanted the label
    `plugin` to be the row, and a provider of metrics writes that label itself, from the module
    table (ADR-064 decision 18).

93. **The jobs of one process have two transactions at a time.** The rows of a large payload take a
    while, and ten workers on a pool of four connections made a request wait for 0.5 s at the 99th
    percentile. With the bound it is under 50 ms, against the target of 250 ms, for payloads of 100
    alerts from four senders at once, the database of the test on the same machine and no network.

**What the senders do with a busy answer.** `make sender-suite` runs each against the shipped row:

| Family | Sender | After a 429 with `Retry-After` |
|---|---|---|
| `alert-router` | Alertmanager v0.33.1 | It does not try again at once. The group comes with the next `group_interval`, and a resolve does too |
| `dashboard-alerting` | The dashboard server 13.3.1, with a signature | The same, with the next `group_interval` |
| `gitops` | The notification engine of Argo CD, v0.5.0, with the template of the row | It waits as `Retry-After` says and tries again, up to `retryMax`, 8 in that template |
| `gitops-signed` | The notification controller of Flux, v1.9.4 | The same, four times at most |

So no shipped family loses a delivery to one busy answer, and none needs 503. The two GitOps senders
give up after their last try, so a tenant whose bucket stays empty for minutes loses a change, and
the count shows it. The row of findings has a sender of ours, `aiopsctl findings push`, which waits as
`Retry-After` says and tries again within its job (ADR-018 decision 30); the suite runs it as
its row registers it. Whoever writes the generic JSON decides for himself.

94. **`signals` is `contrib` for its parse half, and a remote parser is held to what one in process
    is.** The layout is in the addition of 2026-12-24 to ADR-041 on `signals`. The dispatcher does
    not know which of the two it calls. A remote one refuses a payload for good only by the name of
    `ErrPayload`; whatever else goes wrong between the two processes leaves the payload waiting.

    | Option for an answer that is not in the form | A parser with a fault | A parser that lies |
    |---|---|---|
    | (a) An error of the row: the payload is read again until it is too old | Its payloads are read once it is repaired | It delays the payloads of its own family |
    | (b) The payload is refused | Alerts are lost to a fault that a restart mends | The same, and each payload is lost |

    Taken: (a). An answer that decodes and that `Parsed.Check` refuses is one that is not in the form.

    A parser that answers nothing holds a worker of the class `ingest` for its whole deadline, and the
    guard counts for each tenant by itself. So `signal-core` counts each row over all tenants beside it.
    The calls of a row in flight in a process have the one cap `guard.inFlight`, 8, which leaves two of
    the ten workers to the other rows. Once the deadline ended calls of `guard.breakAfter` tenants, two at
    the least, with no answer of the row between them, the row is asked once for each `guard.rest`. The
    tenants that wait then take turns: the one whose last call is the longest ago has the next. A tenant
    that finds no place free is remembered for as long as its job looks again, 15 s, and the next free
    place is kept for it from each tenant with more calls in flight. So where a part of the payloads of one
    tenant hangs, whose own breaker never opens since others of them are read in between, that tenant does
    not hold all eight.
    (a) As stated; (b) the breaker counts each error over all tenants, by which the payloads of one tenant
    would withhold those of another; (c) it counts each deadline, once two tenants had one. Then a tenant
    with many payloads that hang shuts the row with the first deadline of another tenant, and has nearly
    every trial after that. Taken: (a). What hangs for the payloads of one tenant alone withholds nothing
    from the others. It makes them wait where it has every place, for a deadline and the 5 s after which a
    job looks again. For the places: (d) a cap for each tenant below that of the row, which two such
    tenants fill; (e) no cap over the tenants, by which they fill the workers of every row. In
    `TestSignalsAParserThatHangsOnDSN`, 20 tenants with 8 payloads each for a row that hangs, an alert of
    another row waited for 1.1 s at the most, where the first was not read within 10 s.

    `example/signal-ingest-remote` is the example, and it reads a sample family whose
    sender tries again after a 5xx alone (`00` section 7.1, leg C).

95. **The payloads of a parser that runs elsewhere are in `fixtures/signals/`**, as the sender sent
    them, with `cases.json`, which says for each route which file is the firing one, the resolved
    one, the cut one with its count, the changes with their outcome and targets, the complete and the
    partial listing, and those of other families. The suite of `signals` reads them with
    `conformance.Fixtures`, in process and in the runtime remote, where no Go of the plugin can hand
    them over. The names are of the obligations and not of one file each, since one payload serves
    several.

**The commands over the routes of decision 88** are the row `command-signals` of `aiops-stack-cli`:
`ingest-token create`, `list` and `revoke`, and `label-map show` and `apply`, for the maps of all three
kinds. `show` prints a map in the form that `apply` reads, with its version, so an edit of a map that
somebody changed meanwhile is refused. The routes are on the internal listener, so `AIOPS_API_URL`
names that one, and `caFile` of the row the authority of its certificate. With no address the site is
the one that runs on the home of the command: `run/admin.json` there names the port and the one
certificate that is taken, as for the commands of plugins (ADR-067 decision 10). The token is that of a
person at the site's issuer in both cases, since the site operator has the plugin operations and no
other permission (ADR-067 decision 9).

**What it changes elsewhere.** `03` sections 8.8 and 10 (A11) and `00` section 2.1 row 5 point here.

## Addition of 2026-12-25 (S8b): the connector scenario as built

Status: accepted under the owner's delegation of 2026-12-05. It closes ADR-060 decision 49, whose second
scenario this is, and the reading that decision 84 left to the build.

97. **What building the connector scenario settled.**

    - **It boots the server that `aiopsctl` is.** `aiopsctl` and `aiops` have one module table (ADR-061
      decision 24), so step 8 boots the shipped profile `aiops-only` in its own process, on a throwaway home
      and database, as `plugin smoke` boots a server beside it (`cmd/aiopsctl/connector`).

      | Option | |
      |---|---|
      | (a) As above | Every `aiopsctl` has the scenario, that of a site's distribution with the site's own plugins, and it grows by the three suites of step 5 alone. One that is built in the repository has no suite of a registry (ADR-060 decision 46), so its `plugin check` still ends at step 5 |
      | (b) One more test binary under `suites/`, as the echo scenario | A second copy of the whole server inside `aiopsctl`, and none in the `aiopsctl` of a site |
      | (c) The rows of the script on a kernel of the test kit, with fakes | Proves the fakes. The profile, the gate, the group of the pack and its secret scope are not in it |

      Taken: (a).
    - **The pack is in the home as `install` keeps it**: its files, its lock and its content under its digests,
      with a statement of the suites that step 5 ran and of the scenario itself. Drafts outside the reserved
      owners use `allowUnsigned`.
      So its rows mount in the group of the pack, and their secrets and their runbook are the pack's. The rows
      are enabled with their own config, the default rows that read a store are off, and what the scenario
      sets is the endpoint of a `tool-mcp` row and the URL of a `notifier-webhook` row.
      A `contrib/` draft is signed with a throwaway release key for that replay home alone
      (decided under the owner's delegation of 2026-12-05). Replay of a signed reserved pack
      from the index or `plugin verify` uses the original artifact and the binary's release
      key, not the draft key. Both use install's signature check and kept files. `contrib/`
      packs need that release signature; `aiops/` packs remain refused.
    - **Replay is held by the dialer.** `dialer-guarded` of the site refuses every address that is not of this
      host, whatever a config names, so no run of a scenario asks a live system. The database is that of
      `AIOPS_TEST_DSN`, else one that the toolbox starts, else the embedded engine. The object store is an
      address that nobody serves, since no step of the script keeps an object.
    - **Which scenario a pack runs.** A pack whose rows feed `tools`, `signals` or `notifiers` runs the
      connector scenario, and every other one the echo scenario, which stays for the toy plugins. The report
      names `connector`, version 1, with one half, `kernel`: `00` section 6.2 made one of the two that the
      community record had. The version rises with a change of what the script asks for.
    - **`cleared`** is read from the incident: each of its alerts is over by the recorded resolve, the
      timeline says that they cleared, and the incident is resolved. The verdict of that name is about a change,
      and a pack makes none: `verify-alert-cleared` reads the same signals for one.
    - **The fixtures** of decision 84 are read as follows.

      | File | Reading |
      |---|---|
      | `scenario.yaml` | `alert: {family}` with `alert-router` or `generic-json`, or `alert: {path}` for the route of another sender; `entity`; `signals`, which are all that the footer may list; `calls`, for each tool the arguments of one call or more, which the recorder makes |
      | `tool-list.json` | `{attribution, tools}` for a server under an open licence, whose licence text stands beside it as `LICENSE`, or `{names}`. For names alone the replaying server lists the tools with the texts of `describe`, and the site takes the digest of that list, since what the live one says is not in the pack |
      | `calls/<tool>.json` | A list of `{arguments, answer}` with the result of the MCP server as it was, or `{arguments, exchanges}` for a tool of the default pack, whose far end is a query API |
      | `model.cassette.jsonl` | Turns with no request, which answer whatever the release asks: a new text of a persona makes no recording old |

      A pack has one such directory. A second system is a second pack.
    - **The suites of `tools`, `signals` and `notifiers` on the rows of a pack** (step 5) run on the same
      recording: each case mounts the plugin of the row with a replaying server of its own. A payload of the
      generic form is read from the two alert files. A pack with no recording fails with one line for each
      obligation and one that says what is missing, which is the work list of a fresh pack.
    - **Step 3 for a pack**: the digest of a `tool-mcp` row and that of the recorded list are one, `allow` names
      tools of the list, none of which says that it writes but those of `reads`, recorded texts need an open
      licence under `integrates`, the rules under `content/rules/` have `rule_id`, `rule_pack` and a
      `signal_type` of ADR-026, and no file of `content/` or `fixtures/` has the form of a credential that a
      service issues. Since 2026-12-25 recorded texts need the text of the licence beside them too, `LICENSE`, here and in the index; the static
      labels of a rule name one entity at the most; and a file of `content/rules/` in which no rule is read is a warning. What
      an expression names no lint reads: that a rule names one entity is what the scenario proves, on the alert that it emits. So
      where a pack has rules, the recorded alert carries the `rule_id` and the `rule_pack` of one of them, or the scenario fails, and step 3 warns of each rule
      that no recorded alert is of. A rule may be of a type that pages nobody, so the scenario asks for the line that nobody is paged only from the priority on at which somebody would be. (a) As stated; (b) one recorded alert for each rule, which asks an author to break a system in each way that he
      watches for. Taken: (a), decided under the owner's delegation of 2026-12-05.
    - **The recorder** is `aiopsctl plugin check --write` with `AIOPS_SNAPSHOT=record`. It asks the MCP server of
      `AIOPS_RECORD_ENDPOINT` for its list and for each call of `scenario.yaml`, with the bearer token of
      `AIOPS_RECORD_TOKEN`, writes the files without it, and prints the digest. Where the author has no turns
      of a model it writes them by hand, so a recording needs no model: as many calls in a turn as have 48 KiB of answers, since a model gets
      all the answers of a turn at once, and it writes these again with each recording. The calls of a tool that is allowed no more go. The two payloads come from the author's
      own sender. A flag of the command was the other option: `07` section 8.3 has the variable, and a flag
      would have made a check that reaches a live system look like any other.
    - **The index** runs the scenario of a pack on the files of its artifact, as a refusal with the rule
      `scenario`; an `aiopsctl` that does not carry it says so. The attestation of the author names the
      scenario too, and the index does not take his word.
    - **The reference pack** is `example/connector-victorialogs` in `examples/reference-pack`. Which system it
      targets was open (community record section 9, O3), with one candidate; it is that one, recorded from
      release v1.53.0 of the store and v1.11.0 of its MCP server, commit `cce7f0b6`, which lists the 13 tools that
      `07` section 8.4 counted, each with `readOnlyHint`. `make infra-suites` runs it and the default pack on
      each commit (`test/connector`).
      It lies in the module that a release is built of, and a release took each directory with a `plugin.yaml`
      for a plugin, so no release could be built with it (found on 2026-12-25, when the test release was built
      with S8b). The module table passes over a manifest that names no runtime and has no Go file beside it.
    - **The sample sender** of leg C2 is the family of `example/signal-ingest-remote`; `test/senders` has the
      sender, which tries again after a 5xx alone, and shows that a 429 would lose its alarm. `aiopsctl plugin
      new signals` writes such a contribution, in Go in process or remote, or in Python.

    **Not here.** Templates for `tools`, `notifiers` and `harnesses`.
## Addition of 2026-12-25 (S8b): a bundle of the release by its name

Status: accepted under the owner's delegation of 2026-12-05. It adds one form of the argument to `plugin install`
and to `plugin remove`; decisions 1 to 10 hold as written for an artifact.

98. **`plugin install <bundle>` takes a bundle that the release ships.** `00` sections 2.4 (W8, W13) and 4.4, and
    `07` section 14.2, have an optional bundle turned on "with `plugin install` and `plugin enable`". The command knew an artifact and a
    directory, so the one way was to edit `profile.yaml` and the profile layer by hand.

    - **What the name is.** One word with no `/`, `:`, `@` or `.` that names a bundle of `dist/bundles` of the running
      release (`operations.BundleName`). An artifact goes by a reference by digest, and a directory by a path, so no argument
      has two meanings. A running process refuses a path from the network (ADR-062); a bundle name is none and passes.
    - **What it writes.** The name at the end of the list of the profile, and `{id, enabled: false}` for each row that it brings, in the profile
      layer: the rows are off, as those of an artifact are, and `plugin enable <row>` turns one on. A
      row that stands in a group counts, and the group does not. Which rows they are is read by composing the profile with and without the
      bundle. A list that does not compose is refused, and nothing is written.
    - **What it does not write.** No lock entry, no blob and no signature check: the binary has the bundle and its modules, and the
      signature of the release covers both.
    - **`plugin remove <bundle>`** takes the name off the list and drops the `enabled` of its rows from the profile layer. Any other departure
      of such a row stays and is named in a note. It refuses what the profile is shipped with, and, as for an artifact, a
      bundle on which a row that is on depends.
    - A bundle that the release holds back, such as `aiops-harness-external` (ADR-003 decision 11), is unknown to the command.
    - Alternatives: (a) as stated; (b) shipped profiles that list the optional bundles with their rows off, against W8 and W13, by which no
      shipped profile lists one; (c) each optional bundle as an artifact in a registry, which an air-gapped site would have to fetch although its
      binary has it. Taken: (a).
    - Proof: `TestAnOptionalBundleIsInstalledByItsName` of `test/connector`, on the shipped table.

99. **The address of a contribution to `signals` has the group of its row**, where the row stands in one:
    `/v1/ingest/<group>:<row>/<binding>`, since the id of a composed row has it. The two examples of the GitOps senders, the help of
    `aiopsctl findings push` left the group out, and each address was a 404 on the shipped profiles. `test/senders` holds every
    address that a file for a sender or a help names against the rows of `self-host-full`.

100. **The host runbook of a pack is proven too** (the review of the release, 2026-12-25). A row of `aiops/tool-mcp` could name a runbook that the
    pack does not hold: `context-pack` leaves such a one out, and check and scenario passed. Step 3 of `plugin check` now wants the file under `content/`,
    and the scenario, where the entity is a host and the signal of the row is logs, wants the line `host runbook:` in the first message. `plugin verify` runs that scenario on an artifact
    and had left out its content layer, which decision 2 has it fetch, so it proved a pack without its runbook: it unpacks the layer now. The version of the
    scenario stays 1, since no release has served it yet.

101. **`tool-mcp` writes into no error of its library** (2026-12-25). It took a credential out of what a server said by changing the error in
    place. Some errors of the library are one value for the whole process, so two sessions raced for its text, and what was hidden for one
    row stayed changed for all. The row hands on a copy.

---

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
