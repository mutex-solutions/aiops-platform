# ADR-060: Scope and working rules of S2a (the authoring path)

- Status: **accepted 2026-11-23 by the project owner.** The owner answered all 22
  questions on the same date with the recommended option of each; the section "Owner
  answers of 2026-11-23" records them as decisions 37 to 58. S2a starts with this scope
  (s1-report:29). **Closed 2026-11-26:** the owner approved the S2a exit report
  (`docs/design/s2a-report.md`) and closed S2a on 2026-11-26. The merge of
  `s2a/integration` into `main` follows, and then the call-path gate of G13 on the merge
  commit (ADR-034, verification item 4). Note of 2026-11-28: it ran on `d124a40` and passes.
- Scope: roadmap step S2a (`08-profiles-roadmap-adrs.md` §2.1). It turns the S2a text of
  the roadmap into decidable work and working rules, as ADR-059 did for S1. It changes no
  decision of `00-decisions.md` by itself: every point where an answer would change one
  is a question below and names the lines it edits, and `00` is edited in the commit that
  records the answer (`08:996`).
- Citations: `00`, `01`, `02`, `03`, `07` and `08` are the files of `docs/architecture/`
  with those numbers, and `08:694` is line 694 of `08` at commit `491a518`. "community",
  "harness", "licence" and "s1-report" are `docs/design/community-first-2026-11.md`,
  `harness-and-upstreams-2026-11.md`, `licence-audit-2026-11.md` and `s1-report.md`,
  cited the same way. The plugin record, `docs/design/plugin-system-2026-11.md`, is
  cited by section, as the document lint requires.

## Context

S2a builds the authoring path on two toy registries (`08:620`, `:694`): the registries
`echoers` and `stampers` with fakes and suites; `plugin.Define` and the manifest
generator; manifest schema 1.0; definition versions (`definition.yaml`, generated
`requires` and `serves`); the builder (`dist build`, `dist sign`, `dist use`, strict
versions, licence scan, notices) and its container (`08:688`); the gate and `plugin gate
--against`; the commands `plugin new`, `check`, `smoke`, `pack`, `sign`, `push`,
`inspect`, `install` and `verify`; the templates and the CI job that keeps them true;
`trust add`, `plugins.lock` and the typed attestation; the artifact form with no code,
with gate checks 8 and 10 and the instantiable list worded for `tool-mcp` (W9, `00:113`;
harness:335); and the frozen handshake message. ADR-020, ADR-044, ADR-047 (the artifact
form and the gate rule), ADR-048 (the manifest) and ADR-054 (the upstream register) are
due at S2a (`08:694`). These were round-1 P3 items, and the round-1 ecosystem exit, a
third party publishing a plugin with no kernel checkout, is passed by S2a and S2b
together (`08:701`, `:879`).

S1 hands S2a gate checks 1, 2, 4, 5, 6 and 10, the signed-key and fake parts of check 7,
the insert-only part of check 8, `plugin.Define` with the generated half of
`plugin.yaml`, the derived volatile fields and the hook stage numbers of the dumps
(s1-report:211; ADR-059 decisions 4 and 10), and the rule that every suite follows
`conformance.Run(t, Mount)` (ADR-059 decision 32).

Reading the S2a text against the code at `491a518` and against the later steps shows
gaps:

- The exit "calls both" in `08:694`, `08:620` ("run"), community:59 and plugin record
  §16, but not in `00:571` or `01:290`, and `08:3` lets `00` win.
- A pack with no code may insert only rows of first-party plugins marked `instantiable`
  (`08:391`), and none of the three (`07:132`) exists at S2a.
- No release exists. The SDK modules are untagged `v0.0.0` behind `replace` lines in a
  private repository (ADR-057; `08:1342` L14), and Go ignores the `replace` lines of a
  dependency, so outside the repository `sdk/def` cannot resolve `sdk/kernel v0.0.0`.
  "No kernel checkout" and "a clean machine" have no stated mechanism.
- `aiopsctl` is the `cli` profile of the same launcher, with commands as rows (`00:515`;
  `08:271`, `:359`), and S1 built its one command, `profile render`, as code of
  `cmd/aiopsctl`.
- The gate runs at six entry points with different inputs (`08:493`), and neither gate
  table says which clauses each entry point can evaluate.
- Once the gate evaluates checks 1, 2, 5, 6 and 10 at boot, the S1 test distribution, an
  unsigned table of toy, fault and control rows (s1-report:82), has no admission path.
- `boot` has 627 lines left under its cap of 6,800 (ADR-059, "Line budgets at the S1
  exit"), and the YAML library is allowed in `boot/` and `tools/` only (ADR-059
  decision 6), while the gate, the manifest, the lock, the trust file and the CLI all
  read or write YAML.
- The gate tables of `08:495-506` and `07:1882-1893` differ in checks 1, 3, 5 and 10.
- "`dist.yaml`" names three files: the site's input (`08:401`), the release's manifest
  (`08:1220`) and the S1 stand-in (`boot/dist.go`).
- No shipped bundle or profile exists: the repository has no `bundles/` or `profiles/`
  directory, and `cmd/aiops` passes no `Shipped` file system (`internal/serve`).
- The generated two-tenant test (`07:1435`) needs the `tenants` definition of S4a, and a
  pack's attestation needs a scenario version (`08:506`) whose scenario arrives at S8b.
- The S1 definitions and plugins predate the standing rules of S2a (`08:676`): one
  suite, one definition without `definition.yaml`, five core plugins on `kernel.Define`
  with hand-written manifests.

## Decision

### Order and gating

1. **S2a code starts after this ADR is accepted** and the questions marked "before any
   S2a code" are answered. Each other question is answered before the code it names
   merges into `main`.
2. **Each ADR due at S2a is its own ADR**, proposed to the owner before the first commit
   that implements it and accepted before that code merges into `main`. Each keeps every
   written requirement it touches. Decision 33 lists what each must settle.
3. **No kernel change is planned.** The kernel stays at 8,043 of its 8,200 lines
   (s1-report:65). Stage ordinals and the `signed` class come from definition data
   (decisions 7 and 15), not from a new kernel accessor. A kernel change that S2a finds
   necessary, for example to hand a value committed in place to a running
   `plugin.Volatile[T]` field (`07:1375`), is proposed to the owner as an ADR-034
   addition before it merges, stays inside the cap and is verified as ADR-059 decision 2
   requires: the differential corpus, the property workload and the call-path gate.

### Packages and deliverables

4. **The authoring surface is the package `plugin` of the SDK module** that holds the
   definitions (`07:29`; `00:262`). Its directory, and so the import path every author
   compiles against, is question Q18. `sdk/gate` and `sdk/entity` follow the same answer
   when their consumers create them. The package holds:
   - `Spec[C]` with `ID`, `Inject`, `Provides`, `Registers` (ADR-048 decision 21),
     `Hooks`, `Validate` and `Apply`, and `Define[C](Spec[C]) kernel.Plugin`
     (`07:212-226`; `00:207`). `Durable` is added to `Spec` at S3 with the `durable`
     definition (decision 29).
   - `Volatile[T]`. The volatile paths are derived from `C` and carried in the generated
     manifest, so the hand lists in `dist.Module.Volatile` and `boot.ModuleEntry.Volatile`
     go (ADR-059 decision 10). A path is a list of keys, as in `VolatileUpdateArgs.Paths`
     (ADR-059 decision 44).
   - JSON Schema 2020-12 derived from `C` with the standard library, behind a validator
     interface, with a validator of exactly the keywords the derivation emits (`07:29`,
     `:137`; `08:59`). The require list of the SDK module stays the one `00:262` allows,
     `sdk/kernel` and, from S3, pgx v5, with `sdk/testkit` for its tests only (`07:33`,
     `:51`), so no validator library enters it. The tag `aiops:"tenant"` marks a field
     tenant-writable, and such a field must be `Volatile` (`07:137`, `:473`); the
     overlay that writes it is S4b.
   - The rules that decode the parsed config tree into `C` (unknown fields, integer and
     duration types, defaults), written in the package documentation and proven by table
     tests. They are part of the author API.
   - The Go type of manifest schema 1.0, both halves, with no YAML code (question Q5).
   - The author API version, `pluginApi` (decision 8).

   Plugin vet accepts `var Plugin = plugin.Define(...)` and refuses what it refuses
   today (`07:469`). `plugin.FromManifest` arrives at S2b with its first consumer, the
   `remote` proxy row (`07:1133`; `08:678`).
5. **The toy registries** are built as `08:694` states: two registries with fakes and
   suites, no policy need, no tenant data and class open (plugin record §5; `00:208`).
   Where their definitions live is question Q3. Each has a `definition.yaml`; a plural
   key; registry and contribution interfaces that take the caller's context first,
   return `ErrInactive` after release and expose `Inventory()` (`07:514-519`); a
   recording fake that exposes `Inventory()` (`07:494`); and a suite with an obligations
   half and a guard half, both on `conformance.Run(t, Mount)` (`07:1463`). Each
   obligation has an id, so `plugin check` and a fresh template print one line per
   failed obligation with its id (`07:1561`, `:1563`). `Inventory()` of a toy registry
   returns the registered names, and the owning fiber of each is read from the kernel
   ledger, as the fiber whose ledger holds `Label(name)`; no kernel accessor is added
   (owner, 2026-11-23). Both definitions are `remote:
   "no"` at S2a; S2b marks them `contrib` with the adapter generator, as a minor of each
   (plugin record §5; `08:643`, `:695`). The dispatcher `example-dispatch` provides both
   registries and the toy caller of question Q1 consumes both; these and the other toy
   rows of the exit live where question Q2 puts them.
6. **YAML** stays one library, `go.yaml.in/yaml/v3` at its pinned version (ADR-059
   decision 6; licence:44). Where else it may be read and written is question Q5.
7. **`definition.yaml` gets its fixed layout** (`07:71` R13): `key`, `version`,
   `stability`, `class` (one class, or one per key where a definition declares several
   keys, as `launch` does), `remote`, `compatibleFrom`, `deprecated`, the `suite`
   revision (decision 10) and, for each hook the definition owns, its stages in order,
   its access class (`open`, `signed` or `sealed`) and its remote mark (`07:439`,
   `:443`). `sdk/def/reload/v0` gains its file. A test in each definition package proves
   that the file and the Go declarations agree: the key majors, the bound classes against
   `kernel.KeyClasses`, the seals against `kernel.HookSealed`, and the stage order by
   dispatching through the kernel. S2a fixes the field format and the stages of the hooks
   of the definitions that exist at S2a, which the dumps need (s1-report:17, :211). The
   stage vocabulary per definition, and whether golden hook dumps catch a wrong stage,
   stay with ADR-043 at S5 (`00:777`; `08:1174`; `07:68` R10), which may change these
   stages under the `v0` rule.
8. **`pluginApi`** is the version of the author-facing surface of `sdk/kernel` and the
   `plugin` package, declared once in the `plugin` package as `major.minor` at `0.y`
   (`08:918`; community:152). `plugingen` writes the version a plugin was built against
   into its `requires`, and the builder writes the version a binary carries into
   `serves`. While it is `0.y`, check 1 needs the exact minor (`08:497`, `:918`), except
   that `0.7` also serves plugins requiring `0.6`: the config schema annotations added
   by ADR-073 decision 14 do not change the meaning of existing schemas. A CI check
   compares the exported API of both packages with a recorded copy and fails when it
   changed and the version did not.
9. **`requires` and `serves`.** `requires.definitions` is keyed by definition name, the
   `<name>` of `sdk/def/<name>/v<N>`; `plugingen` maps each key and hook a `Spec` names
   to its definition through the package that declares it. The kernel built-ins
   (`reflect`, `registry`, `hooks`, `logger`) belong to `pluginApi`, not to a definition.
   `serves` names, per definition, each served major with its minor, `compatibleFrom`,
   `deprecated` and the classes and stages of decision 7, so check 2, the deprecation
   warning and the offline gate need no `definition.yaml` (`08:498`, `:936`; `07:538`,
   `:1895`). It lists every definition the binary links, at the version linked; whether
   a provider row is composed is the static graph's question, not check 2's. `serves`
   also carries a kernel part for the `pluginApi` the binary serves: the four built-in
   keys with their classes and the six hooks of the kernel with their stage and seal,
   written by the builder from `sdk/kernel` (ADR-048 decision 12). A pack's
   `requires.definitions` is derived by `plugin check --write` from the registries its
   rows feed (`07:139`; community:134). Note of 2026-11-25: on the owner's word, the
   deprecation warning is built at S2a. For each row that no check denies, the gate
   keeps one warning per definition version of a subject's `requires` whose served major
   carries `deprecated`, naming its `since`, `removeNotBefore` and `successor`
   (`boot.RuleDeprecated`). Boot and `profile render` print it with the diagnostics; the
   other entry points give it as the reason of the pass of check 2, which `plugin gate
   --against` prints and `plugin check` shows as a warning. It never denies (`08:510`).
   No definition is deprecated at S2a, so no shipped profile prints one. Note of
   2026-11-27 (ADR-044, S2b part, decisions 35 and 43, its question Q17 (a)): from S2b
   `serves` gains two fields, which its one writer writes and the reader of `boot`
   requires from the same commit (ADR-063 decision 46). Each served major of each
   definition carries `remote`, the mark of its `definition.yaml`: `contrib`,
   `callback` or `no`. Beside `pluginApi`, `remoteProtocol` lists the protocol majors
   the binary speaks; it is always written and holds `[]` for a binary that speaks
   none. The kernel part gains no field.
10. **The suite revision** is the integer `suite` of `definition.yaml`, raised when a
    suite adds tests inside a minor (`07:540`). The attestation names it (decision 18).
11. **`plugingen` writes the generated half of `plugin.yaml`.** It is a package of the
    root module compiled into `aiopsctl` and run as `aiopsctl plugin check --write`
    (`07:42`, `:1541`), so an author runs it with no checkout. It writes `uses` (with
    `as: need|want`), `provides`, `registers`, `hooks` with their stages,
    `configSchema`, `durable` and `requires` (`07:102-115`), and the tests of decision
    12. It reads the `Spec` without a kernel change, without an `init` registry and
    without running a plugin's `Apply`. Where `registers` comes from is fixed in ADR-048,
    as the field `Spec.Registers` (ADR-048 decision 21): the `Spec` of `07:215-223` had
    no field for it, a `Need` on a registry key reads the same for a consumer and a
    contributor, and the gate and the tenant-toggleable rule read it without running
    code (`07:135`, `:141`). A CI parity check fails when a committed manifest differs
    from what `plugingen` writes (`08:1257`).
12. **The generated tests.** `zz_cycle_test.go` mounts, disposes and remounts three
    times and asserts that every fake's `Inventory()` is back at its baseline, that the
    effect ledger is empty, that no goroutine leaked, that a late registration returns
    `ErrInactiveEffect` and that no fake's `Inventory()` holds a registration of the
    plugin's fiber in a registry that `Spec.Registers` does not list (ADR-048 decision
    21). It imports the fake of each definition `Spec.Inject` names, so
    `kerneltest` imports no definition (`07:1430-1434`). Every fake exposes
    `Inventory()`; a fake of a definition that takes no registration reports what its
    callers left behind, timers for `clock`, or nothing. `sdk/testkit` gains goleak for
    it (`07:33`; licence:54). `zz_tenants_test.go` is question Q7. Note of 2026-12-23
    (ADR-064, the note of that date on the steps with no DSN): the fake of `sql` comes from
    `sdk/testkit/sqlfake`, which makes a database for the plugin and drops it.
13. **The S1 code meets the standing rules** as question Q8 decides. Whatever the answer,
    every plugin of a module table gets a manifest with a generated `requires`, because
    check 1 denies a manifest without one (`08:497`), and nothing in a generated half is
    written by hand (`08:902`; `00:266`). The loader keeps `kernel.Define`, since
    `loader/` imports only the kernel and three definitions (`08:1254`); `plugingen`
    writes its generated half from its `kernel.Plugin` value, which carries `Inject`,
    `Provides` and `Hooks`, and the parity check compares the committed file with that
    output as for every other plugin.
14. **`boot` stays one package and the home of the gate** (`08:493`; `07:37`). It gains:
    - checks 1, 2, 4, 5, 6 and 10, the signed-key, signed-hook and fake parts of check 7
      and the installed-artifact rule of check 8, each evaluated where decision 17 says.
      Check 7 reads `provides` and `uses` from the generated manifests (`08:503`). Its
      classes come, as ADR-059 decision 20 has them, from `kernel.KeyClasses` and
      `kernel.HookSealed` where the module table holds the Go value, and otherwise from
      the definition data of decision 7 in place of `modules.yaml`; the test of decision
      7 holds the two equal, and `dist.yaml` still lists no class;
    - readers of manifest 1.0, of the signed distribution manifest, of `trust.yaml`, of
      `plugins.lock` and of what install recorded beside each digest (`07:1880`). `boot`
      may not import the `plugin` package (`08:1254`), so it reads manifests into types
      of its own, and a test holds its reading of the schema equal to `plugingen`'s;
    - `minStability` in `profile.yaml`: absent, it sets no minimum; stabilities order
      `experimental < preview < ga` (`07:93`, `:127`);
    - the per-plugin `configSchema`, merged for `--dump-config-schema` in place of the
      S1 stand-in (`08:364`), and the derived volatile paths;
    - the declared stage of every hook listener in the dumps (s1-report:17, :211);
    - the origin artifact of each row in `--dump`, which the loader records (`08:361-362`;
      `03:64`);
    - the print of every departure from the release bindings, of `allowUnsigned` and of
      the accepted licences (`08:403`, `:404`, `:1344`), and a warning on every enabled
      row whose manifest declares `credential: broader` in `integrates` (`08:391`;
      `07:131`).

    The S1 stand-ins `dist/dist.yaml` and `modules.yaml` give way to the signed manifest
    (decision 20). Its provisional cap is in decision 35.
15. **The signed part of gate check 7** reads the `signed` class of a key and the access
    class of a hook from the definition data of decision 7, carried into `serves`.
    `kernel.KeyClasses` reports a signed key as consumer-bound and the kernel has no
    signed hook (`sdk/kernel/key.go`). No definition of S2a declares a signed key, so a
    test definition declares one for the gate cases; `identities`, `approval` and
    `gateway` bring the real ones at S5 and S7 (`07:558`).
