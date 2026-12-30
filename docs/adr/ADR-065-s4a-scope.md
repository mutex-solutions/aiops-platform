# ADR-065: Scope of S4a (tenancy minimum and generations on one process)

- Status: **accepted 2026-12-23 under the owner's delegation of 2026-12-05.** Each point marked **[D]** would have
  been a question to the owner and is decided under the owner's delegation of 2026-12-05, with its options.
  Each decision was read against the architecture texts before it was accepted; the section "What the reading
  changed" lists what the draft had and the texts did not hold.
- Scope: roadmap step S4a (`08-profiles-roadmap-adrs.md` §2.1). It also decides the S4a part of ADR-038.
- Builds on: ADR-064 (S3), ADR-036, ADR-045, ADR-048, ADR-059, ADR-061, ADR-062, ADR-063.
- Citations: `00`, `03`, `07` and `08` are the files of `docs/architecture/` with those numbers.

## Context

The S4a row of `08` section 2.1 and `00` section 7.2 fix what is built and the exit test. This text
decides only what they leave open. Common rules (definition shape, test first, line caps, groups,
review rounds, licence rule) are those of ADR-064 decisions 6, 44, 45, 52 and 54 and are not repeated.

Six facts of the code drive the decisions:

1. `tenant-directory` injects `audit` (`03` section 3) and the exit asks for a restored generation in
   the audit chain, while `audit-chain` is in the S5 row.
2. A fiber provides a key only in the realm of the context it was mounted from
   (`sdk/kernel/context.go`, `frame.provides`), and only the live provider of the owning key writes a scope.
3. `Scope.Audience` admits only listeners that hold the scope and `Unscoped` only listeners that hold
   none, so no audience of the kernel admits "that tenant's tree plus the process-scope rows" (`07` section 3.4).
   A row under an installed artifact holds the origin scope of the loader, so `Unscoped` does not reach it either
   (`composition.Reader.Artifacts`).
4. `loader` holds 1,298 of its 1,300 lines at the end of S3, and its vocabulary refuses the word tenant.
5. A `kv` entry is scoped to the calling plugin, so `tenant-directory` cannot write a bucket rate that
   `jobs-queue` reads, as `03` section 10 A20 and ADR-064 decision 11 say it does.
6. Gate check 1 refuses a platform table without `platformSql` in `uses`, and `tenant-directory` also
   runs on the api role, which holds no cross-tenant role (`03` section 9).

## Decision

1. **`audit` and `audit-chain` are built in S4a, not S5 [D].** (a) Move the definition and the provider;
   (b) build `tenant-directory` and the committer without audit and add it at S5; (c) a test provider.
   Taken: (a). (b) and (c) fail the written exit. The rest of the policy spine stays S5. `00` section 7.2 and
   `08` section 2.1 are edited in the same change.
2. **Key names [D].** `tenants.Key` becomes the key `tenants`, as `07` writes it, and the mint key is
   renamed `tenants.MintKey`. (a) Rename; (b) keep `Key` for the mint. Taken: (a), while few rows use it.
3. **Reserved id `platform` [D].** `tenant_index`, `tenant_tombstone` and `platform_user` carry
   `tenant_id = 'platform'` under forced row-level security. `tenant-directory` joins the `tenantMint`
   binding and mints that id for its own tables only: these three, and its rows of the platform in `write_turn` and `named_admin` (the review of 2026-12-24). The same id stamps the platform audit chain
   and tenant-less outbox rows. (a) As stated; (b) platform tables read through `platformSql`;
   (c) relax gate check 1. Taken: (a): (b) gives the api role a cross-tenant role, (c) removes a
   fence. Tenant create already refuses the id. `00` section 5.1 and `03` section 3 gain the binding entry, and
   `00` section 5.2 the table `tenant_index`, which lists the tenants for a caller with no handle.
4. **How a tenant tree is mounted [D].** `tenant-directory` hands out one scoped child context per tenant
   (`Roots.Tree`, of the key `tenantRoots`, bound to `tenant-trees`). `tenant-trees` mounts its own plugin value there; that fiber isolates the seven bound keys
   and mounts itself once more inside the realm to provide them. The loader mounts a host group from
   that context through `loader/patch-context`. (a) As stated; (b) the scope owned by `tenantTrees`;
   (c) a kernel change. Taken: (a). It needs no kernel edit and leaves `tenant-directory` the only
   writer of the scope. (b) contradicts `00` section 5.1. A probe on the kernel passed under the race detector.
5. **Rows of tenant scope [D].** The launcher marks a row `Scoped` when the manifest's `scope` is
   `[tenant]`; the loader records it and mounts no fiber for it. `tenant-trees` mounts one copy per tenant and
   adds the declaring group's row-level `inject` to the copy's own (`00` section 5.1). (a) As stated; (b) the
   loader fans out itself, which its line cap does not hold. Taken: (a). In detail:
   - **The id.** `00` section 5.1 mounts the child "under the same composed id". The loader keeps one entry per id
     in one tree, so the entry of a copy is `@<tenant>/<row id>`: the composed id, whole, after a prefix that no row
     id can hold, since an id has neither `@` nor `/`. A reader that asks for the row, as `Enabled`, the overlay
     and a registry do, takes what follows the prefix. `00` section 5.1 says so in this change.
   - **A plugin with both scopes** runs at process scope until S4b, when the overlay needs the choice; ADR-048
     decision 22 left this to this text. Its rows are judged as rows of process scope, although that decision reads
     "a prose `scope: tenant`" as a scope that holds `tenant`: read so, gate check 8 would refuse it the process
     form of every key and the absence of a tree the bound form, and no such plugin could use data.
   - **Gate check 8** denies an in-process plugin of tenant scope that takes the process form of one of the
     seven keys with a bound form, by a need, a want or the `inject` of its row. The `inject` of its group is no such
     use: a copy only waits for it. Remote code is not judged by it: it injects no key, its callbacks run under
     the tenant of its connection, and check 9 already refuses a bound view in its `uses` (ADR-048 decision 39). The check
     reads the manifest, which a `When` or a child plugin in the body of `Apply` does not reach, so plugin vet refuses each `kernel.Need` and `kernel.Want` of a key that `Spec.Inject` does
     not list, wherever it stands outside the Spec. It reads the calls and not what mounts them, so a `c.When` or `c.Plugin` taken as a method value hides none. The Spec is the one literal of a `kernel.Plugin` or `plugin.Spec` in the package of the plugin, so vet refuses one whose `Apply` is
     set outside its literal, in any package of the plugin, one with an `Apply` in a package below, and another name for the type: beside such a value the literal of a child plugin would pass as the Spec. A field `Apply` of a type that the plugin declares is none. An exception is a key that a first-party row runs without, where it is provider-bound, since a `Want` of such a key is refused, or where a `Need` would close a ring. `whenAllow` of `internal/vet` is the list, with
     the reason of each: the keys of `durable` for every plugin, `platformSql` and `audit` for `reload` (decision 9), and what later steps added. The proxy and the loader are not judged so, as they take what the manifest and the row of another plugin state.
   - **A group that sets `isolate` or `intercept`** and holds a row of tenant scope, at any depth, is denied by
     check 8, as `00` section 5.1 asks of `profile render`. The two do not reach the copy, and a silent loss of either is
     worse than a refusal.
   - **A required row of tenant scope** is refused at admission. "Required" means ACTIVE before the process is
     ready, and such a row has no fiber in the process; a tenant's own required set is S4b (`03` section 8.1).
   - **A remote row** stays at process scope in a profile with one tenant (one shared instance, `00` section 2.4 W5)
     and is refused by check 9 in a multi-tenant profile, whichever scope its manifest lists, because one
     instance per tenant is S4b.
   - **Composition** lists a marked row among the rows that are not mounted, with a mark (`Row.Scoped`) that a
     disabled one has not. A gate can then tell a listener that each tenant must have from one that is off, which
     "an absent expected listener denies" needs (`07` section 3.4). A second mark, `Row.Denied`, tells a row that boot detached
    from one that an operator disabled (ADR-066 decision 6); a row with both marks is mounted in no tree.
6. **The verdict covers the trees [D].** The `reload` key gains `Judge`, an effect by which a row that mounts
   rows of its own applies and judges them between settle and verdict. `tenant-trees` is the one user.
   (a) `Judge`; (b) commit without judging tenant rows; (c) `reload` needs `tenantTrees`. Taken: (a): (b) breaks
   "every row it changed must be ACTIVE", (c) binds a core row to tenancy.
7. **Audience [D].** (a) One addition to `sdk/kernel`, `Scope.AudienceFunc`, a predicate over the listener's
   context, by a dated addition to ADR-034; (b) no kernel edit: `sdk/gate` dispatches once per audience. Taken:
   (b): the kernel holds nearly all of the lines that its fixed cap allows, and the rule of `07` can be held without it. Under it:
   - `Tenants.Audience` returns a slice: the process-scope rows (`kernel.Unscoped`), the rows under an installed
     artifact (`composition.Reader.Artifacts`) and the tenant's tree.
   - The copy of an artifact's row in a tree holds the origin scope beside the tenant's. The second audience would
     reach it in every tenant's tree, and in the tree of the call's tenant a second time. So the gate, on the
     listener's side and before the plugin's code runs, drops a dispatch whose tenant is not the one of the listener's
     tree, and hears a listener once per check. It also drops one for a row that is not enabled for the tenant.
   - A hook of a gate is not declared `kernel.Scoped()`, since the kernel refuses `Unscoped` on such a hook and
     the process-scope rows are reached with it. `07` section 3.4 has a definition lint and a kernel check refuse an
     `Unscoped` dispatch of a hook that carries tenant data. For a gate `sdk/gate` holds that rule: its hook cannot be
     dispatched but through it, and it refuses an empty audience and a context with no handle. Any other hook with tenant data
     keeps `Scoped()` and both refusals, or is a `gate.Chain` (note of 2026-12-24). `07` section 3.4 says so with `sdk/gate`.
   What (a) would keep and (b) moves is the refusal in the kernel for gates alone; callers are the same under both.
8. **A row's id [D].** The loader attaches `composition.RowInfo` to each row's context as an intercept of the
   open key `composition`; `composition.RowOf(c)` reads the nearest one. `Table`, `Enabled` and gates use it. A scope value
   would hide every row from `Unscoped` dispatches. The loader writes it last, so neither an intercept of the row
   nor a listener of `loader/patch-context` changes it, and gate check 8 refuses a row or a group whose intercept names
   `composition`. In-process code can still write one into a context that it derives, and so misname what it mounts
   there: like the binding maps, this stops a mistake and not hostile code (`08` section 1.6).
