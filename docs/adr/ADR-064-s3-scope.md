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
      writes it into `kv` (`00:339`), as `03:602` says. The clause of `03:602` gains the
      S3 source in group 2. Options: (a) as above; (b) no bucket until S4a. Taken: (a),
      since the bucket is S3's (`03:602`) and (b) leaves the only fairness mechanism
      unbuilt.
    - **ADR-045's replica case** (decided under the owner's delegation of 2026-12-05).
      The jobs suite runs two clients in one process, a handler absent on one and present
      on the other, and verifies eventual progress, as s0-criteria:293-296 probe it; the
      case across replicas is S4b. Options: (a) as above; (b) a multi-replica test at
      S3. Taken: (a); the exit is "on one process".
    - Consumers that prove it: the events provider (`03:107`) and the test load row of
      decision 40.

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
    - Consumer that proves it: `secrets`.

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
    | The platform login | The bootstrap file | `SET`-only, `NOINHERIT` membership in the platform role and in the role of each bound consumer of `platformSql`, the latter granted by the `durable` leader with that consumer's schema; nothing else. Only `sql-platform` connects as it. A `platformSql` transaction applies the caller's own role for the platform tables of its own schema, so `durable` reaches its registry in schema `durable` as its own role and no other consumer reaches it, and applies the platform role only for cross-tenant work |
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
      `03:604` A22). It reads the mounted rows through a minor of `composition`,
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
      decide it; a long plugin id whose derived name stays within 44 bytes; a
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
| `boot` | 10,776 | 11,900 | 12,900 (11,900 + 1,000), provisional |
| `sdk/plugin` | 1,371 | 1,600 | 2,100 (1,600 + 500), provisional |
| `internal/plugingen` | 1,098 | 1,300 | 1,600 (1,300 + 300), provisional |
| `internal/builder` | 4,091 | 4,600 | 4,900 (4,600 + 300), provisional |
| `internal/vet` | 1,271 | 1,300 | 1,500 (1,300 + 200), provisional |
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
| `internal/container` | 1,909 | 2,100 | 2,600 (2,100 + 500), provisional |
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
| `sdk/def/sql/v0` (skipping `driver`, `fake` and `conformance`), `driver`, fake, suite; `sdk/testkit/sqlfake`, its embedded engine | new | new | 800, 1,500, 800, 1,500; 300, 500 |
| `plugins/sql-postgres`; `plugins/sql-platform` | new | new | 2,500; 1,000 |
| `sdk/def/durable/v0`, fake, suite; `plugins/durable` | new | new | 500, 500, 1,000; 2,500 |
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
      the test release, each under a timeout of 120 minutes; `make s3-exit` runs both;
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