16. **One gate text.** Where `08:495-506` and `07:1882-1893` differ, S2a builds every
    clause of both: check 1 compares `requires.pluginApi` with the `serves` of the signed
    manifest of the binary; check 3 keeps its registration clause for S2b; check 5 keeps
    "no verified signer recorded beside the digest" and its index clause waits for S6a;
    check 10 keeps the scenario version of a pack, and what it asks for a definition the
    plugin only consumes is question Q20. Which check denies `wasm` (`08:381`) is a
    reading of question Q22. Every check runs on every row of every kind; a kind is
    exempt from a clause only where the clause says so ("for in-process code", "for a
    pack"). The commit that builds the gate edits the two tables into one text: `08` §1.6
    holds it and `07` §9 links to it. The same commit checks every copy of checks 8 and
    10 and of the instantiable list (`00` §6.1, `07` §8.4 and §9, community §6.4 and
    §6.5, harness §5.3) against W9, which `07:132` and `08:391` already follow, so the
    wording for `tool-mcp` is done before S2a ends (harness:21, :335). Note of
    2026-11-25, a departure recorded as built: the gate was built in `e28dd3e`, and the
    one gate text and the check of the copies were written in two companion commits,
    `d1b9396` and `e8557b5`, the second a descendant of `e28dd3e`. Only the placement in
    commits differs; `08` §1.6 holds the one text and `07` §9 links to it, as this
    decision says. Note of 2026-11-26, on the owner's answer of that date: the relaxation
    of check 8 that standing rule 2 needed (decision 32, note of 2026-11-25) is
    confirmed. An artifact under `aiops/` whose manifest is byte for byte the one that the
    release signed for that plugin stands in for nothing and is not denied for its group,
    which takes the id of a required row, as plugin check packs `readiness`, `reload` and
    `restart-policy`; any other artifact whose group takes the id of a required row is
    denied. The one gate text of `08` §1.6 carries it in check 8.
17. **Where each clause runs.** The gate runs at build, at `plugin check`, at install, at
    boot, at every recomposition and offline (`08:493`), and each entry point evaluates
    the clauses its inputs decide. Every entry point reports each clause it does not
    evaluate as "not evaluated" with the reason, as the slots of later steps did at S1
    (ADR-059 decision 4), and a denial names the check that denied. Checks 3 and 9 are
    S2b everywhere and exemptions S6b.

    | Entry point | Inputs | Evaluated | Not evaluated, and why |
    |---|---|---|---|
    | `dist build` (decision 22) | The manifest in each module's source; the release's signed manifest that `release` names (its module table, pins, bindings, required set and `serves`); the site's `dist.yaml` | 1; 2 against the `serves` of the distribution being built; 6, as the licence scan on detected licences; 7 on the composed module table, with the site's `bindings` | 4 and 8: no profile is composed. 5: the manifest it would read is the build's output, and `dist use` records its signer. 10: `dist.yaml` lists `{module, version, sum}` (`08:401`) and no artifact, so no attestation reaches the builder |
    | `plugin check` step 7 and `plugin pack` | The generated manifest; the attestation just recorded; the signature with the throwaway key; the bundle; the signed manifest of the release this `aiopsctl` was built from, which it embeds as the `cli` profile of the same module table (`08:359`), or the one `--against <dist.yaml>` names | 1; 2; 5 as far as the signature verifies and the manifest digest agrees (`07:1573`); 7 against that release's bindings; 8 on the bundle, with `instantiable` read from that release's manifests; 10 | 4: no profile. The signer and module clauses of 5: no `trust.yaml` and no site distribution. 6: detected licences belong to a build list (`08:1344`) |
    | `plugin gate <spec> --against <dist.yaml>` | The artifact's manifest, bundle, attestation and digest; the published signed manifest | 1; 2; 7; 8; 10 | 4: no profile. 5: no `trust.yaml`. 6: no module source and no build list |
    | `plugin install`, in-process code before the rebuild, and every pack | The artifact and its verified signature; `trust.yaml`; the signed manifest that `dist use` recorded, or with none the release's; the target profile | 1; 2; 4; 5, the signer listed for the id and runtime; 7; 8; 10 | 6 for in-process code: no build list yet. The module clause of 5 for in-process code: when every evaluated clause passes it answers `rebuild-required`, which is not a denial |
    | `plugin install` after `dist use` | As above, with the module table of the recorded distribution | Every clause above, the module clause of 5, and 6 from the detected licences the signed manifest records | None of S2a |
    | Boot and every live generation (`profileContext.Admit`) | The module table and manifests the binary embeds; the signed manifest and the signer and digest that `dist use` recorded (decision 33, ADR-020); `trust.yaml`; `plugins.lock` and what install recorded beside each digest; the composed profile | 1, 2, 4, 5, 6, 7, 8 and 10 on every row | None of S2a |

    Note of 2026-12-05 (ADR-063 decisions 15, 16, 46, 47 and 59): from S2b checks 3 and 9
    are built, and the words "Checks 3 and 9 are S2b everywhere" above are read as of
    S2a. Each entry point evaluates them as the table of ADR-063 decision 16 has it.
    `dist build` evaluates neither: a build list holds no remote code. Every other entry
    point evaluates the majors clause of check 3, `requires.remoteProtocol` of a remote
    manifest against `serves.remoteProtocol`, and the contribution-set clause of check 9
    on the manifest, by the table of ADR-048 decision 39. The digest and registration
    clauses of check 3 are reported "not evaluated": no connection at `plugin check`,
    `plugin gate --against` and install; no connection in `profile render`, which dials
    no instance (ADR-063 decision 59); and at boot and every live generation they are
    evaluated at the handshake of each enabled remote row, inside the generation that
    mounts it, while a disabled remote row is not dialled. The profile clause of check 9
    is reported "not evaluated": no profile holds tenants before S4a (ADR-063 decision
    47; from S4a a composition with no remote row, ADR-065 decision 17), and no profile at `plugin check` and `plugin gate --against`. Given no signed
    distribution manifest, both checks are not evaluated, as checks 1 and 2 are.
    The table gains the row of the remote handshake, the entry point of ADR-063 decision
    15, run by the proxy inside boot and inside a live generation and by step 5 of
    `plugin check` (ADR-044 decision 42): its inputs are what the connection brings, the
    two `Hello` lists, `Identify` and each `Register` and `Callback`, with the
    `plugin.yaml` that install kept at the digest that the generation pins and the
    `serves` of the signed manifest; it evaluates every clause of check 3, the common
    major, the digest and each definition version against `serves`, and the
    contribution-set clause of check 9 on each registration, listener and callback, and
    checks `Identify.plugin` on the grammar of the manifest reader (ADR-063 decision 57,
    its note of 2026-12-05); it leaves the profile clause of check 9, as every entry
    point does before S4a. A denial's reason holds nothing that the peer sent but
    numbers and the names of definitions and hooks that the gate finds in its own data.
18. **The attestation** is a typed statement whose type carries its version (`08:920`).
    It names the subject digest; per definition of `requires`, the version; per
    definition whose suite step 5 ran (question Q20), the suite revision and the halves
    that ran (obligations, guard); for a pack the scenario version and the halves of the
    scenario that ran (kernel, harness) (`08:506`, `:895`; `07:1512`; community:182;
    plugin record §12); and the generated tests that did not run, by name (question Q7).
    `plugin pack` records it and `plugin sign` signs it with the artifact. Its subject is
    the digest of what the gate admits, so "an attestation that names another digest" is
    decidable. ADR-020 fixes that digest per kind of artifact, the type URI, and whether
    the statement is a layer of the artifact or an OCI referrer. The attestation type and
    the OCI layout of decision 19 are documented in the repository for third parties
    (`08:935`); making them public waits for L14 (`08:1342`). Note of 2026-11-27: from
    S2b the statement also names the runtimes in which step 5 ran its suites, an added
    field of the predicate, for every subject whose manifest lists a runtime, and check
    10 denies such a subject when the list lacks a runtime that its manifest lists
    (ADR-020 decision 42).
19. **The artifact form** (ADR-047): one OCI artifact with its signature and attestation
    as referrers (ADR-020 decision 24), holding the module path, version and sum of
    in-process code, or nothing for a pack; `plugin.yaml`; a bundle of rows, all
    disabled; for a pack its content and fixtures; an SBOM (`08:391`; `07:1838`). Check
    8 reads `instantiable: true` from the manifest of a first-party plugin of the module
    table; no list of ids is written in code
    (`07:132`). The rows of an installed artifact mount under one group named by the
    artifact, so a row id is `<pack name>:<row>` (`08:391`; community:298; `03:64`), and
    the loader records each row's origin artifact. A profile names an artifact's bundle
    by its plugin id (community:296). What install does when a second artifact of the
    same name under another owner enters a profile is fixed in ADR-047. Content is
    unpacked under `$AIOPS_HOME/content/<plugin id>/` (`07:1328`); its digest, recorded in
    `plugins.lock`, enters the generation digest through the locks section that
    `boot/digest.go` already encodes (`08:184`, `:1287`).
20. **Three files, three names.** The site's `dist.yaml` has the four fields of
    `08:401`. The repository's `dist/dist.yaml` becomes the builder's input for the
    release: its module list, both binding maps, the sealed-hook listeners and the
    required set (`08:1220`). The signed distribution manifest is what the builder writes
    from either: the module table, mapping each plugin id to its value and its manifest
    (`07:1344`), with each module's sum and detected licence; the packages the binary
    links, which the fake clause of check 7 reads at boot; the pins, with the `go.sum`
    lines of the release's own build, each version raised by `--allow-bump` beside the
    release's pin and each hash checked against nothing (ADR-044 decisions 8 and 10); the
    toolchain module `golang.org/toolchain` at the pinned version with its hash (ADR-044
    decision 16); both binding maps; the sealed-hook listeners; the required set; each
    entry a site added, marked as the site's (ADR-044 decision 13); the accepted
    licences; and `serves` (`07:1846`). The binary embeds the manifest it was built with.
    A release publishes the signed file for `plugin gate --against` (`08:936`). The
    release module table is generated into `dist/` and committed, CI fails when it differs
    from the generator's output, and `go build ./...` keeps building `cmd/aiops`.
    Note of 2026-11-25, as built (owner answer (1) of 2026-11-25): `dist/dist.yaml`
    holds the module list, `modules`, the import path of each package that declares a
    plugin; `go run ./tools/plugingen --write .` generates the release module table
    `dist/modules.go` from it, and `make check` and CI fail when the committed file
    differs. The builder takes any release input in that form: a release build's module
    table is the one its input lists, and a site's begins with the one its release's
    signed manifest records, so a site builds on the test release of decision 38 too.
    Note of 2026-11-27 (ADR-044, S2b part, decision 40, its question Q14 (a)): from S2b
    the pins of a release's signed manifest also hold, for each of the six modules the
    release serves, the hash of its zip and of its `go.mod` as the release's module
    source holds them, whether or not a release binary compiles the module, beside the
    `go.sum` lines of the release's build.
21. **SDK module versions outside the repository.** Inside the repository the three SDK
    modules require each other at `v0.0.0` through `replace` lines, and the root module
    reaches them the same way; that stays, for work inside the repository only.
    - A release gives the three SDK modules one version, the SDK version. A release step
      writes the served copy of each SDK `go.mod`: its `require` lines name the SDK
      version and it holds no `replace` line. A test fails when a served copy differs
      from the repository's file in anything else. Where the modules are served is
      question Q4. A release also serves the root module at the release version, from the
      same module source, with a served `go.mod` that names the SDK version and holds no
      `replace` line, under the same test (ADR-044 decision 23).
    - The release image, the release `aiopsctl` and the release's signed manifest are
      built by the builder from the served modules, never through `replace`, so the pins
      of the signed manifest name the SDK version, and the strict-version check of the
      builder compares a site's build with the numbers an author resolved (plugin record
      §11). `serves` does not carry the SDK version: Go module versions are packaging
      numbers that no gate reads (`08:902`).
    - The Go environment of every exit environment and of the builder image: `GOPROXY`
      names only the exit's module proxy, with no `direct`; `GOSUMDB=off`; `GOPRIVATE`
      and `GONOPROXY` unset, since both send a module path to version control;
      `GOTOOLCHAIN=local`; `GOFLAGS=-mod=readonly`; and a network that reaches only the
      exit's module proxy and registry. No lookup of the private module path leaves the
      job (`08:1342` L14). `dist build` passes the same settings into the builder image.
      Until L14 clears, every module source of the builder is a `file://` directory and
      `dist build` refuses a proxy URL (ADR-044 decision 7).
    - Note of 2026-11-27: from S2b the SDK modules are five, with the nested modules
      `sdk/remote` and `sdk/remotehost` (ADR-063 decision 43). Each new module gets a
      served `go.mod` copy under the same test (ADR-063 decision 7).
22. **The builder** (ADR-044) is a root-module package compiled into `aiopsctl`, run with
    a local toolchain or through the builder image, whose definition lives under `dist/`
    (`08:402`; `08:1201`, assumption 3). It takes the four fields of the site's
    `dist.yaml`, `bindings` included, and any release input in the form of
    `dist/dist.yaml`, so the S3 exit and `dist/contrib.yaml` at S6a need no new builder
    (`08:643`, `:646`). It runs the gate on the manifests of what it builds as decision 17
    says (`08:493`) and does all of `08:402` and `07:1860`:
    - the module table and `go.mod` generated in a scratch directory; `-mod=readonly`,
      cgo off, no `go generate`; strict versions with `--allow-bump <module>`;
    - refusal of a module outside the release that declares an `aiops/` or `contrib/`
      id; refusal of a `fake` or `sdk/testkit` package in the graph of the binary, read
      as question Q22 decides; the `init` deny-list scan;
    - the licence scan of L16 on detected licences, per directory (`08:1335`, `:1344`);
    - the import boundary and the suites on the source, without `-race`, since the
      builder has cgo off;
    - `THIRD_PARTY_LICENSES/`, the aggregated NOTICE texts, the MPL-2.0 source lines of
      L8 and an SBOM in every image it writes; the release images are built the same way
      (`08:1285`).

    `dist sign` signs the manifest of decision 20 with the site's key, and `dist use
    <image>` verifies it and records its signer and digest (`07:1861-1862`). Rewriting a
    compose file or `image.tag` arrives with `deploy/compose` and `deploy/helm`; until
    then `dist use` records the image reference in the site files and prints it.

    Note of 2026-11-25, as built: the first phase of a release build runs the gate and
    the source pass as a site build does. The gate composes an enabled row of each plugin
    that the build builds, the release's table or the site's plugins, prints each clause
    that `dist build` does not evaluate with the reason (`plugin smoke` and `plugin
    verify` of in-process code, which build through it, print the same), and a denial
    names its check, or the module table lookup. The source pass of a release applies the
    import boundary of the repository, with the register of the served tree, to each
    package of its table; their tests, the suites and generated tests among them, have
    run by then in each phase, since the statement of each first-party plugin names the
    suites that ran (decision 50). A `GOPROXY` that names a proxy URL in any element of
    its list is refused. Note of 2026-11-26, as built: `dist build` prints the outcome,
    pass or fail, of each check of this decision that it runs: each clause of its gate,
    the strict-version check, the module table and the ids of its plugins, the package
    graph, the `init` deny-list scan, the licence scan of each binary, and the import
    boundary and plugin vet of each site package and the tests of each site module. The
    gate prints each check that passed on every row and, beside the clauses it does not
    evaluate, the warning of each row whose `requires` names a deprecated major, which
    never denies (decision 9). A `GOPROXY` element is refused unless it is `direct`,
    `off` or a `file://` directory, so an element with no scheme, which the go command
    reads as `https://`, is refused too.
23. **The CLI** gains `plugin new`, `check`, `smoke`, `pack`, `sign`, `push`, `inspect`,
    `install`, `verify`, `enable`, `disable`, `remove` and `gate --against`, `trust add`,
    a command that writes a key pair in the format of ADR-020 decision 4, which the CLI
    spec (ADR-020 decision 21) names `key generate` (ADR-061 decision 30), `dist build`,
    `dist sign`, `dist use`, `profile verify`, `profile init` and `profile sanitize`
    (ADR-061 decision 41)
    (`00:137`; `02:95`; `08:72` row 30, `:366`, `:694`, `:936`), on an operations library
    that `plugin-manager` later shares, under one profile write lock (`08:369`; `03:71`).
    Whether each command is a row of the `cli` profile or code of `cmd/aiopsctl` is
    question Q17; where the operations library lives is question Q5. `purge` needs
    `durable` and is built at S3 (question Q11).
    - `install` runs every check that decision 17 lists for it before it answers
      `rebuild-required`, writes nothing on a denial, and restores a snapshot of the
      profile definition, `plugins.lock` and the profile patch on a failure (`08:374`).
      `enable` writes only a departure from the bundle layers into the profile layer,
      with no `--tenant` (`08:375`); `remove` detaches the artifact's bundle and its lock
      entry. How an enabled row reaches the running process is question Q12.
    - `inspect` fetches only an artifact's manifest and bundle, never its content, module
      or image, and installs and runs nothing, a reading of question Q22.
    - `plugin check` runs the eight steps of `07:1565-1574`. It runs step 5 itself, for
      the definitions the plugin provides or contributes to and, for a pack, the
      registries its rows feed (`07:1571`; question Q20), so the attestation records the
      suites that ran and not those an author's test happens to call (`07:1512`). Step 3
      runs the import analyzer and plugin vet, which move out of `tools/kernelcheck` (a
      `main` package with repository paths) into a package that `tools/kernelcheck` and
      `aiopsctl` share and that works from any module root (`07:1569`). Step 6 runs for
      `tools` and `executors` contributions, and none exists before S5. Step 7 runs the
      gate as decision 17 says, against the release this `aiopsctl` was built from unless
      `--against` names another. Step 8 is question Q13. A manifest that lists `remote`
      is refused until S2b, since step 5 cannot run in a runtime that does not exist.
      The name lint of step 1 covers the marks of `00` §8.1, the reserved owners and
      words, and the forms of T7 for a plugin whose manifest has `integrates`
      (`08:1362`). The check refuses an artifact that carries a dashboard-server
      `plugin.json` (`08:391`), and checks SPDX expressions against list data embedded in
      `aiopsctl`, which gets its own register entry.
    - T1 runs under `-race`, which needs cgo and a C compiler on the author's machine;
      the template README says so (`07:1399`, `:1529`).
    - How suites run inside `aiopsctl` with no Go toolchain, for a pack and for `plugin
      verify`, is question Q10.
    - `plugin smoke ./ --against <release>` builds a throwaway distribution from the
      release's signed manifest and the plugin with the builder image and boots the
      test-only profile (`07:1576`); what that profile holds at S2a and when smoke passes
      is a reading of question Q22. It needs a container runtime (`07:1530`).
    - The exit codes stay the three of ADR-059 decision 29: a denial, a failed step and
      `rebuild-required` exit 1, with the reason on stderr. The help of the `cli` row and
      the exit mapping of `cmd/aiopsctl` say so (ADR-061 decision 10).
24. **Templates** live in `templates/`, embedded in `aiopsctl` through a Go package; the
    template files carry names the Go tool does not build (`07:1549`; `08:1218`). S2a
    writes a Go template for each registry that exists, `echoers`, `stampers` and
    `commands` (ADR-061 decision 6), with the files of `07:1551-1559`, and the
    connector-pack template with `runtimes: []` (`08:897`, `:1263`). The connector
    template names no plugin id: `plugin new connector` writes rows of an instantiable
    plugin of the release it runs against (`--against`, by default the release this
    `aiopsctl` was built from), with a config taken from the examples of that plugin's
    `configSchema`. At S2a the template job and step P1 run it against the exit's test
    release, whose one instantiable plugin is the toy echoer of question Q2; from S8a the
    release table holds `tool-mcp` and the job runs it against the release too. No shipped
    binary depends on a test-only id. `--contrib` writes the `contrib` owner (`08:407`).
    The CI template job generates a plugin from each template and asserts that it
    compiles, passes T0 and the generated tests, and fails conformance with exactly one
    line per obligation (`08:1263`; `07:1561`). Note of 2026-11-24: the connector
    template's case is deferred until the release build embeds the suite and scenario
    binaries (decision 46) and the exit's test release serves the instantiable toy
    echoer of question Q2. Until then no aiopsctl built in the repository runs step 5 or
    the echo scenario on a pack, which answer `launch.ErrNotCarried`, and `plugin new
    connector` against the test release is refused, since it serves no instantiable
    plugin. The job renders the connector template, holds it to T0, and asserts that
    step 5 and the scenario answer `launch.ErrNotCarried`, so the template is never left
    out unseen; once both land, it generates the pack against that release and asserts
    one failed line per obligation of each registry its rows feed. Note of 2026-11-25:
    the release build embeds the binaries (decision 46, note of 2026-11-25); the case
    stays deferred until the exit's test release serves the instantiable toy echoer.
    Second note of 2026-11-25, as built: the test release serves it, and step P1 of the
    exit generates the pack with `plugin new connector` against that release, on the
    pack author's machine, and asserts that `plugin check` fails each obligation of
    `echoers` once; the template job, which builds no release, keeps the case above.
    `plugingen` writes the config examples `testdata/config/*.json` of a plugin as the
    root `examples` of its `configSchema`, which it did not, and step 3 refuses an
    instantiable plugin with none or with a reference in one (ADR-047 decision 12);
    `examples/echoer` has one. Note of 2026-11-26, as built: the template job,
    `TestTemplateJob` of `internal/authoring`, runs the `aiopsctl` built in the
    repository on a throwaway home that trusts the manifest it embeds with a key made in
    the test (ADR-020 decision 13), not the toolbox in process: `plugin new`, `plugin
    check --write`, `go mod tidy` and `plugin check --json`, each plugin checked `--against`
    the test distribution, whose `serves` holds the toy registries, since step 5 maps a
    key to its definition by those classes (decision 32, note of 2026-11-26). Its
    connector case writes a pack of the test distribution's instantiable echoer with
    `plugin new connector --against`, and `plugin check` names the suite binary that this
    `aiopsctl` does not carry. The job builds no release, so the case of the connector
    template against the test release runs in the job that builds it, `builder`:
    `TestTestRelease` runs `plugin new connector` and `plugin check` with the `aiopsctl`
    of the test release, and step 5 fails each obligation of `echoers` once on the suite
    binary that the release embeds. Note of 2026-11-26, the owner's word: the owner
    accepted on 2026-11-26 the departure of the note before, the connector case against
    the test release in the job `builder` instead of the template job (open question 8
    of the S2a report).
25. **The handshake message** is frozen as question Q6 decides. Check 3 stays S2b.
26. **`trust.yaml`** has `signers`, each limited to id patterns and runtimes,
    `distributions` and `allowUnsigned` from S2a; `indexes`, `install --index` and
    `requireAttestations` per index arrive at S6a (`08:938`; community:206).
    `requireAttestations` per signer is ADR-020's. Where the verified signer is kept
    beside a digest, and how that record is protected until boot, is fixed in ADR-020
    (`07:75` R17, `:1841`). `boot/` imports neither cosign nor sigstore-go (`08:404`).
    `trust.yaml` is one file per site under `$AIOPS_HOME` (`07:1840`). Whether
    `plugins.lock` is one file per site (`07:1841`) or per profile, as `install
    --profile` and its restore rule suggest (`08:374`, `:395`), is fixed in ADR-047. The
    credential classes these files hold already exist (`00:410-412`).
27. **Shipped bundles and profiles.** S2a adds `bundles/aiops-core/bundle.yaml`, with
    the rows of the S1 core plugins (`clock`, `config-refs`, `restart-policy`, `reload`,
    `readiness`) and any row that question Q12 adds, and `profiles/dev/profile.yaml`
    (`08:1222`, `:1226`); with question Q17 (a) also `bundles/aiops-cli/bundle.yaml` and
    `profiles/cli/profile.yaml`. The row of the operations plugin of decision 41 is in
    `aiops-cli`, not in `aiops-core`, so ADR-054 decision 23 holds unchanged; where
    `plugin-manager` sits from S6a is decided by the ADR of S6a (owner, 2026-11-23).
    They are embedded through `dist` into `cmd/aiops` as
    `serve.Distribution.Shipped`, which `cmd/aiops` leaves nil at `491a518`, and into the
    test release; a file of the home wins over a shipped one (`internal/serve`). `install`,
    `enable`, `disable` and `remove` change a profile only under `$AIOPS_HOME`: when the
    home holds no `profiles/<p>/profile.yaml`, they first copy the shipped template there
    with the operation of `aiopsctl profile init <p>` (`08:72` row 30) and say so. `dev`
    lists only bundles that hold a built row: at S2a `aiops-core`, and `aiops-dev` only if
    question Q12 is answered (a) (`08:687`; `00:275`, `:291`). Each later step adds its
    bundle to `dev` with its first row. The S2a and S2b exits install into `dev`
    (`08:687`). Note of 2026-11-25, as built, on the owner's word: `dist` ships
    `aiops-core` with `reload-socket` (ADR-062 decision 2), `aiops-cli`, and the
    profiles `dev`, which lists `aiops-core` alone, and `cli`. `cmd/aiops`, `cmd/aiopsctl`
    and both mains that `dist build` writes, the test release's included, pass them as
    `Shipped`; `test/dist` ships its own files over them. A file of the home wins.
    `plugin install`, `enable` and `disable` copy the shipped `dev` into a home that
    holds none and say so, as `profile init dev` does; `plugin remove` reads the home's
    copy, which an install made.
28. **Test distributions pass the same gate.** Once checks 1, 2, 4, 5, 6 and 10 run at
    boot, `test/dist` and the exit's test release pass them as a site distribution does,
    and the gate code is the same in every binary.
    - Each run of the S1 suites, of the `aiopsctl profile render` goldens and of the exit
      generates a throwaway key pair inside the test, signs the test distribution's
      manifest with the code of `dist sign`, writes into the test home a `trust.yaml` that
      lists the key under `distributions`, and records the signer and digest as `dist
      use` does. No key is committed.
    - Every plugin of a test distribution has a generated manifest, and `test/dist/def`
      gains a `definition.yaml`, so checks 1 and 2 read data. Its keys are fixtures of
      the launcher's tests: a CI check fails when a release's `serves` names a definition
      outside `sdk/def`.
    - A toy row is attested by the suites it passes. A fault row or a control row cannot
      honestly attest a passed suite; how it passes check 10 is question Q19.
    - The server-closure check of `kernelcheck imports` fails when a package under
      `test/` or `examples/` is in the closure of `cmd/aiops` or `cmd/aiopsctl` (ADR-059
      decision 9; s1-report §1 row 11, where it was checked by hand).
    - The 41 S1 cells of the failure matrix and the four recomposition cases keep their
      expected outcomes; the cells of the row "Gate or signature denies" gain faults
      (decision 31). The gate part of the boot goldens and of the `profile render`
      goldens changes from "not evaluated" to the evaluated checks, and each is
      regenerated and reviewed in the commit that builds the check.

### What waits, and why

29. The parts below are not built at S2a.

| Part | Step | Why |
|---|---|---|
| Gate checks 3 and 9; `runtimes: [remote]` and `requires.remoteProtocol`; `plugin.FromManifest`; the adapter generator and the `contrib` mark of the toy registries; the Python template | S2b | The remote runtime is S2b (`08:695`; `07:1549`), and a part lands with its first consumer (`08:678`) |
| `Spec.Durable` and the manifest's `durable` entries; `sqlfake`, embedded PostgreSQL and testcontainers-go in `sdk/testkit`; `plugin purge` | S3 | The `durable` and `sql` definitions are S3 (`08:696`; `07:1444`), and `purge` drops namespaces through `durable` (`08:374`) |
| The assertions of the two-tenant test | S4a | Question Q7 |
| The tenant overlay part of check 8; layer 5 | S4b | ADR-059 decision 4; `08:111` |
| The stage vocabulary per definition | S5 | ADR-043 (`00:777`); decision 7 |
| Real signed keys; the effects step of `plugin check`; `sdk/gate` | S5, S7, S8a | Their definitions arrive then (`07:558`, `:1572`; `08:698`) |
| The index; `indexes` in `trust.yaml`; `install --index`; the index clause of check 5 | S6a | `08:938`; `07:1888` |
| Exemptions | S6b | `08:508` |
| `dist use` rewriting compose and Helm files | S7 and later | Those files do not exist yet (decision 22) |
| `tool-mcp`, the connector scenario, the level in a harness's attestation | S8a, S8b | `08:727`; `07:1477` |
| `content`, the row that serves a pack's unpacked content | S8b | `08:728`; until then a pack's own rows read their config only |
| The audit record of each generation's digest and signer set | S5 | `audit-chain` is S5 (`08:403`, `:698`) |

### The exit test, made checkable