9. **The committer (ADR-038, S4a part) [D].** The committer half of `reload` sits in a `When` sub-fiber with a full
   `Need` of `platformSql`, as `03` section 10 A22 assumes: a `Want` of a provider-bound key is refused (`00` section 4.2).
   It takes one advisory lock with a fixed key. A profile with an enabled provider of `platformSql` accepts no
   submission until the lock is held; a profile without one, such as `cli`, works as at S1. A process that
   cannot take the lock drops readiness with a reason that names `composer` and retries. A lost lease drops readiness until
   it is taken again. The key goes to `platformSql`, not `sqlDriver`: the committer owns no schema. What a
   rollback does not revert: durable writes and expand-only migrations made under the failed generation. They stay,
   and the audit record of the restore says so.
10. **The platform form of rule 4 [D].** `EnqueueTx`, `EmitTx` and `AppendTx` accept a `platformSql`
    transaction through one interface of `sql/v0/driver` that both providers' transactions implement, and `jobs` a
    periodic schedule of the platform, registered with no handle by a consumer of `platformSql`, whose runs carry none
    (`07` section 4.4 rule 4; ADR-064 decision 8). The `durable`
    leader grants the platform login `SET` membership in the roles of the participants of `jobs`, `events` and
    `audit`, and of no other. The platform role itself still holds nothing: no S4a consumer reads another schema.
11. **The create saga [D].** `lifecycle_step` holds one row per tenant and saga. A job of class
    `platform.reconcile` waits for the end of boot, requires each row that declares `tenant/create` to be
    ACTIVE, dispatches the hook once in series under the new tenant's handle, and records the step. A
    listener must be idempotent. An error is retried; after the last attempt the saga dispatches again with
    `Undo` and ends `failed`. The kernel runs a chain in one order, so the undo runs in the order of the steps, and a
    listener must not rest its undo on the state of another's. `tenant-directory` writes the record as a listener.
    The tenants to create are row config: `[default]` in every shipped profile, two ids on the test-only profile.
12. **First administrator [D].** Row config of `tenant-directory` names zero or more `{subject, role}` pairs, each written
    once with an audit row, at create or at the first start whose config names it (the review of 2026-12-24); a subject is written `<issuer>#<subject>` (ADR-066 decision 3). (a) Config; (b) a one-time token. Taken: (a): the operator already owns the profile.
13. **Roles [D].** `authz` maps a fixed table: `viewer` (`incidents.view`, `report.view`), `operator` (viewer plus
    `chat.ask`, `incidents.act`, `remediation.apply`), `approver` (viewer plus `approvals.decide`), `tenant-admin`
    (`bindings.write`, `secrets.write`, `approvals.read`), `harness` (`models.use`; ADR-012 decision 14), which is of the key of an
    external harness and of no person, and the platform role `platform-admin` (`platform.users`, and from
    S6a `platform.plugins`; ADR-067 decision 9).
    `approver` and `tenant-admin` do not imply each other. An unknown role or permission denies. `bindings.write`,
    `approvals.read` and `platform.users` are new names; the others are those of `03` and `06`.
    S7 adds `fleet.view`, which `viewer` and so `operator` and `approver` hold, and `tenant-admin`, and
    `fleet.write`, which `tenant-admin` alone holds (ADR-068 decision 35). S5 gives `approver` `approvals.read` too, and adds
    `audit.read`, which `tenant-admin` holds (ADR-066, the addition on P09), and `platform.audit`, which `platform-admin` holds (the addition on P19).
14. **`admin-api` [D].** Bindings, platform users, and the operator's write of a secret, through a new
    consumer-bound key `secretsAdmin`. It dispatches no command, so the guard of ADR-061 decision 39 and the
    two-tenant cases of the suite of `commands` (ADR-061 decision 5) wait for the first caller that dispatches more than once,
    now S6a; `07` section 4.1 names that step. `http-server` gains `tenantMint` and `authz` with the `authz` definition, as
    ADR-064 decision 17 writes, and goes on answering 401 before any handler until `identities` exists (S5).
15. **Bucket rate [D].** `jobs` gains `Limit(ctx, class, rate)`; `tenant-directory` calls it from `TenantLimits`.
    (a) The method; (b) a shared `kv` prefix; (c) an event. Taken: (a): (b) breaks the scope of `kv`, (c) is a cycle.
    `03` section 10 A20 and ADR-064 decision 11, which have the owner of `TenantLimits` write the rate into `kv`, are
    edited with it.
16. **The generated two-tenant test [D].** Fakes with a tenant-facing call embed one call log; fakes that hold
    entry points can drive them. The generated case mounts the plugin, drives every entry point as tenant A and
    fails on any call under another tenant or none. The suites of the two toy registries gain their two-tenant and
    disabled-for-tenant cases with a raised suite revision (ADR-060 decision 43).
17. **Profile tenancy [D].** `profile.yaml` gains `multiTenant: true|false`, default false, the datum check 9 reads
    (ADR-063 decision 47). Like `minStability` it is no row field, so the digest of the tree does not cover it. A gate
    entry point with no profile, or a composition with no remote row, reports the clause as not evaluated.
18. **The tenant of a `secret:` reference [D].** ADR-064 decision 38 leaves it to this text. A reference in the config
    of a process-scope row goes on resolving under `default`, whose fiber every tenant shares; in a profile that has no
    tenant `default` it does not resolve, and the generation is refused as for any other. A reference in a
    row of tenant scope resolves in each copy under the tenant of its tree. Admission checks the config of such a row
    as any other, but for one that holds a secret, which is each tenant's own: it refuses that config only where no resolver
    of `secret` is composed, and the verdict on the trees (decision 6) finds one that does not resolve or decode and rolls the
    generation back. (a) As stated; (b) `platform` for a
    process-scope row; (c) refuse `secret:` in a row of tenant scope. Taken: (a): (b) moves the secrets of
    every S3 site, (c) takes from a tenant's row what `00` section 5.1 has it keep, its credential.

## What the reading changed

| Decision | The draft | The text it met |
|---|---|---|
| 3 | A table `tenant_index` that no text lists | `00` section 5.2 lists the tables of `tenant_directory`; it gains the table |
| 5 | The id `@<tenant>/<row id>` with no word on the composed id | `00` section 5.1, "under the same composed id" |
| 5 | Nothing on a group with `isolate` or `intercept`, on a required row, on remote code under check 8, or on how a gate knows of a row that only trees mount | `00` section 5.1 and 6.1; ADR-048 decisions 22 and 39; `07` section 3.4 |
| 7 | (a), the kernel function, with (b) until then | `07` section 3.4 can be held with no kernel edit. (b) needs the filters on the listener's side, and leaves gate hooks without `Scoped()` |
| 9 | "A `When` on `platformSql`" | `00` section 4.2: a provider-bound key admits no `Want`. The sub-fiber holds a `Need` |
| 10 | No platform schedule | `07` section 4.4 rule 4 and ADR-064 decision 8 name the periodic schedule too |
| 11 | "In the same order" as the way of a compensation | `00` section 5.6 asks for compensation and fixes no order; the text now says what a listener may not rest on |
| 14 | Nothing on `http-server` | ADR-064 decision 17 gives it `tenantMint` and `authz` at S4a |
| 15 | `03` A20 alone | ADR-064 decision 11 says the same and is edited too |
| 18 | Absent | ADR-064 decision 38, "is the S4a ADR's to state" |

## Order

| Group | Cards | May start before S3 closes |
|---|---|---|
| 1 | T01, T02, T03, T04, T05 | yes, all |
| 2 | T06, T07, T08 | on the group 3 line of S3, except T08, on fakes |
| 3 | T09, T10, T11, T12 | T10 and T12 on fakes; T11 for `sql`, `kv` and `sidecars` |
| 4 | T13, T14, T15 | no: S3 groups 4 to 6 |
| 5 | T17, the exit | no |

T01 the `tenants` definition; T02 rows of tenant scope in the launcher, the loader and the gate; T03 the `audit`
definition; T04 the guard and the toy registries on `tenants.Table`; T05 the generated two-tenant test; T06 the
platform form of rule 4; T07 `audit-chain`; T08 `tenant-directory`; T09 `tenant-lifecycle`; T10 `tenant-trees`;
T11 the bound views; T12 the committer; T13 `admin-api`; T14 the `tenants` callback; T15 the convention of `03`
section 3 (`tenants` and `audit` in every stateful plugin) and decision 14 on `http-server`; T17 wiring and exit.

## Exit, made checkable

`test/tenancy/` (`make s4a-exit`, CI job `s4a-exit`) on PostgreSQL, race-built, fails on a skip:
N1 first boot makes `default` and the toy listener ran once, also after a second boot;
N2 a `scope: tenant` toy is ACTIVE in two trees, injects bound keys only, and neither tree reads the other's rows;
N3 a transaction with no handle sees zero rows on every tenant table of the release, `tenant_index` included;
N4 a generation with one failing row, and one with one failing tenant row, is restored and both verdicts are in the platform chain;
N5 a second process on the same database is not ready and names `composer`.

## Additions

