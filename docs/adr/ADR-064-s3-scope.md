# ADR-064: Scope and working rules of S3 (the infrastructure definitions, on one process)

- Status: **accepted 2026-12-07 under the owner's delegation of 2026-12-05.** The owner
  delegated every decision until the first community release. Each point of this ADR
  that would have been a question to the owner is a numbered decision below with its
  options and the mark "decided under the owner's delegation of 2026-12-05"; the section
  "Index of the decisions taken under the delegation" lists them. Where the texts leave
  a choice, the option taken keeps every written requirement and the architecture
  whole, and where they lean, it is the option they lean to. A legal or licence point
  takes the conservative written fallback and is listed for the owner at the release
  (decision 53). S2b closed at `main` commit `95fde453`: groups 0 to 5 and the S2b
  exit are merged, and the S2b exit report is approved under the owner's delegation
  and merged (`docs/design/s2b-exit-report.md`). S3 code starts after that exit under
  decision 1. Revised on 2026-12-08 after its review round and again after its second,
  third and fourth confirmation rounds, before it merged, and on 2026-12-19 with the
  S2b exit record before S3 code starts: the text below is the revised one, under the
  same delegation.
- Scope: roadmap step S3 (`08-profiles-roadmap-adrs.md` §2.1). It turns the S3 text of
  the roadmap into decidable work and working rules, as ADR-059, ADR-060 and ADR-063 did
  for S1, S2a and S2b. Where a decision changes a line of `00-decisions.md`, this ADR
  edits that line in its own change, as `00:6` and `08:1001` require, marking "from S3"
  with the group where the part is not built yet; decision 5 lists those edits and the
  edits of the other texts that land with the code.
- Citations: `00`, `03`, `04`, `07` and `08` are the files of `docs/architecture/` with
  those numbers, and `08:700` is line 700 of `08` at commit `aae9209`, the head of
  `main` when this ADR was written. "plugin", "community", "harness" and "licence" are
  `docs/design/plugin-system-2026-11.md`, `community-first-2026-11.md`,
  `harness-and-upstreams-2026-11.md` and `licence-audit-2026-11.md`; "s0-criteria" and
  "s0-report" are `docs/design/s0-spike-criteria.md` and `s0-report.md`; each is cited
  by line at the same commit. A path with a line, as `boot/required.go:56`, is a file of
  the repository at the same commit. The accepted ADRs cite earlier commits, so their
  numbers for `08` differ by a few lines: the S3 row, `08:700` here, is `08:696` in
  ADR-060 and ADR-061 and `08:698` in ADR-063. The S2b exit moved `launch` to 0.6 with
  suite 6, `loader` to 0.3 with suite 3, and `operations` to 0.6 with suite 24;
  `composition` stays 0.1 with suite 1, `reload` 0.2 with suite 1, `configrefs` 0.1
  with suite 1, `sidecars` is added at 0.1 with suite 2, and `pluginApi` is 0.4. Where
  this ADR names a minor or a cap of a package that S2b changed, it means the value
  that the S2b exit commit holds.

  Note of 2026-12-19: S2b closed at `main` commit `95fde453`, its exit report approved
  under the delegation and merged. Every citation whose line moved from `aae9209` is
  restated below against `95fde453`; `08` shifted by one line and more above its §2.1
  rows, `07` changed in place and keeps its line numbers, and the licence record,
  register and ADRs moved as cited here. The first commit of group 1 reads them again
  as decision 1 requires.

## Context

S3 builds the infrastructure definitions on one process (`08:700`; `00:575`;
plugin:573; community:44, :61): `sql`, `kv`, `blob`, `jobs`, `events`, `limiter`,
`http`, `secrets`, `kek`, telemetry and `durable`; the transaction contract; per-plugin
roles; migrations by the `durable` leader. Its exit, in its fullest text (`08:700`):

1. every provider and fake passes its suite;
2. a third-party `blob` provider runs in a distribution built without changing the core
   source;
3. `events-outbox` is replaced in a `self-host-full` shape twice, by a second allowed
   provider through the profile layer and by a third-party provider through a
   self-built distribution (W3, `08:12`), each with the `Drained()` procedure;
4. each infrastructure provider restarts in place under load, on one process;
5. the uninstall residue test passes;
6. a purge of one plugin leaves every other schema untouched.

ADR-042 and ADR-045 are due (`08:700`, `:1178`, `:1181`; `00:780`, `:783`). The shorter
texts are subsets of `08:700`, not contradictions: the summary row `08:626` names only
the restart and the two replacements; `00:575` leaves out "migrations by the `durable`
leader" from the build list and items 2, 5 and 6 from the exit; plugin:573 says "in a
server profile", and community:61 "on one process". S3 is built whole before the first
community release and leaves nothing for after it; `events-nats` and `kek-kms` keep
their triggers, and `Drained()` stays in the durable-class definitions (`08:669`;
community:44).

**What S2b hands S3, read at the S2b exit (`95fde453`).**

- `sdk/def` holds eleven definitions (`clock`, `commands`, `composition`, `configrefs`,
  `echoers`, `launch`, `loader`, `operations`, `reload`, `sidecars` and `stampers`) and
  the deftest helper under `internal/`; none of the eleven S3 keys, no `sdk/def/tenants`
  and no `dialer` exists. `clock` (S1) is the template of a small definition with a fake
  and a suite.
- `plugins/` holds no infrastructure provider. `plugins/jobs-river` holds only the four
  S0 probes (`internal/s0probe`, `s0txprobe`, `s0typedops`, `s0workers`), which
  `internal/vet/vet.go:31-42` skips. The typed-operation probe is the only code of the
  transaction contract: a `Tx` with `Put` and `Get` over a fixed record catalog and a
  trusted host that issues entries, scopes and views
  (`plugins/jobs-river/internal/s0typedops/api.go:1-140`).
- The SDK is five Go modules: `sdk/kernel`, `sdk`, `sdk/testkit`, and two nested modules
  from S2b, `sdk/remote` and `sdk/remotehost`, each with its closed require list
  (ADR-063 decision 43; `Makefile:656-657`; `.github/workflows/ci.yml:157-158`; the
  builder serves six modules). The module `sdk` requires `sdk/kernel`, and `sdk/testkit`
  for tests only (`Makefile:653`); the comment of the check says "pgx v5 joins at S3"
  (`.github/workflows/ci.yml:150-152`). The root module pins pgx v5.11.0 and River
  v0.51.2 for the probes. `sdk/testkit` has its own `go.mod`, requiring `sdk/kernel` and
  `goleak`, and has no `sqlfake`; `sdk/remote/go.mod` requires `sdk/remotehost` for its
  cross tests, and both closed remote require lists already carry `protobuf`, `grpc`,
  `x/net`, `x/sys`, `x/text` and `genproto/googleapis/rpc`. `sidecars` is `0.1` with
  suite 2; `echoers` and `stampers` are `0.2` with suite 5.
- `Spec` has no `Durable` field (`sdk/plugin/plugin.go:102-103`), the manifest field
  `durable` holds no entry and boot refuses one, of any manifest, until S3 fixes its
  shape (`boot/manifest.go:241-246`), and `pluginApi` is `0.4` with a check that fails
  when the author API changes and the constant does not
  (`sdk/plugin/plugin.go:95-100`; `Makefile:731`).
- `plugin purge` does not exist (`plugins/command-plugin/plugin.go:15`), and no ADR-042
  file exists under `docs/adr/`.
- A `secret:` reference fails with "secrets are not available before S3"
  (`plugins/config-refs/internal/refs/refs.go:130-133`), and the recomposition suite
  relies on that refusal (`test/recomposition/recomposition_test.go:374-399`).
- The kernel has `ProvideFor` and `Available`, which give each consumer its own view and
  withhold a provision per consumer (`sdk/kernel/key.go:232-278`), and `Scope`, written
  only by the provider of its owning key (`sdk/kernel/context.go:266-318`). No exported
  call returns the entry of a caller's context, though `07:192-193` has a view read "the
  caller's entry ... from the kernel, never from an argument", and an entry is the
  registered `Plugin` value, never an id a plugin declares (`00:246`;
  `sdk/kernel/root.go:21-31`). The kernel measures 8,175 of its 8,200 lines.
- `dist/dist.yaml` lists sixteen modules, including S2b's `remote` and
  `sidecars-static`, binds the S2b consumers of `remoteHandshake` (`aiops/remote`) and
  `sidecarsRecheck` (`aiops/sidecars-static`), binds no consumer of `platformSql`,
  `sqlDriver`, `kek`, `durablePurge` or `tenantMint`, and requires the key `clock` and
  the rows `loader`, `restart-policy`, `reload` and `readiness`
  (`dist/dist.yaml:14-70`). The required set applies to every composition a binary
  runs, the `cli` profile included (`boot/required.go:56-118`).
- Three bundles and two profiles ship: `aiops-cli`, `aiops-core`, `aiops-selfhost`;
  `cli` and `dev = [aiops-core, aiops-selfhost]` (`dist/profiles/dev/profile.yaml`).
  No `aiops-base`, no compose file and no Helm chart exists; compose and Helm arrive
  with `deploy/` at S7 (ADR-060 decision 22, its table at `:620`).
- `restart-policy` treats configured keys as infrastructure and exits with code 5 on a
  give-up, and the shipped row lists `infrastructure: [clock]`
  (`dist/bundles/aiops-core/bundle.yaml`).
- No failure-matrix cell is marked `since: S3`. The five S2b cells pass on the built
  binary (S2b exit report §5), and the cells of "An infrastructure provider
  fails (`sql`, `jobs`, `events`, `http`)" pass from S1 on a toy fault plugin
  (`test/failure-matrix/matrix.yaml:289-323`). Restart in place under load is proven on
  the toy spine only (`test/recomposition/recomposition_test.go:193`). The real-resource
  evidence is S0's: a pool, River clients and a listener as kernel fibers passed 100 of
  100 cycles with no acknowledged id lost and a recovery of 252 to 454 ms against the
  5 s bound (ADR-045:537-560).
- PostgreSQL runs only in the CI job `postgres`, a `postgres:16.15-trixie` service
  pinned by digest that runs the S0 probes, gated by a DSN in the environment; the SQL
  authority boundary step is a recorded failed gate under `continue-on-error`
  (`.github/workflows/ci.yml:621-711`). `make check` runs `go test -race -short` with
  no database (`Makefile:621-633`).
- `deflint` refuses an import outside the standard library, `sdk/kernel`, `sdk/def` and
  (in tests) `sdk/testkit` in a definition, fake or suite, so `sdk/def/sql` importing pgx
  fails until the stated exception is coded (`tools/deflint/main.go:423-444`). The
  `definition.yaml` layout has no field for the durable swap class
  (`sdk/def/internal/deftest/file.go:33-55`).
- The remote callback path is proven on the test definition `probe` only, and ADR-063
  decision 26 places the telemetry callback over OTLP and the `kv`, `blob` and
  `secrets` callbacks at S3. The S2b exit report §7 hands S3 the `durable` entries and
  their place in check 9 (ADR-048 decision 42), adapter callback wire methods from S3
  with the first shipped callback definition, and the public package index of
  `aiops-sdk` awaiting the general L14 gate; the proxy URL as a module source and the
  offline build of ADR-044 decision 14 also wait for L14. The S2b record's limit that
  the Python SDK is unary-only, with server streaming left for S4, stands; the callback
  clients of S3 are unary and add no server streaming. `tenant-handle`, the tenant
  handle and `tenantMint` move to S3 under decision 7, while the proxy's `tenantMint`
  inject is group 6 (decision 39), superseding the §7 S4a row for those parts; the bound
  view of `sidecars`, the `tenants` callback and remote tenant/replica handling stay at
  S4a.
- The listener allow-list of plugin vet holds `aiops/reload-socket` and the dial entry
  of `aiops/operations`, and "the http-server entry joins with its own ADR at S3"
  (`internal/vet/vet.go:118-131`).
- The register lists pgx and River with one importer each, the S0 probes, and the base
  provider allow-list `sql-postgres`, `sql-platform`, `kv-postgres`, `blob-s3`,
  `llm-provider-openai-compatible`, `identity-oidc`, `notifier-email` and `jobs-river`
  (`tools/upstream-components.yaml:137-190`, `:1340`). It has no entry for an S3 client,
  SeaweedFS, a test-container library, embedded PostgreSQL, the OTel SDK or the OTLP
  protos. The S3 client is an `unverified` entry that blocks until read (licence:72;
  `08:1351` L13).

**What later steps need from S3.** S4a: the tenant directory and the bound views need
`sql`, `secrets` and `durable`, and the single committer takes its lock on PostgreSQL
(`08:648`). S5: the policy spine needs the tenant handle and per-plugin roles
(`08:649`). S6a, which may run beside S3, builds `plugin-manager`, the bound consumer of
`reload` and `durablePurge` (`08:650`, `:727`), with `purge` from S6a and `--tenant`
from S4b (`08:376`). S7: product rows are written on the tenant handle and the
per-plugin roles (`08:651`). S8a and S8b: the LLM daily budget, run slots and tool
concurrency are lease rows in `limiter.tenant_lease` (`03:424`); queue order uses "the
job priority the `jobs` provider already has" (`08:774`); fairness is a per-tenant token
bucket in `kv` checked by the jobs provider (`03:411`).

**Points the texts leave to S3.** `03` A2: how the eight queue classes relate to the
job-kind prefix of a plugin is settled "with the `jobs` definition, S3" (`03:584`). A20:
the rate of the per-tenant job bucket is S3 "with the `jobs` definition" (`03:602`). A
`kernel-db` outage must be an error on each `sql` call, not a failed `sql-postgres`
fiber, and the `sql` suite and the matrix must say which (`04:807`). The arguments that
seed a fake in the Python fixture and its `calls()` are fixed at S3 (`07:66`; ADR-041
decision 51). ADR-045 owes S3 the Go shape of the operation catalog and how a plugin
declares it, the review and versioning rule of a catalog change, whether the SDK still
needs pgx row and tag types, the fake and suite of the typed surface, and migration
admission (ADR-045:510-517; s0-report:240). ADR-034 reviews lease cost under contention
"at the S3 measurements" (`08:1170`), and the release limits are "revisited with the
restart-under-load measurements of S3" (ADR-059 decision 30; `dist/limits.yaml:1-4`).
The orchestrator's probe is decided "when the `http` definition exists" (ADR-059
decision 31). ADR-044 asks its base layer again "before the S3 suites run in the
builder" (ADR-044:558-576). ADR-047 writes the kernel container's own network into its
decision 15 at S3 (ADR-047:655-661). ADR-048 decision 42 leaves the `durable` entries and
their place in check 9 at S3, under decision 39's `durable` bullet
(ADR-048:1594-1599, :1708-1718). ADR-061 hands S3 how the required set
applies to a profile that is not a server profile (ADR-061:1153-1158). ADR-062 decision
16 has the S3 ADR that builds `purge` say how it reaches `durablePurge` before S6a
(ADR-062:495-506).

**Tensions found in the texts.**

- The second allowed provider of `events` named in the texts is `events-nats` (`03:107`;
  plugin:248), which keeps its ADR-007 trigger through S3 (`08:669`; `00:605`).
- Every provider of `events` writes the same outbox table (`07:870`; `00:52`), while
  `00:335` gives one schema per plugin id with one owner and puts the outbox in schema
  `events_outbox` (`00:358`).
- The S3 suites already require the tenant handle: "a transaction with no handle sees
  zero rows" and "a delivery carries the handle of the writing transaction"
  (`07:1498-1500`), and the jobs and events providers inject the consumer-bound
  `tenantMint` (`03:106-107`), while at `aae9209` the handle, `tenantMint` and
  `tenant-handle` were in the S4a row (`08:701`; `00:575`), which decision 7 edits.
- `http-server` injects `identities` (S5) and `authz` and `tenantMint` (S4a)
  (`03:109`), all provider-bound, and a provider-bound key admits no `Want`, so no
  optional form of them exists (plugin:299).
- `limiter`'s first real consumers are S8a and S8b, `blob`'s S5 and later, and a
  definition lands with its first consumer (`08:682`).
- `--accept-loss <definition>` must be audited (plugin:373; `00:491`), and `audit-chain`
  arrives at S5.
- `00:335` puts `FORCE ROW LEVEL SECURITY` on every tenant table, and the owner decided
  on 2026-11-18 that River's tables are owned by the migration owner with row-level
  security off and bounded retention (ADR-045:244-280). The same decision keeps the
  runtime login out of the migration owner (ADR-045:270), while `03:74` has `durable`
  run migrations "under the owner role" through `platformSql`, whose consumers are four
  (`03:103`).
- The `sql` view is available to a caller only once its declared schema version is
  applied (`03:102`; `07:873`), `sql-postgres` runs on every role and `durable` on the
  worker role only (`03:552`, `:563`), and the split of roles is "a deployment change
  and not a code change" (`03:547`).
- `durable` reconciles "from committed generations" (`00:220`; plugin:203), while it
  "creates what a candidate adds before its canary" (`00:495`; `03:87`), and the judge
  requires every row a generation creates or enables to be ACTIVE before the commit
  (`03:380`), which a stateful row is only once its schema is applied.
- The secret scope and the purge key of a row under an installed artifact's group are
  the artifact's (`00:482`; `03:64`; `07:1834`; `08:389`), and ADR-047 builds both at
  S3 (ADR-047:75-78), while `00:335` derives every namespace from the plugin id.
- River's mark policy is unread, and `jobs-river` merges "only once cleared or under a
  role id" (ADR-054 decision 24).
- The embedded PostgreSQL wrapper named by the licence record (licence:70) for the
  engine of `00:52` and `07:875` links a decompressor whose licence text is outside L7
  (decision 52).

## Decision

### Order and gating

1. **S3 code starts after the S2b exit.** The S2b exit report is approved, S2b is merged
   into `main`, and its exit caps are written into ADR-063, `ci.yml` and the Makefile.
   S3 work lands on the branch `s3/integration`, cut from that `main`, and reaches `main`
   by merge, one group of decision 45 at a time. Every citation of this ADR at
   `aae9209` is read again against the S2b exit commit in the first commit of group 1,
   and a line that moved is restated there by a dated note, as ADR-063 restated the
   lines of ADR-060.

2. **Each ADR due at S3 is its own text** (decided under the owner's delegation of
   2026-12-05, for ADR-042 and for the two additions to ADR-045).
   - ADR-042 is written as its own ADR, proposed with group 7 and accepted before the
     code of `plugin purge` merges. It records the bounds of decision 32 and settles
     what decision 51 lists. Options: (a) its own ADR; (b) its decisions folded into
     this ADR. Taken: (a). `08:1178` and `00:780` list it as a separate open ADR due at
     S3, ADR-063 decision 2 makes each ADR due at a step its own ADR, and `00:335`,
     `:435`, `07:1899` and plugin:656 point to ADR-042 by number. (b) would leave those
     pointers to an ADR that never exists.
   - ADR-045 is ratified in two dated additions. The first, in group 1, records the
     shape that the code of groups 1 and 2 builds on: decisions 20 to 24, the catalog,
     the roles and their bootstrap. The second, in group 3, records the transaction leg
     and the measurements of decision 25 and, only once they pass, edits its row in `08`
     §3.1 to record it decided for its S3 legs, with the audit leg open to S5 and the
     replica leg open to S4b (decisions 11 and 25), as the row of ADR-041 records its
     provisional state with the steps that ratify the rest (`08:1177`). Until then the
     row keeps its state, since "with the role switch measured" is part of ADR-045
     (`00:783`; `08:1181`) and a miss there is a design change by ADR (decision 25).
   - The S3 parts that accepted ADRs left open, and the points where a decision here
     departs from an accepted ADR, are dated additions to ADR-034, ADR-041, ADR-044,
     ADR-047, ADR-048, ADR-054, ADR-059, ADR-060, ADR-061, ADR-062 and ADR-063, each
     written in the group that builds its part, naming the line it supersedes, and
     accepted before that code merges (decision 51). Each keeps every written
     requirement it touches.

3. **One kernel addition and one minor of `launch`** (decided under the owner's
   delegation of 2026-12-05). The per-plugin role (`00:335`), the `(tenant, calling
   plugin, name)` scope of `secrets` ("the caller is read from the kernel, never from
   an argument", `03:111`), the registerer of `metrics` pre-labelled `plugin`
   (`03:343`) and the namespaces of `durable` need the module-table entry of the
   caller. The kernel gains one exported read of a context's entry, opaque and
   comparable. The addition is proposed as an ADR-034 addition in group 1, fits in the
   25 lines left under the cap of 8,200 or raises the cap by what it measures in that
   same addition (`00:263`), and is verified as ADR-060 decision 3 requires: the
   differential corpus, the property workload and the call-path gate.
   - **Where the caller is read.** An S3 provider reads the caller's entry, and the
     origin below, only when it resolves a consumer's view through `ProvideFor`, and
     binds them to that view (`07:192-193`); it never reads them from a context that a
     method receives, so a context passed to a method of `secrets`, `kv`, `blob` or
     `sql` never changes whose scope the call acts in. That is all the binding gives.
     `Key.Of(c)` resolves the view for whatever context it is handed and checks only
     that the fiber of `c` declared the key (`sdk/kernel/key.go:240-257`), and every
     registration hands the dispatcher the registrant's context (`07:516`; decision 6).
     A dispatcher that keeps a registrant's context, such as `durable` from `Declare`
     or the providers of `jobs`, `events` and `http` from their handler, subscription
     and route tables, can therefore resolve the registrant's view through `Of` and act
     as it. Holding another fiber's `*kernel.Context` is a capability of in-process
     code, inside the trust boundary that the builder and a signed distribution draw
     around it (G9, community:111; ADR-045 decision 4), and not a fence (decided under
     the owner's delegation of 2026-12-05). Options: (a) record it so; (b) a kernel
     refusal of `Of` on a context outside the calling fiber, which the kernel cannot
     observe without a goroutine identity that Go does not give it; (c) a registration
     handle that is not a `*kernel.Context`, which changes every registry of S1 to S2b.
     Taken: (a); the isolation boundary for third-party code is the remote plugin
     (`00:29`; W4), whose proxy hands no context across the wire. Three restricted paths
     take scope-bound inputs, and no plugin but their named callers reaches them: the
     resolver of `secrets` for `secret:` references (decision 38), a contribution
     whose only caller is `config-refs`, fixed by the provider and consumer bindings of
     `configRefsResolvers`; it receives only the launcher-produced opaque entry and
     origin of the candidate's row, with no caller-supplied scope or tenant, and maps
     them to the scope through `moduleTable`; the reconcilers of decision 9, whose only
     caller is `durable`, which holds them from `Declare` and calls each with a context
     carrying a handle it mints through `tenantMint`; and `Purge(scope, tenant)` of the
     consumer-bound key `durablePurge` (decisions 9 and 32), whose bound consumer at S3
     is `reload-socket`, which runs it for the operator behind the socket's directory,
     mode and peer checks (ADR-062), with the explicit scope behind those checks, and
     `tenant-lifecycle` and `plugin-manager` from S4a and S6a. No untrusted caller
     supplies a scope string to any of the three: only `durablePurge` takes the
     operator's explicit scope through its bound consumer, behind those socket checks.
     The admission dry run of decision 38 is not a
     fourth scope path: the launcher hands `config-refs` only the launcher-produced
     opaque entry and origin values of the candidate's row, with no caller-supplied
     scope or tenant, and `config-refs` maps them to the scope through the
     provider-bound resolver of `configRefsResolvers`. `03:111` says so in group 4. A
     case of decision 43 hands a provider
     another fiber's context through a method argument and shows that it cannot read
     that fiber's secret; a second case has a toy dispatcher of the test release call `Of`
     on a registrant's context that it kept, and asserts that it reads the registrant's
     view, so a change that closes the path shows in that case.
   - `launch` gains one minor in group 1 with four consumer-bound keys, all provided by
     `boot`. `moduleTable` maps an entry and an origin (below) to the module-table id,
     the scope (decision 26), the `Provides` and `Inject`, and the declarations of the
     `Spec.Durable` (decision 26): names, versions, prefixes, job kinds with their queue
     classes, the catalog digest, and the catalog as an opaque value that only
     `sql-postgres` asserts to its type of `sdk/def/sql/v0`. `moduleSchemas` serves the
     embedded migrations and the migrator of each module (decision 27) and is bound to
     `aiops/durable` alone, since no other row runs them. `drained` carries the
     registration of `Drained()` with the admit step (decision 30). `availabilityRecheck`
     carries one call, by which a provider asks the kernel to run the availability
     check of a key that it provides again, in the form of `sidecarsRecheck` (`00:246`;
     `boot/launch.go:792-836`): the kernel runs the `Available` of a view only when a
     consumer's availability is checked, and nothing but `(*Root).Notify`, which only
     the launcher holds, checks it again (`sdk/kernel/key.go:232-235`;
     `sdk/kernel/rootview.go:247-261`), so a provider that withholds a view until a
     fact of its own changes needs the key to end the wait. `boot` accepts the call
     only for a key that the caller's `Provides` holds, read from its module-table
     entry, and refuses any other, naming it. Each lists its consumers in
     `dist/dist.yaml` by need, each binding line added in the commit that lands that
     consumer (`telemetry` in group 5, since `boot/graph.go:254-267` refuses a binding
     that names a module absent from the module table): for `moduleTable`, the S3
     providers that key a scope, a namespace or a subscription on the caller
     (`sql-postgres`, `durable`, `kv-postgres`, `blob-s3`, the jobs provider,
     `events-outbox`, `secrets`, `telemetry`); for `drained`, every provider of a
     durable-class key (`kv-postgres`, the jobs provider, `events-outbox`,
     `kek-local-file`, `blob-s3`); for `availabilityRecheck`, `sql-postgres` for `sql`
     and `sqlDriver` (decision 8), and from group 4 `config-refs` for `configRefsReady`
     (decision 38). A third-party
     provider gets its binding lines in its site's `dist.yaml` (decision 42, X2 and X4).
     `00:246` names the four keys from this change, marked "from S3, group 1". It also
     names the two consumer-bound keys that `launch` added at 0.3 (`remoteHandshake`
     and `sidecarsRecheck`), so the 15 consumer-bound keys at the S2b exit become 19 with
     the four keys here, and 20 with `migrationSql` of decision 8; `launch` is 0.6 at the
     S2b exit and this is its next minor.
   - **Entry identity before availability** (2026-12-21, decided under the owner's delegation of 2026-12-05).
     A consumer can need `sql` before its first `Apply`, so capturing its entry in
     `Apply` would leave it PENDING forever. After admission, boot indexes a copy of
     each registered plugin in a temporary kernel root. Only the launcher runs there:
     it removes declarations and `Decode`, replaces `Apply` with an `EntryOf` read,
     and never updates the copy. It rejects an inherited root token or one shared by
     two module IDs, closes the temporary root, then starts the process kernel with
     the original plugins and binding maps. This costs one short activation per
     module but adds no probe to the process ledger. Looking up a caller by its
     declared name would conflate distinct entries; exposing a plugin's token would
     exceed the single kernel read agreed in ADR-034.
   - **Identity of a PENDING declaration** (2026-12-21, decided under the owner's delegation of 2026-12-05).
     `composition` 0.2 reports the origin of the top-level artifact on every row,
     including children awaiting a group. Only `moduleSchemas` 0.7, bound to
     `durable`, joins the loader's mounted rows to registered entries. Its `Mounted`
     returns a fresh map from composed row ID to entry and origin, not an entry
     lookup by a caller-supplied plugin ID. The leader compares the identity with
     its composition snapshot before expansion. Putting the entry on the open
     `composition` key would expose it to every reader, and waiting for a fiber
     would exclude a child whose parent is still waiting for a schema. These are
     parts of the group-1 minors, covered by composition O5 and launch O17 and G2.
   - **The carriage of `Spec.Durable`.** `Spec.Durable` is a value of a type of
     `sdk/def/durable/v0`, whose catalog field holds the typed operations of
     `sdk/def/sql/v0`, a package that imports no driver (decision 22); `sdk/plugin`
     gains the imports of `sdk/def/durable/v0` and `sdk/def/launch/v0` with the minor of
     `pluginApi` (decision 26). `plugingen` writes the declarations into the manifest's
     `durable` entry as data, and the generated module table gives each `dist.Module` a
     third field, `Durable`, of the type `launch.Durable`, which it fills from the plugin
     value through the probe that `plugingen` already reads `Registers` with
     (`sdk/plugin/plugin.go:136-140`): the declarations, with the digest of the catalog
     computed from the code, which admission compares with the manifest's (decision
     21), the migrations as an `fs.FS`, and the catalog and the migrator as opaque
     values. `boot` reads that field and the
     manifest and serves the keys above, so `boot` and `loader` import neither
     `sdk/def/durable`, `sdk/def/sql` nor pgx (`00:263`); the import check gains that
     case (decision 43). Running a migrator needs a transaction under the migration
     owner, which only `migrationSql` gives and only `durable` holds (decisions 8 and
     23).
   - The origin of a row, the artifact whose group it mounts under (`03:64`; ADR-047
     decision 5), is the loader's record: the loader writes it into a `kernel.Scope` of
     the `loader` key in the context of each row it mounts, and `From` reads it down
     the context tree (`sdk/kernel/context.go:266-318`), nested children included. It
     needs no kernel line; the scope's type joins `sdk/def/loader` in a minor of group 1.
   - **A proxy row** (decided under the owner's delegation of 2026-12-05). Every proxy
     row is a value that `plugin.FromManifest` builds on the defined value of
     `aiops/remote`, and it keeps that entry (`sdk/plugin/frommanifest.go:65-69`;
     ADR-063 decision 41), so the kernel read returns one entry for every remote plugin.
     The row of a remote artifact is always under that artifact's group, which a bundle
     can neither name nor leave (ADR-047 decision 5; ADR-063 decision 41), so it always
     carries an origin; boot refuses at admission a row of a locked remote plugin that
     is not under its artifact's group, and names it. `moduleTable` therefore answers
     by the entry and the origin together: for the entry of `aiops/remote` it answers
     from the `plugin.yaml` that install kept for the artifact that the origin names,
     which boot already reads through `plugins.lock` (`boot/run.go:108-116`), with that
     plugin's id, the `durable` entries of its manifest (decision 26) and the scope,
     the artifact's id. A remote plugin's `kv` and `blob` prefixes and secret scope thus
     reach the registry of `durable` as an in-process plugin's do, and the `plugin`
     label that `telemetry` reads for its series is its own id (decision 18). Options:
     (a) the entry and the origin; (b) a per-row token that the kernel gives each value
     `FromManifest` builds, by the ADR-034 addition. Taken: (a); it needs no kernel
     line, and the origin is the loader's record already. A case of decision 43 runs two
     remote plugins that use the `kv` and `secrets` callbacks and emit telemetry, and
     shows that each reaches only its own `kv` prefix, that neither reads a secret of
     another scope (decision 33), and that each series carries its own id.
   - Options: (a) the kernel read above; (b) a `kernel.Scope` written by the loader into
     each row's context and read with `From`; (c) per-consumer config through
     `NeedWith`.
   - Taken: (a). It is the one form `07:192-193` and `03:111` describe, and the kernel
     already holds the entry. (b) needs no kernel line, but the value would be the
     loader's statement of the entry and not the kernel's own token of it; it stays the
     fallback if the addition fails its verification, and it is the form of the origin
     above, which only the loader knows. (c) passes the caller as an argument, which
     `03:111` forbids.
   - ADR-034's tracking point on lease cost under contention is reviewed with the
     measurements of decision 40, recorded in the S3 report, and a change of the shard
     choice is its own ADR-034 addition (`08:1170`; s0-report:235).

4. **The written architecture stands.** S3 is not moved, split or reduced. Every
   provider sits behind a definition and is testable alone with the fakes of its needs;
   `sql` is PostgreSQL only (W2, `00:52`); W3 holds (`00:258`); no row needs a
   commercial add-on (`08:1347` L9). `events-nats` and `kek-kms` keep their triggers
   (`08:669`; community:44). A departure that the work finds necessary is decided by a
   dated note here that names the lines it edits, never by a note "as built"
   (decision 48).

5. **The delegation and the record.**
   - This change edits every line of `00-decisions.md` that a decision changes, each
     marked "from S3" with its group where the part is not built yet (`00:6`;
     `08:1001`): `00:52` (the queue terms, `<cohort>.<class>` with a job kind as decision
     11 defines it); `00:214` (the key `migrationSql`, decision 8); `00:218` (the scope
     of a secret of an artifact's rows, decision 26); `00:220` (`durable` creates what a
     mounted candidate adds and deletes what a committed generation drops, and
     `Purge(scope, tenant)`, decisions 9, 26 and 28); `00:246` (the consumer-bound keys
     of decisions 3, 8 and 38); `00:265` (rule 4 of the transaction contract held by
     refusal until S4a, periodic schedules included, and a participant's maintenance
     work, decisions 8 and 11); `00:268` (the importers of pgx, decisions 8 and 22);
     `00:330` (`durable` and the resolver of `secrets` among the mint points, decisions
     9 and 38); `00:335` (the outbox of decision 12, River's tables of decision 24, the
     derivation of names of decision 26, the maintenance role of a participant's own
     namespace of decision 8, the roles beside a plugin's own role and the kinds of
     role of decision 23, and the row-level security that the migration applier writes,
     decision 27); `00:354` (the key id of a wrapped DEK, decision 29); the table of
     `00` §5.4: `00:417` (the role of a participant with no schema, decision 23) and the
     row beside it (the logins, the role prefix and kinds, and `CONNECT` on the site
     database, decision 23); `00:435` (the purge by scope, decision 26); `00:481` (the
     scope of a `secret:` reference of an artifact's row, decision 26); `00:575` (the S3
     build list and exit, and the move of decision 7). It also edits `08:692` (decision
     36), `08:700` and `08:701` (the move of decision 7), adds a dated note to `08` §2.1
     for S3, adds this ADR to the index of `08` §3.1 with the next free number moved to
     ADR-065 (`08:1001`), and adds dated amendments to plugin:44 and plugin:203
     (decisions 9, 26 and 28), plugin:268 (decision 12), plugin:406 and community:113
     (decision 26), and plugin:574 and community:45 (decision 7).
   - The texts that name `jobs-river`, `00` among them, are edited in the commit that
     adds the jobs provider, because whether they change depends on the reading of
     River's mark on that day (decision 11), not on this ADR. That deferral is the one
     exception to the bullet above (decided under the owner's delegation of 2026-12-05;
     the alternative, renaming them now and back if the mark clears, edits the record
     twice for one outcome).
   - Each line of another text that a decision edits is edited in the commit that
     builds the part, which names this ADR:
     - group 1: `03:47` (`durable` outside the convention, decision 6); `03:63` (the
       keys of the minor of `launch`, decision 3); `03:64` (the rows mounted now,
       decision 28); `03:74` and `03:89` (the injects of `durable` and its registry per
       scope, decisions 9 and 26); `03:93`, `07:50` and harness:210 (the importers of
       pgx that `00:268` names, decisions 8 and 22); `03:102` (the injects of
       `sql-postgres`, decisions 3 and 8); `03:103` (the key `migrationSql`, decision
       8); `07:138` (what an instantiable plugin may declare, decision 26); `07:386`
       (`durable` creates what a mounted candidate adds, decision 28); `07:568` (the
       consumer-bound keys of decisions 3 and 8); `07:837` and `07:847` (decisions 8
       and 22); `07:871` (rule 4 held by refusal until S4a, periodic schedules
       included, and a participant's maintenance work, decisions 8 and 11); `07:875` and
       `07:1456` (decisions 8 and 37); `07:883` and plugin:401 (`durable` among the mint
       points, decision 9); the row of check 1 in the gate table, `08:501` (the clauses
       of a `durable` entry, decisions 26 and 27); the row of check 7, `08:507` (the
       clauses that read the distribution, decisions 26 and 27); the table of `08` §1.6
       (the row "`kernel-db` unreachable", decision 8);
     - group 2: `03:104` (the injects of `kv-postgres`, decision 10); `03:106` (the
       injects of the jobs provider, decision 11); `03:394` and the header of its table
       (`<cohort>.<class>`, decision 11); `03:411` and every text that names
       `jobs-river`, under the bullet above; `03:584` (A2) and the bucket-rate clause of
       `03:602` (A20), both settled by decision 11;
     - group 3: `03:75` (the `drained` request of `reload-socket`, decision 30);
       `03:107` (the injects of `events-outbox`, decision 12); `03:120` and `07:869`
       (the writer role owns the outbox functions, decision 12); `03:121` and `03:404`
       (a `deliver` job names a subscription, decision 12);
     - group 4: `03:68` (the injects and keys of `config-refs`, decision 38); `03:105`
       (the injects of `blob-s3`, decision 16); `03:111` (the injects of `secrets`, the
       caller read in its view and its resolver among the mint points, decisions 3, 13
       and 38); `03:112` (the inject of `kek-local-file`, decision 14); `07:568` (the
       key `configRefsResolvers`, decision 38); `07:883` and plugin:401 (`secrets`
       among the mint points, decision 38);
     - group 5: `03:69` (the inject of `telemetry`, decision 18); `03:109` (decision
       17);
     - group 6: `03:72` (decision 39);
     - group 7: `03:75` (`durablePurge` in a `When` and the `purge` request of
       `reload-socket`, decision 32);
     - the record lines of decision 53.

     The canonical record is never left contradicted by code that merged; this rule is
     this ADR's own, and decision 48 applies it to a departure.
   - Legal and licence points are listed for the owner at the release (decision 53).

### The common shape of an S3 definition

6. **Every S3 definition has one shape** (decided under the owner's delegation of
   2026-12-05, for its consumer rule and for the class field).
   - It lives in `sdk/def/<name>/v0` at version `0.1`, with `definition.yaml`, the key
     and interface, `fake/` and `conformance/` (`sql` also has `driver/`, decision 22),
     and its suite follows `conformance.Run(t, Mount)` (ADR-059 decision 32). Every suite asserts that a call after the provider
     is disposed returns `ErrInactive` (`00:264`), and every registration method takes
     the caller's context first.
   - It merges with a first-party provider and a consumer (`08:680`). Where a real
     consumer exists within S3 it is that row; otherwise it is a consumer of the test
     distribution under `test/dist/plugins/`, which `deflint` counts
     (`tools/deflint/types.go:33-54`). Options: (a) real consumers where they exist and
     a test consumer otherwise; (b) real consumers only, which pushes `limiter`, `blob`,
     `http` and telemetry past S3; (c) test consumers only. Taken: (a). (b) contradicts
     the S3 list of `08:700`, and (c) leaves real wiring untested. S2a did the same for
     its toy registries (ADR-060 decision 39).
   - `definition.yaml` gains one optional field, `durable: true`, the swap class of
     `08:193` and plugin:373, carried into `serves`. ADR-060 decision 7 is amended by a
     dated addition in group 2, which lands the field, its `deflint` and `deftest` check
     and the first two definitions that set it, `kv` and `jobs`, so that no
     durable-class definition merges at `0.1` without the class and the `Drained()` that
     its suite asserts; `events`, `kek` and `blob` set it as they land. At major 0 a
     minor may break (`07:552`), so the rule of `07:551` does not bind here, as it does
     not for the minors of `composition`, `reload` and `configrefs` below; the reason is
     that a required method added in a later minor would make every provider of the
     definition change its code and be attested again for a method that its class
     always needed. Options: (a) a field on the definition; (b) a separate
     key that each durable provider provides; (c) a list of durable definitions in the
     distribution manifest. Taken: (a), since "the class is on the definition, so every
     provider inherits it" (plugin:373). (b) and (c) put the class on the provider or the
     site.
   - `kv`, `blob` and `secrets` are `remote: callback` (`00:215`, `:218`), and so are
     `metrics` and `tracer`, whose callback carries OTLP (`00:213`; decision 39). Every
     other S3 definition is `remote: "no"` (`00:213-220`).
   - **The convention of `03:47`** (decided under the owner's delegation of
     2026-12-05). "Every stateful plugin also injects `sql`, `tenants` and `audit`", and
     its exceptions are the providers in the need closure of `audit` and `events`,
     `tenant-directory` and `tenant-handle`. At S3 the stateful rows outside that list,
     `secrets` and `limiter`, carry `sql` as decisions 13 and 15 state, and `tenants`
     and `audit` join each at S4a and S5 as a change of the plugin with a raised suite
     revision, as decision 17 does for `http-server`. `durable` joins the exceptions:
     it applies the schema of `audit-chain` and of every participant, so a need on
     `audit` would wait on itself; `03:47` gains it in group 1. Options: (a) as above;
     (b) the S3 rows PENDING until `tenants` and `audit` exist; (c) optional forms,
     which a provider-bound key does not have (plugin:299). Taken: (a).

### The tenant handle

7. **The handle, `tenantMint` and `tenant-handle` move from S4a to S3** (decided under
   the owner's delegation of 2026-12-05). `sdk/def/tenants/v0` lands in group 1 with the
   type `tenants.Handle` (opaque, no exported constructor), the key `tenantMint` (`PC`)
   with `Mint(tenant)`, and the fake `tenantsfake.As(ctx, id)`, the only test mint
   (`00:330`; `07:883`, `:888`). The stateless row `tenant-handle` of `aiops-base`
   provides `tenantMint` and injects nothing (`03:142`). `tenant-directory`, the `tenants`
   key with `tenants.Table` and `ConfigFor`, `authz`, `tenant-trees` and the bound views
   stay at S4a, and the `tenants` key joins `sdk/def/tenants/v0` there as a minor. Until
   S4a the one tenant is `default`, as on a single-tenant self-host.
   - Options: (a) the move above; (b) only the type and the fake at S3, the providers
     minting through a test-only provider of `tenantMint`; (c) the S3 providers without
     a handle; (d) the whole S4a tenancy minimum at S3.
   - Taken: (a). The S3 suites assert handle semantics (`07:1498-1500`), the jobs and
     events providers inject `tenantMint` (`03:106-107`), which is provider-bound and so
     has no optional form (plugin:299), and a definition lands with its first consumer
     (`08:682`). Under (b) the release rows of `jobs` and `events` would stay PENDING in
     `dev` until S4a; (c) breaks `00:330` and `:335`; (d) moves work with no S3
     consumer. `00:575` and `08:701` are edited in this change, and plugin:574 and
     community:45 gain dated amendments that move the same three parts.
   - The first consumer of `tenantMint` in group 1 is `durable`, which mints the handle
     of each tenant it dispatches a namespace to (decision 9).
   - **How the handle stays unforgeable** (decided under the owner's delegation of
     2026-12-05). The constructor of `tenants.Handle` is unexported in
     `sdk/def/tenants/v0`, and so is the type that implements `Mint`. The package
     exports one function that provides `tenantMint` on a context with that
     implementation; the kernel refuses that `Provide` for any entry outside the
     provider binding of `tenantMint`, which lists `aiops/tenant-handle` alone, and for
     a fiber whose `Provides` does not hold the key (`sdk/kernel/key.go:259-264`), so
     `plugins/tenant-handle` calls the function and holds no constructor, and any other
     plugin that calls it is refused. The fake reaches the constructor through
     `sdk/def/tenants/v0/internal`, which the Go toolchain closes to every package
     outside `sdk/def/tenants/v0`, and gate check 7 refuses a fake in the package graph
     of a server binary. That `internal/` is outside the layout of ADR-060 decision 7,
     so its addition of group 1, which admits `driver/` for `sql` (decision 22), admits
     it for `tenants` as well, read by `deflint` and counted under the cap of the
     definition package. Options: (a) as above; (b) a constructor exported for
     `tenant-handle` and a plugin vet rule that admits its call there alone; (c) a
     constructor in an internal package that `tenant-handle` reaches by moving under
     `sdk/def`. Taken: (a); the kernel's provider binding is the fence that `00:330`
     names ("minted only through the consumer-bound key"), (b) rests on a lint that a
     site's own module does not run, and (c) puts a plugin in the SDK. A case of
     decision 43 has a toy plugin of the test release call the function and finds it
     refused.
   - **The generated two-tenant test keeps its skip until S4a** (decided under the
     owner's delegation of 2026-12-05). `zz_tenants_test.go` (`07:1447`; `00:300`)
     acts as tenant A and asserts that tenant B sees nothing and that no fake was
     called under B. With `tenantsfake` in group 1 the handle exists, but the
     assertion still needs every fake to record the tenant of each call, and the fakes
     of the S1 to S2b definitions record none; the disabled-for-tenant halves of the
     registry suites need `tenant-trees` (S4a). The skip of ADR-060 decision 43 stands
     as accepted, and `plugingen`'s skip reason names those two needs in group 1 in
     place of "the tenants definition" (`internal/plugingen/gentests.go:70-83`). The S3
     suites assert the two-tenant property where S3 holds tenant data: `sql`, `kv`,
     `jobs`, `events`, `secrets`, `blob` and `limiter`. Options: (a) as above; (b) the
     generated cases assert from group 1, with a recording of the tenant added to
     every fake of S1 to S2b and an addition to ADR-060 decision 43. Taken: (a), the
     step that ADR-060 decision 43 names for the generated two-tenant test, which G5
     (community:107) lists; (b) changes eleven definitions' fakes for an assertion
     whose other half waits for S4a.

### The definitions

8. **`sql`** (with `platformSql`, `sqlDriver` and `migrationSql`).
   - Definition: `sdk/def/sql/v0`, `0.1`, class `P`; `platformSql`, `sqlDriver` and
     `migrationSql` are `PC` (`00:214`). `InTx(ctx, fn(Tx))` under forced row-level
     security, the caller's own role applied with `SET LOCAL ROLE` and the tenant of the
     call's handle; no handle means zero rows. One `Tx` type with `AfterCommit`,
     `OnRollback` and `Tenant()` and no SQL-string method sits behind `sql` and
     `platformSql` (`00:265`; `07:836-847`). Plugins read and write through typed
     operations (decisions 20 and 21). `SchemaVersion` reports the applied version of the
     caller's schema. `platformSql` holds a consumer's tenant-less transactions on the
     platform tables of its own schema under its own role, cross-tenant transactions
     under the platform role (decision 23), and a session-level advisory lock for a
     leader, held on a connection of its own until the lease ends or the connection
     drops. `sqlDriver` holds `Pgx(tx)` and `As(tx, fn)` for the infrastructure
     participants (`07:847`) and the connections below. `sql.Bound` waits for
     `tenant-trees` at S4a.
   - **The packages** (decision 22). `sdk/def/sql/v0` holds the keys `sql` and
     `platformSql`, the `Tx` type and the operation kinds, and imports no driver;
     `sdk/def/sql/v0/driver` holds `sqlDriver` and `migrationSql`, the statement
     generator of decision 20 and the migration applier of decision 27, and imports pgx.
   - **`migrationSql`** (decided under the owner's delegation of 2026-12-05) holds the
     privileged schema operations in two kinds of transaction (decisions 23 and 27). A
     role transaction runs as the role-admin login and holds only the statements that
     `durable`'s own code generates: create and drop a role, and grant and revoke a
     membership; it never runs a plugin's file. A migration transaction runs as the
     migration login after `SET LOCAL ROLE` to the migration owner: create and drop a
     schema, grant and revoke on the objects of a schema, and apply a migration file.
     PostgreSQL checks `CREATEROLE` and the admin right on a role against the current
     role, which is why role statements run as the login that holds them. A migration
     file that runs `RESET ROLE` is back on the migration login, which holds no
     `CREATEROLE` and can set no role but the owner. `sql-platform` provides the key on
     the connections of the two logins, and `dist/dist.yaml` binds it to
     `aiops/durable` alone. Options: (a) a key of its own; (b) those operations on
     `platformSql` for `durable` alone; (c) `platformSql` with `ProvideFor` withholding
     them by consumer id. Taken: (a). ADR-045 decision 5 asks for "a separately scoped
     privileged provider", and the binding map confines the key where the review sees
     it; (b) hands them to every bound consumer of `platformSql`, four in `03:103`, with
     nothing that restricts them, and (c) writes a consumer's id into a provider.
     `00:214` and `00:246` gain the key in this change, `03:103` in group 1.
   - **The connections of the participants** (decided under the owner's delegation of
     2026-12-05). Beside a caller's transaction a participant needs work of its own:
     `kv-postgres` reads, writes outside a caller's `Tx` and sweeps expired entries; the
     jobs provider runs River's client, which fetches, notifies, elects its leader and
     cleans on a pool (ADR-045:358-366); `events-outbox` relays and keeps a
     `LISTEN/NOTIFY` doorbell (`03:409`). `sqlDriver` therefore also gives, under the
     participant's own role: `InTx(ctx, fn)`, a transaction of its own; `Pool(ctx)`, a
     pool whose connections are set to that role, for River's driver; and `Listen(ctx,
     channel)`, a dedicated connection. These three, and `Maintain` below, are served
     from the pool fiber of `sql-postgres`, so they leave with its restart as the pool,
     the clients and the listener did in S0 (ADR-045:542-543). `InTx` runs under the
     tenant of the handle in its context, as the `sql` view does. Options: (a) through
     `sqlDriver`; (b) each participant opens its own pool from a DSN in its row config.
     Taken: (a); one row owns the connections and the credential of the runtime login,
     and (b) spreads that credential over four rows and leaves their connections outside
     the restart closure of `sql-postgres`. `07:847` is edited in group 1.
   - **The maintenance work of a participant** (decided under the owner's delegation of
     2026-12-05). The sweep of `kv-postgres`, the relay of a provider of `events` and
     the `Drained()` of both read every tenant's rows. Each participant with a namespace
     of its own (`kv-postgres` for `kv_postgres`; each provider of `events` for the
     outbox and its acknowledgements, decision 12) has two roles. Its role is a plugin
     role like any other, under the tenant policy: every caller-path operation runs on
     it, in a caller's `Tx` through `As`, where the participant stamps that `Tx`'s
     tenant on every row it writes, and in its own `InTx` for a caller's read or write
     outside a `Tx`, under the caller's handle. Its maintenance role, which a policy
     admits for every tenant on the tables of that namespace and which holds no right on
     any other table, runs only the sweep, the relay and `Drained()`, through a fourth
     form of `sqlDriver`, `Maintain(ctx, fn)`, a transaction of its own under that role.
     `FORCE ROW LEVEL SECURITY` stays on every table of those namespaces and no role
     holds `BYPASSRLS`. The jobs provider keeps one role, since River's tables carry no
     row-level security (decision 24) and its pool already sees all tenants by design
     (ADR-045:296-297); `00:335` names the maintenance role in this change. Options: (a)
     as above; (b) one role per participant that the policy admits for every tenant; (c)
     each participant iterates over tenants with a handle minted through `tenantMint`;
     (d) its own transactions under `platformSql`. Taken: (a). It keeps row-level
     security as the defence in depth of ADR-045 decision 4 on every caller-path access,
     where under (b) forced row-level security filters nothing on those tables, the case
     ADR-045 found for River; (c) needs the list of tenants, which no participant holds
     before S4a and which `kv-postgres` never injects, and a row of one tenant would
     wait for the next pass; (d) binds four more consumers to `platformSql` and leaves
     the api role, where `kv-postgres` and `events-outbox` run (`03:552`), without it.
     The `sql` suite and the suites of `kv` and `events` assert that the sweep and the
     relay reach two tenants under the maintenance role, that a caller-path read under
     the participant's role sees only the tenant of its handle, and that the maintenance
     role reaches no table outside its namespace.
   - **Rule 4 of the transaction contract** (`07:871`; `00:265`; `03:394`; decided under
     the owner's delegation of 2026-12-05). "A cross-tenant or tenant-less enqueue,
     emit or fan-out needs `platformSql`." Its first users are the tenant sagas of
     `tenant-lifecycle` on `platform.<class>` and the platform fan-out jobs (`03:394`;
     `00:330`), at S4a, and the platform role holds nothing at S3 for the same reason
     (decision 23). At S3 the rule holds by refusal: `EnqueueTx` and `EmitTx` refuse a
     `Tx` that carries no tenant, a `sql` transaction with no handle or a `platformSql`
     transaction, and name the rule; the jobs provider, whose leader inserts the runs of
     a periodic schedule outside any caller's `Tx`, refuses a periodic registration
     whose context carries no handle and inserts each run under the tenant of that
     handle (decision 11). So no tenant-less or cross-tenant job or event is written at
     S3, and the suites of `jobs` and `events` assert each refusal. The platform
     form lands with its first consumer by the S4a ADR, which amends decision 23 so that
     the platform login holds `SET` membership in the roles of the participants that
     take a caller's `Tx`, as the jobs and events participants enter their own role with
     `As` (`07:847`; `00:335`), and adds the cases of a tenant-less enqueue and emit in a
     `platformSql` transaction, and the platform fan-out schedules of plugin:401. A
     participant's maintenance work on its own namespace,
     above, is no enqueue, emit or fan-out of a caller: the relay enqueues each `deliver`
     job (decision 12) in its own transaction under the handle of the event's tenant,
     which it mints (`07:883`), so no enqueue of its own crosses tenants. `00:265` says
     so in this change and `07:871` in group 1. Options: (a) as above; (b) the platform
     form at S3, with a test consumer. Taken: (a); a part lands with its first consumer
     (`08:682`), and the refusal leaves no S3 path that the rule forbids.
   - **The applied version on every role** (decided under the owner's delegation of
     2026-12-05). The migration transaction that applies a version (decision 27) also
     writes the version and the catalog digest into a version table of the schema it
     migrates, owned by the migration owner and readable by the schema's role, and
     notifies one channel, as every role transaction of the leader also does.
     `sql-postgres` reads the declaration of each caller through `moduleTable`
     (decision 3), reads the version table under the caller's role, and listens on that
     channel to read it again, so a view becomes available on every role where
     `sql-postgres` runs, with no `durable` row composed in that process. `sqlDriver` is
     withheld from a participant in the same way until its roles exist with the runtime
     login's membership and its own namespaces are applied: River's schema for the jobs
     provider, `kv_postgres`, and for a provider of `events` the outbox of decision 12
     with that provider's grants, which `sql-postgres` reads from the catalog of the
     database. When a read on that channel changes what it would answer a caller, it
     asks for the availability check of `sql` and `sqlDriver` again through
     `availabilityRecheck` (decision 3), since the kernel does not run `Available` again
     on its own, so a row waiting on its schema becomes ACTIVE with no other event.
     Options: (a) the version table; (b) `sql-postgres` takes `durable` in a `When`
     sub-fiber; (c) a read-only key of `durable` served on every role. Taken: (a).
     `durable` runs on the worker role only (`03:563`, `00:220`), while `sql-postgres`
     and the schema owners `approval`, `change-hub`, `casefile`, `tenant-directory` and
     `admin-api` run on the api role too (`03:552-561`), so (b) leaves each of them
     PENDING there and makes the role split of S9b a code change, against `03:547`; (c)
     moves `durable` to every role and edits `03:563`. A caller reads only its own
     schema's table, so the rule that another plugin reaches a schema only through its
     owner's definition (`00:335`) holds. A case of decision 43 boots `--role api`.
   - Fake: `sdk/def/sql/v0/fake` is the fake that `deflint` requires
     (`tools/deflint/main.go:274-276`), and it serves all four keys on one throwaway
     database: the `sql` view over a given schema of a given PostgreSQL, with the
     plugin's migrations and the row-level security that the migration applier writes
     (decision 27), the same engine (`07:875`);
     `platformSql` with its lock; `sqlDriver` with `Pgx`, `As`, `InTx`, `Pool`, `Listen`
     and `Maintain` under the participant's two roles; and `migrationSql` with both kinds
     of transaction. The statement generator and the migration applier of
     `sdk/def/sql/v0/driver` are shared by `sql-postgres`, `sql-platform`, the fake and
     `sqlfake`. `sdk/testkit/sqlfake` takes the engine in the order of decision 37 and
     makes on it what `durable` makes on a site for the plugin under test: its schema
     with its migrations applied and its role with the runtime login's membership; for
     a participant, its two roles and the policy of its own namespace; for a provider of
     `events`, also the outbox namespace from the SQL of the definition, its writer role
     and that provider's grants. It returns the fake (`07:875`, `:1456`); `sdk/testkit`
     then requires `sdk` and pgx (decision 55). The `deflint` exception of decision 22
     covers `sdk/def/sql/v0/driver`, the fake and the suite. The fakes of `moduleTable`,
     `moduleSchemas`, `drained` and `availabilityRecheck` join the fake of `launch` in
     its minor of group 1, so `durable`, the participants and a third-party module (X4)
     each have a solo test on the fakes of their needs (decision 4).
   - **Isolation of throwaway engines** (decided under the owner's delegation of
     2026-12-05). Roles are objects of the whole PostgreSQL cluster, and one CI job, one
     `make check` and one `dist build` give every test package one server (decision 55),
     whose packages `go test` runs in parallel. Each instance of the fake or of
     `sqlfake` therefore creates a database of its own and draws a role prefix of its
     own (decision 23), makes every role it needs under that prefix, and drops both at
     the end of its test; the schema and outbox names stay as decision 26 derives them,
     since each database holds them once. The DSN that a test takes names a role with
     `CREATEDB` and `CREATEROLE`, or a superuser, on a cluster that holds nothing a test
     may not drop; an operator's DSN for `dist build` (decision 37) must name such a
     disposable cluster. Options: (a) a database and a role prefix per instance; (b)
     one PostgreSQL server per test package; (c) one database per package with a role
     prefix per test. Taken: (a); it needs nothing of the runner, where (b) multiplies
     the containers of every job, and (c) leaves two fakes of one package on one
     outbox. A case of decision 43 runs two `sqlfake` instances of one plugin, and two
     of a provider of `events`, at once on one server.
   - Suite: `FORCE ROW LEVEL SECURITY` on every tenant table; a transaction with no
     handle sees zero rows; a plugin's role cannot write another plugin's schema; the
     view is unavailable while the declared schema version is not applied
     (`07:1498`); no operation carries a caller value into an identifier, a role, a
     setting, a statement, a function or a schema (ADR-045 decision 2); the escapes
     that the S0 probe recorded (`SET LOCAL ROLE`, `RESET ROLE`, `set_config` on the
     scope) are unreachable from the plugin-facing surface (s0-report §4.7); the runtime
     login can set neither the migration owner nor the platform role (decision 23); a
     migration file that runs `RESET ROLE; CREATE ROLE ... LOGIN` is refused, and so is
     one that grants a role it does not own; a participant's maintenance transaction
     reaches two tenants of its own namespace and no other table, while its caller-path
     transaction and a caller's role reach only the tenant of the handle; the role-admin
     login holds no `SET` or `INHERIT` membership in a role it created (decision 23); a
     `kernel-db` outage is an error on each call (decision 8, last bullet).
   - Providers: `sql-postgres`, every role, and `sql-platform`, worker role only, with
     no row on the api role (`03:102-103`), both in `aiops-base` and on the base
     provider allow-list. `sql-postgres` connects as the runtime login, and
     `sql-platform` as the platform login, the migration login and the role-admin login,
     each credential read from a file that a `file:` reference of the row's config names
     (decision 23). `sql-postgres` injects `moduleTable` (C) and `availabilityRecheck`
     (C) (decision 3), which `03:102` gains in group 1. Upstream: pgx v5.11.0 (decision
     50).
   - Consumer that proves it: `durable` (through `platformSql` and `migrationSql`) and
     the providers of decisions 10 to 15 (through `sql` or `sqlDriver`).
   - **A `kernel-db` outage** (decided under the owner's delegation of 2026-12-05) is an
     error on each `sql` call: the pool fiber stays ACTIVE, no consumer unloads, and
     readiness keeps its rule; from S6a the outage shows as the health of `sql-postgres`.
     At boot, an unreachable database leaves every row whose schema is not applied
     PENDING, so the required set stops boot and names the database. Options: (a) as
     above; (b) `sql-postgres` FAILED, so every consumer unloads. Taken: (a), as `04:807`
     words the need: a failed provider unloads every consumer and the hosted caches
     then serve nothing. The matrix gains a row "`kernel-db` unreachable" with cells
     `since: S3` (decision 40), and the table of `08` §1.6, which the matrix file equals
     (`test/failure-matrix/parity_test.go:2`; `04:807`), gains the row in the same
     commit.

9. **`durable`** (with `durablePurge`).
   - Definition: `sdk/def/durable/v0`, `0.1`, class `-`; `durablePurge` is `C`
     (`00:220`). The registry of namespaces per scope and tenant (decision 26): `Declare`;
     create and migrate what a mounted generation adds, expand-only and before its
     verdict, and revoke and delete what a committed generation drops (decision 28); and
     `Purge(scope, tenant)`. `00:220` and plugin:203 read "reconcile from committed
     generations" and `Purge(plugin, tenant)`, and this change edits both to the scope
     of decision 26 and the order of decision 28; `03:74` follows in group 1. The
     applied version of a schema is recorded in the registry and in the schema's own
     version table (decision 8). The package also declares the type of `Spec.Durable`
     (decision 3). Fake: in memory, with the applied versions settable by the test.
     Suite: a namespace declared by a mounted row is created before the row's view
     becomes available; nothing is deleted before the commit that drops it (`03:87`);
     disable keeps, remove detaches and purge drops (`00:335`); a purge is dispatched to
     the declared reconciler of each kind for that scope and tenant alone; a purge of a
     kind with no declared reconciler blocks and names the kind; leader hand-over
     leaves no namespace half-made. That a purge leaves every other namespace untouched
     (`07:1501`) is asserted by each provider's suite (decisions 10, 11, 12, 13 and 16)
     and by X7.
   - **Purge by the owner of each namespace kind** (decided under the owner's delegation
     of 2026-12-05). `durable` drops schemas, roles and grants itself, through
     `migrationSql`. Every other namespace kind is reconciled by its provider, "by the
     owner of the namespace kind" (`00:435`): each provider of `kv`, `blob`, `jobs`,
     `events` (the acknowledgements of decision 12) and `secrets` takes `durable` in a
     `When` sub-fiber and there `Declare`s its kind with a reconciler that creates a
     namespace of that kind and purges one for a scope and a tenant, in its own store
     and under its own role. `durable` accepts a `Declare` only for a kind of a key that
     the registrant's `Provides` holds, which it reads through `moduleTable`, and one
     reconciler per kind; it refuses a second while the first is registered, and the
     registration leaves with the registrant's fiber. `durable` calls each reconciler
     with a context that carries the handle of the tenant concerned, which it mints
     through `tenantMint` (`00:330` names it among the mint points in this change; a
     handle is never a string argument), dispatches each purge to the declared
     reconciler, and a third-party provider of a kind declares its own, so objects in an
     object store, or in X2's filesystem, are reached by the row that holds them. On a
     role without a `durable` row the provider declares nothing and serves as before.
     Options: (a) `Declare` and a reconciler per kind; (b) `durable`
     injects each durable-class key in a `When`; (c) `durable` deletes the rows of each
     kind through `platformSql`. Taken: (a), the `Declare` of `00:220` and plugin:203;
     (b) gives `durable` the consumer surface of every kind and no reach into a
     provider's store beyond it; (c) writes into the schemas of `kv-postgres`, `secrets`
     and the jobs provider, which `00:335` forbids, and cannot reach an object store.
   - Provider: `durable`, a leader on the worker role, in `aiops-base`. It injects
     `platformSql` (C) for its leadership and its registry, `migrationSql` (C) for the
     schema operations, `moduleTable` (C) for each row's declarations and `moduleSchemas`
     (C) for its migrations and migrator (decision 3), `tenantMint` (C) for the handles
     of its dispatch, and `composition`, from which it reads the rows mounted now and the
     committed generation (`07:386`; decision 28). `03:74` and `03:89` gain the last five
     in group 1. Its own schema `durable` is the first it applies (decision 28).
     Upstream: none.
   - **Leadership** (decided under the owner's delegation of 2026-12-05) is a PostgreSQL
     advisory lock taken through the session lock of `platformSql`. Options: (a) the
     lock; (b) leader election through `jobs`. Taken: (a). `03:413` allows either, and
     (b) is a bootstrap cycle, since the jobs provider's schema is applied by
     `durable`.
   - **Handover during a migration** (2026-12-21, decided under the owner's delegation of 2026-12-05).
     The lease, role changes, migrations and registry writes use different
     connections. Dropping the lock session does not roll back a transaction on
     another connection. `durable` carries the lease on those transactions with
     `driver.WithLease`. Each takes a shared transaction lock on the two halves of
     the lease key in PostgreSQL's separate two-integer advisory namespace, then
     checks the original session at entry and before commit. A failed check rolls
     back. After taking the bigint session lock, a successor must pass the matching
     exclusive transaction lock before it can act. Thus even a session loss after
     the last check cannot let the successor overtake an unresolved commit.
     Checking the connection alone leaves that race; a persistent epoch table
     would need to be available before the first schema exists and readable by
     each of the three logins. Neither an extra table nor wider grants are needed.
   - **Migrator and version boundaries** (2026-12-22, decided under the owner's delegation
     of 2026-12-05; it replaces the note of 2026-12-21, which had `durable` write policies
     and grants on a migrator's schema, against decisions 24 and 27).
     `moduleTable` serves declarations and the catalog; it strips migrations and
     the static migrator from its copy, leaving `moduleSchemas` as the only
     execution path. The leader requires the manifest flag and the `moduleSchemas`
     value to agree. It runs a static migrator once for each version, each in a
     migration transaction of its own with raw transaction access for the provider, and
     records the version there; a recorded version is not run again. On such a schema it
     writes no policy, checks no catalog against the tables and grants nothing but
     `SELECT` on the version table: the migrator grants the role it is given. A schema
     made from SQL files gets forced tenant policies, their check and the table data
     rights in the transaction of its version, and again at a version that is already
     recorded. The version table is read-only to the plugin role in both, that of
     `durable` itself included, whose role has write rights on its registry tables alone.
     The note of 2026-12-22 on the expansion of each module has the options.
   - Consumers that prove it: in group 1, a toy stateful row of the test release under
     `test/dist/plugins/` that declares a schema and takes `durable` in a `When` to
     declare a toy kind with its reconciler, which `deflint` counts (decision 6) and the
     dispatch cases of decision 43 use; the providers of `kv` and `jobs` in group 2, of
     `events` in group 3, and of `secrets` and `blob` in group 4, each through
     `Declare`; and `reload-socket` through `durablePurge` in group 7 (decision 32).
     `sql-postgres` reads the version tables, not `durable` (decision 8).
     `composer`, `tenant-lifecycle` and `plugin-manager` follow at S4b, S4a and S6a
     (plugin:203).

10. **`kv`.**
    - Definition: `sdk/def/kv/v0`, `0.1`, class `-`, `remote: callback`, `durable: true`.
      Small keyed state with TTL under the caller's tenant and scope prefix (decision 26),
      with a form that writes in the caller's `Tx` (one of the four participants,
      `00:265`). An expired entry is never returned. `kv.Bound` waits for S4a.
    - Fake: in memory (`07:1457`), joining a `Tx` through `AfterCommit` as the fake of
      `jobs` does (`07:1458`); it imports only the driver-free `sdk/def/sql/v0`
      (decision 22). Suite: TTL; the tenant prefix; a rollback leaves nothing written;
      the residue test of `07:1501`, which purges one scope of one tenant through the
      provider's declared reconciler (decision 9), finds nothing of it, and finds the
      entries of another scope and of another tenant unchanged; the sweep reaches the
      expired entries of two tenants under the maintenance role (decision 8);
      `Drained()` false while an expired entry is left (decision 29). The purge through
      `plugin purge` is group 7's (decision 33).
    - Provider: `kv-postgres` (schema `kv_postgres`, `00:358`), injecting `sqlDriver`
      (`03:104`), `moduleTable` (C) for the caller's scope, `drained` (C) for its
      registration (decision 30), and `durable` in a `When` to declare its kind (decision
      9), on the base allow-list. Its reads and its writes outside a caller's `Tx` run
      in its own transactions under its role and the caller's handle, and its sweep of
      expired entries under its maintenance role (decision 8). `03:104` gains the three
      in group 2. Upstream: pgx.
    - Consumer that proves it: the jobs provider, which keeps the token bucket per
      tenant and kind in `kv` (`03:411`).
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05). It replaces the note of 2026-12-21. `kv` stays at 0.1, which is not on
      `main`.
      - `kv.KV` has `Get`, `Set`, `Delete`, `SetTx`, `DeleteTx`, `Sweep` and `Drained`.
        `SetTx` and `DeleteTx` stamp the tenant of the transaction and join its commit. A
        TTL of zero means no expiry, a negative one is `ErrInvalidTTL`, an empty key
        `ErrKeyRequired` and a call without a tenant handle `ErrTenantRequired`. A nil
        value is stored as an empty one, in every provider and in the fake.
      - **`Drained()`** is on the interface and counts every entry, live and expired, of
        every scope and tenant (decision 29). It is the one method that answers after the
        release, since it takes no lease on the provider (decision 30).
      - **The sweep runs on its own.** `kv-postgres` removes the expired entries of every
        tenant under its maintenance role each `sweepEvery` of its row config, one minute
        by default, in transactions of at most 10,000 rows that pass over a row that a
        writer or another replica holds. A sweep that fails is logged and runs again at
        the next tick. An index over the expiry serves it; version 1 of the schema gains
        it, since no release has that version. Options: (a) a loop in each provider; (b) a
        periodic job; (c) `Sweep` alone, for a caller. Taken: (a); the jobs provider needs
        `kv` (decision 11), so (b) is a cycle, and (c) needs a caller that no text names.
        `Sweep` stays on the interface, so that the expired entries can go at once before
        a swap (decision 29) and a missing sweep cannot pass the suite by type assertion.
      - `kv-postgres` resolves the caller's scope through `moduleTable`, keeps the rows in
        `entries` with the primary key `(tenant_id, scope, key)`, runs reads and writes
        through `driver.InTx` and joins a caller's `Tx` through `driver.As`.
      - **The suite** takes an environment from its `Mount`: the rows of two plugins, each
        with a schema, and of one instantiable plugin under two artifacts (decision 26),
        their transactions, the clock, the declared reconciler, the registered
        `Drained()`, its answer from a disposer, and the two roles of the provider. It
        runs on the fake, on `aiops-test/kv-test` and on `kv-postgres` itself: its
        `TestConformance` mounts the row over `sqlfake` and fails, naming the variable,
        with no `AIOPS_TEST_DSN`, and `TestKVPostgresSuiteOnDSN` runs it beside
        `sql-postgres`, `sql-platform` and `durable`, where the callers have roles of
        their own and a purge goes through `durablePurge`. A build of the release runs
        the suites of its plugins, so it needs the DSN of decision 37 too, and the exit
        jobs of S2a and S2b, which build one, start the test stores (decision 55).
      - `aiops-test/kv-test` takes `durable` in a `When` and declares the kind `kv` with a
        reconciler that logs the operation, the scope and the tenant, for the dispatch
        cases of decision 43. It is a consumer of `moduleTable` and `drained` in the test
        distribution alone: without the scope of its callers a purge of a scope would drop
        nothing, and a swap away from a provider with no registration fails closed.

11. **`jobs`.**
    - Definition: `sdk/def/jobs/v0`, `0.1`, class `P`, `durable: true`. Handlers as
      effects; `EnqueueTx(tx, ...)` stamps the tenant of `tx`, and refuses a `tx` with
      no tenant until the platform form of rule 4 (decision 8); unique, delayed and
      periodic jobs, priority, cancel and snooze; leadership as a capability (`00:216`;
      `03:106`, `:413`). Fake: in memory, joining a `Tx` through `AfterCommit`, with a
      manual clock. Suite: as `07:1499` lists, plus `Drained()` (decision 29), the
      one-process form of ADR-045's replica case below, and the residue test for job
      kinds (plugin:484; `07:1501`): a purge of one scope of one tenant through the
      provider's declared reconciler leaves no job of that scope's kinds in any state,
      and the jobs of another scope and of another tenant unchanged; `EnqueueTx` on a
      `tx` with no tenant refused; each run of a periodic schedule inserted under the
      tenant of the handle it was registered with and delivered with that handle, and a
      periodic registration with no handle refused, naming rule 4 (below).
    - **Periodic schedules and rule 4** (decided under the owner's delegation of
      2026-12-05). The leader of the jobs provider inserts the runs of a periodic
      schedule outside any caller's `Tx` (`03:413`), so the refusal of `EnqueueTx` does
      not reach them. A periodic schedule is registered as an effect with the
      registrant's context, and that context must carry a handle: the provider records
      the handle's tenant with the schedule, inserts each run under it as `EnqueueTx`
      stamps a job, and mints the handle of each delivery from that column (plugin:401);
      a registration with no handle is refused and names rule 4. Tenant cron rows become
      such schedules, keyed `(tenant, plugin, schedule_id)` (`03:413`); the platform
      fan-out schedules under `platformSql` (plugin:401) are the platform form of rule 4
      and land with it at S4a (decision 8). Options: (a) as above; (b) refuse every
      periodic registration until S4a; (c) a periodic run with no tenant at S3. Taken:
      (a); (b) drops the periodic jobs that `00:216` and the suite of `07:1499` keep, and
      (c) writes the tenant-less job that rule 4 reserves to `platformSql` (`07:871`).
    - Provider: the River-backed provider in `aiops-base`, on the base allow-list,
      injecting `sqlDriver`, `tenantMint`, `kv` and `clock` (`03:106`), `moduleTable` (C)
      for the job-kind prefix of the caller, `drained` (C) for its registration
      (decision 30), and `durable` in a `When` to declare its kind (decision 9); `03:106`
      gains the three in group 2. River is imported only in its directory (`00:52`). Its River client
      runs on the pool of `sqlDriver` under the jobs role, and its doorbell on a
      connection of its own (decision 8). It dispatches through a revocable handler
      table, and a job of an unowned kind snoozes (`00:264`). It takes River's leader
      election, and its finished jobs get River's cleaner (decision 24). Its schema is
      River's, applied by `durable` through River's own migrator before the row's
      `sqlDriver` is available (decisions 27 and 28). Upstream: River v0.51.2, five
      modules, linked unmodified under L8.
    - **The provider's id** (decided under the owner's delegation of 2026-12-05; a
      legal point, decision 53). The row merges under the role id `jobs-queue`, in the
      directory `plugins/jobs-queue`, unless River's mark policy is read and clears the
      suffix before the row merges; River's name stays where its register entry lists
      it as an importer. Options: (a) the role id until cleared; (b) keep `jobs-river`,
      recording that no policy was found; (c) ask the mark's owner for written
      permission and keep `jobs-river` once granted. Taken: (a), the conservative
      fallback that ADR-054 decision 24 writes ("merges only once cleared or under a
   role id"): no mark policy was found on River's web site on 2026-12-07, and an
   entry with no policy read stays `needs-approval` (licence:257). (c) is listed for
      the owner. The texts that name `jobs-river`, the allow-list entry of
   `tools/upstream-components.yaml:1340` and ADR-054 decision 10's table are edited in
      the commit that adds the row. This ADR names the provider "the jobs provider"
      from here on.
    - **Queues and kinds** (`03:584` A2; decided under the owner's delegation of
      2026-12-05). A job kind is the job-kind prefix of the plugin's durable namespace,
      a dot and a name, and each kind declares one of the eight queue classes of `03`
      §8.2; the queue is `<cohort>.<class>`, with `platform.<class>` for tenant-less jobs
      from S4a (decision 8). A single-process site has one cohort. Options: (a) as
      above; (b) one queue per kind. Taken: (a), which keeps queues shared across
      plugins as `00:52` and `03:394` intend; their words "per job kind" and
      `<cohort>.<kind>` name what is now a class, so `00:52` says `<cohort>.<class>` in
      this change, and `03:394` and the header of its table in group 2.
    - **The bucket rate** (`03:602` A20; decided under the owner's delegation of
      2026-12-05). The jobs provider checks the token bucket of the job's tenant and
      kind in `kv` when a job starts, and jobs over budget snooze (`03:411`). At S3 the
      rate comes from the row config of the jobs provider, as no writer of
      `TenantLimits` exists; from S4a the owner of `TenantLimits`, `tenant-directory`,
      sets it for a tenant and a queue class with `Limit` of `jobs`, and the provider keeps
      it in its own `kv` entry (edited 2026-12-23 by ADR-065 decision 15: an entry of `kv`
      belongs to its caller, so `tenant-directory` cannot write one that the jobs provider
      reads). The clause of `03:602` gains the S3 source in group 2. Options: (a) as above; (b) no bucket until S4a. Taken: (a),
      since the bucket is S3's (`03:602`) and (b) leaves the only fairness mechanism
      unbuilt.
    - **ADR-045's replica case** (decided under the owner's delegation of 2026-12-05).
      The jobs suite runs two clients in one process, a handler absent on one and present
      on the other, and verifies eventual progress, as s0-criteria:293-296 probe it; the
      case across replicas is S4b. Options: (a) as above; (b) a multi-replica test at
      S3. Taken: (a); the exit is "on one process".
    - Consumers that prove it: the events provider (`03:107`) and the test load row of
      decision 40.
    - **Provider note of 2026-12-22.** The provider is `aiops/jobs-queue`, on River
      v0.51.2, unmodified; it replaces `aiops/jobs-river`, a queue of the project's own
      that imported no River and had taken its place in group 2. The note "`jobs-queue` on
      River" at the end of this record says how it is built.
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05). It replaces the note of 2026-12-21. `jobs` stays at 0.1, which is not on
      `main`.
      - The registration of a handler is `Handle`, so that the static definition lint does
        not take the service for a registry that needs `Inventory()`; it is an effect of
        the caller's fiber.
      - **`Schedule(c, ctx, s)` takes a context.** `c` owns the effect and `ctx` carries
        the handle, as in `Enqueue`. The kernel makes the context of a fiber from
        `context.Background()` and lets no one put a value in it, so "that context must
        carry a handle" refused every registration. Options: (a) as above; (b) a kernel
        scope that `tenantMint` writes; (c) a handle field in `Schedule`. Taken: (a); no
        S3 row would write the scope of (b), and (c) is not a context that carries a
        handle.
      - `Schedule` has the caller's `ID`, the `schedule_id` of `(tenant, plugin,
        schedule_id)`, and a second registration of one is `ErrScheduleTaken`. `Drained()`
        is on the interface (decision 29) and is the one method that answers after the
        release. A kind that the caller does not declare in `Spec.Durable` is
        `ErrKindUndeclared`, and two plugins may use one name.
      - `Priority` runs from 0, the default, to 3, the highest; `MaxAttempts` 0 is the
        provider's default. A failed attempt is tried again after a backoff, and the last
        one ends the job as discarded, which is final. A unique key holds while its job is
        not final, a running one included.
      - **`SnoozeFor(d)`** is an error that a handler returns to end its attempt uncounted
        and to run again after `d`; the `deliver` handler of decision 12 needs it. A
        handler that calls `Snooze` on the job it runs gets the same, and a job that
        another process runs is `ErrRunning`. Options: (a) an error value that `Snoozed`
        reads; (b) a result type for `Handler`; (c) `Snooze` alone. Taken: (a); (b)
        changes every handler for one case, and (c) needs the id and a call to the store.
      - **The cron expression is the definition's**, `ParseCron`: five fields of numbers
        in UTC. When both day fields leave values out, a day that matches either one
        matches, as in cron, and an expression that no date matches is refused. Options:
        (a) one parser in the definition; (b) one in each provider. Taken: (a), so a swap
        of the provider moves no run. A minute in which no process leads is not made up
        for; the periodic jobs of `03` section 8.2 are reconcilers, which bear it.
      - **The suite** takes an environment from its `Mount`: the consumers with their
        declared kinds and their transactions, the clock, the declared reconciler, the
        registered `Drained()`, its answer from a disposer, and a second provider over the
        same store. That second provider runs ADR-045's replica case and the hand-over of
        the leadership. A provider is mounted with one worker for each queue class, so
        that the priority can be seen.
      - The fake inserts a job in `AfterCommit`, so no job runs before its transaction
        commits. `aiops-test/jobs-test` passes the suite too, with a store of its own,
        since the gate refuses a binary that links a fake (ADR-060 decision 58). It
        registers `Drained()` and declares the reconciler of the job kinds, and is a
        consumer of `moduleTable` and `drained` in the test distribution alone.

12. **`events`.**
    - Definition: `sdk/def/events/v0`, `0.1`, class `P`, `durable: true`. `EmitTx(tx,
      event)` is durable in the caller's transaction and stamped with its tenant, and
      refuses a `tx` with no tenant until the platform form of rule 4 (decision 8);
      ordered per `(tenant, seq)`; at-least-once `Subscribe` as an effect (`00:216`).
      Fake: in memory, joining a `Tx`; it imports only the driver-free `sdk/def/sql/v0`.
      Suite: as `07:1500` lists, `Drained()` included; the relay reaches the events of
      two tenants while a caller's role sees only its own (decision 8); and the residue
      test for acknowledgements (`07:1501`): a purge of one subscriber's scope of one
      tenant through the provider's declared reconciler leaves none of its
      subscription and acknowledgements, and those of another scope and of another
      tenant unchanged; `EmitTx` on a `tx` with no tenant refused.
    - **The outbox belongs to the definition** (decided under the owner's delegation of
      2026-12-05). The outbox table and its `SECURITY DEFINER` write functions are a
      namespace of the `events` definition, of the kind that decision 26 names
      definition-owned: their SQL ships in `sdk/def/events/v0` as data, every provider of
      `events` declares that one namespace by reference to the definition, and the
      `durable` leader creates it under the migration owner when the first provider of
      `events` is mounted, before the verdict of its generation (decision 28). The
      functions are owned by a writer role of the namespace, which the leader creates
      with it, which holds only the rights the functions need on the outbox tables and
      which the tenant policy binds like any plugin role. PostgreSQL lets a role create
      a function as, or give one to, another role only when it can `SET ROLE` to that
      role and that role holds `CREATE` on the schema, and lets only the owner or a
      holder of the grant option grant `EXECUTE`, so the leader creates the namespace in
      three steps: a role transaction creates the writer role and grants it to the
      migration owner with `SET` and without `INHERIT`; a migration transaction creates
      the schema and its tables, grants the writer role its rights and `CREATE` on the
      schema, runs `SET LOCAL ROLE` to the writer role, creates the functions, grants
      `EXECUTE` on them to the migration owner with the grant option, returns to the
      owner and revokes the writer role's `CREATE`; and a role transaction revokes the
      writer role from the migration owner. From then on the migration transaction that
      mounts or drops a provider of `events` grants or revokes `EXECUTE` for that
      provider's role as the migration owner, through the grant option. Each provider's
      two roles, which the leader creates when the row is mounted though the provider
      has no schema of its own (decision 23), are granted their execution, the rights of
      the relay and the policy of decision 8 when the row is mounted, before the
      verdict, and lose them after the commit that drops the row. The namespace is kept
      whether or not a provider of `events` is composed, and no purge of a plugin drops
      it; dropping it waits for ADR-042, and S3 never does. The namespace's version is
      the version of the SQL that the definition ships, a number that this data
      carries, recorded with its catalog digest in a version table of the namespace as
      for any schema (decision 8). A later minor of `events` that changes it adds
      expand-only files, which the leader applies in a migration transaction when it
      mounts the first provider built on that minor, before the verdict of its
      generation (decision 28); a write function that changes is made again by the
      three steps above, so the writer role holds `CREATE` and its `SET` membership in
      the migration owner for those transactions only; and a contract change waits as
      decision 28 says. The schema keeps its name
      `events_outbox` (`00:358`), and check 1 refuses a schema entry whose derived name
      equals it (decision 27). The `events` suite asserts that a provider mounted at run
      time can call the write functions and that a role that is no provider of `events`
      cannot.
    - **Acknowledgements** (decided under the owner's delegation of 2026-12-05). The
      namespace also holds each subscriber's subscription and acknowledgements, as rows
      keyed by the subscriber's scope (decision 26) and tenant, which a provider reads
      through `moduleTable`. They are a namespace kind of `events`: each provider of
      `events` declares it with a reconciler (decision 9) that purges a scope's
      subscription and acknowledgements for a tenant, so the residue and purge cases of
      decision 33 cover them. `events-outbox` keeps the `deliver` jobs of `03:121` and
      `03:404`, of its own job kind and its own prefix, each enqueued in the tenant's
      own transaction (decision 8); a job's arguments and unique key name the event and
      the id of the subscription row, never the subscriber's scope, so no job names a
      scope. A `deliver` job whose subscription row is gone ends with no delivery, and a
      finished one leaves with River's cleaner (decision 24) as any job of
      `events-outbox` does. `03:121` and `03:404` say "subscription" for "subscriber" in
      group 3. Options: (a) as above; (b) deliveries as jobs of the subscriber's kinds,
      purged with the job kinds; (c) `deliver` jobs that carry the subscriber's scope,
      purged by the reconciler of `events` through a delete of the jobs provider. Taken:
      (a); a delivery's state is the relay's, which `07:870` makes the one thing that
      differs between providers, (b) would give that state to the jobs provider, and (c)
      needs a delete by argument that no definition of `jobs` offers. Options for the
      outbox: (a) as above; (b) the schema stays owned by the plugin `events-outbox` and
      a replacing provider is granted its functions; (c) each provider has its own
      outbox and `Drained()` alone makes a swap safe. Taken: (a). It keeps "every
      provider writes the same outbox table and differs only in the relay, which is what
      replacing the `events` provider means" (`07:870`; `00:52`; plugin:268) and the one
      owner per schema of `00:335`; (b) ties a third-party provider to a first-party
      plugin's schema and is broken by a purge of `events-outbox`; (c) contradicts
      `07:870`. `00:335` is edited in this change, and `03:120` and `07:869`, which say
      the providers own the functions, in group 3.
    - Provider: `events-outbox` (outbox plus a `LISTEN/NOTIFY` doorbell), injecting
      `sqlDriver`, `tenantMint` and `jobs` (`03:107`), `moduleTable` (C) for the
      identity of a subscriber's acknowledgements (decision 3), `drained` (C) for its
      registration (decision 30), and `durable` in a `When` to declare the kind of the
      acknowledgements (decision 9); `03:107` gains the three in group 3. Its relay reads
      the outbox under its maintenance role and enqueues each `deliver` job in a
      transaction under the handle of the event's tenant, and its doorbell runs on a
      connection of its own (decision 8).
      Upstream: pgx. The release's allowed set of `events` stays `[events-outbox]`; `events-nats`
      joins it on the ADR-007 trigger (`00:605`).
    - **The second allowed provider of the exit** (decided under the owner's delegation
      of 2026-12-05) is the test-only plugin `aiops-test/events-poll` under
      `test/dist/plugins/`: the same outbox through `sqlDriver`, a polling relay and no
      doorbell, listed in the allowed set of the test release only. Options: (a) that
      test provider; (b) build `events-nats` at S3; (c) a second row of `events-outbox`
      with other config. Taken: (a). (b) breaks the trigger of `08:669` and `00:605`
      and adds an upstream before its trigger; (c) is not a second provider.
    - **Provider note of 2026-12-22.** The provider is `aiops/events-outbox`, on the outbox
      of the definition. It replaces `aiops/events-store`, which kept one state for each
      event in a schema of its own until `durable` made that outbox. The note "`events-outbox`
      on the outbox of the definition" at the end of this record says how it is built.
    - Consumers that prove it: the test load row and the exit's subscriber (decision
      42); the first product emitter is S5.

13. **`secrets`.**
    - Definition: `sdk/def/secrets/v0`, `0.1`, class `P`, `remote: callback` (read-only,
      own scope). `Get(ctx, name)` scoped `(tenant, calling plugin, name)`, the caller
      read through decision 3 (`00:218`; `03:111`); for a row under an installed
      artifact's group the scope is the artifact's (decision 26). `secrets.Bound` waits
      for S4a.
    - **Writes and DEKs** (decided under the owner's delegation of 2026-12-05). The
      definition also has `Put` and `Delete` in the caller's own scope; a plugin can
      never name another plugin's scope. A tenant's DEK is created on first use on a
      self-host; in hosted the create saga makes it (`00:433`). The operator's write of
      a secret arrives with `admin-api` at S4a. Options: (a) as above; (b) writes only
      through `admin-api` from S4a. Taken: (a). The suite must write to read, `pii`
      keeps its own salt in `secrets` at S5, and own-scope writes widen no scope.
    - Fake: in memory, seedable. Suite: `Get` after `Put` in the own scope; a plugin
      cannot read another plugin's secret (`07:1502`); two rows of one plugin under two
      artifacts' groups each read only their own artifact's secret; a ciphertext changed
      after writing is refused; a ciphertext copied unchanged into another scope's or
      another name's row of the same tenant is refused; a provider handed another
      fiber's context through a method argument cannot read that fiber's secret
      (decision 3); a `Get` under a context with no handle reads nothing, so no path of
      the view mints for a caller (decision 38); the residue test (`07:1501`): a purge
      of one scope of one tenant through the declared reconciler (decision 9) leaves
      none of its secrets, and those of another scope and of another tenant unchanged.
    - **The additional data** (decided under the owner's delegation of 2026-12-05). Each
      secret is sealed with AES-256-GCM under its tenant's DEK with the tenant, the
      scope, the name and the DEK id as additional data, so a ciphertext opens only in
      the row it was written for. Every secret of a tenant is under one DEK (`00:354`,
      `:377`), and a session that can write `secrets.secret`, a participant of
      `sqlDriver` through the runtime login's membership or a reached database, could
      otherwise move one plugin's ciphertext into another plugin's row. Options: (a) as
      above; (b) no additional data, the scope kept by the row's key alone. Taken: (a),
      the scope isolation of `00:377` and `07:1502` when the database is reached.
    - Provider: `secrets` (schema `secrets` with `secret` and `tenant_dek`, `00:354`),
      injecting `sql`, which reaches its own schema through its typed operations (the
      convention of `03:47`, decision 6), `kek` (C) (`03:111`), `moduleTable` (C) for the
      caller's scope, `tenantMint` (C), which its resolver uses (decision 38),
      `configRefsResolvers` (C), which it needs to register that resolver (decision 38),
      and
      `durable` in a `When` to declare its kind (decision 9), with envelope encryption on
      the standard library's AES-256-GCM. `03:111` gains the last five in group 4.
      `tenants` and `audit` join at S4a and S5 (decision 6). Upstream: none.
    - Consumers that prove it: `config-refs` through decision 38, and the remote
      callback of decision 39.
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05).
      - `Get` of a name that the scope does not hold is `ErrNotFound`, and so is one of a
        name that another scope or tenant holds. A stored secret that does not open is
        `ErrDamaged`. `Delete` of what is not there is no error, as in `kv`. A name is 1 to
        512 bytes of UTF-8 with no control character, which the fake and the provider check
        with one function.
      - The scope is read once for each view, from the row that the view is resolved for.
        The case of a dispatcher that kept a registrant's context stands beside the suite,
        in the tests of the row.
      - The first `Put` of a tenant makes its data key in a transaction of its own. When
        that insert fails, the row reads the key again and takes the one that is there, so
        two first writes, on one replica or on two, end with one key. Alternative: a lock
        for each tenant, which holds a connection for a race that happens once.
      - **A data key that does not open is kept**, and `Put` fails with `ErrDamaged` and
        the reason of `kek`. A site that starts with another `kek-key` file therefore
        writes no secret of a tenant that has a data key until it has the file back.
        Alternative: a new key, which leaves every earlier secret of the tenant under a key
        that no row holds.
      - An open data key serves for one minute from its first use, as `03:481` asks. A sweep
        clears it within fifteen seconds of that, and the unload of the row at once. It is
        found by its tenant and by the wrapped bytes in the store, so a key that was changed
        there is asked of `kek` again.
      - A purge of a scope leaves the data key of the tenant, which its other scopes are
        under. Removing it is the part of the row in the delete saga of a tenant (`00:435`).
      - `kek_key_id` of `tenant_dek` is what `KeyID` of `kek` reads from the wrapped key.
        Nothing reads the column before the rewrap of P2.
      - The resolver of decision 38 is registered as the last act of `Apply`. A name that
        the scope does not hold is an unresolved reference, and every other failure, a
        secret that does not open included, is one of the store.
      - `aiops-base` holds `kek-local-file` and `secrets` in the roles `edge`, `api` and
        `worker`, and `kek`, `secrets` and `configRefsResolvers` are required keys (decision
        35). From here a server profile that composes `aiops-base` boots only with the file
        `kek-key` in the directory of `--refs-dir`.

14. **`kek`.**
    - Definition: `sdk/def/kek/v0`, `0.1`, class `PC`, `durable: true`. `Wrap` and
      `Unwrap` of a tenant DEK. Fake: in memory. Suite: `Wrap` then `Unwrap` returns the
      DEK for the same tenant; a tampered or truncated blob is refused (`07:1502`);
      `Drained()` (decision 29), which for `kek-local-file` stays false after a `Wrap`,
      a restart of the provider in place and a restart of the process. The KMS clause
      runs from P2.
    - Provider: `kek-local-file`, injecting `drained` (C) for its registration (decision
      30), which `03:112` gains in group 4, with a 256-bit key read from the file its
      row config names through a `file:` reference. It refuses its load
      when the file is missing, naming the file; the deployment writes the file (the test
      harness at S3, compose and Helm from S7). Upstream: none.
    - **Note of 2026-12-29 on the form of the key** (decided under the owner's delegation of
      2026-12-05). The file has the 32 bytes as they are, as before, or their standard base64
      of 44 characters, for a store of secrets that takes text alone. The length tells the two
      apart, both give the same key and the same key id, so a site may go from one to the other,
      and a text that does not decode to exactly 32 bytes is refused, so no key gets shorter by
      its text. A password of 32 characters is taken for the bytes, as it always was, and the
      install page says not to use one. Alternatives: a second field of the row config
      for the text, which the deployment then has to choose; and hexadecimal too, which adds a
      form and no store that needs it. The set-up scripts go on to write the bytes.
    - Consumer that proves it: `secrets`.
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05).
      - `kek.KEK` has `Wrap`, `Unwrap`, `KeyID` and `Drained`, and `07:738` gains the last
        two. `KeyID(wrapped)` reads the id of the key from the wrapped key, for the column
        of `secrets` that decision 29 names, so the id and the bytes cannot disagree.
        Options: (a) as above; (b) `Wrap` returns the id too, which changes a signature
        that `07:738` fixes. Taken: (a).
      - A wrapped key of `kek-local-file` is a format byte, eight bytes of an HMAC-SHA256 of
        a fixed text under the key, the nonce, and the data key sealed with AES-256-GCM;
        the format, the key id and the tenant, each after its length, are the additional
        data. So it opens for its tenant and under its key alone. A data key of no bytes is
        `ErrEmptyKey`.
      - The key file holds exactly 32 raw bytes, as the exit harness writes it, and no text
        form. A file of another length fails the row with its length and never its bytes.
        The row that the plugin's own bundle carries names no key, since an installed
        artifact holds no `${file:}` reference (ADR-060 decision 57) and a key written there
        would be public: it refuses its load until a layer of the site names the file.
      - The suite runs on the fake and on the row itself, with no database. The two
        restarts are cases of the row, `TestDrainedStaysFalseAcrossARestart`.

15. **`limiter`.**
    - Definition: `sdk/def/limiter/v0`, `0.1`, class `-`. Lease rows for money and
      concurrency in `limiter.tenant_lease` (`UPDATE ... RETURNING`) and per-replica
      buckets in memory sized at limit/N (`03:108`, `:417`, `:424`). Fake: in memory
      with a manual clock (`07:1455`). Suite: a lease is never granted past its limit
      under concurrent callers; a lease ends with its holder; the per-replica bucket
      refills on the manual clock; the tenant of the handle scopes every lease.
    - Provider: `limiter`, injecting `sql` (`03:108`), which takes a lease with the
      guarded update of decision 20, one statement that adds to the held amount only
      where the sum stays within the limit and returns the row, so no read and write of
      two callers can both take the last unit. `tenants` and `audit` join at S4a and S5
      (decision 6). Upstream: none; a rate library would need an ADR that edits
      `00:268` (ADR-054 decision 10).
    - **Its consumer** (decided under the owner's delegation of 2026-12-05) is a test
      consumer of the test release until `llm-gateway`, `agent-runs` and the tool rows
      of S8a and S8b. Options: (a) a test consumer; (b) defer `limiter` to S8a. Taken:
      (a); `08:700` names `limiter` in S3, and S8a depends on it.
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05).
      - `limiter.Limiter` has `Acquire`, which takes the caller's kernel context first, and
        `Allow`. A request names the lease, an amount, the limit and whether the amount is
        kept; a `Lease` has `Release(ctx, used)`, which leaves the used units charged. The
        units are the caller's. A daily budget is a name with the day in it. A limit is
        read at each request, so a lowered one refuses the next and accepts a release.
      - **A name belongs to the tenant, not to the caller.** `llm-gateway` holds the budget
        that `agent-runs` takes (`05:549`), so a lease is keyed by tenant and name, and
        `limiter` does not take `moduleTable` (decision 3 does not list it). Options: (a)
        as above; (b) a key by caller, which needs a second way to share. Taken: (a).
      - **A lease ends with its holder also when the process is killed.** A second table,
        `lease_holder`, has a row for each lease with the time at which it ends, and
        `00:358` gains it. The replica that granted a lease renews it every third of the
        `term` of its row config, one minute by default and three seconds at least. An
        `Acquire` first drops the expired holders of the name and gives back what they
        held, but for a kept lease, whose whole amount stays charged, since the money may
        be spent; it commits that also when it refuses. Options: (a) as above; (b) the
        counter alone, with the release as an effect of the holder's fiber, which keeps the
        slot of a killed worker for ever; (c) a counter of the live holders at each
        request, which is not the guarded update that this decision fixes. Taken: (a). The
        clocks of two replicas may differ by less than two thirds of the term.
      - The end of a lease is an effect of the fiber of the context that `Acquire` takes.
        When `limiter` or `sql` unloads in the same generation, its transactions are
        refused by the time the holder's disposer runs, so the lease ends with its term. A
        release that fails is made again by the row at its next renewals.
      - `limiter` injects `sql` and `clock`, since its suite runs on the manual clock, and
        the logger; `03:108` gains `clock`, which is open and a required key.
      - A bucket belongs to the tenant of the handle, or to the callers with no tenant. A
        replica serves its part of the rate and of the burst by `replicas` of its row
        config, an operator value until `composer` reports the replicas at S4b. A request
        that the whole burst covers and the part of a replica does not passes on a full
        bucket and leaves it in debt, so the rate holds and the request is not refused for
        ever.
      - The suite takes other replicas on one store from its `Mount`, each on a clock of
        its own: one whose clock stands still is a killed process. It runs on the fake, on
        the row over `sqlfake` (`TestConformance`, which fails with no `AIOPS_TEST_DSN`)
        and beside `sql-postgres`, `sql-platform` and `durable`
        (`TestLimiterSuiteOnDSN`). `TestLimiterOnDSN` kills a process that holds leases.

16. **`blob`.**
    - Definition: `sdk/def/blob/v0`, `0.1`, class `-`, `remote: callback`, `durable:
      true`. Objects under `aiops/<tenant>/<plugin>/` (`00:215`), where `<plugin>` is the
      caller's scope (decision 26). Fake: in memory, test only (DR-15, `08:1091`). Suite:
      the tenant prefix; the residue test of `07:1501`, which purges one scope of one
      tenant through the provider's declared reconciler (decision 9), finds no object
      under its prefix, and finds the objects of another scope and of another tenant
      unchanged; `Drained()`. `blob.Bound` waits for S4a.
    - Provider: `blob-s3` (S3 API), on the base allow-list, injecting `moduleTable` (C)
      for the caller's scope, `drained` (C) for its registration (decision 30), and
      `durable` in a `When` to declare its kind (decision 9); `03:105` gains the three in
      group 4. It dials the operator's endpoint from its row config, which is not a
      tenant-supplied URL (`00:450`).
    - **The S3 client** (decided under the owner's delegation of 2026-12-05). The
      choice between a client on the standard library and `aws-sdk-go-v2` (its `s3`
      service module) is made by measurement at the pin, in the commit that first
      links a client, by the rule of the oras-go entry
      (`tools/upstream-components.yaml:333-354`): the packages, lines and binary bytes a
      library adds, against the lines a standard-library client needs inside the cap of
      `blob-s3`, with none of the upstream's tests. The measurement and its conclusion
      are written into the register entry. Options: (a) `aws-sdk-go-v2`; (b) `minio-go`;
      (c) a standard-library client; (d) (a) against (c) by measurement. Taken: (d).
      (b) is out: its module name trips U1 on the refused entry `minio`
      (`tools/upstream-components.yaml:971-981`) and it moves two pins (decision 52). A
      customer's S3-compatible endpoint is the equal path to the bundled store
      (licence:53), and interoperability across implementations weighs on the library's
      side of the measurement.
    - The suite of `blob-s3` runs against SeaweedFS, open-source image, pinned by digest
      (decision 36). The id `blob-s3` stands under the stated exception of `00:268` and
      T9 (`08:1374`); "S3" in an id is licence Q14 (decision 53).
    - Consumers that prove it: a test consumer of the test release and the exit's
      third-party swap (decision 42); the first product consumers are S5 and later.
    - **Definition note of 2026-12-22** (decided under the owner's delegation of
      2026-12-05).
      - `blob.Blob` has `Put`, `Get`, `Delete` and `Drained`. A call without a tenant
        handle is `ErrTenantRequired`, an absent object is no error, and a nil value is an
        empty object. An object is a byte slice, held in memory whole, so a provider has a
        bound and refuses what is past it with `ErrTooLarge`; `blob-s3` has 64 MiB by
        default. Options: (a) as above; (b) a stream, which the callback of decision 39
        sends in one frame all the same and which no consumer before S5 needs. Taken: (a);
        a stream can join in a later minor.
      - **A key** is 1 to 512 bytes of UTF-8 with no control character and none of the two
        noncharacters that no XML list can hold, and none of its segments is empty, `.` or
        `..`, which a store or a proxy may resolve to another key. A segment has 255 bytes
        at most: the first run on SeaweedFS, the bundled store, refused a longer one with
        `KeyTooLongError`, since it keeps a segment as a file name. No segment is `.uploads`
        or ends in `.versions`: SeaweedFS keeps folders of its own under these names, so it
        stores and gives such an object and lists none, and a purge left it while `Drained()`
        was true. `blob-s3` encodes the dots of a tenant with such a name. The suite holds
        every provider to it, and to other names of the kind, which are listed. Alternative:
        `blob-s3` encodes such a segment of a key too, and the names in the bucket are no
        longer the keys. So a key that the fake
        takes is one that a site can store. Alternative: `blob-s3` cuts a long segment, and
        the names in the bucket are no longer the keys. `blob.CheckKey` refuses
        every other with `ErrKey` for all providers. A store that keeps a key as a path may
        refuse `a/b` beside `a`, so no caller uses both.
      - `Drained()` is on the interface (decision 29) and lists `aiops/` for one object. It
        takes no lease on the row, and its connections outlive its registration (decision
        30). An empty list means drained, so an answer that is no list, is cut with no token
        or names an object outside the prefix is an error and never an empty list.
        A purge whose deletes the server takes, and which finds the same object first in the
        list a fourth time, fails; it holds the lock of `durable`, and went on for good.
      - The row dials nothing in its `Apply`: while the endpoint is away it stays ACTIVE and
        each call fails. It retries nothing, since every call is idempotent and the caller
        decides. A call that the server never answers ends three seconds after the row
        begins to unload, inside the drain deadline, past which the kernel takes a fiber for
        leaked and the process is replaced. A purge that ends so is run again.
      - The name of an object is `aiops/<tenant>/<scope>/<key>`, the tenant escaped as one
        segment. A bucket that keeps old versions keeps a purged object as one, which the
        row does not see, so the operator gives it a bucket without them.
      - **The client** is the standard-library one, option (c), by the measurement that the
        ADR-054 addition of 2026-12-22 on it records. No library is linked, so there is no
        register entry for the measurement to stand in.
      - The suite runs on the row over the store of `AIOPS_TEST_S3`, each case in a bucket
        of its own, since `Drained()` looks at the whole of one, and it fails and names the
        variable where there is none. The tests of the row also run it over HTTP on a server
        in the test, which checks each signature its own way; that run attests nothing. The
        build of a release that holds `blob-s3` runs the suites of its plugins, so it needs
        the object store as it needs the database (decision 55).

17. **`http`** (decided under the owner's delegation of 2026-12-05).
    - Definition: `sdk/def/http/v0`, `0.1`, class `P`. Routes as effects on the public,
      internal and edge listeners; the copy-on-write route table; 503 for a declared
      route whose owner is not ACTIVE (`00:264`; `03:109`). Fake: an `httptest` router
      (`07:1460`). Suite: a route effect registers and unregisters; 503 for a non-ACTIVE
      owner; no handler runs before the identity step; `ErrInactive` after dispose.
    - Provider: `http-server`, Go `net/http` only, owner of the `http/request` gate
      (`07:460`). At S3 it injects `composition`; it gains `tenantMint` and `authz`
      together with the `authz` definition at S4a, since it mints a handle only after
      identity and answers 401 before any handler until then, and `identities` (s) with
      the `identities` definition at S5, each a change of the plugin with a raised suite
      revision. Until both are injected it **fails closed**: a request to an ACTIVE
      owner's route is answered 401 before any handler, and no handler runs. `03:109`
      says so in group 5.
    - Options: (a) fail closed as above; (b) `http-server` with its full `Inject` and
      test providers of `identities` and `authz`, which needs both definitions at S3;
      (c) defer `http` to S4a or S5; (d) bring `identities` and `authz` forward to S3.
      Taken: (a). It keeps "every request is verified before its handler runs"
      (`03:171`) with no handler path to weaken, keeps `http` in S3 (`08:700`) and in
      the restart exit, and fixes no definition before its real provider; (b) and (d)
      move two definitions with no S3 provider, and (c) contradicts `08:700`.
      connect-go joins with `fleet` at S7 under its own entry; at S3 nothing links it.
    - **The orchestrator's probe** (ADR-059 decision 31) stays `run/status.json`, with
      its `phase` and `profile` fields (ADR-062 decision 16), until a route can run a
      handler; an HTTP probe is a route like any other. Options: (a) as above; (b) a
      probe route outside the identity step. Taken: (a); (b) would add an exception
      that no text writes. Where the worker role's "health only" route of `03:554`
      authenticates is decided with `identities` at S5.
    - Plugin vet: `http-server` joins the listener allow-list by an addition to ADR-062
      in group 5 (decision 21 there), and it builds its server in one `http.Server`
      literal with a non-nil `Handler`, so the rule of ADR-059 decision 52 stands.
    - Consumers that prove it: a test consumer that registers routes, and the load of
      decision 40.

18. **Telemetry: `metrics` and `tracer`** (decided under the owner's delegation of
    2026-12-05).
    - Definitions: `sdk/def/metrics/v0` and `sdk/def/tracer/v0`, `0.1`, class `-`,
      `remote: callback` (OTLP, `00:213`; decision 39), neutral types of `sdk/def`
      (`03:69`, `:343`). Each is never a `Need`:
      `metrics.For(c)` and `tracer.For(c)` return a handle that is a no-op until a `When`
      sub-fiber binds the provider, and series leave with the fiber (`07:388`). Fake: a
      recording handler and a readable registry (`07:1454`). Suite: per-fiber
      registerer pre-labelled `plugin` and `tenant`; the series of an unloaded fiber are
      gone; a no-op handle before binding; metric names follow
      `aiops_<area>_<name>_<unit>`.
    - Provider: `telemetry` in `aiops-core`, importing no upstream (ADR-054 decision
      23), reading `killSwitches` (`00:468`) and `moduleTable` (C) for the `plugin`
      label, a proxy row's own plugin id included (decision 3), which `03:69` gains in
      group 5. Consumers that prove it: the S3 providers, which record their own series,
      and the telemetry callback (decision 39).
    - **No exporter at S3.** The exporter is a row outside `aiops-core` that wraps the
      OTel SDK, on the base allow-list as an OTLP provider by an addition to ADR-054 and
      an edit of `00:268`, and lands with its first reader, the metrics and trace stores
      of the `dev` compose at S7 (`00:575`). Options: (a) no exporter at S3; (b) an OTLP
      row on the OTel SDK v1.44.0, which moves no pin; (c) the same at v1.48.0, which
      raises grpc-go to v1.85.0; (d) an exporter on the standard library. Taken: (a).
      Nothing is exported for a reader that ships later (`08:682`). `telemetry`'s
      kill-switch clause holds trivially at S3 and gains its export case with the row.
      The Prometheus client is not linked at S3. `log-export`, the log exporter of
      `aiops-core` (`03:69`; `00:276`), waits with the exporter for S7 for the same
      reason: its reader is the logs store of the `dev` compose; until then the kernel's
      logger writes as it does at S2b.
    - `health` and its provider `plugin-inventory` are S6a (`00:213`; `03:70`).

19. **`dialer` is S5** (decided under the owner's delegation of 2026-12-05).
    `dialer` and `dialer-guarded` land with their first consumer, the webhook notifier
    at S5, and the vet clause "no dial and no HTTP client outside `dialer`" binds from
    then (ADR-061 decision 38; harness:58). Options: (a) S5; (b) S3 beside `http`, which
    `00:217` groups with it. Taken: (a). `dialer` exists for tenant-supplied URLs
    (`00:450`), and no S3 row dials one: the database and the object store are operator
    endpoints. The step that builds `dialer` names the exceptions that pgx, the S3
    client and the operations plugin need, as ADR-061 decision 38 requires.

### The transaction contract and per-plugin roles (ADR-045)

20. **The operation catalog** (decided under the owner's delegation of 2026-12-05).
    A plugin declares its catalog with its schema in `Spec.Durable`. An operation is a
    value of a generic type of `sdk/def/sql/v0` built from a closed set of kinds over
    the tables of the plugin's own schema: insert, upsert on a declared key, get by key,
    update of declared columns by key, a guarded update by key, delete by key, list with
    equality and range filters on declared columns with one order and a limit, and
    count. The guarded update adds an input amount to a declared numeric column only
    where that column plus the amount stays at or below a declared bound column of the
    same row, in one statement that returns the row, or reports that the guard did not
    hold; it is the lease of `limiter` (`03:424`, "`UPDATE ... RETURNING`"; decision 15)
    and is in the first set of kinds, in group 1. Its input and
    output are Go structs whose fields map to columns. `sql-postgres` generates one
    statement per operation when the catalog is admitted, checks it against the applied
    schema, and binds every input field as a parameter. On a tenant table (decision 27)
    it writes `tenant_id` from the tenant of the transaction's handle on every insert
    and upsert, and admission refuses an operation whose input maps a field to
    `tenant_id`, so no caller value names a tenant (`00:330`). A need beyond the kinds
    is a new kind, a minor of `sql` reviewed as a definition change, never SQL text in a
    plugin. Opaque query capabilities (ADR-045 decision 2) are issued only to the
    consumers of `platformSql`, each over the tables of its own schema, and to the
    infrastructure participants. Options: (a) the declared kinds above; (b) opaque
    capabilities for every plugin; (c) reviewed SQL text per plugin. Taken: (a), as
    `00:265` words it ("the provider generates and binds the statements"); (b) is less
    reviewable, and (c) is excluded by the owner's decision of 2026-11-19.
    Note of 2026-12-24, under the same delegation: a filter reads the one input field that
    is mapped to its column, so a column has one filter in an operation. Two bounds on one
    column shared one value and found nothing; the catalog refuses them now. A window with
    a value for each end needs a filter that names its input field, which is a minor of
    `sql` when the first plugin needs one: no operation of S3 does. Alternative: that minor
    now, for no consumer.

21. **Catalog review and versioning** (decided under the owner's delegation of
    2026-12-05). The catalog is part of the schema declaration: its digest is in the
    manifest's `durable` entry and in the registry beside the schema version. A change
    of an operation is reviewed in the plugin's change with its schema; an operation
    that binary N-1 uses stays valid on schema N (expand-then-contract, `00:52`); a new
    kind is a minor of `sql`. `plugin check` and admission compare the manifest's
    digest with the code. Options: (a) as above; (b) a separate catalog version beside
    the schema version. Taken: (a); one version keeps one compatibility rule.

22. **pgx enters the module `sdk`** (decided under the owner's delegation of
    2026-12-05). The plugin-facing package `sdk/def/sql/v0`, with the keys `sql` and
    `platformSql`, the `Tx`, the operations and their results, carries no driver type
    and imports no driver. pgx v5 is imported by `sdk/def/sql/v0/driver`, which holds
    `sqlDriver`, `migrationSql`, the statement generator and the migration applier, and
    by the fake and the suite of `sql` (decision 8). The definitions that take a
    caller's `Tx`, `kv`, `jobs` and `events`, and their fakes and suites import only
    `sdk/def/sql/v0` (a suite takes the `Tx` it joins from its `Mount`), so the
    callback adapters of `kv` in `sdk/remote` and its client
    in `sdk/remotehost` (decision 39) link no driver, and the closed require lists of
    those two modules keep no pgx line: a package that pulls pgx into either fails the
    modfile check of `make check`. The require list of `sdk` gains pgx and the lines of
    its graph that the closed modfile check then lists, pgx v5.11.0 requiring
    `pgpassfile`, `pgservicefile`, `puddle/v2`, `golang.org/x/sync` and
    `golang.org/x/text` (`Makefile:653`; `ci.yml:150-152`;
    `tools/kernelcheck/main.go:534-541`), and from group 5, for its tests, the
    decompressor of the embedded engine (decision 55); `deflint` admits that one import
    in `sdk/def/sql/v0/driver`, the fake and the suite of `sql`, and the register entry
    of pgx gains its importers (decision 55). Options: (a) as above; (b) a driver
    interface of the project's own in `sqlDriver`; (c) `sqlDriver` in a separate module;
    (d) pgx in the package that declares `Tx`. Taken: (a). (d) brings pgx and its graph
    into `sdk/remote`, `sdk/remotehost` and every remote Go plugin that uses the `kv`
    callback. `00:263`, R2 (`07:60`) and the register's PostgreSQL exception put pgx in
    the SDK, and River's `InsertTx` takes a pgx transaction. ADR-045's question "whether
    the SDK still needs the driver's row and tag types" is answered: the plugin surface
    needs none, and `sqlDriver` needs `pgx.Tx` and a pool for River's driver. That edits
    `07:837`, which says pgx is imported "for row and tag types", in group 1.
    - **The layout of `driver/`.** A second Go package of a definition is outside the
      layout of ADR-060 decision 7, which `deflint` refuses as a stray
      (`tools/deflint/main.go:217-239`) and `kernelcheck lines` refuses as "a second
      package" (`tools/kernelcheck/main.go:769`). The addition to ADR-060 decision 7 in
      group 1 admits `driver/` beside `fake/` and `conformance/` for `sql` alone, and
      `internal/` for `tenants` alone (decision 7). `deflint` reads it with the rules of
      the definition package, the context first and no side door, with pgx as its one
      exception; `kernelcheck lines` counts it under a cap of its own, the line of
      `sdk/def/sql/v0` skipping it as it skips `fake` and `conformance` (decision 54);
      and the classes of `sqlDriver` and `migrationSql` in the `definition.yaml` of
      `sql` are held to the keys that `driver` declares by a `deftest.Agree` in the
      tests of `driver`, beside the one of the definition package for `sql` and
      `platformSql`. Options: (a) as above; (b) `sqlDriver` and `migrationSql` as a
      definition of their own, `sdk/def/sqldriver/v0`. Taken: (a); the four keys share
      one `Tx` and one dialect contract (`00:214`), and (b) splits one definition's
      version in two.

23. **The roles and their bootstrap** (decided under the owner's delegation of
    2026-12-05).

    | Principal | Created by | Holds |
    |---|---|---|
    | The migration owner, no login | The bootstrap file | `CREATE` on the database; every plugin schema, River's tables and the outbox namespace of decision 12; `EXECUTE` with the grant option on the outbox functions, and a `SET`-only membership in the outbox writer role only while the leader creates them (decision 12); no `CREATEROLE`, no `BYPASSRLS`; used only by the migration transactions of `migrationSql` (ADR-045:270). Its one member is the migration login |
    | The migration login | The bootstrap file | `SET`-only, `NOINHERIT` membership in the migration owner and nothing else; no `CREATEROLE`, no superuser, no `BYPASSRLS`. Only `sql-platform` connects as it, for the migration transactions of `migrationSql`, which run after `SET LOCAL ROLE` to the owner and apply the plugins' files (decision 8) |
    | The role-admin login | The bootstrap file | `CREATEROLE`, and so, as PostgreSQL 16 grants its creator, an `ADMIN`-only membership, with `INHERIT` and `SET` false, in each role it creates (the bootstrap sets its `createrole_self_grant` empty, so it gains nothing more); no membership in the migration owner or the platform role; no superuser, no `BYPASSRLS`. The `sql` suite asserts that it holds no `SET` or `INHERIT` membership in a role it created. Only `sql-platform` connects as it, for the role transactions of `migrationSql`, whose statements `durable`'s own code generates and which never run a plugin's file (decision 8) |
    | The platform role, no login | The bootstrap file | No `BYPASSRLS`. At S3 no cross-tenant operation exists, so it holds no grant and no policy admits it; the S4a ADR gives it the grants and the per-table policies that `tenant-lifecycle` needs, on the worker role only (`00:335`) |
    | The platform login | The bootstrap file | `SET`-only, `NOINHERIT` membership in the platform role and in the role of each bound consumer of `platformSql`, the latter granted by the `durable` leader with that consumer's schema, and from S4a in the role of each provider of `jobs`, `events` and `audit` that takes `sqlDriver`, granted by the leader with that role (ADR-065 decision 10); nothing else. Only `sql-platform` connects as it. A `platformSql` transaction applies the caller's own role for the platform tables of its own schema, so `durable` reaches its registry in schema `durable` as its own role and no other consumer reaches it, and applies the platform role only for cross-tenant work |
    | The runtime login | The bootstrap file | No table and no ownership; no superuser, no `BYPASSRLS`, no `CREATEROLE`; `SET`-only, `NOINHERIT` membership in the per-plugin roles, the maintenance roles and the jobs provider's role, granted by the `durable` leader; never a member of the migration owner or the platform role. `sql-postgres` connects as it |
    | One role per plugin, no login | The `durable` leader, through a role transaction, when the plugin's row is mounted: with its schema, or alone for a participant with no schema, such as a provider of `events` | Usage of its own schema and the rights on its own tables, applied with `SET LOCAL ROLE` by the `sql` view (`00:417`), under the tenant policy; no `BYPASSRLS`; for a provider of `events`, the grants of decision 12 |
    | A maintenance role per participant with a namespace of its own, no login | The `durable` leader, with the participant's role | The rights of the sweep, the relay and `Drained()` on that namespace's tables and nothing else, with the policy that admits it for every tenant there (decision 8); no `BYPASSRLS` |
    | The jobs provider's role | The `durable` leader | The rights on River's tables that the jobs provider's migrator grants it in the migration transaction (decision 27), the fixed grants of ADR-045:266-275 for River; no ownership, no `BYPASSRLS` |
    | The outbox writer role, no login | The `durable` leader, with the outbox namespace | Owner of the `SECURITY DEFINER` functions of the outbox and the rights they need on the outbox tables, under the tenant policy, and nothing else (decision 12) |

    The bootstrap is one SQL file shipped with the release that creates the first six
    principals, revokes `CONNECT` and `TEMPORARY` on the site database from `PUBLIC`,
    which PostgreSQL grants them on every new database, grants `CONNECT` to the four
    logins, and does nothing else; on a cluster that the operator shares between sites,
    no login of one site's database then connects to another's, makes temporary tables
    there or reads its catalog. The deployment's database init runs it once and writes
    the four credentials into files that the rows of `sql-postgres` and `sql-platform`
    name through `file:` references (compose and Helm from S7, the test harnesses
    before). The table of `00` §5.4 gains the four logins, the role prefix and kinds and
    the database's `CONNECT` in this change, beside `00:417`. The runtime login's `SET`
    membership in the per-plugin roles and the jobs role is the recorded known-unsafe
    mechanism of ADR-045:273, kept: only the participants of `sqlDriver`, trusted
    infrastructure, hold a raw transaction, and role switching and row-level security
    stay defence in depth, not the authority boundary (ADR-045 decision 4). A login per
    role is a deployment matter of S4b.
    - **The role prefix and the kinds of role** (decided under the owner's delegation
      of 2026-12-05). Roles are objects of the whole cluster, while schemas are objects
      of one database. Every role of the table is named by a prefix, a letter of its
      kind and `_`, then a name. The prefix, of at most 15 bytes, `[a-z][a-z0-9]*_`, is
      fixed per site database: the bootstrap file takes it as a variable that the
      deployment's database init sets, and the rows of `sql-postgres` and
      `sql-platform` name it in their config. The kinds: `p`, the role of a plugin, and
      `m`, the maintenance role of a participant, each followed by the name that
      decision 26 derives from the plugin id; `w`, the writer role of a
      definition-owned namespace, followed by that namespace's name; and `s`, the six
      principals of the bootstrap, each followed by a fixed name. A name is at most 61
      bytes in all. The prefix holds one `_`, its last byte, so the kind sits at the
      same place in every name, and two roles of one database share a name only when
      they share a kind and a name, which for `p` and `m` means two plugin ids that
      derive one name, refused by check 7 and by `durable` (decision 26). Two sites'
      databases on one operator-provided cluster, the equal path of DR-15, share no role
      name, and each instance of the fake and of `sqlfake` draws its own prefix
      (decision 8). Options: (a) a prefix per database and a letter per kind; (b) a
      cluster per site; (c) a prefix per database and a suffix `_m` for a maintenance
      role. Taken: (a); (b) makes an operator's shared PostgreSQL unusable for a second
      site, and under (c) an id that ends in `-m` derives another plugin's maintenance
      role, `acme/ev-m` that of the `events` provider `acme/ev`, which a policy admits
      for every tenant of that provider's namespace, and a fixed name of the bootstrap
      can equal a first-party derived name.
    - Options: (a) the four logins above, with one migration owner; (b) one runtime
      login that is also a member of the migration owner and the platform role; (c) an
      owner role per schema; (d) a login per role at S3; (e) one migration login that
      holds both `CREATEROLE` and the membership in the owner.
    - Taken: (a). It keeps ADR-045:270, "The runtime login is not a member", so no
      holder of `sqlDriver` can become the owner of every schema or the platform role and
      turn row-level security off, and callers, which hold typed operations only, never
      enter the jobs role (ADR-045:322). (b) gives every participant that power and
      contradicts the owner's decision of 2026-11-18. (c) would not confine SQL text,
      since a session that may `SET ROLE` may also `RESET ROLE` (s0-report §4.7), and
      `00:52` and `00:335` say "the owner role". (d) adds principals that no process of
      S3 separates; it stays with the deployments of more than one process, from S4b.
      (e) lets a plugin's migration file `RESET ROLE` to a login that can create a new
      login and grant it every role the leader made, which is the escape (c) names.

24. **River's tables and retention** (decided under the owner's delegation of 2026-12-05,
    for the retention value). River's tables stay as the owner decided on 2026-11-18:
    owned by the migration owner, whose one member is the migration login (decision 23),
    row-level security never enabled, no policies, the jobs role a non-owner with fixed
    grants, and caller roles with no privilege (ADR-045:244-280). Finished jobs get
    River's own cleaner with River's defaults (completed 24 h, cancelled 24 h, discarded
    7 d) as row config of the jobs provider. Options: (a) River's defaults; (b) the 900 s
    of the S0 harness. Taken: (a); 900 s was a harness parameter (ADR-045:392), and no text
    fixes a product value. `00:335` is edited in this commit to name the exception.

25. **What S3 proves of ADR-045, and the measurements** (decided under the owner's
    delegation of 2026-12-05).
    - On the real stack S3 proves a state change, its job, its event and its `kv` entry
      committing together or not at all in one pgx transaction under forced row-level
      security and per-plugin roles, with River's `InsertTx` unmodified, plus a test
      participant through `sqlDriver` standing for `audit`. The `audit` leg is proved at
      S5 with `audit-chain`, and the replica leg at S4b (decision 11).
    - It also proves the arbitration of revocation against commit on which ADR-045
      rests (ADR-045:503-506), which `s0typedops` probes against PostgreSQL 16 on every
      push (`pg_arbitration_test.go:78`; `api_test.go:694`, `:726`): a caller's `InTx`
      with job, event and `kv` participants races the revocation of its `sql` view, by
      the unload of the caller's fiber, and the dispose of the pool fiber of
      `sql-postgres`, each in both schedules, the revocation first and the commit first.
      Every participant commits or none does, no commit is admitted once the revocation
      has won, and the revocation returns only after a commit admitted before it has
      ended. The case runs on the real stack in `infra-suites` and on every push.
    - "With the role switch measured" (`00:783`): the jobs-role round trip and the
      complete caller transaction are measured on the typed surface as the criteria
      froze them, under the whole protocol of their section 4 (s0-criteria:145-202):
      `GOMAXPROCS=8`, one local dedicated database, a pool of eight connections and at
      most 32 concurrent requests (:147-148); at least ten independent repetitions,
      each 30 s of warm-up and a measured window of 120 s (:158-160), open-loop at 500 transactions a second
      (s0-criteria:250), 60,000 scheduled ids a window (:186); nearest-rank quantiles
      over every attempt, failures in the denominators (:165-183); at least 99.9 per
      cent of commits successful and every committed id accounted for (:188-189); a
      binary built without the race detector (:195-196); and the noise rule (:198-202).
      The bounds are p99 at or below 2 ms and 25 ms (:255-256) and the zero counts of
      partial commits, cross-scope reads and writes, unauthorised schema writes and
      leaked settings (:254), with the cost-control arm of :258-262 recorded beside it.
    - **How the dedicated host runs it** (decided under the owner's delegation of
      2026-12-05). No hosted runner is a dedicated host (`restart-full.yml:3-4`), and no
      self-hosted runner is registered. The measurement is one test command, which
      `measure-s3.yml` runs on a hosted runner as a rehearsal. The evidence is the same
      command run by hand on the dedicated measurement host on the head of group 3,
      before that group merges, as S0's dedicated-host runs were (s0-report:119-125):
      its invocation, the record of the preflight of section 3 (s0-criteria:111-143) and
      its results are committed under `test/spike/s3/results/` and cited by the S3
      report. Options: (a) as above; (b) a self-hosted runner label for the host.
      Taken: (a); (b) adds a runner that holds the repository's CI credentials on a
      host outside CI's control, for two runs. A miss is a design change by ADR, not a
      note (`08:696`).
    - Options: (a) measure at S3; (b) record the thresholds as void, as s0-report:227
      does for the raw surface. Taken: (a); the index row still asks for the
      measurement, and S3 is where ADR-045 is ratified.

### Migrations by the `durable` leader

26. **`Spec.Durable` and the manifest's `durable` entries** (decided under the owner's
    delegation of 2026-12-05, for the remote entries, the definition-owned kind, the
    derivation of names, the gate check that reads the entries and the scope of an
    artifact's rows).
    - `Spec.Durable` lands in `sdk/plugin` in group 1, with a minor of `pluginApi`; every
      manifest and attestation under `plugins/`, `examples/` and `test/dist` is
      regenerated with it. Its entries: the schema with its version, its migrations, its
      catalog and its platform tables (decision 27); the `kv` key prefix; the `blob` key
      prefix; the job-kind prefix with the queue class of each kind; the secret scope;
      sidecar instances; `external` steps (`00:335`; `07:144`); and a definition-owned
      namespace. Each name derives from the plugin id, as below, except that of a
      definition-owned namespace. `boot` reads it from the `Durable` field of the module
      table and serves it through `moduleTable` and `moduleSchemas` (decision 3). The
      addition to ADR-048 fixes the entry shape and the clauses below in group 1.
    - **The derivation of names.** A plugin id is `<owner>/<name>`, each segment
      kebab-case of at most 128 bytes with no double hyphen (`boot/manifest.go:616-620`;
      ADR-048 decision 29). Its name for a
      schema and for the derived part of a role is, for the owner `aiops`, the name with
      each `-` written `_`, as `kv_postgres`, `secrets`, `limiter` and `durable` are
      (`00:358`); for any other owner, the owner and the name, each so written, joined
      by `__`, as `aiops_test__events_poll`. A first-party name holds no `__` and every
      other name holds one, and the rest is a one-to-one rewrite, so two ids never
      derive one name before the cut. A name longer than 44 bytes is cut to 33 bytes
      and gets `_` and the first ten hexadecimal digits of the SHA-256 of the plugin id,
      so that with the role prefix and the kind of decision 23 every role name stays
      within the 63 bytes of a PostgreSQL identifier. Check 7 refuses two modules of a
      distribution that derive one name (below), and `durable` refuses to create a name
      that its registry holds for another plugin id, detached or purged entries
      included, and names both ids; since the kind of a role sits after the prefix and
      before the name (decision 23), no derived name gives another plugin's role of
      another kind. A case of decision 43 has a long id derive a name within 44 bytes, a
      distribution whose two plugins derive one name refused, and a participant
      `aiops-test/ev` beside a plugin `aiops-test/ev-m`, no role of one named as a role
      of the other.
      Options: (a) as
      above; (b) the owner in every name, `aiops__kv_postgres` included. Taken: (a); it
      keeps the names that `00:358` fixes, and (b) renames them all.
    - **The gate checks that read them.** Gate check 9, "Remote scope", reads remote
      manifests only (`08:509`; ADR-048 decision 39), so the clauses of an in-process
      entry that one manifest decides are clauses of check 1, whose "a rule of the
      schema is broken" (`08:501`) they are: the derived name, the refusal of a derived
      schema name equal to a definition-owned namespace's, contiguous and marked
      migrations, the catalog digest, platform tables only in the schema of a plugin
      whose `uses` holds `platformSql` (decision 27), a contract migration at S3
      (decision 28), a sidecar or `external` entry before its step, and what an
      instantiable plugin may declare (below). Two clauses read the distribution, not
      one manifest, and are clauses of check 7, which reads the allowed sets and the
      bindings "against the release's bindings with the site's bindings added"
      (`08:507`): two modules of a distribution that derive one name, and the admission
      of a migrator by the allowed set of `jobs` (decision 27). Check 7 evaluates them
      at `dist build` and at boot; `plugin check`, which has the release's manifest and
      no site's, reports a clause that the release's manifest does not decide as not
      evaluated, naming the site manifest it needs, as the gate does for every clause
      whose inputs an entry point lacks (`08:497`), and never refuses on it. Check 9
      keeps its remote clause below. Its contribution-set clause was built whole at S2b
      (ADR-063 decision 47; ADR-048:1545-1582); the only S3 open item from ADR-048 is
      decision 42's `durable` entries and their place in check 9
      (ADR-048:1594-1599, :1708-1718), which group 6 brings with the callbacks. The
      `durable` clauses of decision 26 in checks 1, 7 and 9 stand as written. The rows of
      checks 1 and 7 in the gate table,
      `08:501` and `08:507`, name the clauses in group 1. Options: (a) checks 1 and 7 as
      above; (b) check 9 renamed and widened to every manifest; (c) every clause in
      check 1. Taken: (a); the gate keeps its ten named checks (ADR-060 decision 16),
      (b) gives one check two subjects, and (c) has `plugin check` refuse every
      third-party provider of `jobs` with a migrator, whose allowed set only a site's
      manifest holds (W3, `00:258`).
    - **A definition-owned namespace** is declared by reference to a definition's key,
      with the name and the SQL that the definition fixes; its one instance at S3 is the
      outbox of `events` (decision 12). Admission accepts it only from a plugin whose
      `Provides` holds that key, and refuses any other plugin that names it, and check 1
      refuses a schema entry whose name, derived from a plugin id, equals the name of a
      definition-owned namespace, so `events-outbox` cannot declare `events_outbox` as
      its own schema and have a purge of it drop the shared outbox. Options:
      (a) a kind of its own; (b) an exception to the derived name for `events` alone;
      (c) the outbox in the schema of `events-outbox`. Taken: (a); it admits a second
      provider of `events` (X3, X4) under one rule that a check can read, (b) leaves an
      unnamed exception in check 1, and (c) is option (b) of decision 12. `00:335` says
      so from this commit.
    - **The scope of a row under an installed artifact** (`00:482`; `07:1834`; `08:389`;
      ADR-047:75-78). A row's scope is the id of the artifact whose group it mounts
      under, which the loader records (decision 3), and the plugin id otherwise. The
      secret scope, the `kv` and `blob` prefixes and the purge key of a row are its
      scope, so two packs that instantiate one first-party plugin never share a secret,
      an entry or an object, and `plugin purge <artifact>` reaches the rows of that
      artifact alone (decision 32). A schema and job kinds stay the plugin's, since rows
      of several artifacts would share them. The manifest reader refuses today any
      `durable` entry of an instantiable plugin, which "registers contributions and
      nothing else" (`boot/manifest.go:258-259`; `07:138`; ADR-048 decision 14), so an
      instantiated row could own no namespace for its artifact's scope to key. The
      addition to ADR-048 in group 1 replaces that rule: an instantiable plugin may
      declare a `kv` prefix, a `blob` prefix and a secret scope, each keyed by the row's
      scope, and never a schema, job kinds, a provided key or a hook, refused under check
      1; `07:138` says so in group 1. No instantiable first-party plugin exists at S3
      (`00:509`); the test release carries one under the owner `aiops`, as
      `examples/echoer` is, with those three declarations, in group 4 for the cases of
      decisions 33 and 43. Options: (a) as above; (b) the plugin id for every row,
      leaving the artifact rule to S4a. Taken: (a); ADR-047 builds it at S3, and (b)
      leaves one pack able to read another pack's credential, which `07:1834` forbids.
      For the instantiable rule, options: (a) the three declarations; (b) `durable`
      records an instantiated row's namespaces from its scope with no declaration.
      Taken: (a); `durable` records declared namespaces only (decision 9), and (b) adds
      a namespace that no manifest names.
    - S3 reconciles schemas, `kv` and `blob` prefixes, job kinds, secret scopes, the
      acknowledgements of a subscriber (decision 12) and the definition-owned outbox. Check 1 refuses a sidecar or `external` entry until the
      step that reconciles it: sidecar instances with `sidecars-kubernetes` (S4b on its
      test provider, S9b), and `external` steps at S7 with `stack-provisioning`, their
      first declarer (`03:148`; `00:280`), under the manual step of ADR-042 for a
      detached plugin (`00:435`).
    - A remote manifest's `durable` holds only a `kv` prefix, a `blob` prefix and a
      secret scope; check 9 refuses a schema or job kinds there. Options: (a) as above;
      (b) any namespace kind. Taken: (a); a remote plugin keeps its own `kv` and `blob`
      state and registers no route, job handler or SQL (`07:1117-1122`). The entries
      reach `moduleTable` and the registry of `durable` from the manifest that install
      kept, through the origin of the proxy row (decision 3), and their scope is the
      artifact's id. Until group 6, which brings the callbacks that use them and the
      remote clause of check 9 together, the reader keeps refusing every `durable` entry
      of a manifest whose `runtimes` holds `remote`; the reader today refuses every
      `durable` entry (`boot/manifest.go:241-246`), so no group admits a remote entry
      that nothing refuses or uses, and group 1 lifts the refusal for in-process
      manifests only.

27. **The migration form and its admission** (decided under the owner's delegation of
    2026-12-05).
    - A schema's migrations are ordered SQL files embedded in the plugin's package, each
      marked expand or contract. The `durable` leader applies each version in one
      migration transaction, as the migration login after `SET LOCAL ROLE` to the
      migration owner, with the search path fixed to the plugin's schema, records it, and
      only then makes the view available; the plugin's role and its memberships are made
      before, in a role transaction (decision 8).
    - The jobs provider is the one exception (L8, `08:1346`; licence:46): its schema
      entry names River's migration line and carries a migrator, a function of the jobs
      provider's own package that runs River's own migrator in a transaction it is given
      and then grants the role whose name `durable` hands it the rights that its library
      needs on the tables it made, for River the fixed grants of ADR-045:266-275. The
      grants are the jobs provider's data, so `durable` holds no list of River's tables
      and a third-party provider of `jobs` grants its own. The migrator is a static part
      of `Spec.Durable`, linked into the module table, and `durable` reads it through
      `moduleSchemas` and runs it in the migration transaction it opened under the
      migration owner, a private path of an infrastructure participant like the
      raw-driver path of ADR-045 decision 3. `durable` imports no River package
      (`03:413`), and the jobs provider's row need not be ACTIVE for its schema to be
      applied (decision 28). Check 7 admits a migrator only in a schema entry of a
      plugin that the allowed set of `jobs` in the signed distribution manifest lists,
      the release's or a site's (W3, `00:258`), so a third-party provider of `jobs` that
      applies its schema through its library's own migrator needs no core change; boot
      prints that provider as a departure, as for any rebinding, and the site's
      signature is the trust for its migrator. The base provider allow-list of the
      register stays a list of names (ADR-054 decision 10). Options: (a) the static
      migrator; (b) a migrator that the jobs provider registers with `durable` when it
      runs. Taken: (a); under (b) the row registers only once ACTIVE, and it is PENDING
      until its schema is applied, so neither would happen. For the admission of a
      migrator, options: (a) the allowed set of `jobs` in the signed manifest; (b) the
      base provider allow-list. Taken: (a); (b) refuses every site's rebinding of `jobs`
      to such a provider until the core list changes.
    - Admission: the schema name equals the one derived from the plugin id, or, for a
      definition-owned namespace, the name its definition fixes, from a provider of that
      definition (decision 26), and never a derived name equal to a definition-owned
      namespace's; versions are contiguous; every file is marked; the catalog digest
      matches (decision 21). A lint in `plugin check` flags a statement
      that names an object outside the plugin's schema, and one that alters row-level
      security or a policy. The lint is not a boundary: migrations are in-process code
      inside the signed distribution (G9, community:111), and a remote plugin has no
      schema.
    - **Row-level security on a plugin's tables** (decided under the owner's delegation
      of 2026-12-05). `00:335` puts `tenant_id` and `FORCE ROW LEVEL SECURITY` on every
      tenant table, platform tables excepted, and a file of the plugin, which runs as
      the migration owner that owns its tables, could leave a table without them or add
      a policy that admits every tenant. The migration applier of
      `sdk/def/sql/v0/driver` (decision 22) therefore ends each migration transaction
      of a schema applied from SQL files, a plugin's or a definition's, in two steps.
      First it enables and forces row-level security on every table of the schema that
      the schema entry does not name a platform table, and writes the standard tenant
      policy on it, keyed on `tenant_id` and the tenant of the transaction's handle, and,
      for a participant's own namespace, the policy that admits its maintenance role
      (decision 8). Then it reads `pg_class`, `pg_attribute` and `pg_policy` and
      refuses the version, rolling the transaction back and naming the table, when such
      a table lacks `tenant_id`, `relrowsecurity` or `relforcerowsecurity`, or carries a
      policy that the applier did not write. A table that the entry names a platform
      table gets no tenant policy, and check 1 admits platform tables only in the schema
      of a plugin whose `uses` holds `platformSql`, the one key that opens a tenant-less
      transaction on them. A schema applied by a migrator keeps what the migrator makes,
      which for River's tables is the exception of decision 24 and `00:335`. `durable`,
      the fake and `sqlfake` share the applier, so a solo test meets the same rule.
      Options: (a) the applier writes and then checks; (b) admission checks the catalog
      of the database after the plugin's own files wrote it; (c) the plugin's files
      write their own policies, held by review. Taken: (a); (b) leaves each plugin to
      write the same policy by hand and refuses its schema at run time for a slip of one
      table, and (c) rests the tenant fence of every schema on each plugin's file, the
      "defect in a first-party plugin" that ADR-045:497-500 keeps from crossing tenants.
      `00:335` says so in this change.
    - Options: (a) as above; (b) a Go migration function per plugin. Taken: (a); SQL
      files are declarative and reviewable without running code, and the exception
      keeps L8. This settles ADR-045's "migration admission".

28. **The order on one process** (decided under the owner's delegation of 2026-12-05,
    for the bootstrap order). `reload` stays the committer (`00:495`). A row whose
    declared schema version is not applied stays PENDING: through the `sql` view, and
    for a participant through `sqlDriver`, which `sql-postgres` withholds until the
    participant's roles and its own namespaces are applied (decision 8). `durable` is the
    one row outside
    that rule: once it holds the lock it applies its own schema `durable` through
    `migrationSql`, from its own declaration, and only then provides `durable`; it
    reaches no schema through the `sql` view or `sqlDriver`. The jobs provider's schema
    is applied from its static migrator (decision 27), so the provider's row is PENDING
    until then and never needed for it.
    - **Create before the verdict, delete after the commit** (decided under the owner's
      delegation of 2026-12-05). `durable` creates, expand-only, what the rows mounted
      now add, as soon as the loader mounts them and before `reload` judges their
      generation: their namespaces, the roles of new participants, a provider of
      `events` included, and the outbox grants of a new provider of `events`. It revokes
      and deletes what a generation drops only after the commit (`00:495`; `03:87`;
      `03:604` A22); an artifact that does not compose is not dropped (the note on
      Settle). It reads the mounted rows through a minor of `composition`,
      `Mounted(scope)`, which serves the rows that the loader holds mounted now, a
      candidate's included, beside the committed generation; the minor lands in group 1
      and `03:64` says so. When a candidate is restored, what was created for it stays
      and the registry records it detached, as `plugin remove` does, so `plugin purge`
      drops it. Options: (a) as above; (b) create only what a committed generation adds;
      (c) `reload` calls `durable` at admit. Taken: (a). Under (b) a row that a live
      generation creates or enables stays PENDING until a commit that the judge of
      `03:380` refuses while it is PENDING, so no stateful row could be enabled in a
      running process and a new provider of `events` would get its grants only after its
      first emits; (c) is the call that `03:604` A22 assumes away, and it widens
      `reload`'s needs. `00:220`, plugin:44 and plugin:203 are edited in this change and
      `07:386` in group 1, and a case of decision 43 enables a toy stateful plugin and
      `aiops-test/events-poll` by a profile-layer patch in a running process and finds
      both ACTIVE at the verdict.
    - **Live SQL declarations** (2026-12-21, decided under the owner's delegation of 2026-12-05).
      The leader listens on sealed `loader/entry-init` and reads `Mounted` after
      the loader adopts a fiber. The event is synchronous, so expansion runs before
      the loader returns to the judge. Reading the event's context instead would
      identify the mounting parent; waiting for `composition/applied` would be too
      late. No listener calls back into `Apply` or waits for a dependent fiber.
      The final `reload/operation` distinguishes a successful restoration from a
      failed verdict. After restoration, schemas first created for the discarded
      candidate and absent from the committed rows stay in place, detached. A
      later successful enable reattaches them. Disabling an existing row alone
      does not detach its schema. Each leader activation loads its own registry;
      separate databases do not share state through the linked plugin value.
      `Committed` and `Declaring` follow the admitted profile, not the latest
      batch. The retry policy uses `Mounted` so it can hold candidate failures
      while readiness still checks the committed membership.
    - Anything applied before a generation commits is expand-only. A contract migration
    waits until the stable cohort has run N for one bake period (`00:52`); cohorts
    arrive at S4b and S6b, so at S3 the leader refuses a contract migration with that
    reason and check 1 refuses a manifest that declares one. No S3 schema needs one.

### `Drained()` and the durable class

29. **What `Drained()` means** (decided under the owner's delegation of 2026-12-05).
    Each durable-class definition (decision 6) has `Drained(ctx) (bool, error)` on its
    interface, with one meaning per definition, asserted by its suite:

    | Definition | `Drained()` is true only when |
    |---|---|
    | `events` | The backlog is empty: no outbox row that a subscriber has not acknowledged (`07:1500`) |
    | `jobs` | No job of the provider is held in any state, final jobs included; River's cleaner removes those after the retention of decision 24, which the operator may shorten in the old provider's row config before a swap |
    | `kv` | No entry is held by the provider, expired entries included; its sweep removes those |
    | `blob` | No object is held under `aiops/` by the provider |
    | `kek` | No stored DEK is wrapped under a key only this provider holds; `secrets` records the key id of each wrapped DEK, a column that `00:354` gains in this change. The rewrap that empties it is built with `kek-kms` at P2. Until then `kek-local-file` answers false always, whatever it has wrapped in its current activation: it keeps no store (decision 14) and may read no other plugin's schema (`00:335`), so no answer of its own would survive a restart, and a swap away from it fails closed |

    Options: (a) a method on each durable-class definition; (b) one shared durable
    capability. Taken: (a), since "`Drained()` stays in the durable-class definitions"
    (community:44) and "the class is on the definition" (plugin:373).
    - **A swap leaves nothing behind** (decided under the owner's delegation of
      2026-12-05). After a swap the old provider's row is gone, and with it the only code
      that reaches its store; the one reconciler of the kind (decision 9) is then the new
      provider's, so a later `plugin purge` could not reach a scope's rows left in the
      old store, and the residue case of decision 33, which finds nothing of a purged
      plugin in any store, would fail (the uninstall residue test of plugin:484 and
      `07:1501`). `Drained()` of `kv` and `jobs` therefore counts every row of every
      scope, expired entries and final jobs included, and the old store is empty when
      the swap commits. Options: (a) as above; (b) `durable` records the old store as
      detached and blocks a later purge that it cannot reach, naming it; (c) a durable
      swap is followed by a purge of the old provider's plugin. Taken: (a); (b) blocks a
      purge on a store that no row reaches until an operator acts, and (c) leaves the
      rows unreachable between the swap and that purge. A case of decision 43 has a `kv`
      swap refused while an expired entry is left, admitted after the sweep, and a purge
      of a scope after it that leaves nothing of that scope in either store.

30. **Where `Drained()` is checked** (decided under the owner's delegation of
    2026-12-05). `08:193` and plugin:373 check it "by `profile render` and again at
    apply", and the admit step holds "the `Drained()` precondition" (`08:201`).
    - **How the launcher reaches it.** A provider of a durable-class key registers its
      `Drained()` with the launcher through the consumer-bound key `drained` of decision
      3, as an effect of its fiber, so the registration leaves with it. The launcher reads
      no provider's value: `boot` and `loader` hold no typed key of a domain definition
      (`00:263`; `sdk/kernel/key.go:240-257`), and the kernel gains nothing beyond
      decision 3. `boot` accepts a registration only for a durable-class key that the
      registrant's `Provides` holds, read from its module-table entry, and one per key
      and provider row; it refuses any other and names it. A provider of a durable-class
      key that registered none counts as not drained, so a swap away from it fails
      closed.
    - **Render.** `profile render` names every durable swap of its candidate and its
      precondition. When the running process answers on the socket of `reload-socket`, it
      asks it with a read-only request `drained`, added to version 1 under the rule of
      ADR-062 decision 6, and reports the answer; only when no process answers does it
      report "not evaluated: no running process". The request is not a submission of
      the four commands, so the addition to ADR-062 in group 3 edits its decision 15 to
      admit it, and the addition of group 7 extends that edit to `purge` (decision 32).
    - **Admit and apply.** The admit step of `reload` checks it for every durable-class
      key whose provider a candidate changes (`03:377`; plugin:381). The apply step,
      which is one `kernel.Batch` (`03:379`) in which the kernel quiesces and then
      disposes each fiber of the restart closure (`03:366`), checks it at two points
      that need no kernel line. First, before the batch, with the old provider ACTIVE: a
      false answer rejects the generation, names `Drained()` of the definition and
      leaves the running one in place, since nothing has changed. Second, inside the
      batch: the registration of `Drained()` is an effect of the provider's fiber whose
      disposer `boot` supplies, and the kernel runs a fiber's disposers in strict
      reverse order after its quiesce (`03:366`), so that disposer runs once no lease on
      the provider is open and no intake can reach it, and before the provider's
      connections, made before the registration, are disposed. When the batch swaps the
      provider of that key away, it calls `Drained()` a last time and hands the answer
      to the launcher; a false answer there fails the apply, which ends in a restore of
      the running generation (`03:381`) that names `Drained()`, so a write that lands
      between the first check and the quiesce is never left behind in the old store.
      `Drained()` therefore takes no lease on the provider's fiber: it reads the
      provider's store with the caller's context, and the registration leaves only when
      its disposer runs. Each suite of a durable-class definition asserts that
      `Drained()` answers after its provider has quiesced, from the disposer of its
      registration.
    - **The procedure of `08:700`**, as the exit runs it (decision 42, X3 and X4):
      intake to the old provider stops first, here by a volatile switch of the load row
      that pauses its writes to that key; the old provider's work drains; render reports
      the precondition true against the running process; admit and apply check it; after
      the commit, intake resumes on the new provider. The check is of a state that
      intake can change, so it is made deterministic by stopping intake, never by a
      retry that waits for a gap.
    - The additions to ADR-060 decision 7 (group 2) and ADR-062 (group 3) fix the
      mechanics. Options: (a) render asks the running process, admit and apply check;
      (b) render reports "not evaluated" whenever it runs offline and admit alone
      checks; (c) render refuses every durable swap offline. Taken: (a), which keeps
      both checks that `08:193` writes; (b) drops the render check and the one at apply,
      and (c) makes a drained swap impossible to render.

31. **`--accept-loss` lands at S5** (decided under the owner's delegation of
    2026-12-05). At S3 the admit step refuses a durable swap whose old provider is not
    drained and names `--accept-loss <definition>` as unavailable until an audit
    provider exists. The flag and its audited record land with `audit-chain` at S5.
    Options: (a) as above; (b) the flag at S3, logged, audited from S5. Taken: (a); (b)
    weakens "which is audited" (plugin:373; `00:491`).

    Note of 2026-12-24: built at S5 (ADR-066 decision 17, the addition on P19; ADR-062 decision 31).
    Where decision 30 and the notes on it say that the flag is unavailable, the refusal now names it.

### Purge, the residue test and ADR-042

32. **How `plugin purge` reaches `durablePurge` before S6a** (decided under the owner's
    delegation of 2026-12-05; ADR-062 decision 16).
    - `aiopsctl plugin purge <plugin or artifact>` joins `command-plugin` and the
      operations definition (ADR-061:1001; ADR-060 decision 47) and runs under the home's
      write lock. It sends one request `purge` over the socket of `reload-socket`,
      version 1, under the rule of ADR-062 decision 6 for an added operation. Its
      argument is a scope of decision 26: a plugin id, or the id of an installed artifact,
      whose rows' namespaces are purged and no other. `reload-socket` is listed among the
      consumers of `durablePurge` in `dist/dist.yaml` and takes it in a `When` sub-fiber,
      so it mounts in any composition without `durable`, such as a test profile that
      inserts it, and answers there that purge is unavailable; the `cli` profile disables
      it (`dist/bundles/aiops-cli/bundle.yaml`). The `durable` leader runs the purge,
      dropping schemas, roles and grants itself and dispatching every other kind to its
      declared reconciler (decision 9). The addition to ADR-062 in group 7 extends to
      `purge` the edit of its decision 15 that the addition of group 3 made (decision
      30).
    - Bounds that ADR-042 records: purge is the site operator's, the one who reaches the
      socket (ADR-062's directory, mode and peer checks); it refuses a plugin that has a
      row in the running composition (the plugin is removed or detached first) and
      needs an explicit confirmation flag; it drops every namespace of the plugin for
      every tenant, the only one being `default`; `--tenant` arrives at S4b (`08:376`).
      The approval tier is fixed by ADR-042 and enforced from S5, and the operation is
      audited from S5 as every operation of `aiopsctl` is (ADR-061:633-637, :1151-1152). An
      `external` namespace of a detached plugin blocks until the plugin is attached
      again or an operator records the manual step (`00:435`). From S6a `plugin-manager`
      reaches the same `Purge` through `admin-api`, and `reload-socket` leaves with the
      socket (ADR-062 decision 15).
    - Options: (a) the socket operation above; (b) `purge` waits for `plugin-manager` at
      S6a; (c) the `cli` profile composes `durable` and `sql-platform` with a DSN.
      Taken: (a). ADR-060 decision 47 and `00:137` keep `purge` in P0 at S3, and the
      exit needs a purge; (b) edits ADR-060 decision 47; (c) puts a database in the `cli`
      profile.

33. **The residue test and the purge test are defined.**
    - **Residue** (plugin:484; `07:1501`; community:113). A toy stateful plugin of the
      test release writes into each namespace kind S3 reconciles: rows in its schema,
      `kv` entries, objects, jobs of its kinds in every state, secrets, and the
      acknowledgements of its subscription (decision 12). After `plugin disable`
      everything stays; after `plugin remove` everything stays and the registry marks the
      namespaces detached; after `plugin purge` nothing of it remains: no schema, no
      role, no grant, no `kv` entry, no object under its prefix, no job of its kinds, no
      job anywhere whose arguments name its scope, no secret, no subscription and no
      acknowledgement, and the registry records each namespace purged. The same holds
      for a pack of the test release whose rows instantiate a test plugin, purged by the
      artifact's id: its secrets, entries and objects are gone, and those of a second
      pack that instantiates the same plugin remain. It holds as well for a remote
      plugin of the test release whose manifest declares a `kv` prefix, a `blob` prefix
      and a secret scope and which writes into the first two through its callbacks
      (decision 39), purged by its artifact's id: its entries and objects are gone, and
      the registry records its secret scope purged.
    - **The remote secret scope** (decided under the owner's delegation of 2026-12-05).
      The `secrets` callback is read-only in the instance's own scope (`07:1178`;
      decision 39), a plugin writes only in its own scope (decision 13), and the
      operator's write of a secret arrives with `admin-api` at S4a, so no path at S3
      puts a secret in a remote artifact's scope. The remote cases of decisions 3 and
      43 therefore show that a remote plugin's read reaches no secret of another scope,
      under a name that an in-process plugin wrote in its own, and the residue case
      above shows the purge of a remote scope by its record; a secret read from a
      remote plugin's own scope, and its purge on data, are cases of S4a with
      `admin-api`. Options: (a) as above; (b) a seeding path of the test release that
      writes into a scope not its own; (c) an operator's write over the socket at S3.
      Taken: (a); (b) puts in a provider a path that no production row has and that the
      cases would then rest on, and (c) brings forward a part of `admin-api` that
      decision 13 leaves at S4a.
    - **Purge isolation** (`08:700`). With two toy stateful plugins and every
      infrastructure schema populated, a digest is taken before and after the purge over
      the data that scopes own: every per-plugin schema with its role, grants and row
      contents; the rows keyed by a scope in `kv_postgres`, `secrets`, River's job table
      and the subscriptions and acknowledgements of the outbox namespace; the grants on
      the outbox; and the registry records in `durable`; less what the residue case
      lists for the purged scope. The objects of the other scopes in the object store
      are listed with their digests the same way. The digest leaves out what changes
      with no purge: River's leader, queue, notification and migration tables, which the
      jobs provider's leader and queue upkeep rewrite. Nothing else changes during the
      case: the load row is paused and the relay has drained the backlog before the
      first digest, the toy plugins' `kv` entries carry no TTL, so no sweep deletes one,
      and their jobs are either final or scheduled after the case ends. The two digests
      are equal, so nothing of any other scope changed, and the other plugin and every
      infrastructure row stay ACTIVE in the same process. The rows that the purge
      removes from the shared schemas are the residue case's, and this case shows they
      are the only ones.

### Profiles, the required set and the containers

34. **`aiops-base`, `dev` and the exit's profile** (decided under the owner's delegation
    of 2026-12-05).
    - `dist/bundles/aiops-base/` lands in group 1 with its first rows and grows with each
      group. `dev` lists it after `aiops-core` (ADR-060 decision 27: "each later step
      adds its bundle to `dev` with its first row"), so `dev` boots with PostgreSQL and
      an S3 endpoint from S3, as `00:52` and DR-15 require.
    - The exit's "`self-host-full` shape" is a test-only profile,
      `test/dist/profiles/self-host-full-shape`, with the bundles of `self-host-full` in
      its order (`00:516`) as far as their rows exist, `aiops-core`, `aiops-base` and
      `aiops-selfhost`, plus the test bundle, on one process run `--role all` (`03:547`).
    - Options: (a) as above; (b) ship `dist/profiles/self-host-full` with the built
      bundles; (c) leave `dev` unchanged. Taken: (a). P0 profiles are test-only, `cli`,
      and `dev` as far as its rows exist (`08:691`); (b) would ship a profile that fails
      its required set until S5; (c) contradicts ADR-060 decision 27.

35. **The required set applies to server profiles** (decided under the owner's
    delegation of 2026-12-05; ADR-061:1153-1158).
    - The required keys of the signed manifest apply when the launcher runs with the
      server rule on, that is in `aiops`; `aiopsctl` turns the server rule off (row 31 of
      `08` §1.1) and checks the required rows only. `boot/required.go` changes in group
      1.
    - The release's `requiredKeys` gains each key of `08:457` in the commit that adds
      its first-party provider to `aiops-base`: `sql` and `durable` in group 1, `jobs`
      in group 2, `events` in group 3, `secrets` and `kek` in group 4, `http` in group
      5. `tenants`, `identities`, `audit`, `approval` and `pii` join at S4a and S5.
      `restart-policy`'s `infrastructure` gains `sql`, `jobs`, `events` and `http` in the
      same commits (`03:371`).
    - **The closure** (decided under the owner's delegation of 2026-12-05). Gate check
      7 refuses "a required key or row whose static need closure contains a provider
      outside the required set" (`08:507`), and boot enforces it
      (`boot/required.go:181-235`): a provider is inside the set when its row is
      required or it provides a required key. Each group therefore also adds every key
      whose provider the closure of the required set then reaches and that is not inside
      it, as `clock` was added for `restart-policy` (`dist/dist.yaml:65-69`):
      `platformSql`, `migrationSql` and `tenantMint` in group 1, which `durable` needs
      from `sql-platform` and `tenant-handle`, `kv` in group 2, which the jobs provider
      needs from `kv-postgres`, and `configRefsResolvers` in group 4, which `secrets`
      needs from `config-refs` (decision 38); the providers of `events` and `http` need
      no other key outside the set by then. These keys go beyond `08:457` because
      of check 7, which `08:457` does not restate. A case of decision 43 in each group
      boots the shipped `dev` with the server rule on and passes the required-set audit
      with no `required-closure` error. Options: (a) the keys; (b) `required: true` on
      the rows `sql-platform`, `tenant-handle` and `kv-postgres` in `aiops-base`. Taken:
      (a), the form of the `clock` precedent, which keeps a rebinding of those keys
      within the allowed set open where (b) pins the first-party row.
    - Options: (a) server profiles only, by the server rule; (b) keep `[clock]` and mark
      rows `required: true` instead; (c) a required set per profile family in the
      manifest. Taken: (a). `08:455-457` writes the set for server profiles, ADR-061
      says the `cli` profile is not one, and the manifest keeps its shape.

36. **The containers of S3** (decided under the owner's delegation of 2026-12-05).
    - `kernel-db` (PostgreSQL 16.15, the register's digest) and `object-store`
      (SeaweedFS, open-source image, pinned by digest) run at S3 as containers of the
      CI jobs and of the exit environments, mode `tool` (`08:692`). The `dev` compose
      file that pulls both is S7's (`00:575`; ADR-060 decision 22), with the same pins in
      mode `pull` and their licence texts beside it (`08:1343` L5). Options: (a) as
      above; (b) a `dev` compose file at S3. Taken: (a); compose arrives with
      `deploy/compose`, and `08:692` places the container, which runs at S3 in tests.
    - ADR-047 decision 15 gains the kernel container's network of its own, by an
      addition in group 1, on Docker and on rootless Podman (ADR-047:636-661). Decision
      15 is the general container form, the Helm form of `02:314`, so the networks are
      the operator's to name, and the kernel container joins two. The store network
      holds the kernel container and the bundled database and object store and has no
      route out; with the operator's own database or S3-compatible endpoint, which is the
      equal path (licence:53; DR-15, `08:1090`), it is a network that the operator names
      and that routes to those endpoints. The routed network carries the kernel's
      listeners and its outbound dials, which later steps need: `dialer` for
      tenant-supplied URLs (`00:450`, S5), `identity-oidc`, `notifier-email` and the
      model endpoint (S5, S8a), and the public listener of `http-server` (`03:109`). The
      CI jobs and the S3 exit run with the store network alone, since no S3 row serves
      or dials outside the process; the S7 compose and the Helm chart add the routed
      network. The networks of remote instances stay as S2b made them, and `plugin
      start` connects the kernel container to an instance's network with no detach on
      both runtimes: on Docker the kernel no longer starts in the no-network mode that
      step 4 of `plugin start` detached it from once (ADR-047 decision 45), and on
      Podman the store network takes the place of the internal network that held the
      kernel alone (ADR-047 decision 69). Options: (a) as
      above; (b) one internal network with no route out in every form; (c) one routed
      network for everything. Taken: (a); (b) cuts the kernel off from a customer's
      endpoint and from every later listener and dial, and (c) gives the bundled stores
      a route out that they never need.
    - The S2a and S2b exit environments install into `dev`, so their clean machines gain
      the database and object-store containers, the bootstrap file of decision 23 and
      the key file of decision 14 (decision 55), beyond the `aiopsctl` and container
      runtime of ADR-060 decision 30. The exit harness starts those stores on the clean
      machine's runtime through the container support below, on the store network
      beside the kernel container, and gives an environment whose build runs the
      suites of first-party plugins throwaway stores of its own the same way; no store
      of an exit is a service container of its CI job. The kernel container of both
      exits, which each starts with no network (`test/internal/exitenv/kernel.go:47`;
      ADR-063 decision 27, its lines at `ADR-063:741`, `:755-756`), starts on the store
      network instead, with the credential
      files and the key file mounted and `--refs-dir` naming their directory for the
      `file:` references (`00:482`). Where the S2b exit's refactor shares one start
      between the two exits, the change is made once there; otherwise both starts change
      in group 1. These depart from ADR-060 decision 30 and ADR-063 decision 27, which
      the additions of group 1 record (decision 51).
    - **Store reachability and ownership** (2026-12-21, decided under the owner's delegation of 2026-12-05).
      Exit kernels use only the internal store network. The job acquires PostgreSQL
      by digest; the isolated engine receives the image over a `save`/`load` pipe,
      not through a registry mirror (L5). Check the manifest or its config ID on
      both sides and the platform after loading; never fall back to a tag or pull
      from the isolated engine. The temporary engine owns the imported image.
      For host tests, Docker can leave an internal network's port unpublished.
      In that case `teststores` publishes a loopback port on a separate bridge
      through an unprivileged relay to the one generated store name. It does not
      attach PostgreSQL to a routed bridge or accept a non-loopback binding. A
      fresh owner label and full resource IDs scope cleanup to that start, including
      the relay and networks, rather than all stores on the same daemon.
    - **The container support these need** (decided under the owner's delegation of
      2026-12-05). The container support of S2b, `internal/container`, renders and runs
      a remote plugin's unit, builds an image, boots a release image with no network and
      runs the suites in it; it does not start an arbitrary image with a port and a
      readiness wait, and `aiopsctl` reaches it only through the `Tools` of `launch`.
      Group 1 therefore adds a part to `Tools`, in the minor of `launch` of decision 3,
      and an action of `internal/container` that starts the register's PostgreSQL image
      by digest with a readiness wait, attaches it to a network with no route out that
      it creates for the run or that it is given, publishes its port on the host's
      loopback for a caller on the host, and removes the container, and a network it
      created, at the end; group 4 adds SeaweedFS to the same action; and group 1
      changes `Boot` and the kernel starts of the S2a and S2b exits to put the kernel
      container on the store network. A program of the root module, `tools/teststores`,
      which imports that action, is the entry point of the `test-stores` target of
      decision 55; it reports the loopback DSN and endpoint for the steps on the host,
      and the network's name with the DSN and endpoint that a container on it reaches.
      Options: (a) as above; (b) a test-container library; (c) the stores as service
      containers of the CI jobs. Taken: (a); (b) is option (b) of decision 37, and (c)
      fails as decision 55 states.

37. **The engines of `sqlfake` and the builder's base** (decided under the owner's
    delegation of 2026-12-05; a licence point, decision 53).
    - **The order of the engines.** `sqlfake` makes its throwaway database, which holds
      the plugin's throwaway schema (decision 8), on the server of the DSN of
      `AIOPS_TEST_DSN` when it is set, and otherwise on the embedded engine below.
      `aiopsctl plugin check` (`07:1541`) and the steps of the root module (decision 55)
      take the DSN when it is set; otherwise, where a container runtime is present, they
      start a throwaway PostgreSQL container, the register's image by digest, through
      the container support of decision 36 and hand its DSN on; otherwise they hand no
      DSN, and `sqlfake` falls to the embedded engine. Until the embedded engine exists
      (group 5), that last case fails naming the variable. CI gives the DSN of the
      stores that `test-stores` starts (decision 55). No test-container library is
      linked.
    - **The embedded engine** for a machine with no container runtime (`00:52`;
      `07:875`) is built at S3, in group 5, as a package of `sdk/testkit/sqlfake`: it
      fetches the PostgreSQL 16 binaries of a pinned archive by digest, unpacks them
      with a decompressor under an L7 licence, and runs `initdb` and the server in a
      directory of the test, as the other engines give a DSN. The wrapper named by the
      licence record (licence:70) is not linked, since its decompressor's public-domain
      text is outside L7 (`08:1345`); the decompressor, the archive and the notices of
      its binaries are read at their pins and entered before the first use (decision
      52). Options: (a) the engine on an L7 decompressor now; (b) wait for the owner's
      answer on the public-domain text; (c) drop the embedded engine. Taken: (a), the
      conservative path that keeps `00:52`; (b) leaves the requirement with no step
      before the release, and (c) edits `00:52`. The public-domain text stays an item
      for the owner (decision 53), which would allow the wrapper.
    - The builder image keeps no base layer (ADR-044 decision 17, option (a)): a suite
      that needs PostgreSQL runs in the builder against a DSN that `dist build` takes as
      an input, and from group 4 a suite that needs an S3 endpoint against an endpoint
      that it takes beside the DSN; each is a disposable test store of the operator
      (decision 8) or a container started as above. An air-gapped site gives both. The
      image path runs the builder's container with no network
      (`internal/builder/image.go:401`), from which neither is reachable.
    - **The network of a run** (decided under the owner's delegation of 2026-12-05).
      When `dist build` has a DSN or an endpoint, the image path joins the builder's
      container to a network of that run in place of no network: one with no route out
      that `dist build` creates for the run, which holds only the throwaway stores that
      the run started, and which it removes with the run; or, for the operator's own
      test stores, one that the operator names with the DSN and that routes to those
      endpoints only. It never joins the kernel's store network of decision 36, which
      holds the site's database and object store, so code under build, smoke or verify
      reaches no store of the site and no listener of the kernel, and the "no
      credential of a site" of ADR-044 stands. With no DSN, the image path refuses
      `plugin smoke`, `plugin verify` and a build of a plugin whose suites need
      PostgreSQL, and from group 4 an S3 endpoint, and names the input, since the
      embedded engine fetches its binaries and the empty base cannot run them. The
      addition to ADR-044 in group 1 says so, and its group-4 note adds the endpoint; a
      case of decision 43 runs a stateful plugin's suite through the image path on a
      network of the run and has the same build with no DSN refused by name. Options:
      (a) a network of the run; (b) the kernel's store network; (c) a Unix socket
      directory of the database mounted into the container; (d) the store suites on the
      local path only. Taken: (a); (b) gives the suites of the modules under build,
      smoke or verify a route to the site's database, object store and kernel
      listeners, (c) serves the database alone, and (d) leaves an air-gapped site's
      image build unable to run the suites it attests.
    - Options: (a) as above; (b) testcontainers-go and the embedded wrapper in
      `sdk/testkit`, as ADR-060 decision 29 lists them; (c) a DSN only. Taken: (a). (b)
      links an unread transitive graph (licence:286) and a text outside L7 into
      `aiopsctl`; (c) drops the container engine and the embedded engine that `00:52`
      names. ADR-060 decision 29 is amended by a dated addition; both engines of `00:52`
      and `07:875` stand, the container run by `aiopsctl` and CI and the embedded one in
      `sqlfake`.

### `secret:` references

38. **`secret:` references resolve at S3** (decided under the owner's delegation of
    2026-12-05). `configrefs` gains, in a minor, the key `configRefsResolvers`, class
    `PC`: `config-refs` alone provides it, as a registry through which a resolver of the
    scheme `secret` registers, and the binding lines of the manifest list
    `aiops/secrets` as its one consumer. A provider-bound key admits no `Want` and so
    no `When` (`00:246`; plugin:299), so `secrets` needs the key and registers its
    resolver as an effect of its fiber. The need adds nothing to what `secrets` waits
    on or restarts with: `config-refs` is already in its need closure and its restart
    closure, since the `file:` references of `sql-postgres` and `kek-local-file`
    (decisions 8 and 14), whose keys `secrets` needs, give those rows a row-level
    inject of `configRefsReady` (`03:68`). What the need adds is that `secrets` stays
    PENDING in a composition with no `config-refs`, which every server profile holds
    in `aiops-core`, and that its solo test mounts the fake of the key, which the minor
    adds. When a resolver registers, `config-refs` asks for the availability check of
    `configRefsReady` again through `availabilityRecheck` (decision 3), so a row that
    waits on a `secret:` reference becomes ACTIVE with no other event. The dry run of
    ADR-059 decision 16 gains the launcher-produced opaque entry and origin of the row
    it checks, which `config-refs` maps to the scope through the provider-bound resolver
    of `configRefsResolvers`. `03:68` drops "the row's
    own `secrets` view where one exists" from the injects of `config-refs`, which
    never takes `secrets` (option (b) below), and gains the key and
    `availabilityRecheck`, in group 4. A `secret:`
    reference keeps every cell of "a reference does not resolve" (`08:470`;
    `test/failure-matrix/matrix.yaml:113-132`):
    - **At admission** (ADR-059 decision 16). For each row that a live generation
      creates, enables or changes, the dry run asks the resolver whether each `secret:`
      reference resolves in that row's scope and the tenant `default`, and returns no
      value. The launcher hands `config-refs` the launcher-produced opaque entry and
      origin of the candidate's row: the row's module-table entry and, for a row under
      an installed artifact's group, the artifact from the loader's records (decision
      26; ADR-047 decision 5), both known before the row mounts; no caller-supplied
      scope string crosses. A reference that does not resolve, or any `secret:` reference while no
      resolver of `secret` is ACTIVE, rejects the whole generation before anything is
      touched, so the row keeps its instance.
    - **At load.** The value resolves when the row loads, in the row's own scope
      (decision 26: its artifact's for a row of an installed artifact, ADR-060 decision
      57) and the tenant `default`, through `configRefsReady`. Whether a reference waits
      or fails is decided from the composition, by one rule (decided under the owner's
      delegation of 2026-12-05). When the generation that a process boots or admits
      holds, in the process's role, an enabled row that needs `configRefsResolvers`,
      `secrets` at S3, a `secret:` reference waits for its resolver: `configRefsReady`
      stays unavailable to the row until the resolver is ACTIVE, as at boot before
      `secrets` is, and then a reference that does not resolve fails the row as any
      unresolved reference does, "Warn; FAILED" for an optional row and "Stop" for a
      required one. When the generation holds no such row, the launcher, which reads
      each row's injects from the module table, fails the reference at once with the
      reason "no resolver of `secret` is composed", and the same cells apply. A
      `secret:` reference of `secrets` or of a row in its need closure, such as
      `sql-postgres` or `kek-local-file`, would wait on itself, so the launcher fails
      it the same way and names the cycle. Options: (a) the rule above; (b) every
      `secret:` reference waits for a resolver; (c) every one fails while no resolver
      is ACTIVE. Taken: (a); under (b) a row of a profile with no `secrets` waits
      forever and the cells of `08:470` are never reached, and under (c) every row with
      a `secret:` reference fails at boot, since `secrets` is ACTIVE only after the rows
      it needs.
    - In the `cli` profile no row needs `configRefsResolvers`, so a `secret:` reference
      fails with that reason, as it fails today with "does not resolve" (ADR-059
      decision 10). The recomposition case that relies on the refusal
      (`test/recomposition/recomposition_test.go:374-399`) keeps its `secret:`
      reference, to a name that the row's scope does not hold, and its rejection at
      admit names the reference; a case of decision 43 adds the boot cells, with
      `secrets` composed and with no row that needs `configRefsResolvers`.
    - **The row's scope.** `config-refs` serves `configRefsReady` to each row through a
      view bound to that row's context (`ProvideFor`, `07:192-193`), and there reads the
      row's entry and origin as decision 3 reads them. It hands those two opaque values,
      which the kernel and the loader produced, to the resolver, which maps them to the
      scope through `moduleTable`; at admission the launcher hands `config-refs` the same
      two values through the dry run. This is one of the three argument paths of
      decision 3: the resolver is a contribution whose only caller is `config-refs`,
      fixed by a binding line, and no plugin reaches it, so no id that a row states
      crosses and `03:111` holds as group 4 edits it.
    - **The tenant's handle.** A row's config is process scope, and `secrets` reads
      under a handle (`00:330`: "no handle means zero rows"). The resolver of `secrets`
      mints the handle of `default` through `tenantMint`. A binding line admits the
      plugin `aiops/secrets` as a whole, so that only its resolver mints is held by
      review and by the case of decision 13 in which a `Get` under no handle reads
      nothing; `00:330`, `03:111` and `07:883` add the resolver to the mint points in
      group 4. From S4a the tenant of a process-scope reference is the S4a ADR's to state.
      Options for the handle: (a) the resolver of `secrets` mints it; (b) `config-refs`
      mints it and passes it in the context; (c) a tenant-less scope of `secrets` for
      process-scope references. Taken: (a); it adds the mint to the row that already
      holds every tenant's keys, where (b) adds it to a row of `aiops-core` that holds
      none, and (c) is a second kind of scope that no text writes.
    - Options: (a) as above; (b) `config-refs` needs `secrets`, which is provider-bound
      and so has no `When` form and would leave `config-refs` PENDING in the `cli`
      profile; (c) keep refusing until S4a; (d) check only the form and the scope at
      admission and resolve at load. Taken: (a); (c) edits ADR-059 decision 10 and
      ADR-060 decision 57, and (d) admits a live generation that points a row at a
      missing secret, so the row loses its instance against ADR-059 decision 16 and the
      cells of `08:470`. For the form of the key, options: (a) a `Need` on the
      provider-bound key above; (b) a key that `secrets` provides, consumer-bound to
      `aiops/config-refs`, which `config-refs` takes in a `When`; (c) a key of `launch`
      through which `secrets` registers with `boot` and `config-refs` reads. Taken: (a);
      (b) is not provider-bound, so a layer could insert a row that answers `secret:`
      references in place of `secrets`, the fence that a provider binding keeps
      (`00:246`), and (c) gives `boot` a registry of a scheme of `config-refs`, outside
      its closed vocabulary (`00:263`).

### Remote callbacks

39. **The `kv`, `blob`, `secrets` and telemetry callbacks ship at S3** (decided under
    the owner's delegation of 2026-12-05; ADR-063 decision 26, its table at
    `ADR-063:683-704`, its S3 callbacks row at `:690`, its S4a tenant row at `:688` and
    its public index row at `:704`). Each callback definition, `kv`, `blob`, `secrets`,
    `metrics` and `tracer`, has its own proto beside its definition,
    `sdk/def/<name>/v0/<name>.proto`, in its own proto package with its own major
    (`00:267`), and `adaptergen` writes its wire types and adapter into
    `sdk/remote/def/<name>/v0`, as for `echoers` (`tools/adaptergen/main.go:19-27`),
    extended from contributions to callbacks. The S2b exit report §7 requires the
    adapter generator to write callback wire methods from S3 with the first shipped
    callback definition; its lines today describe the callback wire types and glue as
    test-only at S2b (`test/remotewire`, no adapter), and group 6 extends it. Each
    callback has a callback client in `sdk/remotehost` and in the Python SDK, and one
    remote test consumer. Those Python callback clients are unary: they add no server
    streaming to the Python SDK, and the S2b record's limit that the Python SDK is
    unary-only, with server streaming left for S4, stands. Logs belong to no definition,
    since the logger is built in
    (`00:213`); how they travel is the ADR-041 addition's, under the same rule and with
    no second OTLP proto source (decision 51). `kv`
    and `blob` work in the plugin's own prefix with each write its own commit; `secrets`
    is read-only in the instance's own scope (`07:1178`). A callback runs under the
    tenant of the connection, `default` on a single-tenant self-host, so the proxy
    `aiops/remote` injects `tenantMint` from group 6 and not from S4a as `03:72` says
    (ADR-063 decision 40 kept it out of S2b for want of a reader and placed it at S4a;
    `00:330` lists `remote` among the mint points). `03:72` is edited with it, and the
    addition to ADR-063 of group 6 records the move (decision 51). Decision 7 moves the
    tenant handle, `tenantMint` and `tenant-handle` to S3 group 1, and this group moves
    the proxy's `tenantMint` inject here; together they supersede the S2b exit report §7
    S4a row for those parts. The bound view of `sidecars`, the `tenants` callback, the
    two-tenant and disabled-for-tenant generated tests with raised suite revisions, and
    remote tenant/replica handling stay at S4a. A callback acts in
    the scope of the proxy row, which `moduleTable` answers from the origin (decision
    3). The telemetry callbacks carry logs, metrics and traces over OTLP into the proxy
    row's logger and the handles of decision 18.
    - **Their bounds** (decided under the owner's delegation of 2026-12-05). A remote
      plugin is the isolation boundary for third-party code (`00:29`; W4), so the proxy
      bounds what each instance sends: the number of series, the attribute keys of a
      series and the length of a value, the export requests a second, and the naming
      rule `aiops_<area>_<name>_<unit>` of decision 18 applied to every metric name.
      What passes a bound is dropped and counted in a series of the proxy row. The
      values are row config of the proxy with defaults in `dist/limits.yaml`, set by the
      ADR-041 addition of group 6. Options: (a) as above; (b) the 4 MiB frame of the
      protocol alone (ADR-041:992). Taken: (a); a frame bounds one message, not the
      series that build up over time in the kernel's process.
    - **OTLP as bytes.** The callback protos of `metrics` and `tracer` carry each OTLP
      export request as bytes, so no OTLP `.proto` source is vendored under the one
      proto root (`tools/proto-roots.txt`); the client in `sdk/remotehost` encodes them
      and the proxy decodes them with the message types of
      `go.opentelemetry.io/proto/otlp` v1.11.0, which moves no pin (decision 52). The
      closed require list of `sdk/remotehost` (ADR-063 decision 43; `Makefile:657`;
      `ci.yml:158`), whose client encodes, gains that module and the lines of its graph
      that the modfile check then lists, `grpc-gateway/v2` and
      `genproto/googleapis/api`, already in the register's graph
      (`tools/upstream-components.yaml:253`, `:278`), by an addition to ADR-063 decision
      43 in group 6. At S2b the two closed remote lists (`Makefile:656-657`;
      `ci.yml:157-158`) already carry `protobuf`, `grpc`, `x/net`, `x/sys`, `x/text`
      and `genproto/googleapis/rpc`. The adapter in `sdk/remote` carries bytes, so the
      list of `sdk/remote` (`Makefile:656`; `ci.yml:157`) gains the same lines only if
      its cross
      tests, which require `sdk/remotehost` (`sdk/remote/go.mod`), import that client,
      and the addition names what the check finds. The Python fixture's seeding
      arguments `tenant` and `secrets` and its `calls()` are fixed by the addition to
      ADR-041 (decision 51 there), and `serve()` stops logging to stderr once the
      telemetry callback exists. From the first of these, a release build fails if
      `serves` holds a `callback` definition whose fake the binary does not link
      (ADR-044:1264-1269). Options: (a) at S3; (b) each with the first remote plugin
      that needs it. Taken: (a); ADR-063 decision 26 places them at S3, the step of
      their definitions (`00:213`, `:215`, `:218`). For the OTLP messages, options: (a)
      bytes in the proto and the Go module at the two ends; (b) the OTLP `.proto`
      sources vendored and generated in the repository; (c) the module's types in the
      proto through an import. Taken: (a); (b) registers the OTLP message names a second
      time in any binary that also links the OTel SDK, which the S7 exporter row does,
      and protobuf-go refuses a binary with conflicting names; (c) needs the `.proto`
      sources that the Go module does not ship.

### Restart in place under load

40. **Each infrastructure provider restarts in place under load, with a checkable
    bound** (decided under the owner's delegation of 2026-12-05, for the set of
    providers).
    - The set: every provider row S3 adds, `sql-postgres`, `sql-platform`, `durable`,
      `kv-postgres`, the jobs provider, `events-outbox`, `secrets`, `kek-local-file`,
      `limiter`, `blob-s3`, `http-server`, `telemetry` and `tenant-handle`. Options: (a)
      every S3 provider, as `08:626` says "every infrastructure provider"; (b) the four
      that drop readiness (`00:491`). Taken: (a). The four of `00:491` (`sql`, `jobs`,
      `events`, `http`) are the class that drops readiness while it restarts.
    - The load: a test load row of the test release issues, open-loop at 100 operations
      a second, each with its own id, a transaction that writes a row, emits an event,
      enqueues a job and puts a `kv` entry; a `blob` put and get; a lease; a secret
      read; a request to a declared route; a metric write (s0-criteria:170-191). In the
      200 ms before each restart request it holds a transaction, a job handler, a
      kernel lease and a route call open, as s0-criteria:270-272 does, so that the
      restart meets work in flight, and the case requires the kernel's record of each
      cycle to show leases open at the restart request and the unload waiting for them
      inside the drain deadline, as the S0 evidence did (ADR-045:549-551). A cycle in
      which nothing was in flight at the request fails the case, so bounds 3 and 5
      cannot pass with nothing to hold.
    - **The cycle** (decided under the owner's delegation of 2026-12-05). One cycle is 60
      seconds of the arrival schedule: 15 s of load, the restart request at t = 15 s
      with the hold above, and 45 s after it, which covers the 5 s of bound 2, the 30 s
      of bound 3 and the 10 s that bound 4 needs for 1,000 ids at 100 a second. The
      schedule runs on between cycles, and a fresh ledger starts with each provider.
      Options: (a) the 60 s cycle; (b) the 30 s warm-up and 120 s window of S0
      (s0-criteria:265-268). Taken: (a); each bound has the time it needs, and (b) puts
      the 390 cycles of the full run at about 16 hours and the 130 of the exit job at
      about 5.4 hours, past the six hours of a hosted job before the other steps run.
    - The bound, per restart cycle, each a failure of the case:
      1. the process is the same, with no exit and no replacement (`00:484`);
      2. the restarted provider and every consumer it unloaded are ACTIVE again, and
         readiness is back where it dropped, within 5 s of the restart request
         (s0-criteria:288; ADR-036:31, "a root provider restart settles inside the drain
         deadline");
      3. no acknowledged work is lost: every id acknowledged before or after the restart
         completes logically within 30 s after recovery, with no false acknowledgement
         and no duplicate logical result (s0-criteria:287, :289);
      4. after recovery, 1,000 new ids are acknowledged and completed at 100 a second
         (s0-criteria:290);
      5. the unload settles inside the drain deadline of `dist/limits.yaml`, no fiber
         leaks (a leak replaces the process, ADR-059 decision 13, and fails the case),
         and no transaction, lease, worker, handler, route or listener is orphaned
         (s0-criteria:291);
      6. after the last cycle the leak accounting of s0-criteria section 10 returns to
         its baseline: goroutines, descriptors and connections per owner generation.
    - At S3 a request to `http-server` completes with the 401 of decision 17 or the 503
      of a non-ACTIVE owner, so bounds 3 and 4 read for it as "every request gets its
      answer within the 5 s operation timeout" (s0-criteria:179); the handler form of
      the case runs from S5.
    - Scale: 10 cycles per provider, about 10 minutes, in the CI job `s3-exit-restart`,
      a matrix of one job per provider beside `s3-exit` (decision 55); 30 per provider,
      about 30 minutes, on the exit commit, by the test command that `restart-full.yml`
      runs on hosted runners as a rehearsal, as a matrix of one job per provider under
      its timeout of 350 minutes, and run by hand on the dedicated host, about 6.5 hours
      for the 13 providers, as decision 25 states, with its
      invocation and results committed under `test/spike/s3/results/` and recorded in
      the S3 report. The report records the drain and dispose times per provider, which set
      the release limits (ADR-059 decision 30) by a dated note there, and the kernel's
      lease cost under that load (decision 3).
    - **The matrix** (decided under the owner's delegation of 2026-12-05). The cells of
      "An infrastructure provider fails" keep their toy fault row and `since: S1`
      (`test/failure-matrix/matrix.yaml:289-323`): their outcome is the loader's and
      `restart-policy`'s, the same for any provider of the four keys, and the toy row
      stands where the real provider stands. What changes with the real providers is
      proved apart: the row "`kernel-db` unreachable" of decision 8 is added with cells
      `since: S3`, which `MATRIX_STEP=S3` selects
      (`test/failure-matrix/select_test.go:91-100` changes with them); the restart suite
      above restarts each real provider; and a case of decision 43 has
      `restart-policy`, whose `infrastructure` lists `sql`, `jobs`, `events` and `http`
      from S3 (decision 35), give up on a real provider whose `Apply` fails on every
      retry, `sql-postgres` with its credential file removed and `http-server` with its
      listener address taken, and the process exit with code 5. Options: (a) as above;
      (b) the cells on the real providers through a test-only fault wrapper of each.
      Taken: (a); a wrapper is not the real provider, and no text asks for the cells on
      the real providers.
    - **Note of 2026-12-23: how the bounds are read** (decided under the owner's
      delegation of 2026-12-05). `test/internal/restartgate` judges the cycles. Each
      reading is the first of its options:
      - **In flight, and bound 5.** Each fiber of the record names the leases that were
        open on it at the request, when the last of them was given back and when its
        first effect was disposed. A fiber that held a lease and has no disposed effect,
        or one before the lease was back, fails bound 5. Not chosen: the count of leases
        at the end of the unload, which is zero for a kernel that did not wait and has a
        slow disposer.
      - **Bound 1 in a container.** The process id is 1 in each container, so it does not
        tell one that was replaced, and the gate alone cannot: a run in a container
        compares the container and its start as well.
      - **Bound 3** measures its 30 s from the later of the recovery and the
        acknowledgement. Not chosen: from the recovery alone, which fails each operation
        that the load starts more than 30 s after it.
      - **Bound 3, order.** The load keeps the `seq` of each event and the transaction of
        its first delivery, and an event that came first after one of a later `seq` fails
        the bound: decision 12 orders the events of a tenant. The order is read within a
        cycle. Not chosen: to report it alone, under which a provider that delivers out of
        order after a restart passes.
      - **The 503 of bounds 3 and 4** completes a request only while the owner of the route
        is away, by the load row that the driver sees come and go. One that comes while the
        row is there is tried again, and counted as a failure of the class `503`: a server
        that answers 503 for good after its restart had passed each bound. Not chosen: the
        moment of the recovery as the limit, which says nothing of a 503 before a request.
      - **What answers and does nothing.** Each operation reads its object once more after
        the `Delete`, and one of ten also takes the one unit of a limit twice, where the
        second is refused, and looks whether the counter of the operations has grown in
        `Gather`. One that finds the provider idle is not acknowledged, so bound 4 fails.
        Not chosen: each operation looks, which is three times the requests of `limiter`
        and a copy of every series 200 times a second. Metrics that lose an observation now
        and then are not found.
      - **What an operation does not reach.** `secrets` keeps the data key of a tenant for a
        minute, so a `kek` that opened it once after its restart and then failed passed every
        bound. One operation of ten now has `kek` wrap a data key and open it, and
        `tenantMint` mint the handle again. For that `aiops-test/load` is a consumer of `kek`
        in the two test distributions, and in no shipped one. No operation reaches
        `sql-platform`, `durable` or the spans of `telemetry`, and the load of this decision
        names no work for them. The restart has `sql-platform` give the leader its session and
        its lock, and has `durable` read its registry and settle what the rows declare; and the
        work in flight of the next cycle needs a lease on the fiber that waits for `durable`,
        which a leader alone provides, so one that was lost since fails that cycle. After the
        last cycle nothing looks, and nothing looks at the spans. Not chosen: a second tenant
        for each look, whose first secret needs `kek` twice and whose data key stays for good.
      - **Bound 3, what is given up.** An operation that gets no acknowledgement within its 5 s
        fails the bound, unless it was due between the request and the recovery or its 5 s
        ended between them: s0-criteria:170-191 keeps a timeout a failure, and excuses a
        restart while the provider is away. There is no allowance for the 99.9% of those lines.
        The first form counted such operations and judged none, and a provider that stopped
        14 s after each restart passed with 4,806 of 12,000 acknowledged. The report has the
        attempts of each cycle that found the 32 slots of the load taken.
      - **Bound 4** gives the 1,000 ids 15 s: 10 s of schedule and the 5 s that the last
        one has as its operation timeout. Not chosen: 10 s, which no last id can meet.
      - **Bound 6, when.** Only a reading taken with the load stopped and its work done is
        held to the baseline, and the last cycle has to have one. Not chosen: every cycle,
        since what a process owns under load goes up and down.
      - **Bound 6, the baseline** is what the warmed process owned before the first
        request, by owner and entry function, which enumerates the background goroutines
        before the measurement, as s0-criteria section 10 asks. Not chosen: a fixed list of
        them in the code, which each new version of a driver would change.
      - **Bound 6, pools.** Pooled connections may be fewer than at the baseline and not
        more, since a pool opens them on demand. A connection that the pool before the
        restart left would fit under that, so every session of an owner whose generation
        is known names its generation, and a reading without one fails. The load takes it
        from the backend start against the moments of the restarts, or from an
        `application_name`. Not chosen: the same count as at the baseline, which a clean
        restart does not have.
      - **Bound 6, what has no generation.** The decision asks for goroutines, descriptors
        and connections per owner generation. A descriptor has no owner in `/proc`; one of
        PostgreSQL is held to the session at its other end, whose generation is read, and
        the others to their count by class. The Go runtime gives a goroutine no owner but
        its labels, which no provider sets, so goroutines are held to the count by owner
        and entry function, where one that leaked is one more. What stays unseen is one
        that leaked while another of the same function is missing. A label for each
        activation closes that: the gate reads `restartgate.generation` where a goroutine
        has it.

### What waits, and why

41. The parts below are not built at S3.

| Part | Step | Why |
|---|---|---|
| `sql.Bound`, `kv.Bound`, `blob.Bound`, `secrets.Bound` and the other bound views, the bound view of `sidecars` included; the `tenants` key, `tenants.Table`, `ConfigFor` and the `tenants` callback; `authz`; remote tenant/replica handling | S4a | `08:701`; `00:256`; S2b exit report §7 |
| The operator's write of a secret; a remote plugin's read of a secret in its own scope, and the purge of one, on data | S4a, with `admin-api` | Decisions 13 and 33 |
| The platform form of rule 4 of the transaction contract: a tenant-less or cross-tenant enqueue, emit or fan-out in a `platformSql` transaction, on `platform.<class>`, and the platform fan-out schedules; the `SET` membership of the platform login in the participants' roles, by the S4a ADR's amendment of decision 23 | S4a, with `tenant-lifecycle` | `07:871`; `00:265`; `03:394`; plugin:401; decisions 8 and 11 |
| The assertions of the generated two-tenant test | S4a | ADR-060 decision 43; decision 7 |
| Identity verification in `http-server`; the handler form of the `http` restart case; an HTTP probe | S4a (`authz`), S5 (`identities`) | Decision 17 |
| The `audit` participant and the audit leg of ADR-045; `--accept-loss` | S5 | `08:702`; decisions 25 and 31 |
| `dialer`, `dialer-guarded` and the vet dial clause | S5 | Decision 19 |
| `plugin purge --tenant`; the replica leg of ADR-045; contract migrations after a bake period; a login per role | S4b, S6b | `08:376`; decisions 11, 23 and 28 |
| Sidecar durable namespaces | S4b on the test provider of `sidecars`, S9b | Decision 26 |
| `external` durable namespaces | S7, with `stack-provisioning`, their first declarer; the manual step for a detached plugin by ADR-042 | Decision 26; `03:148`; `00:280`, `:435` |
| `health` and `plugin-inventory`; `plugin-manager` reaching `Purge` | S6a | `00:213`; `08:727` |
| The OTLP exporter row, its register entry and the edit of `00:268`; `log-export`; the `dev` compose with `kernel-db` and `object-store`; connect-go | S7 | Decisions 17, 18 and 36; `00:575` |
| Dropping the definition-owned outbox namespace | Whatever ADR-042 decides; no S3 code drops it | Decision 12 |
| The consumers of `limiter`: the LLM budget, run slots, tool concurrency | S8a, S8b | `03:424` |
| `events-nats` | ADR-007 trigger | `00:605`; `08:669` |
| `kek-kms`, the rewrap of a `kek` swap, the cloud KMS client | P2 | `00:377`; `08:669` |
| `blob-postgres` | Its trigger | `00:633` |
| The public package index of `aiops-sdk`; a proxy URL as a module source for the builder and the offline build of ADR-044 decision 14 | When the general L14 gate clears | S2b exit report §7; the 2026-12-18 confirmation covers S2b publication and contribution only |

The S2b exit report §7 also carries for later steps, unchanged: S5's `raw` mark and
clause for remote hooks and ADR-041's ratification; S6a's index format 1.0, index and
`install --index`; S7's `dist use` rewriting Compose and Helm files; and the S8/S9
items of its list. They are outside S3 and remain in force after the report closes.

### The exit test, made checkable

42. **The exit test is `test/infra/`**, run by the CI jobs `s3-exit` and
    `s3-exit-restart` and by `make s3-exit`, on linux/amd64, with race-built Go
    binaries; it fails on a race report or a skip. It reuses the harness of
    `test/authoring/` (ADR-060 decision 30): it builds what a release pipeline would
    build, with throwaway keys, and publishes nothing outside the test (ADR-057 decision
    5; `08:1352` L14). The public package index of `aiops-sdk` waits for the general L14
    gate and a proxy URL as a module source and the offline build of ADR-044 decision 14
    wait for it too (S2b exit report §7); the 2026-12-18 confirmation covers S2b
    publication and contribution only and clears neither. Three environments, each a set
    of containers on an internal
    network of its own. The harness starts every store of an environment through the
    container support of decision 36, on that environment's network, and no store of
    the exit is a service container of its CI job (decision 55); the jobs `s3-exit`
    and `s3-exit-restart` each build the test release, so each starts the stores of
    every environment below:
    - The pipeline serves the root and SDK modules from a module proxy inside the job,
      fetches by digest the PostgreSQL and SeaweedFS images of the register, starts
      throwaway stores of both on its network for the suites of the first-party
      plugins that its release build runs, and builds the S3 test release and its
      `aiopsctl`.
    - The third-party author's repository holds a Go toolchain, the `aiopsctl` of the
      test release and two modules of a third-party owner id, with no repository
      checkout, no `replace` line and no module cache of the repository: a `blob`
      provider on the local filesystem of its row, and an `events` provider that writes
      the outbox of decision 12 through `sqlDriver`. It reaches the module proxy and a
      throwaway PostgreSQL container that the harness starts on its network, and
      nothing else.
    - The site holds `aiopsctl`, the kernel container of the test release run `--role
      all` on the profile `self-host-full-shape` (decision 34), PostgreSQL and SeaweedFS
      on the kernel's store network (decision 36), the bootstrap and key files, and a
      load row and the toy stateful plugins of the test release; on the image path its
      `dist build` of X2 and X4 runs the suites on a network of the run, never on the
      kernel's store network (decision 37).

    Each step passes only as stated:
    - **X1. Suites.** On the exit commit `make infra-suites` passes: the suite of each
      S3 definition against its fake, against each first-party provider and against each
      provider of an S3 key in the test release, `aiops-test/events-poll` included with
      its `Drained()`, and the `sqlfake` cases on the container and on the embedded
      engine, on PostgreSQL 16.15 and SeaweedFS; no case skips. The two third-party
      modules pass their suites through `plugin check` (X2, X4).
    - **X2. A third-party `blob` provider.** `plugin check` of the `blob` module passes
      steps 1 to 5, the `blob` suite included. On the site, a `dist.yaml` lists the
      module by version and `h1:` sum and adds the binding lines that a provider of
      `blob` needs, `moduleTable` for the caller's scope and `drained` for its
      registration (decision 3); `dist build`, `dist sign` with a site key and `dist
      use` produce the distribution, and boot prints the departure. With objects of a
      test consumer in `blob-s3`, a profile-layer patch that disables `blob-s3` and
      enables the third-party row is refused at admission, the reason names `Drained()`
      of `blob`, and the site files are restored. Once the consumer has deleted its
      objects, the same patch is admitted and commits in the running process through the
      procedure of decision 30; the consumer writes and reads through the third-party
      provider; the dump names it as the provider of `blob`. No file under the
      repository's root, SDK or plugin modules differs from the test release's sources.
    - **X3. `events-outbox` replaced by a second allowed provider.** With the load
      running and a subscriber paused so that the backlog is not empty, `profile render`
      of a patch that disables `events-outbox` and enables `aiops-test/events-poll`
      reports the precondition false against the running process, and the patch is
      refused naming `Drained()` of `events`. Then the procedure of decision 30 runs: the
      load row's emits pause through its volatile switch, the subscriber resumes and
      drains the backlog, render reports the precondition true, and the patch is
      admitted, checked again at apply and commits in the same process; the emits then
      resume. Every event emitted before the swap was delivered at least once with its
      event id; every event emitted after it is delivered by the new provider with the
      handle of the writing transaction; `seq` order equals commit order within the
      tenant.
    - **X4. `events-outbox` replaced by a third-party provider.** On a fresh site whose
      provider of `events` is `events-outbox`, `plugin check` of the third-party
      `events` module passes its suite against the job's PostgreSQL. The site's
      `dist.yaml` lists the module, adds it to the allowed set of `events` and adds
      binding lines for `sqlDriver`, `tenantMint`, `moduleTable` and `drained`; `dist
      build`, `dist sign` and `dist use` produce the distribution. The swap through the
      profile layer then passes as in X3, refusal, procedure and admission.
    - **X5. Restart in place under load.** On the site, each provider of decision 40
      restarts in place for 10 cycles of decision 40 under the load, within every bound
      of decision 40, one provider to a job of `s3-exit-restart`.
    - **X6. Residue.** The residue case of decision 33 passes on the site.
    - **X7. Purge isolation.** The purge case of decision 33 passes on the site, through
      `aiopsctl plugin purge` over the socket (decision 32).

    The exit texts of `00:575` and `08:700` are one text from this commit.

43. **The other refusals and proofs are cases, not exit steps.** Each has a test that
    fails on its base:
    - `sql`: every negative of decision 8; a catalog whose operation names a table or
      column that the applied schema lacks, refused at admission; a caller value never
      reaching an identifier; the guarded update under concurrent callers never passing
      its bound; the runtime login refused `SET ROLE` to the migration owner and to the
      platform role; `migrationSql` refused to every row but `durable`; a migration
      file that runs `RESET ROLE` and then `CREATE ROLE ... LOGIN`, refused; the
      `kernel-db` cells; two instances of `sqlfake` for one plugin, and two for a
      provider of `events`, run at once on one server with no collision (decision 8);
      an insert through the catalog stamped with the tenant of the handle, and an
      operation whose input maps a field to `tenant_id` refused at admission (decision
      20).
    - Roles: a profile booted `--role api` on a database whose schemas are applied
      mounts `sql-postgres` and a stateful toy row ACTIVE, and the dump of that process
      lists no `sql-platform` and no `durable` row (decision 8; `03:547`); on one
      cluster with two site databases, a login of one refused `CONNECT` to the other's
      database (decision 23). The golden dumps per role stay with the hosted split
      (`08:667`).
    - Migrations and checks 1, 7 and 9: a schema name that is not the derived one, a gap
      in versions, an unmarked file, a catalog digest that differs, a contract migration
      at S3, a derived schema name equal to the name of a definition-owned namespace,
      platform tables in the schema of a plugin whose `uses` holds no `platformSql`,
      each refused by check 1 at `plugin check`, at install and at boot; two modules of
      a distribution that derive one name, and a migrator in a plugin that the allowed
      set of `jobs` does not list, each refused by check 7 at `dist build` and at boot
      and reported not evaluated by `plugin check` when the release's manifest does not
      decide it (note of 2026-12-24: the shape of ADR-048 gives a schema entry no name, so
      the first case is a field that the reader does not know, and check 1 refuses the
      manifest for it); a long plugin id whose derived name stays within 44 bytes; a
      participant `aiops-test/ev` beside a plugin `aiops-test/ev-m`, no role of one named
      as a role of the other (decision 23); `durable` refusing to create a name that its
      registry holds for another plugin id (decision 26); a remote manifest with a
      `durable` entry refused until group 6, and from group 6 one with a schema or job
      kinds refused by check 9; a migrator in a third-party provider of `jobs` that a
      site's signed manifest allows, passing `plugin check` and admitted at `dist
      build`, and granting its own role the rights on its tables with no core edit
      (decision 27); a sidecar or `external` entry refused by check 1; a migration that
      leaves a tenant table without `tenant_id`, that runs `NO FORCE ROW LEVEL
      SECURITY`, or that creates a policy of its own, refused with the table named and
      its transaction rolled back, while a declared platform table gets no tenant
      policy (decision 27).
    - The `durable` leader: hand-over of the lock with a migration in flight; a row
      PENDING until its version is applied, through the view and through `sqlDriver`,
      and a row mounted before its schema is applied, and a participant before its
      roles exist, becoming ACTIVE once `durable` applies them, with no other event
      (decisions 3 and 8);
      `durable` applying its own schema before it provides `durable`; the jobs
      provider's schema applied from its static migrator while its row is PENDING;
      nothing deleted before the commit; a profile-layer patch that enables a toy
      stateful plugin and `aiops-test/events-poll` in a running process, both ACTIVE at
      the verdict, and a restored candidate's namespaces recorded detached (decision
      28); a purge of a kind with no declared reconciler blocking with the kind named; a
      reconciler called with the handle of the tenant it purges; a `Declare` refused for
      a kind of a key that the registrant does not provide, and a second reconciler of
      one kind refused; a definition-owned namespace refused from a plugin that does
      not provide its key.
    - The swap: `--accept-loss` refused with its reason; `profile render` reporting the
      precondition of a durable swap against the running process, and "not evaluated"
      when none answers; a provider that registered no `Drained()` counted as not
      drained; a `drained` registration refused for a key that the registrant does not
      provide; `Drained()` answering from the disposer of its registration after its
      provider has quiesced; a false answer before the batch rejecting the generation
      with the running one left in place; a write that lands after that check and
      before the quiesce, found by the check of the disposer, ending in a restore of the
      running generation that names `Drained()` (decision 30); a `kv` swap refused while
      an expired entry is left, admitted after the sweep, and a purge of a scope after it
      leaving nothing of that scope in either store (decision 29); `kek-local-file`
      restarted in place after a `Wrap`, then a swap of `kek` away from it, refused.
    - Scope: two packs of the test release that instantiate one test plugin each read
      and write only their own secrets, entries and objects; check 1 admitting a `kv`
      prefix, a `blob` prefix and a secret scope on an instantiable plugin and refusing
      a schema or job kinds there (decision 26); a provider handed another fiber's
      context through a method argument unable to read that fiber's secret, and a toy
      dispatcher that kept a registrant's context resolving the registrant's view
      through `Of` (decision 3); two remote plugins whose `kv` callbacks each reach only
      their own prefix, whose `secrets` callbacks read no secret of another scope, and
      whose series each carry their own plugin id (decisions 3 and 33), and a row of a
      locked remote plugin outside its artifact's group refused (decision 3).
    - The tenant handle: a toy plugin of the test release that calls the function that
      provides `tenantMint` refused by the kernel (decision 7); `EnqueueTx` and `EmitTx`
      on a `sql` transaction with no handle and on a `platformSql` transaction refused,
      naming rule 4 (decision 8); a periodic registration with no handle refused,
      naming rule 4, and each run of one registered under a handle inserted and
      delivered under that tenant (decision 11).
    - ADR-045: the one-transaction leg of decision 25, a rollback leaving nothing in
      any participant; the arbitration of revocation against commit of decision 25, in
      both schedules; the one-process replica case of decision 11; the measurements of
      decision 25.
    - The required set: the `cli` profile boots with no database; `aiops` stops with
      the reason when a required key has no ACTIVE provider; in each group the shipped
      `dev` boots with the server rule on and passes the required-set audit with no
      `required-closure` error (decision 35); `restart-policy` gives up on a real
      infrastructure provider and the process exits with code 5 (decision 40).
    - `secret:` references: resolved in the own scope; refused across scopes; a live
      generation whose reference does not resolve rejected at admission with the row
      keeping its instance; at boot, with `secrets` composed, a row with a `secret:`
      reference waiting until the resolver registers and then ACTIVE with no other
      event, and an optional row whose reference does not resolve FAILED and a required
      one stopping boot; the same two cells at once, with the reason, in a profile with
      no row that needs `configRefsResolvers` and in the `cli` profile; a `secret:`
      reference of a row in the need closure of `secrets` failed, naming the cycle
      (decision 38).
    - The callbacks: each callback refused outside the instance's own scope; a write
      through the `kv` or `blob` callback is its own commit; the telemetry callback past
      each bound of decision 39, its excess dropped and counted.
    - Imports: `boot` and `loader` import no package of `sdk/def/sql` or
      `sdk/def/durable` and no pgx (decision 3); `sdk/remote` and `sdk/remotehost` link
      no pgx (decision 22).
    - The builder: a stateful plugin's suite run through the image path on a network of
      the run, with the kernel's store network never joined, and the same build with no
      DSN refused by name (decision 37).
    - Vet: `http-server`'s listener admitted, any other plugin's refused.

### Working rules

44. **Test first.** The acceptance test of each deliverable is committed, failing,
    before the code that makes it pass, marked with `sdk/testkit/expectfail` so that
    `make check` reports and counts it and no commit fails `make check`; the commit that
    makes it pass removes the mark (ADR-063 decision 29). Every fix lands with a test
    that fails on its base.

45. **Groups and review rounds.** Each group below is mergeable on its own, in this
    order, and each later group builds on the merged earlier ones. A group merges into
    `main` when a confirmation round on the head of its line finds no finding of high
    or medium severity and CI passes on that head; a low finding left open is recorded
    in `docs/design/s3-report.md` and fixed on `s3/integration` before the exit, after
    a case that fails on its base (ADR-063 decision 30, its note of 2026-12-04). A
    strict round runs on the whole step on the commit that the exit report names, and
    each of its findings is confirmed by a reproduction before it is fixed.
    1. **The transaction base.** The first addition to ADR-045 (decisions 20 to 24, not
       the ratification), the additions to ADR-034 (decision 3), ADR-048 (decision 26),
       ADR-060 (`Spec.Durable`, the layout of `driver/` and decision 30), ADR-063
       (decisions 26 and 27), ADR-044 and ADR-047 (decisions 36 and 37); the kernel
       read and the minor of `launch` with `moduleTable`, answering by entry and origin,
       `moduleSchemas`, `drained`, `availabilityRecheck`, their fakes and the `Tools`
       part of decision 36; the
       `Durable` field of the module table; the minor of `composition` with `Mounted`;
       the loader's origin scope; `internal/container` starting PostgreSQL, the
       program `tools/teststores`, and the kernel of the S2a and S2b exits on the store
       network; `sdk/def/tenants` with the provide function of `tenantMint`, and
       `tenant-handle`; `sdk/def/sql` with `platformSql`, `sdk/def/sql/v0/driver` with
       `sqlDriver` and its connections, `Maintain` included, `migrationSql`, the
       statement generator with its stamp of `tenant_id`, the migration applier with
       the row-level security and policies it writes and checks, the catalog with the
       guarded update, and the fake of the four keys; `sqlfake` on a DSN and the
       container, a database and a role prefix per instance; `sql-postgres` with the
       version tables and its recheck, the maintenance role and policy of a
       participant's namespace and `sql-platform`; `sdk/def/durable` with `Declare` and
       the `durable` leader for schemas, roles and migrations, its mint of handles and
       its creation before the verdict; the derivation of names and the clauses of
       checks 1 and 7 (decision 26); the toy stateful row that consumes `durable`; the
       bootstrap file, its six principals, the database's `CONNECT`, the role prefix
       and the kinds of role; pgx in `sdk`; `aiops-base` in `dev`; the required-set rule
       and its closure keys; the CI job `infra-suites` with PostgreSQL; PostgreSQL for
       `make check` and the jobs of decision 55 through `test-stores`; the `kernel-db`
       cells and their row in `08` §1.6.
    2. **`kv`, `jobs` and the durable class.** The `durable` field of `definition.yaml`
       with its `deflint` and `deftest` check and the addition to ADR-060 decision 7; the
       registration through `drained` and the check at admit and at apply; `kv` with
       `kv-postgres`; `jobs` with the jobs provider, its role id, its static migrator,
       River's roles and retention, queues and kinds, periodic schedules under a handle,
       the bucket, leadership and the one-process replica case; `Drained()` on `kv` and
       `jobs`; the reconcilers of the `kv` and job-kind namespaces.
    3. **`events` and the swap procedure.** `events` with the definition-owned outbox
       namespace, its version table and its writer role, and `events-outbox` with its
       `deliver` jobs keyed by the subscription; `Drained()` on `events`; the
       `drained` request of the socket and the render check, with the addition to
       ADR-062; the procedure of decision 30; `--accept-loss` refused;
       `aiops-test/events-poll`; the acknowledgements and their reconciler; the
       transaction leg, the arbitration of revocation against commit and the
       measurements of decision 25, and the second addition to ADR-045, which ratifies
       its S3 legs and edits its row of `08` §3.1 once they pass; `s0typedops` and
       `s0txprobe`, deleted once those cases pass (decision 49).
    4. **`secrets`, `kek`, `limiter` and `blob`.** `kek` with `kek-local-file`;
       `secrets` and the reconciler of its namespace; the scope of an artifact's rows and
       its cases, with the instantiable test plugin that declares a `kv` prefix, a
       `blob` prefix and a secret scope; `secret:` references with
       `configRefsResolvers`, the rule that decides between waiting and failing, the
       recheck of `config-refs` and the resolver's handle; `limiter`; `blob` with
       `blob-s3`, the S3 client of decision 16, and SeaweedFS, with the register entry
       of its image, in `test-stores`, in the job `infra-suites` and in `make check`;
       `Drained()` on `kek` and `blob`.
    5. **`http`, telemetry and the embedded engine.** `http` with `http-server` and its
       vet entries; `metrics`, `tracer` and `telemetry`; the embedded engine of
       `sqlfake` (decision 37).
    6. **The remote callbacks.** The callbacks of `kv`, `blob`, `secrets`, `metrics`
       and `tracer` with their protos and `adaptergen` extended to callbacks; the bounds
       of the telemetry callbacks; the addition to ADR-041 with the fixture's seeds and
       `calls()`, the travel of logs and the bounds' values; the additions to ADR-063
       for the require lists of its decision 43 and the `tenantMint` of the proxy of its
       decision 40; the remote manifest's `durable` entries admitted, read through the
       origin of the proxy row, together with the remote clause of check 9.
    7. **Purge.** ADR-042; the `purge` request of the socket and its addition to
       ADR-062; `plugin purge` of a plugin, an artifact or a remote artifact; the
       residue and purge cases.
    8. **The exit.** The restart suite of decision 40; the matrix cells of S3; the exit
       test of decision 42 with its third-party modules; the restart measurements of
       decision 40, the limits note and the lease-cost review; `s0workers` and
       `s0probe`, deleted with their `vetSkip` entries, the CI steps of the job
      `postgres` (`.github/workflows/ci.yml:621-711`) and their register importer lines,
       which leaves the job with no step and removes it (decision 49); the S3 caps
       settled; `docs/design/s3-report.md`.

46. **The standing rules of `08:680` apply as at S2a and S2b** (ADR-060 decision 32;
    ADR-063 decision 31). `make plugin-check` and CI run `plugin check` and a T3 boot on
    every plugin under `plugins/` and `examples/`; the T3 boot of an S3 provider runs
    against the DSN of decision 37 and, from group 4, the S3 endpoint, and the rule of
    decision 55 says where both come from. Nothing outside the closed vocabularies
    merges into `sdk/kernel`, `boot/` or `loader/`, and no domain definition enters
    `boot/` or `loader/`.

47. **Branch, commits, report.** S3 work lands on `s3/integration` and reaches `main` by
    merge. Commits follow Conventional Commits. Nothing is published outside the
    private repository: the exit's module proxy, images and keys exist only inside the
    test. The S2b exit report §7 leaves the public package index of `aiops-sdk` awaiting
    the general L14 gate, and a proxy URL as a module source for the builder and the
    offline build of ADR-044 decision 14 also waits for L14; the 2026-12-18 confirmation
    covers S2b publication and contribution only and clears neither item. S3 adds the
    Python callback clients of decision 39 without publishing an index or a package. S3
    closes on an exit report, `docs/design/s3-report.md`, in the form of the
    S2b report: every decision of this ADR with its status and its evidence. Under the
    delegation the report's approval is recorded as decided under the owner's
    delegation of 2026-12-05.
    Note of 2026-12-22. The owner confirmed the right to publish the code, the
    documents and the AI content of S3 to S8b in the public repository under
    Apache-2.0, and allowed branches and pull requests there (`08` §5.1 L14). The
    sentence above that nothing leaves the private repository gives way to this for the
    repository itself. The confirmation names no package index, module proxy, image
    registry or release tag, so those keep the conditions stated above.

48. **A written requirement is never weakened** (ADR-063 decision 33). Where the work
    finds that a line cannot be built as written, it stops on that point, and the
    decision is taken by a dated note here, under the delegation, that names every line
    it edits and keeps the requirement; a note "as built" never stands in for it.

49. **The S0 probes** (decided under the owner's delegation of 2026-12-05). Each probe
    under `plugins/jobs-river/internal/` stays until an S3 suite covers its property,
    and is then deleted with its `vetSkip` entry (`internal/vet/vet.go:31-42`), its CI
    step and its register importer; its recorded results under `test/spike/s0/results/`
    stay. `s0typedops` and `s0txprobe` are covered by group 3, by the one-transaction
    leg of decision 25, its arbitration of revocation against commit in both schedules
    and the jobs-role grant checks of group 2, and are deleted there once those cases
    pass in `infra-suites`: `s0typedops` commits and rolls back River, outbox and audit
    participants together and arbitrates revocation against commit, which needs the
    jobs and events providers, and ADR-045 rests its decision on it running "against
    PostgreSQL 16 on every push" (ADR-045:503-508), which `infra-suites` then does for
    the cases that replace it. `s0workers` is covered by groups 2 and 8, whose restart
    suite replaces its restart gates. The SQL authority boundary probe `s0probe` goes
    last, in group 8 beside `s0workers`, once the `sql` suite's negatives of group 1
    cover the escapes it found, with its `vetSkip` entry, its step under
    `continue-on-error` in the job `postgres` and its register importer line; its failed
    gate stays recorded in ADR-045 and is never converted into a pass. Options: (a) as
    above; (b) move them under `test/spike/s0`; (c) keep them all. Taken: (a);
    `vet.go:31-42` says to delete an entry when its directory is deleted, and (b) and
    (c) keep unowned probe code beside the real provider.

50. **Pins** (decided under the owner's delegation of 2026-12-05). S3 keeps pgx
    v5.11.0, River v0.51.2 and `postgres:16.15-trixie` by its digest, the pins that
    ADR-045's measurements used. pgx v5.13.0 and PostgreSQL 16.16 exist (read on
    2026-12-07); a bump of either is its own reviewed change with a new reading
    (ADR-054 decision 6), decided before the release. Options: (a) keep; (b) bump now;
    (c) add a newer major to the suite matrix. Taken: (a); the dialect contract is
    PostgreSQL 16 (`07:834`), and a bump in the middle of a step mixes two changes.

51. **What each ADR and addition settles**, at least:
    - ADR-042 (group 7): the bounds of decision 32; the approval tier of `plugin purge`
      and its form before and after S5; the clearing of an `external` namespace of a
      detached plugin (`00:435`); how `plugin-manager` reuses the rule at S6a.
    - ADR-045, first addition (group 1): decisions 20 to 24; the names of the catalog
      types; the roles and the bootstrap file. Second addition (group 3): the leg and the
      measurements of decision 25, the ratification of its S3 legs and the edit of its
      index row, with the audit leg open to S5 and the replica leg open to S4b.
    - ADR-034 (group 1): the read of decision 3, its lines and its verification; the
      lease-cost review (group 8).
    - ADR-041 (group 6): the layout of each callback and its handle, each definition
      with its own proto (decision 39); how logs travel; the bounds of the telemetry
      callbacks and their default values; the generated callback clients; the
      fixture's seeding arguments and `calls()` (its decision 51).
    - ADR-044 (group 1): the builder's base, the DSN input of decision 37 and the
      network of a run on the image path in place of no network when a DSN is given,
      never the kernel's store network.
    - ADR-047 (group 1): the kernel's two networks in its decision 15, the store
      network and the routed network, and the start of the kernel container on the
      store network in place of no network (decision 36), which supersedes the one
      detach of the no-network mode at step 4 of `plugin start` on Docker in its
      decision 45 and the internal network that holds the kernel alone on Podman in its
      decision 69, `plugin start` connecting the kernel to an instance's network with
      no detach on both; (group 4) the secret scope and the purge key of an artifact's
      rows read from its origin record (decision 26; ADR-047:75-78).
    - ADR-048 (group 1): the `durable` entry shape, platform tables included; the
      derivation of names; the clauses of check 1 for an in-process entry, with the
      refusal of a derived schema name equal to a definition-owned namespace's, and the
      two clauses of check 7 that read the distribution, the refusal of two modules
      that derive one name and the admission of a migrator by the allowed set of `jobs`
      (decisions 26 and 27); the rule of its decision 14 on `instantiable`, replaced so
      that such a plugin may declare a `kv` prefix, a `blob` prefix and a secret scope;
      the refusal of every `durable` entry of a remote manifest kept until group 6; the
      contribution-set clause of check 9 was built whole at S2b (ADR-063 decision 47;
      ADR-048:1545-1582), and the only S3 open item under ADR-048 decision 42 is the
      `durable` entries and their place in check 9
      (ADR-048:1594-1599, :1708-1718); group 6 admits the three kinds and refuses a
      schema or job kinds (decision 26).
    - ADR-054 (groups 1 to 6): the importers of pgx and River; the entry of each new
      upstream; the allow-list edit of decision 11 if the role id stands; the U1, U2
      and U7 clauses over the allow-list, which land with the first `aiops-base` row
      (ADR-054 decision 10).
    - ADR-059 (groups 4, 5 and 8): the scope that the dry run of its decision 16 gains
      for `secret:` references, and the rule that decides between waiting for a
      resolver and failing, in place of the refusal "until S3" of its decision 10
      (decision 38); the probe of decision 17; the limits note
      of decision 40.
    - ADR-060 (groups 1 and 2): `Spec.Durable` and the engines of decision 37 against
      its decision 29, the layout of `driver/` against its decision 7 (decision 22), and
      the clean machine of its decision 30, which also holds the database and
      object-store containers and the bootstrap and key files (decision 36), each in
      group 1; the `durable` field of decision 6 and the check of `Drained()` (group 2).
      Its decision 43 stands (decision 7).
    - ADR-061 (groups 1 and 7): the required set of decision 35; `plugin purge` in
      `command-plugin`.
    - ADR-062 (groups 3, 5 and 7): the read-only `drained` request and the edit of its
      decision 15 that admits it (decision 30); `http-server` on the listener
      allow-list; the `purge` request and the extension of that edit to it (decision
      32).
    - ADR-063 (groups 1 and 6): in group 1, the row of its decision 26 table that puts
      `tenant-handle` and the tenant handle at S4a (`ADR-063:683-704`, the row at `:688`),
      now S3 (decision 7), and its decision 27, whose S2b exit starts the kernel
      container with no network (`test/internal/exitenv/kernel.go:47`, described at
      `ADR-063:741`, `:755-756`), now on the store network (decision 36); in group 6,
      the require lists of the remote modules in its decision 43
      (`ADR-063:2644-2675`), and its decision 40 (`ADR-063:2616-2620`), whose proxy gains
      `tenantMint` at S4a, now in group 6 (decision 39). This ADR and those additions
      supersede the S2b exit report §7 S4a row for `tenant-handle`, the tenant handle and
      the proxy's `tenantMint`; the bound view of `sidecars`, the `tenants` callback and
      remote tenant/replica handling stay at S4a. Each addition names the line it
      supersedes.

### The licence rule and the readings

52. **Nothing merges unread** (ADR-063 decision 35). A new linked module, baked-in
    tool, image or data set merges only with its licence read at a primary source at the
    pin and entered in the licence record; its transitive licences scanned on every
    shipped artifact that links it; an entry in the upstream register with its
    importers; and, for anything linked, a licence on L7 (`08:1345`). The entry and the
    row land in the commit that first uses it. What follows was read on 2026-12-07 for
    this ADR; it prepares the entries and replaces none.

    | Component, version and use | What was read | What it holds |
    |---|---|---|
    | pgx v5.11.0, linked (pin kept); v5.13.0 the latest | The `LICENSE` at the pin (2026-11-23) and at v5.13.0 | MIT. Importers at S3: `sdk/def/sql` and its fake, `sqlfake`, `sql-postgres`, `sql-platform`, `kv-postgres`, the jobs provider, `events-outbox`, `aiops-test/events-poll`; `00:268` names them in group 1 |
    | River v0.51.2, five modules, linked unmodified; still the latest | The register's reading of 2026-11-23; River's web site for a mark policy | MPL-2.0 and MIT, L8. The site links no trademark or name-use page and its footer reserves all rights, so the mark stays `needs-approval` (decision 11) |
    | `postgres:16.15-trixie` by digest, tool | The register entry; the PostgreSQL project's version list | 16.16 is the latest 16.x minor, supported to 2028-11-09 (decision 50) |
    | `aws-sdk-go-v2` v1.49.0 and its `service/s3` v1.117.1; `smithy-go` v1.28.13; a candidate | `LICENSE.txt` and `NOTICE.txt` of the SDK at the tag's commit `d5b564ee`; the `go.mod` of `service/s3`; the `LICENSE` of smithy-go at `fb2eb9ba` | Apache-2.0 with a notice naming the copyright holders; `service/s3` requires nine more modules of the SDK and smithy-go and no `golang.org/x` module; smithy-go is Apache-2.0 with a notice. The licence files of the other modules were not read |
    | `minio-go` v7.4.1; rejected | `LICENSE`, `NOTICE` and `go.mod` at `1a663bb8` | Apache-2.0 with a notice; fourteen direct requires; raises `golang.org/x/net` to v0.60.0 and protobuf-go to v1.36.12; its name matches the refused entry `minio` under U1 |
    | SeaweedFS, open-source image, tool in CI and the exit | The `LICENSE` at the head of the project | Apache-2.0. The image tag and digest are not read; the image holds an Alpine layer with busybox, GPL-2.0 (licence:53); the release checks of L9 apply |
    | The embedded PostgreSQL wrapper that licence:70 names, v1.34.0; not linked | `LICENSE`, `go.mod` and sources at `490777ee`; the `LICENSE` of its xz decompressor at `48954b62` | MIT; its non-test code imports an xz decompressor whose text puts every file in the public domain with no SPDX licence, outside L7; imports a second PostgreSQL driver (MIT); fetches binaries at test time; its 16.x constant is 16.9.0. The engine of decision 37 is built without it |
    | `testcontainers-go` v0.45.0; not linked | `LICENSE` and `go.mod` at `b4fe8211` | MIT; sixteen direct requires, among them the container engine's client and API modules, containerd, gopsutil v4 and purego; raises `golang.org/x/crypto` to v0.58.0 and `golang.org/x/sys` to v0.49.0; needs a container runtime |
    | `go.opentelemetry.io/proto/otlp` v1.11.0, linked from group 6 | `LICENSE` at `56a07c4b`; the `go.mod` of v1.11.0 and v1.11.1 | Apache-2.0; v1.11.0 requires grpc-go v1.82.1, grpc-gateway v2.29.0 and protobuf-go v1.36.11, the versions of the graph; v1.11.1 raises grpc-go to v1.84.0. It ships Go code and no `.proto` source, so the callback carries its messages as bytes (decision 39); importers: `sdk/remotehost` and `aiops/remote` |
    | The OTel Go SDK v1.48.0 and its OTLP exporters; not linked | `LICENSE` at `5c813623`; the `go.mod` of `otlptracehttp` v1.48.0 and v1.44.0 | Apache-2.0 with a BSD-3-Clause section; v1.48.0 raises grpc-go to v1.85.0; v1.44.0 moves no pin (decision 18) |
    | The Prometheus Go client v1.25.0; not linked | `LICENSE` at `0d88875b` | Apache-2.0 |
    | connect-go v1.21.1; not linked | `LICENSE` at `c4ad2c43` | Apache-2.0 (decision 17) |
    | `nats.go` v1.56.0; not linked | `LICENSE` at `d18c9e7a` | Apache-2.0; `events-nats` keeps its trigger |
    | Redis 8 and Valkey; not used | The licence file at the head of each | Redis is offered under RSALv2, SSPLv1 or AGPLv3, all outside L7; Valkey is BSD-3-Clause. `kv` is `kv-postgres` |
    | `golang.org/x/time` v0.16.0; not used | The module proxy's version list | `limiter` is on the standard library (decision 15) |

    Not read, and each read before its first use:
    - the licence file of each module of `aws-sdk-go-v2` that the import adds, if the
      measurement of decision 16 takes the library;
    - the SeaweedFS image, its tag, digest and layers, and its mark policy;
    - the OTLP package of the Python SDK's telemetry callback client (ADR-063 decision
      52);
    - for the embedded engine of decision 37: the decompressor under an L7 licence that
      it links, the archive of PostgreSQL 16 binaries that it fetches, by digest, and the
      notices of those binaries and of the libraries they carry;
    - the cloud KMS client of `kek-kms`, before P2.

53. **Legal and licence points for the owner at the release.** Each takes the
    conservative written fallback now and is listed in the S3 report and in the release
    checklist:
    1. River's name in the id of the jobs provider: the role id `jobs-queue` until the
       mark is cleared (ADR-054 decision 24; decision 11). Open: ask the mark's owner
       for written permission, or read a policy if one is published.
    2. "S3" in `blob-s3` (licence Q14, licence:216): kept under the stated exception of
       `00:268` and T9 (`08:1374`). The copy of Q14 in `08:1515` lacks the clause and is
       corrected with the register entry of `blob-s3` in group 4.
    3. PostgreSQL in `sql-postgres` and `kv-postgres` (licence Q4, licence:206): kept
       under the dialect exception of `00:268`.
    4. The embedded PostgreSQL engine: built at S3 on a decompressor under an L7
       licence (decision 37). The wrapper named by licence:70 stays unlinked, since the
       public-domain text of its decompressor is outside L7 (`08:1345`). Open: whether
       the owner reviews and records that text by name, which would allow the wrapper.
    5. SeaweedFS: pulled by digest, used as a tool at S3, mark policy unread; no id names
       it.
    6. The timing of the cloud KMS client in L13 (`08:1351`) and licence:72, "S0 to
       S2b", is past with no reading; it is read before P2 with `kek-kms`, and both lines
       are corrected when it is read.

### Line budgets

54. Physical lines of production Go, measured by `tools/kernelcheck lines` and enforced
    in CI and the Makefile from each package's first commit, under the rules of ADR-060
    decision 35 and ADR-063 decision 36: growth past a provisional cap before the exit
    is decided by a dated note here, and at the S3 exit each provisional cap becomes the
    measured count plus ten per cent, rounded up to the next hundred, with this ADR,
    `ci.yml`, the Makefile and the caps list of `tools/kernelcheck` changed together. A
    package S3 grows that the table does not name keeps its S2b exit cap, and a package
    S3 adds that the table does not name gets a provisional cap by a dated note here in
    the commit that adds it. Generated files count against no cap and are listed apart
    (ADR-063 decision 53).

| Package | Measured at the S2b exit | S2b exit cap or count | Cap during S3 |
|---|---|---|---|
| `sdk/kernel` | 8,175 | 8,200 | 8,200, unchanged unless the ADR-034 addition of decision 3 raises it |
| `loader` | 1,220 | 1,300 | 1,300, unchanged |
| `boot` | 10,776 | 11,900 | 12,900 (11,900 + 1,000), provisional (13,100 from a note of 2026-12-23) |
| `sdk/plugin` | 1,371 | 1,600 | 2,100 (1,600 + 500), provisional |
| `internal/plugingen` | 1,098 | 1,300 | 1,600 (1,300 + 300), provisional |
| `internal/builder` | 4,091 | 4,600 | 4,900 (4,600 + 300), provisional |
| `internal/vet` | 1,271 | 1,300 | 1,500 (1,300 + 200), provisional (1,600 from a note of 2026-12-23) |
| `plugins/operations/internal/operations` | 7,122 | 7,900 | 8,500 (7,900 + 600), provisional |
| `plugins/command-plugin` | 583 | 700 | 800 (700 + 100), provisional |
| `plugins/reload-socket/internal/socket` | 139 | 200 | 400 (200 + 200), provisional |
| `plugins/config-refs`, its package `internal/refs`; `sdk/def/configrefs/v0`, its suite | 105, 179; 48, 184 | 400, 400; 300, 300 | 400, 400; 300, 500 (conformance 300 at S2a), provisional |
| `sdk/def/launch/v0`, its suite; `sdk/def/loader/v0` | 996, 495; 450 | no cap line; 600; no cap line | 1,296 (996 + 300), 900 (600 + 300); 500, provisional |
| `sdk/def/composition/v0`, its suite | 109, 180 | no cap line; 200 | 209 (109 + 100), 400 (200 + 200), provisional |
| `plugins/reload` with `internal/engine`; `sdk/def/reload/v0`, its suite | 876; 532, 141 | no cap line; no cap line; 200 | 1,176 (876 + 300); 682 (532 + 150), 400 (200 + 200), provisional |
| `sdk/def/operations/v0`, fake, suite | 875, 1,758, 1,921 | 1,000, 2,000, 2,200 | 1,100 (1,000 + 100), 2,100 (2,000 + 100), 2,400 (2,200 + 200), provisional |
| `sdk/remotehost` | 1,775 | 2,000 | 2,900 (2,000 + 900), provisional |
| `plugins/remote` with `internal/proxy` | 1,199 | 1,400 | 2,300 (1,400 + 900), provisional |
| `sdk/remote/kernelside`; `tools/adaptergen` | 1,919; 2,100 | 2,200; 2,400 | 2,600 (2,200 + 400); 2,800 (2,400 + 400), provisional |
| `internal/container` | 1,909 | 2,100 | 2,600 (2,100 + 500), provisional (2,700 from a note of 2026-12-23) |
| `internal/authoring` | 1,634 | 1,800 | 1,900 (1,800 + 100), provisional |
| `python`, the Python SDK under its `lang=python` cap | 3,359 | 3,700 | 4,300 (3,700 + 600 for the five callback clients of decision 39), provisional |
| `plugins/operations/internal/unit` | 257 | 300 | 300, unchanged |
| `internal/packsuite` | 310 | 400 | 400, unchanged |
| `internal/remotesuite` | 446 | 500 | 500, unchanged |
| `sdk/remote`, the root package | 388 | 500 | 500, unchanged |
| `sdk/remote/handshake` | 0 hand-written Go, generated listed apart | 100 | 100, unchanged |
| `sdk/remote/v0` | 0 hand-written Go, generated listed apart | 100 | 100, unchanged |
| `sdk/testkit/expectfail` | 119 | 200 | 200, unchanged |
| `templates` | 196 | 300 | 300, unchanged |
| `sdk/def/sidecars/v0`, fake, suite | 89, 174, 270 | 100, 200, 300 | 100, 200, 300, unchanged |
| `plugins/sidecars-static` | 559 | 700 | 700, unchanged |
| `tools/teststores` | new | new | 200 |
| `sdk/def/tenants/v0`, fake, suite; `plugins/tenant-handle` | new | new | 300, 200, 400; 200 |
| `sdk/def/sql/v0` (skipping `driver`, `fake` and `conformance`), `driver`, fake, suite; `sdk/testkit/sqlfake`, its embedded engine | new | new | 800, 1,500 (1,800, then 2,000, then 2,500, from the notes of 2026-12-22; 2,800 from a note of 2026-12-23), 800, 1,500 (1,700 from a note of 2026-12-22); 300, 500 |
| `plugins/sql-postgres`; `plugins/sql-platform` | new | new | 2,500; 1,000 |
| `sdk/def/durable/v0`, fake, suite; `plugins/durable` | new | new | 500, 500, 1,000; 2,500 (2,800 from the notes of 2026-12-23) |
| `sdk/def/kv/v0`, fake, suite; `plugins/kv-postgres` | new | new | 300, 300, 700; 900 |
| `sdk/def/jobs/v0`, fake, suite; the jobs provider | new | new | 600, 700, 1,400; 2,500 |
| `sdk/def/events/v0`, fake, suite; `plugins/events-outbox` | new | new | 500, 500, 1,200; 1,600 |
| `sdk/def/secrets/v0`, fake, suite; `plugins/secrets` | new | new | 300, 300, 600; 1,000 |
| `sdk/def/kek/v0`, fake, suite; `plugins/kek-local-file` | new | new | 150, 200, 500; 400 |
| `sdk/def/limiter/v0`, fake, suite; `plugins/limiter` | new | new | 300, 300, 700; 900 |
| `sdk/def/blob/v0`, fake, suite; `plugins/blob-s3` | new | new | 300, 300, 700; 900 with a library, 1,500 with the standard-library client |
| `sdk/def/http/v0`, fake, suite; `plugins/http-server` | new | new | 400, 400, 900; 1,500 |
| `sdk/def/metrics/v0` and `sdk/def/tracer/v0`, each with fake and suite; `plugins/telemetry` | new | new | 300, 300, 500 each; 900 |
| each `sdk/remote/def/<name>/v0` of decision 39 | new | new | 100, hand-written Go only |

Every new cap in the last column is provisional. The S2b exit caps and counts are those
of ADR-063 decision 36 at `main` `95fde453`, as `ci.yml`, the Makefile and
`tools/kernelcheck/caps_test.go` hold them. "No cap line" is a package that has no cap
line at the S2b exit and keeps its S2b exit count as the baseline; a package that S3
adds gets a provisional cap by a dated note in the commit that adds it, and any other
S2b-added package, `sdk/testkit/cycle` and `sdk/testkit/ocitest` included, keeps its
S2b exit cap. The coverage gate of 100 per cent stays on `sdk/kernel`, `boot` and
`loader` (`00:305`).
#### The caps at the S3 exit

Note of 2026-12-24. No cap of S3 is provisional any more. Each is the measured count plus ten
per cent, rounded up to the next hundred, at least 100, in this table, the Makefile, `ci.yml`
and `tools/kernelcheck/caps_test.go`, and `TestS3CapsAreSettled` holds the four together.
`sdk/def/internal/scopetest`, a package of S3 that had no cap, has one from here. The counts are
of the commit that settles them; where a later fix takes a count past the hundred of its cap,
the row is measured again, as at the exit of S2b.

| Package | Measured | S3 exit cap |
|---|---|---|
| `boot` | 12,306 | 13,600 |
| `cmd/aiopsctl/smokeboot` | 298 | 400 |
| `internal/authoring` | 1,900 | 2,100 |
| `internal/builder` | 4,393 | 4,900 |
| `internal/container` | 2,544 | 2,800 |
| `internal/plugingen` | 1,190 | 1,400 |
| `internal/sqlsite` | 111 | 200 |
| `internal/vet` | 1,278 | 1,500 |
| `plugins/blob-s3:plugins/blob-s3/internal/s3` | 587 | 700 |
| `plugins/command-plugin` | 612 | 700 |
| `plugins/config-refs` | 130 | 200 |
| `plugins/config-refs/internal/refs` | 192 | 300 |
| `plugins/durable:plugins/durable/internal/core` | 2,774 | 3,100 |
| `plugins/events-outbox:plugins/events-outbox/internal/core` | 1,033 | 1,200 |
| `plugins/http-server:plugins/http-server/internal/core` | 454 | 500 |
| `plugins/jobs-queue:plugins/jobs-queue/internal/core` | 1,485 | 1,700 |
| `plugins/kek-local-file` | 186 | 300 |
| `plugins/kv-postgres` | 381 | 500 |
| `plugins/limiter:plugins/limiter/internal/bucket` | 625 | 700 |
| `plugins/operations/internal/operations` | 7,615 | 8,400 |
| `plugins/reload-socket/internal/socket` | 138 | 200 |
| `plugins/reload:plugins/reload/internal/engine` | 972 | 1,100 |
| `plugins/remote:plugins/remote/internal/proxy` | 1,957 | 2,200 |
| `plugins/secrets:plugins/secrets/internal/envelope` | 522 | 600 |
| `plugins/sql-platform` | 464 | 600 |
| `plugins/sql-postgres` | 1,034 | 1,200 |
| `plugins/telemetry` | 326 | 400 |
| `plugins/tenant-handle` | 26 | 100 |
| `python` | 3,784 | 4,200 |
| `sdk/def/blob/v0` | 90 | 100 |
| `sdk/def/blob/v0/conformance` | 448 | 500 |
| `sdk/def/blob/v0/fake` | 149 | 200 |
| `sdk/def/composition/v0` | 127 | 200 |
| `sdk/def/composition/v0/conformance` | 278 | 400 |
| `sdk/def/configrefs/v0` | 215 | 300 |
| `sdk/def/configrefs/v0/conformance` | 351 | 400 |
| `sdk/def/durable/v0` | 495 | 600 |
| `sdk/def/durable/v0/conformance` | 346 | 400 |
| `sdk/def/durable/v0/fake` | 257 | 300 |
| `sdk/def/events/v0` | 146 | 200 |
| `sdk/def/events/v0/conformance` | 786 | 900 |
| `sdk/def/events/v0/fake` | 372 | 500 |
| `sdk/def/http/v0` | 95 | 200 |
| `sdk/def/http/v0/conformance` | 390 | 500 |
| `sdk/def/http/v0/fake` | 208 | 300 |
| `sdk/def/internal/scopetest` | 129 | 200 |
| `sdk/def/jobs/v0` | 306 | 400 |
| `sdk/def/jobs/v0/conformance` | 1,188 | 1,400 |
| `sdk/def/jobs/v0/fake` | 742 | 900 |
| `sdk/def/kek/v0` | 41 | 100 |
| `sdk/def/kek/v0/conformance` | 205 | 300 |
| `sdk/def/kek/v0/fake` | 124 | 200 |
| `sdk/def/kv/v0` | 64 | 100 |
| `sdk/def/kv/v0/conformance` | 696 | 800 |
| `sdk/def/kv/v0/fake` | 276 | 400 |
| `sdk/def/launch/v0` | 1,255 | 1,400 |
| `sdk/def/launch/v0/conformance` | 655 | 800 |
| `sdk/def/limiter/v0` | 116 | 200 |
| `sdk/def/limiter/v0/conformance` | 363 | 400 |
| `sdk/def/limiter/v0/fake` | 250 | 300 |
| `sdk/def/loader/v0` | 461 | 600 |
| `sdk/def/metrics/v0` | 298 | 400 |
| `sdk/def/metrics/v0/conformance` | 404 | 500 |
| `sdk/def/metrics/v0/fake` | 205 | 300 |
| `sdk/def/operations/v0` | 967 | 1,100 |
| `sdk/def/operations/v0/conformance` | 2,110 | 2,400 |
| `sdk/def/operations/v0/fake` | 1,824 | 2,100 |
| `sdk/def/reload/v0` | 612 | 700 |
| `sdk/def/reload/v0/conformance` | 154 | 200 |
| `sdk/def/secrets/v0` | 59 | 100 |
| `sdk/def/secrets/v0/conformance` | 324 | 400 |
| `sdk/def/secrets/v0/fake` | 224 | 300 |
| `sdk/def/sql/v0` | 684 | 800 |
| `sdk/def/sql/v0/conformance` | 1,629 | 1,800 |
| `sdk/def/sql/v0/driver` | 2,721 | 3,000 |
| `sdk/def/sql/v0/fake` | 773 | 900 |
| `sdk/def/tenants/v0/conformance` | 145 | 200 |
| `sdk/def/tenants/v0/fake` | 36 | 100 |
| `sdk/def/tenants/v0:sdk/def/tenants/v0/internal` | 96 | 200 |
| `sdk/def/tracer/v0` | 130 | 200 |
| `sdk/def/tracer/v0/conformance` | 275 | 400 |
| `sdk/def/tracer/v0/fake` | 107 | 200 |
| `sdk/plugin` | 1,565 | 1,800 |
| `sdk/remote/kernelside` | 1,947 | 2,200 |
| `sdk/remotehost:sdk/remotehost/telemetry` | 2,435 | 2,700 |
| `sdk/testkit/sqlfake` | 266 | 300 |
| `sdk/testkit/sqlfake/embedded` | 334 | 400 |
| `tools/adaptergen` | 2,205 | 2,500 |
| `tools/teststores` | 171 | 200 |

S3 leaves these as the exits before it fixed them: `sdk/kernel` at 8,200, `loader` at 1,300,
`plugins/operations/internal/unit` at 300, `internal/packsuite` at 400,
`internal/remotesuite` at 500, `sdk/remote` at 500, `sdk/remote/handshake` at 100,
`sdk/remote/v0` at 100, `sdk/testkit/expectfail` at 200, `templates` at 300,
`sdk/def/sidecars/v0` at 100, `sdk/def/sidecars/v0/fake` at 200,
`sdk/def/sidecars/v0/conformance` at 300, `plugins/sidecars-static` at 700, `.` at 100,
`cmd/aiopsctl:internal/aiopsctl` at 300, `plugins/operations` at 200,
`plugins/reload-socket` at 400, `sdk/testkit/cycle` at 200, `sdk/testkit/ocitest` at 400,
`sdk/def/echoers/v0` at 100, `sdk/def/echoers/v0/fake` at 300,
`sdk/def/echoers/v0/conformance` at 800, `sdk/def/stampers/v0` at 100,
`sdk/def/stampers/v0/fake` at 300, `sdk/def/stampers/v0/conformance` at 800,
`sdk/def/clock/v0/conformance` at 200, `sdk/def/commands/v0` at 700,
`sdk/def/commands/v0/fake` at 200, `sdk/def/commands/v0/conformance` at 800, `plugins/cli`
at 200, `plugins/command-profile` at 300, `plugins/command-trust` at 100,
`plugins/command-dist` at 200, `plugins/command-key` at 100, `sdk/remote/def/*/v*` at 100.

### CI jobs

55. Added to `.github/workflows/ci.yml` and mirrored in the Makefile:
    - the job `infra-suites` and `make infra-suites`: PostgreSQL 16.15 by digest from
      group 1 and SeaweedFS by digest from group 4, with the register entry of its image
      (decision 52), each started by `test-stores` below; every case that needs either,
      the `sql` suite on
      `sql-postgres` and on `sqlfake` with each engine, every provider suite, the T3
      boot of each S3 provider and the S3 matrix cells; it fails, and does not skip,
      when a case does not run;
    - **a database for `make check` from group 1** (decided under the owner's
      delegation of 2026-12-05). From group 1 five steps that `make check` runs need
      PostgreSQL, and from group 4 an S3 endpoint: `plugin-check` boots a row of every
      plugin ACTIVE and fails on a skip (`Makefile:444-452`;
      `cmd/aiopsctl/check_test.go:117-146`, `:391` onward); the shipped-dev boot test boots `dev`, which
      lists `aiops-base` from group 1, and has no short skip
      (`cmd/aiops/main_test.go:31`, `:93`); a release build runs the suites of every
      first-party plugin (`internal/builder/build.go:176-183`; `suites.go:279-301`); and
      the steps of the modules `sdk/testkit` and `sdk` run `go test` with no `-short`
      (`Makefile:631-633`; `ci.yml:74-94`), where the fake of `sql` and `sqlfake` run on
      PostgreSQL. The rule: `make check` first runs a target `test-stores`, which takes
      the DSN and the endpoint from the variables `AIOPS_TEST_DSN` and `AIOPS_TEST_S3`
      and, where one is unset, starts the register's container by digest when a
      container runtime is present, through `go run ./tools/teststores`, the program of
      the root module that imports the container support of decision 36, which
      publishes each store on the host's loopback and attaches it to a network of the
      run with no route out (decision 36). It writes both variables, and the network's
      name with the DSN and endpoint that a container on it reaches, into
      `$(RUNTIME_DIR)/stores.env`, a name apart from the `$(RUNTIME_DIR)/env` that the
      target `container-runtime` of S2b writes; every later line of `make check`
      sources it, the two module steps included, since those modules cannot import the
      root module's container support, and a make prerequisite cannot export a
      variable into the lines that follow it. `make check` runs its steps in
      one recipe under a shell `trap` that stops the containers that `test-stores`
      started, on success and on failure, and `make test-stores-clean` removes any that
      an interrupted run left. Where no runtime is present and no DSN is given, the steps
      run with no DSN and `sqlfake` takes the embedded engine (decision 37), from group 5;
      before group 5, and for an S3 endpoint at any group, the step fails naming the
      variable, never skipping, since no embedded engine of the object store exists.
      `-short` skips only the provider suites inside `go test -race -short`, which
      `infra-suites` runs; the five steps above do not skip. Options: (a) as above; (b)
      the steps skip without a database, as `-short` does. Taken: (a); (b) fails
      `plugin-check` by its own rule and leaves a release attesting suites that did not
      run (ADR-060 decision 50);
    - **the stores of the CI jobs** (decided under the owner's delegation of
      2026-12-05). No store is a service container of a job. A service runs on the
      runner's own daemon and starts before the first step, and the target
      `container-runtime` of S2b stops that daemon with `sudo` and starts the pinned one
      in the jobs `test`, `remote-runtime` and `s2b-exit`, as S2b's group 3 and its exit
      build them (group 1 reads them again at the S2b exit commit, decision 1), so a
      service would be gone before `plugin-check` and the release builds that need it; a
      service also takes no command, which SeaweedFS needs, and is reached only on the
      host's loopback, which no container on a network with no route out reaches. The
      jobs `test`, `builder`, `builder-image`, `s1-suites`, `infra-suites` and
      `remote-runtime`, and `systemd-units` if a case of it builds a release, which
      group 1 reads against the S2b exit commit, therefore gain a step `make
      test-stores`, PostgreSQL from group 1 and SeaweedFS from group 4, which appends
      `$(RUNTIME_DIR)/stores.env` to `$GITHUB_ENV`, comes after the step `make
      container-runtime` in a job that runs it, so the stores run on the pinned runtime,
      and is matched by a last step that always runs and stops them. Every later step
      then has `AIOPS_TEST_DSN` and `AIOPS_TEST_S3`, the steps of `sdk/testkit` and
      `sdk` in the job `test` included, and the builder's container of `builder-image`
      joins the network of the stores as the network of its run (decision 37).
      `s1-suites` is among them because `TestInstallAndEnableReachARunningProcess` boots
      the shipped `dev` through the test distribution (`test/dist/dist.go:131-139`), and
      `remote-runtime` because its `TestRemoteVerifyAndSmoke` builds the test release,
      which runs the suites of every first-party plugin. The exit jobs `s2a-exit`,
      `s2a-exit-local`, `s2b-exit`, `s3-exit` and `s3-exit-restart` take their stores
      from their harnesses, which start them inside each environment that needs them,
      with the bootstrap and key files on the clean machines (decisions 36 and 42).
      Options: (a) as above; (b) service containers, the form of the job `postgres`.
      Taken: (a); (b) fails in every job that swaps the runtime and cannot serve a
      container on a network with no route out;
    - the job `s3-exit` and `make s3-exit` (decision 42), with X1 to X4, X6 and X7, and
      the job `s3-exit-restart`, a matrix of one job per provider of decision 40 that
      runs X5 for that provider, about 10 minutes of cycles each on top of the build of
      the test release, each under a timeout of 120 minutes; `make s3-exit` runs both.
      Note of 2026-12-23: the job `s3-exit` has 240 minutes until its first runs say what
      it needs, since it runs the four parts of `make infra-suites` one after the other and
      builds three distributions; `go test` has 170 of them;
    - the require lists, by the closed modfile check
      (`tools/kernelcheck/main.go:534-541`): `sdk` with pgx and the five lines of its
      graph (decision 22), and from group 5 the decompressor of the embedded engine
      with the lines its check then finds, since the tests of the `sql` fake in `sdk`
      reach the embedded engine through `sdk/testkit/sqlfake`, and Go lists in a
      module's `go.mod` every module that provides a package its own tests import;
      `sdk/testkit`, whose existing module (`sdk/testkit/go.mod`) is today built,
      vetted and tested only (`Makefile:632`; `ci.yml:80-85`), while the closed
      modfile check covers only `sdk/kernel`, `sdk`, `sdk/remote` and `sdk/remotehost`
      (`Makefile:652-657`; `ci.yml:140`, `:152`, `:157-158`); group 1 adds a closed
      `kernelcheck modfile sdk/testkit ...` list to the Makefile and `ci.yml` with
      `sdk/kernel`, `go.uber.org/goleak`, `sdk`, pgx and the five lines of its graph,
      and from group 5 the decompressor of the embedded engine with the lines its check
      then finds; `sdk/remotehost`, and `sdk/remote` if its check finds them, with the
      OTLP lines from group 6 (decision 39), and neither with pgx (decision 22); the
      served `go.mod` goldens of those modules (`internal/builder`,
      `TestServedGoMod`) change with them; `deflint` with its one exception;
    - the register check with each new entry, the caps of decision 54, and the U1, U2 and
      U7 clauses over the allow-list;
    - the job `postgres` loses each S0 step as decision 49 deletes its probe, and
      leaves `ci.yml` with the last two in group 8;
    - `restart-full.yml` gains the S3 run of decision 40 at full scale, manual only, a
      rehearsal of the run by hand on the dedicated host (decisions 25 and 40): a matrix
      of one job per provider, 30 cycles of 60 s each, about 30 minutes, under its
      timeout of 350 minutes; its S0 job leaves with `s0workers` in group 8;
    - the manual workflow `measure-s3.yml` of decision 25, a rehearsal in the same way;
    - Note of 2026-12-23: `s2a-exit`, `s2a-exit-local` and `s2b-exit` ran `make test-stores`
      from group 1 on, since their harness had no stores for the suites of the pipeline.
      The harness has them now, and the jobs start none; their Makefile targets leave out a store
      that is given. So their next run proves the stores of the pipeline before `s3-exit`
      depends on them;
    - the jobs `s2a-exit`, `s2a-exit-local` and `s2b-exit` stay green with the
      containers and files above (decision 36).

## Consequences

- The S3 exit is decidable: seven steps on one process in three environments, the
  cases of decision 43 and the matrix cells of S3.
- The tenant handle, `tenantMint` and `tenant-handle` are S3; `00:575` and `08:701` say
  so from this commit, and the S4a ADR starts from them.
- The outbox is a definition-owned namespace of the `events` definition, and River's
  tables are named as the one exception to forced row-level security, in `00:335` from
  this commit.
- The database has four logins: the runtime login of `sql-postgres`, and the platform,
  migration and role-admin logins of `sql-platform`; only `durable` reaches the
  migration owner and the role-admin login, through `migrationSql`, no plugin's file
  runs on a login that can create a role, and the runtime login is never a member of
  the owner. A participant's maintenance role sees every tenant on its own namespace's
  tables, and every other role, the participant's caller-path role included, only the
  tenant of its handle. Every role name carries the prefix of its site database and a
  letter of its kind, and every schema name, and the name of every role of a plugin,
  derives from its plugin id one to one within the length of a PostgreSQL identifier.
  No login of one site's database connects to another's on a shared cluster.
- Every table of a schema applied from SQL files, platform tables excepted, carries
  `tenant_id`, forced row-level security and only the policies that the migration
  applier writes, which it checks before the version commits; no plugin's file
  decides them.
- Rule 4 of the transaction contract holds at S3 by refusal: `jobs` and `events` take
  no transaction without a tenant, `jobs` no periodic schedule without a handle, and
  the platform form lands at S4a with its first consumer.
- The applied version of a schema is readable in the schema itself, so a stateful row
  needs no `durable` row in its process, and the role split stays a deployment change;
  `sql-postgres` and `config-refs` end a wait on their own facts through
  `availabilityRecheck`. `durable` creates what a mounted candidate adds before its
  verdict, so a stateful row can be enabled in a running process.
- The secret scope, the `kv` and `blob` prefixes and the purge key of a row under an
  installed artifact's group are the artifact's.
- The module `sdk` requires pgx v5, imported only by `sdk/def/sql/v0/driver` and the
  fake and suite of `sql`, so `sdk/remote` and `sdk/remotehost` link no driver;
  `sdk/testkit` requires `sdk` and pgx, and every plugin with a schema needs PostgreSQL
  for its solo test, through a DSN, the container that `aiopsctl` starts or the
  embedded engine, in that order.
- Definition minors, attached to the S2b exit baselines recorded on 2026-12-19:
  `pluginApi` gains one from 0.4 for `Spec.Durable`; `launch` gains one from 0.6 (suite
  6) with `moduleTable`, `moduleSchemas`, `drained`, `availabilityRecheck` and the
  `Tools` part; `composition` gains one from 0.1 (suite 1) with `Mounted`; `loader`
  gains one from 0.3 (suite 3) with the origin scope; all in group 1. `reload` gains one
  from 0.2 (suite 1) with the `drained` request in group 3 and one with the `purge`
  request in group 7; `configrefs` gains one from 0.1 (suite 1) with
  `configRefsResolvers` and the scope of the dry run in group 4; `operations` gains one
  from 0.6 (suite 24) with `purge` in group 7. `sidecars` stays at 0.1 (suite 2) and is
  not changed here. Every manifest, attestation and golden that names an old minor is
  regenerated in the commit that changes it, from those S2b exit versions and suite
  revisions.
- `dev` and `make check` need PostgreSQL from group 1 and an S3 endpoint from group 4,
  and so do the clean machines of the S2a and S2b exits and the release build, whose
  image path joins a network of its own run, never the kernel's store network, when it
  is given a DSN. CI starts every store through `test-stores` or an exit harness,
  never as a service container.
- A remote plugin's `kv` and `blob` prefixes and secret scope are read from its kept
  manifest through the origin of its proxy row, and `plugin purge` of its artifact
  reaches them; a secret in a remote plugin's own scope is first written at S4a.
- `secrets` needs `configRefsResolvers`, and a `secret:` reference waits for its
  resolver only where one is composed; elsewhere it fails with its reason.
- Holding another fiber's `*kernel.Context` is a recorded capability of in-process
  code, not a fence.
- `sdk/remotehost` requires the OTLP Go module from group 6.
- The release's required set grows key by key through S3; the `cli` profile keeps
  booting with no database.
- `http-server` answers 401 to every routed request until `identities` and `authz`
  exist; nothing serves a handler before S5.
- The jobs provider's id is a role id until River's mark is cleared, and every text that
  names `jobs-river` changes with the row unless the mark clears first.
- One kernel addition is planned, gated by decision 3.
- ADR-042 is written as its own ADR at group 7; ADR-045 gains its first addition at
  group 1 and is ratified for its S3 legs at group 3, once the measurements pass, with
  its audit leg open to S5 and its replica leg open to S4b.
- This ADR enters the index of `08` §3.1, and the next free number there becomes
  ADR-065.

## Index of the decisions taken under the delegation

Each line is one decision marked "decided under the owner's delegation of 2026-12-05".

- Decision 2: ADR-042 is its own ADR, written with group 7; ADR-045 gains its first
  addition in group 1 and is ratified for its S3 legs in group 3, after the
  measurements of decision 25, with the audit leg open to S5 and the replica leg to S4b.
- Decision 3: one kernel read of a context's entry, by an ADR-034 addition, used only in
  a `ProvideFor` view; one minor of `launch` with `moduleTable`, `moduleSchemas`,
  `drained` and `availabilityRecheck`; three restricted paths with scope-bound inputs
  (the `secrets` resolver: launcher-produced opaque entry and origin mapped through
  `moduleTable`; the `durable` reconcilers: a handle it mints; `durablePurge`: an
  explicit scope behind the socket's checks), each reached by its named callers alone;
  `Spec.Durable` carried by a field of the module table with
  the catalog and migrator opaque; the origin of a row as a scope the loader writes; a
  proxy row answered by its entry and origin from its artifact's kept manifest; a held
  `*kernel.Context` recorded as a capability of in-process code.
- Decision 5: every line of `00` that a decision changes edited in this change; the
  lines that name `jobs-river` edited with the row, after the mark's reading.
- Decision 6: real consumers where they exist, test consumers otherwise; the `durable`
  field on `definition.yaml`, from group 2; `secrets` and `limiter` gain `tenants` and
  `audit` at S4a and S5, and `durable` stays outside the convention of `03:47`.
- Decision 7: the handle, `tenantMint` and `tenant-handle` move from S4a to S3; the
  mint is provided only through a function of the definition that the kernel's provider
  binding confines; the generated two-tenant test keeps its skip until S4a.
- Decision 8: a `kernel-db` outage is an error on each `sql` call; the key
  `migrationSql` for `durable` alone, its role statements on the role-admin login and
  plugin files on the migration login under the owner; the participants' own
  transactions, pool and listener through `sqlDriver`, and a maintenance role that a
  policy admits for every tenant of the participant's own namespace beside its
  tenant-filtered role; rule 4 held by refusal until S4a; the applied version in the
  schema's own version table, with `sql-postgres` asking for the availability check
  again when it changes; a database and a role prefix per instance of a fake.
- Decision 9: the `durable` leader takes a PostgreSQL advisory lock through
  `platformSql`; each namespace kind purged by the reconciler its provider declares,
  for a key it provides, called with a handle that `durable` mints.
- Decision 11: the jobs provider's role id `jobs-queue` until River's mark clears; queues
  and kinds; the bucket rate from row config until S4a; the replica case on one process;
  a periodic schedule registered only under a handle, its runs under that tenant.
- Decision 12: the outbox is a definition-owned namespace of the `events` definition,
  whose functions a writer role owns, created in three steps through the migration
  owner; a subscriber's subscription and acknowledgements are rows of that namespace
  keyed by its scope, purged by the provider's reconciler, and a `deliver` job names
  the subscription, never the scope; the namespace versioned by the SQL of its
  definition; the second allowed provider is the test-only `aiops-test/events-poll`.
- Decision 13: own-scope writes in `secrets`; a DEK on first use on a self-host; the
  tenant, scope, name and DEK id as the additional data of each sealed secret.
- Decision 15: a test consumer of `limiter` until S8a.
- Decision 16: the S3 client chosen by measurement against a standard-library client;
  `minio-go` rejected.
- Decision 17: `http-server` fails closed until `authz` and `identities`, and takes
  `tenantMint` with `authz` at S4a; the probe stays `run/status.json`.
- Decision 18: `metrics` and `tracer` with no exporter until S7, and `log-export` with
  it; `health` at S6a.
- Decision 19: `dialer` at S5.
- Decision 20: the typed operation catalog as declared kinds generated by the provider,
  the guarded update among them.
- Decision 21: the catalog versioned with the schema.
- Decision 22: pgx in the module `sdk` for `sdk/def/sql/v0/driver` and the `sql` fake
  and suite alone, with the lines of its graph; the package that declares `Tx` imports
  no driver; `driver/` admitted by the layout of the definition for `sql` alone.
- Decision 23: one migration owner reached only through a migration login with no
  `CREATEROLE`, a role-admin login for `durable`'s own role statements, a platform role
  reached only through a platform login and holding nothing at S3, one runtime login
  that is a member of neither, one role per plugin and a maintenance role per
  participant with a namespace of its own, from one bootstrap file that also keeps
  `PUBLIC` from connecting to the site database; a role prefix per site database and a
  letter of each role's kind after it.
- Decision 24: River's cleaner with River's default retention.
- Decision 25: the ADR-045 legs proved at S3 and the role switch measured under the
  whole protocol of the criteria, by hand on the dedicated host, with the workflow a
  rehearsal; the arbitration of revocation against commit that `s0typedops` probes.
- Decision 26: remote manifests hold only `kv` and `blob` prefixes and a secret scope,
  admitted from group 6; the definition-owned namespace kind; names derived one to one
  from the plugin id within 44 bytes; the clauses of an in-process entry that one
  manifest decides in check 1, and the two that read the distribution in check 7;
  the scope of an artifact's rows is the artifact's, and an instantiable plugin may
  declare a `kv` prefix, a `blob` prefix and a secret scope; `external` namespaces at
  S7.
- Decision 27: migrations as marked SQL files, River's through its own migrator, a
  static part of the jobs provider's `Spec.Durable` that also grants the jobs role its
  rights, admitted for any provider that the signed allowed set of `jobs` lists; the
  migration applier writes and checks `tenant_id`, forced row-level security and the
  policies of every table of a schema applied from SQL files.
- Decision 28: `durable` applies its own schema first, and the jobs provider's schema is
  applied while its row is PENDING; `durable` creates what mounted rows add before the
  verdict, read through `composition`'s `Mounted`, and deletes after the commit.
- Decision 29: a `Drained()` method per durable-class definition with its own meaning;
  expired entries and final jobs count, so a swap leaves nothing behind;
  `kek-local-file` answers false until P2.
- Decision 30: `Drained()` registered through `drained`; render asks the running
  process over the socket; admit checks it, and apply checks it before the batch and
  from the disposer of the registration after the quiesce; intake stops before a
  swap.
- Decision 31: `--accept-loss` lands at S5 with audit.
- Decision 32: `plugin purge` of a plugin or an artifact over the socket of
  `reload-socket`, run by the `durable` leader.
- Decision 33: the remote residue and scope cases on `kv` and `blob` data and on the
  record of the secret scope, a remote plugin's own secret waiting for S4a.
- Decision 34: `aiops-base` in `dev`; the test-only profile `self-host-full-shape`.
- Decision 35: the required keys apply to server profiles only, added key by key, with
  the keys that gate check 7's closure then needs.
- Decision 36: `kernel-db` and `object-store` as test containers at S3, compose at S7;
  the kernel container on a store network with no route out, or routed to an operator's
  own endpoints, and from S7 on a routed network for its listeners and dials; the
  container support that starts the stores on a network of the run; the kernel of the
  S2a and S2b exits on the store network, with stores that their harnesses start.
- Decision 37: `sqlfake` on a DSN, the container started by `aiopsctl` and CI, and an
  embedded engine on a decompressor under an L7 licence; the builder keeps no base
  layer, takes a DSN and an S3 endpoint and joins a network of its run on the image
  path, never the kernel's store network.
- Decision 38: `secret:` references checked at admission by the dry run in the row's
  scope and resolved at load through a resolver that `secrets` registers through
  `configRefsResolvers`, which it needs, under a handle of `default` that the resolver
  mints; a reference waits for a resolver only where one is composed and otherwise
  fails, keeping every cell of "a reference does not resolve".
- Decision 39: the `kv`, `blob`, `secrets` and telemetry callbacks at S3, each
  definition with its own proto; OTLP as bytes; bounds on what an instance sends; the
  OTLP module in the require list of `sdk/remotehost`.
- Decision 40: every S3 provider restarts in place under the stated bound, in cycles
  of 60 s with work held in flight at each restart; the infrastructure cells keep their
  toy row, and the real providers are proved apart.
- Decision 49: each S0 probe deleted once an S3 suite covers it.
- Decision 50: the pins of pgx, River and PostgreSQL kept for S3.
- Decision 55: PostgreSQL for `make check` and the jobs that build, from group 1; the
  stores of CI started by `test-stores` after the pinned runtime, or by the exit
  harnesses, and never as service containers.

## Note of 2026-12-19: group-1 API choices and current state

This note records the choices the group-1 code made where this ADR left a signature
or an API form silent or ambiguous. It does not weaken a requirement or renumber a
decision; every requirement and every open item above stands.

- **The tenant handle and `tenantMint`** (decision 7). `sdk/def/tenants/v0` exports
  the opaque comparable `Handle` (its `Tenant() string` returns the tenant id; its
  zero value has the empty tenant and is minted by no provider), the key `Key` as
  `tenantMint` with major 0, class `PC`, the interface `Mint` with
  `Mint(tenant string) (Handle, error)`, `With(ctx context.Context, h Handle)
  context.Context`, `FromContext(ctx context.Context) (Handle, bool)` and
  `ProvideMint(c *kernel.Context) error`. The constructor lives in
  `sdk/def/tenants/v0/internal`; the concrete `Mint` is unexported. The fake
  `sdk/def/tenants/v0/fake` exposes `As(ctx, id)` and provides `tenantMint`; a `Mint`
  call after the provider's release returns `kernel.ErrInactive`. `plugins/tenant-handle`
  is the stateless row (`aiops/tenant-handle`, row id `tenant-handle` in its bundle)
  that calls `ProvideMint` and holds no constructor. The rest of decision 7 stands:
  the `tenants` key, `Table`, `ConfigFor`, `authz`, `tenant-trees` and the bound views
  wait for S4a.
- **The entry read** (decision 3). `sdk/kernel` exports `type Entry struct` (opaque,
  comparable, no exported field or method, zero value names no entry) and
  `func EntryOf(c *Context) (Entry, bool)`, false for a nil context and a context
  without an entry. `Entry` carries the token `Define` mints per registered `Plugin`
  value and stores no `*Context`; a copy shares the entry, another `Define` does not.
  The tests and the line tally are recorded in the dated addition to ADR-034.
- **`composition.Mounted`** (decision 28). `Reader.Mounted(scope Scope) []Row` is
  added at `composition` 0.2 with suite revision 2. It returns a copy of the rows the
  loader holds mounted now in that scope, a candidate's included, beside the
  committed generation; a scope with none returns nil, and mutating the returned
  slice does not change the reader. The loader's `Mounted` serves the rows it holds
  mounted now; the durable leader that calls it lands in its group-1 commit.
- **The loader's origin scope** (decision 3). `sdk/def/loader/v0` exports
  `OriginScope = kernel.NewScope[string](Key)` at `loader` 0.4 with suite revision 4.
  `EntrySpec.Origin` was already added at 0.2. The loader writes the origin artifact
  into `OriginScope` on the context of each row it mounts, and `OriginScope.From`
  reads it down the context tree, nested children included; it needs no kernel line.
  A row whose origin is empty writes no scope value: the absence keeps its listener
  contexts unscoped for the kernel's unscoped hook dispatches, and providers treat
  `From` false as the empty origin. Rows under an installed artifact carry the
  artifact id and make their nested children inherit it.
  Note of 2026-12-22 (decided under the owner's delegation of 2026-12-05): a dispatch
  with `kernel.Unscoped` reaches no listener that has a scope value, so the rows under an
  installed artifact had stopped hearing `composition/applied` and `reload/operation`,
  which are open to every plugin (`07` §3, the hooks table). `composition` 0.2 therefore
  serves `Artifacts()`, the audience of the listeners that carry an origin, which only
  the loader can build, and `reload` dispatches each of the two events twice: with
  `kernel.Unscoped`, then with that audience. Each row hears each event once, the rows
  with no origin first. The owner of any later open hook that carries no tenant data does
  the same. The three hooks of the loader and the internal hooks of the kernel stay with
  `kernel.Unscoped`: they are sealed, and their admitted listeners are first-party rows
  with no origin. Options: (a) as written; (b) the origin in an intercept in place of the
  scope, which changes this decision and drops the inheritance that nested children need;
  (c) a kernel audience that ignores scopes, which decision 3 leaves no room for and
  which would let a tenant's listener hear a dispatch meant for none. Taken: (a).
  `TestAnArtifactRowHearsCompositionApplied` in `test/recomposition` runs the real loader
  and the real `reload` row.
  The scope's use for a secret scope, a `kv` or `blob` prefix and a purge key lands
  with group 4.
- **`sql` core keys and catalog** (decisions 8, 20 and 22). `sdk/def/sql/v0` exports
  `Key` (`sql`, class `P`), `PlatformKey` (`platformSql`, class `PC`), `DB`
  (`InTx`, `SchemaVersion`), `Platform` (`InTx`, `PlatformTx`, `Lock`), `Lease`,
  `Tx` with `AfterCommit` and `OnRollback` and no SQL-string method, and the catalog
  and statement types recorded in the first dated addition to ADR-045. The statement
  generator `sdk/def/sql/v0/driver.Generate` builds the statement of a compiled
  descriptor with parameter binding. `sdk/def/sql/v0/driver` now also holds the pgx
  import, the `sqlDriver` and `migrationSql` keys with their definition agreement
  test, and the migration applier core with its admission and RLS checks. `Tx.Tenant()`,
  the providers, `sqlfake`, the role/bootstrap file and the real PostgreSQL execution
  remain with the later group-1 commits and are not claimed as built here.
- **Current state and line tally.** On the group-1 line at this addition, the
  implemented slices are the kernel entry read, `composition` 0.2/suite 2,
  `loader` 0.4/suite 4, `sdk/def/tenants/v0` with `tenant-handle` (and the two test
  probes `tenant-probe` and `tenant-rogue`), the `sql` core keys, catalog, fake,
  conformance suite and statement generator, `sdk/def/durable/v0` with its fake and
  suite, `Spec.Durable` with `pluginApi` 0.5 and the in-process manifest reader, and
  `sdk/def/sql/v0/driver` with pgx, `sqlDriver`, `migrationSql` and the migration
  applier core, `Tx.Tenant()`, and the `launch` 0.7/suite 7 minor with the four keys
  `moduleTable`, `moduleSchemas`, `drained` (whose `Register` takes the caller's
  `*kernel.Context` first and whose `Inventory` lists active registrations) and
  `availabilityRecheck` with boot's minimal providers and fake/conformance. First
  slices of `sql-postgres`, `sql-platform`, the `durable` provider/leader and their
  test-distribution toys exist in test distribution. Pending in group 1 at that
  checkpoint: real PostgreSQL execution and registry persistence, release distribution
  wiring (`aiops-base`, required keys and bindings), `sqlfake`, the role prefix and
  bootstrap file, and the container support. `sdk/kernel` measures 8,188
  of 8,200 physical lines of production Go on the integration line, 12 under the cap;
  the ADR-034 addition records the measurement and the verification still due before
  group 1 merges.
- **Later on 2026-12-19: durable gate clauses and the `sqlfake` first slice.** The
  clauses of gate check 1 for an in-process `durable` manifest and the two check 7
  clauses that read the distribution are now implemented in `boot/durable.go`,
  `boot/checks.go` and `boot/gate.go`: name derivation and role-name bounds, derived
  schema name against the definition-owned namespace of `events` and of a
  `definitionOwned` entry, migrations contiguous from 1 and marked `expand` or
  `contract` with `contract` refused, catalog digest form and agreement with the
  module's declared catalog through `Digest()` when `ModuleEntry.Durable.Catalog` is
  populated, `platformTables` needing `platformSql` in `uses`, `sidecar` and
  `external` refused, `definitionOwned` needing the key in `provides`, instantiable
  manifests limited to `kv`, `blob` and `secretScope`, equal derived names refused
  across the distribution, and a schema entry with a migrator admitted only for a
  plugin in the allowed set of `jobs`. The gate rules `durable`, `durable-name` and
  `migrator` are in `boot/errors.go`; `plugin check` still reports the migrator
  clause as not evaluated where the site manifest may add the plugin. The first
  slice of `sdk/testkit/sqlfake` exists: `Open`/`New` choose the engine in the order
  `AIOPS_TEST_DSN`, an injected container seam (`WithContainer`, with no default
  starter built into `sqlfake`), and otherwise `ErrNoEngine` naming
  `AIOPS_TEST_DSN`; each bundle draws a throwaway database `aiops_sqlfake_<hex>` and
  a role prefix `sf<hex>_` and drops the database on `Close`, and `Bundle.Fake`
  remains the in-memory `sdk/def/sql/v0/fake`. The engine-backed fake, row-level
  security, the embedded engine (group 5) and real PostgreSQL execution remain
  pending and are not claimed here. `tools/upstream-components.yaml` carries the pgx
  importer entries for `sdk/def/sql` and `sdk/testkit/sqlfake` and adds
  `sdk/testkit/go.mod` and `sdk/testkit/go.sum` to the PostgreSQL item's places;
  `sdk/testkit` has its closed require list in `Makefile` and CI with pgx and goleak
  lines, and `sdk/go.sum` records the pgx test-dependency sums reached through
  testkit without changing `sdk`'s closed require list.
- **Later on 2026-12-19: the `Store` part of `Tools`.** `launch` 0.7 (suite revision
  7) adds the store action `Store(ctx context.Context, r StoreRequest) (StoreState,
  error)` to `Tools`, with actions `start`, `stop` and `clean`. `NoTools` answers
  `launch.ErrNotCarried`; the fake `launch.Tools` answers `start` with its
  `StoreState`, answers `stop` and `clean` with no error, records `Store <action>`
  and honours its failure map; the conformance suite exercises the `Store` part
  against `NoTools` and expects `ErrNotCarried`. `internal/authoring.Tools.Store`
  wires the action to `internal/container`'s `StartStore`, `StopStore` and
  `CleanStores` (and refuses any other action), covered by
  `internal/authoring/store_test.go`. This records the action only: the builder's
  DSN/network path (ADR-044's group-1 addition) and the `plugin start` store-network
  attach with no detach on both runtimes (ADR-047's addition of 2026-12-19) landed in
  later commits of the same day, recorded below; the remaining `test-stores` jobs are
  not claimed as landed here.
- **Later on 2026-12-19: the S2a and S2b exit kernels start on the store network.**
  `test/internal/exitenv/stores.go` starts the PostgreSQL store through
  `internal/container` on an internal store network, writes `bootstrap.sql`, a
  `kek-key` file of 32 random bytes and the four credential DSN files with their
  roles into the clean machine's references directory, and applies the bootstrap
  file through `docker exec -i ... psql` from the harness. `KernelArgs` mounts the
  home read-only, `run/` read-write and the references directory read-only, and
  passes `--refs-dir`; both the S2a kernel start (`internal/exitenv/kernel.go`) and
  the S2b kernel start (`test/remote/clean_test.go`) use it. Structural tests with a
  fake runtime cover the start arguments, files and bootstrap. Pending and not
  claimed: real-runtime validation of the S2a/S2b exits; moving the bootstrap from
  the harness's `docker exec psql` step into an init-file in `StartStore`; a stated
  key encoding for `kek-key`; the engine-backed `sqlfake` and RLS, real PostgreSQL
  execution, the remaining `test-stores` jobs, and SeaweedFS/object-store in group 4.
- **Later on 2026-12-19: `plugin start` no-detach attach and the builder DSN/network
  path.** `plugin start` now attaches the kernel container by `network connect` alone
  on Docker and rootless Podman, with no detach from `none`, and disconnects the
  kernel from the instance's network as cleanup on a post-attach error
  (`internal/container/unit.go`, fake-runtime tests). The builder image path now takes
  `DSN` and `Network` inputs on `launch.BuildRequest`,
  `builder.ImageRequest` and `builder.Request`, exposes `--dsn` and `--network` on
  `dist build`, `plugin smoke` and `plugin verify`, joins an operator-named run
  network or creates and removes an internal `aiops-builder-<hex>` network, refuses
  kernel store networks, a network or smoke/stateful build without a DSN (naming
  `--dsn` and `AIOPS_TEST_DSN`), and forwards the DSN as `AIOPS_TEST_DSN` and, until
  2026-12-24, `--dsn` (`internal/builder/image.go`, `plugins/command-dist`,
  `plugins/command-plugin`, fake-runtime tests). Also on 2026-12-19, the release and
  test distribution package lists record `plugins/durable/internal/core`, and the
  generated cycle order in `plugins/durable/zz_cycle_test.go` is refreshed.
- **Later on 2026-12-19: `Boot` starts the kernel container on the store network.**
  `Boot` of `internal/container/run.go` starts the kernel container on the store
  network on both Docker and rootless Podman. `launch.BootRequest` gains `Network`,
  `DSN` and `RefsDir` (`sdk/def/launch/v0/toolbox.go`). A non-empty `Network` is
  joined and neither created nor removed; an empty one makes `Boot` create the
  internal `aiops-kernel-<hash>` network and record its name in container label
  `org.aiops.boot.network`, so `stop` and the undo of a failed start remove it.
  `--network none` is refused before anything is pulled, created or run, and a
  `RefsDir` that is relative or not an existing directory is refused before anything
  starts. A non-empty `DSN` is forwarded to the container as `-e
  AIOPS_TEST_DSN=<dsn>`; a non-empty `RefsDir` is bound read-only at its own path and
  passed to the kernel as `--refs-dir`; neither appears when empty.
  `internal/authoring.Tools.Boot` reads neither from the environment: a start that names no
  network and no references directory gets stores of its own, as `plugin smoke` of remote
  code does (replaced on 2026-12-23; ADR-061 decision 55). Fake-runtime tests in `internal/container/run_test.go`
  cover network selection and the `--network none` refusal, DSN environment
  forwarding and the read-only refs mount with `--refs-dir`. Current CI and store
  state: `Makefile` has `test-stores`, `test-stores-clean`, `infra-suites` and a
  `check` prerequisite on `test-stores` with cleanup under a shell trap, and CI wires
  `make test-stores` / `make infra-suites` / `make test-stores-clean` in the
  `infra-suites` job; the S0 `postgres` job remains its service container for the S0
  probes. No real-runtime tests or validation of `Boot` or of the attach are claimed;
  engine-backed `sqlfake`/RLS, real PostgreSQL execution, the remaining `test-stores`
  job wiring (the `test`, `builder`, `builder-image`, `s1-suites`, `remote-runtime`
  and `systemd-units` jobs), image-path smoke with a runtime DSN in CI, and a full
  `make check`, archive or push remain pending.
- **Later on 2026-12-20: the test-stores run network for container paths.**
  `tools/teststores` starts the store on its internal `aiops-store-<hex>` network and
  then exposes it on a separate internal `aiops-run-<hex>` network through
  `container.Runtime.ExposeStore` (labelled `org.aiops.store=run`, attached with
  `network connect`, removed by `test-stores-clean`/`CleanStores`, and cleaned on a
  failed attach). It exports `AIOPS_TEST_DSN` for callers on the host,
  `AIOPS_TEST_NETWORK` = the `aiops-run-<hex>` network, and `AIOPS_TEST_NETWORK_DSN`
  = the store container's network DSN. The kernel store network `aiops-store-<hex>`
  is neither exported as the run network nor joined by a builder container; an
  operator-named `--network` naming `aiops-store*` or `aiops-kernel*` remains refused.
  `internal/authoring` selects `AIOPS_TEST_DSN` (loopback) for the local path and for
  host callers, and `AIOPS_TEST_NETWORK_DSN` for the builder image and `Boot` kernel
  container when using the environment's run network; an explicit `DSN` still wins.
  Fake-runtime and structural tests cover `ExposeStore`, `teststores` output and
  cleanup, and the authoring DSN/network selection. The existing `make test-stores`
  CI wiring already supplies these variables to the `builder-image` and other jobs;
  real-runtime validation of the image-path smoke/build and full `make check` remain
  pending.

- **Later on 2026-12-20: plugin check, T3 fixtures, static vet and coverage.**
  `plugins/sql-postgres`, `plugins/sql-platform` and `plugins/durable` carry their
  disabled one-row `bundle.yaml`; step 7 of `plugin check` packs it and a
  distribution composes its own row. In check 8's last-provider clause,
  `boot/gate.go` skips a disabled row of an installed artifact bundle
  (`installedBundle(r) != "" && !r.Enabled`) as a bundle placeholder rather than a
  profile disabling the provider of a bound key, while an enabled artifact row and
  any disabled row of the profile itself still deny; `TestLastProviderIgnoresDisabledArtifactRows`
  in `boot/coverage_g1_test.go` covers both. The external test packages expose
  the mounts that step 5 reads: `MountSql` on the sql fake in
  `plugins/sql-postgres` and `plugins/sql-platform`, `MountDurable` in
  `plugins/durable` (with the sql, launch, composition and tenants fakes), and
  `MountTenants` in `plugins/tenant-handle`. `TestBootOfEachPluginsRow`
  (`cmd/aiopsctl/check_test.go`) now includes those four group-1 rows and opens a
  throwaway `sqlfake` database from `AIOPS_TEST_DSN`, applies
  `smokeboot.ApplyBootstrap`, writes the four credential references, patches the
  role prefixes and passes `--refs-dir`; the shipped-dev test
  `TestBootsTheShippedDevProfile` (`cmd/aiops/main_test.go`, the dev fixture)
  similarly opens a throwaway database, uses `authoring.ApplyBootstrap`, writes
  the four references, patches the role prefixes and passes `--refs-dir`, and
  expects `durable`, `sql-platform`, `sql-postgres` and `tenant-handle` ACTIVE.
  Both tests skip explicitly when `AIOPS_TEST_DSN` is unset locally; the CI
  `test` job and `make check` start `test-stores` and export `AIOPS_TEST_DSN`,
  and `plugin-check` fails on a skip. `cmd/aiopsctl/smokeboot` now holds the
  throwaway PostgreSQL store, bootstrap and fake signed home of plugin smoke,
  moved out of `internal/authoring`, which keeps only the wrappers and the
  builder/smoke path; the pgx exception and register places are recorded at
  ADR-054. The package has its own 300-line cap (measured 229) in the Makefile,
  CI and `tools/kernelcheck/caps_test.go`, excluded from the
  `cmd/aiopsctl:internal/aiopsctl` 300-line budget. The plugin-vet static fixes
  replaced package-level regexp variables with functions in `boot/checks.go`,
  `boot/manifest.go`, `boot/durable.go`, `plugins/durable/internal/core`,
  `plugins/sql-postgres/plugin.go` and `plugins/sql-platform/plugin.go`, replaced
  `context.AfterFunc` workers with tracked `Act.Go` goroutines in the
  `sql-postgres` listener and the `sql-platform` advisory-lock lease, and turned
  the `durable` package-level aliases and `ownDurable` value into functions under
  `pluginSpec`. The boot and loader branch tests in `boot/coverage_g1_test.go`
  and `loader/origin_scope_test.go`, with the direct durable-reader and manifest
  tests and the removed redundant length checks in `boot/checks.go` and
  `boot/durable.go`, cover the group-1 paths; the 100 per cent statement-coverage
  gate stays on `sdk/kernel`, `boot` and `loader`. Pending and not claimed: real
  PostgreSQL DSN execution and CI `plugin-check`/T3 with stores; real-runtime
  validation and tests of the exits, `plugin start`, `Boot` and the image path;
  engine-backed `sqlfake`/RLS and `CatalogDigest` wiring; a full `make check`,
  archive or push; and later groups.
- **Later on 2026-12-20: infra-suites runs the group-1 store-backed suites.** `make
  infra-suites` (`Makefile`, CI job `infra-suites`) now runs, on the test store DSN that
  `test-stores` exports, `sdk/testkit/sqlfake` (`TestOpenOnDSN`,
  `TestProvisionSchemaOnDSN`), `internal/authoring` `TestBoot`, `cmd/aiops`
  `TestBootsTheShippedDevProfile`, and `cmd/aiopsctl` `TestBootOfEachPluginsRow` with
  `TestPluginCheckOnEveryPlugin/plugins/{durable,sql-postgres,sql-platform,tenant-handle}`,
  beside the existing `internal/container` and `tools/teststores` cases. The target
  requires `AIOPS_TEST_DSN` and fails on a non-zero exit, a `--- SKIP` line or a missing
  PASS line; structural tests in `tools/kernelcheck/cistores_test.go` hold the target,
  the CI job wiring, no skip flag and no service container. Remaining for later group-1
  commits and provider suites: real-PostgreSQL conformance suites of `sql-postgres`,
  `sql-platform`, `durable` and `tenant-handle` beyond the fakes, the `sql` suite on
  each provider and on `sqlfake` with each engine, the T3 boot of each S3 provider, and
  from group 4 SeaweedFS in `test-stores` and the S3 matrix cells. No real-runtime run
  of this target is claimed here.

- **Later on 2026-12-20: the `kernel-db` unreachable failure-matrix row.**
  `test/failure-matrix/matrix.yaml` gains row 22, "`kernel-db` unreachable", and
  `docs/architecture/08-profiles-roadmap-adrs.md` §1.6 gains the matching table row in
  the same commit: the four process columns are `since: S3`, and the tenant-tree cell
  waits for S4b. The optional and required boot cells boot the built test binary with
  `test/dist/patches/kerndb.optional.yml` and `kerndb.required.yml`: `sql-postgres`
  stays ACTIVE on an unreachable DSN while the consumer row `kernel-db` whose schema is
  not applied is PENDING, and the required-set audit stops boot naming `kernel-db`
  (exit 3). The live-recomposition and while-running cells run the in-process proof
  `runKernelDBRunning` in `test/failure-matrix/kernel_db_test.go`: it mounts the real
  `sql-postgres` row through `PluginWithVersionSource` with an unreachable DSN and a
  schema-version source reporting the consumer's schema applied, so the consumer is
  ACTIVE; every `sql` call returns an error while the `sql-postgres` pool fiber and the
  consumer stay ACTIVE with the same fiber ids, and no store or container runtime is
  used. `select_test.go` selects S3 cells for `MATRIX_STEP=S3` and `s1-suites` runs every
  selected cell. Pending and not claimed: the real-store outage case, engine-backed
  `sqlfake`/RLS, and later groups.

- **Later on 2026-12-20: `sqlfake` schema provisioning carries the catalog
  digest.** `sqlfake.SchemaRequest` now exposes `CatalogDigest`, and
  `ProvisionSchema` forwards it to the shared migration applier
  (`driver.ApplyMigrations` with `driver.ApplyOptions{CatalogDigest: ...}`), so a
  schema whose recorded digest differs is refused and its new digest is written;
  the earlier omission of `CatalogDigest` from `SchemaRequest` is resolved.
  Structural coverage of the store wiring: `tools/kernelcheck/cistores_test.go`
  holds the `infra-suites` recipe and CI job (the group-1 store-backed suites,
  `AIOPS_TEST_DSN` required, failure on `--- SKIP` or a missing PASS line, no skip
  flag, no service container), and the Makefile/CI matrix step is read as a
  command by `test/failure-matrix/select_test.go`. Pending and not claimed:
  real PostgreSQL DSN execution, the real-store `kernel-db` outage case,
  engine-backed `sqlfake`/RLS, and later groups; no real-runtime or CI run is
  claimed here.

- **Later on 2026-12-20: role-specific bootstrap DSNs and the bootstrap real-DSN
  tests.** `smokeboot.BootstrapDSN(dsn, prefix, principal)` derives the DSN of one
  bootstrap principal from the throwaway database DSN by keeping host, port,
  database and query and replacing the login user with the prefixed principal
  name (invalid DSN or prefix refused). `BootWithDSN` and its `internal/authoring`
  wrappers now write the four credential references
  (`sql-runtime-dsn`, `sql-platform-dsn`, `sql-migration-dsn`,
  `sql-role-admin-dsn`) from the runtime, platform, migration and role-admin
  bootstrap logins rather than the superuser DSN; the T3 fixture
  (`TestBootOfEachPluginsRow`) and shipped-dev fixture
  (`TestBootsTheShippedDevProfile`) do the same. On `AIOPS_TEST_DSN`,
  `TestBootstrapOnDSN` checks the six principals, their attributes, memberships
  and database grants; `TestBootstrapTwoDBConnectIsolationOnDSN` proves a runtime
  login of one database cannot CONNECT to another; and
  `TestBootstrapRoleSwitchingOnDSN` proves the SET-only memberships in both
  directions. `TestBootstrapDSNSwitchesUserAndKeepsTarget` is a pure unit case.
  In `sdk/testkit/sqlfake`, `TestTwoInstancesOnOneServerOnDSN` provisions the same
  schema in two databases and role prefixes and closes one while the other stays
  usable. The DSN-backed cases skip explicitly when `AIOPS_TEST_DSN` is unset
  locally (embedded engine is group 5). Pending and not claimed: real PostgreSQL
  execution and the CI run of these suites (not yet run locally), a full
  `make check` with stores, provider conformance/T3 provider real suites,
  real-runtime validation of the exits, `plugin start`, `Boot` and the image
  path, the engine-backed fake, and archive/review/push/PR; no CI or runtime pass
  is claimed.

- **Later on 2026-12-20: sql-platform, durable and sql-postgres suites on a real
  test-store DSN.** `make infra-suites` now also runs, with no-skip assertions
  (a `--- SKIP` line or a missing `--- PASS` line fails the target), the four
  `cmd/aiopsctl/smokeboot` suite families on `AIOPS_TEST_DSN`:
  `TestSQLPlatformOnDSN` mounts the real `sql-platform` row with role-specific
  logins, runs `MigrationTx`, `RoleTx` create/drop and the platform `Lock`, and
  applies versioned migrations through the shared `driver.ApplyMigrations` with
  catalog digest, `_aiops_schema_version` version/digest and forced RLS checked;
  `TestDurableOnDSN` mounts the durable leader on that row and checks its own
  schema and platform tables are owned by the migration owner;
  `TestDurableLeaderLockOnDSN` mounts two leaders and proves the second refuses
  with `sql.ErrLocked`; and `TestSQLPostgresOnDSN` mounts the real `sql-postgres`
  row with the runtime login after role creation/grant and shared migrations,
  checking `SchemaVersion` and `driver.InTx` switching to the caller's plugin
  role and reaching its schema. All four skip locally without `AIOPS_TEST_DSN`
  (embedded engine is group 5) and `tools/kernelcheck/cistores_test.go` holds
  their Makefile and CI wiring. Pending and not claimed: real PostgreSQL execution and the CI run of these suites (not yet run locally); a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

- **Later on 2026-12-20: typed operation execution surface behind `Tx` (decisions 8, 20 and 22 amendment).** `sdk/def/sql/v0` now exports the optional `Executor` interface with `ExecOperation(ctx context.Context, desc Descriptor, in any) (any, error)`, the generic functions `Exec[In, Out any](ctx context.Context, tx Tx, op Operation[In, Out], in In) (Out, error)` and `ExecList[In, Out any](ctx context.Context, tx Tx, op Operation[In, Out], in In) ([]Out, error)`, `Catalog.Lookup(name string) (Descriptor, error)`, and the errors `ErrNoExecutor` and `ErrTenantRequired`. `Executor` is not a method of `Tx`: `Tx` stays closed to `AfterCommit`, `OnRollback` and `Tenant()`. `Exec` compiles the operation descriptor, refuses `KindList` with `ErrCatalog` (directing to `ExecList`), resolves `op.Descriptor()` errors, and otherwise requires a non-nil `tx` that implements `Executor` (a nil `Tx` or a transaction without the interface returns `ErrNoExecutor`), checks `reflect.TypeOf(in) == desc.InputType` (`ErrCatalog` on mismatch), calls `ExecOperation` and returns its error unchanged; the returned value must assert to `Out` (or `[]Out` for `ExecList`, which refuses a non-list kind) or the call returns `ErrCatalog`. `Catalog.Lookup` scans `Descriptors()` for the name and returns `ErrCatalog` when the catalog is invalid or the name is absent. The fake implements `Executor`: `Fake.SetExec(ExecFunc)` installs a mutex-protected script of type `func(ctx context.Context, tx sql.Tx, desc sql.Descriptor, in any) (any, error)`, and each fake transaction's `ExecOperation` snapshots and invokes it with the transaction (carrying its tenant handle), returning `sql.ErrNoExecutor` when no script is installed. `sql-postgres` transactions resolve the caller's catalog from the caller's `moduleTable` scope and compile a per-transaction plan: `compileExecPlan` requires a schema declaration and a `Durable.Catalog` implementing `sql.Catalog`, checks the declared `catalog` digest against `Catalog.Digest()` when the declaration carries one (mismatch, missing schema or catalog is `ErrCatalog`), generates one statement per descriptor with `driver.Generate`, and records the schema's `platformTables`; a plan error is returned by `ExecOperation` before the started-transaction check, and a nil pgx transaction returns `ErrCatalog`. `executeOp` looks the operation up by `desc.Name`, requires `reflect.DeepEqual(op.desc, desc)` (`ErrCatalog` otherwise), binds each generated parameter from the matching input field (type-checked), scans outputs, runs `List` through `Query` into `[]Out` and `Count` into `int64`, and maps no rows: `Get` to `ErrNotFound`; `Update`, `Delete` and `GuardedUpdate` to `ErrGuardNotHeld` for `GuardedUpdate` and `ErrNotFound` otherwise, on both a returning-row `pgx.ErrNoRows` and a non-returning `RowsAffected() == 0`; `Insert`/`Upsert` with no output columns execute without a row check and return the zero output struct. Rule 4 is enforced in `executeOp` for the write kinds `Insert`, `Upsert`, `Update`, `GuardedUpdate` and `Delete`: a zero tenant handle is refused with `ErrTenantRequired` on a tenant table, while a write whose table is listed in the schema's `platformTables` is allowed without a handle (reads are not refused by this check); the exact code condition is `tenantWrite(desc.Kind) && tenant.Tenant() == "" && !plan.platformTables[desc.Table]`. Tests added: `sdk/def/sql/v0/exec_test.go` (optional executor, missing executor, `Exec`/`ExecList` kind refusals, `Catalog.Lookup`), `sdk/def/sql/v0/fake/fake_test.go` (`SetExec` with tenant handle and scripted errors), and `plugins/sql-postgres/executor_test.go` (digest and descriptor checks, binding, scanning, not-found/guard mapping, list/count, tenant-table refusal and platform-table allowance). Deferred and not claimed: `sql-platform`'s `platformSql` transaction does not implement `Executor` yet (so `Exec`/`ExecList` on it return `ErrNoExecutor`), and `sql-platform` injects no `moduleTable` and has no caller catalog lookup or caller-role mapping (the decisions 3 and 23 TODOs remain in `plugins/sql-platform/plugin.go`); real PostgreSQL execution of `ExecOperation` and its CI/real-DSN suites are still pending (the provider slice is covered only by fake-query unit tests). This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: `pluginApi` 0.6, derived durable module declarations and tenant_id writes (decisions 8, 20, 22 and 26 amendment).** `sdk/plugin` raises `pluginApi` from 0.5 to 0.6 and exports `DurableOf(p kernel.Plugin) durable.Spec` and `DurableModule(p kernel.Plugin) (launch.Durable, error)`. `DurableOf` returns the `Spec.Durable` kept by `Define` (the zero `durable.Spec` for a plugin that `Define` did not make or that declares nothing durable); `DurableModule` builds `launch.Durable{Entries, Catalog, Migrations, Migrator}` from that spec, with `Entries` as manifest data, `Catalog` and `Migrator` the schema's values, and `Migrations` a read-only `fs.FS` over the schema's migrations (files named `<0000 version>_<kind>.sql`, sorted, readable with `fs.ReadFile`/`ReadDir`), or the zero `launch.Durable` when there is no durable namespace, returning an invalid `Spec.Durable` as an error. `sdk/plugin/plugin.go`'s `APIVersion`, `tools/pluginapi/api.txt`, every plugin manifest under `plugins/`, `examples/` and `test/dist`, `dist/distribution.yaml`, the test distribution manifests and `serves.pluginApi` now carry `0.6`, with their attestation digests refreshed. `dist.Module.Entry()` derives `launch.Durable` through `plugin.DurableModule(m.Plugin)` whenever the generated row's `Module.Durable` is zero (all of `Entries`, `Migrations`, `Catalog` and `Migrator` nil); an explicit non-zero `Module.Durable` still wins, and a derivation error is returned naming the plugin. This makes the production `aiops/durable` module expose its schema entry (`kind: schema`, `version: 1`), `Catalog` and `Migrations` through the module table and `moduleSchemas`, closing the moduleTable durable gap that left the typed `sql-postgres` executor without the declarations and catalog; `dist/dist_test.go` covers the derived `aiops/durable` and SQL rows and the explicit override. In `plugins/sql-postgres`, `withTenant` rewrites an `INSERT` or `UPSERT` statement on a non-platform tenant table to append `"tenant_id"` to the column list and the handle tenant as the next parameter; `executeOp` applies it when the descriptor kind is `Insert` or `Upsert`, the table is not in the schema's declared `platformTables`, and the tenant handle is non-empty, so platform tables take no `tenant_id` and the caller's input never maps a tenant. The rewritten SQL and arguments are used by every `q.Exec`/`Query`/`QueryRow` path, including returning, `Get`, `Update`, guarded update, list and count. `plugins/sql-postgres/executor_test.go` checks a platform insert carries no `"tenant_id"` and a tenant insert carries `"tenant_id"` with the appended `acme` parameter. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go` extends the real-DSN `TestSQLPostgresOnDSN` with a catalog (`insert_entry`, `get_entry`), the matching manifest declaration and catalog digest, a schema migration creating `entries (tenant_id text NOT NULL, id text PRIMARY KEY, name text NOT NULL)`, and `SELECT, INSERT, UPDATE, DELETE` grants; under `tenantsfake.As(ctx, "acme")` and `driver.InTx` it runs `sql.Exec` Insert and Get and verifies the stored row's `tenant_id` is `acme`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: `sql-platform`'s `platformSql` transaction still implements no `Executor` and has no `moduleTable` injection, caller catalog lookup or caller-role mapping (so typed execution there returns `ErrNoExecutor`); real PostgreSQL and CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: `platformSql` typed execution, caller role mapping and the `moduleTable` binding (decisions 8, 20, 22, 23 and 26).** `plugins/sql-platform` now injects `launch.ModuleTableKey` (`plugin.yaml` `uses: [{key: moduleTable, major: 0, as: need}]`, `requires.definitions.launch: ["0.7"]`). `platformSql`'s `InTx(ctx, fn)` and `PlatformTx(ctx, fn)` resolve the caller through `moduleTable` using `kernel.EntryOf(caller)` and `loaderdef.OriginScope.From(caller)` (`entry` + `origin`), deriving the schema name with `derivedName` under the same rule as `sql-postgres` and `durable` (`aiops/<name>` with `-` written `_`; otherwise `owner__name`; over 44 bytes truncated to 33 plus `_` and ten hex digits of the id's SHA-256). `InTx` opens the tenant-less transaction with `SET LOCAL ROLE` to the caller plugin role (`driver.RoleName(prefix, RoleKindPlugin, schema)`) and `SET LOCAL search_path` to the caller schema; `PlatformTx` opens it with `SET LOCAL ROLE` to the platform role (`driver.BootstrapRole(prefix, PrincipalPlatformRole)`) and the same `SET LOCAL search_path`. A caller without a module-table entry, schema, catalog or valid role fails with `sql.ErrCatalog`; `Lock` is unchanged (session-level advisory lock on the platform connection). The `tx` implements `sql.Executor` via `ExecOperation`; `compileExecPlan` requires the schema entry with a positive version and a `Durable.Catalog` implementing `sql.Catalog`, verifies the declared `catalog` digest against `Catalog.Digest()` when present, generates one statement per descriptor with `driver.Generate`, and records the schema's `platformTables`, returning `ErrCatalog` on missing declarations or digest mismatch. `executeOp` binds each generated parameter from the typed input struct's declared fields (exact input type), scans outputs into the declared output struct, `List` into `[]Out` and `Count` into `int64`, and maps absent rows: `Get` to `sql.ErrNotFound`; `Update`, `Delete` to `sql.ErrNotFound` and `GuardedUpdate` to `sql.ErrGuardNotHeld` on both a returning `pgx.ErrNoRows` and `RowsAffected() == 0`. Platform tables take no `tenant_id` (no tenant rewrite), and a write (`Insert`, `Upsert`, `Update`, `GuardedUpdate`, `Delete`) on a non-platform table is refused with `sql.ErrTenantRequired` (rule 4). `plugins/sql-platform/executor_test.go` covers digest/catalog verification, descriptor lookup and changed-descriptor refusals, binding/scanning, `ErrCatalog`/`ErrNotFound`/`ErrGuardNotHeld`, list/count, platform-table no-`tenant_id` and non-platform write refusal, caller-without-entry refusal, and `derivedName`; `plugin_test.go` checks the `moduleTable` injection and mounts the launch fake, and `zz_cycle_test.go` and `cmd/aiopsctl/smokeboot/sqlplatform_test.go` mount the launch fake. `aiops/sql-platform` is added as a `moduleTable` consumer in `dist/dist.yaml`, `test/dist/dist.yaml` and `test/release/dist.yaml`; the regenerated `dist/distribution.yaml` and `test/dist/distribution.yaml` carry the `moduleTable` use, `launch` 0.7 requirement and refreshed attestation digest. Pending and not claimed: only durable's own plugin role is handled (other `moduleTable` consumers are not yet mounted/declared); real PostgreSQL/CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

- **Later on 2026-12-20: the durable leader creates its own plugin role and grants (decision 23).** After applying its own schema, `plugins/durable`'s leader runs `ensureOwnRole`: a `RoleTx` transaction as the role-admin login checks `pg_roles`, creates the durable plugin role (`p_durable`, derived by `PluginRole`) when absent as `NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS`, and grants the runtime and platform logins `SET`-only membership (`WITH INHERIT FALSE, SET TRUE, ADMIN FALSE`); a following `MigrationTx` on the durable schema (migration owner) grants the role `USAGE` on the schema, `SELECT, INSERT, UPDATE, DELETE` on all tables, and `USAGE, SELECT` on all sequences. An invalid role prefix is refused and any error fails activation naming the own role. `plugins/durable/plugin_test.go` adds `TestEnsureOwnRoleCreatesRoleAndGrantsSchema`, checking one role transaction, the durable grants transaction and invalid-prefix refusal. `cmd/aiopsctl/smokeboot/durable_test.go`'s real-DSN `TestDurableOnDSN` now also asserts the durable plugin role is `NOLOGIN` without `CREATEROLE`/`BYPASSRLS`, the runtime and platform logins hold `SET`-only membership (`ADMIN=false`, `INHERIT=false`, `SET=true`), and the role has `USAGE` on schema `durable` and `SELECT` on `durable.durable_schema`; it still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: only durable's own plugin role is handled (other consumers/roles are not yet mounted/declared or granted by the leader); real PostgreSQL/CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable own registry catalog and `platformSql` registry persistence (decisions 9, 20, 21 and 23).** `plugins/durable` now declares its own typed `sql.Catalog` over the platform tables `durable_schema` and `durable_namespace` (`OwnCatalog()`, and the same value in `ownDurable().Schema.Catalog`): `SchemaRow`, `SchemaKey`, `SchemaUpdate`, `SchemaListIn`, `NamespaceRow`, `NamespaceKey`, `NamespaceFilter` and `NamespaceListAllIn`, with operations `upsert_schema` (upsert by `plugin_id`), `get_schema`, `update_schema` (`version`, `detached`), `delete_schema`, `list_schemas` (ordered by `plugin_id`), `upsert_namespace` (upsert by `scope`, `tenant`, `kind`, `name`), `get_namespace`, `delete_namespace`, `list_namespaces` (filtered by `scope` and `tenant`, ordered by `kind`, `name`) and `list_all_namespaces` (ordered by `scope`, `tenant`, `kind`, `name`), all with the list limit 10000 and none mapping `tenant_id`. The manifest catalog digest moves to `adacddb27f4808bb8494bb010e805d93c9ab26bf2d500812ee59dd744f7fbefa`; `plugins/durable/plugin.yaml`, `dist/distribution.yaml` and `test/dist/distribution.yaml` are regenerated with it and the refreshed `aiops/durable@0.1.0` attestation digest. The leader's startup order is now: claim the derived schema name, take the platform advisory lock, `ensureOwnRole` (role and `SET`-only memberships), apply its own schema (`applySchema` returns whether a real migration transaction ran), `grantOwnTables` in a post-migration `MigrationTx` (`USAGE` on the schema, `SELECT, INSERT, UPDATE, DELETE` on all tables, `USAGE, SELECT` on all sequences), then when the migration transaction was real (`tx != nil`) load existing registry rows into memory (`loadRegistry` over `list_schemas` and `list_all_namespaces`) and install the activation as the `Memory` `Writer`. `Memory` gains `Writer{SaveSchema, SaveNamespace, DeleteNamespace}`, `SetWriter` (a nil writer keeps memory only), `LoadSchema` and `LoadNamespace` (validated loads that do not persist), and `RecordSchema`, `Detach`, `RecordNamespace` and `PurgeNamespaces` call the writer outside the mutex; the activation's `SaveSchema`, `SaveNamespace` and `DeleteNamespace` persist through `platform.InTx` and `sql.Exec` (`upsert_schema`, `upsert_namespace`, `delete_namespace`) under the durable role when `persist` is set, so the durable leader's own `RecordSchema(ID, "durable", 1)` writes the `durable_schema` row. A nil or fake migration transaction leaves `persist` false and keeps the in-memory fallback (rows not loaded, mutations not persisted). `plugins/durable/plugin_test.go` adds `TestOwnCatalogCompilesAndDigests` (ten operations, neither platform table maps `tenant_id`, catalog digest matches the manifest entry) and `TestPersistenceThroughPlatformFake` (a fake `sql.Platform`/`sql.Tx` executor fed old schema/namespace rows, checking startup load, the `upsert_schema` call and the `upsert_namespace` call after `RecordNamespace`), with a minimal `pgx.Tx` fake for the role/grant path. `cmd/aiopsctl/smokeboot/durable_test.go` provides the durable row's `ModuleInfo` through `plugin.DurableModule(durable.Plugin)` as `launchfake.TableFn` in `TestDurableOnDSN` and `TestDurableLeaderLockOnDSN` so the real `platformSql` executor resolves the catalog. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: the real-DSN durable leader asserts its persisted registry row (decision 21).** `TestDurableOnDSN` additionally queries `durable.durable_schema` for `plugin_id = 'aiops/durable'` and asserts `schema_name` `durable`, `version` 1 and `detached` false, alongside the existing plugin role attributes, `SET`-only runtime/platform memberships and schema/table grants. It still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: caller-role version reads, real-DSN `platformSql` typed execution and durable apply order/version record (decisions 8, 9, 20, 21 and 23).** `plugins/sql-postgres/plugin.go`'s `queryVersion` validates `RolePrefix`, derives the caller plugin role (`roleIdent(prefix + "p_" + schema)`), opens a transaction on the runtime pool, runs `SET LOCAL ROLE` to that role, and reads `driver.ReadVersionSQL(schema)` inside the transaction (rollback deferred), so the `SET`-only runtime login can read a schema's version table instead of failing the privilege check; an invalid role prefix or identifier fails the read. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now mounts the production `sqlpostgres.Plugin` instead of `PluginWithVersionSource` returning 1, exercising the production version-read path on a real DSN. `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now creates `durable.durable_namespace` in a migration transaction and grants `USAGE` on schema `durable` and `SELECT, INSERT, UPDATE, DELETE` on the table to the caller plugin role (`p_durable`), then runs a typed `sql.Exec` of `sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"})` through `Platform.InTx` and asserts the persisted row's `state` is `active` (before the `PlatformTx` platform-role check), proving typed `platformSql` execution with caller-role and `search_path` switching end to end. `plugins/durable/plugin.go` reorders leader apply as claim schema name, platform advisory lock, `applySchema`, `ensureOwnRole`, `recordOwnVersion`, `grantOwnTables`, then (when the migration transaction was real) `loadRegistry` and installing the `Memory` writer, followed by `RecordSchema` persisting the durable `durable_schema` row; `ensureOwnRole` now creates the `p_durable` role and `SET`-only runtime/platform memberships only (no schema/table grant transaction), while `grantOwnTables` remains the post-migration `MigrationTx` granting `USAGE` on the schema, table DML and sequence privileges. `recordOwnVersion` computes `ownCatalog().Digest()`, uses `driver.VersionTableStatements(schema, role)` to create `durable._aiops_schema_version` (`id CHECK (id = 1)`, `version`, `catalog_digest`) and grant `SELECT` to the durable role, and writes version 1 with that digest via `driver.WriteVersionSQL(schema)` in a durable `MigrationTx` (a nil/fake transaction is a no-op). `plugins/durable/plugin_test.go` renames `TestEnsureOwnRoleCreatesRoleAndGrantsSchema` to `TestEnsureOwnRoleCreatesRoleAndMemberships` (asserting one role transaction and no schema transaction, plus invalid-prefix refusal) and adds `TestRecordOwnVersionRecordsCatalogDigest` (one durable version transaction, plus invalid-role refusal). `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` additionally queries `durable._aiops_schema_version WHERE id = 1` and asserts version 1 and `catalog_digest` equal to `durable.OwnCatalog().Digest()`, beside the persisted `durable_schema` row. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: real-DSN `sql-postgres` role, notification, maintenance, `As` and tenant-fence assertions (decision 8).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now also asserts on a real DSN that the participant pool returned by `driver.Pool(tctx)` runs its connections as the caller plugin role (`SELECT current_user` equals the plugin role derived for `testrow`); that `driver.Listen(tctx, "aiops_test_channel")` opens a listener on the caller plugin role and `listener.WaitForNotification` receives a `NOTIFY` with channel `aiops_test_channel` and payload `ping` sent through that caller-role pool via `pool.Exec`; that after the test creates the maintenance role (`driver.RoleName` with `RoleKindMaintenance` for `testrow`, `m_testrow`), grants it `SET`-only runtime-login membership and schema/table privileges, `driver.Maintain` switches `current_user` to that maintenance role; that `driver.As` inside `driver.InTx` keeps `current_user` on the caller plugin role; that `sql.DB.InTx` works through the production `sql` view; and that a `sql.DB.InTx` without a tenant handle reads zero rows, with a typed `sql.Exec` `Get` returning `sql.ErrNotFound` (the rule 4 tenant fence). The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: `sql-postgres` schema version listener and availability recheck (decision 8).** `plugins/sql-postgres/plugin.go`'s `applyRow` starts a tracked worker with `c.Go("sql-postgres version listener", ...)` running `row.watchVersions(ctx)` after providing the `sql` and `sqlDriver` views. `watchVersions` loops until context cancellation: it lazily obtains the runtime pool via `row.pool(ctx)`, acquires a connection, executes `LISTEN` on `quoteIdent(driver.VersionChannel)` (`aiops_schema_version`), and waits for notifications; when a notification's channel equals `driver.VersionChannel`, it calls `notifyVersionChange`, which asks the kernel's `availabilityRecheck` to `Recheck` both `sql.Key` and `driver.DriverKey` (errors ignored). On a pool, acquire or `LISTEN` failure, or when `WaitForNotification` fails, the worker releases the connection where held, waits `waitBackoff`'s one-second timer (`time.NewTimer(time.Second)`, returning the context error if cancelled), and retries, so an unreachable database does not fail the status of the row's pool fiber; an outer loop re-acquires the pool and re-listens. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now installs `launchfake`'s `AvailabilityRecheckFn` before mounting the kernel to record rechecked key names onto a buffered channel, and after the existing listener assertions periodically sends `pg_notify('aiops_schema_version', 'testrow')` through the caller-role pool until both `sql` and `sqlDriver` rechecks are recorded (five-second deadline), asserting both keys. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: refused role-escape migration and sql-postgres maintenance/tenant-isolation assertions (decision 8).** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now runs a migration with SQL `RESET ROLE; CREATE ROLE evil_should_not_exist LOGIN` through `migration.MigrationTx` and the shared `driver.ApplyMigrations` applier (`driver.PGXSession(tx)`, `SchemaSpec{Name: "kv_bad", Role: rateRole}`, `ApplyOptions{}`), asserting that both the apply error and the transaction error are non-nil (the shared `CheckMigrationSQL` refuses `RESET ROLE` and role DDL and the transaction rolls back) and then querying `pg_roles` to assert `evil_should_not_exist` was not created. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now creates the maintenance role (`RoleKindMaintenance` for `testrow`, `m_testrow`) and grants it `SET`-only runtime membership before the migration, passes `MaintenanceRole: maintRole` in `driver.SchemaSpec` to `driver.ApplyMigrations`, and grants the maintenance role schema/table privileges in that migration transaction; after the `acme` insert/get (stored `tenant_id` `acme`) and no-handle read returning `sql.ErrNotFound`, it opens `sql.DB.InTx` under `tenantsfake.As(ctx, "other")` and asserts the typed `Get` for that row returns `sql.ErrNotFound`; and `driver.Maintain` still asserts `current_user` is `m_testrow` and now also asserts `SELECT count(*) FROM testrow.entries` is 1. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: shipped profile goldens and plugingen echo fixture refreshed for `pluginApi` 0.6.** `cmd/aiopsctl/testdata/cli/cli.dump.golden` and `cmd/aiopsctl/testdata/dev/dev.dump.golden` update the built-in release record digest in their `distribution` line from `sha256:6c3a500370826a85a9107b062fb200140bbb0792c338cad6330dbe7bac2e1bdd` to `sha256:13767ac7bfbf9b788979b939779bdecc649072ebf40e18680f41c967e2309e75`, and `internal/plugingen/testdata/echo/plugin.yaml` moves `requires.pluginApi` from `"0.5"` to `"0.6"` after the `pluginApi` bump. The root short race suite was run and only those two failures appeared (the shipped-profile golden dumps and the plugingen echo fixture); both were fixed and reverified with targeted tests, and the full race suite was not rerun. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable namespace persistence through the Memory Writer hook asserted on DSN (decisions 9 and 21).** `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now keeps the `Memory` it passes to the durable leader (`mem := durable.NewMemory(); df := root.Plugin(durable.NewWithMemory(mem), ...)`) instead of constructing it inline, so the `Writer` hook installed during leader apply remains reachable after the row is active; after the schema version/catalog digest assertion it calls `mem.RecordNamespace(durable.ID, "scope", "tenant", sd.KindKV, "name")` through that hook, which persists the namespace via `platformSql`, and then on the bootstrap DSN queries `durable.durable_namespace` for `scope = 'scope'`, `tenant = 'tenant'`, `kind = 'kv'`, `name = 'name'` and `plugin_id = durable.ID`, asserting `state` is `active`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable namespace delete persistence asserted on DSN (decisions 9 and 21).** `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now also purges the recorded namespace through `mem.PurgeNamespaces("scope", "tenant")` and asserts that exactly one namespace was removed (`len(removed) == 1`), then queries the bootstrap DSN with `SELECT count(*) FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant'` and asserts the count is 0. `PurgeNamespaces` deletes the matching in-memory namespace entries and calls the `Writer`'s `DeleteNamespace` for each removed namespace, which persists the delete through `platformSql`; the zero row count on the DSN proves the `DeleteNamespace` write reached PostgreSQL. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable registry reload and purge asserted across a second leader on DSN (decisions 9 and 21).** `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now disposes the first durable leader (`df.Dispose(ctx)`) and awaits the disposer (`df.Await(ctx)`), then mounts a second leader on the same bootstrapped database in a fresh kernel after re-mounting the `sql-platform` row, passing a fresh `mem2 := durable.NewMemory()` to `durable.NewWithMemory(mem2)`. It asserts `mem2.SchemaVersion(durable.ID) == 1` and `len(mem2.Namespaces("scope", "tenant")) == 1`, showing that the schema version and the namespace recorded by the first leader were reloaded from `durable_schema` and `durable_namespace` rather than retained in memory. It then purges the namespace through the second leader's `Memory` (`mem2.PurgeNamespaces("scope", "tenant")`), asserts that exactly one namespace was removed (`len(removed) == 1`), and queries the bootstrap DSN with `SELECT count(*) FROM durable.durable_namespace WHERE scope = 'scope' AND tenant = 'tenant'` asserting the count is 0, so the delete persisted through the second leader's `Writer` and `platformSql`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable schema detach and attach persistence asserted on the reloaded second leader (decisions 9 and 21).** `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now, after mounting the second durable leader on the bootstrapped database and asserting the reloaded registry, calls `mem2.Detach(durable.ID)` through that second leader's `Memory` and queries the bootstrap DSN with `SELECT detached FROM durable.durable_schema WHERE plugin_id = $1`, asserting `detached` is true; it then calls `mem2.Attach(durable.ID, 1)` and repeats the query, asserting `detached` is false. `Detach` marks the matching schema record detached in memory and calls the `Writer`'s `SaveSchema` for each changed schema (`upsert_schema` through `platformSql`), persisting `durable_schema.detached = true`; `Attach` records schema version 1 for the plugin through `RecordSchema`, which clears the detached flag and persists it through the same `Writer` (`upsert_schema`), leaving `durable_schema.detached = false`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: no-grants platform role refusal asserted on DSN (decision 23).** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also attempts a typed write as the platform role inside `platform.PlatformTx`: the callback runs `sql.Exec` of `sql.Upsert[durable.NamespaceRow, durable.NamespaceRow]("upsert_namespace", "durable_namespace", []string{"scope", "tenant", "kind", "name"})` with `durable.NamespaceRow{Scope: "s2", Tenant: "t2", Kind: "kv", Name: "n2", PluginID: "aiops/test", State: "active"}`, captures the result in `platformWriteErr` and returns nil so the transaction itself succeeds, and the test then asserts `platformWriteErr != nil` (failing with "platform role executed a write; it must have no grants at S3" if the write succeeded). This exercises the decision 23 S3 posture that the platform role holds no grant and no policy admits it. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: raw role DDL migration refused through sql-platform (decision 23).** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also runs a `CREATE ROLE evil_role_ddl LOGIN` migration (raw role DDL without `RESET ROLE`) in schema `kv_bad2` through `migration.MigrationTx` and the shared `driver.ApplyMigrations` applier (`driver.PGXSession(tx)`, `driver.SchemaSpec{Name: "kv_bad2", Role: rateRole}`, `driver.ApplyOptions{}`), asserting that both the apply call and the transaction return a non-nil error and then querying `pg_roles` to assert `evil_role_ddl` was not created. The shared `CheckMigrationSQL` refuses role DDL on its own, the migration transaction rolls back, and no role is created; the existing `RESET ROLE; CREATE ROLE evil_should_not_exist LOGIN` refusal assertion remains. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

- **Later on 2026-12-20: sql-postgres upsert tenant_id injection and isolation kept on DSN (decision 8).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now adds `sql.Upsert[pgEntry, pgEntry]("upsert_entry", "entries", []string{"id"})` to its test catalog (beside `insert_entry` and `get_entry`), upserts the row under tenant `acme` with `pgEntry{ID: "a", Name: "n2"}` after the initial insert, and asserts the typed `Get` returns `n2` while the stored row's `tenant_id` is `acme`. The no-handle read returning `sql.ErrNotFound` and the `sql.DB.InTx` under tenant `other` returning `sql.ErrNotFound` for the `acme` row remain untouched, as does the maintenance-role count of one row. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. No CI or runtime pass is claimed.

- **Later on 2026-12-20: concurrent two-instance provisioning on one server asserted on DSN (decision 37).** `sdk/testkit/sqlfake/sqlfake_test.go`'s `TestTwoInstancesOnOneServerOnDSN` now runs both `ProvisionSchema` calls concurrently: after opening two `Bundle`s (`a`, `b`) on one server, it launches a goroutine per bundle that calls `x.ProvisionSchema(ctx, SchemaRequest{Name: "kv_postgres", Maintenance: true, Migrations: ms})` (a version-1 expand migration creating `entries (tenant_id text NOT NULL, id text PRIMARY KEY)`) and sends the error to a buffered `errs := make(chan error, 2)` channel; the test then receives both errors and fails on any non-nil error with "ProvisionSchema concurrently: %v". The test still asserts that `a.Database != b.Database` and `a.RolePrefix != b.RolePrefix`, closes `a`, connects to `b.DSN`, and asserts `SELECT count(*) FROM kv_postgres.entries` is 0, showing that closing one instance leaves the other usable. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable package status doc and purge/reconciler assertions (decisions 9, 27, 28 and 30).** `sdk/def/durable/v0/doc.go` replaces its stale deferred-work TODO with the current package status: the provider slices implement the durable leader, its own schema and version table through `migrationSql`, reconciler dispatch with `tenantMint` handles, and the registry through `platformSql`; the fake records `Declare`/`Purge` and applied versions in memory; full mounted-row reconciliation and generation hand-over remain open beyond the first slice. `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` mounts a `test/durable-purge` consumer (`Inject: []kernel.Dep{kernel.Need(sd.PurgeKey)}`) on the reloaded second leader in `root2` and calls `purge.Purge("scope", "tenant")`, asserting that the error matches `sd.ErrNoReconciler` and names `kv`, before checking that the reloaded registry still holds schema version 1 and one namespace for `scope`/`tenant` (no memory namespace delete happened). `plugins/durable/plugin_test.go`'s `TestPurgeReconcilerGetsMintedHandleAndDeclareChecksProvides` mounts a consumer of `sd.Key`, declares a `kv` reconciler that checks `tenants.FromContext(ctx)` yields a non-empty handle and receives operation `purge` and scope `scope`, calls `Purge("scope", "tenant-a")`, and asserts the reconciler's handle tenant is `tenant-a`; it then overrides `launchfake`'s `TableFn` so the registrant provides only `blob` and asserts `Declare(caller, sd.KindKV, rec)` returns `core.ErrKindNotProvided`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: sql-postgres withholds both the sql and sqlDriver keys until the declared version is notified (decision 8).** `plugins/sql-postgres/plugin_test.go`'s `TestAvailableWithholdsUntilVersionNotified` mounts the sql-postgres provider through `PluginWithVersionSource` returning applied schema version 1 while the launch-fake module table declares a consumer schema of version 2, mounts that consumer with `kernel.Need(sql.Key), kernel.Need(driver.DriverKey)`, and asserts it stays `kernel.Pending`; it then raises the version source to 2 and calls `root.Notify(ctx, sql.Key, driver.DriverKey)`, polling up to two seconds until the consumer is `kernel.Active` and its `Apply` has run (`applied` true). Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: guarded update bound refusal asserted on the sql-postgres DSN (decision 20).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now adds `pgGuard` (`id` string, `amount` int64) and a `guard_entry` catalog operation `sql.GuardedUpdate[pgGuard, pgEntry]("guard_entry", "entries", []string{"id"}, sql.Guard{Column: "amount", Bound: "limit_amount"})` beside `insert_entry`, `upsert_entry` and `get_entry`; its `entries` migration gains `amount integer NOT NULL DEFAULT 0` and `limit_amount integer NOT NULL DEFAULT 4`. Inside the `driver.InTx` transaction under tenant `acme`, after the insert, upsert and get, a guarded update with `pgGuard{ID: "a", Amount: 2}` adds 2 to the default 0 and succeeds (2 is within the default bound 4); a second guarded update with `Amount: 3` would raise the column to 5 above `limit_amount`, so `sql.Exec` returns an error matching `sql.ErrGuardNotHeld` and a direct `SELECT amount FROM testrow.entries WHERE id = 'a'` asserts the amount is still 2, proving the refusal leaves the column unchanged. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: `sql-postgres` sets `search_path` to the derived caller schema in transactions, `As` and the participant pool (decision 8).** `plugins/sql-postgres/plugin.go`'s `runPgx` gains a `schema` argument and, after `SET LOCAL ROLE` (when a role is given) and before `setTenant`, executes `SET LOCAL search_path = quoteIdent(schema)` when `schema != ""`, rolling the transaction back on error. `dbView.InTx`, `driverView.InTx` and `driverView.Maintain` resolve the caller through `scopeOf`, derive `schema := DerivedName(info.ID)` (returning `sql-postgres: participant has no module-table entry` when absent) and pass it to `runPgx` (`Maintain` keeps the empty tenant). `driverView.As` performs the same `scopeOf`/`DerivedName` lookup and, after `execSetRole` to the caller plugin role, runs `SET LOCAL search_path = quoteIdent(schema)` on the transaction before calling `fn`. `driverView.Pool` derives the quoted caller schema and, in `cfg.AfterConnect`, executes `SET ROLE` followed by `SET search_path = qs` (returning an error if either fails), so pooled participant connections resolve unqualified tables in the caller schema. `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now queries `SELECT count(*) FROM entries` through `driver.Pool` and asserts the count is 1, covering pool `search_path` resolution beside the existing `current_user` assertion. `plugins/sql-postgres/plugin.go` is 1100 lines (at the 1100-line cap). The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable role creation and membership grants use separate role transactions (decision 23).** `plugins/durable/plugin.go`'s `ensureOwnRole` now creates the durable plugin role in one `RoleTx` and grants the runtime and platform logins `SET`-only membership in the role in a second `RoleTx`: after the first role transaction commits, `roleIdentForGrant` validates the role name (non-empty and at most 63 bytes) and returns the sanitized `pgx.Identifier`, and the second role transaction executes `GRANT <role> TO <runtimeLogin> WITH INHERIT FALSE, SET TRUE, ADMIN FALSE` and the same for `<platformLogin>`, so the role-admin login's implicit `ADMIN` membership in the role it created is committed before the `GRANT` runs (decision 23). `plugins/durable/plugin_test.go`'s `TestEnsureOwnRoleCreatesRoleAndMemberships` now expects `fm.roleTx == 2` (was 1) with no schema transaction, and the invalid-prefix refusal assertion stays. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: platform advisory lock contention and reuse after release asserted on the sql-platform DSN (decisions 8 and 9).** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now holds the platform advisory lock with key 4242 through `platform.Lock(ctx, 4242)`; while that lease is held, a second `platform.Lock(ctx, 4242)` returns an error matching `sql.ErrLocked`; after `lease.Release(ctx)`, a fresh `platform.Lock(ctx, 4242)` succeeds and its lease is released again with `lease.Release(ctx)`, asserting that the key is reusable after release. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: sql-postgres withholds the sql key when the version source errors until notified (decision 8).** `plugins/sql-postgres/plugin_test.go`'s `TestAvailableWithholdsOnVersionSourceError` mounts the sql-postgres provider through `PluginWithVersionSource` whose version source returns an error (`version table unavailable`) while an `atomic.Bool` flag is set, mounts a consumer (`test/error-wait-consumer`) with `kernel.Need(sql.Key)`, and asserts the consumer stays `kernel.Pending`; it then clears the flag, calls `root.Notify(ctx, sql.Key)`, and polls up to two seconds until the consumer is `kernel.Active`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: sql-postgres List and Count operations asserted on the DSN with filter, order and limit (decision 20).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now declares `pgListIn` (a `Name` field mapped to `sql:"name"`) and adds two operations to the catalog: `list_entries`, a `sql.List[pgListIn, pgEntry]` over `entries` with a `name` equality filter, order by `id` and limit 10; and `count_entries`, a `sql.Count[pgListIn]` over `entries` with the same `name` equality filter. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the existing insert/upsert/get/guarded-update assertions, it calls `sql.ExecList` with `list_entries` filtered by `Name: "n2"` and asserts `len(rows) == 1` with `rows[0].ID == "a"`, then calls `sql.Exec` with `count_entries` filtered by `Name: "n2"` and asserts the count is 1. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: sql-postgres Update operation asserted on the DSN with keyed id and updated name (decision 20).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now declares `pgUpdate` (`ID` and `Name`, mapped to `sql:"id"` and `sql:"name"`) and adds `update_entry`, a `sql.Update[pgUpdate, pgEntry]("update_entry", "entries", []string{"id"}, []string{"name"})` over `entries` keyed by `id` and setting `name`, to the catalog. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the List and Count assertions, it calls `sql.Exec` with that operation and `pgUpdate{ID: "a", Name: "n3"}` and asserts the returned entry has `Name == "n3"`. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: sql-postgres Delete operation asserted on the DSN with returned row and ErrNotFound (decision 20).** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` adds `sql.Delete[pgKey, pgEntry]("delete_entry", "entries", []string{"id"})` to the catalog beside the existing operations. Under the tenant handle (`tenantsfake.As(ctx, "acme")`) inside `drv.InTx`, after the Update assertion, it inserts a second row `b` with name `m` through `insert_entry`, executes `delete_entry` for `pgKey{ID: "b"}` and asserts the returned entry has `Name == "m"`, then calls `get_entry` for row `b` and asserts `errors.Is(err, sql.ErrNotFound)`. Row `a` remains, so the subsequent `driver.Pool` `search_path` count and `driver.Maintain` row count assertions still expect 1. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: durable `Declare` refuses nil context, unknown kind and nil reconciler with `ErrSpec`.** `plugins/durable/plugin_test.go`'s `TestDeclareRefusesInvalidArguments` mounts a `test/durable-declare-consumer` plugin injecting `kernel.Need(sd.Key)`, captures the exposed `sd.Durable` view and its caller `*kernel.Context`, and calls `Declare` with a nil context, an unknown kind (`sd.Kind("bogus")`) and a nil reconciler; each call must return an error matching `sd.ErrSpec`. In `plugins/durable/plugin.go`, `activation.Declare` wraps `sd.ErrSpec` for these three argument refusals before it looks up the caller's module-table entry and provided keys. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: successful durable purge dispatch on the DSN (decision 20).** `cmd/aiopsctl/smokeboot/durable_test.go`'s `TestDurableOnDSN` now lists `"kv"` in `durableTableFn`'s `Provides` (`durable`, `durablePurge`, `kv`). On the reloaded leader `root2`, after the first purge call reports `sd.ErrNoReconciler` naming `kv`, a `test/durable-declare` consumer injecting `kernel.Need(sd.Key)` captures the exposed `sd.Durable` key and its caller `*kernel.Context` and calls `Declare(declareCtx, sd.KindKV, reconciler)`. `purge.Purge("scope", "tenant")` then succeeds; the reconciler asserts the minted tenant handle from `tenants.FromContext(c)` has tenant `tenant` and operation `sd.OpPurge`, and captures the scope argument `scope`. After the purge, `mem2.Namespaces("scope", "tenant")` is empty and the `durable.durable_namespace` row count for that scope and tenant queried through the writer connection is 0. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: real PostgreSQL CI runs of these suites have not been run locally; a full `make check` with stores; provider conformance/T3 provider real suites; real-runtime validation of the exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no runtime or CI pass is claimed.

- **Later on 2026-12-20: real-PostgreSQL execution paths repaired (decisions 8, 9, 20 and 23).** `sdk/def/sql/v0/driver/session.go`'s `AppliedVersion` now checks `SELECT to_regclass($1) IS NOT NULL` for `schema` + "." + `VersionTable` before reading the version row and returns 0, "", false, nil when the table is absent, so a missing version table no longer aborts the PostgreSQL transaction; `sdk/def/sql/v0/driver/migrate.go` changes `TenantExpression` to `(tenant_id = current_setting('aiops.tenant'::text, true))`, matching the outer parentheses of `pg_get_expr` (and `migrate_test.go` checks the new SQL); `sdk/testkit/sqlfake/sqlfake.go`'s `ProvisionSchema` runs `CREATE SCHEMA IF NOT EXISTS <schema>; SET LOCAL search_path = <schema>` in the provisioning transaction so unqualified migration DDL lands in the caller schema; `plugins/sql-postgres/plugin.go`'s `runPgx` sets the transaction's tenant handle from `tenants.FromContext(ctx)` (beside the caller-schema `SET LOCAL search_path` in `runPgx`, and the caller-schema `search_path` in `As`, `Pool` and `Maintain`), so `Tx.Tenant()` is populated on real transactions; `plugins/sql-platform/plugin.go`'s lease `Release` checks `pg_advisory_unlock($1)` and drops the connection (hijacked and closed) on a failed or refused unlock, on context cancellation, on an inactive activation or on a cancelled watch, instead of returning a stale session lock to the pool; `plugins/durable/internal/core/memory.go`'s `Attach` derives the schema name and clears the existing record's `Detached` flag under the lock before `RecordSchema`; and the test fixtures are corrected: `cmd/aiopsctl/smokeboot/bootstrap_test.go` scans `rolconfig` as `[]string` and expects the platform login's membership in the platform role to be set-only (and refuses membership of the migration owner), `sqlplatform_test.go` expects the platform role's write to fail with a permission error and uses no `PlatformTables` for the rate schema, `sqlpostgres_test.go` uses module id `aiops/testrow`, expects `driver.Pool` to see 0 rows under forced RLS without a tenant, and drops `PlatformTables`, and `bootstrap_test.go`/`sqlplatform_test.go`/`sqlpostgres_test.go` match the real bootstrap roles and tenant handle. `cmd/aiopsctl/smokeboot/smokeboot.go`, `cmd/aiopsctl/check_test.go`, `cmd/aiops/main_test.go` and `test/internal/exitenv/stores.go` now write the DSN credential refs without a trailing newline, because a config file reference returns the file bytes verbatim and the trailing newline made the DSN invalid for plugin smoke, T3 boot and the shipped-dev boot. Pending and not claimed: a full `make check` with stores/CI (the real-PostgreSQL runs below were local and manual, not CI); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; the container store's internal-network publish compatibility (`tools/teststores` still fails on this host's Docker 29.10.2); provider conformance/T3 provider real suites; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

- **Later on 2026-12-20: manual real-PostgreSQL validation and the `tools/teststores` internal-network publish limitation (decision 36).** Validation was actually run on 2026-12-20 against a manually started throwaway PostgreSQL 16.15 container through the existing Docker daemon (unique container label and name, loopback with an explicit port, cleanup trap; `make container-runtime` was not used): all smokeboot DSN tests passed, `sdk/testkit/sqlfake` passed in full, `cmd/aiops`'s `TestBootsTheShippedDevProfile` passed, `internal/authoring`'s `TestBoot` passed, `cmd/aiopsctl`'s `TestBootOfEachPluginsRow` passed, plugin check passed for the four plugins (`durable`, `sql-postgres`, `sql-platform`, `tenant-handle`), and `make infra-suites` returned 0 including the failure-matrix S3 steps. `tools/teststores` itself still fails on this host's Docker 29.10.2: publishing a port on an `--internal` network yields no HostPort, and an explicit host port did not help; the manual container on the default bridge was used instead. The store action is not claimed fixed, and internal-network port-publish compatibility remains pending. Pending and not claimed: a full `make check` with stores/CI (the real-PostgreSQL runs below were local and manual, not CI); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; the container store's internal-network publish compatibility (`tools/teststores` still fails on this host's Docker 29.10.2); provider conformance/T3 provider real suites; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

- **Later on 2026-12-20: `Memory.Attach` clearing the detached mark is covered by a durable test.** `plugins/durable/plugin_test.go`'s `TestMemoryAttachClearsDetached` records schema version 1 for `acme/one` through `NewMemory`, calls `Detach("acme/one")` and asserts `Detached("acme/one")` is true, then calls `Attach("acme/one", 1)` and asserts `Detached("acme/one")` is false while `SchemaVersion("acme/one")` remains 1. The test adds coverage only; no production code changes (the `Memory.Attach` detached-flag fix was recorded earlier). Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

- **Later on 2026-12-20: real-DSN version wait when the declared schema is ahead of the applied version is covered by sql-postgres smokeboot.** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` declares the schema version through an `atomic.Int64` initialized to 1, raises it to 2, mounts a `test/real-wait-consumer` plugin injecting `kernel.Need(sql.Key)`, and asserts the consumer stays `kernel.Pending` while the declared version 2 is ahead of the applied version 1 (the real `queryVersion` path); it then restores the declared version to 1, calls `root.Notify(ctx, sql.Key)`, and polls up to five seconds until the consumer is `kernel.Active` and its `Apply` has run. The version-wait addition was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI pass is claimed.

- **Later on 2026-12-20: group-1 provisional caps aligned in Makefile, ci.yml and caps list (decision 54).** On 2026-12-20, `00632eba` aligns the enforced caps in `Makefile`, `.github/workflows/ci.yml` and `tools/kernelcheck/caps_test.go` with ADR-064 decision 54's provisional group-1 caps for the new group-1 packages: `sdk/def/sql/v0` 800 (skipping `driver`, `fake` and `conformance`; measured 675), `sdk/def/sql/v0/driver` 1500 (measured 1097), `sdk/def/sql/v0/fake` 800 (measured 269) and `sdk/def/sql/v0/conformance` 1500 (measured 293), raised from the earlier 700/1100/300/600 decision 22 values; `plugins/sql-postgres` 2500 (measured 1100); `plugins/sql-platform` 1000 (measured 795); `sdk/def/durable/v0` 500 (measured 369), `sdk/def/durable/v0/fake` 500 (measured 143) and `sdk/def/durable/v0/conformance` 1000 (measured 177); and `plugins/durable` with `plugins/durable/internal/core` 2500 counted together under the `internal` flag (measured 1330: 644 in the plugin plus 686 across the internal core package), the Makefile/CI/caps-list form of decision 54's `plugins/durable` row. These are provisional caps for S3 group-1 packages only. Existing packages outside the group-1 new packages still keep their lower S2b exit caps (stricter) pending the S3 exit/owner decision; no S2b exit cap is changed or settled here, and `sdk/testkit/sqlfake` keeps its existing 300-line cap. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or runtime pass is claimed.

- **Later on 2026-12-20: `TestMemoryAttachClearsDetached` corrected to use the derived schema name.** The earlier note about `TestMemoryAttachClearsDetached` was inaccurate: the earlier test recorded schema version 1 for `acme/one` with schema name `one`, but `DeriveName("acme/one")` is `acme__one`, so `RecordSchema`/`Detach` keyed the record under `one` while `Attach` derived `acme__one`, leaving a stale detached record and making map iteration flaky; the plugingen full run caught it. `6b40e19f` fixes the test to use `aiops/one`, whose derived name is `one`: it records schema name `one` for `aiops/one`, detaches and asserts `Detached("aiops/one")` is true, calls `Attach("aiops/one", 1)`, and asserts `Detached("aiops/one")` is false and `SchemaVersion("aiops/one")` is 1; it also drops the now-unused `mustName` helper from `plugins/durable/internal/core/memory.go`. The test passed 5 times with `-race`; plugingen returned 0 (45 plugins, 2 distributions). Static checks passed: the five kernelcheck modfile checks (`sdk/kernel`, `sdk`, `sdk/testkit`, `sdk/remote`, `sdk/remotehost`), pluginapi, imports, pluginvet and plugingen. The earlier dated note above is preserved as recorded. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: real-DSN migration upgrade to version 2 covered by the sql-platform smokeboot test.** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now re-applies the `kv_rate` schema with an expanded migration set in a second `migration.MigrationTx` through the shared `driver.ApplyMigrations` applier (`driver.PGXSession(tx)`, `driver.SchemaSpec{Name: "kv_rate", Role: rateRole}`): migration v1 (`0001_expand_init.sql`, `CREATE TABLE entries (tenant_id text NOT NULL, id text PRIMARY KEY);`) and v2 (`0002_expand_label.sql`, `ALTER TABLE entries ADD COLUMN label text;`), with `driver.ApplyOptions{CatalogDigest: digest2}` where `digest2` is 64 `b` characters (the first apply recorded v1 with 64 `a` characters). It asserts `kv_rate._aiops_schema_version` (`id = 1`) now holds `version` 2 and `catalog_digest` `digest2`, that the `entries` table has a live (not dropped) `label` column (`pg_attribute`/`pg_class`/`pg_namespace`), and that forced RLS is retained on `entries` (`relrowsecurity` and `relforcerowsecurity` both true). The migration-upgrade addition (commit `6a96dc8d`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: real-DSN sql-platform advisory lease cancellation and active-watcher drop covered.** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now also covers advisory lease cancellation and an active watcher drop across two keys after the existing lock/unlock checks on key 4242. On key 4243 it acquires `platform.Lock(cancelCtx, 4243)` with a cancelable context, cancels that context, calls `canceledLease.Release(cancelCtx)` and asserts `errors.Is(err, context.Canceled)` (the canceled-release path drops the connection, releasing the session advisory lock, and returns the context error), then acquires `platform.Lock(ctx, 4243)` to confirm the key is free. On key 4244 it acquires `platform.Lock(watchCtx, 4244)` with a second cancelable context, cancels `watchCtx`, and polls `platform.Lock(ctx, 4244)` every 10ms for up to 5s until the lease watcher drops the connection and the key becomes free, accepting only `sql.ErrLocked` while waiting; it then releases the watched lease tolerating `kernel.ErrInactive` (the watcher may already have dropped it), and releases the key-4243 lease and the key-4244 `afterWatch` lease expecting nil so the released leases are cleaned up. The lease-cancellation and active-watcher-drop addition (commit `5568fea8`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: full plugin check, builder served modules, coverage and operations race validation.** On 2026-12-20, local validation was run manually (not CI) against a manually started throwaway PostgreSQL 16.15 container and the Python environment: the full `TestPluginCheckOnEveryPlugin` passed for all plugins and examples, including `plugins/durable`, `plugins/sql-postgres`, `plugins/sql-platform` and `plugins/tenant-handle`, with the `plugins/operations` case taking 723 s; `internal/builder`'s `TestServedGoMod` and `TestServedModuleFiles` passed; the `tools/kernelcheck` coverage checks reported 100.0% statement coverage for `sdk/kernel`, `boot` and `loader`; and the race run of `plugins/operations/internal/operations` passed with rc=0 in 651 s. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over; the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: latest static validation evidence recorded.** On 2026-12-20, local static validation was run manually (not CI): `go run ./tools/adaptergen .` returned rc=0; `gofmt -l .` printed nothing; `go build ./...` and `go vet ./...` returned rc=0; `go run ./tools/kernelcheck lines . 100 <top-level dirs>` reported 15/100; and the earlier static checks passed: modfile, imports, pluginvet, pluginapi, deflint, plugingen, register, coverage (100%), testctor, seam and vocab. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; and archive/review/push/PR. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: full `make check-steps` validation recorded.** On 2026-12-20, local validation was run manually (not CI) at `dca05642` against a manually started throwaway PostgreSQL 16.15 container on the default bridge with loopback and the Python environment: the entire body of `make check` (`make check-steps` — gofmt/build/vet, root short race with the real DSN, `plugins/operations/internal/operations` race, all five SDK modules, the static caps/modfile/imports/pluginvet/deflint/plugingen/adaptergen/kernelcheck/coverage checks, full plugin-check over all plugins, T3 boot, the failure matrix and expectfail) passed with rc=0; 159 packages reported ok and no FAIL; the operations plugin check took 722.88 s and the failure-matrix took 29.83 s; the worktree was clean. The `make check` wrapper itself still calls `tools/teststores`, which currently fails on this host's Docker 29.10.2 because publishing a port on an `--internal` network yields no HostPort; the manual default-bridge loopback store was used instead, and the tail log shows `MATRIX_STEP=S2b` as the default step even though `infra-suites` ran the S3 cells and they passed. The wrapper and `tools/teststores` are not claimed fixed, and no CI run is claimed. Pending and not claimed: the container store's internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI wiring/jobs (the `make check` wrapper with stores and CI runs). This is a docs-only commit; no code change is made.

- **Later on 2026-12-20: real-DSN `InTx` commit and rollback callbacks and rollback visibility covered.** `cmd/aiopsctl/smokeboot/sqlpostgres_test.go`'s `TestSQLPostgresOnDSN` now asserts on a real DSN that a successful `driver.InTx` calls `AfterCommit` and not `OnRollback`; that a failing `driver.InTx` returns the callback's error (`errors.Is`), calls `OnRollback` and not `AfterCommit`; and that a row (`rollback-row`) inserted inside that rolled-back transaction is not visible to a typed `Get` in a later transaction, which returns `sql.ErrNotFound`. The callback-and-rollback addition (commit `b24d45d1`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI runs/wiring. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: real-DSN sql-platform `InTx` commit and rollback callbacks and rollback visibility covered.** `cmd/aiopsctl/smokeboot/sqlplatform_test.go`'s `TestSQLPlatformOnDSN` now asserts on a real DSN that a successful `platform.InTx` calls `AfterCommit` and not `OnRollback`; that a failing `platform.InTx` returns the callback's error (`errors.Is`), calls `OnRollback` and not `AfterCommit`; and that a `durable_namespace` row (`scope = 's3'`, `tenant = 't3'`, written through `sql.Exec`/`sql.Upsert` inside that rolled-back transaction) is absent afterwards: `SELECT count(*) FROM durable.durable_namespace WHERE scope = 's3' AND tenant = 't3'` returns 0. The callback-and-rollback addition (commit `57dbd82c`) was verified against the real PostgreSQL DSN and passed. The suite still skips locally without `AIOPS_TEST_DSN` and runs without skips in `make infra-suites`. Pending and not claimed: a full `make check` one-shot/CI with stores; the container store's internal-network publish compatibility (`tools/teststores` fails on this host's Docker 29.10.2); real-runtime validation and tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; full leader reconciliation/declaration orchestration/hand-over (the in-memory ledger remains the working copy); the engine-backed fake; archive/review/push/PR; and CI runs/wiring. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: in-memory sql fake now serves all four SQL keys.** Commit `5813d21f` makes `sdk/def/sql/v0/fake` declare and provide all four SQL keys — `sql` (`sql.Key`), `platformSql` (`sql.PlatformKey`), `sqlDriver` (`driver.DriverKey`) and `migrationSql` (`driver.MigrationKey`) — using `ProvideFor` with the caller context for the first three. It adds an in-memory `driverView`: `Pgx` returns nil for a fake transaction, `As`/`InTx`/`Maintain` run in memory, and `Pool`/`Listen` return a clean error stating they require an engine-backed fake; the new `fourkeys_test.go` (`TestFakeProvidesAllFourKeys`) checks all four keys resolve to non-nil values and exercises `InTx`, `As`, `Pgx == nil`, `Maintain`, `Pool` failing and `RoleTx`. Local validation passed: `sdk/def/sql/v0/...` tests with `-race`, `sqlfake`, `durable` and `sql-probe`; `deflint`, `register`, `imports`, `pluginvet` and `plugingen`; and `gitleaks` was clean. Partial: `sqlfake`'s `Bundle` still returns an in-memory fake; a full engine-backed fake remains open because roughly 892 non-test lines would exceed the fake cap of 800 and `sqlfake` is already at its 300-line cap, so it needs an ADR cap/design decision. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: durable leader reconciliation API recon assessment (no commit).** A recon assessment of the durable leader reconciliation API was carried out with no code commit: `composition.Row` lacks `kernel.Entry` and `Origin`; the composition module table/schema lookups (`moduleTable`/`moduleSchemas.Lookup`) require `(entry, origin)`; the kernel exposes no fiber entry read; the loader holds no row context; and the pull-only `composition.Reader` has no trigger. The options are adding `Row.Entry` and `Row.Origin` plus a kernel fiber entry read, loader fill and a reconcile trigger (composition minor 0.3 / suite 3), or a weaker `LookupByID` that needs an ADR note. Durable leader reconciliation/hand-over remains open pending this API decision. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: existing caps raised to the ADR-064 decision 54 S3 column.** Commit `0e467cea` raises the enforced caps in `Makefile`, `.github/workflows/ci.yml` and `tools/kernelcheck/caps_test.go` for existing packages to the provisional S3 values of decision 54's table: `boot` 12,900 (measured 11,479), `sdk/plugin` 2,100 (measured 1,565), `internal/plugingen` 1,600 (measured 1,102), `internal/builder` 4,900 (measured 4,262), `internal/vet` 1,500 (measured 1,282), `plugins/operations/internal/operations` 8,500 (measured 7,123), `plugins/command-plugin` 800 (measured 587), `plugins/reload-socket/internal/socket` 400 (measured 139), `sdk/remotehost` 2,900 (measured 1,775), `plugins/remote` with `internal/proxy` 2,300 counted together under `internal` (measured 1,199), `sdk/remote/kernelside` 2,600 (measured 1,919), `tools/adaptergen` 2,800 (measured 2,100), `internal/authoring` 1,900 (measured 1,598), `python` 4,300 (measured 3,359; 373 generated lines against no cap), and the conformance suites `sdk/def/composition/v0/conformance` 400 (measured 191), `sdk/def/configrefs/v0/conformance` 500 (measured 184), `sdk/def/reload/v0/conformance` 400 (measured 141) and `sdk/def/launch/v0/conformance` 900 (measured 591), plus the operations definition `sdk/def/operations/v0` 1,100 (measured 876), `sdk/def/operations/v0/fake` 2,100 (measured 1,758) and `sdk/def/operations/v0/conformance` 2,400 (measured 1,921). The Makefile/CI comments and `caps_test.go` were aligned: the proxy-cap comment now reads 2,300 during S3 (1,400 at the S2b exit) and `TestProxyCapCommentsMatchTheTable`'s expression accepts both, the `python` target test expects 4,300, and the `TestInStepReadsCommandsAlone` fixtures use 2,900 and 1,500. `go test ./tools/kernelcheck/... -count=1` passed. These are provisional S3 caps; no S2b exit cap is otherwise changed or settled. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy; the API decision above is still open); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

- **Later on 2026-12-20: missing S3 cap lines added at ADR-064 decision 54 values.** Commit `4768fa8f` adds the missing cap lines in `Makefile`, `.github/workflows/ci.yml` and `tools/kernelcheck/caps_test.go`: `plugins/config-refs` 400 under `internal` (measured 105), `plugins/config-refs/internal/refs` 400 (measured 179), `sdk/def/configrefs/v0` 300 skipping `fake` and `conformance` (measured 48), `sdk/def/launch/v0` 1,296 skipping `fake` and `conformance` (measured 1,131), `sdk/def/loader/v0` 500 skipping `fake` and `conformance` (measured 461), `sdk/def/composition/v0` 209 skipping `fake` and `conformance` (measured 114), `plugins/reload` with `plugins/reload/internal/engine` 1,176 counted together under `internal` (measured 876), and `sdk/def/reload/v0` 682 skipping `fake` and `conformance` (measured 532). Every measured count is under its cap. Local validation on 2026-12-20: `go test ./tools/kernelcheck/... -count=1` passed; `go run ./tools/deflint .` checked 14 definitions and passed; `scripts/ci/hygiene.sh` returned 0; `gitleaks detect --redact --source .` (v8.18.4) scanned 3,592 commits with no leaks; `git diff --check` was clean. Pending and not claimed: full engine-backed fake; leader reconciliation/hand-over (the in-memory ledger remains the working copy; the API decision above is still open); container store internal-network publish compatibility (`tools/teststores` with Docker 29); real-runtime validation/tests of the S2a/S2b/S3 exits, `plugin start`, `Boot` and the image path; archive/review/push/PR; and CI wiring/runs. This is a docs-only commit; no CI or other runtime pass is claimed.

- **2026-12-22: the contract of `durable` for a migrator and for a definition-owned namespace (decisions 12, 26, 27 and 54).** Decided under the owner's delegation of 2026-12-05.
  - A static migrator takes one version, `MigrationStep{Schema, Role, Version}`, and `durable` calls it once per version, each time in a migration transaction of its own. Decision 27 says "a transaction it is given"; River's line adds an enum value in version 4 and uses it in version 6, which PostgreSQL refuses in one transaction. Alternatives: two fixed steps, 1 to 5 and 6 to 8, a split to redo at each change of River's version; or River's migrator on a pool of the migration login, which takes the version, the grants and the lease fence out of the migration transaction. The loop is `driver.ApplySchema` (the note on the expansion of each module).
  - `Schema.Line` names the library's migration line. It is set exactly when a migrator is, and the migrations then hold a version and a mark and no SQL.
  - `durable.Namespace` is the data of a definition-owned namespace: name, version, SQL per version, and the rights of the writer role and of the two roles of a provider. `DefinitionOwned` carries it beside the key, and the manifest entry gains `name`, `version` and `digest` (ADR-048, note of the same day).
  - The provisional cap of `sdk/def/sql/v0/driver` rises from 1,500 to 1,800 lines (1,396 used), for the shared appliers of a migrator's schema and of a definition-owned namespace, in `Makefile`, `ci.yml` and `caps_test.go`.

- **2026-12-22: what groups 2 to 4 add to `launch` 0.7 (decisions 3, 11, 30, 36, 37 and 38).** Decided under the owner's delegation of 2026-12-05. The minor 0.7 is not on `main`, so the additions join it and the definition keeps one minor for S3; the alternative, 0.8, makes every manifest of the step name two minors that no release separated.
  - `profileContext` gains `Drained`, one answer per durable-class key, and `BeginSwap(from, to)`, which checks the providers that a swap replaces, arms the disposers of their registrations and returns the function that disarms them and reports an answer given after quiesce (decision 30). One call at each end of the batch leaves no window that `reload` has to know of. The alternative, two unrelated calls, lets a caller forget the second. An answer that is not true matches `launch.ErrNotDrained`.
  - `moduleTable` gains `Modules`, the linked modules by id: River reads its worker map without a lock, so the jobs provider registers every declared kind when it makes its client (decision 11). The alternative, a new client for each kind that appears, restarts its leadership once per plugin at boot.
  - `launch.Ref` gains `Entry`, `Origin` and `Refused`. The listener on `internal/config` gets a context and a raw config, with no row in either, so the launcher stamps the row on each `secret` reference that it leaves in the tree (decision 38). The values are the launcher's own and opaque, and printing a reference never shows them. In-process code that mounts a child fiber can build a `Ref` by hand; decision 3 already places that inside the trust boundary, and a `secret` reference with a zero `Entry` is refused.
  - `KeyProviders`, a key of a rendered profile, gains `Durable`: the signed manifest of the render serves the key in a durable-class definition. `profile render` reports the swaps of those keys (decision 30; ADR-062 decision 28), and an operations library that may not import `boot` has no other way to know them. The alternative, a list of names in the library, misses one that a distribution adds.
  - `StoreRequest` gains `Engine`, `database` or `object-store`, and `BuildRequest` and `BootRequest` gain `S3`, for the object store of group 4 (decisions 36 and 37).
  - That commit held the types, `Modules` and the fake. The code of `Drained` and `BeginSwap` follows the note on the check of a durable swap below; until group 4 no part reads `S3`, and `Store` refuses the object store.

- **2026-12-22: the caps of `jobs` and `events` take the values of decision 54.** This applies the table and decides nothing. `Makefile`, `ci.yml` and `caps_test.go` held lower values than the table of decision 54: 300, 400 and 700 lines for each definition, its fake and its suite, and 900 for `plugins/events-outbox`. They now hold the table's: `sdk/def/jobs/v0` 600, its fake 700, its suite 1,400; `sdk/def/events/v0` 500, its fake 500, its suite 1,200; `plugins/events-outbox` 1,600. No cap passes the table. `plugins/jobs-river` keeps 900: the table's 2,500 is for the River provider that replaces it.

- **2026-12-22: the views of `sql-postgres` (decisions 8, 20, 25 and 30).** Decided under the owner's delegation of 2026-12-05.
  - The conflict target of an upsert on a tenant table is `tenant_id` and the declared key (decision 20). The catalog cannot name `tenant_id`, so a target of the key alone either has no index or makes a key unique across tenants, where row-level security refuses the second tenant's row. The table needs a unique index on exactly those columns. The alternative, a key that names `tenant_id`, puts the tenant back into a plugin's input.
  - `As` gives back the role and the schema that the transaction ran under, after a return, an error and a panic, and calls nest. A restore that fails poisons the transaction: typed operations are refused and it rolls back, whatever its function returns, since a savepoint can make it usable again under a role that nobody knows. The alternative, to read `current_user` first, costs a round trip and says nothing in an aborted transaction.
  - The transactions of `sql` and of `sqlDriver.InTx` hold a lease on the pool fiber and on their consumer. The commit is admitted only while neither has begun to unload, and the call answers `kernel.ErrInactive` after that. An admitted commit runs to its end on a context that the unload does not cancel, bounded by 10 s, the default drain deadline, and so does a rollback. A transaction that is not at its commit 3 s after an owner began to unload is ended, whatever context its statements have: one that waited for a lock under a context of its own held the unload past the drain deadline. `TestArbitrationOnDSN` runs both revocations of decision 25 in both schedules with the providers of `kv`, `jobs` and `events` that exist now.
  - `Maintain` and `Pool` take no lease, neither on the participant nor on the row of `sql-postgres`, so `Drained()` answers through them from the disposer of the participant (decision 30). One generation may change both rows, and the kernel quiesces the whole restart closure before the first disposer runs: with a lease on the row, a drained `kv` whose database row restarted with it was always rolled back. The row closes its pools in its own disposer, once every dependent has gone, and that close waits for the transactions that still run. A provider with no maintenance role, as `jobs`, reads through its pool there, not through `InTx`. The alternative, no lease on `InTx` either, admits a commit of a participant that has unloaded.
  - **The providers of `jobs`, `kv`, `limiter` and `secrets` have a pool apart from their callers.** A consumer may call them in a transaction of its own, as one that reads a salt does, and then holds a connection while the provider takes another. On one pool, as many such callers as it has connections waited for each other, and every other user of `sql` with them. None of the four opens one transaction in another, so their pool never waits for itself. A process therefore has up to twice `pool_max_conns` of its DSN for transactions. A plugin that calls `sql` twice, one transaction in the other, still can block itself, and so can a provider that is not one of the four and is called in a transaction: `pii`, which keeps its salt in `secrets`, joins them only if it opens no transaction around that call. Alternatives: no call inside a transaction, a rule that no compiler checks; a pool for each plugin, whose connections add up to more than the server has.
  - The function that `As` runs gets the context of the caller's transaction. A participant that used one of its own waited for a lock of another transaction whatever the deadline of the caller said, and held up an unload as long. The alternative, a method that reads the context of a `sql.Tx`, is one that a participant can forget.
  - A listener has a connection of its own, made by `driver.OpenDedicated` and never one of a pool. It closes with `Close`, with its context and with the unload of the participant or of the pool fiber, and that unload waits for it. The schema version listener of `sql-postgres` uses the same.
  - Each generated statement starts with a comment that names the schema, which `Plan.Execute` of `sdk/def/sql/v0/driver` writes for `sql-postgres`, `sql-platform` and the fake alike. pgx prepares a statement once for a text and a connection, and the pools of the two rows are shared, so two plugins with a table of one name and other column types failed on each other's statement. The alternative, no prepared statements, costs a round trip for each operation.
- **2026-12-22: how `durable` expands each module (decisions 8, 9, 21, 23, 24, 26, 27 and 28).** Decided under the owner's delegation of 2026-12-05.
  - The bullet "Migrator and version boundaries" of decision 9 is rewritten to this note. A schema applied by a migrator keeps what the migrator makes, as decisions 24 and 27 say: `durable` writes no policy on it, reads no catalog of it and grants nothing on it but `SELECT` on the version table, and the participant has one role and no maintenance role. The migrator grants the role that `durable` hands it, and `jobs-river` does so until the River provider replaces it.
  - Every version is one migration transaction, of SQL files and of a migrator alike. `driver.ApplySchema` holds the loop, and `durable`, for its own schema too, and `sqlfake` share it. A leader that dies between two versions leaves the first one recorded, and the next leader goes on from there. The alternative, all versions in one transaction, is refused by PostgreSQL for River's line and loses the versions that succeeded.
  - **A backfill** (decision 27). A file may read and write rows, and reaches those of every tenant. The tables of an earlier version carry `FORCE ROW LEVEL SECURITY`, which binds the migration owner to a tenant policy with no tenant set, so an `UPDATE` changed no row and the version was recorded all the same. The applier lifts `FORCE` from the tables of the schema, and the end of the same transaction writes and checks it as for every version, so no other session sees a table without it. That takes a lock on each table of the schema until the version commits, so a file has it only when it needs it. Every file runs with `row_security` off, so PostgreSQL refuses a statement that a policy would filter, and nothing is lost in silence. A file that holds a statement on rows starts with `FORCE` lifted. Any other runs under it first, and when PostgreSQL refuses it, the applier goes back to a savepoint, lifts `FORCE` and runs the file again. PostgreSQL alone knows what reads rows: it reads both tables with a query of its own to check a new foreign key, on empty tables too, and the default of a new column may call a function that reads. The words of the file alone refused a version that only adds a foreign key. Alternatives: `FORCE` lifted for every file, which has each later version wait for every transaction on any table of the plugin, and can deadlock with one; more words in the list, which misses the next case; the refusal alone, which leaves a plugin no legal backfill, since its file may not touch row-level security; a standing policy for the migration owner, which takes from `FORCE` what it is there for.
  - The applier checks the deferred constraints at the end of each file, before it writes row-level security. PostgreSQL alters no table that has such a check to come, so a backfill of a table with an `INITIALLY DEFERRED` foreign key failed at the end of its version.
  - **A plugin that stops injecting `sqlDriver`** keeps the policy of its maintenance role on the tables that have it, and the applier takes that policy, in its exact shape and for that role alone, for its own. The role and the policy leave with the purge. The alternative, to drop them with the version, takes them before the verdict from a generation that may be restored, and from an older binary, which leaves a newer schema as it is: its sweep would then find no row and say nothing (decisions 21 and 28).
  - The check of a file for role switches passes `SET role =` in a statement that writes rows, where `role` is a column. The rights of PostgreSQL stay the boundary.
  - A schema that a newer binary has taken past the declared version counts as applied: the older binary writes no version, digest, policy or grant, and the registry keeps the recorded version (decision 21: binary N-1 is valid on schema N). The alternative, a refusal, stops a rollback of the binary at boot, since `durable` is a required key.
  - A file runs inside one `DO` block with random quotes, so PostgreSQL itself refuses `COMMIT`, `ROLLBACK` and `SAVEPOINT` there and the version rolls back whole. The alternative, a lexical check, has to parse function bodies and procedural blocks to be right. At a version that is already applied the applier writes the policies and the grants again, so a role that was made since gets them.
  - A participant with no schema gets its role, and a provider of `events` its maintenance role as well, in one role transaction that notifies the version channel, as decision 8 asks of each. The registry holds the derived name first, at version 0, so that a purge finds the roles.
  - Each row is expanded on its own. A row whose declaration, name or migration is refused stays PENDING, the log names the row, its plugin and the reason, and the leader and every other row go on. Only the loss of the leader's session ends the pass; a row that takes longer than its share of the start of `durable` is left to the leader's loop, and takes none of the time of the rows behind it (the note on the review of the second wave, below). The alternative, the first error failing `durable`, lets one optional row stop boot, since `durable` is a required key.
  - The schema `durable` is on no branch that a release used, so its version 1 is edited in place. Both tables hold a state, `active`, `detached` or `purged`, in place of the flag (ADR-042 decision 4 rejects a state `purging`), and `durable_schema` holds the catalog digest of decision 21.
  - `durable_namespace` holds what each mounted row declares, also for a kind that no provider reconciles yet: the `kv` and `blob` prefixes and the secret scope by the scope of the row, one row with the prefix of the job kinds by the plugin id, and, for a plugin that injects `events`, its subscriptions and acknowledgements, for which a subscriber declares nothing (decision 12). Rows of several plugins under one artifact share its scope, and so one record of each kind, which names the plugin that needed it first. The alternative, a record for each plugin, splits a prefix that they share. The tenant is `default` until S4b (decision 32), and each create carries its handle.
  - After a restoration the scopes that the candidate brought are recorded detached, their namespaces as well as their schema (decision 28).
  - `aiops-test/durable-toy` is the stateful toy row: a schema, a `kv` prefix, one insert and one read, with `sql` as its need, so that it runs on a role with no `durable` row. Decision 9 gives the same row a toy kind that it declares in a `When`. The namespace kinds are a closed set, each bound to a key that the registrant provides, so that half is a second row, `aiops-test/kv-test`, which provides `kv` in the test release.
- **2026-12-22: how `durable` leads, settles and purges (decisions 3, 8, 9, 26 and 28; ADR-042).** Decided under the owner's delegation of 2026-12-05.
  - **A process that finds the lock held stands by.** Its row is ACTIVE, and `durable` is withheld through `Available` (`durablePurge` was too until the strict round, whose note of 2026-12-24 closes this record), so a second worker boots and serves the rows whose schemas are applied, although `durable` is a required key: the audit of boot asks for an ACTIVE provider. It tries the lock again every 5 s. The alternative, a row that fails on `ErrLocked`, stops the boot of each worker but one. A first try that cannot reach the database fails the row until the process has booted, so a boot that requires `durable` stops, as decision 35 asks.
  - **A leader that loses its session leads again by itself.** It withholds its keys, tries again after 1 s, then after twice as long each time, up to 30 s, and reads the registry afresh, since another process may have led. Its consumers mount again with each term and declare their kinds again, so a create is asked for again and must be idempotent, as the definition says. The loop never fails the row: `restart-policy` gives up after five failures, and a database may be away for longer. The context of a term ends with its lease, so no statement of a former leader waits on a dead connection.
  - `durable` joins the consumers of `availabilityRecheck`, which decision 3 lists as `sql-postgres` and `config-refs`: its keys become available, or stop being so, by a fact of its own.
  - **What an outage left is tried again** with the same pauses, with no change of the composition: the expansion of a row whose fault says nothing of the row, and the step that has the registry follow the committed generation. A refusal of a declaration, a name or a migration stands until the composition changes.
  - **The operator reads why a row waits.** `moduleSchemas`, which is bound to `durable` alone, gains `Waits(map[row]reason)`, whole at each call, in the form of `SidecarsRecheck.Reported`. The launcher names the reason among what the PENDING row waits for in the status, and publishes the rows again when a reason changes and until such a row is ACTIVE, since the leader serves it with no commit. `profileContext` gains `Waits()`, from which `reload` takes the detail of the row in its verdict. A standby and a process with no leader name that as the reason. Both join `launch` 0.7, which is not on `main`. Alternatives: a new key for one call; the log alone, which the person who runs `plugin enable` does not see.
  - **Settle.** After an operation that passed or was rolled back, and at the start of each term, a scope that a mounted row has as its plugin id or its artifact is attached, a scope that no row of the composition has is detached, and one that only an unmounted row has stays as it is, except what a restored candidate brought. The rows of an installed artifact that did not compose (`Generation.Uncomposed`) nobody can read, and check 8 admits there rows of its own plugin and of an instantiable first-party one alone (ADR-047 decision 11). So its own scope stays as it is, and so does that of a first-party plugin with neither a schema nor roles, as an instantiable one is: the manifest reader refuses it a schema, and `sqlDriver`, which would give it roles, is bound to no instantiable plugin; every other scope with no row is detached (note of 2026-12-25, decided under the owner's delegation of 2026-12-05). Options: (a) that; (b) no scope is detached meanwhile, which leaves a removed plugin its rights in the database until somebody repairs an artifact that has nothing to do with it; (c) the scope of the artifact alone, which detaches an instantiable plugin whose rows may still be there; (d) a mark for an instantiable plugin in `launch.ModuleInfo`, which would also detach the other first-party plugins with neither a schema nor roles: they have no rights to lose, and it takes a field of a definition. Taken: (a). A purge is refused for every scope meanwhile (ADR-042 decision 3): it cannot be undone, and detaching can. A record is active before the logins hold the roles, a candidate's as well, so the next leader detaches what a process left that ended before the verdict, unless a row of it is composed and off, or its own artifact did not compose: which candidate was undone is known to its process alone, and the scope keeps then what that of a disabled row keeps. Detaching takes the membership in the roles of the plugin from the logins of the site, which is the revoke of decision 28, and keeps the roles, the schema and the data; the next enable grants it again. **What this leaves to the cohorts of S4b:** two workers of one site with different compositions would revoke what the other still uses.
  - **`Purge(ctx, scope, tenant)` returns what it dropped** and ends with its caller, its row or the term. `Durable` loses `Purge`, which any consumer of the open key could call for any scope, against ADR-042 decision 1; `durablePurge` alone serves it. A purge refuses every scope while no committed composition can be read, and the plugin id of `durable` always. `schema` and `roles` are the kinds of what `durable` drops itself.
  - The registry deletes no row. The digest that `durable_schema` holds at version 0 says that a schema was about to be made, so a purge drops one whose version was never recorded, and leaves alone the name of a plugin that has roles alone: `aiops/events-outbox` derives `events_outbox`, the namespace that every provider of `events` shares.
  - The registry follows the version table of a schema, also back. It refused a version lower than its own, so a plugin enabled by an older binary after a purge that was interrupted would have waited for good.
  - `Declare` reads its caller from the view that `ProvideFor` made, not from the context it receives (decision 3).
  - The suite of `durable` composes rows around the provider and holds it to decision 9: O1 to O8, G1 and G2. It runs on the fake, on the leader with the fakes of its needs, and on the leader on PostgreSQL (`TestDurableSuiteOnDSN`).
- **2026-12-22: how a durable swap is checked (decisions 29, 30 and 31).** Decided under the owner's delegation of 2026-12-05.
  - **What is a swap.** A provider of a durable-class key is a row and its plugin. A generation swaps it away when the row is gone, disabled, or runs another plugin; a new config, or a restart in place, is no swap. A provider that goes with no successor counts. The alternative, to check only a generation that names a successor, lets two generations do what one may not: the first disables the old provider, and the second starts the new one on an empty store. A provider row that a layer renames counts as well, although the store stays, since the registration of decision 30 is one per key and provider row. The key is a durable-class one when a definition that the signed manifest serves with `durable: true` lists it, whatever its major.
  - **The registration.** The launcher tells the rows of one plugin apart by the context of the activation that registers, so two rows of one provider, each in a realm of its own, both register. They read one store, so every one of them has to answer true.
  - **Three points.** `Admit` asks with the committed composition and the candidate, and its error ends the operation `rejected` at `admit`. `reload` calls `BeginSwap` after the plan and before the first `reload/operation` of the operation, so a refusal there ends it `rejected` at `apply` with nothing changed. `BeginSwap` arms the registrations before it asks, so a provider that leaves by itself in between has given its last answer too. The disposer of an armed registration asks with the disposer's context. An answer that is false or an error, a panic of `Drained()`, a missing registration and no answer at all are all "not true". Each ask has 5 s, as the read-only request of the socket: `reload` has one worker, and a store that does not answer held every later operation.
  - **`end` takes `applied`.** The loader waits for the disposal of a provider only where another row takes its key, so for a provider with no successor `end` has to wait for the last answer itself; after a batch that the loader refused no disposer runs, and `end` must not wait. `end(applied bool)` says which it is. The alternative, a second call to disarm, is one that a caller can forget.
  - **The refusal** names `Drained()` of the definition, the row and its plugin, and says that `--accept-loss <definition>` is unavailable until an audit provider exists (S5; decision 31). No command parses the flag at S3.
  - **A false answer in the disposer** fails the apply. `reload` publishes the generation as failed and restores the running one at once, before it settles or judges the candidate: the time to settle is time in which consumers write to the new store. As no row has settled, the inverse plan restarts every row of its closure that was ACTIVE before, whatever its state then, so a row that fails against the new provider in that moment cannot make the rollback fail. The result holds `ErrNotDrained` and not `ErrVerdict`, since nothing was judged.
  - **What the restore can leave behind.** The loader starts the new provider, and its consumers, in the apply that disposes the old one. When a generation that swapped a durable provider is rolled back, for this reason or for a failed verdict, writes that its consumers made meanwhile are in the new provider's store. For `events` nothing is lost, as both providers write one outbox. For `kv`, `jobs` and `blob` the rollback asks the new provider's `Drained()` as well, before and while it is disposed, and names an answer that is not true in the result, so the operator learns of the rows; it restores the running generation in any case. The procedure of decision 30, which stops intake first, avoids the case.
  - `reload` rises to 0.3, suite 2: `ErrNotDrained`, which is the value of `launch` so that one test matches it everywhere, with the wire cause `not-drained`, and `Reload.Drained`, by which `profile render` asks a running process (decision 30), over the socket then and over the route of `plugin-manager` since S6A-10. `compatibleFrom` stays 0.1.

- **2026-12-22: the suite of `sql` on the real pair, and the end of a lease (decisions 7, 8, 9, 37 and 54).** Decided under the owner's delegation of 2026-12-05.
  - `TestConformance` of `sql-postgres` and of `sql-platform` mounts both rows on PostgreSQL, each row on its own logins, with `sqlfake` in the place of the `durable` leader alone. It fails without `AIOPS_TEST_DSN`, by name, so `plugin check`, `dist build` and `plugingen -write` attest the two rows only with a test store (decision 37). It ran on the in-memory fake before, and its attestation said nothing of the rows. The mount is `internal/sqlsite`, 200 lines provisional. A plugin imports no other plugin, so the import check admits that one package in the tests of those two plugins and in no other code. Alternatives: each row tested beside a fake of the other, where nothing proves that the two agree on roles and schemas; the suite under `cmd/aiopsctl`, where step 5 of `plugin check` does not find it.
  - The transactions of `platformSql` hold a lease on the row and on their consumer, and both arbitrate the commit, as decision 25 asks of `sql`. Those of `migrationSql` do the same since the note on what the sql keys wait for, below.
  - The suite has one case for each negative of decision 8, and each runs on the pair and on the fake over PostgreSQL. A case that PostgreSQL must refuse sends its statements past every check of the project and wants SQLSTATE 42501. The `kernel-db` case stops the site's database, not the server that other tests share: it refuses new connections and ends the open ones. `sql-postgres` keeps the last version that the database gave when a read gets no answer from it, and withholds its keys when the database says that a role, a schema or a table is missing, so an outage unloads no consumer (decision 8). The case asks for the check of both keys during the outage as well.
  - The in-memory mode of the fake stays until the embedded engine of group 5. It runs the cases that need no database through `RunInMemory`, which records no suite.
  - The fake follows the rows: `Fake.Version` holds back `sql` and `sqlDriver` below a declared version, a commit is refused once the caller has begun to unload, `As` gives back role and `search_path` and poisons a transaction that it cannot give back, and a participant enters the transaction of another fake on the same database.
  - `sql.Lease` gains `Done`, closed when the lease ends: by `Release`, with its context, with the unload of its provider or its holder, or with the loss of its session. The provider asks the session for a sign of life every 5 s and waits 5 s for it, and each guarded transaction asks too. `Release` of an ended lease answers `kernel.ErrInactive`. `sql` 0.1 is not on `main`, so the method joins it. Alternatives: a callback, which runs code of the leader on a goroutine of the provider; the loss found by the next guarded call alone, which leaves an idle leader in place for good.
  - `sql-platform` takes the lock on a connection of its own, never one of its pool, and shares `driver.Lease` with the fake. No context of a call reaches that connection: pgx closes a connection whose query is cancelled, and the end of one registry call would have ended the leadership. The session gives its locks back before it closes: PostgreSQL frees those of a closed connection when its backend exits, which no close waits for, and a leader that starts then would find the lock held. The end of the session does not cut a call short that is on the connection, for the same reason. The lease has ended for its holder at once, and `Release` returns when that call has, after 5 s at most, and the lock is free.
  - `Mint` refuses the empty tenant id with `tenants.ErrNoTenant` (decision 7). Its handle equals the zero handle, which means no handle.
  - The provisional cap of `sdk/def/sql/v0/driver` rises from 1,800 to 2,000 lines, for the lease beside the connection of a listener and the appliers of the same day. That of `sdk/def/sql/v0/conformance` rises from 1,500 to 1,700 lines (1,600 used), for the cases of a lease that ends under use, a backfill, two plugins with tables of one name and a participant that leaves with its provider.
- **2026-12-22: what the sql keys wait for, and an outage of the database (decisions 8, 12, 20, 21, 23, 25 and 43).** Decided under the owner's delegation of 2026-12-05.
  - `sql-postgres` answers the availability of its keys from the database alone. `sql` waits for the caller's schema at its declared version. `sqlDriver` waits for the plugin role, for the maintenance role of a participant with a namespace of its own, both with the membership of the runtime login, for its schema when it declares one, and for each definition-owned namespace: the version table, read under the plugin role, the usage of the schema by both roles and a function that the plugin role may call. The leader gives and takes the grants of a provider in one transaction, so these stand for the rest of them. The manifest entry names the namespace and its version, so the row imports no domain definition. The alternative, the list of the rights in the entry, repeats what the digest already fixes.
  - A participant with no schema of its own runs with `pg_catalog` alone on its `search_path`. Its derived name is a schema that does not exist, and a table without a schema in its SQL must reach no table of another plugin.
  - **An outage.** A read that gets no answer leaves the last one in place. The kernel takes an availability check that passes the load deadline for a refusal, and a refusal unloads the consumer, so a check of a plugin that has an answer on record waits 500 ms for a new one, and not at all once the log says that the database gives none. A first read waits 5 s, since its consumer is PENDING either way. A question without an answer is asked again after 1 s, and then at growing pauses of up to 30 s, and the row asks for the check when a consumer was told something else. The reads have a small pool of their own, so callers that hold every connection delay none. Alternatives: the last answer without a new read, which leaves a consumer PENDING for good after one failed read while the listener stays connected; a check that waits for the database, which unloads every consumer when it hangs.
  - **The name of the database.** A call that gets no connection, or loses the one it had, fails with an error that starts with `kernel-db:`, in both rows, and `sql-postgres` logs the start and the end of an outage once each. At boot the log line and the error of `durable` name the database beside the required-set audit, which lists the rows. The alternative, a reason that a provider hands to the audit through `availabilityRecheck`, changes a definition of the launcher for one line of text.
  - **The catalog** (decisions 20 and 43). `driver.CheckCatalog` compares the operations with the tables, the columns and the unique indexes of the schema. `durable`, for its own schema too, and `sqlfake` run it in the transaction that leaves the schema at the declared version, so a refusal rolls that version back and the row waits with the reason in the log. An upsert needs a unique index on exactly its conflict target, neither partial nor deferrable, as PostgreSQL takes no other. `sql-postgres` runs it again before it serves a view, once for each version of a schema, since the schema on a site may be newer than the binary, and `sql-platform` at the first operation of a caller. Each keeps the plan, which was compiled for every transaction before. The alternative, the check of the leader alone, does not see a binary N-1 whose operations schema N no longer runs.
  - **A role that was dropped and made again.** A session that has a role set keeps the old one, so the pool of a participant that was purged and installed again failed for good. A notification on the version channel resets the pool of the role that it names, and a new `LISTEN` resets all of them, as PostgreSQL replays nothing.
  - **No tenant.** The tenant policy compares with `NULLIF(current_setting('aiops.tenant', true), '')`. A transaction with no handle has the empty setting, and a row with an empty `tenant_id` was visible to it and could be written by it.
  - The transactions of `migrationSql` hold a lease on their consumer, arbitrate the commit and roll back on a context of their own, as those of the other keys do (decision 25). `durable` can unload in the middle of one, and no commit is admitted after that. The fake does the same, and the suite asks both.
  - The two rows take the derivation of names from `driver` and hold no copy.
  - The four process cells of "`kernel-db` unreachable" and `TestKernelDBOutage` run the built binary on a real PostgreSQL behind a relay that the test closes. They need `AIOPS_TEST_DSN` and fail without it. `aiops-test/sql-probe` owns a schema and reports its calls. This replaces the proof in process, whose source of versions was a constant.
- **2026-12-22: the definition of `events` and its outbox (decisions 8, 12, 29 and 30).** Decided under the owner's delegation of 2026-12-05.
  - `events.Outbox` is version 1 of the definition-owned namespace: the SQL of its tables and functions, and the rights of the writer role and of the two roles of a provider. The write functions `emit`, `subscribe`, `ack` and `purge` are `SECURITY DEFINER`, take the tenant from the setting of the transaction and refuse or find nothing without one; `register` is one too and concerns no tenant. `missing`, `due`, `drained` and `sweep` run with the rights and the policy of the maintenance role that calls them.
  - `seq` comes from a counter row per tenant that `emit` locks until the writing transaction ends, so seq order is commit order within a tenant (`03:592`, A10). It serialises the commits of one tenant that emit; the measurement of ADR-045 is where that cost shows.
  - A subscription is a row per tenant, scope and topic, made when the tenant first has an event of the topic. **A subscriber is known apart from any tenant**, as a row of scope and topic in `subscriber`, which `register` writes before `Subscribe` returns. `missing`, `drained` and `sweep` read it: an event of a topic waits for each subscriber of the topic, live or not, whether its tenant has the subscription yet or not. Without it a subscriber was known in the tenants alone that it had an event of, so the first event of another tenant that came while it was away left with the sweep, undelivered, and `Drained()` was true with that event held, always so from the disposer, when the live subscribers have gone. `subscriber` holds no row of a tenant, so it is a platform table, which `durable.Namespace` names in `PlatformTables` as a schema entry does. Its rows are reached by the functions, and by the relay to read. Alternatives: a subscription row in every tenant at `Subscribe`, which needs the list of the tenants, not there before S4b, and misses a later one; the live subscribers as arguments, which was the defect.
  - **A purge of a scope in one tenant leaves the registration of a live subscriber.** `purge` takes the topics that the scope has a live subscriber for, which the provider knows, and ends the registration for the others alone. The delete of a tenant purges the scopes of plugins that stay mounted for the other tenants (`00` 5.6), and a registration that ended there lost every event of a tenant with no subscription yet, until the plugin subscribed again. A scope with no live subscriber waits on in the tenants where it still has a subscription, and in no other, as a plugin that is removed and purged needs. Alternatives: a registration that ends with every purge, which was the defect; one that stays until the last tenant is purged, which has the purged tenant's next event wait for the scope again, and `Drained()` false for good.
  - A provider knows the subscribers of its own process. A purge that another process runs can end the registration of one that is live here, so the relay registers its live subscribers again in each pass, under a lease on each, and the retention of the sweep covers the time between. **What this leaves to the delete of a tenant (S4b):** a plugin that is disabled at that time has no live subscriber, so in a tenant that is new to it, it starts at the oldest event still held when it is back, and an event that the retention took meanwhile is lost. And a live scope gets a subscription again in the purged tenant while the outbox holds an event of the topic there, which it then receives once more, so that step removes the tenant's events from the outbox too, before it purges the scopes.
  - `subscribe` makes a subscription only while the scope is registered, and locks that row, so that it orders with a purge. It answers NULL otherwise, and the relay passes over it. A pass that had read `missing` before a purge brought the subscription of the purged scope back, and `Drained()` then stayed false. The writer role holds `UPDATE` on `subscriber` for that lock alone.
  - A new subscriber starts at the oldest event that the outbox still holds. The alternative, to start at the present, loses an event that an api process emitted before the worker first subscribed.
  - An event of a topic that nobody subscribes to does not count against `Drained()` and leaves with the sweep. The subscription of a plugin that was removed and not purged counts, so a swap away from the provider needs the purge first.
  - The purge of a scope in a tenant drops its subscriptions and acknowledgements and no event that the scope emitted, which other subscribers may still wait for.
  - The view keeps `EmitTx`, `Subscribe` and `Drained`. `Ack`, `Sweep` and `Leader` leave it before any release: no text asks for them, and `Ack` let any holder of `events` settle the delivery of another plugin. A nil return of the handler acknowledges the event for that subscription. A second live subscription of one scope to one topic is refused, as the row is keyed by both.
  - An acknowledgement of an event that a sweep takes at that moment is false, as any repeated one, and no foreign key error.
  - The suite holds the cases O1 to O15 and runs on the fake, and on PostgreSQL on a test provider that adds only a polling relay to `events.Outbox`. `aiops-test/events-test` does not run it, an exception to `07`: it keeps an outbox in memory for one activation, registers no `Drained()` and declares no reconciler. `aiops-test/events-poll` takes its place in group 3. `aiops/events-outbox` runs it on the row itself (the note on that row below).
- **2026-12-22: where the suites ask `Drained()`, and what they hold `kv` and `jobs` to (decisions 10, 11 and 30).** Decided under the owner's delegation of 2026-12-05.
  - The suites of `kv`, `jobs` and `events` take the answer of `Drained()` from the disposer of its registration, where the launcher asks it. `Registration` of the `launch` fake records it. They asked from an effect of their own that they added after the provider's `Apply`, while everything that the provider had opened was still open, so a provider that registers first and opens its store later passed, and could not be swapped away in a process.
  - A TTL of `kv` counts from the call, also in `SetTx`. `kv-postgres` counted it from `now()`, the start of the caller's transaction, so a handler that worked for longer than the TTL lost its entry at the commit. The fake and `aiops-test/kv-test` counted it from the commit, so a consumer saw an entry there that the real provider had expired. Case O12 holds a provider to both sides. `SetTx` and `DeleteTx` end with the deadline of the caller's transaction.
  - The suite of `jobs` lets a minute pass with two processes alive before it ends the leader, and so refuses a schedule that each process runs. It holds a provider to the order by `RunAt` within a priority and to a backoff that grows.
- **2026-12-22: the leader makes the outbox, and a file reaches a partition (decisions 8, 9, 12, 23, 27, 28, 43 and 54).** Decided under the owner's delegation of 2026-12-05.
  - `driver.ApplyNamespace` runs the three steps of decision 12, one migration transaction for each version, and `durable` and `sqlfake` share it. The last step runs whenever the migration owner can enter the writer role: after the versions, after a refusal, and at the start of the next run when the process ended in between. The functions of a version hold `CREATE OR REPLACE FUNCTION` alone, which the applier checks before it makes anything, since the writer role could own a table that no policy binds.
  - The leader runs the SQL that its own binary holds, never the copy of a provider, and refuses a declaration whose name, version or digest differs, with nothing made for it. Alternative: to run what the provider declares, which lets a plugin put SQL of its own in a namespace that others share.
  - The registry gains `durable_owned`, a platform table with one row for each provider and definition: `active` while the provider holds its rights, `detached` once they are revoked. The schema `durable` is still at version 1, which no release has. The record comes before the rights, so a crash leaves none that the next leader does not know. Alternative: to read the providers from the grants in the catalog, which says nothing of a provider that lost them and has a purge to come.
  - **When a provider loses its rights.** After the commit, or the restoration, of an operation the leader revokes those of every provider with no row in the committed composition, but for one whose own installed artifact did not compose, as the note on Settle says. A row that is disabled or of another role is in it (`Generation.Unmounted`) and keeps them: disable keeps, and `durable` runs on the worker role alone while a provider runs on the api role too. A restored candidate loses them with the rest that decision 28 detaches; its roles stay until a purge. A revoke that fails leaves the record `active`, and the leader tries it again, as the note on how `durable` leads says.
  - The policy of a maintenance role has the name of that role, in place of `aiops_maintenance_all`, on the tables of every schema. A swap has two providers on the outbox at once, and a policy name is unique for a table. A new version of a namespace puts the policy of each provider on the tables that it adds. Alternative: one policy for a list of roles, which each mount and each revoke alters.
  - `GrantNamespace` adds and never takes, so that a leader of binary N-1 leaves what binary N granted (decision 21). A policy is made and dropped under a lock on its table, which the relay and the callers of another provider hold in turn, so the two can wait for each other. The transaction that PostgreSQL ends for it runs again, five times at most.
  - `sqlfake.SchemaRequest` takes the namespaces of the definitions that a plugin provides, in `Owned`. A plugin with no schema of its own gets the search path `pg_catalog`, so its statements name the namespace.
  - **A file reaches a partition** (decision 27). A table that was attached as a partition keeps the policies, the grants and `FORCE` that it had, and the applier passed over it when it lifted `FORCE`, so a later foreign key on its parent, or an update of the partition, was refused. The applier lifts `FORCE` from it too and sets it again under whatever name the file leaves it.
  - **What can hide a refusal** (decision 27; it adds to the note on a backfill of the same day). A file that holds a statement on rows starts with `FORCE` lifted, since a block may catch the refusal of PostgreSQL. So may a function, which a column default, a check or an index can call: one that answers -1 on any error filled a new column with -1 for every row, in silence. A file now starts with `FORCE` lifted also when it names a function or a procedure, or when the schema holds one. Every other file has nothing of its schema that can catch an error, and no file of a plugin names an object outside it (the lint of `plugin check`), so the refusal reaches the applier. The cost is the lock on each table for every version of a schema with functions. Alternatives: to record the limit alone, which leaves values that nobody sees are wrong; the words `default` and `using` in the list, which misses a check, an index and a generated column.
  - The provisional cap of `sdk/def/sql/v0/driver` rises from 2,000 to 2,500 lines, for the applier of a namespace and the check of a catalog against the applied schema. `sdk/testkit/sqlfake` stays under its 300.
- **2026-12-22: `jobs-queue` on River (decisions 8, 11, 22, 24, 27, 29, 30, 35, 53 and 54).** Decided under the owner's delegation of 2026-12-05.
  - **The queue name.** River's names of queues are letters and digits with single `_`, `-` or `|` between them. `<cohort>.<class>` stays the logical name, and the queue in River is `<cohort>_<class>`, `stable_ingest` for one. A cohort is kebab-case and a class one word, so `_` stands once and the name can be read back. Alternatives: `-`, which a cohort holds too; `|`, which River takes by an accident of its pattern.
  - **The schema** is version 8 of River's line `main`, a transaction for each version. With the last one the provider's migrator adds two columns to `river_job`, `tenant_id` and `scope`, which the database derives from the metadata of the row, and an index on the unique key of the jobs that are not final, and grants the one role the fixed grants of ADR-045 (and since 2026-12-24 a third, `inserted_by`, and the trigger of `CancelTx`; the notes that close this record). A row without either of the two is refused. River merges the metadata and never replaces it, so the two stay. Alternatives: a default from the setting of the transaction, as the probes had, which the runs of a schedule cannot use, since River's leader inserts them on a connection of its own; a query for the column at each delivery.
  - **Kinds.** River reads its table of workers without a lock while a client runs, so the client is made with the kind of every linked module and of every job in the store, and `FetchOnlyKnownKinds` covers the rest. A job whose plugin is not linked waited a minute at a time until its purge; since 2026-12-24 no process takes it. The `scope` of a job is the plugin id, since job kinds stay the plugin's (decision 26).
  - **A job with no handler here** (until 2026-12-24; the closing note of 2026-12-24 on jobs that a process cannot run replaces the rounds). River takes the kinds of a client once, so a process without the handler fetches such a job and has to give it back. With a fixed snooze the same process took each job again, for more than 30 s, before the one with the handler looked. It now gives the jobs back at once for 1.2 s of every 3.6 s, longer than River's poll of a second, and withholds them for the rest, at most half of what it can fetch; so another process finds them, and many jobs of a disabled plugin at a high priority hold up nobody. Each round writes every such job twice, so the pause grows with the age of the job, to a tenth of it and 30 s at most; that is also how long such a job may wait once its plugin is back. Alternatives: the fixed snooze; one client for each set of handlers, which restarts the leadership whenever a plugin comes or goes.
  - **Two rows of River changed by statements of the provider.** River has no call to move a job that waits, so `Snooze` updates `scheduled_at` and the state under the jobs role. River's leader looks for due jobs every 5 s; a job that is due within that time is stored as `available` with its `scheduled_at`, through River's insert hook, as River does itself for a short snooze, and no fetch takes it early. `Cancel` is River's.
  - **An attempt that a restart cuts short** ends as a snooze and is not counted. The end of the row's context stops the client: it fetches no more, gives the handlers `softStop` (3 s), then ends their contexts and writes their results, for which the unload waits 4 s more, together below the drain deadline of 10 s. The kernel runs no disposer before that, so no run of a schedule follows the last `Drained()`. While the database is away River goes on trying to write a result for up to a minute; the unload leaves it to that and logs it. River starts the queues of a client one after the other, the first run jobs by then, and a start that fails waits for their results with no such bound. So the client starts with the queue of the cancellations alone since 2026-12-24, and the row adds the others to it, each again after a second where that fails. Before, an unload passed the drain deadline in 3 of over 100 runs with an outage on a loaded host, and `TestJobsQueueUnloadsAsItsClientStartsOnDSN` holds it. River adds and removes a queue under the lock that its stop holds until the results are written. So the end of the row stops the client only once a queue that joins it is in or given up, or after half a second, when that queue has the lock and waits for the database; none joins after the end (`TestAClientIsNotStoppedAsAQueueJoinsIt`). Alternative: to add the queues on a goroutine that the unload does not wait for, which no plugin may start (`07` section 3.5). A job whose result was not written stays `running`, as those of a process that is killed do, until it is given back.
  - **The jobs of a process that is gone go on within about a minute and a half.** River's rescuer knows only the age of an attempt, and `rescueAfter`, an hour more than `jobTimeout` by default, has to be longer than the longest one, so a killed worker held each job that it ran for 75 minutes. Each client now writes a sign of life every 10 s, to `client_beat`, a table that the migrator makes beside River's. Every client looks at the signs of those with a running job, and moves the start of the attempts of one whose sign has not changed for a minute back by `rescueAfter`, so River's rescuer, which looks every 30 s, gives them back by its own rules. That attempt counts, since nobody knows what it did, so a job at its last attempt ends discarded. A client judges by its own clock and only what it saw itself without a gap, so an outage of the database, in which nobody gives a sign, rescues nothing. A process that stands still for over a minute and goes on runs a job beside the one that took it, which at least once allows. `TestKilledWorkerOnDSN` kills a process with SIGKILL. Alternatives: a shorter `rescueAfter`, which ends below the time that an attempt may take; an advisory lock for each client, which a lost connection gives up while the process lives; the leader alone as the judge, which begins to look anew with each election.
  - **Config.** `ratePerMinute` -1, the default, sets no bucket, and 0 starts nothing, as `03:394` says of a bucket of zero; a config field cannot tell an absent value from 0. `workers` 10 for each queue class. `jobTimeout` is 15 minutes, a value that no text fixes: River's minute is too short for `investigate`. The three retentions are River's defaults.
  - **The bucket** holds up to a minute's tokens and refills all the time. An advisory lock for each tenant and kind makes the processes of a site take turns; it is held on the pool of the provider while `kv` works on that of its own row, so no transaction waits for a second connection of its pool. A provider that dies between the write in `kv` and the end of the lock loses one token. The alternative, `SetTx` in one transaction with the lock, holds a connection while `Get` asks the same pool for another, and with few connections and many jobs both wait for good.
  - **River's reindexer is off.** It needs the ownership of the indexes, which the jobs role must not have (ADR-045). `REINDEX`, like `VACUUM`, is the operator's.
  - **The role.** The row runs on every role and reads the `role` flag through `cmdline`: `worker` and `all` work jobs, `edge` and `api` only insert (`03:553`; A19). `cmdline` joins its needs.
  - **A schedule** has no state in the database: River's leader makes the run of each minute, unique in that minute, so a hand-over makes none twice, and one that falls in it is not made up for. Nor is one at whose start the database does not answer the leader, however short the outage is and though the same process leads on.
  - `kv` and `jobs` are in `requiredKeys` and in `aiops-base`, and `jobs` is in the `infrastructure` of `restart-policy` (decision 35).
  - **The suite** runs its obligations in parallel, since a provider on the wall clock mostly waits, and gives a provider over PostgreSQL consumers with typed writes, `platformSql` and a second process. `TestConformance` runs on the row with the fakes of the other definitions, and `TestJobsQueueSuiteOnDSN` beside the real rows, on pools of four connections. Without `AIOPS_TEST_DSN` the first fails and names the variable. It takes about two minutes, for the backoff, the schedules and the hand-over, and so do `plugin check`, `dist build` and `plugingen` of the row.
  - The cap of `plugins/jobs-queue` is the 2,500 lines of decision 54. That of `plugins/jobs-river` goes: only the S0 probes are left there.
- **2026-12-22: `events-outbox` on the outbox of the definition (decisions 8, 9, 11, 12, 29, 30, 34, 35, 40, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **The relay** makes a pass when the doorbell rings, when a subscriber comes, when a delivery ends, and after a second at the latest (`03:409`). A pass holds each live subscriber of its process by a lease while it registers them again, in one statement and in sorted order, so that a purge by another process ends no registration for good and none of a subscriber that left comes back. It then makes the subscriptions that are missing, passes over a NULL, and enqueues a job for the head of each subscription with a live subscriber here. A process with no subscriber makes no pass. After each pass the relay rests for as long as the pass took, so that emits that never stop cost it half of its time at most. A tenant that fails is left alone for 10 s and holds up no other.
  - **A purge** passes the topics that the scope has a live subscriber for, each held by a lease until the purge has ended.
  - **A job for each event and subscription**, whose unique key and arguments name both, and the time at which the job was made; none names a scope. The transaction that acknowledges an event enqueues the job of the next one, so the events of a subscription come one after the other in `seq` order, and one that fails holds up its own subscription in its own tenant alone. A job has 25 attempts, and one that is discarded is made again within a minute.
  - **An attempt goes on to the events behind its own**, for up to 5 s. A client of River looks for jobs every 100 ms at most, and announces an insert no more often, so with one job after the other a subscription of one tenant did not keep up with the 100 events a second of decision 40: 1,000 events were not through 30 s after the last. The job of an event that an attempt goes on to is enqueued to start a minute later and is cancelled once the event is acknowledged. So each event has its job. That job names the one whose attempt goes on to the event, and a process that fetches it, since its relay brought it forward or since the minute is over, asks `jobs` whether that attempt still runs and leaves the job alone for 5 s more while it does. So no other process takes the event meanwhile, however long its handler runs, and one does if this one dies, once `jobs-queue` gives the first job back. The claim was the minute alone before: with the subscriber on two processes, the second one delivered the event beside the first at its first look, or when the minute was over. An event that fails there waits a second for the first attempt of its own job. So does a job that meets the attempt which enqueued it, still at its end: a wait of the whole minute there held up the subscription, whose next event has no second job. `TestEventsOutboxKeepsUpOnDSN` holds the row to the rate. Alternatives: one job for each attempt and a shorter interval in `jobs-queue`, where an insert that River does not announce still waits a second for the next poll; one job for many events, which has no job for each `(event_id, subscriber)` of `03:121`; many jobs of one subscription at once, which breaks the order. What this leaves: the token bucket of decision 11 counts attempts, so an attempt of 5 s takes one token.
  - **A subscriber that is not here** (the rounds are those of the job since 2026-12-24, by the closing note of 2026-12-24 on jobs that a process cannot run). A process without the subscriber gives the job back at once for 1.2 s, longer than another process takes to look for jobs, and then keeps it back for 2.4 s, or for up to 30 s when the job is old, as `jobs-queue` does with a job that has no handler. So the process that has the subscriber finds it within a round or two. A random wait that grew with the age left the job to whichever process looked first after it: in 5 of 18 runs of `TestEventsOutboxTwoProcessesOnDSN` nothing was delivered within 30 s. For the same reason each client of `jobs-queue` looks for jobs at a pace of its own, between half a second and a second: of two with one pace, the one that looks just behind the other never finds a job that the first gives back. With both, 100 of 100 runs passed. The first time that a live subscriber has an event due, the relay brings the job forward with `Snooze`: one that comes back gets its events now, not after the backoff that its failures before had earned.
  - **The sweep** runs once a minute in each process and keeps an event for `retain`, 5 minutes by default and 30 s at least, since a registration that a purge elsewhere ended is made again within that time.
  - A handler gets a context that ends with the unload of its subscriber, and a panic of it is a failed delivery that ends no goroutine of the provider. An attempt that the unload of the subscriber cuts short is not counted.
  - **What a killed process leaves** (for a clean stop, see the note of 2026-12-24 on the strict round). The job that it was running stays `running` until `jobs-queue` gives it back, and holds its unique key, so the subscription of that one event waits as long, about a minute and a half. The note on `jobs-queue` says the same of every job. A restart in place does not meet it.
  - **Work that holds a subscriber ends 3 s after that begins to unload.** The relay registers the live subscribers under a lease on each, and so do the purge of a scope and the attempt that writes how a delivery went. A database that did not answer kept those leases past the drain deadline, the kernel took the subscriber for leaked and the process was replaced, though decision 8 has an outage fail calls and nothing else. A purge that ends so is an error and can be repeated. `aiops-test/events-poll` does the same. Alternative: a fixed bound on each of the statements, which an unload that begins late still waits for whole.
  - `events` is in `requiredKeys` and in the `infrastructure` of `restart-policy`, and the row in `aiops-base` on the edge, api and worker roles (`03:552`). The jobs run on the worker role alone, so a plugin that subscribes has to run there.
  - `TestConformance` runs on the row over PostgreSQL with the fakes of the other definitions, the callers under a role of their own, and fails without `AIOPS_TEST_DSN`. `TestEventsOutboxSuiteOnDSN` runs the suite beside the real rows of `sql`, `jobs`, `kv` and `durable`. The cap of 1,600 lines covers the row and `internal/core`.
- **2026-12-22: the second provider of `events`, the load row, and the swap in one process (decisions 12, 28, 29, 30, 42 and 43).** Decided under the owner's delegation of 2026-12-05.
  - `aiops-test/events-poll` is on the outbox of the definition and imports nothing of `aiops/events-outbox`. It has no job and no doorbell: every 200 ms it registers its live subscribers again, makes the subscriptions that are missing, and gives the head of each due subscription to one of eight workers, which call the handler under a lease on the subscriber and the minted handle of the tenant, acknowledge, and go on to the next event for a second. A failure, or a panic, waits by itself in memory, from 200 ms to 10 s. The sweep and its `retain` are those of `events-outbox`, since the outbox is the same.
  - **Its ceilings, which a test provider may have.** Eight handlers that never return hold up the others in that process. Two processes with a live subscriber of one scope each deliver an event, which at least once allows. Alternatives: a claim in the outbox, a change of the definition's SQL that `events-outbox` has no use for; an advisory lock for the time of a handler, which holds a connection for as long.
  - It passes the suite of `events` on PostgreSQL in its own `TestConformance`, `Drained()` included, and is in the allowed set of `events` in the test distribution and the test release alone.
  - `aiops-test/load` runs its operations one after the other, each a row of its own, an event, a job and a `kv` entry in one transaction, so the order of the ids is the order of the commits. Its volatile `pause` names the keys that it stops to write to. `aiops-test/events-subscriber` writes a row for each delivery; its volatile `paused` makes the handler refuse.
  - **A subscriber that resumes after a pause** gets its events at the next attempt of the job of `events-outbox`: 1 s, 17 s and 98 s after the first refusal, by the backoff of River. The procedure waits for it. A subscriber row that restarts gets them at once.
  - **The live enable.** Check 8 refuses a composition in which every provider of a bound key is disabled, so on a site with no provider of `events` the patch adds the row of `events-poll`, enabled, and does not enable one that was there disabled. The toy row is one that was there. A swap has the row of the new provider there, disabled, since the old one is enabled.
  - A write between the check and the quiesce is made by a plugin of the test that listens on `reload/operation`, which `reload` emits after the check with the old provider ACTIVE and before the batch.
- **2026-12-22: how a `secret:` reference finds its row, waits and fails (decision 38).** Decided under the owner's delegation of 2026-12-05.
  - `configrefs` 0.2 (`compatibleFrom` 0.1, suite 2) adds `configRefsResolvers`, `PC`: `Register(c, scheme, resolve)`, an effect of the fiber of `c`, for the scheme `secret` alone and one resolver at a time. `configrefs.Registry` is the table behind it, which the provider and the fake share as those of `commands` share `commands.Table`. A resolver is called under a lease of its fiber, and its context ends with the unload of that fiber. Neither its error nor a panic of it brings a value out.
  - **The row travels in the reference.** Decision 38 has `config-refs` read the entry and the origin in a `ProvideFor` view of `configRefsReady`. That view is not where a value is resolved: a listener of `internal/config` gets a context and a config, no row calls `Of` on the key, and an update in place resolves with no availability check. The launcher therefore puts the row's entry and origin into each `secret` reference (`launch.Ref`), once, when it composes, so the loader and the dry run get the same tree. The two values are still the launcher's own and opaque, and no scope string crosses. The entry of a row of a locked remote plugin is that of `aiops/remote`, whose fibers run it, and the origin is that of the row at the top of its groups, which the loader writes into `OriginScope`. Alternatives: a match by context, which the check and the activation do not share; a value resolved in the availability check, which puts a network call there and still needs the row.
  - **The wait is an intercept.** The launcher gives a row whose reference waits the intercept `configRefsReady: {secret: true}`, and `config-refs` withholds the key from such a row until a resolver is registered. It replaces what a layer wrote for that key on a row with a `secret:` reference. A row with no `secret:` reference never waits, so the `file:` references of `sql-postgres` and `kek-local-file` cannot wait for `secrets`. The status names "the resolver of `secret`" among what a waiting row waits for while no row that needs the registry is ACTIVE.
  - A resolver counts from its registration, not from the ACTIVE state of its row: the kernel tells a provider nothing at that moment. So the row of the resolver registers at the end of its `Apply`. A row that resolves in the moment in which that row unloads fails once, for the lack of a resolver, and `restart-policy` retries it. The end of a resolver asks for no check: a row that holds its secrets runs on through a restart of `secrets`, and one that mounts meanwhile waits.
  - The launcher reads the rule from the static graph, in which a group is a need of the rows it holds. The cycle is written from the row of the resolver: "cycle: secrets needs sql-postgres, which the reference would wait for", with each step of a longer way. A row that declares a schema, or provides a definition with a namespace of its own, also waits for the leader, the row that needs `moduleSchemas`, and the leader for what it needs. No key says so, since `sql-postgres` withholds its keys from the row, so the launcher adds that step: "kv gets its schema from durable". Without it such a site started for as long as every schema was made, and stopped for good, with no cycle named, on a fresh database and at the first upgrade with a new version. So the DSNs of `sql-platform` cannot be secrets that a resolver keeps in the database.
  - **A generation that changes the verdict of a row it does not change.** One that first composes a resolver updates the rows that were refused for the lack of one, and admission does not ask the dry run about them, since no resolver is ACTIVE before the apply; the verdict of the generation judges them as rows that it changed. A row that such a generation itself creates, enables or changes is checked, and so refused, as decision 38 says: the resolver is composed first. One that takes the resolver away, or makes a row a need of it, is rejected at admission and names the row, whose reference would no longer resolve. Alternatives: to leave the refused rows FAILED until a restart, against "boots or admits"; to let a generation that removes the resolver pass, which leaves rows that cannot load again.
- **2026-12-22: the object store of the test jobs (decisions 36, 37, 52, 53, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - The image is `chrislusf/seaweedfs:4.57`, pinned by the digest of its `linux/amd64` manifest, as the PostgreSQL image is, so that the save and load of the exits compares the same two IDs. The register entry `seaweedfs` and its row in the licence record land with this note. Its licence is read; the licence of each package of its Alpine layers and a mark policy are not, so it stays a tool that nothing of ours ships.
  - One action of `internal/container` starts either store by its engine, `database` or `object-store`. Both take one owner and one internal network, so one clean removes both, and a second store that does not start takes the first with it. The object store runs `mini` with one bucket. Its key is made for each start and reaches the container through the environment, never through an argument, and it answers no unsigned request. It is ready when a signed list of the bucket succeeds. Its report of cluster statistics to the project, on by default, is off, and so are the services that no S3 call uses.
  - `tools/teststores` starts each store whose variable is unset and reports `AIOPS_TEST_S3` and `AIOPS_TEST_NETWORK_S3` beside the DSN. A given store is reported as it was given. The run network is reported where both stores are ours, since a given store is not on it. With no container runtime and no `AIOPS_TEST_S3` the target fails and names the variable, as decision 55 asks: a machine with a PostgreSQL alone no longer passes `make test-stores`.
  - The relay moves from `tools/teststores` to `internal/container`, because `aiopsctl` is a relay too, for the stores that its own commands start (ADR-044, addition of 2026-12-22). The launcher of `aiopsctl` reads that role from the path and the arguments that the container gives it, before it boots a profile. `internal/container` stays inside its cap of 2,600 and `tools/teststores` inside its cap of 200, so neither cap moves.
- **2026-12-22: what the review of the second wave changed (decisions 8, 9, 11, 15, 28, 35 and 38; ADR-042 decision 6).** Decided under the owner's delegation of 2026-12-05.
  - **The start of `durable` waits for the rows for a time, and its loop does the rest.** A migration that outlasted the load deadline failed `durable`, a required row, and so stopped the site at each boot, although its own row was optional. `Apply` holds the lock and the registry. The first pass over the mounted rows has `bootWait`, a config field of the row, 5 s by default. When that is over, the version that runs is rolled back, the rows that are not made name it as the reason that they wait, and the loop of the leader goes on with them. Every later term does the same, so one slow row withholds `durable` from nobody. Boot counts a row that is not made by then as not ACTIVE, so required rows whose migrations take longer together still stop it: such an upgrade raises `bootWait`, and `loadDeadline` above it. Alternatives: nothing of the rows in `Apply`, where a fresh site fails the audit of its required rows, since the kernel counts no work of an ACTIVE fiber as a transition; the load deadline of the launcher in a definition, one more value that every fake serves for one row.
  - **No row spends the time of the others.** The pass went through the rows in their order with one deadline, so an optional row whose migration waits for a lock stopped every boot when a required row stood behind it, and the loop never left it. The pass now makes the required rows first, each with all of the time that is left: without them boot fails in any case. The optional ones share what remains, and share again what the quick ones leave. `MountedModule` of `launch` 0.7 gains `Required` for that, since only the launcher knows the required set. In the loop a slow row comes after the ones that were not cut short, and each of its tries has a limit: `bootWait`, then twice the last one. So a migration of any length ends some day, at the price of the tries before it, whose limits together are shorter than the last one; versions that were committed stay. An operation that begins ends the try that runs, which is rolled back like one whose limit is over, and until its last event the loop leaves alone the rows that were slow before it. One whose first try it ended is tried once more at its begin, and is slow when that is over (the note on the fourth wave). All of these together get `bootWait` once in an operation, however many rows it mounts; a row that it brings itself has no limit, but the one below where the operation restarts the leader. The loop goes on with the slow rows as soon as the operation has ended. A purge ends the try that runs as well, and the loop goes on after it. So a migration needs one try that neither meets. Alternatives: a goroutine for each row, where detach, purge and the end of a term have to stop and join each one, and roles are made side by side; a try without a limit once a row is alone, which every operation would have to end or to wait for; an operation that waits for the try that runs, whose limit doubles, so that the wait grows with the age of the block.
  - **Nothing is detached while an operation is in flight.** Each try of the loop, and the start of a term, has the registry follow the committed generation, which does not hold the candidate yet. Beside one slow row the loop therefore took the roles of every row that the operation had brought and gave them back a moment later, while those rows were ACTIVE, and a good generation was rolled back. What an operation brought is now left as it is until one is committed or restored, also where a rollback failed or the operation was abandoned, which restores nothing (decision 28).
  - **An operation may restart the leader itself.** To raise `bootWait` beside a slow row is such an operation. The new activation had not heard the operation begin, so it took the roles of the rows that came with it, went on with the slow row and made the verdict wait for that try. The activations of the row now share the operation in flight, as those of `restart-policy` do (ADR-059 decision 19): that it runs, the rows that were slow before it, and what it brought, which a rollback detaches after it has restarted the leader again. The state is kept by the run of the launcher and is lost with the process, whose next leader follows the committed generation. A leader that the operation itself brings heard nothing in any activation, so no try detaches what a mounted row uses, and the end of an operation ends the try that runs. The first pass of a term that begins in an operation has no `bootWait` for the rows that it brought, and `Apply` waits for that pass: before, a migration of 8 s passed beside an unchanged `durable` and was rolled back after 5.5 s beside a changed one. The start of a row has the load deadline, 10 s by default, so that is the limit there: a longer migration goes in an operation that leaves `durable` alone, or under a higher `loadDeadline`. The end of the operation ends the pass. An operation that brings the first `durable` of a process is not heard by it, so its rows have `bootWait`, as at boot. Alternatives: `durable` reads the operation in flight from `reload`, which is bound to its consumers and tells only the outcome of an id that the reader knows; the mounted rows alone, which keep the roles and leave the wait.
  - **A row that comes during the first pass of a term** was missed. The listeners of `loader/entry-init` and `reload/operation` are registered before the first try, and wait for the pass that runs. Within an operation they wait until its context ends, since its verdict needs the rows. Outside one, as when a group mounts its rows at boot, they wait no longer than the start of `durable` does, since they hold up the start of the group.
  - **A `durable` that is mounted again in a process that has booted does not fail for its first try**: it withholds its keys and tries again, as after a lost session. `restart-policy` gave up on it within a second of an outage, for good. The row needs `ready` for that, whose `Booted()` tells the two apart.
  - **An operation that takes the leader away fails its verdict.** With the bullet above alone, a reload with a wrong DSN passed on a healthy database: `durable` was ACTIVE, its keys were withheld, and nobody was told. The leader now names its own row in `Waits` while it is ACTIVE and cannot lead, though not while another process leads. The status shows that reason on the row. `reload` fails a generation that starts the row of the leader, the plugin that needs `moduleSchemas`, when the row has such a reason that it did not have before. The rollback is not judged by it, since what it restores waits like any `durable` that is mounted again. So an operation that restarts `durable` in an outage is rolled back too, and one that finds the leader away already is not. Alternatives: a check of the logins in `sql-platform`, which cannot tell a wrong host from one that is down, and fails a row for good in an outage; the reason in the status alone, which the person who runs the operation is not shown.
  - What a candidate brought is known over the terms of the leader, and also when the verdict falls while nobody leads, so a restoration detaches it in the next term.
  - **The tenant of a schema.** `durable_schema` has no tenant, and a plugin with a schema alone has no other record. Its schema and roles are the site's, so a purge for a tenant that has no record of the scope drops nothing, and one for `default` drops them. Alternative: a tenant in the record, which one schema for all tenants does not have.
  - **An enqueue with a unique key reads first.** River's insert locks the row that holds the key until the caller commits, and a fetch passes over a locked row: with four writers that overlapped a job ran once in 15 s, and the writers ran one after the other. The provider reads whether a job holds the key and returns its id, and calls River only where none does. Then the unique index decides, and the one that loses gives its lock back with a savepoint. The price is that the job may run before the caller commits, which the definition says. It could do so before as well, while the job ran, so a job that must see what the transaction wrote never could carry a key that another one may hold. Alternative: River's behaviour with a warning, which leaves a job that coalesces wake-ups without a run for as long as they come. The index for the read holds a hash of the key, as River's own does: an entry of an index has at most 2,704 bytes, and the definition gives a key no longest length.
  - **A job with no handler is withheld by how long it has waited for one**, not by its age (in the memory of each process since 2026-12-24, by the closing note of 2026-12-24 on jobs that a process cannot run). A job that was written long before it is due waited up to 30 s where one of two processes lacks its handler, as in a rolling change. The first process that gives a job back for this reason writes the time into its metadata, with the update that it makes anyway, and the attempt that finds a handler clears it. Alternatives: the time for which the process has seen no handler, which withholds each new job of a kind that this process never handles; River's count of snoozes, which those of a handler raise as well.
  - **`limiter` keeps the leases of its own process.** After an outage longer than the term every lease looked expired, and the first request took those of holders that were alive in the same process. The provider renews them there. Another replica cannot know them, so for it a lease that nothing renewed for a term ends, and the definition says so. A release under a context that has ended wakes the worker, which gave the units back up to a third of a term later before. When that try fails too, as it does in an outage, the next request for the name in this process ends the lease in its own transaction, whether the term is over or not. A request in another replica sees it end with the next pass, up to a third of a term later.
- **2026-12-22: `metrics`, `tracer` and the row `telemetry` (decisions 3, 6, 18, 39 and 54).** Decided under the owner's delegation of 2026-12-05.
  - **The interfaces.** `metrics.Metrics` has `Register`, `Gather` and `Inventory`, and `tracer.Tracer` has `Record` and `Finished`. A provider, a fake and the proxy of a remote plugin implement only these. `For`, the handle and its no-op stand once, in each definition package. `Gather` and `Finished` take a context and return an error, so that both answer `ErrInactive` once the provider is released, as decision 6 asks. An exporter reads these two.
  - **The handle** binds in a `When` child of the plugin's fiber, so a restart of `telemetry` restarts no consumer. A provider starts from nothing: the series and the spans of the one before are gone. A plugin lists `Want` for each key, never `Need`, so its manifest names what it uses.
  - **The name rule** is `aiops_<area>_<name>_<unit>` with at least one word for each part, in 128 bytes, and `total` is the unit of a counter and of nothing else. A malformed declaration panics, so the fiber that makes it fails at its `Apply` and no metric is lost in silence. `aiops_correlate_seconds` and `aiops_investigation_seconds` of section 6 of `03` had no `<name>`. They become `aiops_correlate_incident_seconds` and `aiops_investigation_run_seconds`; no code used either. Alternative: a rule that admits two words, which `00:674` does not.
  - **An observation never fails its caller.** One with the wrong number of label values, one that is not finite and a negative one of a counter are dropped, and `telemetry` logs the first for each metric with the plugin that made it. It therefore needs `logger` as well.
  - **The label `plugin`** is the id that `moduleTable` answers for the entry and the origin of the view, never of the context that `Register` receives: a row under an artifact carries the id of its own plugin, and a remote plugin its own. `tenant` is there when the call has a handle. Two rows of one plugin have the same labels, so `Gather` adds their values up. Alternatives: a label for the row, which `00:674` does not have; two series with one identity, which no reader of OTLP can tell apart.
  - **Spans.** `telemetry` keeps the last 1,024 finished spans, and a span outlives its fiber, since it is a record of work that is done. Plugin and tenant are written by the provider and never read from a caller.
  - **The kill switch** is read once, since the environment of a process does not change. While it is on, `Gather` and `Finished` return nothing, nothing is kept and the row stays ACTIVE, so the clause of `00:468` has its test before the exporter lands.
  - `metrics.Bounds` is the intercept config of `metrics`, with the bounds of decision 39 for the proxy. No provider reads it.
  - `telemetry` is a row of `aiops-core` on every role and in the `cli` profile, and in no required set, since nothing may need it. Its consumer at this point is `aiops-test/telemetry-probe`, which `TestTelemetryRestartsInPlace` runs on the built binary; the S3 providers record their own series, and the proxy those of remote plugins, in the cards after group 4.
  - The caps are those of decision 54: 300, 300 and 500 for each definition, and 900 for `plugins/telemetry`.
- **2026-12-22: `http` and `http-server`, failing closed (decisions 3, 17, 35, 40, 43 and 54).** Decided under the owner's delegation of 2026-12-05.
  - `http-server` finds the owner of a route by the module-table id and the origin of the registrant, read once through `moduleTable` in the view that `ProvideFor` makes for the registrant's row and never from the context that `Handle` gets (decision 3), and asks `composition` whether the committed generation runs a row of both. So `http-server` joins the consumers of `moduleTable` in decision 3 and the `Inject` of `03:109`. Alternatives: the label of the route in the registrations of the row, which miss a route that a `When` child registered and read a ledger that is being unwound; 503 for every route ever withdrawn, which answers 503 for a route of a removed row.
  - A route is declared when it was registered at least once and a row of its owner runs in the committed generation. No text gives a row a static list of routes, so a row that never reached ACTIVE has none to answer for: 404. A disabled row runs nowhere and declares none: 404, and 503 again once it is enabled and waits. A row that comes back under another config is still declared, so the path that it no longer registers answers 503 until a live route serves it, the row leaves or the process restarts; the kernel tells no plugin whether a child of the row will register the path again.
  - **A withdrawn route hides no live one.** A pattern that says less than another is no conflict of `ServeMux`, so a withdrawn `GET /hooks/special` won over a live `GET /hooks/{source}` for good. It now answers for a path that a live route serves only as the route of another row that the generation runs and that is not `ACTIVE`, which is about to come back: 503. In every other case the live route answers, also for a row that is `ACTIVE` again and registers the path no more. Each owner is asked for on its own, so the withdrawn route of a disabled row does not hide the one of a row that restarts, which would answer 404 in place of 503.
  - The table keeps the withdrawn routes over an activation of `http-server`, each with its pattern and its owner and nothing else, so a declared route answers 503 and not 404 between a restart of the row and the return of its owner. Decision 40 reads its bounds 3 and 4 for `http-server` on the 401 and the 503 alone. Alternative: a table per activation, which answers 404 in that window, a status that a sender does not try again.
  - The row opens the listeners of its role by `03` section 9, from the flag `role` of `cmdline`: `edge` opens edge, `api` public and internal, `worker` none until its health route has identities, and no role or `all` the three. `Handle` on a listener that the role does not open is `ErrListener`. Alternative: one row per role, which needs three rows of one provider-bound key.
  - `aiops-base` puts the listeners on the loopback address, ports 8080, 8081 and 8082; no text fixes a number, and the compose layer of S7 opens them. A test that boots `aiops-base` patches the three ports to 0 and reads the addresses from the log.
  - The definition declares `http/request` with the key of `http-server` as its owner, access signed, and nothing dispatches it: `sdk/gate` is S5, and no request passes identity before it. Alternative: to leave the hook to S5, which drops the phrase of decision 17 that names its owner.
  - The table drops the handler of a route when it registers it, and serves no answer of `ServeMux`, whose redirect of an unclean path is one. An unknown path is 404 without identity, which says no more than that no row answers there. The rest of the body of a refused request is read for 5 s at most, and the answer has 5 s more to be read; a handler clears that bound for itself from S5 on, as a live view needs. An unload waits 3 s for the answers under way and then closes every connection, so a client that connects and sends nothing cannot hold a restart past the 5 s of decision 40.
  - The server binary links an `http.Server` from this row on, and the init scan of the builder then finds the code of `net/http` and of `golang.org/x/net/http2` that serves the default mux for a server with no handler. A load of the default mux that only becomes an `http.Handler` is no finding any more (ADR-044 decision 11, note of the same date).
  - Caps, provisional as decision 54 sets them: `sdk/def/http/v0` 400, its fake 400, its suite 900, `plugins/http-server` with its core 1,500.
- **2026-12-23: what the third wave changed beside its rows (decisions 3, 9, 11, 12, 16, 26, 28, 32, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **Rows of remote code in the module table.** `moduleTable` answers a proxy row by its entry and its origin, from the artifact whose value the loader was last given, at a digest that a generation pinned. Check 8 refuses a remote row that the bundle of its own artifact did not insert. Check 9 admits `kv`, `blob` and `secretScope` of remote code. The leader of `durable` keys what it made by the declared kinds too, since an artifact with more kinds is mounted with no restart (ADR-048, the note of 2026-12-22 on remote code). `TestRemoteDurableOnDSN` holds it on PostgreSQL.
  - **`plugin purge` is built** as decision 32 says, for the tenant `default`. It went over `reload-socket` until S6A-10; now `plugin-manager` holds `durablePurge` and takes the request on the internal listener, once another person approved it (ADR-067 decisions 11 and 12). The wait of a purge for the pass that runs ends with the row that asked for it. What the record leaves open is in the notes of the same date in ADR-042, ADR-061 decision 86 and ADR-062 decision 29.
  - **An operation waits once for slow rows.** The note on the review of the second wave gives the rule. Before, the loop began a new try, twice as long, in the middle of an operation, and each row that the operation mounted tried the slow rows again: one new row beside a blocked one took 33 s and four took 48 s; both take 5.5 s now. The provisional cap of `plugins/durable` rises from 2,500 to 2,600 lines for it.
  - **`blob-s3` is in the release module table** and in that of the test release. The row of `aiops-base` comes with the four `s3-*` reference files of the group's wiring card, since a row whose references do not resolve is not ACTIVE. Whoever runs `plugingen` over the repository needs the object store as well as the database, because the distribution manifest attests the suites of its plugins.
- **2026-12-23: the embedded engine of `sqlfake` (decisions 37, 42, 52, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **The archive** is `postgresql-16.15.1-x86_64-unknown-linux-gnu.tar.gz` of `theseus-rs/postgresql-binaries`, by SHA-256, with its register entry `postgresql-binaries` and its row in the licence record. It was read with the notices of its 30 libraries and run on 2026-12-23. It is a `tar.gz`, so Go's `compress/gzip` unpacks it: no decompressor is linked, and the closed require lists of `sdk` and `sdk/testkit` in decision 55 take no line from group 5. Alternatives: the Maven archives of the embedded wrapper, which are `.txz` and need an xz module; a build of PostgreSQL.
  - **Linux on amd64 with glibc is the one platform**, since it is the one on which the suite has run. Any other gets an error that names `AIOPS_TEST_DSN`, and so does root, under which PostgreSQL does not run. An archive for macOS or arm64 is a reading and a run on such a machine, and a line in one table.
  - `sdk/testkit/sqlfake/embedded` keeps the unpacked archive under the cache directory of the user, by its digest, and gives it that name once it is complete, so two test processes at once never see half of it. Nothing outside the new directory is written, and a link that leads out of it is refused.
  - **Each `sqlfake.Open` has a cluster of its own**, in about a second. The server listens on a Unix socket in a directory that its user alone may enter and on no TCP port, since it trusts whoever reaches it. It takes nothing of the caller's environment. It ends with `Close`, and with the test process when that ends without one. Alternative: one cluster per process, once a suite needs the time.
  - **An engine that fails takes no other's place.** `sqlfake` takes the DSN, then a container where the caller hands in a runtime, then the embedded engine. Every failure is `ErrNoEngine`, which names `AIOPS_TEST_DSN`, with its cause.
  - `infra-suites` runs the cases of `sqlfake` a second time with `AIOPS_TEST_EMBEDDED=1` and no DSN, the suite of `sql` among them. Without that variable a case of the engine skips, so the tests of `sdk/testkit` alone fetch nothing where a DSN is set. A machine with no network needs the directory of the cache beforehand.
  - The steps of the root module that refuse or skip with no DSN take the engine in a card of their own (decision 55).
  - The caps are those of decision 54: 300 for `sqlfake` without the engine, and 500 for the engine.
- **2026-12-23: the records of group 6 and the `Logs` frame (decisions 39, 51 and 52).** Decided under the owner's delegation of 2026-12-05.
  - The additions of 2026-12-23 to ADR-041, ADR-063 and ADR-048 settle what decision 51 sends to them: the layout of the five callbacks, their clients, the travel of logs, the bounds and their defaults, the seeds and `calls()` of the fixture, the `tenantMint` of the proxy, the require lists, and the form of a `uses` entry.
  - **The OTLP module is pinned at v1.10.0**, not v1.11.0. Decision 39 says that v1.11.0 moves no pin, and decision 52 names it; it raises `google.golang.org/genproto/googleapis/rpc` in `sdk/remotehost`, and v1.10.0 raises nothing. The `LICENSE` of both is the same file.
  - The require list of `sdk/remotehost` gains that one module and neither `grpc-gateway/v2` nor `genproto/googleapis/api`, which decision 39 expects: only the packages `collector/**` need them, and the data packages hold the same bytes.
  - The bounds of a remote row are the intercept config of `metrics` on that row, and not a part of its `config`, which is the remote plugin's own. Decision 39 says "row config of the proxy".
  - Logs travel as the session message `Logs`, kind 19 of `PluginFrame`. The kernel side takes them from `Activate` to `Deactivated`, answers none and decodes none. The proxy gives them to the row's logger in a later card of the group, and until then no caller sets the hook and they are dropped.
- **2026-12-23: the callbacks of `kv`, `blob` and `secrets` (decisions 39 and 54).** Decided under the owner's delegation of 2026-12-05. The layout and the errors are those of the addition of the same date to ADR-041.
  - `adaptergen` writes `zz_callback.go` for each definition of `sdk/def` marked `callback`, the five of decision 39: a typed `Client` over the session and `Callbacks`, the wire form that the proxy serves, over the service interface of the glue. `adapter.go` beside it maps the Go interface by hand for `kv`, `blob` and `secrets`. `deflint` refuses a definition marked `callback` with no such file. The test definition `probe` keeps its pair by hand, since it also listens.
  - `Serve` wraps the view of the proxy row, since the suites refuse a provider value with a method beside its interface and the module `sdk` does not import `sdk/remote`.
  - **A payload that does not decode** as the request of its method is refused with `protocol`, the row of ADR-041 decision 10 for a message that breaks a form, and the session stays. Alternative: `UNKNOWN` with the text of the decoder, which reads as an error of the definition.
  - **An error of a provider that wraps `errors.ErrUnsupported`**, as some errors of the operating system do, crosses as the definition's own. The wire form keeps that value for a method that the definition lacks, so the plugin would read `unknown`.
  - A value that is found is never nil in the plugin process, as in process, though the wire has one form for no value and for an empty one.
  - The caps hold: 100 lines by hand for each `sdk/remote/def/<name>/v0`, of which the longest has 67, and 500 for the root package of `sdk/remote`, which has 463.
- **2026-12-23: the migration lint of `plugin check` (decision 27).** Decided under the owner's delegation of 2026-12-05.
  - `driver.LintMigration(schema, file)` reads the text of a migration and reports, with the line, each statement that names an object outside the schema of the plugin and `pg_catalog`, `public` and `information_schema` included, that names or searches another schema, or that writes a policy or alters row-level security. It reads the bodies of functions, of `DO` blocks and of an `EXECUTE` of a constant too. It knows no catalog: a qualifier that the statement itself introduces, as a table, an alias or a variable, is taken for one, but where the grammar wants a table, a type or a function.
  - It runs at step 3, beside the import analyzer and `plugin vet`, on the files that the durable leader would apply, which `plugingen.Migrations` reads from the value of the plugin with a program of its module, as step 2 reads the Spec. `internal/authoring` runs it and `boot` does not. A finding is an error of the step, like every finding of T0, and names the line of the Go or SQL file that holds the text. Options: (a) an error; (b) a warning. Taken: (a); no warning of `plugin check` stops a release, and a plugin that needs another plugin's data reaches it through its owner's definition (`00:335`).
  - It reads the schema option of `CREATE EXTENSION` and the member of `ALTER EXTENSION`, which stand after the name of the extension, as well.
  - It is no boundary, as decision 27 says: a name in a string and a statement that a body puts together pass it, and a schema that a library's migrator makes has no file to read. `CheckMigrationSQL` and the applier keep the refusals of decisions 23 and 27.
  - The provisional cap of `sdk/def/sql/v0/driver` rises from 2,500 to 2,800 lines, in the Makefile, `ci.yml` and the caps list.
- **2026-12-23: the dump of a role lists the rows of that role (decisions 8 and 43).** Decided under the owner's delegation of 2026-12-05. `profile render --dump --role <role>` listed the rows of every role, each with its `roles`, so the dump of the process of decision 43 named `sql-platform` and `durable`, which it does not mount. It now leaves the rows of other roles out, as `03:547` has the split be a property of the dump of each role; its digest stays that of the whole composition, which is what the process reports, and with no `--role` it lists every row as before. Options: (a) as above; (b) the reader leaves the rows out by their `roles`. Taken: (a); under (b) the text of decision 43 does not hold, and a golden dump of one role changes with a row that this role never runs. The two goldens of `boot` for one role change with it.
- **2026-12-23: a migrator is judged by check 7 on every path (decisions 27 and 43).** Decided under the owner's delegation of 2026-12-05. The clause was a denial of check 1 for a plugin that the signed manifest does not hold, which is every third-party plugin at `plugin check`, so the reading "not evaluated" of decision 43 was never reached. It is now check 7's there too: `plugin check` against a release that does not list the plugin reports it as not evaluated, and `plugin gate --against`, `dist build` and boot deny it. The binding clauses of check 7 are unchanged: `jobs` is bound to its providers, and `sqlDriver`, `moduleTable` and `drained` to their consumers, so `plugin check` of a third-party provider of `jobs` passes against the signed manifest of the site that adds it, `--against build/distribution.yaml`, and against the release its step 7 names the bindings that the site has to add. `TestThirdPartyJobsMigrator` takes both ways. Options: (a) check 7 on every path, as above; (b) the denial of check 1 kept, with which no third-party provider of `jobs` passes `plugin check` before a site lists it, and the case of decision 43 has nothing to hold. Taken: (a).
- **2026-12-23: every row of S3 in `aiops-base`, and one bootstrap file (decisions 23, 34, 35, 36, 37 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **The row of `blob-s3`** is in `aiops-base` in every role, and names its endpoint, bucket and key as four files, `s3-endpoint`, `s3-bucket`, `s3-access-key` and `s3-secret-key`. A site of `dev` therefore writes nine files: these four, the four DSN files and `kek-key`. `blob` and `limiter` are in no required set, as decision 35 says, so a site whose object store is away boots.
  - **One function writes the nine files** for every test that boots the bundle: `smokeboot.Refs`, for `plugin smoke`, the shipped `dev`, the T3 boot and both exits. A case holds its names against the references in the shipped bundle, so a row cannot name a file that no boot writes. A boot does not prove the four files, since the row dials nothing before a call; `TestShippedRefsReachTheStoreOnS3` writes and reads an object through them.
  - **The bootstrap is one file**, `sdk/def/sql/v0/driver/bootstrap.sql`, which the release ships beside `aiopsctl` and every suite and both exits run (ADR-044, addition of 2026-12-23). The exits run the copy that their own release shipped.
  - **The exits of S2a and S2b** start the object store beside the database, on one network with one owner, and expect three members of that network. `plugin smoke` on the author's machine has stores too. For in-process code the exit of S2a starts them on the job's runtime, on the network of that machine, and names them with `--dsn` and `--s3`, on both build paths; the runtime of that machine has no resolver, so stores of its own would have no names. For remote code the exit of S2b loads the two pinned images into the runtime of the machine, which has one. Before, neither step had a way to a store.
  - **`plugin smoke` of remote code** boots with `aiops-base` on stores of its own (ADR-061 decision 55, note of 2026-12-23). It had ended at boot with exit 3 since `sql` became a required key.
  - **Not run where this was written:** the exits, `remote-runtime`, `systemd-units` and `builder-image`, which need a container runtime that only CI has. The parts of them that this changes have cases on a runtime that is a stand-in. The case of the job `builder` ran on PostgreSQL and on the stand-in S3 server of the tests of `blob-s3`, so its build is held and the store is not.
- **2026-12-23: the closing text of groups 1 to 4 (decisions 5, 7, 45 and 51).** Decided under the owner's delegation of 2026-12-05.
  - **The lines of decision 5** for groups 1 to 4 are edited: in `03`, `07` and `08`, harness:210, plugin:401 and the record of `00`. Decision 5 has each line edited in the commit that builds the part, and has the texts that name `jobs-river` edited in the commit that adds the row. Those commits left most of them, so the record contradicted merged code for a time; this one ends that. The two figures that draw the jobs provider and the one that names the type of `Spec.Durable` are drawn again.
  - **The notes of 2026-12-20 stand here alone.** `07`, `08` and ADR-044, 047 and 054 held copies of them, with lists of what was pending on that day. The copies are removed. ADR-045, 048, 060 and 063 keep theirs, each under a note of 2026-12-24 that says what replaces it. In the notes of 2026-12-19 and 2026-12-20 above, a list that says "pending and not claimed" is the state of that day and no open item; the dated notes that follow them, and this one, say what is open.
  - **The generated two-tenant case** skipped until S4a and named what it waited for (decision 7). It runs since S4a brought a record of the tenant of each call in every fake that has one; it needs no `tenant-trees` (ADR-065, the addition for T05).
  - **The counts of the bound keys.** From S3 there are 21 consumer-bound keys, the 20 of decision 3 and `configRefsResolvers`, and 47 provider-bound ones. The three keys of `configrefs` are among the 47; the count of 39 at the S2b exit had left out the two that existed then.
  - **Open in group 1** (closed or handed on by the closing note of 2026-12-24)**:** a recorded run of the full property workload and of the call-path gate on the head of the group (decision 3), and one of the container paths on a real runtime, which only CI makes.
  - **Closed in group 2** since the review of the second wave: the jobs of a process that is killed go on within about a minute and a half, and so does a subscription whose `deliver` job was one of them (the notes of 2026-12-22 on `jobs-queue` and `events-outbox`).
  - **Open in group 3:** a run of the measurements of decision 25 on a dedicated host, owed before 0.1.0. The run of 2026-12-23 passed on a shared host, and on it the S3 legs of ADR-045 are ratified (its result section of that date). A plugin that subscribes on the edge or the api role alone gets no event, since the `deliver` jobs run on the worker role, and nothing refuses it.
  - **Open in group 4:** nothing of its cards: the cases that run two packs of the test release, and `secret:` references, on the built binary are in the note that follows (decisions 33, 38 and 43). `00` section 5.4 gives a tenant's data key a yearly rotation, and `tenant_dek` holds one key for each tenant: no decision here builds the rotation, and a later step has to extend the schema for it. The key of a tenant leaves with the delete saga (S4b).
- **2026-12-23: what the fourth wave changed beside its cards (decisions 9, 17, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **A wake does not put off the next try of the leader.** Each operation wakes the loop when it ends, and the loop began its pause again, a second at least and five behind another leader. A client that submits again after an outage, faster than that, kept the leader away for good, and each operation was rolled back for want of one. A wake may now bring the next try forward and never puts it off. `TestLeaderReturnsBetweenOperationsOnDSN` holds it whatever the speed of the machine.
  - **An operation and the first pass of a term do not wait for each other.** The pass had no limit in an operation, and an operation that began while the term opened its registry waited for that pass, which waited for the end of the operation: every later reload queued behind it. An operation or a purge now ends the first pass as it ends a try of the loop, also one that begins after it. The pass goes on without a limit only in an operation that the leader has heard begin.
  - **Only the rows that an operation brings have no limit in it.** A leader that is new in the operation, a standby among them, did not know which rows were slow before, and took an old one that never ends for one of the operation. A row of the committed generation that is not made yet now shares the one `bootWait` of the slow rows, comes after those of the operation, and is left alone by the loop until it has ended. A new term begins that `bootWait` again, since it makes every row again. A try of the loop has its limit for a row of the operation as well: when the first try of that row failed at once, the verdict does not wait for the next ones. Alternative: to read the slow rows from the registry, which keeps no times.
  - **A row that has left the tree holds up nobody.** A rollback mounts again what the candidate had removed or replaced, and waits for the leader there. A try of the loop, or a first pass with no limit, that was still at a row of the candidate held that rollback, and every reload behind it, for as long as the migration of that row took. The mount of a row now ends such a try or pass when the row that it is at is mounted no more, and a pass leaves out a row that went since it began. Alternative: the limit of the loop alone, under which the rollback still waits for up to that limit, and for a first pass without end.
  - **A pass that was ended says nothing of the rows that it did not get to the end of.** They were slow for the operation that ended it, so healthy rows, some never tried, stayed unmade until its end, and `Waits` did not name them. An operation that mounts nothing itself found them PENDING at its verdict. The begin of an operation now has these rows tried, with the one `bootWait` of the slow rows for all of them, before the operation goes on. A row that was mounted while a pass ran, which that pass did not know, is one of them. Those that take longer, and those for which the others left no time, are slow from then on, and every one that is not made has its reason in `Waits`. An operation that begins beside a migration of a row that was never tried to its limit thus takes up to `bootWait` longer, and nothing more for those rows later. Alternatives: the loop tries them during the operation, whose verdict may come before; the operation waits for what is left of the pass, which has no limit where the operation came first.
  - The provisional cap of `plugins/durable` rises from 2,600 to 2,700 lines for this and for the first pass of a term in an operation (the note on the review of the second wave).
  - **The suite of `http`** also has a live route that says more than a withdrawn one: it answers while the owner of the other restarts.
  - **`infra-suites` runs in four parts.** The recipe took over ten minutes in sequence and grew with each wave towards the 30 minutes of its job. `make infra-suites-1` to `-4` each start their stores, require the PASS lines of their cases, refuse a skip and remove the stores; the CI job runs them as a matrix, and `make infra-suites` still runs them all. The cases are in `scripts/ci/infra-suites.sh`. `TestInfraSuitesPartsAreTheFullList` holds the parts to the full list, and `TestInfraSuitesListsEveryStoreTest` holds that list to every test of the repository that is named for a store. Alternatives: a longer timeout, which only moves the limit; parallel cases in one job, which share one server and the CPUs of one runner.
- **2026-12-23: the telemetry of a remote Go plugin (decisions 39, 43 and 54).** Decided under the owner's delegation of 2026-12-05. The form on the wire, the buffers and the way of logs are those of the addition of the same date to ADR-041.
  - `sdk/remotehost/telemetry` holds `Metrics` and `Tracer`, which a main passes to `remotehost.Serve`. It is a package of its own, since a plugin that uses neither key links no client of them, and it shares the cap of 2,900 lines of `sdk/remotehost`. The mapping does not stand in `sdk/remote/def/<name>/v0`, as those of `kv`, `blob` and `secrets` do, because it encodes OTLP, which the list of `sdk/remote` holds for its cross tests alone.
  - **What the kernel refused unread is sent again**, with the records that came after it: an export answered `inactive`, as while no `telemetry` is ACTIVE, or `bound`. After any other failure the kernel may have taken the export, so it is not sent twice, since a counter would count twice. What the process drops is counted in a line of log, one a minute at most. Alternative: to send again after every failure, as an exporter of OTLP does, which is right only where the receiver removes duplicates.
  - **The lines of a step go before its answer**, `Activated` or `ConfigUpdated`, since an answer with an error ends the session and the lines that say why would stay in the instance.
  - **A line keeps to the defaults of the bounds.** The proxy drops a line with an attribute over 128 bytes or with more than eight, and the stack of a panic is over it, so the line that matters most would never arrive. The process writes such an attribute at the end of the text of the line, which it cuts at 4,096 bytes. Alternative: a higher default of `remoteValueBytes`, which is also the bound of the label values of metrics.
  - **Lines under the level Info stay in the process**, as the kernel process drops them.
  - The register has a second entry, `opentelemetry-proto-collector`, with no importer: U2 judges an import by the longest module path, so it refuses the packages `collector/**` everywhere, as the addition to ADR-063 asks. The cross tests of `sdk/remote` read the OTLP, so its require list gains the module too.
- **2026-12-23: the callbacks and the bounds of the proxy (decisions 7, 39 and 43).** Decided under the owner's delegation of 2026-12-05. The tables of the callbacks, of what the kernel reads of OTLP and of the bounds are those of the addition of the same date to ADR-041.
  - **The table of the callbacks** stands in `plugins/remote` beside that of the adapters, and `TestEveryCallbackHasAnEntry` holds it to the generated files. `kv` and `blob` take a `need` or a `want`, `secrets` a `need` alone, and `metrics` and `tracer` a `want` alone. The definitions that a caller of `Factory` or `Over` passes are added to it, and one that the release serves is not replaced.
  - **A key that `uses` wants and that has no ACTIVE provider** answers a callback with `inactive`, so an instance keeps its telemetry and sends it again. Alternative: `OK` with nothing recorded, as the handle of `metrics` does in the process; it loses what the buffer of the SDK is there to keep.
  - **`launch` 0.8** adds `RemoteLimits`, plain data beside no key: the load deadline and the five bounds, which `limits.yaml` holds and `Registry.Remote` takes in place of the deadline. The suite of `launch` stays 7.
  - **A bound that is not positive** in the `intercept` of a row fails the row with the reason. Zero keeps the default.
  - **What the table of the bounds leaves open.** The key of an attribute is bounded by `remoteValueBytes` with the reason `keys`, and the help of a metric by 32 times as many with the reason `value`, since the kernel keeps both. A histogram has at most 256 buckets, else `form`: each of its series keeps every one, and one frame can carry half a million. An instance has no metric `aiops_remote_dropped_total`, reason `name`, or it could write the count of its own drops. A metric whose points differ in their label keys keeps those of the first point, and the others are `form`, since a `Desc` has one list of keys.
  - **The series belong to the activation of the instance**, on a child fiber of the proxy: they leave when its session ends, and the next one starts from nothing. The tokens of the rate belong to the row, so an instance gains none by dialling again.
  - The check runner mounts the fake of `tenantMint` for the proxy. Its generated file passes the fakes of the served callbacks as before, and the table of the proxy gives their wire forms (until the note on the check runner below).
- **2026-12-23: the steps with no DSN, and the end of the in-memory fake of `sql` (decisions 8, 18, 37 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **No DSN and no container runtime.** `make test-stores` says in one line that PostgreSQL is the embedded engine of `sqlfake`, reports no DSN and passes. `plugin check`, `plugin smoke` and `dist build` on the local path hand no DSN on, and their suites and the boot take that engine. The object store has none, so each still fails without `AIOPS_TEST_S3` and names that variable alone. The image path refuses as before and names both inputs. A runtime that is present and does not start PostgreSQL is a failure, since an engine that fails takes no other's place.
  - The boot of each plugin's row, the shipped `dev`, and the tests of `sdk` and `sdk/testkit` skip no more without a DSN. In the root module the cases named `OnDSN` keep their skip, and `infra-suites` requires each of them. `infra-suites` also runs, with no DSN, the boot of `plugin smoke`, the shipped `dev` and `plugin check` of `durable`.
  - `dist build` gives the suites that it runs with no DSN the cache directory of the user, by `XDG_CACHE_HOME`, since the home of a build is new each time and each would fetch the archive again.
  - **`fake.New()` keeps its form and is on PostgreSQL**: each activation makes a throwaway database on the server of `AIOPS_TEST_DSN` and drops it, and fails without the variable. The module `sdk` cannot reach the engine, which is a package of `sdk/testkit` that only a test may import (`07` section 1.1). Alternatives: a hook that `sqlfake` sets when it is linked, whose effect depends on an import that nothing names; the engine in the module `sdk`, against decision 37.
  - **The generated cycle test takes the fake of `sql` from `sqlfake.For(t, Plugin)`**, which finds an engine without a DSN and reads `Spec.Durable`: it makes the schema, the roles and the rights that `durable` makes on a site. The roles are made as the role-admin login, as there, so `durable` itself finds roles that it may grant. In memory the cycle tests of the stateful plugins never reached a statement. Alternative: `fake.New()` there, with no schema and no engine.
  - The role prefix is drawn for each database, and `durable` has it in its row config. So `testdata/cycle.yaml` may hold one reference, `${env:AIOPS_TEST_ROLE_PREFIX}`, for which `plugingen` writes the prefix of that database. No process reads a variable of that name.
  - The branches of `durable`, of the driver package, of `aiops-test/durable-toy` and of the test module `acme/jobs-line` for a transaction that is `nil` are gone, and so are `SetExec`, `NewWith` and `RunInMemory`. The suite of `durable` runs on PostgreSQL, and each leader of it reads the registry of the one before.
  - **The series of `durable`** is `aiops_durable_migration_total{outcome}`: one for each run of the migrations of a schema or of a namespace that a definition owns, `ok`, `refused` for what another try cannot mend, or `failed`. Its manifest names `metrics` as a `want`, as the definition asks. The run of its own schema, inside its first start, is counted only where `metrics` was bound by then.
- **2026-12-23: the series of the S3 providers (decision 18).** Decided under the owner's delegation of 2026-12-05.
  - Each row of `aiops-base` that does work declares one metric through `metrics.For`, and lists `Want` for the key, so its manifest names `metrics` and a row with no provider of it runs as before:

    | Row | Metric | Labels beside `plugin` and `tenant` |
    |---|---|---|
    | `sql-postgres` | `aiops_sql_transaction_seconds` | `outcome` |
    | `sql-platform` | `aiops_sql_platform_seconds` | `outcome` |
    | `kv-postgres` | `aiops_kv_operation_seconds` | `operation`: `get`, `set`, `delete`, `set_tx`, `delete_tx`, `sweep`; `outcome` |
    | `jobs-queue` | `aiops_jobs_run_seconds` | `kind`, the job kind with the plugin that declares it; `outcome`, `snoozed` too |
    | `events-outbox` | `aiops_events_deliver_total` | `outcome`, `snoozed` too, for a subscriber that unloads |
    | `secrets` | `aiops_secrets_read_total` | `outcome`, `not_found` too |
    | `kek-local-file` | `aiops_kek_operation_total` | `operation`: `wrap`, `unwrap`, `key_id`; `outcome` |
    | `limiter` | `aiops_limiter_lease_total` | `outcome`: `granted`, `refused`, `error` |
    | `blob-s3` | `aiops_blob_operation_seconds` | `operation`: `put`, `get`, `delete`; `outcome` |
    | `http-server` | `aiops_http_request_seconds` | `listener`; `code`, the class of the status code |

  - `outcome` is `ok` or `error` where the table says no more. A panic of the caller's function in a transaction, or of a handler, is an `error`. The time of a transaction holds the work of its caller, since that is how long it keeps its connection. The histograms have the buckets of the definition, up to 10 s, but for that of `jobs-queue`, whose go up to the default of `jobTimeout`, 15 minutes.
  - **No label holds an identifier**: no secret, key, topic, path, lease name or text of an error. A series lives as long as its row, so such a label would grow without a bound, and a name of a secret is no thing for a store of metrics. `TestSeriesHoldNoIdentifier` seeds one of each and reads every label, and refuses a label key that it does not know. `TestProvidersRecordTheirSeriesOnDSN` boots the release with one more plugin that calls every provider, and wants each series of the table under the id of its own row.
  - The helper that names an outcome stands in each plugin, since the outcomes differ. Alternative: one in the definition, which every plugin would then have to bend to.
  - `tenant-handle` records none: it makes values and does no work that takes time or fails.
- **2026-12-23: two packs on one plugin, and `secret:` references, on the built binary (decisions 26, 33, 38 and 43).** Decided under the owner's delegation of 2026-12-05.
  - **`aiops/example-scoped`**, under `examples/`, is the instantiable plugin with a `kv` prefix, a `blob` prefix and a secret scope that decision 26 gives the test release. A put writes one value in each store under the tenant `default`, and a get reads the three again, so its reply to a get follows what is stored and is the same each time only until a put. Both test distributions list it and bind `tenantMint` to it; no shipped one does.
  - **`TestTwoPacksReadOnlyTheirOwnOnDSN`** has `aiopsctl` pack, sign, push and install two packs with no code into a running process on the stores of `aiops-base`, enable their rows and purge one. What each pack holds is asked of PostgreSQL and of the bucket, and not of the process alone.
  - **The cells of decision 38** are in `test/dist/secretrefs_test.go`, `cmd/aiopsctl/secretref_test.go` and the recomposition suite. No row writes in the scope of another, so a case puts a secret through one row of `aiops/example-scoped` and reads it in a second one. The row that shows the wait at boot is one that needs nothing else of a site of secrets, since a row that injects `secrets` would start with it whether or not the resolver asks for the check. The cells with no resolver and the cycle need no store, and so run in the plain run too, where the test binary itself is the server.
  - **The test release has two instantiable plugins** from here (ADR-047 decision 12 names one). `plugin new connector` writes a row of each, so the exits name the toy echoer with `--plugin`.
  - **Closed later on 2026-12-23:** the suite binaries of `plugin check` mounted a row of a pack with the fake of its registry alone, so a row of `aiops/example-scoped` stayed PENDING, and an `aiopsctl` with its real suites could pack neither pack of the residue case, which blocked X6. They mount the fakes of the other definitions now (ADR-060 decision 46, note of the same date). The packs of the case above still run on stand-ins, and `TestVaultPacksPassTheSuitesOfARelease` packs, signs, pushes and gates the two of `test/infra` with compiled ones.
- **2026-12-23: the load rows, the bundle `infra-load` and the profile `self-host-full-shape` (decisions 34, 40 and 42).** Decided under the owner's delegation of 2026-12-05.
  - **Two rows.** `aiops-test/load` consumes every infrastructure key and unloads with their providers. `aiops-test/load-driver` needs none of them, so it is in the restart closure of no provider, and the schedule, the ledger and the accounting go on during an outage. It reaches the load through the test key `testLoad`, in a child of its own. Alternative: one row, whose restart would lose the operations in flight and the ledger with them.
  - **What a restart meets.** The load holds a transaction, a job handler and a lease on each of its three fibers: its own, a child on `durable`, which is in the closure of `sql-platform` too, and a child on `metrics`. The driver holds the call of the route with a body that it does not end. The kernel shows a plugin no lease, so the leases are those of the load, each with the moment of its release, held against the events of `internal/status` and against the moment at which its fiber disposed its effects. The fiber notes that one itself, since `internal/status` has no event for it. PostgreSQL tells another role no start of a session, so a session is of the generation of `sql-postgres` or `sql-platform` in which a reading found it first: the driver reads the sessions right before each restart.
  - **`sqlDriver` for the load.** The upsert that counts deliveries, the cursor that skips no result and the sessions of the server are no operation of the vocabulary of `sql` (decision 20). The load joins the consumers of `sqlDriver` in the two test distributions. The operation itself writes through `sql`.
  - **The volatile `pause`** stays the one switch of X3 and X4: `events` stops the emits, and `consume` has the event handler of the load refuse.
  - **The pools of a measured site have a fixed size.** A pool that opens connections on demand has another count of them after a restart, which no reading tells from a leak. The runtime DSN of a run has `pool_min_conns` and `pool_max_conns` of one value and a `pool_health_check_period` of one second. Alternative: a tolerance in bound 6, which would hide a leak of the same size.
  - **The test binary** requires the toy keys, which the profile has no provider of, so `aiops-test` runs the profile with the patch `full-shape.toys.yml`. The test release has the required set of the release and takes no patch.
- **2026-12-23: the residue and the purge cases of a plugin and of a pack (decisions 16, 29, 32, 33 and 43; ADR-042).** Decided under the owner's delegation of 2026-12-05.
  - **`aiops-test/ledger` and `aiops-test/ledger-two`** are the two toy stateful plugins of decision 33, one plugin under two ids, in one file but for the names, since a plugin that is packed imports no other one. Each declares a schema, a `kv` and a `blob` prefix, two job kinds and a secret scope, and subscribes to a topic of its own. A file in the runtime directory asks one to fill its stores. Both test distributions list them and bind `tenantMint` to them; no shipped one does. The home of a case installs them as artifacts, so `aiopsctl plugin remove` takes them out as it does any other.
  - **The probe is `test/internal/residue`**, which the cases on the test distribution and the exit share. It asks PostgreSQL and the bucket, and never the process. What it counts as left is the list of decision 33, and beside it the token bucket that `jobs-queue` keeps in `kv` for a job kind of the scope. A job names a scope when its arguments do, in the text or in the payload and the keys, which `jobs-queue` stores in base64, where a text search of the row finds nothing.
  - **A digest also leaves out** the table `client_beat`, in which each client of `jobs-queue` writes its last sign of life, beside the tables of River that decision 33 names. No scope owns an event, so a digest has those of the outbox by the scope that emitted them, those of the purged one too, and the counter of each tenant: a purge deletes none. The sweep deletes an event that is five minutes old, so step X7 of the exit takes the events of its own minutes. The first form left both out, and X7 passed on a purge that deleted every event. A table of River that the digest does not know is an error of the case and not a gap in it.
  - **What a leftover and a change look like** is held too: after the purge the case plants one leftover of each kind by hand, and after the isolation case one change of each kind that a digest covers, and requires the probe to name each and nothing else.
  - **"Everything stays" is said of the contents.** What a plugin holds is compared over a disable and a removal by the hash of each value: the rows of a table, an entry with its expiry, an object, a secret with the data key that it is sealed under, and of a job what no run changes. A job is also held to waiting for as long as it did, or to the state in which it ended: one whose handler is gone is offered and withheld and never final, so a removal that cancels what waits is seen. The first form compared the names and the counts, and a removal that wrote over every value passed. The case writes over one value of each kind by hand, cancels one job that waits, and requires each seen.
  - **`pending` is the one state of a job in River that no case has**, since nothing in the definition of `jobs` leads to it. The other seven are there at once before the plugin is disabled.
  - **Keys near those that a store keeps for itself** (decision 16): a fill writes `.uploads.d/k`, `.versions.d/k` and `report.version/k`, which a purge deletes, and tries `.uploads/k`, `a/.uploads`, `report.versions/k` and `.versions`, which `blob` refuses. The case asks the store for the refused names one by one, before the purge and after it, since a list would not show them.
  - The load row is not composed in the isolation case, where decision 33 has it paused: a paused load still writes a row of its own for each operation. No row takes a lease of `limiter`, so the case writes one as another process would.
- **2026-12-23: what the fifth wave changed beside its cards (decisions 9, 25, 33 and 34).** Decided under the owner's delegation of 2026-12-05.
  - **A give-up names its error.** `fiber.gave-up` has the error with which the fiber failed, which `restart-policy` asks of the fiber, since the event of a failure has none. The detail of the exit request stays the plugin alone: it is also in the status that the process serves, and the error of a provider may name a host.
  - **A site of the tests that requires `durable` has the limits of the release.** The first start of `durable` waits up to `bootWait`, 5 s by default, for what the mounted rows declare. The load deadline of the test distribution is 1 s, so on a busy runner it ended that start, and a required row that failed stopped the boot with exit 3. `TestKilledWorkerOnDSN` failed once in CI with a process whose output it threw away; on four busy CPUs it failed the same way for this reason, and it prints that output now. Alternatives: a shorter `bootWait` in those rows, which leaves the time to take the lock and to open the registry inside the same second; a longer deadline of the test distribution, which the fault cases measure against. An operator who sets `loadDeadline` below `bootWait` gets the same failure.
  - **A schema of an instantiable plugin** is refused by gate check 1 too, and not only by the reader of the manifest (decision 43).
  - **`metrics` answers `ErrInactiveEffect` for a fiber that left** also where its Apply failed before the kernel recorded the effect. The provider and the fake gave the old instrument until somebody read the series; case O3 of the suite asks before that.
  - **`infra-load` has the rows `ledger` and `ledger-two`.** They hold nothing until a test asks one to fill its stores. A site that installs the two as artifacts has a copy of the bundle without them, as the exit does: a purge is refused while the composition has a row of the plugin, also a disabled one (ADR-042 decision 3).
- **2026-12-23: the stores and the time of the race line (decisions 25, 36 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **The PostgreSQL test store takes 400 connections.** `go test` runs four packages at once on it. `cmd/aiopsctl/smokeboot` alone opens over 70, `test/dist` and `test/spike/s3/onetx` some 25 each, and the default is 100. What comes on top is refused in the case that asks last. Not chosen: a server for each package, which only the embedded engine could give, and smaller pools, which are part of what the cases test.
  - **The measurement of decision 25 counts its warm-up.** One rehearsal in CI had 60 whole ids and not 62, with none missing: two arrivals of the warm-up had not committed, and no file said so, since the outcomes are of the window and the ledger holds what committed. `runs.jsonl` and `summary.json` have the count now. No bound reads it, as the protocol sets none. The run of 2026-12-23 lost none: each of its twenty ledgers has 75,002 whole ids, which are the 75,000 scheduled in its 150 s and the two that open a repetition.
  - **`cmd/aiopsctl/smokeboot` runs what waits at once.** It took 592 s of the ten minutes that `go test` gives a package, and most of that was waiting: a run of 681 s used 86 s of processor time. The cases that wait for seconds call `t.Parallel`, and slots bound them by the connections of the server. A case that emits an event runs in a process of its own: a hook is a value of the process, so an event of one kernel root reaches the listeners of every other root there, and an operation of one case ended the first pass of the durable leader of another. Not chosen: parts by `-run`, each of which would keep its waits in a row and need a proof that the parts are the whole; a second package, which would move the shared helpers; and a longer `-timeout`.
- **2026-12-23: what the review of the fifth wave changed (decisions 9, 18, 28, 33, 39, 40, 42 and 54).** Decided under the owner's delegation of 2026-12-05. What the proxy decodes is in the addition of the same date to ADR-041, the refusal of a purge in ADR-042 decision 4.
  - **A row that an operation changes is one of its own.** The row of a remote plugin keeps its id, plugin and origin in an upgrade, so it counted as a row from before the operation and could be left to the loop with what its new version declares not made. What each row declares is noted as the operation begins, and a row that declares something else later has no limit, as one that the operation brings: also one whose old version was refused, failed or was slow. Alternative: to ask only whether the row was made in this term, which leaves the repaired version of a plugin that was refused to the loop.
  - **A row that is mounted outside an operation does not wait for a slow one.** It ends the running try of the loop, once for each new row, and the next try comes to it first. Before, it waited for that try, whose limit doubles each time, and `Waits` did not name it. Alternative: a fault for it alone, which names the wait and keeps it.
  - The provisional cap of `plugins/durable` rises from 2,700 to 2,800 lines for these two and for the refusal of a purge.
  - **`telemetry` takes the room of a new span from the plugin with the most of them** once it keeps 1,024. The number bounds all plugins together, and one export of a remote plugin holds a thousand, so two of them had replaced every span of the others. Alternative: 1,024 for each plugin, whose memory grows with the composition.
  - **Bound 3 reads what a provider stores.** The load reads the `kv` entry of each acknowledged operation, and one that is gone or changed is a loss. The driver has the secret written once, before the baseline, and an operation that does not find it is not acknowledged, which bound 4 sees; bound 3 counts the acknowledged ones alone. The results carry the id of the event or the job that brought them, so an event that was emitted twice is a duplicate, and one that was delivered twice stays the redelivery that at-least-once allows. The entries of `infra-load` live 15 minutes, longer than a cycle and its account. The account reads 6,000 entries at the scale of decision 40, one after the other, which may last past the next restart, so its limit is for each wait until the load row is back and not for the reading.
  - **Bound 6 keeps what came and went while the baseline was taken**, a one-shot timer or a goroutine of a library: up to the most of it that a reading had is no leak, and fewer is none either. A leak that hides under such a peak shows once it has passed it, and not with the next cycle: with a peak of 6, one goroutine a cycle is found after the seventh. The ten cycles of the exit job find that one; a slower leak of such a goroutine, or a run of one or two cycles, may not. All that stood still at the baseline is held to its count. Alternative: a list of the known ones that are left out, under which a timer that leaks is never seen.
  - **The digest of the residue case** also covers the constraints, the defaults and the triggers of each table.
- **2026-12-23: the check runner serves the callbacks, with seeds and a list of calls (decisions 39 and 51).** Decided under the owner's delegation of 2026-12-05.
  - **The wire forms are those of the generated file.** `suites/runtime-remote.test` serves `kv`, `blob` and `secrets` over their fakes through `sdk/remote/def/<name>/v0`, and an entry that a caller of the proxy passes takes the place of the release's entry of the same definition. The file has `metrics` and `tracer` as a want alone and `secrets` as a need alone, as a server has them. A release build fails where its serves hold a callback of `sdk/def` whose fake or whose adapter the binary does not link. Alternative: the table of the proxy goes on to win, and the forms of the file are never used.
  - **The tenant of a run.** The proxy asks `tenantMint` for `default`. The fake of the runner gives it the handle of the seed's tenant, so the code of the proxy has no case for a test.
  - **What counts as a call**: a callback that crossed the session and was answered with no error, in the order of the answers, read off the frames, so that `metrics` and `tracer`, which the proxy answers itself, are listed too. One that is refused is not, since the run did not serve it. Step 5 activates the plugin once for each case of a suite, so a callback that a plugin makes at each activation is listed that many times. The request of a definition outside `sdk/def`, the test definition alone, is listed with no arguments. Alternative: a wrapper of each fake, which sees neither of the two.
  - **No report holds a value of `secrets`.** The operations library puts `[secret]` for each value, plain or as Go quotes it, in the diagnostics and in the arguments of the calls. A value under 8 bytes inside a longer word stays, since `x` in `index` says nothing of the secret. An argument of `secrets` that is the name of a seeded secret stays too. A form that the plugin made of a value, as its base64, is not found.
  - **A seed of secrets against a release that serves no `secrets`** fails step 4 and says so. The file of a seed that its owner does not hold alone is refused (ADR-061 decision 30, its note of this date).
- **2026-12-23: the remote callbacks and the remote residue on the built binary (decisions 3, 26, 33, 39 and 43).** Decided under the owner's delegation of 2026-12-05.
  - **The consumers.** `test/remotewire/internal/callbacks` is one Go plugin that `callbacks-a` and `callbacks-b` serve under two ids, and `python/tests/plugins/callbacks_user` does the same in Python. Each is an echoer whose call makes one operation, that of the row config, `op`, `key` and `value`, or of a JSON message in its place. Alternative: the config alone, where each operation is a generation and a call that fails after its write has no form.
  - **`TestRemoteCallbacksOnDSN`** runs the three on the bundles of the profile `dev`, with its providers on real stores, each an installed artifact and a process of its own. PostgreSQL and the bucket say whose data a write is. The names that no plugin may read are those under which `aiops-test/ledger` wrote secrets in its own scope. A `Put` of a secret is refused twice: the client sends none, and the kernel has no such callback for an instance that sends one.
  - **The bounds.** The case passes the number of series, the labels of a point, the length of a value, the records of an export, the exports a second and the reserved name. The client of an SDK never passes the default number of records or of exports, so the rows have lower ones in the intercept of `metrics`, as an operator writes them. A record of another form is no matter of a bound, and the cases of the proxy have it.
  - **`TestResidueRemoteOnDSN`** purges one of the two by its artifact. The instances of a case are no units, so its `aiopsctl` is one that reaches no container runtime, and `plugin disable` and `plugin remove` say so and pass. What stops a unit has its cases in `remote-runtime` and the exit.
- **2026-12-23: the restart command (decisions 40 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **One command, two hosts.** `TestRestart/<provider>` of `test/infra` restarts one provider for the cycles of decision 40. With `AIOPS_RESTART_HOST=binary` it starts `aiops-test` on the profile `self-host-full-shape` with `dist/limits.yaml`, a fresh home and a fresh database for each provider, and ends it after the last cycle. With `site` it takes a process that runs already, by its home in `AIOPS_RESTART_HOME`, and neither starts nor stops it. Reason: the ledger of the kernel, which alone tells a drain from a disposal, needs a seam that no release binary has, and the exit measures the release. Alternatives: that seam in the binary of a release, which ships a test hook; the case on the site alone, which has no times for the limits note.
  - **Two witnesses.** On `binary` each cycle of the driver is held against the ledger file of the kernel: the same fibers unloaded, none of them leaked, and no event is missing. Of a process that ended in a cycle, the ledger gives what the driver could no longer write. On a site the driver is alone, and its whole unload of each fiber is in the report with no split.
  - **A replaced process** finds the command in the home and runs it again, so its report is whole. The command keeps the first line that it read and fails when the report begins anew. The caller of a site compares the container and its start too.
  - **Eight connections in each pool of `sql-postgres`**, the size of the ADR-045 measurement. With four, a restart of `sql-postgres` at 100 operations a second had its last result 6.3 s after the recovery, and with eight 0.6 s: the load waited for connections. The report names the size.
  - **After the end of the process** no session of the logins of the site is left, and the test process has the goroutines and descriptors that it had before the start, but for the heap, which holds the report.
  - **The short cycles of `infra-suites`**, `sql-postgres` and `http-server` with 5 s before the request and 25 s after it, run on a machine that has other work. What such a machine starts late is in the report and fails no bound there; the report says that, and that it is no acceptance. `TestRestart` judges it. Alternative: a lower rate, which is another load than that of decision 40. **Since 2026-12-24 they run at 20 operations a second, with 100 new ids for bound 4** (decided under the owner's delegation of 2026-12-05). At 100 a second the case measured the machine: beside other work it failed bounds 3 and 4, or the warm-up, in 3 of 8 runs, and with 10 ms added to each flush of the log in 10 of 12, and the provider was back within a second in each. At 20 it passed all of 15 such runs. Every bound stays as it is, and the rate and the 1,000 ids of decision 40 are judged where the whole load is: in X5, for each provider and on each change, and in `TestRestart`. `TestLoadDriverRestartsOnDSN`, whose rate was that low before, gives a restart 13 s for the same reason: after one of `sql-platform` the leader reads every schema again, which took a race-built process 0.5 to 5.7 s beside other work. Alternatives: the whole rate, with the database in memory, which leaves the processors; a rate that the warm-up finds, which a machine that slows down later fails as before; no short cycle, which leaves the command of the full run without a test.
  - **The faults** of `AIOPS_RESTART_FAULT` run on the real process: an acknowledgement that no write is behind fails bound 3, and so does a provider that answers nothing from some seconds after its restart on, a connection that stays fails bound 6, and work held past the drain deadline fails bound 5, since the launcher replaces the process with exit 4. The unit tests of `restartgate` break the other bounds.
  - **The results** of `make s3-restart-full` are one report for each provider and `invocation.json`, in the form of those of S0, for one commit and one binary. They hold no address and no path, and a run overwrites none.
  - **Bound 6, the goroutine of a fetch.** The producer of each queue of River has one goroutine for the cooldown after a fetch, so a process at rest has from none to eight of them. With five at the baseline and one after it, clean cycles of `http-server` and of `events-outbox` failed. Like a pooled connection, it may be fewer than at the baseline and not more. Alternative: to leave it out of the count, which would hide one that leaked.
  - **What runs.** Every one of the 13 providers passed a short cycle, and `events-outbox`, `sql-postgres`, `kek-local-file` and `http-server` passed ten cycles of a minute with all seven bounds, once a delivery read no backlog (the note after this one): 60,000 of 60,000 operations of each completed. The other nine did not run so long. Before that repair three of the four failed bounds 3 and 4 from the seventh cycle on, and all four failed bound 6 on the heap, by 1.2 to 1.6 MiB where 1 MiB is allowed; after it the heap was 0.02 to 0.5 MiB above the baseline.
  - **The last result came later with each cycle, since `jobs-queue` worked 100 jobs a second at most**, the rate of the load: over the 30 cycles of `events-outbox` the longest time to the last result grew from 2.4 s to 14.8 s of the 30 s that bound 3 allows, and with no restart at all the waiting jobs grew too. The note on step X5 of the exit has the cause and the repair.
- **2026-12-23: what the sixth wave changed beside its cards (decisions 9, 11, 12, 23 and 40).** Decided under the owner's delegation of 2026-12-05.
  - **A delivery reads its own event, and no backlog.** The query for the next event of a subscription, `events_outbox.ack` and `events_outbox.missing()` read every event that the sweep had not taken yet, or that waited: 10,000 to 20,000 of the 20,000 of the test. At the 100 events a second of decision 40 a subscription kept up for about 30,000 events and then fell behind for good. Each of the three now asks for one event through the index of the topic, and `TestCallsReadNoBacklogOnDSN` counts the events that each reads, with and without statistics of the tables. `aiops-test/events-poll` had the same query. `missing()` takes the tenants from the counter table, so the maintenance role of a provider of `events` may read `tenant_seq`, which names no tenant that it does not see in the outbox or saw there; it runs with `jit` off, since the planner takes a table without statistics for a large one, and with `enable_seqscan` off: where the statistics name few topics, the planner looked for the one event from the start of the table, so a subscriber whose topic has no event read the whole outbox twice a pass, as `ledger` and `ledger-two` of `infra-load` did, and `drained()` with it. The first form of the test had one subscriber, whose topic had every event, and passed. ADR-045 takes that setting for a role as a diagnostic alone, since it hides a missing index from every query of the role; this is one function, whose index is there. Alternative: an `ORDER BY seq` in the query, which leaves the choice to the planner again. The files of version 1 are edited in place, as no release has them. Alternative for the tenants: a recursive walk over the primary key of the outbox, which needs no new right and is harder to read.
  - **`TestKilledWorkerOnDSN` after three minutes with no second delivery** was the first failure of that case in another form. On its base, with four CPUs and 20 busy loops for each run, 9 of 10 runs failed: in most the first process ended before it had a subscriber, and in one the other process ended 9 s after its start, so nobody was left to deliver. The process ends with exit 3, since the load deadline of 1 s of the test distribution ends the start of `durable` and the row is required. The limits of the release, which the fifth wave gave that site, repaired both forms; under the same load 10 of 10 runs pass now, with the last event 72 to 80 s after the kill. The hand-over itself had no defect: a client is gone after a minute without a sign of life, and River's rescuer looks every 30 s.
  - **The same case kills beside a process that runs.** It started the other process after the kill, and with 24 busy loops that start alone took 72 of the 180 s, so the case measured a start more than the hand-over. The limit stays three minutes. Alternative: a longer limit, which hides a slower hand-over.
  - **Bound 6 has two rules for what comes and goes**: what varied while the baseline was taken may be there up to the most that was seen, and a pooled connection or the goroutine of a fetch may also be fewer than at a baseline at which it stood still.
  - **The two ledgers can be packed.** `SelfPack` of the exit harness makes them artifacts of the test release (decision 42) and runs `plugin check` first, which refused both: one imported `internal/`, and the other one the first. They import the SDK alone now, have a `bundle.yaml`, and carry the version of the exit, `0.3.0-s3.exit`, at which the module of the release is served. `TestPluginCheckOnEveryPlugin` checks them beside the plugins of `plugins/` and `examples/`. Alternatives: an exception in the import rule for test plugins, which would let the exit prove a check that no author gets; the second ledger as a row of the release only, which leaves decision 33 with one artifact.
  - **An `intercept` with a field that its key does not have fails its row.** The loader ignored it, so a misspelt bound of `metrics` was the default one and nothing said so.
- **2026-12-23: step X5 of the exit, and why the last result came later (decisions 11, 40, 42 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **The cause was a ceiling of `jobs-queue`.** River looks for the jobs of one queue class at most every 100 ms and takes no more of them than the class has free workers, of which there are ten. So a class started 100 jobs a second at most, however short they are, and the load of decision 40 enqueues 100 a second. What waited after a restart was never worked off, and each restart added its own share. In ten cycles of `events-outbox` the jobs that waited grew from 4 to 433, by some 40 in each cycle, the oldest of them was 4.3 s old, and the last result came after 6.6 s. The number of restarts has no part in it: without a pause in the load the same backlog comes from anything that stops a class for a moment.
  - **The client rests 20 ms between two looks**, so ten workers start up to 500 short jobs a second. In the same ten cycles at most ten jobs waited and the last result came after 0.8 to 1.5 s, with no growth. `TestJobsQueueWorksOffABacklogOnDSN` holds a class to working off 600 jobs faster than the load brings them: by the old ceiling they took 5.9 s, and now 1.2 s. A class that has work asks the database up to 50 times a second, and one that is idle asks as before. A handler that comes back for a missing kind or subscriber still comes at half of the workers in 100 ms, so many of them take a tenth of what a class can fetch. Alternatives: 50 ms, the first repair, which gives 200 jobs a second, so what waits takes as long to be worked off under the load as it took to gather; 20 workers in each class, which lifts the ceiling to 200 and lets twice as many jobs of a class wait for the same connections; a lower rate in the suite, which is another load than that of decision 40 and leaves the ceiling to an operator.
  - **A subscription has a ceiling too, and the disk of the database sets it.** It was open in this note, and the note "a subscription acknowledges its events in batches" at the end of this record closes it. The events of one subscription come one after the other, and each waits for three commits, of its handler, of its acknowledgement and of the end of its job. At 100 events a second they have 10 ms together. Measured with four processors for the process and both stores, and a wait added to each flush of the log: with none a subscription keeps up; with 1 ms up to 244 events waited, and were worked off; with 2 ms `events-outbox` passed twice, its last result after 1.0 s and 4.2 s, while `sql-postgres` and `jobs-queue` failed bound 3 with 9,000 events waiting after four cycles; with 3 ms 1,000 waited after 80 s. So this one also grows with the restarts, on a disk that is slow. A hosted runner has delivered 1,000 events at 100 a second to each of two subscribers with 0.1 s to go (`TestEventsOutboxKeepsUpOnDSN`), beside a smaller load than that of X5. An acknowledgement that does not wait for the flush, which a crash of the database turns into a second delivery and no loss, took the 4.2 s to 0.9 s in one comparison. It is not made here, since it is a change of `events-outbox` and not of the exit.
  - **X5** is `TestS3ExitRestart/<provider>` of `test/infra`. It builds the test release, starts the site of the exit without its author, and gives the running kernel container the command of the restart case with `AIOPS_RESTART_PROVIDER` as the only variable of the case, so nothing makes the run smaller; `AIOPS_EXIT_DATABASE` says where the database of the site keeps its data (the note of 2026-12-23 on that). Each provider has a home, stores and a container of its own. After the last cycle the container, its start and its count of restarts are those of before (bound 1). The report stays with the logs of the job, of a run that passes too. Beside it `queues.log` has every 15 s how many jobs and events wait and how old the oldest job is, so a log tells the two ceilings apart, and how long a flush of the log of the database took on average so far. The rows of the two ledgers are those of the bundle: no step of X5 installs an artifact.
  - **The kernel of that site starts twice.** Its pools have the eight connections of the restart case, which are in the DSN of the runtime login, and the harness writes that file as it starts the stores. Alternative: a size in the harness of every exit, which the other steps do not need.
  - **The time.** The job has 120 minutes and `go test` 105 of them for one provider, so that the test keeps the logs before the job is ended. `make s3-exit-restart` without `PROVIDER` takes the 13 in turn, in 300.
- **2026-12-23: steps X1 to X4, X6 and X7 of the exit (decisions 30, 33, 37, 42, 43 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **What has run.** `TestS3Exit` needs a container runtime and runs in CI alone. `TestExitStepsOnTheHost` runs the same steps on the same release and the same signed artifacts, with the server, the `aiopsctl` and the programs of the author as processes on PostgreSQL 16.15 and SeaweedFS. It shows nothing of the containers and their networks, of the builder image, of the image of the remote plugin and of `plugin start`. No CI job runs it: its database has to keep `track_commit_timestamp`, and the exit proves the same with less left out.
  - **X1.** `make infra-suites` left out the suites that need no store, of six providers and of thirteen fakes, and those of `metrics` and `tracer` on `telemetry`. They ran in `make check` alone. They are in its fourth part now, and `TestX1RunsEverySuite` holds the target to every definition, fake and provider of the text of X1.
  - **X7 comes before X6 on the site.** A new subscriber starts at the oldest event that the outbox holds. X6 leaves events that `ledger` refused, and a `ledger` that is installed again for X7 would meet them and never drain. Both cases keep their full content. Alternative: a site for each, which is one more machine and takes X6 off the site that has seen the swaps.
  - **A third-party row needs its artifact on the site** (gate check 10), which the text of X2 and X4 does not name. The order is this. The author runs `plugin check` with the `aiopsctl` of the test release: steps 1 to 5 pass, the suite among them, and step 7 denies the bindings that the release does not have, and nothing else, so the command ends with exit 1. The site builds, signs and uses its distribution and hands the author the build with its `aiopsctl`. On that manifest `plugin check` passes in full, and the author packs and signs. The job pushes the artifact, since the author reaches no registry, and the site installs it, its row disabled, into the running process. Alternatives: `plugin pack` without its gate, which no author has; an author with a way to the registry, which decision 42 excludes.
  - **The operator writes the whole patch into the profile layer and submits it with `plugin enable` of the new row.** The line that disables the old provider composes on its own to no provider, and check 8 refuses it, so the two lines are one generation. For `events` both lines are in the layer; for `blob` the layer has the line that disables `blob-s3` and the directory of the new row, and `plugin enable` adds the third. The refusal comes from the admit step of `reload`, and the home is as it was before the command.
  - **"Checked again at apply"** in X3 is not seen from outside: the exit has no way to put a write between the two checks. `TestEventsSwapOnDSN` holds it, with a write that lands there.
  - **How X3 and X4 read the order.** The databases of a site and of an author keep the time of each commit, and `seq` is compared with it. Each swap also has an event of a second tenant and a transaction that stays open for a second after its emit, before it and after it. `TestEventFaultsOnDSN` plants a break of each kind and requires the query for it, and no other, to name it. The test store of CI keeps no time of a commit; there the id of the transaction stands in for it, since each one of the test begins after the one before it has ended. Alternative: that setting in every test store, which no other case needs.
  - **Both forms of the test stores of decision 37 run on the image path.** In X2 the operator gives `dist build` stores on a network of the run, since the suite of `blob-fs` needs none and the build would have no network; in X4 `dist build` starts its own. In both the test watches the network of the kernel and its stores, which nothing may join while the site builds.
  - **X2 ends where it began**: the site goes back to `blob-s3` and to the kernel of the test release, so the other steps do not depend on it and `Drained()` of the third-party provider is used in a real swap too. Its consumer is a row of `aiops/example-scoped`, which deletes what it keeps on the message `delete`. The load is off during the step: an operation of a process that ends can leave an object, which nothing deletes. One that is cut short by an unload or by a rate of 0 deletes its object now, for two seconds at most.
  - **The two modules are in `test/infra/testdata`**, `blobfs` and `eventspull`, with no `replace` line and no generated file. `TestThirdPartyBlobProvider` and `TestEventsPullSuiteOnDSN` run their tests on the SDK of the checkout, so a change that breaks an author fails before the exit does.
  - **Race-built is the test binary, not the release**: the builder makes the release with cgo off, as every one, so the server and the `aiopsctl` of the exit are what a site would get, and the suites that `dist build` runs are built the same way. The suites of X1 are race-built, and so are the author's own tests in step 4 of `plugin check`.
  - **A run that fails keeps** what every container of each runtime wrote and its state, and the files of the homes without `remote/`, in the directory of the logs, which the job uploads. A step that fails stops no other, and the same is kept three minutes before the time of `go test` ends.
- **2026-12-23: what S4a, S5 and S6a change of this text (decisions 7 and 54).** Decided under the owner's delegation of 2026-12-05. The first cards of those steps are recorded in ADR-065, ADR-066, ADR-067 and the addition of 2026-12-23 to ADR-059; these things here follow them.
  - **The skip of the generated two-tenant case** in decision 7 has ended: `zz_tenants_test.go` runs and asserts for each plugin whose scope holds `process`, and an attestation names no generated test that did not run.
  - **Provisional caps of decision 54 rise with what they hold:** `sdk/def/tenants/v0` from 300 to 800 lines, its fake from 200 to 500 and its suite from 400 to 700, for the keys `tenants`, `authz` and `tenants.Bound` (ADR-065, T01); the fake of `jobs` from 700 to 800, for the record of the calls (T05); `sdk/def/launch/v0` from 1,296 to 1,400 (1,328 used), since the parts of 0.9 that S4a and S6a need and those that S7 needs meet in it; the fake of `fleettemplates` from 400 to 500 (430), for its driver in the two-tenant case; `internal/vet` from 1,500 to 1,600 (1,581), since the dial rule and the rule on the keys of a Spec (ADR-065 decision 5) meet in it; `boot` from 12,900 to 13,100 (12,906), since the clause of S3 on the state that remote code keeps, the gate and the composition of S4a and S6a, and the site layer of an agent profile meet in it. The caps of the new packages are in the text of their step.
  - **`audit` is of S4a and not of S5** (ADR-065 decision 1; the addition of 2026-12-23 on `audit` to ADR-045). Where decisions 2, 6, 11, 14, 15, 25 and 35 and the table of what S3 leaves out say that `audit`, its participant or its leg of ADR-045 comes at S5, read S4a. `--accept-loss` stays at S5 (decision 31; ADR-066 decision 17). The option not taken is the one in those texts, with `audit` at S5: `tenant-directory` injects it at S4a.
- **2026-12-23: the caps of the packages that later steps add (decisions 19 and 54).** Decided under the owner's delegation of 2026-12-05. Packages of S4a, S5, S6a and S7 that need only merged code are built while S3 closes, on a branch that reaches `main` after S3. None of them is part of the exit of S3. The rules of decision 54 hold for them, and the scope record of each step takes them over.
  - **A raised cap.** The provisional cap of `internal/container` rises from 2,600 to 2,700 lines for the second container of a unit with a network allow-list (ADR-047, the addition proposed on 2026-12-23).
  - **A fixed cap that holds.** `plugins/operations/internal/unit` stays at 300 lines. The writer of the syntax of a unit file, which knows nothing of a remote plugin, is the package `plugins/operations/internal/unitfile`, at 100.
  - **New caps, each provisional:** `internal/egress` 200; `sdk/entity` 200; `sdk/def/dialer/v0`, fake, suite 200, 300, 400, and `plugins/dialer-guarded` 300; `sdk/def/audit/v0`, fake, suite 400, 300, 800; `sdk/def/gateway/v0`, fake, suite 100, 200, 900, and `plugins/gateway-renderer/internal/render` 900; `sdk/def/fleettemplates/v0`, fake, suite 500, 400, 750, and `plugins/fleet-composer` with `internal/composer` 900; the six `plugins/fleet-template-*` 70 each, and 100 for `host-logs`; `sdk/def/llmproviders/v0`, fake, suite 950, 400, 900, `plugins/llm-provider-openai-compatible` with `internal/wire` 700, and `plugins/llm-provider-replay` 100; `sdk/def/internal/queryapi` 450 and `sdk/def/internal/queryreplay` 250; `sdk/def/metricsquery/v0` and `sdk/def/logsquery/v0` 500 each, with a fake of 100 and a suite of 450, and `plugins/metrics-query-http` and `plugins/logs-query-http` 100 each (350, and 150 each, until the config of the two moved into `queryapi`; ADR-028, addition of 2026-12-24); `plugins/command-agent` 200.
  - **A raised cap after the review:** the suite of `gateway` rises from 900 to 1,000, for the case in which a client sends the headers that steer the proxy, and from 1,000 to 1,100 for the authority and the two cases on TLS (ADR-068 decision 32).
  - **A new cap for the lab**, provisional: `lab/eval` with its command `cmd/grade` 1,100. Nothing of it ships (ADR-027 decision 1).
  - **`dialer` is built** with `dialer-guarded` and the dial clause of plugin vet, ahead of the consumer that decision 19 names. Its exceptions are those of ADR-062 decision 30. `aiops-base` has no row of it until S5.
  - **`metricsQuery` and `logsQuery` are built** with `metrics-query-http` and `logs-query-http`, ahead of S8a, the first step with a reader; the bundle `aiops-datasources` of that step has their rows, and no profile lists it yet. ADR-054 names the places of the two dialects, and `07` section 4.3 the methods and the credential.
  - **`llmProviders` is built** with `llm-provider-openai-compatible` and `llm-provider-replay`, ahead of its dispatcher `llm-gateway`, which is built since and a row of `aiops-base` from S8a; no bundle has a row of the two. ADR-012 takes these points over.
    - *The registry has no method that calls a provider.* Its key is open, so such a method would reach a model with no scrub, no meter and no cap (`00:56`, "reachable only through the gateway"). A consumer asks through the key `llm`. Alternatives: a method that takes a proof of the run, which is what `llm` is; a consumer-bound key, which would shut out a provider of a third party.
    - *The guard half of the suite* holds the scrub, the meter, the pause, the lease, the deadline, the cap and the breaker per tenant and row, through a way in that the test of the dispatcher hands to it. The clauses of `07:1505` on the budget, the absent price and the instance key are in terms of `llm`, whose suite holds them.
    - *An overload and a refused request are answers.* `*Overloaded` carries the wait that the upstream asks for, so that the job snoozes for it (`03:510`), and neither error counts towards the breaker. Alternative: both count, and one tenant's wrong model name would shut out its right ones.
    - *The mark of the definition is `no`* until `tools` has its adapter (`07:1221`). `Stream` is a server stream of messages, and the adapter generator, the call path of the kernel side and the Python SDK carry unary calls of strings. The generator refuses a proto beside a definition with no mark, so `llmproviders.proto` lands with the mark, as `audit.proto` does; a test holds every message to types that have a wire form. Alternative: an adapter written by hand, which decision 13 of ADR-063 excludes.
    - *The key of the upstream* is a secret of the row under the tenant of the call, read for each call, so a tenant's own key (P2) needs no other path. With no such secret a call carries no key, for a local server that asks for none. Alternative: a reference in the row config, one key for every tenant.
- **2026-12-23: the exporter and the records of the logger (S7; decisions 3, 6, 18, 52 and 54).** Decided under the owner's delegation of 2026-12-05. `telemetry-otlp` and `log-export` are built, as decision 18 asks for S7.
  - **One exporter that reads.** `telemetry-otlp` reads `metrics.Gather`, `tracer.Finished` and `logs.Since` on timers of its own, one for each signal, and sends it to the receiver of that signal as OTLP over HTTP. The rows that hold the series, the spans and the records are the only queue, and each has a bound already, so a caller takes one lock in its own process and never waits for a receiver. Alternatives: the readers and the batch processors of the SDK, which hold a second copy in queues that drop without a count that a plugin reads; a push from `telemetry` to the exporter, which would couple the calls of every plugin to it.
  - **The records reach it in two steps**, since the kernel writes to one handler that the launcher makes, and `aiops-core` imports no upstream. `launch` 0.9 gains the consumer-bound key `logTap`: `Attach` gives one more handler each record that the handler of the launcher takes, as an effect of the fiber. `log-export` attaches one and keeps the last 4,096 records, each cut to 8 KiB of text, and provides them as `logs`, a new definition of class `C`: an open provider and listed consumers, since a record holds what any plugin wrote about any tenant. A record from before `log-export` is ACTIVE is on the standard error stream alone. Alternatives: `log-export` with an encoder of its own, which is a second exporter; the exporter as the consumer of `logTap`, which leaves `log-export` nothing to do and gives the handler to a row that a site may leave out; a key of class `PC`, which no plugin may want and only need.
  - **What of the SDK it wraps.** The spans go through the SDK and its exporter `otlptrace`, with a client of the row's own, which that exporter is made to take. The records go through the log SDK and `otlploghttp`. The series are encoded by the row in the messages of OTLP. `otlptracehttp` and `otlpmetrichttp`, which decision 52 read, are not linked: each imports `google.golang.org/grpc/encoding/gzip`, whose `init` registers a compressor for every gRPC connection of the process. The init scan refuses it, and decision 36 of ADR-044 adds no entry for another registration without the owner's word. It would also change the remote protocol, whose kernel side ends a session over a message in an encoding that it has no decompressor for (ADR-041). The metrics SDK has no other exporter and no public encoder, so the encoder of the series is about 60 lines of ours over the generated messages. Alternatives: the exception, which is the owner's to give, and with it the two exporters as they are; the generated messages for all three signals, with no SDK, which decision 18 and the addition to ADR-054 do not take.
  - **What a receiver has taken is not sent again.** The row keeps for each address the last span and the number of the last record, over its own restarts. What a receiver did not take is read again, after twice the interval and then twice as late with each further failure, up to 30 s, or as late as a `Retry-After` asks, up to 5 minutes. An answer 400, 413, 415 or 422 is final: the spans or the records are lost and are counted in `aiops_telemetry_lost_total`, with the label `signal`. So is what an answer 200 says was refused, and so are the records that gave way before they were read, which their numbers show. Spans have no number, so a turn of the 1,024 spans gives a warning and no count. A warning repeats what the receiver said, since that names the fault, but no header value of the row that has 8 characters or more, and not the part after the scheme of one either: the warning is a record that the row exports too. A shorter value, such as the tenant id `1`, stays in it, since without its digits no status and no address could be read. So a credential of fewer than 8 characters is not hidden. An answer that never came may hide an export that was taken, and that one is sent twice.
  - **Series are cumulative**, from the start of the process, or from the export before the one that first saw the series or saw it fall. `Gather` gives no start, and no reader of a total does without one. A series whose fiber left is in no later export.
  - **The labels** are those of `00` section 8.1. In a record and a span `plugin` and `tenant` are written by the kernel's side, and an attribute of the same name that a plugin or a remote process adds is dropped. The resource is `service.name` `aiops` with a random `service.instance.id` for each process.
  - **The client is that of `dialer`**, with no proxy and no redirect, since a redirect would take a credential of the row to another receiver. `sdk/def/dialer/v0` gains `Trust`, by which a client trusts the authorities that a row names: plugin vet lets no plugin name the transport, and the gateway of the `dev` compose has a certificate of its own. No variable `OTEL_*` of the environment changes where the row sends, its headers or a value. One adds: the log SDK puts the attributes of `OTEL_RESOURCE_ATTRIBUTES` beside those of the row into the resource of the records, and has no option against it.
  - **`telemetry-otlp` is a row of `aiops-base`, disabled**, with a collector on the same host at the standard port as its receiver. No text says which receivers a site has, and the write routes of the gateway take the token of an agent (`04` section 4). A site names each address and its headers and enables the row. `aiops-base` has no row of `dialer` until S5 closes, and the exporter waits for it until then. Alternative: enabled with no address, a row that does nothing and says so nowhere.
  - **A correction of decisions 18 and 52.** v0.20.0 of `otlploghttp`, the version that requires v1.44.0 of the SDK, raises one indirect module: `google.golang.org/genproto/googleapis/rpc` from 20260523 to 20260526, in the root module and with it in `sdk/remote` and `sdk/remotehost`. Every file of the two is the same byte for byte. The log SDK and that exporter have an entry of their own. The exporter imports a service package of OTLP, and with it grpc-gateway, which sigstore-go links already. The entry `opentelemetry-proto-collector` had the verdict `replace-or-rebuild`, which bans them from every artifact. It has `ok` now, still with no importer, so U2 refuses them to our code as before and no module file of ours gains grpc-gateway for them (the addition to ADR-063).
  - **Note of 2026-12-29.** For three advisories of the OpenTelemetry Go modules the pins moved to v1.47.0, with `otlploghttp` at v0.23.0 and grpc-go at v1.83.2. The log API and SDK are stable since v1.47.0 and stand in the entry `opentelemetry-go`; `opentelemetry-go-log` holds `otlploghttp` alone.
  - **Note of 2026-12-30.** For three more advisories the OpenTelemetry Go pins moved to v1.48.0 and `otlploghttp` to v0.24.0. That exporter now takes its messages from `go.opentelemetry.io/proto/slim/otlp`, so no artifact links the service packages of OTLP, and grpc-gateway is linked through sigstore-go alone. `golang.org/x/sys` moves to v0.50.0 with them, also in `sdk/remote` and `sdk/remotehost`.
  - **Caps, each provisional:** `sdk/def/logs/v0`, fake, suite 150, 150, 300; `plugins/log-export` 300; `plugins/telemetry-otlp` with `internal/otlp` 800.
- **2026-12-24: external steps, and two caps (S7; decisions 9, 26 and 54).** Decided under the owner's delegation of 2026-12-05.
  - **`external` entries are admitted**, with `stack-provisioning` as their first declarer, as decision 26 has it (ADR-042 decision 11 and ADR-048, their notes of this day). `durable` 0.2 gains `Performed` on the open key and `Cleared` on `durablePurge`. Decision 9 takes a reconciler of a kind from the provider of the key of that name; `external` names no key, so `Declare` refuses it, where it asked before for a key that no definition has.
  - **The ledger of `durable` is a package**, `plugins/durable/internal/ledger`, with a provisional cap of 600 lines: the core stood 14 lines below its own, which stays at 2,800.
  - **`plugins/stack-provisioning`** with `internal/stores` gets a provisional cap of 500.
- **2026-12-23: a subscription acknowledges its events in batches (decisions 11, 12, 40 and 54).** Decided under the owner's delegation of 2026-12-05.
  - **What was open.** Each event of a subscription waited for three commits one after the other: that of its handler, that of its acknowledgement, which also enqueues the job of the next event, and that of the end of its own job. With 2 ms added to each flush of the log a subscription went through 110 events a second, where the load of decision 40 brings 100, so what waited after a restart was never worked off.
  - **An attempt goes on to up to ten events at a time.** It calls the subscriber with them one after the other, and one transaction acknowledges those that are through, ends their jobs and enqueues the jobs of the next ten. It does so when the ten are through, when one fails, when the subscriber unloads, and once it has called the subscriber for 50 ms, or for four times as long as the acknowledgement before it took where that is more (a note of 2026-12-24 below), so a slow handler has each event acknowledged as before. When nothing waits behind an event, the batch is that event. The acknowledgement waits for the flush, as every commit of the row does. An unload of the row itself, or of a row that it needs, acknowledges nothing: `sql-postgres` admits no commit of a row that unloads, so the attempt ends there and logs no warning, also when the unload begins while the acknowledgement runs (2026-12-24).
  - **Measured**, with a handler that commits, in events a second of one subscription, over two runs of 300 events, with a batch that ended after 50 ms on every disk:

    | Added to each flush | Before | The acknowledgement alone does not wait | Neither does its transaction with the enqueue | Batches, taken |
    |---|---|---|---|---|
    | 0 | 259 to 272 | 400 to 429 | 400 to 431 | 528 to 664 |
    | 1 ms | 129 to 165 | 142 to 166 | 206 | 332 |
    | 2 ms | 110 to 112 | 108 to 110 | 141 to 145 | 248 |
    | 3 ms | 80 to 84 | 79 to 82 | 108 to 110 | 165 to 192 |
    | 5 ms | 54 | 54 | 75 | 129 to 132 |
    | 10 ms | 29 | 29 | 42 | 69 |

    The restart case of `sql-postgres`, four cycles with four processors: with 3 ms it failed bounds 3 and 4 before, with 5,448 events waiting at the most, and now passes all seven, with 67 at the most and the last result after 0.8 s. With 5 ms it passes too: up to 1,168 events waited after a restart and were worked off, and the last result came after 12.9 s of the 30 s.
  - **Options for the acknowledgement**: (a) batches, as above; (b) an acknowledgement that commits without waiting for the flush, which a crash of the database turns into a second delivery and no loss; (c) several events of a subscription at once; (d) as it was. Taken: (a). (b) gains nothing as it may be done: the enqueue of the next job is in the transaction of the acknowledgement and has to wait for its flush, so in a transaction of its own it takes the place of the flush that was saved. With the enqueue left unflushed too it reaches 100 events a second up to 3 ms and no further, since the handler and the end of the job still wait. (c) breaks the `seq` order of `03:107`; several subscriptions run beside each other already. (d) waits for three flushes an event, and (a) for little more than one.
  - **What a batch costs.** A process that is killed, or a database that crashes, has the events of the batch delivered again that were handled and not acknowledged: up to ten where it was one, and still one with a handler that takes over 50 ms and longer than four acknowledgements. So does a restart in place of `events-outbox`, or of a row that it needs, under a backlog: four restarts of `events-outbox` with a handler of 4 ms had 2, 10, 10 and 10 events delivered again. Decision 12 promises at least once, and a subscriber is idempotent on the id of the event. Up to ten payloads of a subscription are in memory at once.
  - **Each event keeps a job of its own** (`03:121`). The job of an event that an attempt goes on to waits for a minute and names, in `after`, the job of that attempt and those of the events between the two. Any of them may be the attempt that delivers the subscription when that job is fetched: the first, or one that took over from it. While one of them runs, for half a second at least, the job is left alone, and looks again after a second. An attempt that ended in this process is no such one, though River writes its end up to a quarter of a second later (2026-12-24): before, the job that took over in that moment waited 5 s, which 2 of 18 hand-overs of a backlog did. `TestEventsOutboxHandsOverOnDSN` delivers a backlog over several attempts and allows no pause over 3 s; the longest was 0.4 to 0.8 s, the time in which a job that is moved to now is found. Alternative: a job for each batch, which was refused with "one job for many events" in the note of 2026-12-22.
  - **`jobs` has `CancelTx(tx, id)`**, `Cancel` in the transaction of the caller, beside `EnqueueTx`; the suite holds every provider to it in O5 and O14. The note of 2026-12-24 on the review of the ninth wave says how it cancels a job that runs. `jobs` stays at 0.1, which is not on `main`. The end of each job in a transaction of its own takes a flush for each, and PostgreSQL lets no two commits that notify flush at once: River notifies of a job that is cancelled and `emit` notifies of an event, so those ends, made beside the deliveries, by one to ten at once, left a subscription at 2.3 to 4.4 flushes an event against 3.4 before. Alternatives: to leave the jobs of delivered events to run out and find nothing, which takes a worker for each event a second time, a minute later; an end of several jobs at once in `jobs`, which has a flush of its own.
  - **After an outage a subscription goes on at once.** When an attempt could not move the job of the next event, since the database did not answer, that job waited out its minute. The relay brings it forward now in its next pass that reaches the database.
  - **The tests.** `TestEventsOutboxDatabaseCrashOnEmbedded` has a server of its own and kills one of its processes, at which PostgreSQL ends all others and recovers from its log, as after an immediate stop. It does so between the handler and the acknowledgement: 11 of 60 events were acknowledged, the 7 that were handled after them came again, none was missing or out of order, and none of the 11 came back. With an acknowledgement that does not wait for the flush the 11 came again, so the test sees the difference. `TestEventsOutboxKeepsUpOnASlowDiskOnDSN` adds 10 ms and then 60 ms to each flush, and allows an event the time of 2.25 commits of its handler and an acknowledgement for every three events. With 10 ms an event took 3.1 to 3.4 commits before the batches, and takes 1.3. `TestAttemptGoesOnOnDSN` holds the jobs and what they name.
  - **What is left.** The commit of the handler remains for each event, so with some 7 ms for a flush one subscription alone is at 100 events a second again, and beside the whole load of X5 with 6 ms already: there the restart case of `tenant-handle` had 4,900 events waiting in its sixth minute and failed bounds 3 and 4. A subscriber that expects more on such a disk has to take several topics. So the exit still rests on its disk, and the note of 2026-12-23 on where X5 keeps its database follows from it.
- **2026-12-23: the full restart runs and the end of the S0 probes (decisions 3, 40 and 49).** Decided under the owner's delegation of 2026-12-05. All 13 providers passed 30 cycles on a shared host with their data in memory. `test/spike/s3/results/restart` has the reports, ADR-059 the limits, which stay, and ADR-034 the lease cost. They ran on commit `24901b3f`, and `README.md` there says what changed since. The four providers that the review of the ninth wave changed ran 30 cycles again on commit `72689864` (`test/spike/s3/results/restart-w9`), and `events-outbox` once more on `c0f2e602`, after its batches changed (`restart-w10`). The five that the strict round changed, `sql-postgres`, `durable`, `kv-postgres`, `jobs-queue` and `events-outbox`, ran 30 cycles again on `73f7c812` (`restart-strict`), and `jobs-queue`, which the closing round changed, with `events-outbox` on `4a777bad` (`restart-close`). A run of all 13 on a dedicated host is owed before 0.1.0. The last two S0 probes are deleted, and `test/spike/s0/README.md` maps each of their cases to its test.
- **2026-12-23: where X5 keeps its database in CI (decisions 37, 40, 42 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **What the first runs in CI said.** X5 passed for all 13 providers in one run. In the next, on the same platform, `events-outbox`, `kv-postgres`, `tenant-handle` and `kek-local-file` failed bounds 3 and 4: every operation was acknowledged and its event came too late or not at all, with 16,000 to 32,000 events waiting at the most. Once the load had stopped they were worked off.
  - **The time of a flush there** is an estimate, since nothing measured it: the rate of the one subscription, held against the table of the note on batches, column "Before". Over the ten minutes of load the four came to 75, 74, 49 and 68 events a second, which is an added 3.5 to 6 ms. In their slowest minute it was 23, 22, 6 and 20 a second, which is over 10 ms and more, while short jobs that need no order waited up to 31 s for a worker too. Some seconds after the load it was 200 to 260 a second, which is about 1 ms. So the disk of a hosted runner changes twentyfold from one minute to the next.
  - **Batches do not carry X5 there with room.** With 6 ms added to every flush and four processors, `tenant-handle` failed bounds 3 and 4 from its fourth cycle on; without batches `kek-local-file` failed them from the first. With 20 ms the warm-up ends the run, since 401 of its 1,500 operations are acknowledged within their 5 s: no platform that commits each operation runs this load on such a disk.
  - **The database of X5 is in memory in CI.** `AIOPS_EXIT_DATABASE=memory`, which the job sets, puts its data on a tmpfs of 4 GiB. `fsync`, `synchronous_commit` and every commit stay as they are, but a flush costs nothing and no crash of the machine is survived. The report names the file system that the container of the database sees, `invocation.json` says that the run tells nothing of a disk, and the case fails when the two do not agree with the variable. No bound, rate or time changes. The object store stays on the disk of the runner: it waits for no flush. **Without the variable the database is on the disk**, which is the form for the run on a dedicated host that is owed before 0.1.0.
  - **Alternatives**: `fsync` off, which is another database than the one of a site; a wider bound 3 or a lower rate, which is another decision 40; a larger runner, which is a cost to the project and has no promise on its disk either; the job as it was, which passes or fails with the disk of the day.
  - **What this leaves to say**: CI shows that a restart in place loses nothing and settles in time, in the containers of a site. It says nothing of the rate that a site reaches on its disk. The table of batches and the owed run do.
  - **Bound 0 failed in one cycle each of `tenant-handle` and `kek-local-file` from the same disk**, and not from the events that waited. The transaction, the job and the leases of the work in flight are held for 0.4 s, 0.2 s of it before the request. Between the two the driver reads the open transactions through the pool of the site, whose connections all waited for a flush, so the request came after their end. The work had opened, or the report would have a note, and the call of the route, which no database holds, was open. **Since 2026-12-24 the work in flight stays open until the request, however late that comes, and 0.2 s after it.** `TestRestartShort/http-server` had failed in the same way, and `TestTheWorkInFlightWaitsForTheRequest` holds it with a reading that takes longer than the hold. The call of the route opens last, since `http-server` ends one whose body does not come. The short cycles have 25 s after the request and not 15, since a request may come late.
  - **Bound 6 of `kek-local-file` was the harness and no leak.** Its heap was 1.27 MB above the baseline, and 1 MiB is allowed. The same case with the events piled up was 0.87 MB above it: 0.57 MB of that was the ledger of the driver, a map that keeps the size of the most that it held, and 0.40 MB the ids of the 6,000 lost operations of the last cycle. Without both the process was 0.09 MB below its baseline. `Cut` leaves a ledger of the size of what stays now, which also takes 0.46 MB from a run that passes, so the bound is nearer to the process. The limit stays.
- **2026-12-24: what the review of the ninth wave changed (decisions 8, 10 to 12, 15, 18, 26, 39 and 43).** Decided under the owner's delegation of 2026-12-05.
  - **`CancelTx` keeps no lock on a job that runs.** It held the row of the job until the caller's transaction ended. River writes the results of all jobs of a client in one statement, so while such a transaction was open no job of that process got its result, came back from a snooze or left for an unload. The lock is given back at once now, and the transaction enqueues a job of `jobs-queue` that cancels the other one: it exists when the caller commits, survives a process that dies there, and carries the tenant and the plugin of the caller, so a purge takes it. It has a queue of its own, `stable_cancel`, since the job to cancel may hold the last worker of its class. So the context of a running attempt ends some milliseconds after the commit, or up to a second. (Since 2026-12-25 within two seconds, by a look at the row: see the reader login.) That the job itself ends with the commit is in the note of the same date on the strict round. Alternatives: the cancellation after the commit in the process of the caller, which a crash in between loses; a table of cancellations that each attempt reads first, which costs every job a query.
  - **A job that waits stays locked** until the transaction that cancels it ends, or it could start before the commit. The leader of River moves the jobs that have become due with a statement that waits for such a lock, so a transaction that cancels a waiting job has to end soon. `jobs` says so.
  - **`CancelTx` finds a job that the same transaction enqueued**, and frees the unique key of a waiting job for the rest of it. `jobs-queue` did so, and the two fakes did not; O14 holds all three. The fake of `jobs` grows by it, and the table of the caps at the S3 exit counts it.
  - **A key of `kv`, a name of `limiter` and a topic of `events` have the rule of a name of `secrets`**: 1 to 512 bytes of UTF-8 with no control character, `ErrKeyRequired`, `ErrRequest` and `ErrTopicRequired`. Each definition has the rule once, which its fake and its providers share. PostgreSQL takes no NUL byte in a text and no entry of an index over 2,704 bytes, so a plugin that passed on the fake got a database error on a site, which in a transaction of the caller ended that too. The revisions of the suites stay at 1, since none of the three is on `main`. The kinds of `jobs` come from the manifest, and its unique keys and schedule ids are stored as bytes and hashed, so they need no such rule.
  - **An error of a provider that the definition does not export stays in the kernel** (ADR-041, its note of this date).
  - **The clause of check 7 on derived names reads an installed plugin too.** `plugin check` names it as not evaluated when a plugin of the release derives the same name, and `plugin gate --against`, install and boot deny the row. A name is cut to 44 bytes with 40 bits of a hash, so two ids can collide: the case has a pair that does. Before, only a distribution that held both was refused, at its build.
  - **The clauses of check 1 on a durable entry** run at every entry point that reads the manifest of an installed plugin in `TestDurableClausesAtEveryEntryPoint`; they had been tested at boot alone.
- **2026-12-24: the bound of a batch follows the disk (decisions 11, 12 and 40).** Decided under the owner's delegation of 2026-12-05.
  - **What was open.** A batch ended once its handler had been called for 50 ms. Where the commit of a handler takes that long, each batch had one event, and each event waited for a second flush: the gain went just where a disk is slowest. With 60 ms added to each flush 59 events took 58 acknowledgements.
  - **How it came out.** `TestEventsOutboxKeepsUpOnASlowDiskOnDSN` failed once in CI, in the job of the exit of run 51390045780, and passed in the same run in part 3 of `infra-suites`: an event took 42 ms, and a commit had taken 13 ms. The case timed the commit before the deliveries, and the disk of a hosted runner changes from one second to the next. On the lab host an event took 35 to 36 ms where a commit takes 22 ms, and 23 ms where it takes 15, both with four processors, so 42 ms is what a disk with some 26 ms for a commit gives. That the disk slowed down between the two parts of the case is concluded from this, since the run recorded no time of a commit during the deliveries. So two things were wrong: the case, which held the deliveries against a commit of another moment, and the bound, which lost most of the gain at that speed: two events a batch.
  - **Taken**: a batch goes on for 50 ms, or for four times as long as the acknowledgement before it took, where that is more, and never past the ten events or the 5 s of an attempt. So the acknowledgements take at most about a fifth of an attempt whatever the disk does, and the bound still does what it is for: a handler that is slow beside its acknowledgement has each event acknowledged. The first batch of an attempt is one event, so each later one has a time to go by. With 60 ms added the 59 events take 10 or 11 acknowledgements, and with 10 ms 299 events take 30, where they took 61 or 62. On a disk that changes from one flush to the next, by up to 30 ms on top of the 10 and with 27 ms for a commit on average, the 299 take 41 to 48.
  - **What it costs.** On a slow disk a handler of between 50 ms and four acknowledgements has several events delivered again after a crash, where it had one. Ten stays the most.
  - **Alternatives**: a longer fixed bound, which is again too short for some disk and has a slow handler repeat more on a fast one; no bound but the ten events, with which a handler of a second repeats ten seconds of work; the time of a commit measured apart, which takes a commit for nothing.
  - **The case** times each commit of its handler, holds the deliveries against those, and counts the waits between two calls that are long enough for a flush. No allowance is wider.
  - **What is left** is what the note on batches says: the commit of the handler remains for each event.
- **2026-12-24: what the close of S3 decides (decisions 1, 3, 27, 33, 43, 45, 47 and 54).** Decided under the owner's delegation of 2026-12-05. The record of the exit is `docs/design/s3-report.md`; `TestReportNamesRealTests` and `TestReportCoversEveryDecision` hold it to the repository and to this ADR.
  - **S3 reaches `main` in one merge.** Decisions 1 and 45 have each group merge on its own, after a round and a CI run on its head. The groups were built in waves of several at once, since most parts of a later group need one part of an earlier one and not all of it, and each wave was reviewed on its integrated head. No commit of the line is the head of one group and of no other. Options: (a) one merge of the whole line, after the strict round and a CI run on its head; (b) eight merges of heads that would have to be put together now, none of which was ever built or reviewed. Taken: (a). What the decisions want of a merge, no open finding and a green CI on the head that merges, holds for the one merge.
  - **The verification of the kernel read** (decision 3). The differential corpus runs on every push, and ADR-034 has the run of the property workload on this line. The call-path gate is owed on the measurement host before 0.1.0, beside the measurement of decision 25. This replaces what the closing text of 2026-12-23 has as open in group 1; CI has run the container paths since. Options: (a) S3 closes with the gate owed; (b) S3 waits for the host. Taken: (a), since the addition is one function that no path of the gate calls, and the later steps change no kernel line without the gate. A miss is a fix of the kernel before the release.
  - **The form of a migration file** (decision 27). The plugins of the release hold the text of each version as a Go literal. A plugin that embeds files does it with `//go:embed` on a package-level variable, which plugin vet admits with the marker `//kernelcheck:allow-var` and a reason, as it does for `plugin.yaml` in the templates. What the leader applies is the same: files by version and mark, which `moduleSchemas` serves. Alternative: an exemption in vet for each embedded variable, which would let one be written to.
  - **Two cases of decision 43 had no test.** `TestNoSwapTakesTheLocalKeyAway` restarts `kek-local-file` in place after a `Wrap` in a running process and has a swap of `kek` away from it refused. `TestThePrivilegedKeysHaveOneConsumer` holds the signed manifest to `aiops/durable` as the one consumer of `migrationSql`, and five more keys to theirs; the gate and the kernel refuse a row that is outside a binding, and nothing had held the binding.
  - **"Everything stays" covers when a job is due** (decision 33), where that is over an hour away. The comparison left the time out, since `jobs-queue` moves that of a job that it withholds, by a minute at the most.
- **2026-12-24: what the strict round of the exit changed (decisions 3, 8, 9, 11, 12, 28 to 32 and 42; ADR-042 decision 3; ADR-061 decision 17; ADR-062 decisions 28 and 29).** Decided under the owner's delegation of 2026-12-05.
  - **A job that `CancelTx` cancels ends with the commit** (decision 11). The transaction enqueues the job that cancels a running one, and that job had to be fetched first. If the attempt ended while the transaction was open, as in a rolling restart, the job waited again at the commit: a worker that came back started it in 5 of 10 rounds, and until then it held its unique key, so an enqueue under that key after the commit was lost with it. A deferred constraint trigger on `river_job`, made by the migrator of `jobs-queue`, now does at the commit what the cancellation of River does: a job that waits is final, and one that still runs gets the mark with which River ends it as cancelled however its attempt ends. No lock is held before the commit. The function belongs to the migration owner and is `SECURITY DEFINER`, since the role at a commit is the caller's. The job stays for what River alone does, to end the context of the attempt. (Since 2026-12-25 its insert is all of it: the process that runs the attempt reads the mark.) `jobs.O14` and `TestJobsQueueCancelsWithTheCommitOnDSN` hold it. Options: (a) as above; (b) `Work` refuses an attempt with an open cancellation, which leaves the unique key taken; (c) the window accepted and named. Taken: (a).
  - **A subscription goes on within seconds of a clean stop** (decision 12). A process that stops while it works off a backlog leaves the job of the next event on its claim of a minute, and what it would write is refused by then. The relay of another process with the subscriber brings the job of an event forward, once, when it has been the head for over a second. The job looks whether the attempt that claimed it still runs, so it takes nothing from one that does. An event that fails has its first retry due by then; where the first two attempts fail within a second, one retry comes early. Two processes with a backlog: 60 s before, 1 to 4 s now where the provider of jobs stops too, and 1 to 7 s where the row stops alone (`TestEventsOutboxGoesOnAfterACleanStopOnDSN`). In the second case the process that stopped the row goes on fetching its jobs and gives them back, so it held the job of the attempt that had ended for a moment now and then; the other process took that for a running attempt, gave the job of the head back too, and had to find it again, up to 9.6 s after the stop. It now asks for half a second before it believes that an attempt runs, as `Snooze` of `jobs` allows. The limit that stayed, over 10 s in about 1 of 200 such stops and pauses at each later slice, is closed by the closing note of 2026-12-24 on jobs that a process cannot run. A killed process still costs about a minute and a half. Alternative: a snooze of the attempt that stops, which does not tell the job of the head.
  - **A durable swap that no process saw is refused** (decisions 29 and 30). `Drained()` was asked in a running process alone, so a swap in the layers of a stopped site took effect at the next start: the data stayed in the old store, the consumers read nothing, and a purge of theirs said that it was done. The process now records in `run/stores.json`, by profile, which plugin provides each durable-class key: as a provider becomes ACTIVE, and at each commit. A boot refuses, before a row mounts, a composition that gives a key a provider without the recorded one; so do `admit` where the recorded one does not run, `plugin enable`, `disable` and `remove` on a stopped site, and `profile render`. The site starts with the provider that has the data and swaps it in the running process, also with a new distribution, which holds both. A key with no provider keeps its record. A row that is renamed is no swap here, since one plugin has one store. `TestKVSwapOfAStoppedSiteOnDSN` and `TestDurableSwapOfAStoppedProcess` hold it. A file that does not read stops the start. What it cannot see: a home that is made anew on an old database, another profile of the home, and a process that is killed in the moment between the start of a provider and the write of the record (the note on the closing round). Options: (a) the file of the home; (b) the registry of `durable`, which `aiopsctl` cannot read on a stopped site and which is known only once the first rows run; (c) a word in the output alone. Taken: (a). ADR-062 decision 28 had left such a file out, as a new format for a warning; it is for a refusal now.
  - **`plugin enable` submits an edited layer** (ADR-061, its note of this date). The exit edits its layers and submits them with `aiopsctl` alone now, the way back of X2 and the switches of the load in X3 and X4 among them.
  - **The operator reads what the database lacks** (decision 28). `sql-postgres` withheld its keys from a plugin without a word, so a wrong `rolePrefix` in that row, or a process with no leader on a database where none had led, stopped a boot with rows that wait for nothing by name. It logs once for each plugin which role, namespace or version is missing, with the name that it looked for, and gives it to the launcher through `AvailabilityRecheck.Withheld`, of `launch` 0.8: it stands in `waitsFor` where the leader names no reason. `TestBootNamesWhatTheDatabaseLacksOnDSN`. Alternative: the log alone, which the diagnostic of a boot does not repeat.
  - **`durablePurge` is provided while the row does not lead**, and answers `ErrNotLeading` with the reason (decision 9). It was withheld, so `plugin purge` in an outage said that the process has no durable row. `durable` stays withheld. Alternative: `reload-socket` reads the rows, which would have to know which plugin leads.
  - **A disabled row of a shipped bundle** counts for a purge, as ADR-042 decision 3 says, whose note of this date has the way out of the composition. The refusal says that such a row counts.
  - **A rotated password takes a restart** (`00` 5.4). A row reads its credential files as it starts, so a running process goes on until its connections turn over and then has each call refused, while it stays ready. The table says it, and the error of a refused password. Options: (a) as above; (b) each new connection reads the reference again, which needs a resolver behind every pool of two rows; (c) a generation restarts a row whose file changed, which compares secrets. Taken: (a) at S3; no requirement asks for a rotation without a restart.
  - **`kv-postgres` checks the key before the ttl**, as the fake does, and `kv.O1` and `kv.O3` hold the order.
- **2026-12-24: what the closing round changed (decisions 11, 29 and 30).** Decided under the owner's delegation of 2026-12-05. The round ran on `63e2eb47`.
  - **A provider is in the record of the stores from when it starts.** `run/stores.json` was written at the verdict of a boot, for the rows that were ACTIVE then, and at each commit. A row that waited for its database at the verdict, or that `restart-policy` brought up later, held data and was in no record, so a swap on the stopped site went through in silence. The launcher now records a provider of the committed composition as it becomes ACTIVE, before the verdict or at any time after it, so a start that is stopped before its verdict leaves its record too. The row of a candidate that `reload` mounts is recorded by its commit, or a rollback would leave a provider in the record that kept nothing. `TestDurableSwapOfAProviderThatStartsLate` and `TestKVSwapOfAStoppedSiteOnDSN` hold it. Options: (a) as above; (b) every active row of the committed composition at the verdict, whatever its state, which refuses the way out of a first start with a wrong provider. Taken: (a).
  - **Another profile of the home is named, not refused.** The record is by profile, so a profile that is copied under another name and changed starts on another store. A process whose profile starts to keep a key with another plugin than another profile of the home warns of it and names both (`TestRunNamesTheStoresOfAnotherProfile`). The warning comes once, as the provider starts, and `profile render` does not say it. Options: (a) as above; (b) a refusal, which stops two profiles that have a database each, as `smoke` and a site may; (c) the case named here alone. Taken: (a).
  - **Two transactions that cancel the same running jobs do not deadlock at their commits** (decision 11). The trigger of `CancelTx` runs once for each job, in the order of the calls, and each run locked its job until the commit was done. The first run of a transaction now locks all jobs that it cancels, by id. It finds them by `inserted_by`, a column of `river_job` with the id of the transaction that inserted the row, since a row that is inserted after a savepoint has another `xmin`. `TestJobsQueueCancelsInOneOrderOnDSN` holds it. Of 120 transactions that cancelled the same 10 running jobs in pairs, in opposite orders, 60 failed before and none does now.
  - **A deadlock stays possible, and the contract says so.** River stores the results of a batch of jobs in one statement that locks them in an order of its own, so a transaction that cancels many running jobs while they end can meet it. Before this repair the round saw one deadlock in 324 transactions of 40 such jobs, and took River for the other side; after it 238 had none, which proves nothing. `CancelTx` on jobs that wait locks each at its call, so two transactions that cancel the same waiting jobs in different orders can meet too. PostgreSQL ends one of the two, which rolls back as a whole, and `CancelTx` says that its caller may run it again. Options: (a) the word of the contract; (b) the trigger catches the deadlock and tries again, which gives back only the locks of that try and not those of the caller; (c) a change of River's statement, which the unmodified library rules out. Taken: (a).
- **2026-12-24: the caps of S8b, and what its rows found in S3 (decisions 27 and 54).** Decided under the owner's delegation of 2026-12-05. The rules of decision 54 hold for the caps, and the texts of S8b (ADR-005, ADR-018, ADR-026 and ADR-047, their additions of this day) say what each package does.
  - **New caps, each provisional:** `sdk/def/signals/v0`, fake, suite 1,000, 700, 1,150, and `plugins/signal-core` with `internal/core` 1,650 (1,550 before a row was counted over all tenants); `plugins/signal-ingest-alert-webhook` and `plugins/signal-ingest-generic-json` 200 each, `plugins/signal-ingest-gitops-webhook` 270 and `plugins/signal-ingest-policyreport` 280; `sdk/def/correlator/v0`, fake, suite 100, 200, 200, and `plugins/correlate` 300; `sdk/def/incidents/v0`, fake, suite 200, 300, 300, which `correlate`, `storm-mode` and `compliance` share before `casefile` provides it; `plugins/storm-mode` 300; `sdk/def/compliance/v0`, fake, suite 360 each, and `plugins/compliance` with its core and its catalogue 1,850; `plugins/command-cluster` with `internal/enrol` 500; `plugins/command-agent/internal/cluster` 450, apart from the 200 of `plugins/command-agent`; `plugins/gateway-renderer/internal/files` 200; `plugins/lease-kubernetes` with `internal/lease` 900, `plugins/remediation-executor-kubernetes` with `internal/core` 1,300, `plugins/verify-alert-cleared` 150 and `sdk/testkit/kubetest` 650. The provisional caps of the fake and the suite of `sdk/def/fleet/v0`, which S7 and the revisions of S8b both grew, go from 500 and 850 to 550 and 950. `plugins/command-findings` with `internal/push` gets 1,200, `plugins/command-signals` with `internal/site` 500 and `plugins/command-platform-health` 200; `plugins/command-fleet` goes from 550 to 600 for the revisions of a pipeline, and `plugins/plugin-inventory` from 300 to 400 for the gauge of ADR-021.
  - **The caps of the incidents, each provisional:** `sdk/def/incidents/v0`, fake, suite 560, 600, 560, now that `casefile` provides the whole of it (540 and 500 before a condition went through a merge); `sdk/def/routing/v0`, fake, suite 120, 120, 150; `plugins/casefile` with `internal/core` 2,800 (2,778, with the views of the dashboards and the withdrawal of ADR-030), `plugins/router` with `internal/core` 550 (490), 800 since 2026-12-25 (749, with the order of the notices and the actions, ADR-066), and `plugins/command-incident` with `internal/site` 500 (451).
  - **The caps of an investigation, each provisional (2026-12-24):** `plugins/context-pack` with `internal/pack` 500 (456, with the runbooks that `content` matches; it was 400 at first) and `plugins/rca-contract` with `internal/answer` 400 (371). `sdk/def/incidents/v0` goes from 560 to 800 (714) with the contract of the answer; `sdk/def/changes/v0` and its suite from 650 and 800 to 800 and 900 (706, 795), and `plugins/change-hub` from 1,700 to 1,950 (1,762), with the change candidates.
  - **The caps of the pages, each provisional:** `sdk/def/oncallproviders/v0`, fake, suite 700, 900, 1,050; `plugins/paging` with `internal/core` 1,700, and `plugins/command-dead-man` 150. `plugins/stack-provisioning` with `internal/stores` goes from 500 to 750 (676): it writes the alert router of a tenant (ADR-021 decision 13).
  - **The caps of the external on-call provider, each provisional (S8B-16):** `plugins/on-call-provider-external` with `internal/engine` 750 (695), and `internal/oncallreplay`, the far end of its tests, 950 (908).
  - **The caps of the external harness, each provisional (S8B-15):** `plugins/harness-external` with `internal/process` 850 (798), `internal/harnessreplay`, the far end of its tests, 850 (751), `plugins/tools-mcp-facade` 300 (232) and `plugins/command-harness` with `internal/settings` 450 (348). `sdk/def/harnesses/v0` goes from 1,700 to 2,000 (1,942) and its suite from 1,600 to 1,900 (1,813), with the fallbacks of eight departures and a case for each (ADR-051, the addition of 2026-12-25).
  - **A third-party provider of `jobs` with a migrator** (decision 27) writes what is of its process, and of no tenant, on the pool of `sqlDriver` as `jobs-queue` does, since the generated two-tenant case judges each transaction of `InTx`; and its Spec stands in the package of the plugin (ADR-065 decision 5). The module of `TestThirdPartyJobsMigrator` had neither, so `make builder` failed from the day on which both checks came.
- **2026-12-24: a process leaves a job that it cannot run to the others (decisions 11, 12 and 54).** Decided under the owner's delegation of 2026-12-05. It closes the limit of the note on a clean stop.
  - **The cause.** River reads the kinds of a client once. Where `events-outbox` stopped in a process and `jobs-queue` went on, that process took the jobs of the subscriptions, held each for the time of an attempt and two commits, and gave it back. Which process looked first was chance, at the stop and at each later slice, and two clients of nearly one pace repeat what chance began.
  - **A client asks for the kinds that have a handler here at each look.** `jobs-queue` gives River a driver of its own, which is that of River but for the one call that takes jobs, `JobGetAvailable`, whose parameters name the kinds. A handler counts until its row begins to unload. A job with no handler stays as it was written: nothing takes it, writes it or holds it, and it starts at the next look, within about a second, once its plugin is back, where it could wait 30 s. River stays v0.51.2, linked and not changed. Its driver interface is public Go, but River says that it is not stable and not for others to implement, so the row embeds River's own driver and executor, replaces one method. `TestAClientTakesWhatItCanRunOnDSN` holds that method, and `TestEventsOutboxJobsStayWithTheRowOnDSN`, over a client of River that runs, fails where a River takes its jobs in another way. Read it again with every new version of River.
  - **A kind says too little in two cases**: the plugin runs in the tree of one tenant and not of another, and `events-outbox` runs without the subscriber. The process still takes such a job and gives it back. It then leaves that one job to the others for 2 s, longer than any of them takes to look and the give-back to be written: a look that meets the job takes it and gives it back in one transaction, which no other process sees and which rolls back when there was nothing else. The offer begins with the job, where it was 1.2 s in rounds of 3.6 s by the clock of the process, whose end a job could meet. A job that nobody took is withheld as before, from 2.4 s to 30 s, and offered anew. A process passes over as many jobs as it has workers. One beyond them is withheld from the first look on and offered when it comes again, once there is room: given back at once, as this note had it first, a thousand such jobs at a raised priority took every look of their class, and nothing behind them ran, for any tenant (`TestJobsQueueIdleJobsHoldNobodyUpOnDSN`: a job behind them waits for 0.06 s at the most, where some never ran within 10 s). It costs two processes of which one lacks the handler of a tenant some of what was won: a backlog of 300 and of 1,000 jobs of that tenant is worked off in 11.5 s and 18.5 s, where it took 2.9 s and 6.8 s with the give-back and 7.6 s and 14.2 s before this day (one run each). How long a job has lacked its handler is in the memory of each process and no longer in the metadata of the job, so a process that starts anew offers it more often at first. `SnoozeFor(0)` means "at once, and another process first": in a site of one process the job comes back after 2 to 3 s. `tenant-lifecycle` returns it besides, between the steps and the undo of a tenant, and `signal-core`, for a payload that came again, or an alert whose end was stored, while the job read it: such a payload is read once more 2 to 3 s later there. The definition of `jobs` and its suite stay as they are.
  - **Measured** on PostgreSQL with `-race`, four Go processors on 1 or 2 cores, and 5 or 10 ms added to each flush of the log, half each. Two processes with the subscriber work off 2,500 events of 6 ms; the one at work stops its row, or its subscriber alone, and its `jobs-queue` runs on. In seconds; a pause is a later one of over a second without an event:

    | What stops | | Stops | Median | 90 % | 99 % | Longest | Over 10 s | Later pauses | Over 5 s | Longest |
    |---|---|---|---|---|---|---|---|---|---|---|
    | The row | before | 1,040 | 2.8 | 4.3 | 7.3 | 13.8 | 3 | 1,786 | 68 | 13.5 |
    | The row | now | 1,040 | 2.3 | 3.2 | 3.7 | 3.9 | 0 | 106 | 0 | 1.1 |
    | The subscriber | before | 520 | 0.6 | 2.9 | 6.7 | 13.7 | 1 | 912 | 50 | 18.2 |
    | The subscriber | now | 520 | 0.5 | 1.1 | 1.8 | 2.1 | 0 | 335 | 0 | 2.2 |

    The time that is left after a stop of the row is the second for which the event has to be the head, a pass of the relay, and a look.
  - **Many jobs with no handler** are read and passed over at each look, by the index of River. With 100,000 of them at the highest priority in the same class, one job started after 0.1 s and 300 after 2.1 s, against 0.7 s behind 20,000. Before, each of them was taken once before a job behind it.
  - **Options.** (a) The kinds at each look, by a driver around that of River, with an offer for what a kind does not say; (b) a queue for each kind or row, which `Queues().Add` and `Remove` of River start and stop: the queue is `<cohort>.<class>` by `03` section 8.2 and its workers are those of the class, each queue costs several goroutines and a query a second, and `Remove` waits for the attempts that run; (c) a new client when the handlers change, which ends the attempts and the leadership with it; (d) to wake the process that has the subscriber, by a notification of its own row: River wakes every client of a queue with it, so the race is run again; (e) longer offers, random waits or none, which by a simulation lower the rate at best and leave the tail; (f) a trigger on `river_job` that refuses the claim: the jobs that it refuses use up the limit of the look, so they hold up those behind them. Taken: (a).
  - **The tests.** `TestEventsOutboxJobsStayWithTheRowOnDSN` counts the attempts of a process whose row has stopped, and wants none. `TestEventsOutboxGoesOnAfterACleanStopOnDSN` runs its later slices beside the process that stopped again, which the closing repair of S3 had given up, and stops the subscriber alone in a third case. The bound stays 10 s.
- **2026-12-24: `reload-socket` has left (decisions 3, 30, 32 and 54; ADR-067 decision 11).** The row, its plugin, its client, its two caps and its entries of plugin vet are gone, and so is each Unix socket of the kernel. Where decisions 3, 30 and 32, the tables of files and the caps of decision 54 name the socket, read `plugin-manager` on the internal listener, asked by the operator of the site (ADR-067 decisions 2, 9 and 10). The options are in ADR-062 decision 15 and in the note of this day at ADR-067.
- **2026-12-24: the time of `cmd/aiopsctl/smokeboot` (decisions 36 and 55).** Decided under the owner's delegation of 2026-12-05. With the cases of S5 to S8b the package took 634 s of the ten minutes that `go test` gives it, 358 of them for cases that ran one after the other. The nine longest of those that mostly wait now run beside others, each in a process of its own, and four slots bound them where two did. It then took 431 s, race-built, on the same host and on a server of 400 connections, none of which was refused. `test/dist` took 511 s, all of it in a row, and passed the ten minutes beside another gate, so ten of its long cases run beside others too, four at once: each in a process of its own, since the kernel of these cases is in the process of the test. It took 420 s then, on a host with two other gates. Not chosen, as in the note of 2026-12-23: a longer `-timeout`, and parts by `-run`.
- **2026-12-24: `plugin check` in CI is a job of its own (decision 55).** Decided under the owner's delegation of 2026-12-05. The `test` job was stopped at its 50 minutes on public commit `9439c0b5`, with no failed test: its race tests had grown to 26 minutes, and `make plugin-check`, ten more, was the last long step. It runs in the job `plugin-check` now, with the pinned runtime, the test stores and the switch of ADR-061 decision 62 as before. Where ADR-060, ADR-061 and ADR-063 place it in the `test` job, that job is meant; `TestTheTestJobRequiresStep7` holds it there. Alternative: a longer bound, which hides the growth and makes each run wait for it.
- **2026-12-24: the longer CI jobs may run on temporary runners of the owner (decision 55).** The owner asked for it on that date, since the account has 20 hosted jobs at a time. Where the variable `CI_RUNNER` of the repository is set, the jobs that take more than about five minutes run on the runners with that label, and the short ones and `systemd-units`, which runs a machine of its own, stay on `ubuntu-24.04`; without the variable every job runs there, so the way back is to remove it. Each job gets a virtual machine of its own on Ubuntu 24.04, with four processors and 16 GiB, which is thrown away after it. A pull request of a fork never gets one. The daemon of `make container-runtime` takes a mirror for its pulls from `AIOPS_DAEMON_JSON`; every image is pinned by its digest, so a mirror cannot change one. A pull request runs once, for its own event, and a push runs on `main` and below `ci/` alone; before, each commit of a pull request ran twice.
- **2026-12-24: what the tests of bootWait measure (decisions 9 and 28).** Decided under the owner's delegation of 2026-12-05. A hosted run lost its `test` job in the case of a leader that comes beside an old slow row: the healthy old row was at version 0. The leader was right. The rows that an operation did not bring have one `bootWait` between them, 1 s in that case, so the healthy one had half a second for its roles and its schema, and the machine needed longer. The cases that expect a healthy row made beside a slow one now read what the leader promises, the time that it gives a try and the order of the tries, with a `bootWait` of a minute that nobody waits for. One that has to end a try by its limit has only rows in it that never end, or waits for the loop to make the healthy one. Alternative: a longer `bootWait` in the same cases, which moves the limit and has each of them wait for it.
- **2026-12-24: a download of CI that is cut off begins again (decision 55).** Decided under the owner's delegation of 2026-12-05. A hosted run lost the job of the systemd units when the server closed the transfer of the Fedora image with 533 MB left. Every recipe of the Makefile that fetches a file with `curl` does it through `DOWNLOAD`, which has the retry of `curl` itself: five more tries, for any error. The Node.js archive of the oracle job and the packages of the resolver in the exits do the same. The SHA-256 that is checked after each one stays. `TestDownloadsBeginAgainAfterACut` holds it. Alternative: a transfer that goes on where it was cut, which joins parts that two mirrors may serve.
- **2026-12-24: where `infra-suites` keeps its database in CI (decisions 36, 40 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **What a run of the job `s3-exit` said.** `TestRestartShort/sql-postgres` failed bounds 3 and 4: 1,306 operations were given up while the provider was there, and 154 of the 1,000 new ones were acknowledged at the first attempt. The provider was back after 0.16 s, and nothing that was acknowledged was lost. It is the disk of the runner again, as in the note of 2026-12-23 on X5: the short form has the rate and the bounds of decision 40, and its database was on that disk. With four processors, a race-built test and a wait added to each flush of the log once the load runs, 15 ms gave 1,142 and 281 of 1,000, and 30 ms 1,554 and 5. With the same 15 ms from the start the warm-up ends the run.
  - **`AIOPS_TEST_DATABASE=memory`**, which the jobs `infra-suites` and `s3-exit` set, has `tools/teststores` put the data of the database on a tmpfs of 4 GiB, the mount of X5, which `internal/container` makes for both now. `fsync`, `synchronous_commit` and every commit stay as they are, and no bound, rate or time changes. The restart case reads the file system from the server, names it in `invocation.json` and fails when it is not in memory though the variable says so. Without the variable the database is on the disk: in every other job, in `make check`, and in `make s3-restart-full`, whose evidence is that of a dedicated host.
  - **What this leaves to say**: `infra-suites` in CI says nothing of a disk. A case that is about a slow one adds the wait itself (`TestEventsOutboxKeepsUpOnASlowDiskOnDSN`).
  - **Alternatives**: `fsync` off, a wider bound or a lower rate, which that note refuses; a second server for the restart case alone, which leaves the other cases on the disk, at the price of a second set of stores in the script.
- **2026-12-24: when the restart case asks for its restart (decision 40).** Decided under the owner's delegation of 2026-12-05. No bound or limit of decision 40 changes, and its rate only in the short cycles, whose note says why.
  - **The work in flight ends with the restart, and not by a clock.** It ended 0.4 s after it had opened. Between the two the driver reads the open transactions through the pool of the site, and where the load had every connection the request came after the end: bound 0 failed in `TestRestartShort/http-server`, in `TestLoadDriverRestartsOnDSN` at a fifth of the load, and in the two cycles of X5 that the note on its database names. The driver ends the work itself now, 0.2 s after the request as before. The call of the route opens last, since `http-server` waits 5 s for the rest of a body.
  - **The short cycles have 25 s after the request**, and not 15 s: a request that came late left bound 4 as few as 115 of its 1,000 ids. At their lower rate bounds 2 and 4 need 10 s together, and the rest is for a late request.
  - **At the whole rate the case also measures the machine.** With four processors for the process, the test and both stores the load of decision 40 takes 1.6 of them. Without that much, or with 5 ms for a flush of the log, bounds 3 and 4 fail. In such a run of `kv-postgres` 2,266 operations counted as lost, and every one of the 7,500 had both of its results 3 s after the load: they were late and none was gone.
  - **The test holds the ports of the listeners of the case.** The kernel had given the port of one to an outgoing connection when `http-server` came back. The row gave up and the process ended with exit 5, as it has to. A socket of the test that is bound and does not listen keeps each port from that for the whole case, and the listener can still take it. Alternative: ports below those that the kernel gives out, which another process of the machine can still take.
- **2026-12-24: the jobs of CI with the steps S4a to S7 (decision 55).** Decided under the owner's delegation of 2026-12-05. No test, race flag or time of a test changes with it.
  - **Runners.** The new jobs that take more than about five minutes have the expression of the note on the temporary runners: `race`, `race-long`, `s4a-exit`, `s5-exit`, `s7-exit-host`, `token-load`, `sender-suite`, `charts`, `charts-install` and `collector-validate`, and with them `s1-suites`, which now runs the cells of S5 too. `s6a-exit` and `s7-exit` run a virtual machine and stay on `ubuntu-24.04`, as `systemd-units` does. `TestEachJobHasItsRunner` holds the rule.
  - **The race tests of the root module are two jobs of their own**, `race` and `race-long`. The sum of their packages grew from 2,170 to 3,660 s between the gates of S3 and of S7 on one host, and the `test` job had taken 36 of its 50 minutes. On four processors, beside other work, the whole line took 25 minutes with everything built, and `test/dist` and `internal/builder` 542 and 531 s of the ten minutes that `go test` gives a package. The four longest packages, which `RACE_LONG` names, run two at a time in `race-long`, which took 15 minutes on four processors with everything built and the longest of them 476 s, and all others in `race`. Where an earlier text places them in the `test` job, these two are meant. Alternatives: a longer `-timeout`, which the note on `cmd/aiopsctl/smokeboot` refuses; a longer bound of the `test` job, which leaves the ten minutes as they are.
  - **The database in memory.** `s4a-exit`, `s5-exit`, `s6a-exit` and `s7-exit-host` set `AIOPS_TEST_DATABASE=memory`, as `infra-suites` does: none of their cases is about a disk. `token-load` does not, since its figure is one of the database too.
  - **Bounds.** On the same host the parts of `infra-suites` went from 460 to 590 s to 650 to 980 s, `plugin check` from 226 to 386 s and the tests of the builder from 205 to 296 s. The hosted jobs had taken up to 14 of 30, 19 of 30 and 36 of 60 minutes, so `infra-suites` has 45 minutes, `plugin-check` 50 and `builder` 100, which also builds `aiops-contrib` now. `s7-exit` has 120, so that the 80 minutes of its `go test` end first and leave the logs. The other new jobs keep theirs: `s4a-exit` and `s5-exit` took 2 and 6 minutes on four processors, `charts` 3 to 5 on sixteen, `token-load` 11 of its 40, and `s7-exit-host` 40 of its 80 on four processors, and the first run of `s6a-exit` 23 of 240.
- **2026-12-24: S5, S6a, S7 and S8a meet S8b (decision 54).** Decided under the owner's delegation of 2026-12-05. A call that a definition's `callguard` makes ends with the fiber of its contribution, so the fakes of `harnesses`, `tools` and `chatsurfaces` hand that over, `tools` and `agent-runs` hold their calls with `guard.While` as every other dispatcher does, and the suites of `chat`, `tools` and `paging` run with a deadline of 5 s, longer than the 3 s of its grace, as those of `notifications` do. The provisional cap of `plugins/tenant-directory` with its core rises from 1,100 to 1,150 lines (1,107 used), for the limits of S8b and the site operator of S6a in one view. With the agent runtime and the pages of S8a and S8b joined, that of `plugins/change-hub` with its provider rises from 1,950 to 2,100 (2,065 used), which holds `/v1/changes` and the change candidates. Both waves had built `Behind` of `incidents` (ADR-066); the one of `casefile` that ties a rollback to the incidents of its change in one transaction stays, with the tests of both. On the test distribution, which requires fewer keys than the release, a test of the shipped profiles disables `remediation-executor-kubernetes`, since an executor makes the keys of a write required and their needs are outside that set.
- **2026-12-24: what S8a adds to the packages of S3, and what a build of the release found (decisions 8, 9, 27, 43 and 54).** Decided under the owner's delegation of 2026-12-05. The definitions, the rows and their caps are in the texts of S8a: ADR-053 (`tools` and the read tools), ADR-047 (`tool-mcp`), ADR-051 (`harnesses`), ADR-052 (the loop) and ADR-027 (`eval` and tier V0), in their additions of this day. The rules of decision 54 hold for each cap.
  - **A group row may hold data beside its children.** The committed generation shows it as `Row.Config` of `composition`, for a row of `core:group` alone; the config of a plugin is never shown. The loader keeps its cap.
  - **Gate check 7 refuses a contributor of `harnesses` that reaches the network** (ADR-051), in the gate, in `plugin check` and in the check of an index.
  - **The suite of `harnesses` on a site with `durable`** leaves the rows of the site mounted beside its own. A generation that names none of them has the leader detach their schemas (decision 28), as it should.
  - **Provisional caps that rise after the review of this wave:** `sdk/gate` from 500 to 600 lines, for the chain of ADR-065;
    `sdk/guard` from 200 to 300 (253), for the end of a call behind an unload and the place that is taken before a call (ADR-065, T04);
    `plugins/tool-mcp` with its core from 1,300 to 1,500 (ADR-047 decision 85); `sdk/def/agentloop/v0` from 750 to 800 (ADR-052);
    `lab/run/replay` from 950 to 1,100 (1,088, ADR-027 decision 28), with the rows of the incident and of the content; and
    `plugins/ask-api` from 300 to 400 (320), for a client that does not read and a request under an unload, and the fake of `sdk/def/harnesses/v0`
    from 700 to 800 (703), which reads the content of a pillar (ADR-051).
- **2026-12-24: the reader login (decisions 21, 23 and 27).** Decided under the owner's delegation of 2026-12-05, for the dashboards of S8b (ADR-053 decision 46).
  - **The bootstrap makes a seventh principal, `reader_login`**, the fifth login. It owns nothing and is a member of no role. A session of it is of the tenant `default`, read-only and ended after 30 s for a statement. Where decision 23 counts six principals and four logins, those of the kernel are meant. A site with no dashboards of ours has the login with no password.
  - **It reads views and nothing else.** With the data grants of a schema the applier grants it `USAGE` on the schema and `SELECT` on each view there, at the last version as well. A schema with no view gives it nothing. A view reads as the migration owner, whom the tenant policy of the tables admits by the setting of the session, as everybody. A viewer of the dashboards may send any SQL by this login and may change that setting, so each view also names the tenant `default` itself, behind `security_barrier`. (Since 2026-12-25 the policy holds the login to `default` as well, see below.) `TestAReaderSeesTheViewsAloneOnDSN` holds the applier to it, and `TestEachViewIsOfTheTenantDefaultOnDSN` every view that ships.
  - **Options.** (a) As above; (b) a policy for the reader on each table and `security_invoker` views, which needs `SELECT` on the tables themselves; (c) the login of `sql-postgres` for the dashboards, which writes; (d) a role that a script of each deployment makes, which is the same text in two places. Taken: (a). In hosted `dashboard-sync` needs a view for each tenant, which is for P2.
  - **A zero character in an answer of a model** is written by `casefile` as U+FFFD, since PostgreSQL makes no text of it and one answer would fail the view for all.
  - **It takes no advisory lock and writes no large object** (2026-12-25, decided under the owner's delegation of 2026-12-05). PostgreSQL gives both to everybody, a read-only session among them, and a lock of a session outlives `statement_timeout`. The lease of the leader and the fence of its transactions are such locks, so whoever could send SQL as a viewer could hold up a first start and each migration. The bootstrap revokes the functions that take an advisory lock from `PUBLIC` and grants them to the migration owner and the four logins of the kernel; those that write a large object nobody has. The role of a plugin that needs a lock calls a function of the migration owner in its own schema, as `jobs-queue` does for its buckets. (a) As stated; (b) a replica for the dashboards, which a self-host does not have; (c) the right for each plugin role, which is a grant on the catalog that a purge would have to find. Taken: (a).
  - **The tenant policy holds the login to `default`** (2026-12-25, decided so too). It has a second half: the row is of `default`, or the session is not one of a reader login. A view reads as the migration owner, and `session_user` stays that of the login, so a view with no filter of its own, of a contributed plugin or a later one of ours, shows nothing of another tenant whatever the session sets. What no policy protects a view may not read: the applier refuses, with `ErrRLS`, a schema with a view on a platform table, on a table of another kind or on a view of the catalog, whose rows a viewer would see whole, and one with a view that calls a function that is not of PostgreSQL, since that may read such a table as the owner of the schema. It does not see a view on a base table of the catalog, as `pg_class` is: PostgreSQL records no dependency on what it pins. Such a view shows nothing that the login does not read there by itself. (a) As stated; (b) the applier looks for the filter in the text of the view, which a second branch without one passes; (c) the plugin declares which views are for the dashboards: a role of the kernel has no right to any view, so each one is for them. Taken: (a).
  - **A database from before this day is made anew.** Its tables carry the policy without the second half, which the applier refuses as one that it did not write, and its bootstrap left the locks to everybody. No release had either.
  - **No row takes a command from a channel** (2026-12-25, decided so too). PostgreSQL has no right for `LISTEN` and `NOTIFY`, so every login hears each channel and writes to it. River obeys what comes on its own: a message cancels a running job for good by its number, pauses every queue, or has the leader resign. So `jobs-queue` runs its client with `PollOnly`: it listens to none and reads new jobs, cancellations, pauses and the lead in its tables, which the login cannot write. `TestJobsQueueTakesNoCommandOfAReaderOnDSN` has the login send each of the three. (Since 2026-12-30 the row listens to one channel itself, by which it only looks for jobs sooner: see the note of that date.) The price, measured on the lab host: a job starts 0.37 s after its commit in the median and 0.59 s at the most of 60, where it was 3 ms and 0.77 s; the context of a cancelled attempt ends after 1.1 s and 2.0 s of 25, where it was 3 ms and 13 ms. The intervals bound the first by 1.1 s and the second by 2 s where a worker is free, and a lead that is given up is taken within 6 s. (a) As stated; (b) a listener between River and the channels that lets the doorbell of new jobs through and looks each cancellation up: as quick as before, but River then looks only once a minute for what it did not hear, so a viewer who floods the channel holds a cancellation up for that long; (c) to revoke `pg_notify`, which `NOTIFY` does without. Taken: (a).
  - **What the login still can do.** A viewer hears the doorbell of the outbox, which names a tenant and an event by their ids, and can ring it, by which a relay looks at its table once more. The same holds for the channel of the schema versions, by which `sql-postgres` reads them again and makes the idle connections of a role anew. Either costs work and changes no answer. By the documentation of PostgreSQL, and not tried here, a session that listens and keeps a transaction open while it fills the queue of notifications, 8 GB of them, has each commit that sends one fail until it ends. An open transaction on a view holds up a migration that alters its tables until the `lock_timeout` of that one.
  - **Caps, each provisional:** `sdk/def/annotations/v0`, fake, suite 150, 120, 200 (132, 84, 158), and `plugins/annotator` with `internal/core` 600 (519). `make dashboard-suite` is a CI job of its own.
- **2026-12-25: the caps of the last rows before 0.1.0 (decision 54).** Decided under the owner's delegation of 2026-12-05. Each is provisional.
  - `cmd/aiopsctl/connector`, the scenario of a connector pack, has 1,900 (1,762) and is counted apart from the 300 of `cmd/aiopsctl` with `internal/aiopsctl`, which do not rise (ADR-047 decision 97).
  - `plugins/command-change` with `internal/site` has 650 (567) and `plugins/command-lease` 200 (132). `plugins/change-hub` goes to 2,200 (2,159), the fakes of `approval` and `changes` to 650 and their suites to 1,050 and 1,000 (ADR-066, ADR-019).
  - The suite of `sdk/def/harnesses/v0` goes from 1,500 to 1,600 (1,526): the case of a run that begins again and those of the ends of an answer came from two branches, and each alone fitted.
  - The suite of `sdk/def/oncallproviders/v0` goes from 1,050 to 1,200 (1,116), for a page by a policy that the provider does not have, one whose end it does not take, one whose provider is away, and the one breaker of a row (ADR-055 decision 23).
  - `plugins/agent-runs` with its core goes from 1,200 to 1,300 (1,214), for the queue for a slot (ADR-051), and `plugins/reload-watch-files` has 200 (133, ADR-062 decision 32).
- **2026-12-25: the reviewed S4a to S7 meet S8a and S8b (decisions 11, 54 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **`jobs-queue`** has both repairs of its client: it starts with the queue of the cancellations alone and the others join it, and each of them takes only the kinds that have a handler at the look. The two together have 1,752 lines, for which ADR-065 has the cap. The provisional cap of `plugins/tenant-directory` with its core goes from 1,150 to 1,200 (1,162), with the limits of S8b and the administrators that the config names once.
  - **One instance of a remote plugin serves one tenant** (ADR-065, the review of 2026-12-24), a harness, a tool and a parser of signals too. Their suites, which call for several tenants, run over the proxy of the check runner, and the tests of a run over that of the release are of the tenant `default`.
  - **`paging` and `agent-runs` have no need on `audit`, and `chat-surface-slack` has none on `tenants`**; `03` section 3 says why, and `TestStatefulPluginsFollowTheConvention` holds it.
  - **The job `s8a-exit`** takes more than five minutes, so it has the expression of the note on the temporary runners. The download of the dashboard server begins again after a cut, as every other one.
- **2026-12-25: what a run of CI did twice, and what its longest tests waited for (decisions 40, 42 and 55).** Decided under the owner's delegation of 2026-12-05. No case, race flag, rate or bound changes. Times are of four processors of one host with everything built, unless the text names CI; no run of CI has these changes yet.
  - **The three packages near their ten minutes.** Most of their time was a wait with nothing beside it. A case that has a kernel in the process of the test gets a process of its own and runs beside others, since a hook is a value of the process (`harness.RunAlone`); a skip inside such a case is still seen by the targets that refuse one. `test/dist` went from 467 to 128 s, `cmd/aiopsctl` from 396 to 89 s and `cmd/aiopsctl/smokeboot` from 457 to 228 s, and on two processors the first and the last take 244 and 313 s. The two cases of `smokeboot` that measure a time, and the short ones, run alone as before. The one server holds 276 of its 400 connections at most. Alternatives: a longer `-timeout`, which hides the growth; packages split in two, which share that server all the same.
  - **A manifest is read with expressions that are compiled once.** `boot` compiled one for each word of each manifest, and a gate read each manifest twice, which under the race detector was a large part of each start. The six expressions of `boot/manifest.go` and one of `boot/durable.go` are variables that nothing writes, each with its mark for `plugin vet`. `TestAWordIsReadWithoutACompile` holds it.
  - **`plugin check` in CI had stopped at its 20 minutes** in the run of 2026-12-24, in the step that runs the race tests of `plugins/operations` again. That package took 775 s, most of it scrypt under the race detector for the passwords of throwaway keys. Its tests now share key pairs, of which no two of one test are the same, with the smallest parameters that a reader takes, and the long ones run in parallel: 131 s. One case has a pair of `key generate`. With the two longest checks first and six at once on four processors `make plugin-check` takes 480 s.
  - **`tools/plugingen` runs the suites of a plugin once** for the manifests of `aiops` and of the test binary, which are of one tree: 394 s and not 748. Under `-short` the test of `internal/builder` leaves the same comparison to that step, which `TestManifestParityIsAStep` holds in `make check` and in CI: 93 s and not 565 s beside `test/dist`.
  - **`infra-suites`** runs the cases of one package in a part as one command. Each of the 47 runs of `smokeboot` and `test/dist` had linked its binary again and waited for the one before; there are nine now. The parts went from 843, 875, 1,239 and 856 s to 670, 529, 573 and 529 s.
  - **X1 is the job `infra-suites`, and the job `s3-exit` does not run it a second time.** It took 62 of the 99 minutes of that job, on the same commit, with the same target and settings. `make s3-exit` still runs both. Where decisions 42 and 55 place X1 in that job, the four parts are meant. `TestS3ExitJob` holds it.
  - **X5 has two providers to a job**, which restart one after the other, each on a fresh site, on one test release. The build took 21 minutes of each of the 13 jobs and the ten restarts of one provider 11. There are seven jobs now, of some 45 minutes each where the job builds the release, which is about as long as `s7-exit-host`. Since the same day no job of X5 builds it (see the note on the test release below). Decision 40 has one job for each provider; its rate, its cycles and its bounds hold for each of the two. `TestCIMatrixIsTheProviderList` holds the matrix. Alternative: three providers to a job, which would then be the longest of a run.
  - **Not verified:** the jobs with a container runtime, which only CI has, so two providers in turn in one job of X5 as well.
  - **Proposals**, each of which changes what a text says or needs a word of the owner:
    1. (Done on 2026-12-25, see the note on the test release below.) One job builds the test release for the exits of S2a, S2b and S3 and for X5, ten jobs with some 20 minutes of it each. It needs a new action, `actions/cache` or `actions/download-artifact`, with its entry in the register, and an artifact of a public repository is a publication.
    2. The second phase of a release build runs every suite again, about half of its time. It could take what ran from the first phase of the same process (ADR-020 decision 13, ADR-060 decision 50).
    3. `race-long` and `infra-suites` both run `smokeboot` and `test/dist` with the race detector. If the parts ran the whole packages, `race-long` could leave them out.
    4. Step 4 of `plugin check` runs the race tests of each plugin that the job `race` runs too.
    5. Part 4 of `infra-suites` runs the T3 boot and eight plugin checks of the job `plugin-check` again, and the job `test` the cells of S2b that `s1-suites` runs (ADR-063 decision 37).
    6. The race tests of the operations library no longer need a line and a bound of 30 minutes of their own.
    7. The exits could wait for the jobs `test` and `race`, which ends a run of a broken commit early and makes that of a good one 15 to 20 minutes longer.
- **2026-12-25: the last wave before the release lane (decisions 11, 40, 42 and 54).** Decided under the owner's delegation of 2026-12-05. Each cap is provisional.
  - **One follower of the layer files.** Two branches had built `reload-watch-files`. The one that stays has the launcher compose the layers and compares the digest with what runs (ADR-062 decision 32), so it needs `profileContext` and no path of a home. The other compared the content of three files, by which a command of `aiopsctl` in `dev` made a second generation that changed nothing. The case of the other branch, a change that comes while the row is away, is in the tests of the one that stays.
  - **The queue for a slot and the lease of an instance** meet in `agent-runs`: a run takes its turn first, then the lease of the instance of its harness, which opens one run at a time, and then the slot. One that waits for the instance alone holds no slot and is filed for none.
  - **Caps for the external harness** (ADR-003, ADR-004, ADR-051): `sdk/def/harnesses/v0` from 1,700 to 2,000 (1,950) and its suite from 1,600 to 1,900 (1,813); `plugins/harness-external` with `internal/process` 850 (798), `internal/harnessreplay` 850 (751), `plugins/tools-mcp-facade` 300 (232) and `plugins/command-harness` with `internal/settings` 450 (348). `plugins/agent-runs` with its core has 1,277 of its 1,300.
  - **Caps for the lab** (ADR-027): `lab/eval/accept` 200 (151), `lab/run/live` 1,300 (1,239), `lab/app` 1,000 (956) and `lab/estate/gitserver` 100 (71). The grader with its command keeps 1,100.
  - `plugins/change-hub` with its provider goes from 2,200 to 2,300 (2,204): the refusals of the strict review and the ticket of a request that was cut came from two branches, and each alone fitted.
  - **The release has 130 modules and the test distribution 205.** The three plugins of the external harness are in the second alone, until a recording of its upstream allows the first (ADR-003 decision 4).
- **2026-12-25: the test release is built once for a commit in CI (decisions 42 and 55; ADR-060 decisions 30, 36 and 38; ADR-063 decisions 27 and 37).** Decided under the owner's delegation of 2026-12-05. No test, bound, race flag or suite changes with it.
  - **What the first run with S4a to S7 said.** Run 51674932631 lost `builder`, `systemd-units` and three jobs of `s3-exit-restart`, `sql-postgres`, `http-server` and `jobs-queue`, while each built a release, in a case of `reload`, of `storm-mode` and of `llm-gateway`, and none of them for what the job is for. A release build runs the suites of every first-party plugin in each of its two phases, side by side on four to six processors. One commit had 20 builds of the test release and 51 runs of the suites in all release builds, so a case that fails once in a thousand runs failed one commit in twenty.
  - **One job, `test-release`, builds it**, with all its suites in both phases, on the stores of the job with the database in memory, as `infra-suites` has it. `make test-release` writes one file, a tar, since an artifact keeps no modes. The job hands it on as an artifact of the run, for seven days, and gives its SHA-256 as an output, apart from the file. `s2a-exit`, `s2a-exit-local`, `s2b-exit`, `s3-exit`, the jobs of `s3-exit-restart`, `remote-runtime` and `systemd-units` need that job and take both. No other job has a `needs`, so no short one waits. `TestWhoTakesTheTestRelease` holds that.
  - **What a job asks of the file** (`test/release`, `Given`). It has the SHA-256 of the output. The `aiopsctl` of the release takes the release with `dist use` on an empty home, as a site does: the release key that it carries verifies the signature of the manifest and that of the image. `distribution.yaml` is the manifest so verified. And the sums that the manifest pins for the six modules of the repository are those that the job gets when it serves its own checkout, which are over every file of it but the hidden ones: a release of another commit fails there. A job with none of the four fails, and builds nothing in its place. `TestOnlyTheReleaseOfThisCommitIsTaken` holds each.
  - **The release key stays where it was made.** `release.Build` signs the manifest and the image and then reads every file of the release for the key, in one line or cut as PEM is. The guard of the S2b exit read the release for it before, and still does where the exit builds (ADR-063 decision 28). On a machine that takes the release there is no key that an output could show.
  - **One version.** The exits built the same input at three versions, and `cmd/aiopsctl` at a fourth. They have `v0.0.0-rc.1` now, but for the cases of `make builder` and `make builder-image`: the version of the S2b exit, which the SDK of either language can have (G5-D6), and so have the two ledgers, which `SelfPack` packs at the version of the release. Read it where an earlier text has `v0.2.0-s2a.exit` or `0.3.0-s3.exit`.
  - **Who goes on building, and why.** `builder` builds the test release too, since `TestTestRelease` is about the build: what each phase prints, the pins, the table and the SBOM. `builder` and `builder-image` hold the builder on their machines, on the local path and on the image path, with the shipped table of `dist/dist.yaml`. `s6a-exit` builds `aiops` and `aiops-contrib` in one step with one key, which is the first thing it shows. `charts-install` puts the images of the shipped table on its cluster, and the test release has another table. The clean machine of S2a and the sites of S2a and S3 build their own distributions on the release, in their own containers, as before; such a build runs the suites of what the site adds and none of the first-party ones. And a target that is started by hand with no `AIOPS_TEST_RELEASE` builds the release as before.
  - **What a job no longer finds.** The build of the release had left every module of the build list in the module cache of its machine. Run 51736858251 lost `systemd-units` by that: the target gives the Fedora machine a copy of that cache, read by `file://` with no proxy, and a job that takes the release had fetched only what the programs of the target link, so the `.mod` of one version of the module graph was not there. The target downloads the build list itself now. The others do not depend on it: the exits of S2a, S2b, S3 and S6a fill their module proxy through `test/modsrc`, which fetches the graph and the build list first, and `remote-runtime` and `s7-exit` copy no cache, so what a build of theirs lacks comes from the module proxy of the job. In the same run both of `s2a-exit`, `s2b-exit`, `remote-runtime` and the first job of X5 passed on the release that they took. A step before a machine that fails, and a download that fails, end the recipe, which went on to say what it did not find of a machine that it had not started. `TestARecipeStopsWhereItFails` holds both.
  - **What it costs.** On four processors of a shared host the build took 15 minutes, 916 s; in CI that part of X5 had taken 13.5 minutes before S4a to S7 (run 51355345389), and in the run above more than 16. The file has 864 MB, 362 MB as gzip leaves it, and to take it takes 8 s after the download. For one commit the test release was built 20 times and now twice, and the suites ran 51 times and now 15: two in `test-release`, five in `builder`, two of them without the plugins that need a store, two each in `builder-image` and `charts-install`, and four in `s6a-exit`. That is 18 builds of some 16 minutes less, about five hours of runners. A job that takes the release starts later by the time that it built before, so the longest path of a run stays about as long.
  - **What it changes for who reads a run.** A suite that fails there fails one job, and the 19 that need it are skipped; running the failed jobs again runs those too. GitHub counts a skipped check as passed, so a branch rule that asks for one of the 19 has to ask for `test-release` as well.
  - **The bounds, read against the first run.** Every job ended inside its bound in run 51674932631, by the times of the run. The longest were `s3-exit` with 99 of 240 minutes, `s7-exit-host` 42 of 80, both of `s2a-exit` 35 and 38 of 120, X5 up to 37 of 120, `s2b-exit` 35 of 170, `s6a-exit` 33 of 240, and `infra-suites` 23, `plugin-check` 22 and `race-long` 21 of 45 to 50; the test release was built within them where one is needed. Those that failed early say nothing of their full time: `builder` had taken 36 of its 100 before, and `charts-install`, `s7-exit` and `systemd-units` have not run whole with S4a to S7. (`charts-install` did on 2026-12-25, on a virtual machine of the maintainers with 8 processors, in 23.5 and 25.5 of its 100 minutes; ADR-005 decision 19.) So no bound moves. `test-release` has 50 for a build of about 16 with its suites, of which its `go test` may take 45. In `s5-exit`, `s2a-exit` and `systemd-units` the bounds of the parts together reach or pass that of the job, so a part that hangs is ended there by the job.
  - **Alternatives.** Each job builds without the suites: a release build has no such switch, and one would let a release out whose statements name suites that did not run. The builds run one suite at a time, or with a longer time: the same 51 runs, for longer. A cache by commit: a job that finds none builds, so the count is not held, and a cache says less of where its bytes are from. An image in a registry: the jobs publish nothing outside the run. The job `builder` hands its test release on: it is made last there, and 19 jobs would wait for cases that are not theirs. The module proxy goes into the artifact too: each job serves its own checkout in seconds, and that is what tells it the commit. Only the 13 jobs of X5 share it: the other six fail in the same way.
- **2026-12-25: the jobs with a virtual machine of their own have runners too (decision 55).** The owner asked for it. `systemd-units`, `s6a-exit` and `s7-exit` start a machine, which a temporary runner did not allow, so they stayed on `ubuntu-24.04`. Where the variable `CI_RUNNER_KVM` is set they run on the runners with that label, of the same make and as short-lived, whose processor lets a guest start one. They are a kind of their own because that widens what a job may reach of the kernel of the host, so no other job gets it. `TestEachJobHasItsRunner` holds which jobs those are.
- **2026-12-25: the two notes before this one meet the wave before the release lane (decisions 40, 42, 54 and 55).** Decided under the owner's delegation of 2026-12-05. The repairs of the first CI runs of S4a to S7 and the steps S8a and S8b came from two branches. Where both had changed one thing:
  - **X5 keeps two providers to a job, and takes the release of the job `test-release`.** The reason of the pairs, a build in each job, is gone. What is left is the set-up of each job, the checkout, the download of the release and the pinned runtime, which 7 jobs do and not 13, and the places on the runners: a run has six more to give to its other jobs. (a) As stated; (b) one provider to a job as before, by which each of them ends some eleven minutes earlier. Taken: (a). No run of CI has this form yet; a smaller one ran on the lab host (below). So the release has 13 takers, the seven jobs of X5 and the six others; read that where the note on the release says 19, and 7 where it says 13.
  - **X1 stays the job `infra-suites` alone**, and `s3-exit` takes the release for X2 to X4, X6 and X7. Its bound stays at 180 minutes, since it neither runs X1 nor builds.
  - **No job of S8a and S8b takes the release.** `s8a-exit`, `leg-a` and the cases of `infra-suites` run `aiops` and `aiopsctl` of the shipped table as `go build` makes them, and none goes through `dist use` of a signed release.
  - **The key pairs of the tests of the operations library** were built twice, alike. The form that the callers of S8a and S8b have stays.
  - **`plugins/compliance` with its two packages goes from 1,850 to 1,900 lines** (1,863), a provisional cap: the exceptions and the refusals of a push from S8b, and the decision that waits for its ticket, came from the two branches, and each alone fitted.
  - **The release of S8b was built for the first time here, and did not build**: the builder took the reference connector pack of `examples/` for a plugin (ADR-047 decision 97). No case of `make check` builds a release from the checkout, so only the CI jobs that do would have said so. With that repaired `make test-release` passed on the lab host with 16 processors in 7.5 minutes, both phases with every suite. The file has 1.36 GB now, and had 864 MB before S8a. On it `TestExitRestartOnTheHost` restarted `limiter` and `blob-s3`, one after the other as in a job of X5, twice each and within every bound, with the server as a process of the host and no container.
  - **`make charts-install` passed with S8a and S8b** on 2026-12-25, on a virtual machine of the maintainers with 8 processors: 98 of 98 rows `ACTIVE` after the install and after the upgrade, and the first tenant made through the gateway. No model, no chat and no cluster of others was connected.
  - **What a crash of the database leaves in the hand of an attempt** is acknowledged or delivered again. `TestEventsOutboxDatabaseCrashOnEmbedded` demanded the second, which held as long as the first session that the attempt got from the pool was a dead one. Since `jobs-queue` polls (`PollOnly`, the reader login) its looks replace the sessions within a second, and in 8 of 60 runs the acknowledgement got through: 0 of 60 on S7, and 0 of 60 here with the polls off. Decision 12 promises that no event is lost and none that was acknowledged comes back, and both held in each run. The case asks for that, and that the events in hand go one way together.
  - **`Reload.Audit` stays out**: S8b dropped it, since no row calls it, and the repairs only changed the suite around its case. The case of the judge that leaves keeps the number O10, and O9 is given to no other.
  - **What S8a and S8b had of the defects that were repaired in S4a to S7** is repaired too: three readers of `Enabled` (ADR-065, the note on the gate library), a page that counted attempts that nobody made (ADR-055 decision 23), and an alert router that lost its target while `paging` restarted (ADR-021 decision 13). `context-pack` waits for a ledger and a shelf that it is taking up, so that a run that begins at that moment has the changes in its message; while they are composed and not `ACTIVE` its footer says, as before, that nobody looked.
- **2026-12-25: legs B to F of the release test have a job (decisions 11, 42 and 55).** Decided under the owner's delegation of 2026-12-05.
  - **`legs-b-to-f` takes the release of the job `test-release`**, so it has a `needs` as the takers before it, and where the note before this one says that no job of S8b takes the release, read: but this one. Legs C and D want a release that somebody signed, with the suites inside its `aiopsctl`: a contributor has that and no checkout. The release of `go build`, on which leg A runs, carries neither. Alternative: a build of the shipped table in the job, which is a third one of the same suites for one commit.
  - **Leg A stays a job of its own**, since it measures the hot path and takes no release. The legs are one job, and not one for each: they share the release, and none but C and F takes more than two minutes.
  - **`contrib/signal-ingest-sample` is the second module of `dist/contrib.yaml`.** It has no line in a cap, as `contrib/blob-dir` has none.
  - **Not verified:** no run of CI has the job.
  - **The job hands no stores to its legs** (found on 2026-12-25, when its steps ran on a virtual machine of the maintainers): each leg starts the stores and removes them
    when it ends, so those that a step gave went with leg B, and leg C found a database that was gone. `TestTheLegsStartTheirOwnStores` holds it.
    The job sets `AIOPS_TEST_DATABASE=memory` too, as the others do: a server of the test release has one second for the load of a row, and the first migrations of leg C2 took longer on the disk of that machine.
- **2026-12-25: caps that the repairs after the review of the release raised.** Each is provisional, of S8a or S8b, and none of the fixed ones moved.
  - `plugins/agent-runs` 1,300 to 1,350: the answer at the cap on input and the audit of a key that was revoked (ADR-012, ADR-052).
  - `lab/eval` 1,100 to 1,150: the case that the judge has to refuse (ADR-030).
  - `plugins/tool-kubernetes-read` 1,200 to 1,250: the arguments that it withholds (ADR-053).
  - `sdk/def/changes/v0` 800 to 850: the state of a write that a later change replaced (ADR-066).
  - `plugins/operations/internal/profile` is new with 250 (225): the two files of a profile in a home, taken out of `internal/operations`, which stays at 9,500 with the bundles by their name (ADR-047 decision 98).
- **2026-12-26: the jobs `test`, `race` and `race-long` keep the database in memory too.** Decided under the owner's delegation of 2026-12-05. `TestAStormOnDSN` and `TestEventsOutboxKeepsUpOnDSN` stood still in the same seconds of one run of `race-long`, each on a database of its own in the one server, whose data was on the disk that all runners of a host share. That the disk held them up is a conclusion from this and was not measured. On 2026-12-27 both stood still again in one run, with the database in memory, and two more cases with them: the disk was not the cause, or not the only one. Eight runs of the package on two machines, and runs with six times as much work as processors, did not repeat it; no statement ran for long and no machine stood still in them. The logs have no time on a line, so "in the same seconds" was a guess. On 2026-12-27 the code and all saved logs were read again: nothing shows that a queue stood still, and much shows machines that were several times slower for minutes. In the run of that morning the suite of `tools`, which waits for no job, took 186 s, and one case of plain computing 20 s. `TestAStormOnDSN` was slow before its silence, and counted whole payloads, so that placing a thousand alerts one by one looked like a stall; it counts what is written now. `guard-breaker` rested for 50 ms, less than one call took there. The jobs of `race-long` run one package at a time, since the builder took the processors of the cases that measure a rate. The machines of the eight quiet runs had 8 processors and the runners have 6. That slowness is the cause is a conclusion; for `TestBusyTenantsHoldUpNoOther` it stays open, and no bound of it or of `TestEventsOutboxKeepsUpOnDSN` is raised. A failed case now writes when its jobs were taken, what the sessions of the server wait for and how short the machine is of processors. `infra-suites` runs the same cases with the database in memory. No bound of a case changes, and `token-load` stays on the disk.
- **2026-12-26: an attempt looks at the head again once the one before it has ended.** Decided under the owner's delegation of 2026-12-05. An attempt read the first event that its subscription waits for, then waited for the attempt before it on another process, and called the subscriber with what it had read. Where that attempt had meanwhile acknowledged the event and gone on, the event came again, behind later ones. At least once allows a repeat, but not one of an acknowledged event with no crash, and the order was wrong. (a) As stated: one more read, for a job that names an attempt before it alone; (b) the read inside the wait, which holds a transaction as long. Taken: (a). `TestAnEventThatWasTakenMeanwhileIsNotDeliveredOnDSN` holds it. It fits the one run of the full gate in which a handler of 75 s was called once more after the test had counted its calls, and kept two fibers from draining; that run left no record that proves it.
- **2026-12-29: CI for a pull request from outside (decision 55).** Decided under the owner's delegation of 2026-12-05.
  - **Two tiers.** The job `changes` reads the paths of a pull request (`scripts/ci/changes.py`). One that changes documents and community files alone runs the jobs whose tests read those: `hygiene`, `test`, `race`, `race-long`, `s1-suites` and `oracle`, which have no condition and wait for nothing. Everything else runs every job, and so does a push, a path that no list names, and `docs/install/self-host-full.md`, whose values the job `charts` alone renders. The jobs that a tier leaves out have a `needs` on `changes`; the note of 2026-12-25 on the test release says that only those that take the release have a `needs`, and that no longer holds.
  - **No third tier** for `CONTRIBUTING.md`, the change log and the issue forms with `hygiene` alone: `test/adr` and `test/failure-matrix` read every Markdown and YAML file of the tree, so such a pull request could be green and break `main`.
  - **One required check, `CI passed`**, the job `gate`. It needs every other job, runs whatever became of them, and fails unless each passed or was left out by its tier. A branch rule asks for this one and for no single job, since GitHub counts a skipped one as passed; that replaces the advice on `test-release` in the note of 2026-12-25. `TestTheGate` holds the jobs against the script. A fork runs its own copy of both, so a change below `.github/` or `scripts/` rests on the review.
  - **A pull request of a bot gets no temporary runner**, like one of a fork: it brings a dependency that nobody has read. The expression asks for the author of the pull request and not for who caused the run, since a maintainer pushes the register entry into it. `TestEachJobHasItsRunner` holds it.
  - **Every push to `main` is run to its end.** Its concurrency group has the id of the run. One group for the branch would keep a single waiting run, so a third merge would drop the run of the second.
  - **The title of a pull request is read** by `hygiene`: it becomes the commit on `main`, so it is a Conventional Commit and has no marker by which GitHub skips the run. A squash message that takes over the text of the commits could still carry one, so the repository has to take the title alone; that is a setting, and nothing here holds it.
  - **Not verified:** no run of CI has this form yet.

- **2026-12-29: chart pull requests, the merge queue and nightly token load (decision 55).** This was decided under the owner's delegation of 2026-12-05.
  - **Three tiers.** `docs` keeps the document checks named above. `chart` adds `charts` and `charts-install`, including a live install and upgrade. Its paths are a list (`CHART` in `scripts/ci/changes.py`): the templates, the values, the rules and the dashboards of the server chart, and the cases of `test/deploy`, with or without documents. A file of the chart that is not on it goes to `full`, as does everything else: the Compose install, the deployment archive or a test of `aiopsctl` reads `connect.sh`, `secrets.sh`, `alert-rules.sh`, the rule on the page path, the notes and the values of `aiops-only`, and a new file has no reader yet.
  - **The queue.** Require a merge queue for `main` in the ruleset and keep `CI passed` required. On `merge_group`, CI runs `full` on each queued pull request, on top of `main` and of what is queued before it, regardless of what the pull request's copy of `changes.py` said. A failure in a check the pull request tier left out cannot reach `main` through the queue: the group's `CI passed` must pass first. Until the queue is required, that failure can reach `main`; a push to `main` still runs all of CI.
  - **Forks.** A fork's pull request gets neither a repository secret nor a runner of ours. Its own copy of `changes.py` decides its tier, but that verdict cannot cut checks from the merge group, whose tier the workflow sets. A change of the workflow or of the script itself goes with the group, so it rests on the review, as the note above says. The group runs on our runners, with the code of an outsider in it, after an approval and before the merge; a push to `main` has run the same code there since before.
  - **Nightly.** On `main`, by schedule or by hand, `token-load` measures 300 tokens a second for five minutes with no pass threshold and keeps its report. A failed run opens or updates one issue; only the reporting job can write issues. This measurement is not part of `CI passed`.
  - **Four processors have to be enough.** A pull request from outside runs on the machines of GitHub with four. In run 52479386435 `internal/builder` reached its 30 minutes there. Earlier runs had reached the 40 minutes of `TestDistBuildSignAndUse`, on a runner of ours, and the ten of `smokeboot`. A timeout protects against a job that hangs and is no bound on speed, so those within three times of the longest run seen are raised, for a job and for the `go test` in it.
  - **`TestEventsOutboxKeepsUpOnDSN` gets time by the processors**, which changes what the note of 2026-12-26 on the jobs `test`, `race` and `race-long` left as it was: 30 s after the last event on eight and more, 60 s on four, never more. In that run, race-built on four, about 34 of 1,000 events were missing at each subscriber after 30 s, at some 20 events a second by its queue: an estimated two seconds short. With 45 s a machine a quarter slower would fail again. The fault that the bound is for, one job after the other at ten a second, takes 100 s for the 1,000, so 60 s still shows it.

- **2026-12-29: one full run for a pull request, in the merge queue (decision 55).** The queue does not put pull requests together into one build: it starts a run for each, and "merge limits do not combine `merge_group` builds" (GitHub's page on managing a merge queue). A change of the tier `full` would run everything three times, on the pull request, in the queue and on `main`, at some 790 runner-minutes each. All of this but the label below applies only while the variable `MERGE_QUEUE` of the repository is `on`. Set it when the ruleset requires the queue and `CI passed`, and remove it before the queue goes: without the queue, `quick` is all that would stand before `main`.
  - **On the pull request, `quick` in place of `full`:** the jobs of `docs`, and `plugin-check`, `python`, `templates`, `rule-lint` and `dashboard-suite`; `quick-chart` adds `charts` and `charts-install` when the change touches what they read. The race tests and `plugin-check` boot the platform on PostgreSQL. The label `full-ci`, which takes triage rights, asks for `full`, with the queue or without. GitHub starts a run for any other label too; it skips every job, reports nothing named `CI passed` and stops no other run.
  - **On `main`, `verified`:** `hygiene` alone, when a run of `ci.yml` for the event `merge_group` passed on the same commit or on the same tree. That the queue pushes the very commit it tested is seen in practice and not documented, so the tree counts too: its id names the content of every file. No answer, an unclear one or none within two minutes means `full`. The job `changes` alone reads the runs, with `actions: read`. A push below `ci/` stays `full`.
  - **A fork's pull request stays `full`.** GitHub passes no variable to it (its community discussion 44322), so its run cannot see that the queue is on. If that changes, it runs `quick` like any other.
  - **What the review has to protect.** The queue and `main` take no tier from the classifier of the pull request, and the lookup is the copy of the commit before. But a run follows the `ci.yml` of its own commit, in the queue too, and the gate is its `changes.py`. A change of `.github/workflows/` or of `scripts/ci/` can therefore switch any check off, and only the review stops it.

- **2026-12-30: kernel and bootstrap tests on PostgreSQL 18.7 (issue #49).** This was decided under the owner's delegation of 2026-12-05.
  `postgres-18` runs in `quick`, `quick-chart` and `full`, including in the merge queue. It checks the server major first,
  then runs the bootstrap file and role checks, SQL providers, durable migrations, leader and purge, jobs, KV, outbox,
  dashboard reader views, the shipped dev and first-boot cases, and the SQL test engine and driver cases.
  Issue #49 asks for a green run on each pull request that touches code. One selected job avoids running all four
  infrastructure parts twice. It aims for ten minutes on four processors and runs without `-race`;
  the PostgreSQL 16 jobs keep the race runs.
  The Compose default, the embedded engine and `global.database.majorVersion` stay on 16.
  The exits and chart installs do not run on 18.

- **2026-12-30: a job rings at its commit (decision 11, and the reader login).** Decided under the owner's delegation of 2026-12-05. It changes what the note on the reader login decided of `jobs-queue`, and keeps its reason: no message is obeyed.
  - **What was wrong.** The way from an acknowledged webhook to its incident has two jobs, one of `ingest` and one of `deliver`, and each waited for the next look of the client, 0.5 to 1.1 s after the one before. The work of both takes some 20 ms. So two waits of 1.1 s could pass the 2 s that `03` section 6 gives that way, and in run 52576405717 on `main` they did: 2.04 s. The note on the reader login had accepted 1.1 s for one job and did not add up two.
  - **`jobs-queue` listens to `jobs_queue.river_insert`**, on a connection of its own as the relay of the outbox does. River's insert writes the name of the queue there in the transaction of the job, and did so all the time with nobody to hear it. River's client stays with `PollOnly` and listens to none, so no message cancels a job, pauses a queue or moves the lead. Whoever writes to the channel has the row look into its table once more, at most ten times a second for each queue that it works.
  - **How it looks.** River has no call to fetch now, so it asks for jobs every 100 ms, and the row passes that on to the database where the queue rang, where the look before was full, or where the pace of 0.5 to 1 s says so. A site at rest asks its database as often as before. Without the listener the pace alone holds, as before.
  - **Measured** on the lab host in leg A, on both of its sites: 0.07 to 0.20 s from the acknowledgement to the incident, where it was 0.39 to 1.05 s in a run just before the change. An idle process with 17 queues takes 3.1 % of a processor, where it took 1.2 %, and asks its database as often.
  - **Options.** (a) As stated; (b) a pace of 250 ms, which has a site at rest ask its database three times as often and still leaves two waits; (c) the listener of River behind a filter, which the note on the reader login refused for what it does to cancellations; (d) a longer target. Taken: (a).

- **2026-12-30: X5 pins the platform login with the runtime one (decisions 40 and 55).** The measured restart sites now pin the runtime and platform DSNs at 8 connections and a health check of 1 s, so bound 6 does not mistake on-demand growth for a leak. The migration and the role admin refs stay as they are.