30. **The exit test is `test/authoring/`**, run by the CI job `s2a-exit` and by `make
    s2a-exit`. It first builds what a release pipeline would build, with throwaway keys,
    as decision 21 says, and publishes nothing outside the test (ADR-057 decision 5;
    `08:1342` L14). It then drives three environments. None holds a repository checkout,
    a `replace` line or a module cache of the repository, and each one that resolves Go
    modules does so only through the exit's module proxy, under the Go environment of
    decision 21. Questions Q2 and Q4 fix the release they build on and how they reach the
    modules.
    - The author's repository holds a Go toolchain and the `aiopsctl` of the test
      release, and reaches the SDK modules through the proxy (`07:51`).
    - The pack author's machine holds the `aiopsctl` binary alone: no Go toolchain, no
      SDK module, no container runtime, and a network that reaches only the test
      registry (`07:51`, `:1518-1520`; `00` §7.1, leg C1).
    - The clean machine holds `aiopsctl` and a container runtime and no Go toolchain, and
      builds through the builder image (`08:402`). A second job runs the clean machine's
      steps with a local toolchain.

    Each step passes only as stated:
    - **A1.** `aiopsctl plugin new echoers --lang go` in an empty directory writes the
      skeleton; `plugin check --write` writes its generated half and `go mod tidy`
      completes its `go.mod` and `go.sum` through the exit's proxy; then `plugin check`
      fails with one line per obligation of the `echoers` suite. (Edited on the owner's
      word of 2026-11-25: a fresh skeleton has no generated half, so a `plugin check`
      straight after `plugin new` fails step 1 and skips the steps after it.)
    - **A2.** With the stubs filled in from the test's fixture, an in-process Go echoer
      (`08:694`; community:59; plugin record §16), `plugin check` passes steps 1 to 5
      and 7, reports the cases of question Q7 that did not run, and reports steps 6 and 8
      as not applicable. Its `--json` report is kept. Note of 2026-11-25: until
      `test/authoring/` runs the step, `TestPluginCheckOnEveryPlugin` of `cmd/aiopsctl`
      holds the built `aiopsctl`, with the real toolbox, to exactly that on the fixture
      echoer, `examples/echoer`, filled in.
    - **A3.** `plugin pack` and `plugin sign` with the author's key write one artifact.
      Its manifest carries the generated `requires`, its bundle holds one disabled row,
      and its attestation names the module's digest and `echoers` at the served version
      with its suite revision and the halves that ran. `plugin push` sends it to the
      test registry.
    - **P1.** On the pack author's machine, `aiopsctl plugin new connector` writes a pack
      that fails conformance per obligation. Filled in from the test's fixture, it passes
      `plugin check`, and `plugin pack`, `sign` and `push` publish it.
    - **C1.** On the clean machine, `trust add` lists each author for its ids and
      runtimes and the site's key under `distributions`; `plugin inspect` prints each
      spec's rows, configs and content paths (`08:373`).
    - **C2.** `plugin install <echoer>` answers `rebuild-required` after every clause that
      decision 17 lists for it passed, prints the `dist.yaml` lines and changes no file.
      `dist build` passes every check of decision 22 and writes the image with
      `THIRD_PARTY_LICENSES/`, the NOTICE texts and an SBOM, and a signed manifest whose
      `serves` holds the `echoers` version. `dist sign` and `dist use` record the site
      as the signer. `plugin install <echoer>` run again appends its bundle with the row
      disabled (`08:397`; `07:1859-1863`).
    - **C3.** `plugin install <pack> --profile dev` writes `plugins.lock` by digest,
      unpacks the content and appends the bundle with every row disabled, with no rebuild
      (`08:395`), into the home copy of `dev` that decision 27 makes.
    - **C4.** `plugin enable` enables the rows (question Q11) and they reach the running
      process (question Q12). The `teststate` row of the test release (question Q2)
      writes the committed state, and the step passes when every row of the composition
      is ACTIVE in it. It also passes only when the final result that `plugin enable`
      prints is `passed`, shows the change as ADR-062 decision 11 says, and names the
      generation that `teststate` reports (ADR-062 decision 18).
    - **C5.** Both are called (question Q1): each echoer answers through the dispatcher
      with the reply its code or its row config fixes.
    - **C6.** The composition holds no policy row and no tenant row (`08:694`).
    - **D1.** A copy of the echoer whose `requires` names an `echoers` minor the release
      does not serve, made without `plugin check` (whose parity step would refuse it) and
      attested and signed by the trusted author so that only the version differs, is
      denied at `plugin gate --against` the release's signed manifest, at `plugin
      install` and at `dist build`. Each denial names check 2 and no other evaluated
      check of decision 17, and no site file changes.
    - **D2.** A copy whose attestation names another subject digest, signed by the
      trusted author, is denied at `plugin gate --against` and at `plugin install`. Each
      denial names check 10 and no other evaluated check, and no site file changes.
      `dist build` does not evaluate check 10 (decision 17), and boot's denials of check
      10 are table cases of decision 31.

    The exit texts of `08:620`, `08:694`, `00:571`, community:59 and plugin record §16
    are edited to one text with the answer to question Q1.

    Note of 2026-11-25, as built: the exit is `TestS2aExit` of `test/authoring/`. `make
    s2a-exit` runs it on each path of the clean machine's builds in turn, the builder
    image and the local toolchain (`EXIT_BUILDERS`), and the jobs `s2a-exit` and
    `s2a-exit-local` run one each; the test binary is race-built, and a race report or a
    skip fails each. The test is the release pipeline: `builder.Serve` writes the root and
    SDK modules at `v0.2.0-s2a.exit` into a directory that is the module proxy, with the
    modules of their build list and a list file for each module; since `go mod tidy` also
    reads the tests of a plugin's dependencies, whose imports the release's build list
    need not hold, the pipeline runs `plugin check --write` and `go mod tidy` on each Go
    template once, through the host's module cache and module proxy, and adds what they
    fetched. It builds `test/release/dist.yaml` in two phases, signs its manifest with a
    throwaway key with the code of `dist sign`, and pushes its layout to the registry of
    the job, the pinned image with its port on the loopback interface. Each environment is
    a directory of its own outside the checkout whose `bin/` is its whole `PATH`: the
    author's holds Go and the test release's `aiopsctl`, beside the host's programs, a C
    compiler for `-race` among them; the pack author's holds that `aiopsctl` alone; the
    clean machine's that `aiopsctl` and `docker`. Each has the Go environment of decision
    21 with a home and an empty module cache of its own, and `HTTP_PROXY` and
    `HTTPS_PROXY` name a closed port, so a Go program reaches only the loopback interface,
    where the registry is, and the go command only the module proxy, through `file://`;
    the containers of the clean machine have no network. The clean machine runs the
    release `aiopsctl` until `dist use` and the site's after it (ADR-061 decision 26). The
    rows of the toy dispatcher, the toy caller and `teststate` enter `dev` through its
    profile layer in the home, since the site layer also reaches the `cli` profile that
    each `aiopsctl` command boots. D1 and D2 run after C1 and before `dist use`, where
    install evaluates every clause above but the module clause of check 5. D1's copy is
    the layout of A3 with `plugin.yaml`, `module.json`, the SBOM and the recorded statement
    edited, signed with `plugin sign`, and its module is served from a copy of the module
    proxy for `dist build`; D2's copy is the artifact and the signature of A3 with the
    author's signed attestation of an artifact whose SBOM alone differs. The attestation
    of A3 names the digest of the artifact, which fixes its `module.json` and so the sum
    of the module. The kernel of C3 to C6 runs in the container form of ADR-047 decision
    15, from the image that `image.yaml` names, which the host pushes from the layout of
    `dist build` to the registry and runs by digest. The changed copy of decision 31 is the
    layout of P1 with one byte of its fixtures layer changed, which `plugin verify` names
    by its digest; the departing build of decision 31 adds a consumer of `reload` and
    accepts GPL-2.0-only for a site plugin, and the check 6 denial of a distribution
    whose manifest does not record the acceptance stays with the cases of `boot`. The exit
    found, and its commits fix: `plugin check --write` could not build a fresh skeleton,
    which has no `go.sum` (it now resolves the plugin's package with `-mod=mod` first, and
    step 1 prints why `--write` failed); `plugin new connector` wrote no config (decision
    24, second note of 2026-11-25); `plugin install` printed the `dist.yaml` lines of
    `rebuild-required` as `modules:`, which `dist build` refuses, and now prints them
    under `plugins:` with the sum (decision 20); a blob that fails its digest is named;
    and a failed build on the image path no longer leaves the `build/` it made.

    Note of 2026-11-26, on the owner's answer of that day: the three environments run as
    containers, each on a network of its own that reaches only the exit's module proxy
    and registry (decision 21), not as directories with proxy variables. This replaces
    the sentences of the note of 2026-11-25 from "Each environment is a directory" to
    "through `file://`"; the containers of the builder image and of the kernel still
    have no network. Each network is an internal network of the container runtime whose
    bridge has no address on the host, so that it routes to no address outside it, the
    host's among them. The registry is attached to each. The module proxy, a container
    that serves the module proxy's directory over HTTP, is attached to the author's
    repository's network alone, and its go command resolves modules through
    `GOPROXY=http://proxy`. The pack author's machine reaches the registry alone. The
    clean machine's only module reader is the builder, whose module source is the module
    proxy's directory and which refuses a `GOPROXY` that names a URL until L14 clears
    (ADR-044 decision 7), so its `GOPROXY` names that directory through `file://`, and
    so does that of `plugin smoke` in the author's repository. A container on each
    network holds the network namespace that the environment's containers join and
    forwards, on its loopback interface, the registry's host and port to the registry,
    so that the registry keeps inside each environment the name that the container
    runtime pulls from on the host, and `aiopsctl` speaks plain HTTP to it as to any
    registry on the loopback interface. Each command runs in a container of the
    environment's image, as the test's user, with the environment's directory bound
    read-write and each other path it reads bound read-only, each at its own path, so
    that a path names the same file inside and outside it. The image of the pack
    author's machine holds the test release's `aiopsctl` alone. The author's repository
    runs the same image with the host's Go toolchain and system directories bound
    read-only, a C compiler for `-race` among them, the module proxy's directory and, on
    the image path, the container runtime's socket for `plugin smoke`. The clean
    machine's image holds that `aiopsctl` and the host's docker client with the shared
    libraries it loads, and its containers have the socket, the module proxy's
    directory, the release's signed manifest, and what the author and the pack author
    hand it: the module source of D1's copy and the pack author's public key. The images
    are built in the test, on no base layer, from those files and from the program
    `testdata/exitnet`, which forwards, serves and dials; nothing new is fetched for them
    (decision 34). The case `networks` dials, from each environment, the registry, the
    module proxy, a public address, and a port that the host listens on at each of its
    addresses and on the loopback interface, and passes only when the registry and, from
    the author's repository, the module proxy answer and nothing else does; it also
    lists a container of the pack author's image and passes only when `aiopsctl` is the
    one file in it that holds a byte. The steps and their assertions do not change.

    Second note of 2026-11-26, as built: through the socket of the job's container
    runtime, the clean machine, and the author's repository on the image path, could run
    a container on the host's network or on the runtime's default bridge, and every
    image they pulled was pulled from the host, so they reached more than their network.
    Each now has a container runtime of its own instead of the socket: the daemon of the
    job's container runtime, from an image that the test builds on no base layer from
    its programs (`dockerd`, `containerd`, the runc shim of `containerd` and `runc`, with
    the shared libraries they load) and `exitnet`, run in a privileged container in the
    environment's network namespace with no bridge, its images in a volume removed with
    it, the environment's directory bound read-write and the module proxy's directory
    read-only, each at its own path, and listening on a socket in the environment's
    directory that `DOCKER_HOST` names in its containers. So the builder image is
    pulled, and run with no network, through the environment's network alone, and
    nothing new is fetched (decision 34). What the author and the pack author hand the
    clean machine, the author's directory with the module source of D1's copy and the
    pack author's public key, is copied into its directory at C1 rather than bound. The
    case `networks` also loads the image of `exitnet` into each of these runtimes and
    passes only when a container on the runtime's host network reaches what the
    environment reaches and one on its default network reaches nothing. The kernel of C3
    to C6 stays a container of the job's runtime with no network, run by the test as
    the host of ADR-047 decision 15.
31. **The other refusals and the commands the exit does not reach** are cases of the
    tests of `boot`, `test/failure-matrix` and `test/authoring/`:
    - Every denial clause of checks 1, 2, 4, 5, 6 and 10 and of the S2a parts of checks 7
      and 8, at boot and at a live generation, including the four refusals that leg D
      reuses at S8b (`00:557`; `08:746`); the denial of every Go module when the manifest
      the binary embeds differs from the one `dist use` recorded (decision 33, ADR-020);
      the warning on a `broader` credential and the origin artifact in `--dump`
      (decision 14).
    - The failure matrix: the three cells of the row "Gate or signature denies" (`08:467`)
      that run at S1 gain three faults beside `rogue-provider`: `unserved-version`
      (check 2), `unsigned-row` (check 5) and `foreign-attestation` (check 10), each a
      fault plugin of `test/dist` whose generated manifest, signature or attestation
      carries that one defect. `fault` is already a list whose entries run as separate
      cases, so the schema, the `since` of each cell, `TestMatrixMatchesTable` and the
      table of `08` §1.6 do not change; each fault and its harness procedure land in the
      commit that builds its check, on the signed test distribution of decision 28.
    - `plugin verify` on the artifact of A3 and on the pack of P1 passes; on a copy whose
      fixture was changed after signing it fails and names what differs.
    - `plugin smoke` on the plugin of A2 against the test release passes, in the job
      that has a container runtime.
    - The builder refuses, each in a case that fails on its base: a version bump of a
      pinned module without `--allow-bump`, and the same build passes with it; a module
      outside the release that declares an `aiops/` or a `contrib/` id; a `fake` package
      and an `sdk/testkit` package in the graph; each of the four `init` kinds of the
      deny-list; a licence outside the allow-list, an unknown licence, and a licence not
      in `acceptLicenses`.
    - A build whose `bindings` adds a consumer of a bound key of a test definition passes;
      boot prints the departure and `profile verify` reports it, as the S3 exit needs
      (`08:643`, `:696`). A build whose `acceptLicenses` names a licence outside the
      allow-list records it in the signed manifest and boot prints it; check 6 denies the
      same module in a distribution whose manifest does not record it. Note of 2026-11-26,
      a departure recorded as built: the departing build of the exit adds a consumer of
      `reload`, a consumer-bound key of `sdk/def` that the test release serves, not a key
      of a test definition. The test release serves no test definition: of `test/dist` it
      links `teststate` alone, which uses keys of `sdk/def` only, and the test
      definitions declare no consumer-bound key (`toy.policy` is provider-bound). Serving
      one would link a toy or fault plugin of `test/dist` into the test release and give a
      test definition a consumer-bound key, which changes the fixtures of the S1 suites and
      their goldens, for a departure that boot prints and `profile verify` reports by the
      same code whatever definition declares the key; the exit asserts both on `reload`.
      Note of 2026-11-26, the owner's word: the owner accepted on 2026-11-26 this
      departure, the departing build on `reload` and not on a consumer-bound key of a test
      definition (open question 8 of the S2a report).

### Working rules

32. **Branch, review and the standing rules.**
    - S2a work lands on the branch `s2a/integration` and reaches `main` by merge.
    - Test first: the acceptance test of each deliverable is committed, failing, before
      the code that makes it pass, and every fix lands with a test that fails on its base
      (s1-report §6).
    - An adversarial review round runs on each finished group (the authoring surface and
      the definitions; the gate; the CLI, the builder and signing; the exit test) and
      once more on the whole step. Each finding is confirmed by a reproduction before it
      is fixed. A group merges into `main` only when its round leaves no open finding.
    - Commits follow Conventional Commits. Nothing is published outside the private
      repository; the exit's registry, module proxy and keys exist only inside the test.
    - S2a closes on the owner's approval of an exit report, `docs/design/s2a-report.md`,
      in the form of the S1 report.
    - The standing rules of `08:676` apply from the first S2a merge into `main`:
      1. No definition merges without its fake, its suite, its `definition.yaml`, a
         provider and a consumer. A definition lint in `tools/` checks the files; that
         each definition under `sdk/def` has at least one provider and one consumer
         among the plugins of the repository's distributions, the test distributions
         included, counting the launcher where `00:212` and the module table make it one
         (it provides the launch keys and consumes `configRefsDryRun`); and the rules of
         `07:514-520` that a static check can decide (the method set, the caller's
         context first, `Inventory()`, no upstream import). `08:676` asks this per
         definition, so a key whose consumer lands later, as `killSwitches` until S8b,
         is not an error. The suites prove `ErrInactive`.
      2. No plugin merges without `aiopsctl plugin check` and a T3 test: `make check` and
         CI run `plugin check` on every plugin under `plugins/` and `examples/`, and a T3
         suite boots each plugin's row. Note of 2026-11-25, on the owner's answer of that
         date, as built: `make plugin-check`, the last step of `make check` and a step of
         the `test` job, runs `TestPluginCheckOnEveryPlugin` and `TestBootOfEachPluginsRow`
         of `cmd/aiopsctl` and fails when they skip. The first builds `aiopsctl` and makes
         a throwaway home trust the manifest it embeds with a key made in the test
         (ADR-020 decision 13), and every plugin under `plugins/` and `examples/`, the
         five core plugins included, passes every step that applies to it; an example is
         checked `--against` the test distribution. The second boots the test binary with
         a row of each plugin that a server runs, each ACTIVE, and the `cli` profile of
         that `aiopsctl`, whose `help` lists every command, so each row of `aiops-cli` is
         ACTIVE. It needed: step 3 reads a plugin's own packages as its own inside this
         repository too; step 5 runs a suite on the mount that the plugin's external test
         package declares as `Mount<Definition>` (`MountClock`, `MountEchoers`), where the
         mount of a contribution cannot set it up, takes the halves from what the suite
         records, and maps a key to the definition whose name it begins with in lower
         case, as `configRefsDryRun` of `configrefs`; step 7 packs a plugin with the
         module that holds it; each plugin directory holds a `bundle.yaml` of its one row,
         disabled; check 8 no longer denies the group of an artifact under `aiops/` whose
         manifest is byte for byte the one of the release's module table, which stands in
         for nothing, the case of `readiness`, `reload` and `restart-policy`, whose rows
         are required; and the tests of `examples/caller` call through the fakes of the
         two dispatchers, since a plugin imports no other plugin. Note of 2026-11-26, as
         built: step 5 maps a key that in-process code provides or registers with to the
         definition whose classes hold it in the `serves` of the release it runs against,
         the embedded one or `--against`, in place of the name prefix, so `ready` reaches
         `launch`; a key that no served definition holds, as `configRefsReady`, runs no
         suite.
      3. Nothing outside the closed vocabularies merges into `sdk/kernel`, `boot/` or
         `loader/`, checked as question Q9 decides.
      4. Whoever changes a `v0` definition fixes every plugin under `plugins/` and
         `contrib/` in the same pull request. Until replay exists (S8a), "as far as
         replay can prove" is read as the build, `plugin check` and every suite staying
         green (`08:676`, `:907`; ADR-059:407-409).
33. **What each ADR due at S2a settles**, at least:
    - ADR-020: the signing library of `plugin sign` and `dist sign` (R17); the signature
      format, which cosign in key mode verifies (`07:75`, `:1852`); whether keyless
      signing is offered at S2a; the key format and the id-pattern syntax that `trust
      add` takes; how `trust.yaml` trusts a signer for a `signed` key (`07:558`); the
      attestation type and its subject per kind of artifact (decision 18); where the
      verified signer is recorded, and the attestation of an in-process artifact, and how
      both are protected until boot; how boot ties the module table it runs to the
      signed manifest that `dist use` verified, by the digest of the manifest the binary
      embeds, and the denial when they differ (`07:1861`; community:111, G9); how
      first-party rows pass checks 5 and 10 (question Q14); the transitive licences of
      sigstore-go (`08:1336` L8, `:1341` L13).
    - ADR-044: the builder image, its base layer and its SBOM tool, read before S2a ends
      (`08:1341`, `:1380`), and what the image itself carries: the Go licence and PATENTS
      texts, the licence of each tool in it, an image SBOM and a source offer for the
      copyleft packages of its base layer (`08:402`); the module cache format; when
      `--allow-bump` is acceptable; the content of the `init` deny-list, which exempts by
      package and pinned version the codec registration of
      `google.golang.org/grpc/encoding/proto` in a build with the tag `grpcnotrace`
      (ADR-020 decision 27); the release build in two phases, where the builder writes
      the distribution manifest, the release pipeline signs it outside the builder and
      the builder then links the release binaries with the manifest, its bundle and the
      release public key embedded, while `dist build` for a site links in one phase
      (ADR-020 decision 13); the site's `aiopsctl` as an output of `dist build`, for the
      host's platform, the `cli` profile of the same module table, embedding the same
      manifest (ADR-020 decision 29); how the licence scan runs the same with a local
      toolchain; where a self-built distribution lists
      sealed-hook listeners and raises the required set, since `dist.yaml` has four
      fields and W3 allows a raise (`08:401`, `:403`).
    - ADR-047, its S2a part: the OCI layout and media types; the content layer and its
      digest; where `plugins.lock` lives (decision 26); what install does when two
      artifacts of one name under different owners enter one profile, since both would
      mount under `<pack name>` (decision 19); the rows and configs the connector template
      writes (decision 24); and the `$AIOPS_HOME` contract between `aiopsctl` on the host
      and a `kernel` that runs as a container: which paths it mounts (`content/`,
      `plugins.lock`, `trust.yaml`, the profile files, the records of `dist use` and of
      install), read-only or read-write, and their ownership, as the exit's clean machine
      uses it (`02:483`, item 26).
    - ADR-048, its S2a part: every field of manifest schema 1.0, the inner shapes of
      `uses`, `registers`, `hooks`, `requires` and `integrates` (`07:66` R8), where
      `registers` comes from (decision 11), whether `scope` is a list or one value
      (`07:94`, `:128`), the reserved owners, and the strict reader of `plugin check`
      beside the lenient reader of the gate (`07:120`).
    - ADR-054: the register schema, which of U1 to U8 run from S2a (question Q15), the
      exception list and the base provider allow-list.
34. **The licence rule for new dependencies.** A new linked module, baked-in tool, image
    or embedded data set merges only with:
    - its licence read at a primary source at the pinned version and entered in the
      licence record (`08:1341` L13);
    - its transitive licences scanned on the package graph of every shipped artifact that
      links it, `aiopsctl` included (`08:1381`);
    - an entry in the upstream register as ADR-054 sets it (`08:1331` L3);
    - for anything linked, a licence on the in-process allow-list (`08:1335` L7).

    None merges `unverified`. Read before sigstore-go merges: its module graph, which
    holds the protobuf runtime (`google.golang.org/protobuf`), the sigstore protobuf
    specifications and the in-toto attestation module among others; the protobuf runtime
    is read (licence:43), the rest is not. Read before S2a ends: the builder's base layer
    and SBOM tool, the base layer of the server image the builder writes, the OCI client
    (ORAS is read, licence:43; no other is), the SPDX list data, and the registry image
    the exit runs. cosign is pinned as a CI tool with its register entry and is baked
    into no image (`08:1379`). goleak gets its entry (licence:54). The SDK module gains no
    require line and no protobuf dependency (`07:60` R2); the root module gains the
    protobuf runtime through sigstore-go at S2a, which question Q6 weighs. Note of
    2026-11-25: the registry image the exit runs is read and pinned by digest, with its
    register entry `distribution-registry` of mode `tool` and its licence record row
    (ADR-047 decision 4); the builder image has its entry `builder-image` of mode `ship`
    beside `go-toolchain` (ADR-044 decision 5); and the builder image's base layer and
    SBOM tool are settled, since it has no base layer and `aiopsctl` writes the SBOM
    (ADR-044 decisions 15 and 17). On the owner's word of 2026-11-26, the entry of the
    registry image keeps the one name `docker-distribution`, and `distribution` and
    `registry` are not added to its names (ADR-054 decision 8).

### Line budgets