- **2026-12-23: the `tenants` definition is whole (T01; decisions 2, 7, 8 and 13).** `tenants` 0.2 serves `tenants`, `authz`
  and `tenants.Bound` beside `tenantMint`, whose Go name is `MintKey`. Decided in it under the owner's delegation of
  2026-12-05:
  - `Authz.Check` takes the subject and the permission. The tenant is the one of the handle, since the identity of a
    tenant is never a string argument (`07` section 4.5); `00` section 4.1 wrote the tenant as an argument and is edited.
  - `ConfigFor` cannot call `sdk/plugin`, which reaches `tenants` through the definitions of `durable` and `sql`. So
    `plugin.Define` attaches the config of a running row to the context of `Apply` as an intercept of the key `tenants`,
    whose config type is the interface `tenants.RowConfig`, and `ConfigFor` reads it there. A row that sets an
    intercept on `tenants` in a layer fails, since no JSON decodes into that interface. (a) As stated; (b) a
    package for the config of its own, which both import; (c) `ConfigFor` in `sdk/plugin`. Taken: (a): (b) adds an
    author-facing package for one value, (c) moves the name that `07` gives.
  - A tenant's fields change only fields marked tenant-writable. Under a list or a map they keep its length and its
    keys, the rule of a commit in place.
  - `Table` knows that a row of tenant scope has a name when a copy of the row has registered it since the activation of
    the registry, or when the row has the name as its id. The composition holds no name of a contribution of a row that
    no process fiber registers, so until the copy in the tenant's tree has been ACTIVE once, the row may have any. It says
    which registries the plugin contributes to (`Row.Registers`, from the manifest), so while such a row is enabled for
    the tenant and was not heard yet, every name that the tree has not is `ErrNotMounted`, and never the contribution of the process.
    (a) As stated; (b) the contribution of the process until the copy registers, which after a restart sends the call of a tenant
    whose own copy fails to what every tenant shares. Taken: (a), as `07` section 4.5 says "never". The price is that one failed
    row of a tenant takes the shared contributions of that one registry from that tenant until the row is up or is disabled for it.
    A copy is heard once it is ACTIVE with a contribution in the registry, under the plugin and the config that the row has in the
    committed generation (`Row.Plugin`, and `Row.Revision`, a hash of the config), which the mounted copy has from its entry in the loader:
    a tree that mounts a copy gives the entry the revision of the row. So the copy of the generation before is not heard for a row whose
    generation is committed before its copy is replaced, and a copy whose `When` still waits with nothing
    registered is not heard, nor is one whose row got another plugin or config; a copy that by its config registers nothing never is.
    A row that boot detached because its module is missing has the scope and the registries of its kept manifest; where none reads
    it may be of tenant scope and hold any name of any registry, as a gate expects it on every gate (ADR-066 decision 6).
    Open: a copy that registers one name in `Apply` and another in a `When` that waits is heard by the first, and the second falls
    through until the `When` has run once. The kernel shows a plugin no fiber that waits, and its snapshots for the launcher do not
    name the fiber that a `When` belongs to, so no reader can tell without an edit of `sdk/kernel`, which is barred. `07` section 4.5 says so.
  - `Table.Add` takes the tenant from the scope of the caller's context, and refuses the context that `Tree` returns, on which the
    fiber of the directory and no row stands.
  - The suite has a part for the provider of `tenantMint` and one for the provider of `tenants` and `authz`. The plugin check
    runs the one that the mount of the plugin names.
  - The mark `remote: callback` of `00` section 4.1 comes with its proto and the proxy (T14). Until then the definition says `no`.
    Built on 2026-12-23, see the callback of `tenants` below.
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/tenants/v0` 800 lines (750 used), its fake 500 (432) and its suite
    800 (753), in the Makefile, `ci.yml` and the caps list.
- **2026-12-23: the generated two-tenant case asserts (T05; decision 16).** `zz_tenants_test.go` calls `twotenants.Run` of
  `sdk/testkit` with the fakes of the cycle test, and no plugin of the tree skips it. Decided in it under the owner's
  delegation of 2026-12-05:
  - The case drives every entry point as `acme` and then again as `globex`. The first pass shows that nothing acts for `globex`,
    as `07` section 8.1 writes. The second finds what a plugin keeps from the first tenant: a handle or a
    context, which gives calls under `acme`; a table that is not keyed by the tenant, or a value read once for all, which leaves
    out calls under `globex`, so each method is called as often in both; and data. For "tenant B sees nothing", an entry point is sent a text that names its tenant, and
    the case fails where that text comes back in an answer to the other tenant or in what is stored for it. In `sql`, whose fake is a
    database, that is read from every table with a `tenant_id` when the plugin has left. A row that is gone by then is not seen.
  - The log is `sdk/def/internal/calllog`. A fake embeds it and shows it as `TenantCalls`, since `Calls` is in several
    fakes the record of the calls with their own arguments (`07` section 8.1). It also keeps the tenant of the entry point whose
    context a call has, so a call under a handle that the plugin minted itself is found.
  - A call is recorded before the fake refuses it, so an ignored `ErrTenantRequired` fails the case. A
    method that its definition admits with no tenant is recorded under a tenant alone: `Allow` of `limiter`, `Record` of `metrics`
    and `tracer`, the calls of the two toy registries, and in `tenants` the list, the platform users and the check of a platform permission.
  - A plugin that injects `tenantMint` may call something for a tenant that it mints by itself, at its mount or in a loop of its own: that is what
    the consumer binding of the key admits, and the case does not judge it. A call that such a plugin makes from an entry point is judged as any
    other where it has the context of that entry point. One that drops the context for a handle of its own, or that joins a
    transaction of such a tenant, looks like what the plugin does by itself and is not found. A plugin without the key fails on any call under a tenant that nothing was driven as.
  - The case waits for the body of each `When` before it drives, and mounts the fake of `durable` beside every plugin that provides
    none: a stateful provider declares its kinds in a `When` on that key, which its Spec does not list.
  - Entry points are what the fakes of `jobs`, `events`, `http`, `commands`, `durable` and the toy registries hold. Each has one second, since a
    handler may wait for its end. What an entry point answers to the text is not judged, so a plugin that does nothing for a text that
    it does not know shows nothing here: its own tests and the suites hold it to the rest. A registry in `Spec.Registers` whose fake cannot
    drive fails the case, and so does one in which the plugin registered nothing. No listener of a hook is driven, as each hook that is dispatched today is one of the platform: the
    fake whose definition owns the first hook of a tenant dispatches it in its `Drive`.
  - The resolver of `secret:` references is not driven, since it acts under `default` whatever the context has (decision 18). A call of `sidecars`
    takes no context, so its fake names a tenant only for a row in a tree, by the scope of the tree (the bound view, T11).
  - `sql-probe` of the test distribution failed the case, as it counted the rows of a tenant table under no tenant. It mints `default` now.
  - The fake of `identities` (ADR-066) drives each verifier with a credential that names the tenant and with no handle, as a request comes in before
    anyone knows its tenant. So a verifier that calls something for a tenant without a mint fails.
  - The definitions built beside it for later steps joined the case when the two lines met. The fakes of `audit`, `dialer`, `metricsQuery`
    and `logsQuery` record the tenant of each call, a dial under a tenant alone, since the platform dials too, and an append to
    a transaction of the platform not at all. The fakes of `fleetTemplates` and `llmProviders` drive what they hold: a template with its defaults and a text that names
    the tenant in each string and list, a provider of models with that text as its prompt and past the guard, which would count the
    refusals of an upstream that no test serves.
  - Provisional caps, as in ADR-064 decision 54: `sdk/testkit/twotenants` and `sdk/def/internal/calllog` 200 lines each (182 and 181 used), and the fake
    of `jobs` 800 in place of 700 (735).
- **2026-12-23: the gate library (decision 7; ADR-066 decision 6).** `sdk/gate` is built on `kernel.Event` with no edit in `sdk/kernel`, and `07` section 3.4
  has its rules. Its provisional cap, as in ADR-064 decision 54, is 500 lines (445 used), in the Makefile, `ci.yml` and the caps list.
  `Enabled` of `tenants` answered false after its provider was released, and this said that no check reads that as a row that is off, since an owner leaves
  before the provider that it needs. Corrected on 2026-12-25: the owner is *disposed* first, but the kernel stops the provider first. A check in between found
  every row off, expected nobody and allowed: 339 of 23,886 checks in 3,000 releases of a directory, with an expected row that was `FAILED`. The gates of
  `approval`, `changes`, `notifiers`, `signals` and `llm` were open to it. A released provider now says what it read last, as one that cannot read does, and true
  for a row that it never read. Decided under the owner's delegation of 2026-12-05: (a) that; (b) the gate asks a second time whether its owner is there, which
  is no answer in that moment; (c) each owner checks it, as `http-server` does. Taken: (a), which holds for every gate and is a case of the suite.
  `Enabled` has a second reader, `tenants.Table`, for which true is the loose answer: it hands the contribution out. A lookup that was under way when the
  directory stopped, or that the database did not answer, gave a row that the tenant had turned off, at the first use of that row by the tenant since the
  directory started. So `Tenants` has `Switch(ctx, row)` too, which is `Enabled` with the error and no answer beside it. `Lookup` asks it and returns the
  error, and `All` lists such a contribution with an `Enter` that reports false, so that the checks on a change count it as one that could not look and never as absent.
  `tenant-trees` is a third reader, which mounted a copy of a row that nobody could read the switch of. It asks `Switch` as well: a copy that stands stays, or comes back with a rollback, no other comes, and the pass is tried again.
  Decided under the owner's delegation of 2026-12-05: (a) that; (b) `Lookup` reads `Record` after `Enabled`, a second transaction for each lookup, and one read
  that fails before one that succeeds goes unseen; (c) `Enabled` with an error in the place of what it has, which each gate would then have to remember for itself. Taken: (a).
  S8a brought three more readers of `Enabled` for which true is the loose answer, and they ask `Switch` too (2026-12-25): `harnesses.KindRows.On`, by which
  a run of a pillar that the tenant had turned off would begin; `tool-mcp`, which would open a session with the credential of a tenant; and
  `tools-mcp-facade`, which would list tools for a harness that is off. Each fails, or passes the tenant over, and is asked again. A chain of listeners (below) goes on
  hearing a row that nobody could read the switch of, as a gate does: the checker of an answer is such a listener, and one that is left out checks nothing.
- **2026-12-24: hooks of a tenant that are no gate (decision 7).** `run/first-message`, `run/answer`, `loop/pre-step`, `loop/tool-result`,
  `llm/route` and `tools/post-execute` are waterfalls over the audiences of `Tenants.Audience` and dropped nobody, so the copy of an
  artifact's row in the tree of another tenant heard a run, could write into its prompt and stop it. Decided under the owner's
  delegation of 2026-12-05:

  | Option | |
  |---|---|
  | (a) `gate.Chain`, a waterfall with the rule of a gate on the side of the listener | One rule in one library for each hook that names more than one audience; a listener registers as before |
  | (b) `kernel.Scoped()` on each of them | Refuses `Unscoped`, by which the rows of process scope are reached, as for a gate |
  | (c) An audience of the rows of artifacts without the copies | The scope of an origin is its id alone, which the stores of a row read, so the loader would write another value for a copy; the row that is off is left |

  Taken: (a). The owner gives each round a context of `gate.For`, which knows which rows are off for the tenant. The two hooks of the
  loop gather their listeners by themselves and ask `gate.Concerns`. The suites of `harnesses` and `agentloop` hold their providers to
  it, on a fake of tenants whose artifact audience is a real one. The provisional cap of `sdk/gate` is 600 lines in place of 500 (512).
- **2026-12-23: rule 4 in its platform form, and the rate of a tenant (T06; decisions 3, 10 and 15).** `jobs`, `events` and `sql`
  are at 0.2, each with suite revision 2. Decided in it under the owner's delegation of 2026-12-05:
  - The interface that both providers' transactions implement is `driver.Participant`. It adds one method to `sql.Tx`,
    `Platform() bool`, which `sql.OfPlatform` reads without the driver. What a participant does with the transaction,
    `driver.Raw` and `driver.As`, are functions of the package and no methods: a plugin that holds a transaction could call
    a method by a type assertion, with no import of the driver that a lint sees. Both providers and the fake share one
    implementation, `driver.Identity`, so the poison of a role that was not given back holds in `platformSql` as in `sql`.
  - In a transaction of `platformSql`, `As` sets the tenant `platform` with the role and the schema and takes all three back. So the
    participant of `events`, and that of `audit`, write under the policy that they have, and the outbox needs no new version.
  - An event of the platform has its own order, subscriptions and acknowledgements, under the reserved id, and reaches every subscriber of
    its topic. The `deliver` job of such an event is of `events-outbox` and runs under the handle of that id, which the relay mints as it mints any; the
    handler of the subscriber gets none.
  - A job of the platform has the empty tenant in its column and waits on `platform.<class>`, for which each worker process has as many workers as for a class of
    the tenants. It has no token bucket. `Cancel` and `Snooze` with no handle reach the jobs of the platform, for a caller
    that injects `platformSql` alone, which is the condition of a schedule with no handle too. Any other caller is refused as before.
  - `Enqueue` with no handle stays refused: a tenant-less enqueue needs the transaction of `platformSql`.
  - `Limit` sets the rate of the buckets of a tenant for the kinds of one queue class, in place of the row config, and `DefaultRate` takes it away. A bucket stays
    one of a tenant and a kind (`03` section 8.2). `jobs-queue` reads the rate from `kv` at each start of a job. Options: (a) as stated; (b) a copy
    in the process that ages. Taken: (a), as a pause must hold at once.
  - What follows from it: a rate has no expiry, so `kv` is not drained while a tenant has one, and a swap of its provider is refused until each `Limit` is given
    back with `DefaultRate`. A purge of the plugin that called `Limit` leaves the rate, which `jobs-queue` holds. So whoever swaps the provider of `kv` takes the
    limits away first, and `tenant-directory` (T08) sets the limits of every tenant again at each of its activations, which also puts right a store that was
    lost. (a) As stated; (b) the rates in a table of `jobs_queue`, which gives the swap back and costs a schema version. Taken: (a), as decision 15 has it.
  - `Limit` refuses no caller, though it is for `tenant-directory` alone: any plugin of the process that injects `jobs` can lift the limit of the tenant whose handle
    it has. It is a convention and no fence, as `08` section 1.6 has it for code in the process; remote code has no `jobs`. (a) As stated; (b) a caller that
    injects `platformSql`, which `tenant-directory` does not; (c) a consumer-bound key for one method. Taken: (a).
  - The jobs that wait in a queue class share a tenth of what a process fetches of it, in equal parts for each kind and tenant, so that a paused tenant with a backlog of
    any size and priority holds up no other for good. Those of a bucket with a rate come back a quarter faster than that rate where their equal part is less, so that
    paused tenants take nothing from one that is inside its budget. All such buckets of a process together take no more than another tenth for it, each by its
    rate. Without that bound each of them brought its whole rate back in each process, and a few busy tenants took every fetch: with 4 processes of the
    fetches that a class had then and 8 buckets of 600 a minute, no job of a third tenant started in 500 s. The bound is of one process, so what waits takes the same part of
    the fetches however many there are, and `TestBusyTenantsHoldUpNoOther` holds two of them to it. (a) As stated; (b) the wait from a mark in `kv` that the processes share, which costs a
    write for each job that is given back and saves fetches that nobody lacks. Taken: (a). What stays: a job that was never fetched is held back by nothing, so a backlog
    that is paused is fetched whole once, and jobs behind it at its priority or a lower one wait that long, up to about twice the time that the class
    needs to fetch it. With 10 workers that fetched 100 jobs a second, that was measured as 1m41s for 8000 jobs and 9m46s for 32000; they fetch up to 500 since (ADR-064, note of
    2026-12-23 on the restarts), which was not measured again.
    (a) As stated; (b) the jobs of a class with rate 0 moved out of the fetch by `Limit`, which leaves out those that are enqueued later and the rate
    of the row config; (c) a plan of the queue in the database, which costs a schema version and a fetch that is not River's. Taken: (a), decided
    under the owner's delegation of 2026-12-05. A bucket gives up to its rate at once after a pause and its rate a minute from then on.
  - A purge of a plugin in its last tenant drops what it has for the platform as well: `durable` calls the reconcilers of `jobs` and
    `events` once more under the reserved id, for which it mints a handle. Otherwise such a job outlived the plugin with nobody to purge it.
  - Provisional caps, as in ADR-064 decision 54: the fake of `jobs` 900 lines in place of 800 (836 used), `sdk/def/sql/v0/driver` 2,900 in place of 2,800
    (2,826) and the suite of `sql` 1,800 in place of 1,700 (1,706), in the Makefile, `ci.yml` and the caps list.
- **2026-12-23: the committer (T12; decisions 6 and 9).** `reload` 0.4 has the event `reload/committer`, `ErrNotCommitter` with its
  cause on the wire, and `Judge`. The row takes `platformSql`, and `platformSql` with `audit`, in two sub-fibers, and `platformSql` lists it as
  a consumer. ADR-038 has no text of its own for S4a: decision 9 is it, and its index row says what is left for S4b. Decided
  in it under the owner's delegation of 2026-12-05:
  - "A profile with an enabled provider" is read from the composition, whatever the role of the row. So a process of the role api or edge,
    which has no `sql-platform`, holds no lock, takes no submission and is not ready where it runs without `composer`: it is
    one of several processes. (a) As stated; (b) the providers that the role of the process mounts. Taken: (a): (b) lets several processes commit.
  - `reload/committer` is repeated every two seconds, and `readiness` keeps the latch down until it has heard it. (a) As stated; (b) `readiness`
    among the consumers of `reload`, to read the state there. Taken: (a): (b) widens a consumer-bound key.
  - An operation waits up to 15 seconds for the lock, at its begin and before its verdict passes. A generation
    after which the lock cannot be taken, such as one with a wrong login of `sql-platform`, fails its verdict and is rolled back. A
    restore waits as long, and is final without the lock if its database is away: the row goes on trying and the process is not ready meanwhile.
  - An outage of `kernel-db` ends the session of the lock. So a composition with `sql-platform` is not ready while it lasts and takes no
    submission, and both come back with the database, with no restart. The two cells of `08` section 1.6 that find a process ready in such an outage
    run on a composition without `sql-platform`.
  - A verdict goes to the chain before the operation is final. The operation waits up to 5 seconds for it, and then the record is
    tried from memory, in order, across a restart of the row. A process that ends first loses it, and a transaction whose end the
    row did not hear may leave a record twice. A generation that the queue rejected was never judged and leaves no record.
    A composition with no enabled provider of `audit` or of `platformSql` keeps no record.
    The generation that takes the chain away is in it as `composition.applying`, with its digest and no verdict, written while the provider is still
    ACTIVE and waited for as a verdict is; where the apply is then refused, no later record says so. (a) As stated; (b) such a generation is
    refused. Taken: (a), since to take the row out is how an operator repairs a broken chain. The records that wait for a chain which has left are given up, with a
    line at Error for each generation, so that this repair makes the process ready again. A generation that is applied and whose activation ends before
    its verdict runs and is the committed one: its record has the verdict `abandoned`, and the next activation writes it.
  - The operation asks the session of the lock at its begin and again before its verdict passes, with `Check` of a lease of `platformSql`: the server
    frees the lock of a dead session at once, and the lease hears of it only seconds later. `Submit` waits for nothing and asks the memory of the process alone.
  - The record has the action `composition.applied` or `composition.restored`, the generation as its object, and in its detail the digest of the
    composition, that of the distribution, the signer of each artifact, the verdict and the ids of the failed rows. `ProfileContext.Signed` of `launch` 0.9
    gives the signers of a composition that nobody committed: `Catalog.Signer` answers for the committed one alone, and would name the old signer
    of an artifact whose new version failed. The record of a restore names the generation that failed and says what stays.
  - A judge that fails in a rollback leaves the state of the tree unknown, as a row of the process does, so it reports a row that was not
    ACTIVE before the generation as a warning. A judge that panics, or whose row leaves while it runs, fails the verdict.
  - **2026-12-25: a judge that is leaving is not missed.** A judge stays registered until its row has unloaded, and the loader waits for that only
    where a row of the same id or key is mounted after it. So the way back from a generation that had brought `tenant-trees` could ask it on its
    way out, count the refusal as a failed row and leave the state unknown, and a generation that took the row away could fail its verdict. Now a
    judge whose row was leaving before it was asked, or leaves while a rollback asks it, has no part in the verdict: the rows are settled
    again, and the judges that are there then are asked. What was read `FAILED` before stays so for that verdict (`08` section 1.6), and so does what another judge had said failed on a new generation. A row that comes back brings its judge, and one that ran before and does not is a failed
    row, as any is. A judge whose row leaves while it runs still fails the verdict on a new generation, and one that panics fails either verdict.
    The rollback reads the rows once more before its plan, so that it starts a row again that failed with its judge. Decided under the owner's
    delegation of 2026-12-05. (a) As stated; (b) to wait until the row has unloaded; (c) to leave out a judge that is leaving, with no second look
    at the rows. Taken: (a): (b) holds the queue for as long as a row takes to leave, (c) passes a verdict that a judge about to come back has not given.
  - Provisional caps, as in ADR-064 decision 54: `plugins/reload/internal/committer` 400 lines (360 used), in the Makefile, `ci.yml` and the caps list.
- **2026-12-23: the bound views of five definitions (T11; decision 4).** `sql`, `kv`, `blob`, `secrets` and `sidecars` 0.2 declare `<key>.Bound`,
  provider-bound, each with a `Bind` that gives the view `tenant-trees` provides; `audit` and `tenants` have theirs from T03 and T01. `compatibleFrom` is
  0.1 and no suite revision rises for it (that of `sql` is 2 from T06), since the key that a plugin has today is as it was. Decided in it under the owner's delegation of 2026-12-05:
  - `Bind(owner, inner, h)` takes the activation that provides the key, as that of `tenants` does and that of `audit` now too. A view that a row keeps after `tenant-trees` has left
    answers `kernel.ErrInactive` (`00` section 4.3), though the provider below it goes on. (a) As stated; (b) `Bind(inner, h)`, which ends with the
    provider below alone. Taken: (a).
  - Each call runs under the handle of the tree, whatever its context carries. `kv` alone takes a transaction of its caller: one of another tenant is
    `kv.ErrOtherTenant`, and one of no tenant, as that of `platformSql`, `ErrTenantRequired`.
  - `Sweep` of `kv` and `Drained` of `kv` and `blob` name no tenant, and their definitions have them reach the whole store. The bound views leave them so,
    as their suites, which run through the views, hold them to it. What crosses the tree is a count of expired entries and one yes or no.
  - No call of `sidecars` takes a context, so `Bind(owner, caller)` has no handle to put into one. A row declares its instances with
    `kernel.NeedWith(sidecars.Bound, sidecars.Instances{name})`, which `Bind` hands on, since a provider reads them under `sidecars` alone. The provider has the tenant
    from `tenants.Scope`, which the tree of `owner` carries; `sidecars-static` serves one shared instance and reads none, and one instance per tenant is
    S4b. The fake records the call under that tenant.
  - The provider of a bound key answers for the availability of the process key below it, which is part of `tenant-trees` (T10).
  - The Python module of a callback definition has no object for a bound view, which check 9 refuses to remote code.
- **2026-12-23: the guard, and the toy registries on `tenants.Table` (T04; decision 16).** `sdk/guard` holds the guard of `examples/dispatch`,
  which moves there with its tests: a cap and a breaker per tenant and row, the lease and the deadline. `aiops/example-dispatch` and
  `aiops/identity` use it. Decided in it under the owner's delegation of 2026-12-05:
  - `New` takes the log of the dispatcher and `Do` attributes for it, beside what the card names, because a breaker that opens or closes is in
    the log and no caller of the dispatcher is told. (a) As stated; (b) a hook on a change; (c) `Do` returns the change. Taken: (a), one
    message for every dispatcher. `ErrLeaving` joins the errors of the card: a lease that is refused is neither at a cap nor open.
  - The row of the guard is the one that the loader names (decision 8), or where no loader mounted the contribution, its activation, which ADR-063
    decision 14 took before a registry could read the row. So a breaker outlives a restart of its row in place, for its rest at most.
  - The two definitions go on admitting a call with no tenant at 0.2, since a suite revision may add no duty of a consumer (`07` section 4.1).
    Such a call reaches what is of the process alone: `tenants.Table` gains `LookupProcess` for it. A call for a tenant goes through
    `Lookup`, and every refusal of it matches `ErrUnknown`. (a) As stated; (b) a call with no tenant is refused, which needs a new minor
    and a mint in each consumer; (c) it is taken for `default`. Taken: (a): (c) gives a call a tenant that nobody named.
  - `example-dispatch` needs `composition`, and `tenants` in a `When`: with no provider of it, it serves the calls that have no tenant and
    refuses every other. The compositions of the test distributions run it with no database, where no directory can be. (a) As stated; (b) a `Need`,
    with a test provider in each of them. Taken: (a), which grants no more, as the call of a tenant is refused in both. The kernel refuses a `Want` of a
    provider-bound key, so its manifest does not name `tenants`, and plugin vet has the pair in its short list until a directory is in those compositions. A dispatcher whose
    every call is of a tenant has a `Need`. **Superseded on the same day by the directory (T08, below): (b) is what stands.**
  - Suite revision 6 of `echoers` and `stampers`: both halves have the case of two tenants and that of a row disabled for one, and the guard half
    `guard-per-tenant`. The suite mounts the fake of `tenants` beside the dispatcher. The fakes keep their contributions in the `Table` too, with a
    guard of their own, so that the suite judges two implementations.
  - The error of a contribution that panics names the type of the value and its place in the code, as `identities` does, and not the value: it reaches the
    caller and the log, and may hold what a tenant gave.
  - Caps: `sdk/guard` 200 lines (170 used), provisional, as in ADR-064 decision 54. 300 since 2026-12-24 (253 used), with
    `While`, which ends a call behind the unload of a fiber, and `Take`: a dispatcher that takes something for a call before it
    makes it has the place of the call first, so that of the runs that wait for a breaker one alone is the trial (ADR-051).
- **2026-12-23: `audit-chain` (T07; decision 1; ADR-066 decision 18).** The row is in `aiops-base`, enabled, in every role; its seals are worked on the
  worker role. With it the committer keeps its records in every profile that composes `aiops-base`. Decided in it under the owner's delegation of 2026-12-05:
  - **`audit_chain` is a namespace that the definition of `audit` owns**, `audit.Chains`, as the outbox is one of `events`: `durable` makes it with the three steps of ADR-064
    decision 12 and gives the provider `EXECUTE` on the four functions and `SELECT` on the two tables. (a) As stated; (b) a schema that the plugin declares, with a
    writer step of its own in `Spec.Durable`, in the manifest, in `moduleSchemas` and in `durable`. Taken: (a). It is the one mechanism that exists. The applier of a plugin's own
    schema grants its role every write on every table, which decision 18 of ADR-066 excludes. And a purge of the plugin would drop a schema of its own, so
    the chains of every tenant with it: a namespace of a definition stays, and `tenant_purge` alone deletes from it. Gate check 1 refuses a plugin schema of that name.
  - **One seal job for each chain and interval**, due at its end. The unique key of the job is the seq of the last seal with the end of the interval, and not the interval
    alone. `jobs` lets a job run and end beside an open transaction whose enqueue it swallowed, so an append that outlasts the interval would stay unsealed until the next. An append and a
    seal hold the head of the chain in turn, so one that a seal did not see finds the new seal and makes a job of its own, whatever its clock says.
  - **The trigger** refuses `UPDATE`, `DELETE` and `TRUNCATE` to every role, the owner and a superuser included, also in a session that replicates. The setting that `tenant_purge` makes counts for
    the role of that function alone, which nobody may enter. What is left is to take the trigger away as the owner of the table, and an export then does not verify.
  - `tenant_purge(tenant)` deletes the events and the head of one tenant and appends `chain.purged` to the chain of the platform, with the number of the events, the last seal and its hash. It is
    refused in a transaction of another tenant and for the platform. The delete saga of S4b is its caller; until then nothing in the release calls it.
    SQL enqueues no job, so the event is sealed with the next record of the platform, such as that of the saga's own step.
  - The transactions that `audit` opens itself, for `Append`, `Export` and a seal, take their connections from the pool of `jobs`, `kv`, `limiter` and `secrets`, since a caller may be in one of its own.
  - Its series is `aiops_audit_seal_seconds{outcome}`, `ok` or `error`, as each row of `aiops-base` has one (ADR-064 decision 18). A chain whose seals fail is what an operator has to hear of.
  - The restart suite of S3 does not restart the row, as no operation of its load appends. The list of its test names it.
  - The route `GET /v1/audit` comes with the other routes of S5, as `identities` does.
  - Caps, provisional as in ADR-064 decision 54: `plugins/audit-chain` with its core 500 lines (405 used), and `sdk/def/audit/v0` 500 in place of 400 (412), in the Makefile, `ci.yml` and the caps list.
- **2026-12-23: the create saga (T09; decision 11).** `tenantLifecycle` 0.1 has the hooks `tenant/create` and `tenant/purge`, both of access
  signed and not remote, and `aiops/tenant-lifecycle` provides it on the worker role. `platformSql` and `tenantMint` list it as a consumer; `durablePurge`
  does with tenant delete (S4b). Its row joins `aiops-base` with T17. Decided in it under the owner's delegation of 2026-12-05:
  - A listener registers with `tenantlifecycle.Listen` and answers with an error. The kernel skips and logs a listener of an event that errors or panics
    (`07` section 3.4), so a saga that dispatched the bare event would take a failed step for a done one. `Listen` hands the error to the
    saga and ends the chain with it, and the saga holds each row that declares the hook to an answer, so one that listens past `Listen` or
    that leaves in between fails the attempt. (a) As stated; (b) a listener returns its error as the value that stops the chain, which one that
    returns it as an error gets wrong in silence; (c) a gate, whose verdict is no step. Taken: (a), on a `kernel.Event` dispatched with `Serial`.
  - `Step` names no tenant and `Status` takes none: both have the one of the handle in the context, since the identity of a tenant is never an argument (`07`
    section 4.5). So the payload holds no tenant data, and the hook is not declared `Scoped()`: the process-scope rows are reached with `Unscoped`, and the rows
    under an installed artifact, behind them, with `composition.Reader.Artifacts`.
  - A row in the tree of a tenant hears no saga, and `Listen` fails its fiber: the tree is mounted once the tenant is there, and the `Apply` of such a row is its step.
    That also keeps the copies of an artifact's row in other trees from hearing it. The saga waits for no row of tenant scope.
  - The saga waits, with no attempt used, while a row that declares the hook is not ACTIVE, and for one that admission detached, by the rule of
    a gate (ADR-066 decision 6), until an operator disables it. The status names the row. A listener that the saga passed over would never do its step for that tenant.
    A row that listens is one of the worker role: a process sees that a row of another role is not mounted, and not why.
  - An attempt is counted before its dispatch, so one that the process did not finish counts, as a job's does. The undo has as many
    attempts as the steps, for a tenant that is half undone is worse than a second try, and an error of one listener keeps no other from being asked. The saga ends
    `failed` after it either way, with both errors in its status.
  - A tenant whose saga failed is made from the start by the next activation of the row, for as long as the config names it. (a) As stated; (b) `failed` until an
    operator acts, for whom S4a has no action, so that a site whose first boot met an outage never has its tenant. Taken: (a).
  - The row refuses a reserved id in its config but for `default`, by `tenantlifecycle.CheckID`, which `tenant-directory` and the operator actions of S4b
    share. A purged id is known to `tenant-directory` alone, which holds the tombstones, so its step refuses it and the saga fails.
  - `lifecycle_step` is keyed by tenant, saga and step, with one step for the create saga, the hook. The stages of a delete are more rows of it.
  - Open for S4b, with the operator actions: a row that is enabled once a tenant is made is not asked for its step in that tenant. Until then it makes on first use what it needs there.
  - The generated two-tenant case mounts the fake of the owner of each hook on which a plugin listens, and the fake of `tenantLifecycle` asks a listener for an undo and for the step.
    Three rows that listen on the hooks of `reload` and of the loader have those fakes beside them for it.
  - The listener of the test distribution is `aiops/example-create-listener`: gate check 7 closes a hook of access signed to a linked plugin of any owner but `aiops`.
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/tenantlifecycle/v0` 250 lines (202 used), its fake 200 (146) and its suite 300 (226), and
    `plugins/tenant-lifecycle` 500 (470), in the Makefile, `ci.yml` and the caps list.

