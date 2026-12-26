# ADR-042: `plugin purge`: who may run it, what it drops, and `external` namespaces

- Status: **accepted 2026-12-22 under the owner's delegation of 2026-12-05.** Each point
  that the texts leave open is a decision below with its options and the mark "decided
  under the owner's delegation of 2026-12-05". It is accepted before the code of `plugin
  purge` merges, as ADR-064 decision 2 asks.
- Scope: `aiopsctl plugin purge <plugin or artifact>` and `durablePurge.Purge`, from S3
  group 7: who runs them, what refuses a purge, the order in which it deletes, what the
  registry keeps, the approval tier and the audit before and after S5, how an `external`
  namespace of a detached plugin is cleared, and how `plugin-manager` reuses the rule at
  S6a. It records the bounds of ADR-064 decision 32 and settles what decision 51 there
  lists.
- Citations: `00`, `03`, `07` and `08` are the files of `docs/architecture/` with those
  numbers, cited by section or, as `00:620`, by line at commit `3ecc9bea`. "plugin" is
  `docs/design/plugin-system-2026-11.md`.
- What is built: at this commit, of what follows, only `Generation.Unmounted` of
  decision 3. `durable` gains the refusals, the order and the records of decisions 2 to 7
  with its leader; the socket and the command follow in group 7. Decision 11 is built at S7
  (its note of 2026-12-24). Note of 2026-12-22: both
  are built. `reload-socket` passes the purge on, and `aiopsctl plugin purge` sends it with
  `--confirm` (ADR-061 decision 86; ADR-062 decision 29). The tier of decision 9 stays L2.

## Context

`plugin disable` keeps a plugin's durable state, `plugin remove` detaches its row and
keeps it, and `plugin purge` drops it (`00` §5.2; `08` §1.5). A purge is the one plugin
operation that no snapshot undoes. The texts fix its shape: it goes by scope, a plugin id
or the id of an installed artifact (ADR-064 decision 26); the `durable` leader drops
schemas, roles and grants itself and hands every other kind to the reconciler that the
provider of that kind declared (ADR-064 decision 9); at S3 it travels over the socket of
`reload-socket` (ADR-064 decision 32); afterwards nothing of the scope is left and nothing
of another scope has changed (ADR-064 decision 33; `07` §8.2). They leave to this ADR who
may run it, under which tier, and what ends the block of an `external` namespace (`00`
§5.6).

Three facts of the code shaped the decisions:

- `composition.Committed` listed the mounted rows alone, so `durable` could not tell a
  disabled row from a removed one.
- PostgreSQL refuses `DROP ROLE` while the role holds a privilege on any object of the
  database. A role that drops cleanly is therefore proof that no grant is left.
- The schemas, the roles, the registry and an object store are written over different
  connections, so no transaction covers a purge.

## Decision

1. **The site operator runs it** (ADR-064 decision 32). Before S6a that is the user whose
   uid runs the process: the socket's directory, its mode and the peer check of ADR-062
   decisions 3 to 5 admit nobody else, root included. `durablePurge` is consumer-bound,
   and at S3 it lists `aiops/reload-socket` alone, so no other plugin and no remote
   plugin reaches a purge. `tenant-lifecycle` joins the list with tenant delete and
   `plugin-manager` at S6a (`03` §2.1 and §3).

2. **The rule lives in `durable`** (decided under the owner's delegation of 2026-12-05).
   `Purge` itself refuses what decisions 3 and 4 refuse and writes the registry, so every
   caller inherits the rule. Options: (a) as written; (b) the checks in `reload-socket`,
   which each later caller would have to copy; (c) the checks in `aiopsctl`, which reads
   files and not the running tree. Taken: (a).

3. **A scope with a row in the composition is refused** (decided under the owner's
   delegation of 2026-12-05, for what counts as a row). A row counts when its plugin id
   or its origin, the artifact whose group it is under, is the scope, and when it is
   - a row of the committed composition, whether it is mounted, disabled, of a role that
     this process does not run, or under such a group; or
   - a row that the loader holds mounted now for a candidate.

   Purging the id of a plugin whose only rows stand under a pack is thus refused as well:
   those rows use the plugin's schema and job kinds, which stay the plugin's (ADR-064
   decision 26). The refusal is `ErrInUse`, names the rows and changes nothing. The
   operator removes the plugin first.

   Note of 2026-12-25: an installed artifact whose bundle does not compose has its enabled rows
   in `Generation.Unmounted` by their ids alone (ADR-066 decision 6) and its disabled ones
   nowhere, and a purge of its scope went through as of one that nothing uses.
   `Generation.Uncomposed`, added in the unreleased minor 0.3 for this decision, names these
   artifacts whatever the profile says of their rows. While there is one, every purge is refused
   with `ErrInUse`, which names it, since nobody can tell of which plugins its rows are. The
   operator repairs the artifact or removes it first. Decided under the owner's delegation of
   2026-12-05: (a) that; (b) the disabled rows in `Unmounted` by their ids too, which misses a
   row that no patch names; (c) a refusal for the id of the artifact alone, although its rows
   may be of another plugin; (d) a refusal for that id and those of the first-party plugins that
   its rows may use, the scopes that the leader does not detach meanwhile (ADR-064, the note on
   Settle). That rests a deletion for good on a rule that check 8 cannot hold a bundle to that
   does not read. Taken: (a).

   `durable` reads both halves from `composition`: `Generation.Rows`,
   `Generation.Unmounted`, added in the unreleased minor 0.2 for this decision, and
   `Mounted`. A purge holds the lock under which `durable` reconciles, so no candidate
   expands a schema beside it. Options: (a) as written; (b) the enabled rows only. Taken:
   (a). "Disable keeps" (`00` §5.2) is a promise to the operator, and after a purge under
   a disabled row the next `plugin enable` would find its data gone. Options for the
   source of the disabled rows: (a) the field on `composition`; (b) `profileContext`,
   which also holds `Commit` and would hand `durable` the power to commit; (c) the plan
   that `reload/operation` carries, which a leader that starts later never saw. Taken:
   (a).

   Note of 2026-12-24 (decided under the owner's delegation of 2026-12-05): **a row of a
   shipped bundle**, as each first-party provider is, cannot be removed with `plugin
   remove`, and a disabled one counts, so the purge of a provider that was swapped away is
   refused, and says so. The way out is a bundle without the row. A file
   `bundles/<bundle>/bundle.yaml` of the home stands before the shipped one:
   1. The operator writes the shipped file there without the row and submits it with
      `plugin enable` of any enabled row. The item of the profile layer that disables the
      row stays, and is passed over with a warning.
   2. `plugin purge <plugin id> --confirm` drops what the provider still holds.
   3. The operator deletes the file, which would hide the bundle of a later release, and
      submits again. The row is back and disabled, and its schema is not made while it is.

   Options: (a) as above; (b) a flag with which a purge takes a disabled row, which gives
   up the promise of "disable keeps" for whoever types it, and leaves a row whose next
   enable starts on nothing; (c) a removal of a bundle's row in a layer, a new operation of
   the layer format. Taken: (a), since a swap leaves nothing in the old store but its empty
   tables (ADR-064 decision 29).

4. **The order** (decided under the owner's delegation of 2026-12-05).
   1. Read from the registry every kind recorded for the scope and tenant, and check that
      a reconciler is declared for each. A kind with none ends the purge with
      `ErrNoReconciler`, which names the kind, before anything is deleted.
   2. Call every declared reconciler, recorded kind or not, with a context that carries
      the tenant's handle, which `durable` mints (ADR-064 decision 9). One that holds
      nothing of the scope deletes nothing.
   3. Drop the plugin's schema, and with it the schema's version table.
   4. Revoke what the plugin holds on a definition-owned namespace, then drop its roles.
   5. Record each namespace as `purged`.

   Each step is its own transaction and can be repeated. Until step 5 the records stay as
   they were, so an interrupted purge is finished by running it again. If the plugin is
   enabled again instead, the leader compares the registry with the version table in the
   schema (ADR-064 decision 8) and reads an absent schema as version 0, so the schema is
   applied again and the row does not wait on a version that no longer exists.

   A role that PostgreSQL refuses to drop fails the purge and names the grant that is
   left; a purge never reports success with a grant left behind. A purge ends early when
   the row that asked for it unloads, and not when a client goes away.

   Options: (a) as written; (b) one transaction, which cannot span an object store and
   three logins; (c) a state `purging` that the next leader resumes by itself, which
   deletes data after a restart that the operator may have made to stop it. Taken: (a).

   Note of 2026-12-23: a purge also refuses, before step 2, while anything in another
   schema depends on the plugin's, as a foreign key, a view or a trigger, and names each.
   So it does with what is in no schema and not the plugin's alone: a cast, the membership
   in a publication or an event trigger.
   No plugin that passes the migration lint has one, but the lint is no boundary (ADR-064
   decision 27), and the drop of the schema would take it along without a word. The operator
   removes it and purges again.

5. **The registry keeps the record** (ADR-064 decision 26). A purged namespace stays in
   the registry as `purged`, so the name derived from the plugin id stays held for that id
   and is refused to any other. Installing and enabling the same plugin again makes the
   record active and applies its schema from version 1. A second purge of a purged scope
   deletes nothing and returns an empty list, and the command says that nothing is
   recorded for the id, which is also what a mistyped id gets.

   Note of 2026-12-23: step 2 of decision 4 asks every reconciler for a scope with nothing on
   record too, so a purge deletes what an in-process plugin kept and did not declare. The
   command said then that the id left no durable data. It says now that what a store still
   held under the id without a record is deleted; a reconciler does not say whether it found
   any. For remote code check 9 refuses such a plugin (ADR-048, its note of 2026-12-23).
   Alternative: to ask no reconciler for a scope with nothing on record, which leaves the
   data with no way to remove it.

6. **Tenants.** A purge drops every namespace of the scope for every tenant that the
   registry holds for it. Up to S4b that is `default` alone (ADR-064 decision 32), and
   `--tenant <id>`, which limits a purge to one tenant, arrives at S4b (`08` §1.5).
   `durablePurge.Purge` takes one tenant already, and with it comes a guard against loss
   (decided under the owner's delegation of 2026-12-05): the schema and the roles are
   dropped only when no other tenant has a record of the scope that is not `purged`.
   Otherwise the purge deletes the tenant's namespaces of the other kinds, keeps the
   schema, and does not report the schema as dropped. The rows of one tenant inside a
   schema that others still use are deleted by the path that S4b builds with `--tenant`.
   Options: (a) the guard; (b) none until S4b, which leaves a method whose second argument
   would be ignored for the schema. Taken: (a).

7. **A definition-owned namespace is never dropped by a purge** (ADR-064 decision 12). The
   outbox belongs to the `events` definition and outlives each of its providers. The purge
   of a provider of `events` revokes its privileges and policies on the outbox and drops
   its roles. The purge of a subscriber deletes that scope's subscription and
   acknowledgements, through the reconciler of `events`, and no event.

8. **`--confirm` is required** (ADR-064 decision 32 asks for a flag; its form is decided
   under the owner's delegation of 2026-12-05). Without it the command sends nothing,
   names the scope, says that the data cannot be recovered and exits 2, as for any usage
   error (ADR-061 decision 10). Options: (a) the flag; (b) the id typed a second time,
   which a script passes as easily and which the text does not ask for; (c) a prompt,
   which hangs a command run from a unit. Taken: (a).

9. **The approval tier is L2, and a tenant can only raise it** (decided under the owner's
   delegation of 2026-12-05). It is enforced from S5, when `approval` exists. Before S5
   the peer check of decision 1 and the flag of decision 8 are the whole gate. Options:
   (a) L2; (b) L3, since a purge cannot be undone; (c) no tier, since the operator owns
   the site. Taken: (a). L3 asks for two people other than the requester, which a
   single-operator site does not have, and `00:620` makes "the first single-operator
   tenant that raises a tier to L3" the trigger that opens the sole-approver ADR: a
   default of L3 would fire it on every such site and leave the operator unable to purge.
   (c) contradicts the line that asks for a tier (`00` §9). A site with several operators
   raises the tier to L3 by the setting that raises any other.

10. **Audit.** From S5 a purge is audited as every operation of `aiopsctl` is (ADR-061
    decision 17), with the scope, the tenant, who asked and the namespaces dropped. Until
    S5 it is not audited; the registry shows what was purged and not who asked.

    Note of 2026-12-24: built (ADR-066 decision 17). `reload-socket` has `reload` write one record
    of each purge that it was asked for to the chain of the platform, `plugin.purge`, once it ended: the
    scope, the tenant, `uid <n>`, the namespaces dropped, those that the operator cleared by hand
    (decision 11), and the outcome with the causes of a refusal. A purge that a crash ends between the
    drop and the record leaves none, and the registry shows it; a purge that is repeated has a record of
    its own. A site with no provider of `audit` has none either, as for a verdict.

11. **An `external` namespace of a detached plugin** (decided under the owner's delegation
    of 2026-12-05). Only the plugin that declared an `external` step can perform it, so
    with the plugin detached the purge stops at step 1 of decision 4 and names the
    namespace, and tenant delete waits at the same place (`00` §5.6). One of two things
    ends the block:
    - the plugin is attached again, performs its purge step, and is removed; or
    - the operator clears the outside system by hand and records it: `aiopsctl plugin
      purge <id> --confirm --external-cleared <name>`, the flag once per namespace. The
      registry then holds that namespace as `cleared`, with who recorded it and when, and
      the purge goes on. The delete saga reads the same record, so a step recorded once
      is not asked for twice.

    A name that the registry does not hold for the scope is refused. The platform cannot
    check that the outside system is clear, so the record states what the operator said,
    and from S5 it is audited. Options: (a) as written; (b) a flag that skips every
    external step, which records nothing and hides a second namespace from the operator;
    (c) editing the registry with SQL, which asks for a database login and leaves no
    trace. Taken: (a). It is built at S7 with `stack-provisioning`, the first plugin that
    declares an `external` step (ADR-064 decision 26). Until then gate check 1 refuses
    such a declaration, so no registry can hold one, and `aiopsctl` has no such flag.

    Note of 2026-12-24: built with `stack-provisioning` (ADR-068 decision 30), in minor 0.2
    of `durable`. What the text above leaves open is decided under the owner's delegation of
    2026-12-05:
    - **How a plugin says that it performed a step.** `Durable.Performed(ctx, op, names...)`
      records it for the tenant of the handle in `ctx` and for the plugin that resolved the
      key, and refuses a name that its manifest does not declare. The kind `external` has no
      reconciler, and `Declare` refuses it: a purge asks the reconciler of a kind for every
      scope, and no plugin can clear what another one made. Options: (a) as written; (b) one
      reconciler for each plugin that declares a step, which `durable` calls: a purge refuses a
      scope that has a row (decision 3), so it would never be called. Taken: (a).
    - **When a namespace is on record.** The leader records those of a mounted row for the
      tenant of the site, `default`, as it does every other kind, before any step: a site
      that exists already asks for no create step again, and its stores hold data. The step
      records any other tenant. A plugin installed again after a purge has its namespaces
      active again.
    - **The scope is the plugin's**, also where its row is under an artifact, as for a schema
      and job kinds: rows of several artifacts share the one outside system.
    - **The form of the record.** The state is `purged`, with `cleared_by` and `cleared_at`
      beside it, which are empty where the plugin purged it itself. A state `cleared` of its
      own was the alternative, and is one that a leader of the version before refuses to read
      (ADR-064 decision 21: binary N-1 runs on schema N). The two columns are version 2 of the
      schema of `durable`. A name that is recorded again keeps who came first.
    - **Who recorded it** is `uid <n>` over the socket, the site user whom the peer check let
      in; `admin-api` gives the principal from S6a.
    - **The order.** The names are recorded before the checks of a purge, in a call of its own,
      `Purge.Cleared`, which refuses a scope with a row and a name that is not on record, and
      records nothing then. Where the purge is refused after that for another namespace, what
      was recorded stays, so no step is asked for twice. The answer lists the cleared
      namespaces beside what the purge dropped.
    - **What the purge says while it waits** names each namespace and the flag.

12. **S6a.** `plugin-manager` calls the same `durablePurge.Purge` from `admin-api`. It adds
    the approval decision and the audit entry around the call and repeats none of the
    checks of decisions 3 and 4. `reload-socket` then leaves, with the wire form of a
    purge (ADR-062 decision 15).

    Note of 2026-12-24: built with `plugin-manager`. The approval is a ticket of the floor at
    tier L2, for one purge of one scope by the person who asked; the first request opens it.
    With no identity issuer the purge is refused (ADR-067 decision 12 and its note of this date).

    Second note of 2026-12-24: `reload-socket` left, and `aiopsctl plugin purge` asks the plugin
    manager (ADR-067 decision 11). What decision 10 and decision 11 record of who asked is the subject of
    the caller, `site-operator` for `aiopsctl` on the host. The use of an approval is kept in
    `limiter`, so it is spent for every process and after a restart.

## Consequences

- `aiopsctl plugin purge` needs a running process: only the `durable` leader reaches the
  stores. With none it refuses and exits 1. The other plugin commands write files that
  the next start reads, and exit 0 there; a purge has nothing to leave for later.
- **A purge of a provider drops what its schema still holds, whoever wrote it.** For
  `kv`, `jobs`, `events`, `blob` and `kek` the swap that took the provider away admitted
  it only when `Drained()` was true (ADR-064 decisions 29 and 30), so nothing of another
  scope is left there, except what the operator accepts to lose with `--accept-loss` from
  S5. `secrets` has no `Drained()`. An operator who replaces the provider
  of `secrets` writes the secrets into the new one before purging the old.
- A kind whose provider was removed blocks the purge of every scope with a record of that
  kind, until a provider of the kind is composed again.
- The derived name of a purged plugin stays taken, so a plugin that is given a new id
  does not take over the schema name of the old one.

## Edits made with this record

`00` §5.2, §5.6 and its row of this ADR; `03` §2, the rows of `loader`, `durable` and
`reload-socket`; `07` §9, "After install"; `08` §1.5, the row of `install`, `remove` and
`purge`, and the index row of this ADR in `08` §3.1. ADR-060 (the minors of decision 7),
ADR-061 (the command) and ADR-062 (the request) gain a dated addition each.