35. Physical lines of production Go, measured by `tools/kernelcheck lines` and enforced in
    CI and the Makefile from each package's first commit; each package is one directory.
    At the S2a exit each cap becomes the measured count plus ten per cent, rounded up to
    the next hundred (the rule of ADR-059 decision 11), and this ADR, `ci.yml` and the
    Makefile change together. Growth past a provisional cap before the exit needs the
    owner's word. Note of 2026-11-24: on the owner's word, the provisional cap of `boot`
    rises from 9,000 to 10,500 lines for the rest of S2a, with `ci.yml` and the Makefile
    changed in the same commit. `boot` measures 8,901 lines at `6774918`, and the growth
    that the consequences allow it over its count at `491a518` becomes 4,327 lines.
    Second note of 2026-11-24: on the owner's word, the provisional caps of the operations
    library, `plugins/operations` and its internal package, rise from 3,500 to 4,500 lines
    each, and those of the operations fake and the operations suite,
    `sdk/def/operations/v0/fake` and `sdk/def/operations/v0/conformance`, from 800 to
    1,000 lines each, for the rest of S2a, with `ci.yml` and the Makefile changed in the
    same commit; the operations definition keeps 800. Before plugin install, enable,
    disable and remove (ADR-061), the internal package measures 3,446 lines, the fake 771
    and the suite 780 at `df1231a`. Note of 2026-11-25: on the owner's word, the
    provisional cap of the builder rises from 3,000 to 3,500 lines, and those of the
    operations fake and the operations suite from 1,000 to 1,300 lines each, for the
    rest of S2a, with `ci.yml` and the Makefile changed in the same commit. The two main
    packages that the builder generates are written from Go code again, not from
    embedded text files kept out of the count. At `07daf83` the builder measures 2,983
    lines, the fake 995 and the suite 999. Second note of 2026-11-25, a departure
    recorded as built: `ci.yml` and the Makefile measure `cmd/aiopsctl` and
    `internal/aiopsctl`, its launcher, which the `aiopsctl` that `dist build` writes for
    a site runs too (ADR-061 decisions 24 and 25; ADR-020 decision 29), as one budget,
    the 2,500 lines of the row of `cmd/aiopsctl` (`kernelcheck lines
    cmd/aiopsctl:internal/aiopsctl`), not as one directory each: the launcher left the
    `main` so that a site's binary links it, and its lines stay inside the budget the
    `main` had. The two measure 201 lines at `9c4f6d5`. Note of 2026-11-26, a departure
    recorded by the implementer and awaiting the owner's word: the fixes of the review
    round over the whole step take the builder past its 3,500 lines, mostly the word
    alignment of the licence scan and the copyright statements it reads, and the
    operations library past its 4,500, so `ci.yml` and the Makefile cap them at 3,700
    and 4,600, the row package of the library with it. The builder measures 3,674 lines
    and the library 4,537 after the round. The owner accepts the raise or asks for cuts
    that bring both back under their caps (s2a-report §9 (a)). Note of 2026-11-27, a
    second departure of the same kind: the fixes of round 2 of that round take the
    library to 4,621 lines, past its 4,600, so `ci.yml` and the Makefile cap it and its
    row package at 4,700; the builder measures 3,681 of its 3,700.
    Note of the exit, on the owner's approval of 2026-11-26: the owner approved the S2a
    report and closed S2a on 2026-11-26. The commit that closes S2a measures every capped
    and listed package with `go run ./tools/kernelcheck lines` and gives each production
    package of S2a, those of the S2a report §9 (a) item 1 (no other was added since),
    the measured count plus ten per cent, rounded up to the next hundred; `sdk/kernel` and
    `loader` keep their caps, and `examples/`, `tools/` and `test/` get none. These caps
    replace every provisional one, the raises of the builder and of the operations
    library in the notes of 2026-11-26 and 2026-11-27 included; this ADR, `ci.yml` and
    the Makefile change together, and `TestLineCapsInStep` of `tools/kernelcheck` holds
    the two files in step with no provisional cap left. A package with subpackages is
    measured with them excluded, and the root package, `manifests.go`, with every
    directory under the root excluded.

| Package | Measured at the exit | Cap from the S2a exit |
|---|---|---|
| `sdk/kernel` | 8,175 | 8,200, unchanged (ADR-034) |
| `loader` | 1,104 | 1,300, unchanged |
| `boot` | 9,820 | 10,900 |
| the `plugin` package, `sdk/plugin` | 1,191 | 1,400 |
| `plugingen`, `internal/plugingen` | 970 | 1,100 |
| `cmd/aiopsctl` with its launcher `internal/aiopsctl`, one budget (second note of 2026-11-25) | 212 | 300 |
| the builder, `internal/builder` | 3,681 | 4,100 |
| the operations row package, `plugins/operations`, `internal/` excluded | 158 | 200 |
| the operations library, `plugins/operations/internal/operations` | 4,621 | 5,100 |
| `sdk/def/echoers/v0`; its `fake`; its `conformance` | 67; 175; 428 | 100; 200; 500 |
| `sdk/def/stampers/v0`; its `fake`; its `conformance` | 66; 175; 428 | 100; 200; 500 |
| `sdk/def/commands/v0`; its `fake`; its `conformance` | 582; 127; 709 | 700; 200; 800 |
| `sdk/def/operations/v0`; its `fake`; its `conformance` | 746; 1,069; 1,122 | 900; 1,200; 1,300 |
| the suites of `clock`, `composition`, `configrefs`, `reload` and `launch` | 169, 180, 184, 141, 374 | 200, 200, 300, 200, 500 |
| `plugins/cli`, `command-profile`, `command-plugin`, `command-trust`, `command-dist`, `command-key` | 126, 220, 467, 87, 157, 66 | 200, 300, 600, 100, 200, 100 |
| `internal/vet` | 1,129 | 1,300 |
| `internal/packsuite` | 310 | 400 |
| `internal/authoring` | 827 | 1,000 |
| `plugins/reload-socket`, `internal/` excluded; `plugins/reload-socket/internal/socket` | 324; 139 | 400; 200 |
| `templates` | 121 | 200 |
| `sdk/testkit/cycle`; `sdk/testkit/ocitest` | 120; 303 | 200; 400 |
| the root package, `manifests.go` | 15 | 100 |

During S2a the caps were provisional: `boot` 10,500 (9,000 until the note of 2026-11-24);
the `plugin` package 2,500; each toy definition package, its fake and its suite, and
the suite of each definition of S1, 800;
`cmd/aiopsctl` and `internal/aiopsctl` 2,500; each command row and `plugins/cli` 1,500;
`sdk/def/commands/v0` and `sdk/def/operations/v0` 800 each, the operations fake and suite
1,300 each; the operations library 4,700; the builder 3,700; `plugingen` 1,500; and the
other packages of S2a none. `boot` measured 6,173 and `loader` 1,100 at `491a518`.

The coverage gate of 100 per cent stays on `sdk/kernel`, `boot` and `loader` (`08:95`,
row 53), so it covers the new gate checks.

### CI jobs

36. Added to `.github/workflows/ci.yml` (question Q16) and mirrored in the Makefile:
    manifest parity; the definition lint; the `pluginApi` check; the template job;
    `plugin check` on every plugin; the T3 boot of each plugin's row; the vocabulary
    check of `boot/` (question Q9); the handshake freeze test (question Q6); the test of
    the served SDK `go.mod` copies (decision 21); the link guard of decision 28; the
    builder image build; the licence report of `aiopsctl` and of the release image, with
    `THIRD_PARTY_LICENSES/` and the NOTICE and MPL-2.0 lines written for the `aiopsctl`
    binary as for an image (`08:1381`; L8); the register check; a cosign case in both
    directions, cosign verifying an `aiopsctl`-signed artifact and distribution manifest
    and `aiopsctl` verifying cosign-signed ones in key mode (`07:75`, `:1852`;
    `08:1379`); the `s2a-exit` job and its local-toolchain variant, race-built and
    failing on any race report as `s1-suites` does; the caps of decision 35; and, in the
    `test` job, the peer-credential step of ADR-062 decision 18, whose Makefile target
    `make check` does not run, since it needs passwordless `sudo`. None pushes,
    publishes or holds a long-lived key. Note of 2026-11-25: the cosign case is
    `TestCosignInterop` of `cmd/aiopsctl`, which the CI job `cosign` and `make cosign`
    run and which fails them when it skips. cosign v3.1.4 is built for it from its module
    with `go install`, by the toolchain go1.27.4 that the `go 1.27` of its `go.mod`
    needs, each fetched through the module proxy and checked against the checksum
    database, into a temporary directory; its register entry has mode `tool`, and its
    licence is read again at that pin in the licence record (decision 34). The case signs
    with keys of both tools: `aiopsctl` reads the private key of `cosign
    generate-key-pair`, and cosign the public key of `key generate`. It found that
    `plugin verify` and `plugin install` took a signature only where its one subject
    named `<id>@<version>`, which cosign sign does not write; they take a subject with no
    name too, since the digest it signs fixes `plugin.yaml`. The attestation stays
    `aiopsctl`'s alone (ADR-020 decision 2), so the case writes it with `plugin sign` and
    cosign's key and replaces the signature beside it with cosign's.

## Consequences

- The S2a exit is decidable: ten steps in three environments, two denials at each entry
  point that evaluates their check, and the cases of decision 31.
- `boot` may grow by up to 2,827 lines under its provisional cap and stays one package.
  A second package under `boot/`, the alternative, would need an ADR of its own.
- The hook dumps change from stage 0 to the declared stage, and the gate part of the
  dumps from "not evaluated" to the evaluated checks; the goldens are regenerated and
  reviewed in the commit that makes each change.
- The S1 stand-ins (`dist/dist.yaml` in its S1 schema, `modules.yaml`, the hand-written
  volatile lists, the inferred config schema) are removed by the commits that replace
  them.
- The SDK module gains packages and no require line, and may move its root (question
  Q18); `sdk/testkit` gains goleak; the root module gains the dependencies that ADR-020
  and ADR-044 choose, under decision 34.
- The S1 suites boot a signed test distribution with a throwaway key (decision 28).
- With question Q17 (a), `aiopsctl` becomes the `cli` profile and `profile render`
  becomes a command row.
- On acceptance this ADR enters the ADR table of `08` §3 and the next free number there
  becomes ADR-061. A proposed ADR is not listed there, as ADR-058 is not.

## Questions for the owner

Each question gives its options, the recommended one, why, and when the answer is needed.

**Q1. Does the exit call both plugins, and through what?** `08:694`, `08:620`,
community:59 and plugin record §16 say "calls both"; `00:571` and `01:290` do not, and
`08:3` lets `00` win. No surface calls a plugin at S2a: `http` is S3, `admin-api` S4a, and
the control rows of ADR-059 decision 9 are test-only.
- (a) Keep it. A toy caller row of the exit's release calls each echoer through the
  dispatcher when a control file asks and writes the replies to a file the test reads,
  as the control rows of ADR-059 decision 9 do. `00:571` and `01:290` gain "and calls
  both".
- (b) Keep it, through an `aiopsctl` command that a row contributes to `commands`, which
  needs question Q17 (a).
- (c) Follow `00`: drop "calls both" from `08` and the records.
- Recommended: (a). The stricter text stays, with Q2 (a) nothing ships that a release
  would hold, and a call proves that the contribution runs, which a boot alone does not.
  Needed before any S2a code.
- **Answered 2026-11-23: (a)**, decision 37.

**Q2. What release does the exit build on, and where do the toy rows live?** A pack may
insert only rows of first-party instantiable plugins (`07:132`), and none exists at S2a.
The exit also needs the dispatcher, which the plugin record puts on a test-only
profile (plugin record §5), the caller of Q1 and a way to read row states, which a
release-built image does not offer (`<home>/run/status.json` holds no row state, ADR-059
decision 31; `plugin-inventory` is S6a, `08:373`). No release exists.
- (a) A test release: CI builds, with the S2a builder and a throwaway release key, a
  distribution of the release table plus the dispatcher, a toy instantiable echoer that
  contributes to `echoers` and nothing else, and the toy caller, all under `examples/`,
  plus the control row `teststate` of `test/dist`, and the `aiopsctl` of that
  distribution. Their rows enter the exit's `dev` composition through the site's profile
  layer (`08:131`). The shipped `aiops` table gains nothing, the instantiable plugins at
  `0.1.0` stay the three of `07:132`, and the link guard of decision 28 keeps every
  `examples/` and `test/` package out of `cmd/aiops` and `cmd/aiopsctl`.
- (b) The release table holds the toy modules in no shipped bundle, as W8 does for the
  optional upstream plugins, and the toy instantiable echoer leaves the table at S8a.
- (c) The pack half of the exit waits for `tool-mcp` at S8a.
- Recommended: (a). (b) ships toy code in the image and (c) weakens a written exit; (a)
  proves the same mechanism on a release built by the same steps, and `teststate` is
  the observation channel of step C4. Needed before any S2a code.
- **Answered 2026-11-23: (a)**, decision 38.

**Q3. Where do the toy definitions live?** `08:1219`, `00:208` and `07:36` put them under
`examples/` in the root module. `00:206` and `07:28` put every definition under
`sdk/def/<name>/v<N>`, and `07:51` lets a third party import only the SDK module,
`sdk/testkit` and `aiopsctl`, while the exit's echoer imports the `echoers` definition.
- (a) `sdk/def/echoers/v0` and `sdk/def/stampers/v0` in the SDK module, at stability
  `experimental`; `examples/` keeps the toy plugins of Q2. `00:208` and `08` §4 are
  edited.
- (b) `examples/` becomes a nested module that requires only the SDK module, served to
  third parties as the SDK modules are.
- (c) The root module, which a third party then requires with pgx, River and the YAML
  library in its graph, against `07:51`.
- Recommended: (a). It keeps the definition rule of `00` §4.1 and the author's dependency
  list of `07:51`, and adds no module. Needed before any S2a code.
- **Answered 2026-11-23: (a)**, decision 39.

**Q4. How does a repository with no kernel checkout reach the SDK modules and
`aiopsctl`?** The modules are `v0.0.0` behind `replace` lines in a private repository,
and Go ignores the `replace` lines of a dependency: an author module that resolves
`sdk/def` still needs `sdk/kernel v0.0.0`, which no proxy serves, so `go mod tidy` fails.
L14 gates any disclosure (`08:1342`), ADR-057 decision 5 rules out a public release, SDK
preview tags are not planned (community:409), and a lookup of the private module path on
a public proxy or checksum database would be a disclosure. Decision 21 fixes the served
`go.mod` copies and the Go environment.
- (a) The exit job serves the three modules from a file-based module proxy that exists
  only inside the job, at one pre-release version per run that no tag of the repository
  carries, with the `go.mod` copies of decision 21, together with the author's echoer
  module at the version its artifact names. The test release, its signed manifest and
  its `aiopsctl` are built from those served modules, so the release pins and the
  author's build agree, and both environments get that `aiopsctl`. Nothing is tagged or
  published.
- (b) Version tags in the private repository, fetched with repository credentials; the
  tagged `go.mod` files then carry the tagged versions and no `replace` line, and work
  inside the repository moves to a workspace file.
- (c) Wait for the L14 clearance and public tags; the exit cannot run before.
- Recommended: (a). It proves "no kernel checkout" exactly, with no repository, no
  `replace` line, no credential and no lookup outside the job. Needed before any S2a
  code.
- **Answered 2026-11-23: (a)**, decision 40.

**Q5. Where do the operations library and the YAML writers live?** ADR-059 decision 6
allows the one YAML library in `boot/` and `tools/` only. `aiopsctl` must write
`plugins.lock`, `trust.yaml`, the profile's bundle list and the generated half of
`plugin.yaml`, keeping the hand-written half and its comments, and the builder reads the
site's `dist.yaml` and writes the signed manifest. `08:369` has the CLI and
`plugin-manager` share one operations library and one write lock, but `plugin-manager` is
a plugin of `aiops-core` (`00:275`), and a plugin under `plugins/` imports only the SDK
and its own dependencies (`08:1255`), so it cannot import a package of the root module.
- (a) The operations library is the internal package of one first-party plugin that
  provides it under a consumer-bound key of a new definition, with a fake and a suite;
  the command rows of question Q17 (a) consume it from S2a and `plugin-manager` from
  S6a. The YAML library is allowed in that plugin, in `plugingen` and in the builder,
  and never in `sdk/`, `loader/` or any other plugin. `08:369` and `08:1255` both hold.
- (b) The library is a package of the root module under `internal/`, beside `plugingen`
  and the builder, and the YAML library is allowed in the three. `cmd/aiopsctl` calls
  it, as question Q17 (b) needs; `08:369` then holds at S6a only through an amendment of
  `08:1255` that lets `plugin-manager` import it.
- (c) `boot` exports read and write helpers that the CLI calls, and grows further.
- (d) The CLI writes YAML as text without the library, and `boot` reads it; it cannot
  edit a file and keep its comments.
- Recommended: (a) with question Q17 (a), since both written requirements hold; with Q17
  (b), option (b), recorded as needing the amendment of `08:1255` at S6a. `boot` keeps
  every read the gate needs either way. Needed before the first file writer of the CLI
  merges.
- **Answered 2026-11-23: (a), with Q17 (a)**, decision 41.

**Q6. How is the handshake message frozen?** `08:642`, `:892` and `:1212` freeze it at S2a
in its own package, `aiops.remote.handshake` (`07:1120`). `07:60` (R2) fixes where the
remote packages live at S2b with the protocol and keeps the require list of the SDK
module, `07:67` (R9) calls its field names descriptive, and nothing reads it before S2b.
The root module holds the protobuf runtime from S2a anyway, through sigstore-go
(decision 34).
- (a) S2a commits `sdk/remote/handshake/handshake.proto` with the three fields of
  `07:1126-1130` and a test that fails on any change other than an added field. No
  generated Go until S2b. This also fixes the directory `sdk/remote`, which R2 leaves to
  S2b; whether it is a module of its own, and where `sdk/remotehost` lives, stay with
  S2b.
- (b) As (a), plus generated Go in a module of its own at S2a.
- (c) Freeze the text of `07` §5 only.
- Recommended: (a). The wire contract is frozen and tested from S2a, and the module
  choices stay with S2b. Generated Go would have no reader before S2b, and its module
  home is S2b's choice. Needed before S2a closes.
- **Answered 2026-11-23: (a)**, decision 42.

**Q7. What do the two-tenant tests do at S2a?** `plugingen` writes `zz_tenants_test.go`
for every process-scope plugin (`07:1435`; `00:298`), a template must pass the generated
tests (`07:1561`), and both halves of every registry suite carry a two-tenant test and a
disabled-for-tenant test (`07:1463`; `00:299`). These need `tenantsfake.As`, the `tenants`
definition lands at S4a (`08:697`), and S2a involves no tenant data (`08:694`). Community
record G10 says "the solo test kit is complete: `kerneltest`, fakes, generated tests,
`plugin check` with no kernel checkout", proven by the S2a exit and the template job
(community:112).
- (a) `plugingen` writes the file from S2a, and its cases skip with "not yet (S4a)" and
  never count as a pass. Step 4 passes when every case that runs passes, and prints each
  skipped case; the attestation lists the generated tests that did not run (decision
  18), which check 10 does not read and the index shows. The toy suites gain their
  two-tenant and disabled-for-tenant cases at S4a with a raised suite revision (decision
  10), so an S2a attestation names a revision that holds no skipped case. At S4a the
  generated cases assert and `plugin check --write` regenerates the file. G10 is then
  met at the S2a exit except for the two-tenant assertions, and the S2a report records
  that.
- (b) A minimal `tenants` definition and fake arrive at S2a. G10 holds whole, but a
  definition lands before its consumer (`08:678`).
- (c) The file and the suite cases are written only from S4a; G10 and the template's
  "passes the generated tests" are both partly unmet at S2a.
- Recommended: (a). The file and its place in the author's tree are fixed at S2a, the
  skip is visible, as matrix cells of later steps are (ADR-059 decision 3), and no
  definition lands early. It leaves G10 partly unmet until S4a, which the owner accepts
  or refuses here. Needed before `plugingen` merges.
- **Answered 2026-11-23: (a)**, decision 43.

**Q8. Is the S1 code brought to the standing rules?** `sdk/def/reload/v0` has no
`definition.yaml`, only `sdk/def/loader/v0` has a suite, and `clock`, `config-refs`,
`readiness`, `reload` and `restart-policy` use `kernel.Define` with hand-written manifests
in S1 fields (`needs`, not `uses`).
- (a) All of it at S2a: the `reload` definition file, suites on `conformance.Run(t,
  Mount)` for `clock`, `composition`, `configrefs`, `launch` and `reload`, and the five
  core plugins moved to `plugin.Define` with generated manifests and `plugin check`. The
  loader's generated half comes from its `kernel.Plugin` value (decision 13).
- (b) Generated manifests for every plugin of the module table now (check 1 needs them),
  the suites and `plugin.Define` when each is next changed.
- (c) The rules bind new merges only.
- Recommended: (a). The rules say "no definition merges without", and the gate denies a
  row without `requires`; (a) makes S2a's own distribution meet them, at the cost of five
  suites. Needed before gate check 1 merges.
- **Answered 2026-11-23: (a)**, decision 44.

**Q9. What does the vocabulary rule check?** `00:262` lists the kernel's banned words
(tenant, role, profile, row, SQL, HTTP, job, approval, audit, model, health, gate) and
gives `boot/` and `loader/` "a closed vocabulary" with no list.
`tools/kernelcheck/vocabulary.txt` holds twelve words, only two of them (tenant,
approval) from that list, and runs on `sdk/kernel` and `loader/` only. At `491a518` the
kernel uses role, row, model and gate in other senses, and `boot` uses "incident" once.
- (a) The kernel's list gains every `00` §4.3 word the kernel does not use; the four it
  uses in another sense are listed in the S2a report for review; `boot/` gets a list of
  domain words (incident, alert, approval, dashboard, pillar, harness, remediation,
  estate and the upstream names) and its one occurrence is reworded.
- (b) The `00` §4.3 list as written, with the kernel's comments reworded through
  ADR-034.
- (c) The S1 check stays and the rest is reviewed by hand.
- Recommended: (a). It checks every word a grep can decide and records the rest; (b)
  changes the closed kernel for wording. Needed before the first S2a merge into `main`.
- **Answered 2026-11-23: (a)**, decision 45.

**Q10. How do suites run inside `aiopsctl` without a Go toolchain?** A pack author has
only `aiopsctl` (`07:51`); `plugin check` runs the suites of the registries a pack's rows
feed and its scenario (`07:1571`, `:1574`), and `plugin verify` re-runs suites
(`07:1512`), for a pack and for in-process code, whose module must be compiled first.
Suites take a `*testing.T` (ADR-059 decision 32), and `kerneltest.New` needs a
`testing.TB`, which keeps a kernel with both binding maps off out of server binaries
(`07:565`).
- (a) The release build compiles each suite, with the first-party plugins it runs on,
  into a test binary that `aiopsctl` embeds and runs as a child process with the pack as
  input; its JSON output is the report. `plugin verify` of in-process code compiles the
  pulled module with its suites through the builder image or a local toolchain, as
  `plugin smoke` does, and fails with that reason where it has neither.
- (b) `aiopsctl` calls `testing.MainStart`, which the Go 1 compatibility promise does not
  cover, pinned to the toolchain of `go.mod`.
- (c) Suites take an interface that a runner in `aiopsctl` implements, and `kerneltest`
  gains a second constructor for that runner.
- Recommended: (a). It uses only stable Go interfaces and keeps the `testing.TB` fence of
  `kerneltest` whole; (c) weakens that fence. Needed before `plugin check` for a pack
  merges.
- **Answered 2026-11-23: (a)**, decision 46.

**Q11. Which of `enable`, `disable`, `remove` and `purge` are built at S2a?** `00:137`
lists `plugin enable`, `disable`, `remove` and `purge` among the P0 commands of
`aiopsctl`, and `02:95` lists "the `plugin` commands from `new` and `check` to `install`,
`enable` and `purge`" as P0; `08:3` lets `00` win. `08:694` does not list them, and
`08:374-375` date the manager's operations at S6a, which is P1. Every install path of
`08:395-397` ends in `plugin enable`, and `08:369` and `03:71` have the `aiopsctl plugin`
commands work on the profile files from S2a. `purge` drops a plugin's durable namespaces
through `durable` (`08:374`), which is S3.
- (a) `enable`, `disable` and `remove` at S2a on the operations library, `enable` and
  `disable` writing only a departure from the bundle layers into the profile layer with
  no `--tenant`; `purge` at S3 with `durable`. All four stay in P0, so `00:137` holds
  with no edit.