- **2026-12-23: the callback of `tenants` (T14).** A remote plugin reads the record of the tenant of its connection with `Info`, in Go through
  `Record` and in Python through `ctx.tenants.info()`. The additions of this date to ADR-041 and ADR-048 fix its layout, its errors, the key that
  answers it and its form in `uses`. Decided in it under the owner's delegation of 2026-12-05:
  - The definition stays 0.2 at suite revision 2, which no release has yet: no Go declaration changes, and the mark and the proto join it in place.
  - The fake gains `NewDirectory`, which leaves `tenantMint` to another plugin of the root, as `tenant-directory` leaves it to `tenant-handle`. The run of
    `plugin check` mounts it beside the mint of its one tenant. (a) As stated; (b) one fake for both, whose mint gives `default`, so a run
    has no other tenant. Taken: (a).
- **2026-12-23: `tenant-directory` (T08; decisions 3, 4, 12, 13 and 15).** The row is in `aiops-base`, enabled, in every role. It provides `tenants`, `authz` and `tenantRoots`, and `tenantMint` lists
  it as a consumer, for the reserved id `platform` and, at a start of the row, for each tenant that it lists. Decided in it under the owner's delegation of 2026-12-05:
  - **`profile_overlay` is there from the first version**, with `enabled` for a tenant and a row, though nothing of the release writes it before S4b. (a) As stated; (b) the table is an
    expand migration of S4b, and `Enabled` is true for every row of a tenant that is there; (c) a list in the row config. Taken: (a). The suite of the definition holds a provider to a row that is off for one
    tenant and to what `Enabled` answers while it cannot read, which under (b) only a double inside the row would pass, and (c) is a second home of what an overlay says. The
    tenant-writable fields join the table with their writer, and `Overlay` answers nil until then.
  - **The saga's step** writes the record, the limits and the first administrators under the tenant in one transaction, and then the index under `platform` in a second one, so a listed tenant has its
    record. Whatever is there stays, so a step that is asked for again writes nothing. The undo goes the other way round. A new tenant is `active` in the plan `standard`, the
    cohort `stable`, the pool `shared` and the cell `default`: it is listed before the steps behind this one ran, as the listeners have no common end but the status of the saga.
  - Each write says what it did under one name, as the action of the audit record and as the topic of the event: `tenant.created` and `tenant.removed`, `tenant_limits.changed`, `tenant_binding.added` and
    `tenant_binding.removed` in the chain and the outbox of the tenant, `tenant.listed`, `tenant.unlisted`, `platform_user.added` and `platform_user.removed` in those of the platform. The payload is `{object, detail}`. The actor is the
    caller that `identities` put into the context, empty for the row itself. A write that changes nothing says nothing.
  - **The limits of the row config are those of every tenant**, `limits.jobRates` by queue class. A start of the row with others writes the next version for each tenant, with its record
    and its event, and hands the rates to `jobs`. (a) As stated; (b) the config is the limits of a new tenant alone, so an operator who edits it changes nothing and is not told. Taken: (a). At S4a the config is
    the one place where an operator edits `TenantLimits`; the operator actions of S4b bring limits of one tenant, and then say which of the two holds. A bucket of `jobs` holds the jobs of one minute, so
    the `Burst` of a rate is its `PerMinute`.
  - **2026-12-24 (S8b): `limits.modelBudget` and `limits.ingest`** stand beside `limits.jobRates` and are part of the same version: what a tenant may spend on models in a day, by the unit of ADR-012, and what it
    may send of signals, by the names of ADR-047 decision 91 and ADR-026 decision 18. A name that no row reads is refused, and so is an amount that its row would refuse, since `signal-core` answers 503 to every payload
    of a tenant whose limits it cannot take. The list of names is therefore in `tenant-directory` too. The alternative, any name with any amount, makes an edit with a typing error do nothing, in silence.
  - **The first administrators are written at create**, as decision 12 says, and also at a start of the row whose config names one for the first time. Otherwise a site whose first boot named none, or named one wrongly, could never have
    one, since each route to a binding asks for `bindings.write`. A pair with the role `platform-admin` is a platform user. The rule was until the review of 2026-12-24 that the config counts while the tenant has no binding, which the note of that review replaces.
  - `Check` denies a permission in a tenant to a handle of the reserved id, which is no tenant, also where somebody wrote a binding under it.
  - The transactions of the row take their connections from the pool of `jobs`, `kv`, `limiter`, `secrets` and `audit`, since a caller may be in one of its own.
  - `Enabled`, `Check` and `Audience` read the database at each call. Its series is `aiops_authz_check_total{outcome}`, `granted`, `denied` or `error`.
  - The fake of `tenants` provides every key of the definition, and a plugin provides three of them and injects the fourth. So it has `NewFor(plugin)`, which leaves out what the plugin provides, and the generated tests call it for such a
    plugin; any other plugin that provides a key of a definition of which it injects one is refused as before. In the generated two-tenant case a plugin that injects `tenantMint` may write under `platform` from an entry
    point, since that id is no tenant.
  - `example-dispatch` needs `tenants` (T04), and plugin vet has no exception for it. The compositions of the test distributions that have no database run `aiops-test/tenants-test`, which passes the part of the suite
    for a directory and keeps its tenants, those of its config, in memory. `example-caller` calls for the tenant of its config. On the built binary the create saga makes a tenant,
    the dispatcher serves its call, and it refuses one for a tenant that is not there and one of a row that is off for the tenant.
  - The row is one of the worker role for the saga, whose hook it hears there; on the others it hears none. A tenant made by a saga that ended before the row was first enabled has no record (T09, "Open for S4b").
  - Provisional cap, as in ADR-064 decision 54: `plugins/tenant-directory` with its core 1,100 lines (941 used), in the Makefile, `ci.yml` and the caps list.