- (b) `enable` and `disable` at S2a; `remove` and `purge` at S3.
- Recommended: (a). The install paths run as written, `remove` is the inverse of an
  install that holds no durable state yet, and S6a adds only the service around the same
  operations. Needed before the exit test is written.
- **Answered 2026-11-23: (a)**, decision 47.

**Q12. How does an enabled row reach the running process at S2a?** Enabling a row whose
code is present is live (`08:190`, `:386-387`), and every operation is a submission to
the reload queue (`08:369`). The documents name the path: "`aiopsctl plugin enable
<row>` | A submission to the reload queue" (`07:1848`); "`aiopsctl` -> Server process |
`plugin enable <row>` submits one generation to the reload queue" (`08:446`);
`reload-watch-files` is "off in server profiles, where `aiopsctl` submits" (`08:240`);
"a change goes through `aiopsctl` or `plugin-manager`" (`03:75`). Before `admin-api`
(S4a) and `plugin-manager` (S6a), nothing carries that submission.
- (a) `reload-watch-files` is built at S2a as a row of `aiops-dev`, the bundle that turns
  it on (`00:291`), and a bound consumer of `reload`, so the exit's enable is applied
  live through the queue. This departs from `07:1848` and `08:446` for every server
  profile, which runs no watcher (`08:240`), and adds `aiops-dev` to `dev` at S2a.
- (b) The files change, and the next start of the same image applies them: no rebuild,
  one restart. It meets the exit text but not the runtime table of `08:190`.
- (c) The documented path: `aiopsctl plugin enable` submits one generation to the
  running process's queue. What is open is the transport before `admin-api` exists; the
  candidate is that the `reload` row, or a row of `aiops-core` beside it that is a bound
  consumer of `reload`, accepts a submission from `aiopsctl` on a Unix socket under
  `<home>/run/` that only the site's user can open. A row beside `reload` is not in the
  list of `00:275`, so that form edits it. The transport, its plugin vet rule and how it
  relates to `admin-api` at S4a are written in an ADR before the exit test.
- Recommended: (c). It is the path `07`, `08` and `03` state, it gives `self-host-full`
  the same live enable as `dev`, and decision 27 then keeps `dev` to `aiops-core` at S2a.
  Needed before the exit test is written.
- **Answered 2026-11-23: (c)**, decision 48.

**Q13. What scenario does a pack attest at S2a?** Check 10 denies a pack whose attestation
names no scenario version (`08:506`), community:182 adds "which halves ran", and step 8 of
`plugin check` runs the connector scenario (`07:1574`), which needs `tool-mcp` and the
incident loop (S8a, S8b).
- (a) S2a defines a scenario as a named, versioned script run inside `aiopsctl`, with its
  halves named. The S2a pack carries the echo scenario, which has one half, the kernel
  half: replayed from the pack's fixtures, each of its rows is called through the
  `echoers` dispatcher. The attestation names the scenario, its version and that half.
  The connector scenario, with its kernel and harness halves (community:302-305), is the
  second, at S8b.
- (b) The pack clause of check 10 and step 8 report "not evaluated until S8b", and the
  S2a pack is admitted without them.
- Recommended: (a). Check 10 stays whole, and the attestation fields and step 8 exist
  from the first pack. Needed before gate check 10 merges.
- **Answered 2026-11-23: (a)**, decision 49.

**Q14. How do the first-party rows of a release pass checks 5 and 10?** Check 5 denies a
Go module absent from a distribution manifest that `dist use` verified and `trust.yaml`
lists (`07:1861`), and check 10 denies a row with no attestation (`08:506`). The release
image runs without `dist use`, a fresh site has no `trust.yaml`, and `boot` verifies no
signature itself (`08:404`). In every option the release pipeline attests each
first-party module and records the attestations in the release's signed manifest.
- (a) A site lists the release key under `distributions` with `aiopsctl trust add` before
  its first boot, and boot refuses with that instruction otherwise. Costs: the start with
  "nothing to build" of `08:398` and `01:292` gains a mandatory step, and every fresh
  compose or Helm start of the shipped image refuses until it is taken; with question
  Q17 (a) `aiopsctl` boots the first-party rows of its own `cli` profile before any
  command runs, so it would refuse `trust add` itself unless its own rows were exempt.
  The S1 suites are unaffected, since they run on their own key (decision 28).
- (b) The release binary carries the release key as a default distribution root and its
  own signed manifest as recorded with that key; boot prints it at every boot, and a
  site removes it in `trust.yaml`. `07:1861` and `08:404` gain that default.
- (c) Checks 5 and 10 apply to modules outside the release table only, which narrows two
  written checks.
- Recommended: (b). Both checks run on every row, the release starts as `08:398` and
  `01:292` state, `aiopsctl` can run `trust add` on a fresh machine, and a site that
  wants only its own roots removes the default; (a) needs an exemption for `aiopsctl` to
  work at all. The answer goes into ADR-020. Needed before gate check 5 merges.
- **Answered 2026-11-23: (b)**, decision 50.

**Q15. Is the upstream register built at S2a?** `08:790` puts the register at S2a (UP-1,
ADR-054), but the 36-row list that holds UP-1 is pending the owner (`08:752`), and every
dependency S2a adds needs an entry (L3, L13).
- (a) S2a writes `tools/upstream-components.yaml` with an entry for every module, image
  and tool that S2a links, ships or bakes in, and runs the register check (U7) on it; U1
  to U3 start when ADR-054 says.
- (b) The register with entries only; every check waits for S8b.
- (c) Nothing until the owner decides the 36-row list.
- Recommended: (a). The licence rule of decision 34 needs the register now, and U7 is
  the check that makes an entry required. Needed before the first new dependency merges.
- **Answered 2026-11-23: (a)**, decision 51.

**Q16. May S2a add CI jobs?** ADR-057 decision 5 says not to add CI/CD configuration or
create workflows. `.github/workflows/ci.yml` exists since 2026-11-18, and ADR-059
decisions 11 and 28, which the owner accepted, name it.
- (a) Confirm that S2a extends the existing `ci.yml` with the jobs of decision 36, none of
  which pushes or publishes, and that ADR-057 decision 5 still rules out any job that
  publishes or changes the repository's visibility.
- (b) No new jobs: the S2a checks run through Makefile targets only.
- Recommended: (a). The standing rules are CI checks (`08:1253`, `:1260`), and (a) records
  the authority the existing file already rests on. Needed before the first S2a merge
  into `main`.
- **Answered 2026-11-23: (a)**, decision 52.

**Q17. Is the S2a CLI built as the `cli` profile?** `00:515` says "`aiopsctl` is a
profile of the same launcher: commands are rows, and a plugin contributes its own
through `commands`"; `00:137`, `00:276`, `02:95`, `08:271`, `08:359`, `08:1206` and plugin
record §2 (Q15) say the same, dsh row 31 ("Apps are profiles, one launcher") is carried,
and `08:687` lists `cli` among the P0 profiles. `08:694` names no `commands` definition at
S2a, S1 built `profile render` as code of `cmd/aiopsctl`, and `08:3` lets `00` win.
- (a) S2a builds the `commands` definition with its fake, suite and `definition.yaml`,
  the `cli` row as its dispatcher, the `aiops-cli` bundle and the `cli` profile. Every
  S2a command, `profile render` included, is a contribution row, and `cmd/aiopsctl`
  becomes the launcher with the module table of the `cli` profile. An ADR proposes the
  `commands` definition, and how command rows reach the operations library (question
  Q5), the builder and the gate, before the first command row merges.
- (b) S2a writes the commands as code of `cmd/aiopsctl` on the operations library, and
  S6a, which builds `plugin-manager`, moves them to rows; `00:515` and `08:271` gain that
  step.
- (c) The commands stay code, and `commands` carries only what plugins contribute. This
  departs from "commands are rows" (`00:515`).
- Recommended: (a). It is the stated architecture, dsh row 31 stays carried, P0 lists
  `cli`, and under (b) every command written as code at S2a is rewritten at S6a. Needed
  before the first CLI command merges.
- **Answered 2026-11-23: (a)**, decision 53.

**Q18. What import path does an author compile against?** `00:262` and plugin record §3
put the packages `sdk/plugin` and `sdk/gate` in the module `sdk/def`; `07:23` gives the
module path `.../sdk/def`, and `07:29-31` the packages `sdk/plugin`, `sdk/gate` and
`sdk/entity`. A Go package belongs to the module whose root directory holds it, so with
the module rooted at `sdk/def/`, as it is at `491a518`, both cannot hold. `08:1201`
(assumption 2) leaves the directories to S2a, and R1 (`07:59`) reads the module as rooted
so that it holds every SDK package except the nested modules.
- (a) Move the module root to `sdk/`, with module path `.../sdk`. The import paths
  `.../sdk/plugin`, `.../sdk/gate`, `.../sdk/entity` and `.../sdk/def/<name>/v<N>` are
  then all as written, and no Go import changes; `sdk/kernel` and `sdk/testkit` stay
  nested modules. The module's name changes in `00:262`, `07:23`, `07:28-33`, `07:51`,
  `08:1199` and plugin record §3, with the `go.mod` require and replace lines. `sdk/remote`
  and `sdk/remotehost` then need a nested module at S2b, since R2 keeps them out of the
  require list.
- (b) Keep the module at `sdk/def/` and put the packages at `sdk/def/plugin`,
  `sdk/def/gate` and `sdk/def/entity`. The import path an author writes changes in
  `00:262`, `07:29-31`, `08:59`, `08:1211` and plugin record §3 and §15 (row 17).
- Recommended: (a). It keeps every import path the documents and the code use and is the
  layout R1 describes; its cost is a module rename while nothing outside the repository
  requires the module. Needed before any S2a code.
- **Answered 2026-11-23: (a)**, decision 54.

**Q19. How does a fault or control row of a test distribution pass check 10?** Decision 28
signs the test distributions and attests their toy rows. The seven fault plugins and the
control rows `testsubmit` and `teststate` provide keys of `test/dist/def` and pass no
suite; a fault plugin such as `panic-apply` fails one by design.
- (a) `test/dist/def` declares `suite: 0`, "no suite". The attestation of a row that
  provides only test keys names that definition at its version with suite revision 0,
  which is true, and check 10 admits it as it admits any attestation that names the
  served revision. No gate clause and no gate code changes. The definition lint keeps
  every definition under `sdk/def` at a suite revision of 1 or more, and decision 28's
  check fails when a release serves a definition outside `sdk/def`, so no shipped
  distribution can use revision 0.
- (b) A seam in `boot.RunOptions` of the test binary, like the `Kernel` seam of ADR-059
  decision 53, admits test rows without check 10; it is nil in shipped binaries. The
  matrix then does not run the shipped gate on those rows.
- (c) The test pipeline writes attestations of suites the fault rows never passed. Listed
  only to be refused.
- Recommended: (a). The gate in the test binary is the shipped gate, and nothing
  attests what did not run. Needed before gate check 10 merges.
- **Answered 2026-11-23: (a)**, decision 55.

**Q20. What does check 10 ask for a definition the plugin only consumes?** `08:506` asks
the attestation to name, "for a definition the plugin requires, the version and the suite
revision that passed"; `07:1893` says "cover a definition version the plugin requires",
and plugin record §12 "uses". `requires.definitions` names every definition a plugin uses,
consumed ones included (`07:139`), but a suite tests a provider, a contribution or a
dispatcher (`07:1463`), and step 5 runs the suites of what the plugin provides or
contributes to, or of the registries a pack's rows feed (`07:1571`). A consumer of
`tenants` has no `tenants` suite to pass.
- (a) The attestation names every definition of `requires` with its version, and the
  suite revision and the halves that ran for each definition the plugin provides,
  contributes to or, for a pack, feeds. Check 10 denies when a version is missing or
  differs from `requires`, or when one of those suite revisions is missing. The one gate
  text of decision 16 words check 10 so, and `08:506`, `07:1893` and plugin record §12
  are edited to it.
- (b) As written: step 5 and the attestation need a suite for a consumed definition,
  which no definition has.
- Recommended: (a). It is what step 5 can run and what an attestation can truthfully
  say. Needed before gate check 10 merges.
- **Answered 2026-11-23: (a)**, decision 56.

**Q21. What references may the bundle of an installed artifact hold before S3?** The
secret scope of an instantiated row is the artifact's, "so one pack cannot read another
pack's credential" (`08:391`; community:298). At S2a `secret:` does not resolve (ADR-059
decision 10), `${env:AIOPS_REF_*}` reaches one global set of names, and `${file:}` reads
anywhere under `--refs-dir` for every row, "rows that an installed artifact inserts
included" (ADR-059 decision 51). A pack's bundle could therefore name another pack's
credential file.
- (a) Check 8 refuses an `${env:}` or `${file:}` reference in the bundle of an installed
  artifact. The operator still sets a credential reference for a pack row in the profile
  or site layer, which the operator writes. `secret:` in the artifact's own scope arrives
  with S3.
- (b) Such a bundle may name only `${file:<owner>/<name>/...}` under `--refs-dir` and
  `${env:}` names with a prefix derived from its plugin id; check 8 refuses the rest.
- (c) No rule until S3; the S2a report records the gap.
- Recommended: (a). It holds the per-artifact scope with the fewest new rules, and the
  operator, who owns the credentials, keeps every choice. It adds a clause to check 8,
  which the one gate text of decision 16 carries. Needed before the installed-artifact
  rule of check 8 merges.
- **Answered 2026-11-23: (a)**, decision 57.

**Q22. Four readings of written text.** Each reading below is what S2a would build, and
each edits the lines it names in the commit that builds it.
1. **Smoke.** `07:1576` says `plugin smoke` "boots the test-only profile". Reading: at
   S2a that profile is the release's `aiops-core` bundle plus the plugin's bundle with
   its rows enabled, and smoke passes when every row is ACTIVE or says what it waits
   for, the boot rule of `dev` (`08:738`). Edits `07:1576`.
2. **Inspect.** `08:373` and `07:1853` say `inspect` shows what a spec names "before
   anything is fetched or run". An OCI spec cannot be shown unread before S6a, when the
   index can describe it. Reading: `inspect` fetches only the manifest and the bundle,
   never content, module or image, and runs nothing. Edits `08:373` and `07:1853`.
3. **`wasm`.** `08:381` and `07:129` say "the gate denies it". Reading: check 1 denies it,
   as a runtime this schema version does not serve, so the denial names one check. Edits
   the check 1 text of the one gate text (decision 16).
4. **"Module graph".** `00:262`, `07:47` and `08:1258` forbid a `fake` or `sdk/testkit`
   package in "the module graph" of a server binary. The SDK module requires
   `sdk/testkit` for its tests, so every module graph that holds the SDK holds
   `sdk/testkit`. Reading: the package graph of the binary (`go list -deps`), which the
   builder and gate check 7 read. Edits `00:262`, `07:47` and `08:1258`.
- (a) Accept the four readings, each edit landing with the code that builds it.
- (b) Answer each item on its own.
- Recommended: (a). Each reading is the only one the code can decide, and reading 4
  edits `00` by one word. Needed before the code each reading names merges.
- **Answered 2026-11-23: (a), all four readings**, decision 58.

## Owner answers of 2026-11-23

The project owner accepted this ADR on 2026-11-23 and answered every question of the
section "Questions for the owner" on the same date, each with its recommended option.
Each decision below names the question it answers. Where a decision above leaves a point
to a question, the decision here settles it.

37. **The exit calls both plugins, through a toy caller row** (Q1 (a)). A toy caller row
    of the exit's release calls each echoer through the dispatcher when a control file
    asks and writes the replies to a file the test reads, as the control rows of ADR-059
    decision 9 do. `00:571` and `01:290` gain "and calls both".

38. **The exit builds on a test release** (Q2 (a)). CI builds, with the S2a builder and a
    throwaway release key, a distribution of the release table plus the dispatcher, a toy
    instantiable echoer that contributes to `echoers` and nothing else, and the toy caller
    of decision 37, all under `examples/`, plus the control row `teststate` of
    `test/dist`, and the `aiopsctl` of that distribution. Their rows enter the exit's
    `dev` composition through the site's profile layer (`08:131`). The shipped `aiops`
    table gains nothing, the instantiable plugins at `0.1.0` stay the three of `07:132`,
    and the link guard of decision 28 keeps every `examples/` and `test/` package out of
    `cmd/aiops` and `cmd/aiopsctl`. Note of 2026-11-25, as built: the input of the test
    release is `test/release/dist.yaml`, in the form of `dist/dist.yaml` (decision 20);
    the case `TestTestRelease` of the job `builder` builds it in two phases with a
    throwaway release key, and the `aiopsctl` of that distribution boots on its built-in
    record.

39. **The toy definitions are `sdk/def/echoers/v0` and `sdk/def/stampers/v0`** (Q3 (a)),
    in the SDK module, at stability `experimental`; `examples/` keeps the toy plugins of
    decision 38. `00:208` and `08` §4 are edited.

40. **The exit serves the SDK modules from a module proxy inside the job** (Q4 (a)). The
    exit job serves the three SDK modules from a file-based module proxy that exists only
    inside the job, at one pre-release version per run that no tag of the repository
    carries, with the `go.mod` copies of decision 21, together with the root module at
    the test release's version (ADR-044 decision 23) and the author's echoer module at
    the version its artifact names. The test release, its signed manifest and
    its `aiopsctl` are built from those served modules, so the release pins and the
    author's build agree, and both environments get that `aiopsctl`. Nothing is tagged or
    published.

41. **The operations library is the internal package of one first-party plugin** (Q5 (a),
    with Q17 (a)). That plugin provides it under a consumer-bound key of a new definition,
    with a fake and a suite; the command rows of decision 53 consume it from S2a and
    `plugin-manager` from S6a. Besides `boot/` and `tools/` (decision 6), the YAML library
    is allowed in that plugin, in `plugingen` and in the builder, and never in `sdk/`,
    `loader/` or any other plugin. Note of 2026-11-25: on the owner's word, the list
    gains `internal/vet`, the import analyzer and plugin vet of decision 23, which read
    the upstream register; `internal/packsuite`, the suite binaries of decision 46,
    which read the rows of a pack's `bundle.yaml`; and the test files of `cmd/aiopsctl`,
    never its other files. The register lists each as an importer of the YAML library,
    the last with `tests: true`, which U2 and U1 read as the directory's test files
    only (ADR-054 decision 17). `08:369` and `08:1255` both hold, and `boot` keeps
    every read the gate needs. That plugin, the library of the CLI, imports the signature
    library, the OCI client and the YAML library, and is a row of the `aiops-cli` bundle
    of the `cli` profile at S2a, not of `aiops-core`, so ADR-054 decision 23 ("no
    row of `aiops-core` imports an upstream module") holds unchanged; where
    `plugin-manager` sits from S6a is decided by the ADR of S6a (owner, 2026-11-23).

42. **The handshake message is frozen as a proto file** (Q6 (a)). S2a commits
    `sdk/remote/handshake/handshake.proto` with the three fields of `07:1126-1130` and a
    test that fails on any change other than an added field. No generated Go is written
    until S2b. This fixes the directory `sdk/remote`; whether it is a module of its own,
    and where `sdk/remotehost` lives, stay with S2b.

43. **The generated two-tenant tests skip until S4a** (Q7 (a)). `plugingen` writes
    `zz_tenants_test.go` from S2a, and its cases skip with "not yet (S4a)" and never
    count as a pass. Step 4 passes when every case that runs passes, and prints each
    skipped case; the attestation lists the generated tests that did not run (decision
    18), which check 10 does not read and the index shows. The toy suites gain their
    two-tenant and disabled-for-tenant cases at S4a with a raised suite revision
    (decision 10), so an S2a attestation names a revision that holds no skipped case. At
    S4a the generated cases assert and `plugin check --write` regenerates the file. The
    owner accepts that G10 (community:112) is met at the S2a exit except for the
    two-tenant assertions, and the S2a report records that.

44. **The S1 code meets the standing rules at S2a** (Q8 (a)): the `reload` definition
    file; suites on `conformance.Run(t, Mount)` for `clock`, `composition`, `configrefs`,
    `launch` and `reload`; and the five core plugins moved to `plugin.Define` with
    generated manifests and `plugin check`. The loader's generated half comes from its
    `kernel.Plugin` value (decision 13).

45. **The vocabulary rule** (Q9 (a)). The kernel's list gains every `00` §4.3 word the
    kernel does not use; the four it uses in another sense (role, row, model and gate) are
    listed in the S2a report for review. `boot/` gets a list of domain words (incident,
    alert, approval, dashboard, pillar, harness, remediation, estate and the upstream
    names), and the one occurrence of "incident" in `boot` is reworded.

46. **Suites run in `aiopsctl` as embedded test binaries** (Q10 (a)). The release build
    compiles each suite, with the first-party plugins it runs on, into a test binary that
    `aiopsctl` embeds and runs as a child process with the pack as input; its JSON output
    is the report. `plugin verify` of in-process code compiles the pulled module with its
    suites through the builder image or a local toolchain, as `plugin smoke` does, and
    fails with that reason where it has neither. Note of 2026-11-25, as built: the
    release build writes, in both phases, a test file per registry suite (`commands`,
    `echoers`, `stampers`) and one for the echo scenario into its scratch module, so
    their build list is in the release's pins; its second phase compiles each with `go
    test -c`, with the first-party instantiable plugins that the first phase's manifest
    records (none at S2a), into `suites/` beside the main of the release `aiopsctl`,
    which embeds them. Each runs `internal/packsuite` as a child process for step 5,
    step 8, `plugin pack` and `plugin verify`: an obligation whose recorded case
    `fixtures/<registry>/<name>.json` is missing fails with its id, and the scenario
    reads `fixtures/scenario/echo.json`. Their packages enter the licence report,
    `THIRD_PARTY_LICENSES/` and the SBOM of `aiopsctl`, and the builder image's SBOM
    names each binary (ADR-044 decision 5). An `aiopsctl` built in the repository, or by
    a site's build, embeds none and reports the step as not built. `plugin verify` of
    in-process code takes `--against` (the release artifact by digest) and `--modcache`,
    and builds a throwaway site distribution of that release and the module at the
    version and sum of its `module.json`, whose tests, the suites among them, the
    builder runs; with neither flag the step is not built. Second note of 2026-11-25: the
    builder also runs on that module step 5 of `plugin check`, as `plugin smoke` does, the
    suite of each registry that a plugin of the module provides or registers with, on the
    plugin's own fixtures, and the throwaway manifest records the statement of the suites
    that ran. The step passes only when that manifest holds the artifact's `plugin.yaml`
    byte for byte and its statement names the definitions, suite revisions and halves that
    the artifact's attestation names, and its reason names those suites (`07:1512`). On
    the image path the step is not built and says so: the builder image's `aiopsctl` runs
    `dist build`, which runs no suite of a registry, so `--builder local` runs them until
    the image takes a request of verify. Note of 2026-11-27 (ADR-044, S2b part,
    decisions 41 and 44, its questions Q15 (a) and Q18 (a)): from S2b a release build
    also compiles one test binary that drives a remote process,
    `suites/runtime-remote.test`, which the release `aiopsctl` embeds beside the pack
    binaries and runs once for step 4 and once for step 5 of `plugin check` in the
    runtime `remote`; the pack binaries stay as this decision has them. An `aiopsctl`
    that embeds no binary compiles the same test with the Go toolchain at hand when the
    plugin's directory lies in the root module of the repository: the toolbox takes the
    text of the test file from the function of the builder that gives it to the release
    build, writes it into a build overlay, compiles it in the root module and runs the
    result as it runs an embedded binary. Outside the root module the answer stays
    `launch.ErrNotCarried`. Note of 2026-12-23: a binary mounts the plugin of a row beside
    the fake of every other definition that an instantiable plugin of the release
    requires, since such a plugin may keep a `kv` or a `blob` prefix and a secret scope
    from S3 on (ADR-064 decision 26). With the fake of its registry alone its row stays
    PENDING and no pack on it can be packed.

47. **`enable`, `disable` and `remove` are built at S2a, `purge` at S3** (Q11 (a)). The
    three run on the operations library; `enable` and `disable` write only a departure
    from the bundle layers into the profile layer, with no `--tenant`. `purge` arrives
    with `durable`. All four stay in P0, so `00:137` holds with no edit.

48. **An enabled row reaches the running process through the reload queue** (Q12 (c)).
    `aiopsctl plugin enable` submits one generation to the running process's queue, the
    path of `07:1848`, `08:446`, `08:240` and `03:75`. The transport before `admin-api`
    is open. The candidate is that the `reload` row, or a row of `aiops-core` beside it
    that is a bound consumer of `reload`, accepts a submission from `aiopsctl` on a Unix
    socket under `<home>/run/` that only the site's user can open; a row beside `reload`
    is not in the list of `00:275`, so that form edits it. The transport, its plugin vet
    rule and how it relates to `admin-api` at S4a are written in an ADR before the exit
    test. Decision 27 keeps `dev` to `aiops-core` at S2a. Note of 2026-11-23: ADR-062
    settles the transport: the row `reload-socket` of `aiops-core`, a bound consumer of
    `reload` beside it, serves `<home>/run/reload.sock` from S2a to S6a, and `00:275`
    lists it.

49. **A pack attests the echo scenario at S2a** (Q13 (a)). A scenario is a named,
    versioned script run inside `aiopsctl`, with its halves named. The S2a pack carries
    the echo scenario, which has one half, the kernel half: replayed from the pack's
    fixtures, each of its rows is called through the `echoers` dispatcher. The
    attestation names the scenario, its version and that half. The connector scenario,
    with its kernel and harness halves (community:302-305), is the second, at S8b.

50. **The release binary carries the release key as a default distribution root** (Q14
    (b)). The release pipeline attests each first-party module and records the
    attestations in the release's signed manifest. The release binary carries the release
    key as a default distribution root and its own signed manifest as recorded with that
    key; boot prints it at every boot, and a site removes it in `trust.yaml`. Checks 5
    and 10 run on every row, and the release starts as `08:398` and `01:292` state.
    `07:1861` and `08:404` gain that default, and the answer goes into ADR-020.
    Note of 2026-11-25, on the owner's answer of that date, as built: the attestation of
    a first-party row comes from real suite runs. Each suite records, when
    `AIOPS_SUITE_RECORD` names a directory, the definition and the halves it ran on a
    package, unless it skipped (`sdk/def/internal/deftest.Ran`): a provider's suite both
    halves, a registry's the guard half on a dispatcher and the obligations half on a
    contribution (note of 2026-11-26, as built: the condition is "unless it, or a case of
    it, skipped"; each suite runs its cases through the record that `deftest.Ran`
    returns, which a case that skips voids, and step 5 of `plugin check` names each case
    that skipped as a failure of the step). The release build runs the tests of each
    first-party plugin of the module table in both phases, on a `go.mod` and `go.sum` of
    their own that take the lines of their test dependencies, and the statement of each
    names exactly the suites and halves that its package recorded, with no suite
    revision for a suite that did not run; a failed test fails the build. The manifests
    that the parity check of `make check` holds, `dist/` and `test/dist/`, are written
    the same way, a site's build keeps the release's statement of each first-party
    plugin, and the rows of `plugins/command-plugin` run the obligations half on the
    cases of its `fixtures/commands/` (ADR-061 decision 5). Before, the builder wrote
    both halves for every first-party definition with a suite, run or not. Second note
    of 2026-11-26, as built: the statement of each first-party plugin also names the
    generated tests that did not run on its package (decision 18), read from the skip
    events of those tests (`plugingen.GeneratedTests`): `TestTwoTenants` of every plugin
    until S4a (decision 43). Before, it named none, while `plugin check` names them.

51. **The upstream register starts at S2a** (Q15 (a)). S2a writes
    `tools/upstream-components.yaml` with an entry for every module, image and tool that
    S2a links, ships or bakes in, and runs the register check (U7) on it; U1 to U3 start
    when ADR-054 says.

52. **S2a extends the existing `ci.yml`** (Q16 (a)) with the jobs of decision 36, none of
    which pushes or publishes. ADR-057 decision 5 still rules out any job that publishes
    or changes the repository's visibility.

53. **The S2a CLI is built as the `cli` profile** (Q17 (a)). S2a builds the `commands`
    definition with its fake, suite and `definition.yaml`, the `cli` row as its
    dispatcher, the `aiops-cli` bundle and the `cli` profile. Every S2a command, `profile
    render` included, is a contribution row, and `cmd/aiopsctl` becomes the launcher with
    the module table of the `cli` profile. An ADR proposes the `commands` definition, and
    how command rows reach the operations library (decision 41), the builder and the
    gate, before the first command row merges.

54. **The SDK module is rooted at `sdk/`** (Q18 (a)), with module path
    `github.com/mutex-solutions/aiops-platform/sdk`. The import paths `.../sdk/plugin`,
    `.../sdk/gate`, `.../sdk/entity` and `.../sdk/def/<name>/v<N>` are then all as
    written, and no Go import changes; `sdk/kernel` and `sdk/testkit` stay nested
    modules. `sdk/remote` and `sdk/remotehost` then need a nested module at S2b, since R2
    keeps them out of the require list. The module's name changes in `00:262`, `07:23`,
    `07:28-33`, `07:51`, `08:1199` and plugin record §3, with the `go.mod` require and
    replace lines. Note of 2026-11-27: the owner fixed that home with ADR-063 decision
    43: two nested modules, rooted at `sdk/remote` and at `sdk/remotehost`, each with
    a closed require list, so the SDK is five modules from S2b.

55. **A fault or control row of a test distribution attests suite revision 0** (Q19
    (a)). `test/dist/def` declares `suite: 0`, "no suite". The attestation of a row that
    provides only test keys names that definition at its version with suite revision 0,
    and check 10 admits it as it admits any attestation that names the served revision.
    No gate clause and no gate code changes. The definition lint keeps every definition
    under `sdk/def` at a suite revision of 1 or more, and the check of decision 28 fails
    when a release serves a definition outside `sdk/def`, so no shipped distribution can
    use revision 0.

56. **Check 10 asks a suite revision only where step 5 runs a suite** (Q20 (a)). The
    attestation names every definition of `requires` with its version, and the suite
    revision and the halves that ran for each definition the plugin provides, contributes
    to or, for a pack, feeds. Check 10 denies when a version is missing or differs from
    `requires`, or when one of those suite revisions is missing. The one gate text of
    decision 16 words check 10 so, and `08:506`, `07:1893` and plugin record §12 are
    edited to it.

57. **Check 8 refuses an `${env:}` or `${file:}` reference in the bundle of an installed
    artifact** (Q21 (a)). The operator still sets a credential reference for a pack row
    in the profile or site layer, which the operator writes. `secret:` in the artifact's
    own scope arrives with S3. The clause is part of check 8 in the one gate text of
    decision 16.

58. **The four readings of Q22 are accepted** (Q22 (a)):
    1. **Smoke.** At S2a the test-only profile that `plugin smoke` boots is the release's
       `aiops-core` bundle plus the plugin's bundle with its rows enabled, and smoke
       passes when every row is ACTIVE or says what it waits for, the boot rule of `dev`
       (`08:738`). It edits `07:1576`. Note of 2026-11-23: smoke boots that profile with
       a `--patch` file that disables `reload-socket` (ADR-062 decision 27). Note of
       2026-11-25, as built: `plugin smoke <dir> --against <release> --modcache <dir>`
       writes the module of `<dir>` at the zero pseudo-version into a module source of
       the builder's scratch directory, ahead of `--modcache`, and builds the throwaway
       distribution of the release artifact and that module (ADR-044 decision 1). The
       server of that distribution ships the release's `aiops-core` bundle, as every
       server binary does (decision 27), and the home it boots holds the profile and the
       plugin's bundle as a plain bundle of the profile, so its rows are not those of an
       installed artifact; the `--patch` file also enables each of them. The home trusts
       the distribution it built with a record under a throwaway key, as `dist use`
       writes one; boot verifies no signature. Gate check 10 of the boot asks the
       plugin's attestation, which no
       artifact carries yet: the builder runs step 5 of `plugin check` on the module
       with its own toolchain, and the throwaway manifest records that statement for
       the plugin, as a release records its own; a failed obligation fails smoke. A row
       of the plugin that does not mount fails smoke. On the image path
       the builder image's `aiopsctl` runs smoke on the local path and boots the server
       inside its container, so the boot needs no second container runtime call. Second
       note of 2026-11-25: step 5 reads the cases of the plugin's own `fixtures/`, from
       its directory in the builder's module cache, so a command row that passes `plugin
       check` passes it too; a failed obligation fails smoke with the lines that `go test`
       prints for it; and `--against` names the release artifact by digest on both paths,
       as `dist.yaml` names its release (`08:401`), so the image path refuses a tag before
       it runs any image.
    2. **Inspect.** `inspect` fetches only the manifest and the bundle, never content,
       module or image, and runs nothing. It edits `08:373` and `07:1853`.
    3. **`wasm`.** Check 1 denies it, as a runtime this schema version does not serve,
       so the denial names one check. It edits the check 1 text of the one gate text
       (decision 16).
    4. **"Module graph".** The graph of a server binary in which `00:262`, `07:47` and
       `08:1258` forbid a `fake` or `sdk/testkit` package is the package graph of the
       binary (`go list -deps`), which the builder and gate check 7 read. It edits
       `00:262`, `07:47` and `08:1258`.

    Option (a) placed each edit with the code that builds it. The edits of the four
    readings are made with this record instead, because reading 4 edits `00` and `00` is
    edited in the commit that records the answer (`08:996`); readings 1 to 3 are made
    with it.

**Edits made with this record.** `00` is edited in the commit that records the answer
(`08:996`), and that commit makes the edits the chosen options name: `00:208`, `:262` and
`:571`; `01:290`; `07:23`, `:28-31`, `:47`, `:51`, `:1576`, `:1853`, `:1861` and
`:1893`; `08:373`, `:404`, `:497` (check 1 of `08` §1.6, which decision 16 makes the one
gate text), `:506`, `:1199`, `:1219` and `:1258`; and the plugin record in §4 and §5,
where it names the module that holds `sdk/plugin` and `sdk/gate` (decision 54), and in
§12. The other lines that named the module `sdk/def` are renamed with decision 54:
`07:59-60` (R1 and R2) and `:213`; `08:1201` (assumption 2) and `:1208` (the layout);
line 16 of `docs/architecture/README.md`; and row 5 of plugin record §2. Dated
proposals, audits and reports, and the amendment list of plugin record §17, keep the
name of their date. The lines that placed the toy definitions under `examples/` are
edited to decision 39: `00:571`, `07:19` and `:36`, `08:694`, and the plugin record in
§5 (the catalogue row) and §16. Readings 2 and 4 of decision 58 also edit the lines
that restate them: `inspect` in plugin record §12, and the package graph in `02:207` and
in plugin record §5 ("Modules and import boundary"). The ADR table of `08` §3 lists
this ADR, and the next free number is ADR-061. Left to later commits: the `go.mod` lines
of decision 54, with the code that moves the module root; the one exit text of decision
30; and the one gate text of decision 16, which carries the check 8 clause of decision
57. An option the owner did not choose edits nothing. Note of 2026-11-25: the one exit
text of decision 30 is written with the exit test (decision 30, note of 2026-11-25).

## Additions of 2026-12-19 for S3 (group 1)

Status: dated additions of 2026-12-19 under the owner's delegation of 2026-12-05,
accepted before the S3 group-1 code merges (ADR-064 decision 2 and decision 51). They
record the group-1 decisions of ADR-064 that touch this ADR and the group that each
part lands in. Each keeps every written requirement it touches; where it changes a
line above, it names it.

Note of 2026-12-24, on this section and the one of 2026-12-20: the decisions in them stand.
Their paragraphs on what had landed, on what is pending and on the tests of a feature are the
state of their day, and no open item; some of the tests that they name are gone or have
another name. The manifests carry `pluginApi` 0.6 and their `durable` entries, `sqlfake` and
the fake of `sql` run on PostgreSQL, the embedded engine and the object store are built, and
the exits ran in CI. ADR-064 records how each part is built and what is open.

### `Spec.Durable`, `pluginApi` and the manifest's `durable` entries

Decision 4 and decision 29 above place `Spec.Durable` and the manifest's `durable`
entries at S3. ADR-064 decision 26 fixes their shape in group 1: `Spec.Durable` lands
in `sdk/plugin` with the minor of `pluginApi` from 0.4, with the schema and its
version, migrations, catalog and platform tables, `kv` and `blob` prefixes, job-kind
prefix with queue classes, secret scope, sidecar instances, `external` steps and a
definition-owned namespace; `plugingen` writes the declarations into the manifest's
`durable` entry as data, and the module table carries `Durable` for `boot` to serve
through `moduleTable` and `moduleSchemas`. ADR-048 decision 11's entry shape is fixed
by the group-1 addition to ADR-048. The addition to this ADR records the decision and
the current state of the group-1 line: `Spec.Durable` and `pluginApi` 0.5 are in
`sdk/plugin`, `sdk/def/durable/v0` declares the durable shape with its fake and suite,
and the manifest reader accepts in-process `durable` entries while still refusing
remote entries. Generated plugin and distribution manifests and their goldens still
carry `pluginApi` 0.4 and `durable: []` until the plugingen and golden regeneration
commit; that regeneration is not claimed as built here. Later on 2026-12-19 the
gate clauses for these entries landed in `boot/durable.go`, `boot/checks.go` and
`boot/gate.go` (ADR-048 addition of 2026-12-19).

### The layout of `sdk/def/sql/v0/driver`

Decision 7 above fixes the layout of a definition package. ADR-064 decision 22 adds
two directories to that layout: `driver/` under `sdk/def/sql/v0` for `sqlDriver`,
`migrationSql`, the statement generator and the migration applier, which is the one
definition package that imports pgx v5, and `internal/` under `sdk/def/tenants/v0`
for the unexported handle constructor. `deflint` reads both with the rules of a
definition package (the caller's context first, no side door; pgx as the one exception
for `driver/`), and `kernelcheck lines` counts each under its own cap; the line of
`sdk/def/sql/v0` skips `driver/` as it skips `fake/` and `conformance/`.

In this group-1 line the layout exists: `sdk/def/tenants/v0/internal` holds the opaque
handle constructor; `sdk/def/sql/v0/driver` holds the statement generator, the pgx
import, the `sqlDriver` and `migrationSql` keys with their definition agreement test,
and the migration applier core with its admission/RLS checks. `sql-postgres`,
`sql-platform`, the role bootstrap and the real PostgreSQL execution remain with
their later group-1 commits, as ADR-064 decisions 8, 22 and 27 state;
`sdk/testkit/sqlfake` now has its first slice (below).

### Decision 29 and the engines of `sqlfake`

Decision 29 above lists `sqlfake`, embedded PostgreSQL and testcontainers-go in
`sdk/testkit` at S3. ADR-064 decision 37 amends that list: the `sqlfake` engine takes
the DSN of `AIOPS_TEST_DSN` first, otherwise a throwaway PostgreSQL container started
by `aiopsctl` or the CI harness, otherwise the embedded PostgreSQL engine, which is
built in group 5 in `sdk/testkit/sqlfake` on an L7-licensed decompressor; no
test-container library and not the wrapper named by the licence record are linked.

Later on 2026-12-19 (docs-only update), the first slice of `sdk/testkit/sqlfake`
landed. `Open`/`New` select `AIOPS_TEST_DSN` first, then an injected container seam
(`WithContainer`), and fail with `ErrNoEngine` naming `AIOPS_TEST_DSN` when neither
is available; no container starter, test-container library or embedded engine is
built into the package. A bundle creates a throwaway database
`aiops_sqlfake_<16 hex>` through pgx, draws a role prefix `sf<12 hex>_`, and drops
the database on `Close`. `Bundle.Fake` is still the in-memory `sdk/def/sql/v0/fake`;
the engine-backed fake, row-level security, the embedded engine of group 5 and real
PostgreSQL execution remain pending. `sdk/testkit` now requires `sdk`, pgx v5 and
goleak under its closed require list in `Makefile`, CI and
`kernelcheck modfile sdk/testkit`, with the matching `sdk/testkit/go.sum`;
`sdk/go.sum` records the pgx test-dependency sums reached through testkit without
changing `sdk`'s closed require list.

### Decision 30 and the exit environments

Decision 30 above and its note of 2026-11-25 fix the clean machine of the S2a and S2b
exits. ADR-064 decision 36 departs from that text in group 1: because the exits
install into `dev` and `aiops-base` joins `dev` in group 1, the clean machines of
both exits also carry the database and object-store containers, the bootstrap file
and the key file, and start the kernel container on a store network with no route out
in place of the network-less kernel start. The S2a and S2b exit harnesses gain
throwaway stores for the same reason. This record names the departure. State on the
group-1 line: the container support (`internal/container` store action),
`tools/teststores`, and the shared exit harness `test/internal/exitenv/stores.go` have
landed; the harness starts the PostgreSQL store through that action on an internal
store network, writes the bootstrap, key and credential files into the references
directory, applies the bootstrap via `docker exec -i ... psql` in the harness, and
both the S2a and S2b kernels start with `KernelArgs` on that network with
`--refs-dir`. `launch` 0.7/suite 7 also adds the `Store` action to `Tools` (`NoTools`
returns `ErrNotCarried`). Later on 2026-12-19, `plugin start` attaches the kernel
container by `network connect` alone on Docker and rootless Podman with no detach and
cleanup disconnect on post-attach errors, and the builder image path takes DSN/Network
inputs with the network selection, refusal and DSN forwarding recorded in ADR-044's
addition of that date; the release and test distribution package lists record
`plugins/durable/internal/core`. Also on 2026-12-19, `Boot` starts the kernel container
on the store network on Docker and rootless Podman through `launch.BootRequest`'s
`Network`, `DSN` and `RefsDir` fields (ADR-047 and ADR-064 additions of that date):
an operator-named network is joined and left alone, an empty one creates and removes
the internal `aiops-kernel-<hash>` network with its name recorded in container label
`org.aiops.boot.network`, `--network none` and a relative or absent `RefsDir` are
refused before any pull, network creation or container run, the DSN is forwarded as `AIOPS_TEST_DSN`, and the
references directory is mounted read-only at its path and passed as `--refs-dir`;
authoring defaults `DSN`/`Network` from `AIOPS_TEST_DSN`/`AIOPS_TEST_NETWORK` and the
operations smoke of remote code passes them to the start and stop boots (fake-runtime
tests). Pending and not claimed: real-runtime validation and tests of the exits, of
`Boot` and of the builder DSN/network path; the bootstrap init-file in `StartStore`; a
stated key encoding; engine-backed `sqlfake`/RLS and real PostgreSQL execution; the
remaining `test-stores` job wiring beyond the Makefile targets and the CI job
`infra-suites`; image-path smoke with a runtime DSN in CI; a full `make check`,
archive or push; and SeaweedFS/object-store in group 4.

### The group boundaries

Group 1 adds `Spec.Durable`, the `driver/` and `tenants/v0/internal` layout, the
container support and the exit changes above. Group 2 adds the `durable: true` field
of `definition.yaml` with its `deflint` and `deftest` check and the assert of
`Drained()` (ADR-064 decision 6); group 5 builds the embedded engine of decision 37.
Decision 43 above stands as accepted: the generated two-tenant test keeps its skip
until S4a, and in group 1 only its skip reason changes to name both remaining needs,
the recording of a tenant in every fake and `tenant-trees` (ADR-064 decision 7).
Nothing in these additions records a later group as built.

## Additions of 2026-12-20 for S3 (group 1)

Status: dated additions of 2026-12-20 under the owner's delegation of 2026-12-05,
accepted before the S3 group-1 code merges (ADR-064 decision 2 and decision 51).
They record the group-1 plugin-check, T3, static-vet and coverage state and weaken
no accepted requirement.

### Plugin check: bundle rows, mounts and check 8

`plugins/sql-postgres`, `plugins/sql-platform` and `plugins/durable` now carry
their one-row `bundle.yaml`, all disabled, per decision 19 above; step 7 of
`plugin check` packs it, and a distribution composes its own row. Their external
test packages declare the mounts that step 5 reads (decision 32): `MountSql` on
the sql fake for `plugins/sql-postgres` and `plugins/sql-platform`,
`MountDurable` in `plugins/durable` (the leader with the sql, launch, composition
and tenants fakes), and `MountTenants` in `plugins/tenant-handle`. In check 8's
last-provider clause, `boot/gate.go` treats a disabled row of an installed
artifact bundle as a bundle placeholder and not as a profile disabling the
provider of a bound key; an enabled artifact row and any disabled row of the
profile itself still count and deny. `TestLastProviderIgnoresDisabledArtifactRows`
covers both cases.

### T3 boot and shipped-dev boot fixtures

`TestBootOfEachPluginsRow` in `cmd/aiopsctl/check_test.go` now includes
`sql-postgres`, `sql-platform`, `durable` and `tenant-handle` among its server
rows. It opens a throwaway `sqlfake` database from `AIOPS_TEST_DSN`, applies the
site bootstrap through `cmd/aiopsctl/smokeboot.ApplyBootstrap`, writes the four
credential references (`sql-runtime-dsn`, `sql-platform-dsn`,
`sql-migration-dsn`, `sql-role-admin-dsn`), patches the role prefixes and passes
`--refs-dir`. `TestBootsTheShippedDevProfile` in `cmd/aiops/main_test.go` does
the same for `dev`, now expecting the `aiops-base` rows `durable`,
`sql-platform`, `sql-postgres` and `tenant-handle` among its ACTIVE rows. Both
cases skip explicitly when `AIOPS_TEST_DSN` is unset locally; the CI `test` job
and `make check` start `test-stores` and export `AIOPS_TEST_DSN` from
`stores.env`, and `make plugin-check` fails on a skip. Real PostgreSQL DSN
execution and CI `plugin-check`/T3 with stores remain pending and are not claimed
as run.

### Static vet, limits and coverage

The plugin-vet package-level mutable-state rule now holds in the group-1 code:
package-level `regexp.MustCompile` variables became functions in `boot/checks.go`,
`boot/manifest.go`, `boot/durable.go`, `plugins/durable/internal/core`,
`plugins/sql-postgres/plugin.go` and `plugins/sql-platform/plugin.go`; the
`context.AfterFunc` workers of the `sql-postgres` listener and the `sql-platform`
advisory-lock lease became tracked `Act.Go` goroutines stopped by a done channel,
the caller context and the standard context; and the `durable` package-level
aliases and `ownDurable` value became functions under `pluginSpec`. The
plugin-smoke store and bootstrap package `cmd/aiopsctl/smokeboot` has its own
300-line cap (measured 229) in the Makefile, CI and
`tools/kernelcheck/caps_test.go`, excluded from the
`cmd/aiopsctl:internal/aiopsctl` 300-line budget; `internal/authoring/smoke.go`
keeps the wrappers and the builder/smoke path. The boot and loader branch tests
in `boot/coverage_g1_test.go` and `loader/origin_scope_test.go`, with the direct
durable-reader and manifest tests, cover the group-1 paths; the 100 per cent
statement-coverage gate stays on `sdk/kernel`, `boot` and `loader`. Pending and
not claimed: real PostgreSQL DSN execution and CI `plugin-check`/T3 with stores;
real-runtime validation and tests of the exits, `plugin start`, `Boot` and the
builder/image path; engine-backed `sqlfake`/RLS and `CatalogDigest` wiring; a
full `make check`, archive or push; and later groups.

### Store-backed suites in `infra-suites`

Later on 2026-12-20, `make infra-suites` (CI job `infra-suites`) runs the S3
group-1 store-backed suites on the test store DSN that `test-stores` exports:
`sdk/testkit/sqlfake` (`TestOpenOnDSN`, `TestProvisionSchemaOnDSN`),
`internal/authoring` `TestBoot`, `cmd/aiops` `TestBootsTheShippedDevProfile`,
`cmd/aiopsctl` `TestBootOfEachPluginsRow` and
`TestPluginCheckOnEveryPlugin/plugins/{durable,sql-postgres,sql-platform,tenant-handle}`,
`test/failure-matrix` with `MATRIX_STEP=S3`, beside `internal/container` and
`tools/teststores`. The target requires `AIOPS_TEST_DSN` and fails on a non-zero
test exit, a `--- SKIP` line or a missing PASS line, with cleanup of the started
stores under a trap; it passes no skip flag. Structural tests in
`tools/kernelcheck/cistores_test.go` hold the target and the CI job wiring
(`make test-stores` before `make infra-suites`, no service container, no skip).
The matcher for the test-job step of the failure matrix is read as a command by
`test/failure-matrix/select_test.go`, which checks both the Makefile and CI and
refuses a commented or out-of-place step. No real-runtime run of this target is
claimed; real PostgreSQL DSN execution and CI `plugin-check`/T3 with stores,
real-runtime validation of the exits, `plugin start`, `Boot` and the image path,
engine-backed `sqlfake`/RLS, a full `make check`, archive or push, and later
groups remain pending.

Later on 2026-12-20 (docs-only update), the T3 and shipped-dev fixtures and plugin
smoke now use role-specific bootstrap logins: `smokeboot.BootstrapDSN` derives
the runtime, platform, migration and role-admin DSNs, and the real-DSN bootstrap
cases (`TestBootstrapOnDSN`, `TestBootstrapTwoDBConnectIsolationOnDSN`,
`TestBootstrapRoleSwitchingOnDSN`) check the six principals, two-database CONNECT
isolation and SET-only role switching on a throwaway database; they skip
explicitly without `AIOPS_TEST_DSN` locally and run in `make infra-suites`
without allowing skips. Pending and not claimed: real PostgreSQL execution and
the CI run of these suites (not yet run locally), a full `make check` with stores,
provider conformance/T3 provider real suites, real-runtime validation of the
exits, `plugin start`, `Boot` and the image path, the engine-backed fake, and
archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `make infra-suites` additionally runs the
real-DSN provider suites `TestSQLPlatformOnDSN`, `TestDurableOnDSN`,
`TestDurableLeaderLockOnDSN` and `TestSQLPostgresOnDSN` with no-skip assertions
and a required `--- PASS` line each. They cover the sql-platform migration, role
transaction and lock paths, the durable leader's own schema/platform tables and
second-leader `sql.ErrLocked`, and the runtime login's role switching, `InTx`
and `SchemaVersion`; `tools/kernelcheck/cistores_test.go` holds the Makefile
wiring. Pending and not claimed: real PostgreSQL execution and the CI run of these suites (not yet run locally); a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

Later on 2026-12-20 (docs-only update), `pluginApi` rises from 0.5 to 0.6 for
the exported `sdk/plugin.DurableOf(kernel.Plugin) durable.Spec` and
`DurableModule(kernel.Plugin) (launch.Durable, error)`. `DurableModule` derives
the module-table `launch.Durable` from `Spec.Durable` (manifest entries,
schema `Catalog`, an `fs.FS` of the schema migrations named
`<0000 version>_<kind>.sql`, and the optional `Migrator`; zero for a plugin
`Define` did not make or with no durable namespace; invalid spec as error).
`dist.Module.Entry()` uses it when `Module.Durable` is zero, so the production
`aiops/durable` module exposes its schema entry, `Catalog` and `Migrations`
through `moduleTable`/`moduleSchemas`; an explicit `Module.Durable` wins.
Plugin manifests, `dist/distribution.yaml`, `serves.pluginApi` and
`tools/pluginapi/api.txt` move to 0.6 with refreshed attestation digests.
`plugins/sql-postgres` rewrites `Insert`/`Upsert` statements on non-platform
tenant tables to append `tenant_id` and the transaction handle's tenant as the
last parameter (platform tables take none; all execution and scanning paths use
the rewritten SQL), covered by `executor_test.go`; `TestSQLPostgresOnDSN`
exercises typed `sql.Exec` Insert/Get under a tenant handle on a real test-store
DSN and verifies the stored `tenant_id`. Pending and not claimed:
`sql-platform`'s `Tx` still lacks `Executor`/`moduleTable`; real PostgreSQL/CI
runs of these suites have not been run locally; a full `make check` with
stores; provider conformance/T3 provider real suites; real-runtime validation
of the exits, `plugin start`, `Boot` and the image path; the engine-backed
fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `platformSql` now implements
`sql.Executor` and injects `moduleTable`: `InTx` opens its transaction as the
caller's own plugin role in the caller's derived schema and `PlatformTx` as the
platform role, both with `SET LOCAL search_path` to that schema; the caller's
catalog, schema and role are resolved from the `moduleTable` entry and origin,
the declared catalog digest is verified, typed operations bind and scan their
declared structs, and `Lock` is unchanged. Rule 4 refuses writes on non-platform
tables with `sql.ErrTenantRequired`, while platform tables take no `tenant_id`;
missing catalog/entry/schema and mismatched descriptors return
`sql.ErrCatalog`, and absent rows map to `sql.ErrNotFound` or
`sql.ErrGuardNotHeld`. The durable leader creates its own plugin role
(`p_durable`) as the role-admin login, grants the runtime and platform logins
`SET`-only membership and grants the role schema/table/sequence privileges, and
`TestDurableOnDSN` asserts the role attributes, memberships and grants on a real
DSN (still skipped locally without `AIOPS_TEST_DSN`, run without skips in
`make infra-suites`). `aiops/sql-platform` is bound as a `moduleTable` consumer
in `dist/dist.yaml`, `test/dist/dist.yaml` and `test/release/dist.yaml`, with
regenerated distribution manifests. Pending and not claimed: only durable's own
plugin role is handled (other `moduleTable` consumers are not yet
mounted/declared); real PostgreSQL/CI runs of these suites have not been run
locally; a full `make check` with stores; provider conformance/T3 provider real
suites; real-runtime validation of the exits, `plugin start`, `Boot` and the
image path; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `plugins/durable` now declares its own
typed `sql.Catalog` for the `durable_schema` and `durable_namespace` platform
tables with upsert/get/update/delete/list operations (`OwnCatalog()`, and the
same catalog in `ownDurable().Schema.Catalog`) and persists registry mutations
through `platformSql`: at startup the leader takes the advisory lock, ensures
its own role and memberships, applies its own schema, grants its own tables
after the migration, loads existing registry rows into memory, and records its
`durable_schema` row via `platform.InTx` + `sql.Exec`; a nil/fake migration
transaction keeps the in-memory-only fallback. `Memory` gains a `Writer` hook
and non-persisting `LoadSchema`/`LoadNamespace` paths for the startup load, and
`platformSql`'s typed execution runs the durable upserts under the durable
role. The smokeboot durable tests provide the durable row's `ModuleInfo`
through `plugin.DurableModule(durable.Plugin)` so the real `platformSql`
executor can resolve the catalog. Pending and not claimed: real PostgreSQL CI
runs of these suites have not been run locally; a full `make check` with
stores; full leader reconciliation/declaration orchestration/hand-over;
provider conformance/T3 provider real suites; real-runtime validation of the
exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and
archive/review/push/PR.

Later on 2026-12-20 (docs-only update), the durable leader's startup order is
corrected so its own schema is applied before its role and grants: it takes the
advisory lock, applies its own schema, runs `ensureOwnRole` (role creation and
`SET`-only runtime/platform memberships only), records its own schema version
and catalog digest through `recordOwnVersion` (creating
`durable._aiops_schema_version` with `SELECT` for the durable role and writing
version 1 plus `OwnCatalog().Digest()`), grants schema/table/sequence
privileges in `grantOwnTables`, loads registry rows, then persists its own
`durable_schema` row. `plugins/durable/plugin_test.go` renames
`TestEnsureOwnRoleCreatesRoleAndGrantsSchema` to
`TestEnsureOwnRoleCreatesRoleAndMemberships` (one role transaction, no schema
grant transaction) and adds `TestRecordOwnVersionRecordsCatalogDigest` (one
durable version transaction and invalid-role refusal);
`cmd/aiopsctl/smokeboot/durable_test.go` additionally asserts the recorded
version 1 and catalog digest in `durable._aiops_schema_version`.
`plugins/sql-postgres/plugin.go` now reads the schema version in a transaction
after `SET LOCAL ROLE` to the caller plugin role so the `SET`-only runtime
login can read the version table, and `TestSQLPostgresOnDSN` mounts the
production `sqlpostgres.Plugin` instead of `PluginWithVersionSource`.
`cmd/aiopsctl/smokeboot/sqlplatform_test.go` creates and grants a
`durable_namespace` table for the caller plugin role and runs a typed
`sql.Exec` `upsert_namespace` through `Platform.InTx`, verifying the persisted
row before the `PlatformTx` platform-role check. Pending and not claimed: real
PostgreSQL CI runs of these suites have not been run locally; a full
`make check` with stores; full leader
reconciliation/declaration orchestration/hand-over; provider conformance/T3
provider real suites; real-runtime validation of the exits, `plugin start`,
`Boot` and the image path; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `TestSQLPostgresOnDSN` adds real-DSN
checks for the `sql-postgres` driver surfaces: connections from `driver.Pool`
run as the caller plugin role; `driver.Listen` receives a `NOTIFY` sent through
that caller-role pool; `driver.Maintain` switches `current_user` to the
maintenance role `m_testrow` after the test creates it and grants `SET`-only
runtime membership plus schema/table privileges; `driver.As` keeps
`current_user` on the caller plugin role; `sql.DB.InTx` works through the
production `sql` view; and a `sql.DB.InTx` without a tenant handle reads zero
rows, so typed `Get` returns `sql.ErrNotFound` (rule 4 tenant fence). Pending
and not claimed: real PostgreSQL CI runs of these suites have not been run
locally; a full `make check` with stores; full leader
reconciliation/declaration orchestration/hand-over; provider conformance/T3
provider real suites; real-runtime validation of the exits, `plugin start`,
`Boot` and the image path; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `sql-postgres` now watches the schema
version channel. `plugins/sql-postgres/plugin.go`'s `applyRow` starts a tracked
worker (`c.Go("sql-postgres version listener", ...)`) running `watchVersions`,
which lazily obtains the runtime pool, `LISTEN`s on
`driver.VersionChannel` (`aiops_schema_version`), and on each notification on
that channel calls `notifyVersionChange` to invoke
`availabilityRecheck.Recheck` for `sql.Key` and `driver.DriverKey`. Pool
creation, connection acquisition and `LISTEN` failures wait `waitBackoff`'s
one-second timer and retry without failing the row's fiber; a broken
notification stream releases the connection, backs off and re-listens, and
context cancellation ends the worker quietly. `TestSQLPostgresOnDSN` now sets
`launchfake`'s `AvailabilityRecheckFn` to record rechecked key names, and
periodically sends `pg_notify('aiops_schema_version', 'testrow')` through the
caller-role pool until both `sql` and `sqlDriver` are rechecked on a
five-second deadline. The suite still skips locally without `AIOPS_TEST_DSN`
and runs without skips in `make infra-suites`. Pending and not claimed: real
PostgreSQL CI runs of these suites have not been run locally; a full
`make check` with stores; full leader reconciliation/declaration
orchestration/hand-over; provider conformance/T3 provider real suites;
real-runtime validation of the exits, `plugin start`, `Boot` and the image
path; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `TestSQLPlatformOnDSN` runs a migration `RESET ROLE; CREATE ROLE evil_should_not_exist LOGIN` through `migration.MigrationTx` and shared `driver.ApplyMigrations`, asserting the shared `CheckMigrationSQL` refusal surfaces as errors from both the apply and transaction, the migration transaction rolls back, and `pg_roles` has no `evil_should_not_exist`; and `TestSQLPostgresOnDSN` creates the maintenance role `m_testrow` before migration (granting `SET`-only runtime membership), passes `MaintenanceRole: maintRole` in `SchemaSpec`, asserts a typed `Get` under `sql.DB.InTx` for tenant `other` returns `sql.ErrNotFound` for the `acme` row, and asserts `driver.Maintain` sees `current_user` `m_testrow` with row count 1 in `testrow.entries`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), the shipped-profile goldens and the plugingen fixture follow the `pluginApi` 0.6 bump: `cmd/aiopsctl/testdata/cli/cli.dump.golden` and `cmd/aiopsctl/testdata/dev/dev.dump.golden` refresh the built-in release record digest in their `distribution` line from `sha256:6c3a500370826a85a9107b062fb200140bbb0792c338cad6330dbe7bac2e1bdd` to `sha256:13767ac7bfbf9b788979b939779bdecc649072ebf40e18680f41c967e2309e75`, and `internal/plugingen/testdata/echo/plugin.yaml` moves `requires.pluginApi` from `"0.5"` to `"0.6"`. The root short race suite was run and only those two failures appeared (the shipped-profile golden dumps and the plugingen echo fixture); both were fixed and reverified with targeted tests, and the full race suite was not rerun. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` keeps the `Memory` created by `mem := durable.NewMemory()` and passes it to `durable.NewWithMemory(mem)` rather than constructing it inline, so the Writer hook installed by the durable leader persists registry changes through `platformSql`; `mem.RecordNamespace(durable.ID, "scope", "tenant", sd.KindKV, "name")` records a namespace through that hook, and the test asserts on the bootstrap DSN that the `durable.durable_namespace` row for `scope = 'scope'`, `tenant = 'tenant'`, `kind = 'kv'`, `name = 'name'` and `plugin_id = durable.ID` has `state` `active`, beside the existing schema version/catalog digest assertion. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now also purges the recorded namespace through `mem.PurgeNamespaces("scope", "tenant")` and asserts that exactly one namespace was removed (`len(removed) == 1`), then queries the bootstrap DSN with `SELECT count(*) FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant'` and asserts the count is 0. `PurgeNamespaces` deletes the matching in-memory namespace entries and calls the `Writer`'s `DeleteNamespace` for each removed namespace, which persists the delete through `platformSql`; the zero row count on the DSN proves the `DeleteNamespace` write reached PostgreSQL. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now disposes the first durable leader (`df.Dispose(ctx)`) and awaits the disposer (`df.Await(ctx)`), then mounts a second leader on the same bootstrapped database in a fresh kernel after re-mounting the `sql-platform` row, passing a fresh `mem2 := durable.NewMemory()` to `durable.NewWithMemory(mem2)`. It asserts `mem2.SchemaVersion(durable.ID) == 1` and `len(mem2.Namespaces("scope", "tenant")) == 1`, showing that the schema version and the namespace recorded by the first leader were reloaded from `durable_schema` and `durable_namespace` rather than retained in memory. It then purges the namespace through the second leader's `Memory` (`mem2.PurgeNamespaces("scope", "tenant")`), asserts that exactly one namespace was removed (`len(removed) == 1`), and queries the bootstrap DSN with `SELECT count(*) FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant'` asserting the count is 0, so the delete persisted through the second leader's `Writer` and `platformSql`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now, after mounting the second durable leader on the bootstrapped database and asserting the reloaded registry, calls `mem2.Detach(durable.ID)` through that second leader's `Memory` and queries the bootstrap DSN with `SELECT detached FROM durable.durable_schema WHERE plugin_id = $1`, asserting `detached` is true; it then calls `mem2.Attach(durable.ID, 1)` and repeats the query, asserting `detached` is false. `Detach` marks the matching schema record detached in memory and calls the `Writer`'s `SaveSchema` for each changed schema (`upsert_schema` through `platformSql`), persisting `durable_schema.detached = true`; `Attach` records schema version 1 for the plugin through `RecordSchema`, which clears the detached flag and persists it through the same `Writer` (`upsert_schema`), leaving `durable_schema.detached = false`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also attempts a typed write as the platform role inside `platform.PlatformTx`: the callback runs `sql.Exec` of `sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"})` with `durable.NamespaceRow{Scope: "s2", Tenant: "t2", Kind: "kv", Name: "n2", PluginID: "aiops/test", State: "active"}`, captures the result in `platformWriteErr` and returns nil so the transaction itself succeeds, and the test then asserts `platformWriteErr != nil` (failing with "platform role executed a write; it must have no grants at S3" if the write succeeded). This exercises the decision 23 S3 posture that the platform role holds no grant and no policy admits it. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also runs a `CREATE ROLE evil_role_ddl LOGIN` migration (raw role DDL without `RESET ROLE`) in schema `kv_bad2` through `migration.MigrationTx` and the shared `driver.ApplyMigrations` applier (`driver.PGXSession(tx)`, `driver.SchemaSpec{Name: "kv_bad2", Role: rateRole}`, `driver.ApplyOptions{}`), asserting that both the apply call and the transaction return a non-nil error and then querying `pg_roles` to assert `evil_role_ddl` was not created. The shared `CheckMigrationSQL` refuses role DDL on its own, the migration transaction rolls back, and no role is created; the existing `RESET ROLE; CREATE ROLE evil_should_not_exist LOGIN` refusal assertion remains. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now adds `sql.Upsert[pgEntry, pgEntry]("upsert_entry", "entries", []string{"id"})` to its test catalog (beside `insert_entry` and `get_entry`), upserts the row under tenant `acme` with `pgEntry{ID: "a", Name: "n2"}` after the initial insert, and asserts the typed `Get` returns `n2` while the stored row's `tenant_id` is `acme`. The no-handle read returning `sql.ErrNotFound` and the `sql.DB.InTx` under tenant `other` returning `sql.ErrNotFound` for the `acme` row remain untouched, as does the maintenance-role count of one row. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR.