- **2026-12-24: `admin-api`, and `tenants` and `audit` in `secrets` and `limiter` (T13, T15; decision 14; ADR-064 decision 6).** The row is in `aiops-base`, enabled, in the role api. Its routes are on the
  internal listener: `GET /v1/admin/bindings`, `PUT` and `DELETE /v1/admin/bindings/{subject}/{role}`, `GET` and `PUT /v1/admin/platform-users`, `DELETE /v1/admin/platform-users/{subject}/{role}`, `GET /v1/admin/secrets/{scope}`, and `PUT` and `DELETE
  /v1/admin/secrets/{scope}/{name}`. Decided in it under the owner's delegation of 2026-12-05:
  - **A read asks for the permission of the write**: `bindings.write`, `platform.users` or `secrets.write`. (a) As stated; (b) a permission to read each. Taken: (a): decision 13 has none, and who may read who holds what is who may change it.
  - **The tenant of a request is that of its caller**, and no route names one. What reaches another tenant is of S4b, as a job of the worker role. The platform users are rows of the reserved id, which the directory writes in any role,
    so their route needs no job.
  - A subject, a scope and a name are one segment of a path each, so a slash in one is `%2F`. The value of a secret is the body, byte for byte. An empty body is refused, though `secrets` takes an empty secret: it is far more often a
    client that sent none, and it would take the place of the secret that is there. A body is at most 64 KiB. A subject has the form `<issuer>#<subject>` and at most 512 bytes, as no caller has another.
  - **The last `tenant-admin` stays under a lease of `limiter`.** Two requests that each remove one of two administrators would each see the other. So a request that removes one takes a lease of the tenant first, which one request of all
    replicas has at a time, and the other is answered 503. (a) As stated; (b) a refusal in `DeleteBinding`, for which the directory needs a lock and every provider of `tenants` a duty, while `llm-gateway` and the undo of the saga remove
    bindings that are none of an operator; (c) a check with no lock. Taken: (a): (c) can leave a tenant that nobody administers. What removes a binding past `admin-api` is not held to it. A binding of a subject whom the issuer no longer
    knows counts as an administrator, since the site cannot ask.
  - **`secretsAdmin` is a key of the definition of `secrets`** and joins its 0.2, with suite revision 2: `Put`, `Delete` and `Names`, with the scope as an argument and with no method that returns a value. The scope has the form of an id and need not have a
    row, because a row whose config refers to a secret loads only once the secret is there. A `Put` for a tenant that the directory does not hold is refused, as it would make a data key for nobody. A row that writes in its own scope is not
    asked that: it may do so as a step of the create saga, before the directory has done its own.
  - **Each `Put` and each `Delete` that removes something commits with its record**, `secret.put` or `secret.deleted`, whichever key it came by: the name as its object, the scope in its detail, and the caller that `identities` put into the
    context as its actor, empty for a row that acts by itself. No digest of the value is there, which would show a short secret to a search. What follows from it: a caller whose open transaction has appended to the chain of
    the tenant calls neither `Put` nor `Delete`, or each waits for the other, as `audit` says of `Append`. The definition says so.
  - **`limiter` records the amount that stays charged for nobody**, `lease.charged` with the name, the lease and the amount: a kept lease whose holder left without a `Release`, or whose process died. It commits with the end of the lease. Every other lease ends as its
    holder said, and is no event of an audit. The row asks `tenants` nothing: what a tenant may have is in each request, and a check of the tenant would cost a transaction for each lease. It has the need by the convention of `03` section 1.
    (a) As stated; (b) no need until something asks. Taken: (a), as `03` and ADR-064 decision 6 have it. Suite revision 2 of `limiter` has the case of a release whose context has ended.
  - `secrets` is a required key, so `audit` and `tenants` are required keys from here, by the rule of the closure (ADR-064 decision 35).
  - A restart of `audit-chain` or of `tenant-directory` now restarts `secrets` and `limiter`, with the rows that need them.
  - The row has no series: `http-server` counts its requests, as those of `identity`.
  - The route `GET /v1/audit` comes with those of the approvals (ADR-066).
  - Provisional cap, as in ADR-064 decision 54: `plugins/admin-api` 400 lines (273 used), in the Makefile, `ci.yml` and the caps list.