Later on 2026-12-20 (docs-only update), `sdk/testkit/sqlfake/sqlfake_test.go`'s `TestTwoInstancesOnOneServerOnDSN` now runs both `ProvisionSchema` calls concurrently: after opening two `Bundle`s (`a`, `b`) on one server, it launches a goroutine per bundle that calls `x.ProvisionSchema(ctx, SchemaRequest{Name: "kv_postgres", Maintenance: true, Migrations: ms})` (a version-1 expand migration creating `entries (tenant_id text NOT NULL, id text PRIMARY KEY)`) and sends the error to a buffered `errs := make(chan error, 2)` channel; the test then receives both errors and fails on any non-nil error with "ProvisionSchema concurrently: %v". The test still asserts that `a.Database != b.Database` and `a.RolePrefix != b.RolePrefix`, closes `a`, connects to `b.DSN`, and asserts `SELECT count(*) FROM kv_postgres.entries` is 0, showing that closing one instance leaves the other usable. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the durable package status doc and purge/reconciler assertions stay in the existing slices: `sdk/def/durable/v0/doc.go` replaces its stale deferred-work TODO with the current package status: the provider slices implement the durable leader, its own schema and version table through `migrationSql`, reconciler dispatch with `tenantMint` handles, and the registry through `platformSql`; the fake records `Declare`/`Purge` and applied versions in memory; full mounted-row reconciliation and generation hand-over remain open beyond the first slice. `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` mounts a `test/durable-purge` consumer (`Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)}`) on the reloaded second leader in `root2` and calls `purge.Purge("scope", "tenant")`, asserting that the error matches `sd.ErrNoReconciler` and names `kv`, before checking that the reloaded registry still holds schema version 1 and one namespace for `scope`/`tenant` (no memory namespace delete happened). `plugins/durable/plugin_test.go`'s `TestPurgeReconcilerGetsMintedHandleAndDeclareChecksProvides` mounts a consumer of `sd.Key`, declares a `kv` reconciler that checks `tenants.FromContext(ctx)` yields a non-empty handle and receives operation `purge` and scope `scope`, calls `Purge("scope", "tenant-a")`, and asserts the reconciler's handle tenant is `tenant-a`; it then overrides `launchfake`'s `TableFn` so the registrant provides only `blob` and asserts `Declare(caller, sd.KindKV, rec)` returns `core.ErrKindNotProvided`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the sql-postgres availability withholding test stays in the existing slices: `plugins/sql-postgres/plugin_test.go`'s `TestAvailableWithholdsUntilVersionNotified` mounts the sql-postgres provider through `PluginWithVersionSource` returning applied schema version 1 while the launch-fake module table declares a consumer schema of version 2, mounts that consumer with `kernel.Need(sql.Key), kernel.Need(driver.DriverKey)`, and asserts it stays `kernel.Pending`; it then raises the version source to 2 and calls `root.Notify(ctx, sql.Key, driver.DriverKey)`, polling up to two seconds until the consumer is `kernel.Active` and its `Apply` has run (`applied` true). Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` adds `pgGuard` (`id` string, `amount` int64) and a `guard_entry` catalog operation `sql.GuardedUpdate[pgGuard, pgEntry]("guard_entry", "entries", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"})` beside `insert_entry`, `upsert_entry` and `get_entry`, and its `entries` migration gains `amount integer NOT NULL DEFAULT 0` and `limit_amount integer NOT NULL DEFAULT 4`. Under tenant `acme` inside `driver.InTx`, after the insert, upsert and get, a guarded update with `pgGuard{ID: "a", Amount: 2}` adds 2 to the default 0 and succeeds; a second guarded update with `Amount: 3` would raise the column to 5 above `limit_amount`, returns an error matching `sql.ErrGuardNotHeld`, and a direct `SELECT amount FROM testrow.entries WHERE id = 'a'` asserts the amount is still 2. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), `sql-postgres` sets `search_path` to the derived caller schema in transactions, `As` and the participant pool: `plugins/sql-postgres/plugin.go`'s `runPgx` gains a `schema` argument and, after `SET LOCAL ROLE` (when a role is given) and before `setTenant`, executes `SET LOCAL search_path = quoteIdent(schema)` when `schema != ""`, rolling the transaction back on error. `dbView.InTx`, `driverView.InTx` and `driverView.Maintain` resolve the caller through `scopeOf`, derive `schema := DerivedName(info.ID)` (returning `sql-postgres: participant has no module-table entry` when absent) and pass it to `runPgx` (`Maintain` keeps the empty tenant). `driverView.As` performs the same `scopeOf`/`DerivedName` lookup and, after `execSetRole` to the caller plugin role, runs `SET LOCAL search_path = quoteIdent(schema)` on the transaction before calling `fn`. `driverView.Pool` derives the quoted caller schema and, in `cfg.AfterConnect`, executes `SET ROLE` followed by `SET search_path = qs` (returning an error if either fails), so pooled participant connections resolve unqualified tables in the caller schema. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now queries `SELECT count(*) FROM entries` through `driver.Pool` and asserts the count is 1, covering pool `search_path` resolution beside the existing `current_user` assertion. `plugins/sql-postgres/plugin.go` is 1100 lines (at the 1100-line cap). The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), durable role creation and membership grants use separate role transactions: `plugins/durable/plugin.go`'s `ensureOwnRole` now creates the durable plugin role in one `RoleTx` and grants the runtime and platform logins `SET`-only membership in the role in a second `RoleTx`: after the first role transaction commits, `roleIdentForGrant` validates the role name (non-empty and at most 63 bytes) and returns the sanitized `pgx.Identifier`, and the second role transaction executes `GRANT <role> TO <runtimeLogin> WITH INHERIT FALSE, SET TRUE, ADMIN FALSE` and the same for `<platformLogin>`, so the role-admin login's implicit `ADMIN` membership in the role it created is committed before the `GRANT` runs (decision 23). `plugins/durable/plugin_test.go`'s `TestEnsureOwnRoleCreatesRoleAndMemberships` now expects `fm.roleTx == 2` (was 1) with no schema transaction, and the invalid-prefix refusal assertion stays. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), platform advisory lock contention and reuse after release are asserted on the sql-platform DSN: `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now holds the platform advisory lock with key 4242 through `platform.Lock(ctx, 4242)`; while that lease is held, a second `platform.Lock(ctx, 4242)` returns an error matching `sql.ErrLocked`; after `lease.Release(ctx)`, a fresh `platform.Lock(ctx, 4242)` succeeds and its lease is released again with `lease.Release(ctx)`, asserting that the key is reusable after release. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), sql-postgres withholds the sql key when the version source errors until notified: `plugins/sql-postgres/plugin_test.go`'s `TestAvailableWithholdsOnVersionSourceError` mounts the sql-postgres provider through `PluginWithVersionSource` whose version source returns an error (`version table unavailable`) while an `atomic.Bool` flag is set, mounts a consumer (`test/error-wait-consumer`) with `kernel.Need(sql.Key)`, and asserts the consumer stays `kernel.Pending`; it then clears the flag, calls `root.Notify(ctx, sql.Key)`, and polls up to two seconds until the consumer is `kernel.Active`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), sql-postgres List and Count operations are asserted on the DSN: `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now declares `pgListIn` (a `Name` field mapped to `sql:"name"`) and adds two operations to the catalog: `list_entries`, a `sql.List[pgListIn, pgEntry]` over `entries` with a `name` equality filter, order by `id` and limit 10; and `count_entries`, a `sql.Count[pgListIn]` over `entries` with the same `name` equality filter. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the existing insert/upsert/get/guarded-update assertions, it calls `sql.ExecList` with `list_entries` filtered by `Name: "n2"` and asserts `len(rows) == 1` with `rows[0].ID == "a"`, then calls `sql.Exec` with `count_entries` filtered by `Name: "n2"` and asserts the count is 1. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), sql-postgres Update operation is asserted on the DSN: `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now declares `pgUpdate` (`ID` and `Name`, mapped to `sql:"id"` and `sql:"name"`) and adds `update_entry`, a `sql.Update[pgUpdate, pgEntry]("update_entry", "entries", []string{"id"}, []string{"name"})` over `entries` keyed by `id` and setting `name`, to the catalog. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the List and Count assertions, it calls `sql.Exec` with that operation and `pgUpdate{ID: "a", Name: "n3"}` and asserts the returned entry has `Name == "n3"`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), sql-postgres Delete operation is asserted on the DSN: `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` adds `sql.Delete[pgKey, pgEntry]("delete_entry", "entries", []string{"id"})` to the catalog beside the existing operations. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the Update assertion, it inserts a second row `b` with name `m` through `insert_entry`, executes `delete_entry` for `pgKey{ID: "b"}` and asserts the returned entry has `Name == "m"`, then calls `get_entry` for row `b` and asserts `errors.Is(err, sql.ErrNotFound)`. Row `a` remains, so the subsequent `driver.Pool` `search_path` count and `driver.Maintain` row count assertions still expect 1. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), durable `Declare` refuses invalid arguments with `sd.ErrSpec`: `plugins/durable/plugin_test.go`'s `TestDeclareRefusesInvalidArguments` mounts a `test/durable-declare-consumer` plugin injecting `kernel.Need(sd.Key)`, captures the exposed `sd.Durable` view and its caller `*kernel.Context`, and calls `Declare` with a nil context, an unknown kind (`sd.Kind("bogus")`) and a nil reconciler; each call must return an error matching `sd.ErrSpec`. In `plugins/durable/plugin.go`, `activation.Declare` wraps `sd.ErrSpec` for these three argument refusals before it looks up the caller's module-table entry and provided keys. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), successful durable purge dispatch is asserted on the DSN: `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now lists `"kv"` in `durableTableFn`'s `Provides` (`durable`, `durablePurge`, `kv`). On the reloaded leader `root2`, after the first purge call reports `sd.ErrNoReconciler` naming `kv`, a `test/durable-declare` consumer injecting `kernel.Need(sd.Key)` captures the exposed `sd.Durable` key and its caller `*kernel.Context` and calls `Declare(declareCtx, sd.KindKV, reconciler)`. `purge.Purge("scope", "tenant")` then succeeds; the reconciler asserts the minted tenant handle from `tenants.FromContext(c)` has tenant `tenant` and operation `sd.OpPurge`, and captures the scope argument `scope`. After the purge, `mem2.Namespaces("scope", "tenant")` is empty and the `durable.durable_namespace` row count for that scope and tenant queried through the writer connection is 0. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

Later on 2026-12-20 (docs-only update), real-PostgreSQL execution paths are repaired: `sdk/def/sql/v0/driver/session.go`'s `AppliedVersion` now checks `SELECT to_regclass($1) IS NOT NULL` for `schema` + "." + `VersionTable` before reading the version row and returns 0, "", false, nil when the table is absent, so a missing version table no longer aborts the PostgreSQL transaction; `sdk/def/sql/v0/driver/migrate.go` changes `TenantExpression` to `(tenant_id = current_setting('aiops.tenant'::text, true))`, matching the outer parentheses of `pg_get_expr` (and `migrate_test.go` checks the new SQL); `sdk/testkit/sqlfake/sqlfake.go`'s `ProvisionSchema` runs `CREATE SCHEMA IF NOT EXISTS <schema>; SET LOCAL search_path = <schema>` in the provisioning transaction so unqualified migration DDL lands in the caller schema; `plugins/sql-postgres/plugin.go`'s `runPgx` sets the transaction's tenant handle from `tenants.FromContext(ctx)` (beside the caller-schema `SET LOCAL search_path` in `runPgx`, and the caller-schema `search_path` in `As`, `Pool` and `Maintain`), so `Tx.Tenant()` is populated on real transactions; `plugins/sql-platform/plugin.go`'s lease `Release` checks `pg_advisory_unlock($1)` and drops the connection (hijacked and closed) on a failed or refused unlock, on context cancellation, on an inactive activation or on a cancelled watch, instead of returning a stale session lock to the pool; `plugins/durable/internal/core/memory.go`'s `Attach` derives the schema name and clears the existing record's `Detached` flag under the lock before `RecordSchema`; and the test fixtures are corrected: `cmd/aiopsctl/smokeboot/bootstrap_test.go` scans `rolconfig` as `[]string` and expects the platform login's membership in the platform role to be set-only (and refuses membership of the migration owner), `sqlplatform_test.go` expects the platform role's write to fail with a permission error and uses no `PlatformTables` for the rate schema, `sqlpostgres_test.go` uses module id `aiops/testrow`, expects `driver.Pool` to see 0 rows under forced RLS without a tenant, and drops `PlatformTables`, and `bootstrap_test.go`/`sqlplatform_test.go`/`sqlpostgres_test.go` match the real bootstrap roles and tenant handle. `cmd/aiopsctl/smokeboot/smokeboot.go`, `cmd/aiopsctl/check_test.go`, `cmd/aiops/main_test.go` and `test/internal/exitenv/stores.go` now write the DSN credential refs without a trailing newline, because a config file reference returns the file bytes verbatim and the trailing newline made the DSN invalid for plugin smoke, T3 boot and the shipped-dev boot. Pending and not claimed: a full `make check` with stores/CI (the real-PostgreSQL runs below were local and manual, not CI); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; the container store's internal-network publish compatibility (`tools/teststores` still fails on this host's Docker 29.10.2); provider conformance/T3 provider real suites; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

Later on 2026-12-20 (docs-only update), Validation was actually run on 2026-12-20 against a manually started throwaway PostgreSQL 16.15 container through the existing Docker daemon (unique container label and name, loopback with an explicit port, cleanup trap; `make container-runtime` was not used): all smokeboot DSN tests passed, `sdk/testkit/sqlfake` passed in full, `cmd/aiops`'s `TestBootsTheShippedDevProfile` passed, `internal/authoring`'s `TestBoot` passed, `cmd/aiopsctl`'s `TestBootOfEachPluginsRow` passed, plugin check passed for the four plugins (`durable`, `sql-postgres`, `sql-platform`, `tenant-handle`), and `make infra-suites` returned 0 including the failure-matrix S3 steps. `tools/teststores` itself still fails on this host's Docker 29.10.2: publishing a port on an `--internal` network yields no HostPort, and an explicit host port did not help; the manual container on the default bridge was used instead. The store action is not claimed fixed, and internal-network port-publish compatibility remains pending. Pending and not claimed: a full `make check` with stores/CI (the real-PostgreSQL runs below were local and manual, not CI); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; the container store's internal-network publish compatibility (`tools/teststores` still fails on this host's Docker 29.10.2); provider conformance/T3 provider real suites; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

Later on 2026-12-20 (docs-only update), `Memory.Attach` clearing the detached mark is covered by a durable test: `plugins/durable/plugin_test.go`'s `TestMemoryAttachClearsDetached` records schema version 1 for `acme/one` through `NewMemory`, calls `Detach("acme/one")` and asserts `Detached("acme/one")` is true, then calls `Attach("acme/one", 1)` and asserts `Detached("acme/one")` is false while `SchemaVersion("acme/one")` remains 1. The test adds coverage only; no production code changes (the `Memory.Attach` detached-flag fix was recorded earlier). Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

Later on 2026-12-20 (docs-only update), the version wait on the real sql-postgres DSN is covered when the declared schema is ahead of the applied version: `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` declares the schema version through an `atomic.Int64` initialized to 1, raises it to 2, mounts a `test/real-wait-consumer` plugin injecting `kernel.Need(sql.Key)`, and asserts the consumer stays `kernel.Pending` while the declared version 2 is ahead of the applied version 1 (the real `queryVersion` path); it then restores the declared version to 1, calls `root.Notify(ctx, sql.Key)`, and polls up to five seconds until the consumer is `kernel.Active` and its `Apply` has run. The version-wait addition was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

Later on 2026-12-20 (docs-only update), `00632eba` aligns the enforced caps in `Makefile`, `.github/workflows/ci.yml` and `tools/kernelcheck/caps_test.go` with ADR-064 decision 54's provisional group-1 caps for the new group-1 packages: `sdk/def/sql/v0` 800 (skipping `driver`, `fake` and `conformance`; measured 675), `sdk/def/sql/v0/driver` 1500 (measured 1097), `sdk/def/sql/v0/fake` 800 (measured 269) and `sdk/def/sql/v0/conformance` 1500 (measured 293), raised from the earlier 700/1100/300/600 decision 22 values; `plugins/sql-postgres` 2500 (measured 1100); `plugins/sql-platform` 1000 (measured 795); `sdk/def/durable/v0` 500 (measured 369), `sdk/def/durable/v0/fake` 500 (measured 143) and `sdk/def/durable/v0/conformance` 1000 (measured 177); and `plugins/durable` with `plugins/durable/internal/core` 2500 counted together under the `internal` flag (measured 1330: 644 in the plugin plus 686 across the internal core package), the Makefile/CI/caps-list form of decision 54's `plugins/durable` row. These are provisional caps for S3 group-1 packages only. Existing packages outside the group-1 new packages still keep their lower S2b exit caps (stricter) pending the S3 exit/owner decision; no S2b exit cap is changed or settled here, and `sdk/testkit/sqlfake` keeps its existing 300-line cap. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or runtime pass is claimed.

Later on 2026-12-20 (docs-only update), `TestMemoryAttachClearsDetached` was corrected to use the derived schema name: The earlier note about `TestMemoryAttachClearsDetached` was inaccurate: the earlier test recorded schema version 1 for `acme/one` with schema name `one`, but `DeriveName("acme/one")` is `acme__one`, so `RecordSchema`/`Detach` keyed the record under `one` while `Attach` derived `acme__one`, leaving a stale detached record and making map iteration flaky; the plugingen full run caught it. `6b40e19f` fixes the test to use `aiops/one`, whose derived name is `one`: it records schema name `one` for `aiops/one`, detaches and asserts `Detached("aiops/one")` is true, calls `Attach("aiops/one", 1)`, and asserts `Detached("aiops/one")` is false and `SchemaVersion("aiops/one")` is 1; it also drops the now-unused `mustName` helper from `plugins/durable/internal/core/memory.go`. The test passed 5 times with `-race`; plugingen returned 0 (45 plugins, 2 distributions). Static checks passed: the five kernelcheck modfile checks (`sdk/kernel`, `sdk`, `sdk/testkit`, `sdk/remote`, `sdk/remotehost`), pluginapi, imports, pluginvet and plugingen. The earlier dated note above is preserved as recorded. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the sql-platform smokeboot test covers a real-DSN migration upgrade to version 2; it touches no S2a exit: `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now re-applies the `kv_rate` schema with an expanded migration set in a second `migration.MigrationTx` through the shared `driver.ApplyMigrations` applier (`driver.PGXSession(tx)`, `driver.SchemaSpec{Name: "kv_rate", Role: rateRole}`): migration v1 (`0001_expand_init.sql`, `CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);`) and v2 (`0002_expand_label.sql`, `ALTER TABLE entries ADD COLUMN label text;`), with `driver.ApplyOptions{CatalogDigest: digest2}` where `digest2` is 64 `b` characters (the first apply recorded v1 with 64 `a` characters). It asserts `kv_rate._aiops_schema_version` (`id = 1`) now holds `version` 2 and `catalog_digest` `digest2`, that the `entries` table has a live (not dropped) `label` column (`pg_attribute`/`pg_class`/`pg_namespace`), and that forced RLS is retained on `entries` (`relrowsecurity` and `relforcerowsecurity` both true). The migration-upgrade addition (commit `6a96dc8d`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the sql-platform smokeboot test covers real-DSN advisory lease cancellation and an active watcher drop; it touches no S2a exit: `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also covers advisory lease cancellation and an active watcher drop across two keys after the existing lock/unlock checks on key 4242. On key 4243 it acquires `platform.Lock(cancelCtx, 4243)` with a cancelable context, cancels that context, calls `canceledLease.Release(cancelCtx)` and asserts `errors.Is(err, context.Canceled)` (the canceled-release path drops the connection, releasing the session advisory lock, and returns the context error), then acquires `platform.Lock(ctx, 4243)` to confirm the key is free. On key 4244 it acquires `platform.Lock(watchCtx, 4244)` with a second cancelable context, cancels `watchCtx`, and polls `platform.Lock(ctx, 4244)` every 10ms for up to 5s until the lease watcher drops the connection and the key becomes free, accepting only `sql.ErrLocked` while waiting; it then releases the watched lease tolerating `kernel.ErrInactive` (the watcher may already have dropped it), and releases the key-4243 lease and the key-4244 `afterWatch` lease expecting nil so the released leases are cleaned up. The lease-cancellation and active-watcher-drop addition (commit `5568fea8`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), local validation of the full plugin check, builder served modules, coverage and operations race passed; it changes no S2a exit build: On 2026-12-20, local validation was run manually (not CI) against a manually started throwaway PostgreSQL 16.15 container and the Python environment: the full `TestPluginCheckOnEveryPlugin` passed for all plugins and examples, including `plugins/durable`, `plugins/sql-postgres`, `plugins/sql-platform` and `plugins/tenant-handle`, with the `plugins/operations` case taking 723 s; `internal/builder`'s `TestServedGoMod` and `TestServedModuleFiles` passed; the `tools/kernelcheck` coverage checks reported 100.0% statement coverage for `sdk/kernel`, `boot` and `loader`; and the race run of `plugins/operations/internal/operations` passed with rc=0 in 651 s. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), latest static validation evidence recorded; it changes no S2a exit build: On 2026-12-20, local static validation was run manually (not CI): `go run ./tools/adaptergen .` returned rc=0; `gofmt -l .` printed nothing; `go build ./...` and `go vet ./...` returned rc=0; `go run ./tools/kernelcheck lines . 100 <top-level dirs>` reported 15/100; and the earlier static checks passed: modfile, imports, pluginvet, pluginapi, deflint, plugingen, register, coverage (100%), testctor, seam and vocab. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), full `make check-steps` validation recorded; it changes no S2a exit build: On 2026-12-20, local validation was run manually (not CI) at `dca05642` against a manually started throwaway PostgreSQL 16.15 container on the default bridge with loopback and the Python environment: the entire body of `make check` (`make check-steps` — gofmt/build/vet, root short race with the real DSN, `plugins/operations/internal/operations` race, all five SDK modules, the static caps/modfile/imports/pluginvet/deflint/plugingen/adaptergen/kernelcheck/coverage checks, full plugin-check over all plugins, T3 boot, the failure matrix and expectfail) passed with rc=0; 159 packages reported ok and no FAIL; the operations plugin check took 722.88 s and the failure-matrix took 29.83 s; the worktree was clean. The `make check` wrapper itself still calls `tools/teststores`, which currently fails on this host's Docker 29.10.2 because publishing a port on an `--internal` network yields no HostPort; the manual default-bridge loopback store was used instead, and the tail log shows `MATRIX_STEP=S2b` as the default step even though `infra-suites` ran the S3 cells and they passed. The wrapper and `tools/teststores` are not claimed fixed, and no CI run is claimed. Pending and not claimed: the container store's internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI wiring/jobs (the `make check` wrapper with stores and CI runs). This is a docs-only commit; no code change is made.

Later on 2026-12-20 (docs-only update), the sql-postgres real-DSN `InTx` commit and rollback callback and rollback visibility assertions touch no S2a exit: `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now asserts on a real DSN that a successful `driver.InTx` calls `AfterCommit` and not `OnRollback`; that a failing `driver.InTx` returns the callback's error (`errors.Is`), calls `OnRollback` and not `AfterCommit`; and that a row (`rollback-row`) inserted inside that rolled-back transaction is not visible to a typed `Get` in a later transaction, which returns `sql.ErrNotFound`. The callback-and-rollback addition (commit `b24d45d1`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI runs/wiring. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the sql-platform real-DSN `InTx` commit and rollback callback and rollback visibility assertions touch no S2a exit build: `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now asserts on a real DSN that a successful `platform.InTx` calls `AfterCommit` and not `OnRollback`; that a failing `platform.InTx` returns the callback's error (`errors.Is`), calls `OnRollback` and not `AfterCommit`; and that a `durable_namespace` row (`scope = 's3'`, `tenant = 't3'`, written through `sql.Exec`/`sql.Upsert` inside that rolled-back transaction) is absent afterwards: `SELECT count(*) FROM durable.durable_namespace WHERE scope = 's3' AND tenant = 't3'` returns 0. The callback-and-rollback addition (commit `57dbd82c`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI runs/wiring. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), in-memory sql fake serves all four SQL keys and the durable leader reconciliation API recon assessment do not change any S2a exit build: Commit `5813d21f` makes `sdk/def/sql/v0/fake` declare and provide all four SQL keys — `sql` (`sql.Key`), `platformSql` (`sql.PlatformKey`), `sqlDriver` (`driver.DriverKey`) and `migrationSql` (`driver.MigrationKey`) — using `ProvideFor` with the caller context for the first three. It adds an in-memory `driverView`: `Pgx` returns nil for a fake transaction, `As`/`InTx`/`Maintain` run in memory, and `Pool`/`Listen` return a clean error stating they require an engine-backed fake; the new `fourkeys_test.go` (`TestFakeProvidesAllFourKeys`) checks all four keys resolve to non-nil values and exercises `InTx`, `As`, `Pgx == nil`, `Maintain`, `Pool` failing and `RoleTx`. Local validation passed: `sdk/def/sql/v0/...` tests with `-race`, `sqlfake`, `durable` and `sql-probe`; `deflint`, `register`, `imports`, `pluginvet` and `plugingen`; and `gitleaks` was clean. Partial: `sqlfake`'s `Bundle` still returns an in-memory fake; a full engine-backed fake remains open because roughly 892 non-test lines would exceed the fake cap of 800 and `sqlfake` is already at its 300-line cap, so it needs an ADR cap/design decision. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the durable leader reconciliation API recon assessment (no commit) touches no S2a exit build: A recon assessment of the durable leader reconciliation API was carried out with no code commit: `composition.Row` lacks `kernel.Entry` and `Origin`; the composition module table/schema lookups (`moduleTable`/`moduleSchemas.Lookup`) require `(entry, origin)`; the kernel exposes no fiber entry read; the loader holds no row context; and the pull-only `composition.Reader` has no trigger. The options are adding `Row.Entry` and `Row.Origin` plus a kernel fiber entry read, loader fill and a reconcile trigger (composition minor 0.3 / suite 3), or a weaker `LookupByID` that needs an ADR note. Durable leader reconciliation/hand-over remains open pending this API decision. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

Later on 2026-12-20 (docs-only update), the S3 provisional caps raise and the missing cap lines touch no S2a exit build: Commit `0e467cea` raises the enforced caps in `Makefile`, `.github/workflows/ci.yml` and `tools/kernelcheck/caps_test.go` for existing packages to the ADR-064 decision 54 S3 column — including `boot` 12,900 (measured 11,479), `sdk/plugin` 2,100 (measured 1,565), `internal/plugingen` 1,600 (measured 1,102), `internal/builder` 4,900 (measured 4,262), `internal/vet` 1,500 (measured 1,282), `internal/authoring` 1,900 (measured 1,598), `python` 4,300 (measured 3,359), the conformance suites and the operations definition — and aligns the comments and test regex (`python` target expects 4,300; proxy comment reads 2,300 during S3; `TestInStepReadsCommandsAlone` fixtures use 2,900 and 1,500). Commit `4768fa8f` adds the missing cap lines at decision 54 values: `plugins/config-refs` 400 under `internal` (measured 105), `plugins/config-refs/internal/refs` 400 (measured 179), `sdk/def/configrefs/v0` 300 (measured 48), `sdk/def/launch/v0` 1,296 (measured 1,131), `sdk/def/loader/v0` 500 (measured 461), `sdk/def/composition/v0` 209 (measured 114), `plugins/reload` with `plugins/reload/internal/engine` 1,176 under `internal` (measured 876) and `sdk/def/reload/v0` 682 (measured 532). Every measured count is under its cap. `go test ./tools/kernelcheck/... -count=1` passed; `deflint`, `scripts/ci/hygiene.sh` and `gitleaks` (v8.18.4, 3,592 commits, no leaks) were clean. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy; the API decision is still open); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