- **2026-12-24: the parts of S4a and S5 put together.**
  - With `tenant-directory` in `aiops-base` the sub-fiber of `http-server` that needs it is `ACTIVE`, so the restart suite (ADR-064 decision 40) judges each
    child that a restart unloads, as before. `TestRestartShort` holds `sql-postgres` and `http-server` to it.
  - `notifier-webhook`, `notifier-email` and `llm-gateway` find `tenants` in the test distribution and are `ACTIVE` there. No profile of the release makes a tenant before T17 puts `tenant-lifecycle` into `aiops-base`.
  - Provisional caps, as in ADR-064 decision 54: `internal/vet` 1,700 lines in place of 1,600 (1,656 used), for what plugin vet reads of a Spec, and `internal/authoring` 2,000 in place of 1,900
    (1,905), for the denylist that an install hands on, in the Makefile, `ci.yml` and the caps list.
- **2026-12-24: the review of S4a.** Decided in it under the owner's delegation of 2026-12-05:
  - **Two attempts of a saga can overlap (T09).** `jobs` gives the job of a process that is silent for a minute to another one, and the first may only have stood still. So each write of
    `lifecycle_step` takes away the row that its attempt read, by its number `run`, and an attempt whose row is gone writes nothing. What such an attempt did last to the steps may be the
    opposite of what is recorded, a step behind the undo of another process or an undo behind the next saga. Then that phase, the undo or the steps, runs again with all its attempts. (a) As stated; (b) the
    write alone is refused, so a saga reads `failed` while a tenant stays listed. Taken: (a), since a listener is idempotent both ways.
    One window stays open: the attempt that stood still ends its listener, and its process dies or its row unloads before the write behind it. Nobody then knows that the two crossed, and the
    saga may read `done` with a step undone. An unload leaves no time to look, since `sql` takes no call of a row that leaves. (a) As stated: a silence of a minute in a listener and an end within
    that moment have to come together; (b) each attempt marked in the row while it is under way, and the steps asked for once more at the next start where a mark was left. Each process that was killed in a
    first boot leaves one, and a listener that then fails would have the steps of a tenant undone that is in use. Taken: (a).
  - **An activation that finds the saga of an earlier one at its end**, undoing or with its attempts used, lets it end and then makes the tenant. `jobs` holds one job for each tenant, so
    what the activation enqueued would else be the end of the old saga, and an operator who repaired a listener and started the row again would have to do it twice.
  - **`tenant-directory` emits before it appends (T08).** It collects what a transaction did and writes the events and then the records, in the lock order of ADR-045. Before that each writer takes the
    turn of the tenant or of the platform, the lock of the one row of `write_turn`, and looks for the record of the tenant behind it, so nothing is written to one that an undo removed meanwhile. (a) As stated; (b) an insert that does nothing on a conflict, which the catalog of `sql` has not, and which would leave
    the limits and the first administrators, a read and a write each, to processes that start together. Taken: (a), so of equal writes at once one says that it changed something.
  - **`limits.jobRates` refuses 0 for `reconcile`.** The seal of the audit chain of a tenant is a job of that class (`03` section 8.2), so a pause of it would leave a change of what is not sealed unseen, for as
    long as it lasts. A rate of 1 seals once a minute, the default of `sealEvery`. (a) As stated; (b) the seals as jobs of the platform, which have no bucket, but which no transaction of a tenant can enqueue
    (`07` section 4.4 rule 4); (c) `jobs` refuses it for every caller, though the class holds other kinds and `Limit` is by convention for this row alone. Taken: (a). The row config of `jobs-queue` still takes 0, which stops every job of every tenant.
- **2026-12-24: `tenant-trees` (T10; decisions 4, 5, 6 and 18).** The row is in the module table of the release and in no bundle before T17. `tenantTrees` 0.1 has `Ensure`, with
  `ErrNoTree`, and `loader`, `reload`, `tenantMint` and `tenantRoots` list the row as a consumer. The profile `two-tenants` of the test distribution runs the toy of tenant scope in two trees.
  Decided in it under the owner's delegation of 2026-12-05:
  - **A copy needs the process key below each bound view that it takes**, beside the view, as it waits for what its group injects. `T11` left the availability of the process key to this card. (a) As
    stated: the provider of the process key answers for the row that asks, such as `sql` for a schema that is behind, and the kernel asks it again when the provider says so; (b) `tenant-trees` needs the seven
    keys and asks for the check of a bound view once a second. Taken: (a). (b) cannot be built: `sql` admits only a plugin that has a schema, so the row would never run, and
    `availabilityRecheck` reaches a key in the realm of the process alone, where no bound view is. With (a) a restart of `kv` takes the copies that use it and not every tree. The gate still
    refuses the process form in the manifest and the row (check 8), and what a copy gets under the bound key is what it reads.
    The kernel refuses no read of that process key in a copy, as the copy has it. So plugin vet refuses the read of a key, `<key>.Of`, called there or held in a variable, that no `Spec.Inject` lists, in every plugin. It reads names and no types, so a key that is itself put into a variable
    or handed to a function, and read there, is not seen: a definition has functions and errors whose names end in `Key` too. The fence stops a mistake and no hostile code (decision 8), and a copy that reads the process key gets no other tenant by it.
  - **A handler of `jobs` and a subscriber of `events` are of the tree that they are registered in.** A plugin of tenant scope registers its kind in each tree, and its copy gets the jobs and the events of that tenant alone. Those of a tenant whose
    copy is not there wait for it, as for a row that is disabled, and none goes to another tree. (a) As stated; (b) one handler for all trees, whose bound views write the data of every tenant as the first one's. Taken: (a), in both providers, the fakes and
    the providers of the test distribution, with a case in each suite. A subscription is still made for every tenant that has events of the topic: one for which the row is off keeps them until a purge. S4b, which lets a tenant turn a row off, has to end it there.
  - **A plugin of tenant scope provides no key** (check 8, `tenant-provides`): the bound views alone have a realm in a tree, so the value of one copy would serve the process, and the copies of the other tenants would fail. (a) As stated; (b) a realm for each key
    that a copy provides, which nothing needs yet. Taken: (a).
  - A provider of `sidecars` reads the names of a consumer under `sidecars.Bound` too, since the copy names its instances there and waits for `sidecars`.
  - **The trees are mounted behind the start of the row**, by one pass at a time: at the start, for each verdict, for the step of the create saga and when `Ensure` misses a tree, since another process may
    have made the tenant. An error of a pass is in the log and the pass is repeated. The row's step in the saga is the tree and none of the copies in it, as the saga waits for no row of tenant scope.
  - **The verdict** on a copy is the one that `reload` gives on a row: one that the generation made or changed is to be ACTIVE, and so is one that was; any other is a warning. A rollback is held to the state before
    the generation alone, and restarts a copy that the generation left FAILED. What ran before is noted when `reload/operation` begins and outlives a restart of the row in the generation.
  - **The origin of an artifact** reaches its copies: the copies of the rows of each artifact have a group of their own in the tree, and `loader` gives a group that a listener placed on the context of another
    fiber a realm of the key `loader`, in which the group's own fiber writes `OriginScope`. (a) As stated; (b) the copies run with no origin, and so read the secrets and the prefixes of the plugin in place of those of the
    artifact. Taken: (a), with no edit of `sdk/kernel`.
  - **A secret reference** of a copy carries the handle of the tree (`launch.Ref.Tenant`), which `config-refs` puts into the context for the resolver; the one of a row of process scope carries none, and no handle of a
    caller's context is used. `configrefs` is at suite revision 3 for it.
  - **The suites.** The row provides a key of eight definitions, and gate check 10 asks for the suite of each. The seven of the process keys run through the views that the row provides in the trees, over the fakes of the process keys,
    on a loader of the test whose entries run, since a plugin imports neither the loader nor another plugin. `test/trees` runs the row on the real loader and the real `reload`, and `TestTenantTreesOnDSN` on the built binary.
  - A dispatcher that also runs where nothing mounts trees asks with `tenanttrees.Follow`: `example-dispatch` and `llm-gateway` do. The stand-ins of the test distribution for later dispatchers do not.
    Its answer was nil while the dispatcher had no provider, also where `tenant-trees` was composed and `PENDING`, `LOADING`, `FAILED` or between two activations. A gate then denied for the row of tenant scope
    that no tree had, and `notifications` dropped the notice for good, where one more second would have had its sender try again. Since 2026-12-25 it asks the committed composition, as `fleet-sweeper` and
    `compliance` do, and is `ErrNoTree` where that has a row of `tenant-trees` that is to run here, or that admission alone keeps out, and a row of tenant scope. Decided under the owner's delegation of 2026-12-05:
    (a) that; (b) `ErrNoTree` whatever other rows there are, which stops every page and every model call of a site whose trees fail and which has nothing in them, against the note on the required keys below; (c) `ErrNoTree`
    before the first commit too, when the gate denies with `ErrNoGeneration`, which each owner tells from a verdict already. Taken: (a). It knows the provider by its id, since `tenantRoots` goes to no other plugin.
  - `durable` counts a row of tenant scope that is not denied as mounted, so its namespaces are attached. The status of a process lists the copies in the trees behind its rows, and `plugin smoke` of a plugin of tenant
    scope makes two tenants and answers for the copy in the tree of each.
  - The generated cycle test of a plugin of tenant scope mounts a provider of its bound views (`tenanttreesfake.NewBound`). The two-tenant case lets a plugin that injects `tenantMint` act by itself for either tenant at any time.
  - A trees row that is disabled leaves its entries in the loader with no fiber, since a plugin that waits for the loader in its unload could wait for an apply that waits for the unload. They are used again, or removed, by the next start.
  - Provisional caps, as in ADR-064 decision 54: `sdk/def/tenanttrees/v0` 100 lines, its fake 250 and its suite 300, `plugins/tenant-trees` 1,100, and `cmd/aiopsctl/smokeboot/intrees` 100, in the Makefile, `ci.yml` and the caps list.
- **2026-12-24: the rows in the release, and the exit (T17; the section on the exit).** `tenant-lifecycle` and `tenant-trees` are in `aiops-base`, enabled, the first on the worker role with the
  tenant `default` in its config and the second in every role. So the shipped `dev` makes `default` at its first boot, mounts its tree, and `admin-api` answers the administrators that the config of
  `tenant-directory` names. Since `aiops-stack` joined `dev` the same day that needs the gateway of the compose file and the stores behind it, for which the saga waits (ADR-068 decision 39). `test/tenancy` has N1 to N5, `make s4a-exit` and the CI job `s4a-exit` run them. Decided in it under the owner's delegation of 2026-12-05:
  - **The required keys are the ones that were there**, `tenants` and `audit` among them since T13. `tenantLifecycle` and `tenantTrees` are none: `08` section 1.6 does not name them, and a site whose saga or trees fail goes on serving the
    tenants that it has. What such a failure is to stop is the generation that brings it, which the verdict does (decision 6).
  - **`dev` says no `multiTenant`**, as it has one tenant. A site that wants another tenant or another list writes the config of `tenant-lifecycle` in a layer. A layer that inserts a row under one of the two ids fails, as for any row of the release.
  - **N1 also runs on the release itself**, `cmd/aiops` on `dev`, where only the database, the ports, an issuer and an administrator are the test's, and where `stack-provisioning` is disabled, since no gateway stands beside it. The toy listener is in the test distribution, so its half of N1 runs there.
  - **N3 reads the tables from the catalog of a database on which the release ran with every plugin that has a schema**, as the manifests of the release name them. Each has a row of `acme` and a stray one of no tenant, and each role that may
    read the table sees neither with no handle and the one of `acme` under its handle, so an empty answer is the policy's. Two exceptions have their own bounds in the test: a maintenance role reads every tenant in the tables of its own provider, which has to be one that has `sqlDriver`
    (ADR-064 decision 23), and the tables of River have no policy and no reader but the role of the queue and their owner (ADR-064 decision 24). A plugin whose bundle does not make its schema fails the test, and so does a table with neither a
    `tenant_id` nor a place among the platform tables. (a) As stated; (b) the tables of `aiops-base` alone, which leaves out those of `auth`, `fleet`, `approval`, `notifications` and `llm-gateway`. Taken: (a).
  - **A step may say that what it rests on is not there yet**, `ErrNotYet`. The saga waits for that as for a row that is not ACTIVE, ten seconds at a time, and counts no attempt, and the status names it. In the undo it is an error as any other. (a) As stated; (b) more attempts in the config, whose
    backoff then leaves a tenant unmade for ten minutes after the last thing is there. Taken: (a).
  - **Each of the two rows has a series**, as each provider of `aiops-base` has (ADR-064 decision 18): `aiops_tenant_saga_total{outcome}`, an attempt that ended `ok` or `error`, and `failed` for a saga that made no tenant, and
    `aiops_tenant_trees_pass_total{outcome}`, a pass over the trees that ended `ok` or `error`. (a) As stated; (b) an exemption, since `jobs-queue` counts the jobs of the saga: that count takes a saga which gave up for a job that succeeded. Taken: (a).
  - The failure matrix has no cell of S4a: its column for the tree of a tenant joins at S4b, as `08` section 1.6 says. The restart suite of S3 restarts neither row, since no operation of its load makes a tenant or uses a tree, and the list of its test names both.
  - `plugin smoke` and the test distribution set the tenants in the config of the row of `aiops-base`, in place of rows of their own.