## Additions of 2026-12-22 for S3 (group 2)

Status: dated addition of 2026-12-22 under the owner's delegation of 2026-12-05,
accepted before the code that reads the field merges (ADR-064 decisions 6 and 30).

Decision 7 fixes the layout of `definition.yaml`. The layout gains the optional field
`durable: true`: a provider of the definition's keys keeps rows that no other provider
can read, and the definition has `Drained(ctx) (bool, error)` on its interface.
`plugingen` carries the field into `serves` of the signed distribution manifest, and the
launcher reads it there and nowhere else: it takes a registration of `Drained()` for a
key of such a definition alone, and refuses a generation that takes the provider of such
a key away while its `Drained()` is not true. The mechanics are in the note of
2026-12-22 of ADR-064, "how a durable swap is checked".

## Addition of 2026-12-22 for S3 (groups 1 to 7): the minors of decision 7

Status: dated addition of 2026-12-22 under the owner's delegation of 2026-12-05 (ADR-064
decisions 2 and 51). Decision 7 above has every change of a definition recorded in its
`definition.yaml`. This addition names the minors that purge and the origin of an
artifact's rows need. A minor that has not reached `main` takes further additions in
place: a new number would name a version that no release served, and every manifest of the
step would list it (decided under the owner's delegation of 2026-12-05; the alternative, a
number for each change, was not taken).

- **`composition` 0.2** gains two members beside `Mounted` and `Row.Origin`, and its suite
  moves to revision 3. `Generation.Unmounted` lists the rows of the committed composition
  that the process mounts no fiber for, with their origin (O6), which is how `durable`
  tells a disabled row from a removed one (ADR-042 decision 3). `Reader.Artifacts` returns
  the audience of the listeners under an installed artifact (O7), to which `reload`
  dispatches `composition/applied` and `reload/operation` beside `kernel.Unscoped`, since a
  row that carries the origin scope is outside that one (ADR-064 decision 3). `reload`
  gains the need `composition`, an open key, so no binding changes.
- **`durable` 0.1** takes the purge of ADR-042 in place: a `Purge` that takes a context
  and returns the namespaces it dropped, and `ErrInUse`. It lands with the leader's work.
- **`reload`** takes the wire forms of `drained` and `purge` (ADR-062, addition of the same
  date) in the minor after 0.2, the one that S2a released.
- **`operations`** takes `Purge` (ADR-061 decision 86) in the minor after 0.6, the one that
  S2b released.