- **2026-12-24: the strict review before the merge to `main`.** Decided in it under the owner's delegation of 2026-12-05:
  - **A platform user can be removed** (decisions 13 and 14). `tenants` had `PutPlatformUser` and no way back, and the role holds `platform.plugins` and `platform.audit` since S5 and S6a, so whoever had it once had it for as long as an issuer vouched for them. `DeletePlatformUser` takes it back, with
    the record and the event `platform_user.removed`, behind `DELETE /v1/admin/platform-users/{subject}/{role}`. The last one stays, and the directory itself refuses that, `ErrLast`, in the turn of the platform. (a) As stated; (b) a lease of `limiter`, as for the last `tenant-admin`: a lease is of the tenant of the caller, and
    two platform users of two tenants would each hold one; (c) left to S4b, with SQL by hand until then. Taken: (a). It joins 0.2 of the definition, which no release has.
  - **The config names an administrator once** (decision 12). A site whose first boot named a wrong issuer, or gave the right person the role `viewer`, was locked out for good: the tenant had a binding, so the corrected config was passed over without a word, and no route lets in anybody who could repair it. A pair is
    now given its role at the first start whose config names it, with its record, whatever else the tenant or the platform has. `named_admin` keeps which pairs were named, so a role that the API took back stays so, and each start warns of a pair of the config that is not bound any more. (a) As stated; (b) the pairs of `tenant-admin` alone while
    nobody has that role, which leaves a wrong issuer as it is; (c) a permission of the site operator to name an administrator, which ADR-067 decision 9 does not give. Taken: (a): who writes the config of the site owns the profile, as decision 12 has it, and a pair that is added to it reaches every tenant, as one at create does.
    Note of 2026-12-29, decided under the owner's delegation of 2026-12-05: a pair that leaves the config now loses its role at the next start, as ADR-071 decision 9 has it. Until then it kept the role for good, and nothing said so.
  - **`write_turn` and `named_admin` hold rows of the reserved id too**, beside the three tables of decision 3, and rows of each tenant.
  - **A plugin with a schema that lacks one of `sql`, `tenants` and `audit`** is named with its reason in `03` section 3, and `TestStatefulPluginsFollowTheConvention` reads the manifests. The test has the needs that each of them lacks (2026-12-25), so one that loses another is found though the text names it for some other reason. (a) As stated; (b) a need for each, which nothing in the plugin reads and which restarts it with the provider. Taken: (a).
  - **A remote row in a site of two tenants that does not say `multiTenant`** (decisions 5 and 17) passed check 9, which reads the profile alone, and its one instance heard the checks and got the notices of both. The proxy now refuses every call for a tenant that is not that of its connection, `default`, before it leaves the kernel: a gate denies, and a registry gets the error. (a) As stated;
    (b) check 9 counts the tenants in the config of `tenant-lifecycle`, which does not know of a tenant that an earlier config made; (c) a warning. Taken: (a), which holds whatever the profile says. A site whose one tenant has another name has no remote plugin until S4b, as its callbacks ran as `default` before too. The check runner and the cross tests hand their instance the calls of several tenants (`Over`; ADR-044 decision 32, its note of 2026-12-24), for the suites.
  - **The generated two-tenant case counts no call that a plugin with `tenantMint` makes by itself** (decision 16). It compares how often each method is called for each of the two tenants, and `tenant-directory` brings the config to the tenants on a goroutine of its own, which on a loaded host came after the first
    of them was made and before the second one was. A call that joins a transaction counts still, since nothing says where it came from. (a) As stated; (b) the transaction of the fake of `sql` says which entry point began it, which case G2 of its suite refuses. Taken: (a).

#### The caps of S3 that a later step grows

Note of 2026-12-24, decided under the owner's delegation of 2026-12-05. S4a and the steps after it
were built beside the end of S3, whose exit settled its caps on the count of S3 alone (ADR-064
decision 54). The two lines met on this date. A package keeps the cap of the S3 exit where it
holds both. One that a later step grew past it has the count of that merge plus ten per cent,
rounded up to the next hundred, in this table, the Makefile, `ci.yml` and the caps list, and
`TestS3CapsAreSettled` holds the four together. These are provisional until the exit of the step
that grows the package. The caps in the notes above for a package of this table are replaced.
(a) As stated; (b) the provisional caps that these packages had before the exit of S3, which
allowed `plugins/http-server` 1,500 lines for 913. Taken: (a). The cap of `sdk/remote` is one of
S2b, does not rise, and holds the errors of S3 and the handle of S5 in 499 of its 500 lines, with
its comments set at a wider measure.

Note of 2026-12-24, by the same rule: `tools/adaptergen` is measured again with the messages and the
errors of `signals` (ADR-041 decision 35, the addition of that date), 2,936 lines for 2,613, so its
cap is 3,300 for 2,900.

Note of 2026-12-25, by the same rule: `plugins/jobs-queue` is measured with the claim of jobs by kind
and the queues that join its client one after the other, which came from two lines (ADR-064, the notes
of 2026-12-24 and 2026-12-25), 1,752 lines, so its cap is 2,000 for 1,700.

Note of 2026-12-29, by the same rule: `internal/builder` is measured with the file that gives a release
the key of its update check (ADR-069 decision 12), 4,955 lines, so its cap is 5,500 for 4,900.

Note of 2026-12-29, by the same rule: the roles by group and the sign-in (ADR-071) grow two of them.
`sdk/def/http/v0` has the route of the sign-in, and `Landing` too (ADR-072 decision 11), 234 lines, so its cap is 300 for 200, and
`sdk/def/tenants/v0/conformance` holds `Roles`, 907 lines, so its cap is 1,000 for 900.

Note of 2026-12-29: `plugins/operations/internal/trust` is new with 500 (403). It is the reader and the writer of `trust.yaml`,
taken out of `internal/operations`, which was at its cap and keeps it at 9,500. The seam is the file: `boot` has a reader of its own of the same
file, and one table of verdicts holds the two together. What the administration reads of a site goes beside it, not into the library again (ADR-073).

Note of 2026-12-29, step 2 of ADR-073: `plugins/operations/internal/site` is new with 400 (334), what the administration reads of a site. The two
pages of plugins take `plugins/web` from 4,399 to 4,842 lines, so its cap is 5,400 for 4,400. `Site` takes `plugins/plugin-manager` to 941, cap 1,100
for 900, and of `sdk/def/pluginmanager/v0` the fake to 453 and the suite to 405, cap 500 each for 450 and 400.

Note of 2026-12-30, step 3 of ADR-073: the library gives two packages away and stays at 9,500 (9,348). `plugins/operations/internal/review` with 800
(718) is what a review and an install check alike, and `plugins/operations/internal/repos` with 500 (379) the client for a registry, with its
credentials. The seam is that neither knows the home as a thing that is written. The record of an act, its undo and the registries take
`plugins/plugin-manager` to 2,450, cap 2,700 for 1,100; the pages and the fresh sign-in take `plugins/web` to 5,712, cap 6,300 for 5,400; four routes take
`plugins/admin-api/internal/plugins` to 278, cap 400 for 250. The definitions follow: `sdk/def/pluginmanager/v0` 399, cap 500 for 250, its suite 599, cap 700
for 500, and its fake 1,082, cap 1,200 for 500; `sdk/def/operations/v0` 1,676, cap 1,900 for 1,600, and its suite 3,211, cap 3,600 for 3,100.

Note of 2026-12-30, by the same rule: `boot` is measured with `set` of a patch (ADR-059, the addition of that date) and with the trust file
that a cluster gives and the refusals that show no value (ADR-073, step 2), 13,650 lines, so its cap is 15,100 for 13,600.

Note of 2026-12-30, step 4 of ADR-073: the settings of a row are `plugins/operations/internal/settings` with 1,800 (1,612), which reads and edits the
profile layer and knows neither an artifact nor a registry; `plugins/operations/internal/operations` stays at 9,500 (9,457). What the library and its
fake have to agree on, the digest of a config, its references and where a secret goes, stands in `sdk/def/operations/v0`, 2,236 lines, cap 2,500
for 1,900, and its fake keeps layers of its own, 3,600, cap 4,000 for 2,700. The acts on settings and their undo take `plugins/plugin-manager` to 3,016, cap
3,400 for 2,700, the fake of its definition to 1,522, cap 1,700 for 1,200, and its suite to 732, cap 900 for 700. The pages of settings and secrets take
`plugins/web` to 7,543, cap 8,300 for 6,300.

| Package | Measured | Cap |
|---|---|---|
| `boot` | 13,650 | 15,100 |
| `internal/builder` | 4,955 | 5,500 |
| `internal/vet` | 1,667 | 1,900 |
| `plugins/http-server:plugins/http-server/internal/core` | 913 | 1,100 |
| `plugins/jobs-queue:plugins/jobs-queue/internal/core` | 1,752 | 2,000 |
| `plugins/operations/internal/operations` | 8,561 | 9,500 |
| `plugins/reload-socket/internal/socket` | 203 | 300 |
| `plugins/reload:plugins/reload/internal/engine` | 1,154 | 1,300 |
| `plugins/secrets:plugins/secrets/internal/envelope` | 614 | 700 |
| `sdk/def/blob/v0` | 148 | 200 |
| `sdk/def/durable/v0/conformance` | 495 | 600 |
| `sdk/def/durable/v0/fake` | 402 | 500 |
| `sdk/def/http/v0` | 234 | 300 |
| `sdk/def/http/v0/conformance` | 583 | 700 |
| `sdk/def/jobs/v0/fake` | 917 | 1,100 |
| `sdk/def/kv/v0` | 166 | 200 |
| `sdk/def/launch/v0` | 1,402 | 1,600 |
| `sdk/def/operations/v0` | 2,236 | 2,500 |
| `sdk/def/operations/v0/conformance` | 3,211 | 3,600 |
| `sdk/def/operations/v0/fake` | 3,600 | 4,000 |
| `sdk/def/reload/v0/conformance` | 256 | 300 |
| `sdk/def/secrets/v0` | 162 | 200 |
| `sdk/def/secrets/v0/conformance` | 475 | 600 |
| `sdk/def/tenants/v0/conformance` | 907 | 1,000 |
| `sdk/def/tenants/v0/fake` | 456 | 600 |
| `sdk/def/tenants/v0:sdk/def/tenants/v0/internal` | 803 | 900 |
| `tools/adaptergen` | 2,936 | 3,300 |

## Consequences

S5 starts with audit in place. `00` sections 5.1, 5.2, 6.1 and 7.2, `03` sections 3 and 10 (A20, A22), `07` sections 3.4, 4.1 and 4.5,
`08` sections 1.6 and 2.1, ADR-038's index row and ADR-064 decision 11 are edited by the commits that build each part.
