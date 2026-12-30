# ADR-073: Administration in the web interface

- Status: **decided 2026-12-29 under the owner's delegation of 2026-12-05**. The requirement is the owner's own, of that day: the web interface has
  the administration too, users add plugins of their own, and there is a catalogue from which they install what they like. Pull requests 1 to 3
  are built: a person adds a pack or a plugin by its address, switches its rows, removes it and takes an act back. A purge is still of the host.
  Two reviews of the same day, one by an attacker and one by a first user, changed decisions 3 to 23 and the order of the work.
- It changes ADR-072 (decision 3, step 9 and one line of "Refused for ever"), ADR-067 decisions 2 (who writes trust) and 4 (a registry that asks
  for a password), and `08` section 2.5 (which part of a marketplace waits). Billing and entitlement stay with the enterprise edition. Related:
  ADR-020 (`trust.yaml`), ADR-042, ADR-047, ADR-062.

**Release scope (2026-12-30):** 0.2.0 delivers steps 1–4 only. Steps 5–9 move to 0.3.0 as planned follow-up.
The decisions below describe the full design and requirements, not just the 0.2.0 scope.

| The page says | The code says |
|---|---|
| Publisher | The signer, an entry of `signers` in `trust.yaml` |
| Catalogue | A signed index |
| Switched on, switched off | A row with `enabled` true or false |
| Address of a plugin | An OCI reference |
| Settings | The `config` of a row |

## Context

`plugin-manager` does most of it: each change is one generation, is audited, and puts the files back where it fails. What keeps a person from it:

- **Nobody may.** The routes ask for `platform.plugins` on the internal listener. Only `platform-admin` holds it, and no installer names one.
- **A new row stays off.** The rows of an installed plugin arrive switched off. The inventory lists mounted rows, and no call writes a config.
- **The chart has no way to trust.** `trust.yaml` lies in the volume of the server, no value fills it, and the image has no shell and no `aiopsctl`.
  So a cluster refuses a pack that a third party signed, any plugin of a registry with a password, and remote code (decision 20).
- **An act cannot be followed.** The manager says nothing until the reload queue gives a number, and after a restart those begin at 1 again.
- **Git wins, and nobody says so.** The `--patch` files lie above what the manager writes, and the library does not read them.
- **The guard is the route.** The manager asks only whether there is a caller, and `tenants` and `secretsAdmin` ask nobody.

## Decision

### Where it lives, and who may

1. **The pages are in the row `web`, on the public listener, below `/ui/admin/`.** The menu gets an eighth entry, Admin, for whoever holds one of its
   permissions. A page calls the definitions in this process and never the internal listener. **`administration` in the config of `web` is `false`
   by default**, and the routes are then not there: 404. The installers switch it on where they name a `platform-admin`, by the variable
   `AIOPS_REF_ADMINISTRATION`: a patch of theirs would replace the whole config that the site wrote for the row. So no upgrade puts the
   power to install on the public listener by itself. What the network kept is now kept by the role and by decisions 4 and 17.
   Alternative: the internal listener, with a certificate that the server made for itself, a port-forward for each visit and a second sign-in.
2. **No new role.** `platform-admin` has the plugins and the trust, `tenant-admin` the secrets and people. Whoever is `platform-admin` alone lands on
   the plugins after a sign-in; today that person lands on Now and is refused. A step that takes a role which the person lacks says who can do it
   and gives a link to send. Each role opens the page of its own step.
3. **The installers name the first `platform-admin`**: `kernel.people.platformAdmins` in the chart, `--platform-admin` in `prepare.sh`. The default is
   nobody. A `tenant-admin` does not become one by itself, since that role installs code; the examples name the first person in both lists.
   No group gives it (ADR-071 decision 3), and the lists of a tenant and of the platform are apart: an administrator by group beside a
   `platform-admin` by `sub` is a site like any other. **Who leaves the list loses the role at the next start** (ADR-071 decision 9), also one who
   had it by hand, but the last `platform-admin` stays until there is another one. So an empty list takes it from all but one, and no edit of
   the settings leaves a site with nobody who can name the next: whoever writes them names him.
   **The definitions guard themselves too.** The manager asks `authz` for `platform.plugins`. The writes of platform users, bindings and secrets
   refuse a caller who lacks their permission; a call with no caller is the config of the site, as today. A role by group counts there as it
   does for the route, by the token of the caller, and is in the audit chain before the write is.
4. **An act needs a sign-in of the last 10 minutes.** For one that comes without it, the row keeps what was typed, but never a secret, for an hour
   under the session. It sends the person to the issuer with `prompt=login` and `max_age`, and gives the filled form back. The time is `auth_time` of
   the ID token, of the same subject, and not in the future beyond a minute of clock skew. The proof is a second cookie, new at each such sign-in,
   `SameSite=Strict` for `/ui/admin/` alone. A secret is typed after the sign-in.
   - **The strongest acts need a sign-in for this one act**: to ask for or to confirm trust, a platform user, and the config of decision 13 that takes
     two. The digest of the form is sealed into the state of the sign-in, and it lets this form through once.
   - What it is worth: a copied session cookie changes nothing. Whoever copies both cookies within the 10 minutes can do the ordinary acts, and
     the list of acts shows it. It is no guard against a stranger inside the browser itself.
   - **An issuer without `auth_time`**: the page says so once, with the setting `freshSignIn: false`. With it no act goes in a circle. But a signer,
     a platform user and a change of the config of a row with a secret then wait for a second person, `one-person` does not count, and a secret
     that is there is not replaced from a page.

### The pages

5. Five parts: Plugins, Catalogue, Trust, People, Activity. Each route has one permission of its own. A call in **bold** is new (decision 23).

   | Page below `/ui/admin/` | What it shows and does | Calls | Permission |
   |---|---|---|---|
   | `plugins` | What this site has added, what of it is off, what stops every other change | `pluginManager` **`Site`** | `platform.plugins` |
   | `plugins/{owner}/{name}` | One plugin: what is still missing, settings, on, off, another version, remove, purge | **`Site`**, **`Start`** | `platform.plugins` |
   | `secrets/{owner}/{name}` | The names that are there and those that its config wants, each with where it goes; give one, take one away | `secretsAdmin`, **`Wants`** | `secrets.write` |
   | `add` | A plugin by its address: what it is, what it may reach, whether this site takes it | `Inspect`, **`Start`** | `platform.plugins` |
   | `catalogue`, `catalogue/{index}/{owner}/{name}` | The plugins of the release and of the indexes, and one with its versions | **`Catalogue`**, `Inspect`, **`Start`** | `platform.plugins` |
   | `trust` | Publishers and catalogues by fingerprint, where each stands, and those that were taken away | **`Site`**, **`Start`** | `platform.plugins` |
   | `activity`, `activity/{id}` | What was done by whom, and one act as it goes | **`Acts`**, **`Act`** | `platform.plugins` |
   | `people` | Roles in the tenant | `tenants` | `bindings.write` |
   | `people/platform` | Who is `platform-admin` | `tenants` | `platform.users` |

   Senders and models have no page here. Site shows the senders, and the model is config of the site.

### The two roads to a plugin

6. **A plugin of one's own.** `add` takes `oci://…` or `<id>@<version>`. No file is uploaded: an artifact is its digest in a registry, with its
   signature beside it. A link with an address fills in the field and calls nobody; to read is a `POST` with a sign-in as in decision 4.
   - **Facts of the site come first**: the whole id, the digest, the key and since when and by whom it is trusted, whether anything of this owner was
     here before, and whether an index took it down. What the publisher says stands below under that heading, as text without links, and so do its
     words in a form. Of an artifact that no trusted key signed the page shows the id, the digest and the fingerprint alone.
   - **A registry with a password.** `registries` in the config of `plugin-manager` names the hosts, `kernel.registries` in the chart and `--registry`
     in `prepare.sh`, each with a file of pull credentials in a directory of its own, which External Secrets can write. The library alone reads it.
     ADR-067 decision 4 kept each such credential out of the kernel: on a cluster there is no host on which `aiopsctl` could pull instead.
     Alternative: a Job of the chart that pulls into `incoming/`, one for each install, which no page could start.
   - **The server is no scanner.** It reaches a loopback or private address for a registry, its realm or a redirect only where `registries` names the
     host. A refusal is one of a few causes, never the text of the connection.
7. **A plugin of the catalogue.** It has the shelf *This release*, built in: the optional bundles, and on the image `aiops-contrib` the plugins of
   `contrib/`. Behind it stand the signed indexes in format 1.0 that the site trusts, of the project, a community or the site. None is there by
   default; that of the project is one button, with its address filled in.
   - The page shows the last document that the home keeps, with its age and its end. *Look for news* fetches it. So to open a page calls nobody, and
     the kernel asks an index only when an operator says so, as `08` section 2.5 has it. An expired document installs nothing.
   - It shows more than `Search` gives today: publisher, source, support, all versions, why one was taken down, and what the index found with this
     release, in the four words of the format. Not "verified", "certified", stars or ranks. No kind of plugin: the format has no field for it.
   - Plugins of owners that the site did not allow the index are dropped in silence today. The page shows them apart, with the act *Let it list
     `<owner>/*`*. One person does that, since an index lets nothing in.
   - **A version that was taken down is not installed, by either road.** Each install and each way back first fetches the document of every index that
     may list the id. One that took the digest down, or whose demand for attestations is not met, refuses it; one that does not answer is read as
     kept, with its age. No page overrides that. An installed version that was taken down is marked on every page of the plugins.
   - The form carries the digest that was read, and another one is not installed.
   - **Bundles of the release come from a closed list**: `aiops-chatops-slack`, `aiops-oncall-external`, and `aiops-harness-external` once it is
     released. The others belong to a profile or to a developer. One that patches a row which it does not insert changes that row at once, so none
     is on the list while it does; `aiops-harness-external` does so today.
8. **After an install the page of the plugin is a list**: trusted, installed, settings, secrets, process, switched on. Each line is done or has its one
   button, and nothing switches itself on. Several rows, as the five of the Slack bundle, go on in one act.
9. **Another version** is on the page of each plugin: a version of the catalogue, or a new address. `add` leads there for an id that is installed.
   - **What differs is shown and decides.** The library compares rows, plugins, each address in the config, network entries, names of secrets, uses and
     hooks. If only the version and texts differ, the switches stay as they are. Else the rows that differ arrive off, and a new address on a plugin
     with a secret takes both roles, as in decision 15. The way back to the version before is held to the same, and to the trust of today.
   - For a pack it is one act. For remote code, until S6b, it is one page of numbered steps that goes on where it stopped: off, stop, replace, start, on.
     Settings and secrets stay.
   - Bundles of the release update with it. The first install copies `profile.yaml` into the home, and the copy hides a bundle that a later release
     adds: the page offers it.

### An act, its progress, its end and its undo

10. **An act is a record, not a connection.** `Start` writes a row into a table of the manager and returns its id, and the act goes on when the
    browser leaves. The `POST` answers 303 to `activity/{id}`, which asks again every 2 seconds until the end. The id is a hash over a random number
    of the form, the person and the request, as in Ask, so a form that is sent twice is one act. The row keeps who, what, each stage with its time and
    the end, and digests; the settings from before stay in a file of the home. It is kept for 90 days, and the audit chain for good. One that a
    restart ended is closed as interrupted. **An act that needs a second person waits in this record and goes on by itself** once that person agreed.
    Alternative: a stream. An act may restart `http-server` or `web` itself, and the stream then has no last line.
11. **The page says what the end means for the site.**

    | End | The page says | It offers |
    |---|---|---|
    | It passed, and it shows | What runs now, since when, and which rows restarted | Undo, as a new act: remove after an install, off after on, the settings or the version from before. A purge has none, and the page before it says so |
    | It was refused before a file was written | Nothing was changed, and why | The next step for that cause: trust, a secret, another version |
    | The generation was refused or did not hold | The site runs as before; which row, at which stage, its error | The form again, with what was typed |
    | A layer of Git says otherwise | Git decides this row | The lines for Git (decision 21) |
    | The way back failed, or nobody can tell | The site may be between two states; what runs now | The command that shows it, and no button |
    | It waits for a second person | Who can agree, and until when | The ticket. Nobody has to press again |

12. **What stops everything comes first.** A live generation with one denied row is refused whole. So after an upgrade that an installed plugin does
    not fit, the server starts without that plugin and then refuses every other change. Each page of the plugins shows that above all else, with the
    button that switches the row off. **No page promises beforehand what stops or restarts**: that is known only once a generation is planned. It
    says what is sure: a plugin arrives switched off, and if something that ran does not come back, all of the act is undone.

### The settings of a row

13. **A page writes the settings and the switch of rows that this site added, and of no other**: of an installed artifact or an optional bundle. A row of
    the shipped profile is shown with the place that sets it. Whoever could write `tenant-directory` or `dialer-guarded` could give himself every role
    or open the network, and whoever could switch off the notifiers could work unseen. The library holds this rule for each caller but the operator
    of the site on the host. The text replaces the whole config in the profile layer and names the one that was read: a second writer is refused.
    **A row that says who a person is takes two people**: one whose plugin registers `identities` or `chatSurfaces`, as two of the Slack bundle do. With
    a server of his own behind the address of the chat, one person could cast the votes of all others. The act waits on the ticket of decision 17.
14. **The form comes from `configSchema`, by a fixed table.** The validator of `sdk/plugin` reads these keywords and a few notes such as `default`,
    and refuses any other:

    | In the schema | In the page |
    |---|---|
    | A text, a number or a `boolean`, with `pattern`, `minimum`, `maximum` | One field. The default is shown, and written only if it is typed |
    | A list of texts or numbers; a map of texts | One line for each, or `name: value` |
    | An object with `properties` | A group of fields |
    | A list or a map of objects, and all else | A text in YAML, for this one key |

    11 of the 285 top-level fields of today need the last line, wholly or in part. *Edit as text* gives the whole config. Both end in the same
    `Validate`, and an error stands at its field. What the plugin checks beyond its schema is said when the row is switched on. `title`, `description`
    and `x-aiops-secret` become keywords, in a minor of `pluginApi`: no schema has a word of help today.
    **In a field with `x-aiops-secret` the manager takes `${secret:<name>}` and nothing else.** So a token that somebody pastes there is in no file,
    record or page. Every first-party schema has the mark before the form ships, by a test over names such as token, secret, password and dsn;
    `plugin check` asks for it of others. No page shows the value of such a field, nor any value of a row of the shipped profile: the name of the
    field and the layer that set it stand there.
    Alternative: a form that each plugin ships, which is a stranger's code in the page.
15. **A config that comes through the manager holds no `${env:}` and no `${file:}`.** They read the environment and the mounted secrets of the server,
    and a typed address could have them sent there. `${secret:}` reads the scope of the plugin alone. **Whoever changes the settings of a plugin that
    has a secret needs `secrets.write` too.** The store is asked for that, and not the manifest: seven first-party plugins have an address in their
    config and no network entry for it. Those manifests are mended, since the page reads from them what a plugin may reach.

### Secrets

16. **A page takes a secret and never shows it again.** The field is always empty, and the page says "there" or "missing". **Beside each name stands
    where it goes**: the row and the address of now. The form carries a digest of that, and `Put` refuses the value once the address is another. The
    value goes to `secretsAdmin` in the request that brings it, for the plugin in the path of the page alone. It is in no record, log, address or
    refusal. A config with `${secret:}` has a new value when its row starts, so the page offers to switch it off and on. A plugin that reads it by
    its name decides itself, as `tool-mcp` at each request. `connect.sh --secrets` takes `<owner>/<plugin>/<name>` too, for a site with a vault.

### Trust

17. **To add a signer is the strongest act of the product: whoever holds that key may bring rows and code to this site.** Its guards:
    - **A file of its own.** The manager writes `trust/added.yaml`, and still never `trust.yaml` or `operator/`. Both readers hold it to signers and
      indexes. With a root of distributions, `allowUnsigned`, `signed` or an owner `aiops` or `contrib` in it, the whole file counts for nothing. An
      index under the release key is the one exception for the two owners.
    - **The site decides whether, and who.** `trust.yaml` gets `additions`: `two-people`, the default, with `confirmers`, the subjects whose word
      counts; `one-person`; or `off`, which voids the added file. The installers write their approvers and platform admins there. No page writes this
      list. So a role that somebody gave himself, or a second account, confirms nothing. With no name in it the page gives the lines to add.
    - **By the fingerprint.** The person pastes the one that the publisher gives in a place of its own, and the server compares it with the key. Only
      then the page shows its own: people confirm what they see. An index does not vouch for a key. `key generate`, `plugin sign` and a new
      `key show <file>` print the fingerprint: today no command does, and the publisher could not give it.
    - **Narrow.** `acme/*` or `acme/logs`, for plugins without code. Two boxes, both off, let in more: *code in a process of its own*, and *Go code
      inside the server, which needs an image that you build*. The same act may let one index list that owner. The form shows whom the site trusts
      already, so a name that is nearly another one stands beside it.
    - **A second person.** The act opens a ticket of the kind `trust` with key, patterns, kinds and index. It is good for 24 hours, by a time of its own:
      a ticket has an hour today. It takes votes from the pages alone, with a sign-in for this vote. `approval` refuses other sources for this
      kind, and voters whom the ticket does not name. Chat shows it with a link.
    - **Heard.** The audit row and the record are written before the file, or the act is refused. A notice of the class approvals goes out, and who
      reads tickets sees on Now, for 30 days, what was added. An entry that was taken away stays on the page, with who and when.

    An index needs no second person: it is for discovery, and each artifact is checked by its own signature. What no new key can do alone: remote code
    runs only once somebody starts its instance by hand, and Go code only in a distribution that a root signed.
    Refused: a manager that writes `trust.yaml`, by which a page changes its own limits; commands and Git alone, which is no way for a browser.
18. **To take trust away needs one person.** The page says what goes with it, and the same act switches off the rows that came by that key. Else each
    later generation would be refused for them (decision 12). An entry of `trust.yaml` is taken away where it stands.
    **An id stays with the key by which it came**, as long as it is installed or has secrets or data: its secrets go by the id alone, and a removal keeps
    them. A new signer whose pattern covers such an id is refused, and so is an artifact by another key. The way is the act *Change of key*,
    which names each id that it hands over to both people, or a purge.
    Until that act is there the operator of the host installs by another key, as before: `aiopsctl` does not hold him to the old one.
19. **`trust.yaml` can come from outside the home**: `--trust <file>` of the server, which the chart fills from `kernel.trust`. Else a site on a
    cluster could neither name its first signer nor its confirmers.

### What a browser cannot finish

20. The page says what is left and where to do it, gives the text to copy, and looks again by itself. It knows whether the server is a container on a
    host or a pod, and gives no command for the one that it is not.

    | Kind | In the browser | Outside |
    |---|---|---|
    | A pack; a plugin of `contrib/` that the image has | Everything | Nothing |
    | An optional bundle of the release | Everything of ours, two of its rows with a second person | The engine or the app that it drives |
    | Remote code on Compose | Install, settings, secret, on | `aiopsctl plugin start <id>` on the host, again after each new image of the server; the stop after off or remove |
    | Remote code on a cluster | The same | The entry of `plugins.remote`, with its Secret and certificate |
    | Go code | What it is, and whether the site takes it | `dist.yaml` with the lines given, `dist build`, `dist sign`, `dist use`; or another image |
    | Any of them in a registry with a password | The same as above | Once for each registry: its entry in `registries` |

    **Remote code on a cluster is a goal for step 7.** It needs four changes. The library refuses a unit where the server has the user
    65532, as each server of the chart has. That rule is about one host, so a config of `operations` says that a cluster starts it, and no unit is
    written. A plugin with network entries needs an image that `dist use` alone records. The key of an instance is made in a volume that nobody can
    read: `aiopsctl plugin identity <id>` makes it where the Secret is made, and prints the entry. And `plugins.remote` gets `pullSecrets`.
    **The certificate of the instance stands in that entry, and no page takes one**: it alone says which program speaks as the signed plugin and gets
    its settings with the secrets. The page shows its fingerprint.

### A site that is run from Git

21. **A row belongs to Git or to the site, and Git wins.** The library composes with the `--patch` files too, and `Site` names the layer that set
    `enabled` and `config`. Where that is a `--patch` file, the page says so, and its form ends in the lines to put there, for this one row. An act on
    it is refused before anything is written. Today it leaves an entry that comes to life once the line has left Git. The lines hold the settings and
    leave the switch to the page: with `enabled: true` in Git, the install on a new cluster would be judged with the row on, fail for its missing
    secret, and be undone.
22. **That Git says what is installed gets a record of its own**, after both roads work: a list of plugins in the values, a site that takes changes from
    Git alone, and secrets from the cluster. That record has to hold: the manager installs an entry with its rows off, whatever Git says, lists
    what is missing, and follows Git once secret and process are there; a Secret of the cluster fills the scope of a plugin, at the start and when it
    changes. Until then a new cluster gets the settings of its plugins from Git and not the plugins, and the page says so.

### The definitions, and the split of roles

23. **What they lack and get**, each in the pull request that needs it, with its fake and its suite, and for the manager its route:

    | Where | What |
    |---|---|
    | `pluginManager` 0.2 | `Site`: artifacts, the rows with their layers and schemas, trust; the shelf of the release in step 6. `Wants`: names of secrets and where they go, for `secrets.write`. `Start`, `Act` by the new id and `Acts` (0.3). Acts: rows on, off and configured in one; install with the digest that was read; replace and trust in steps 8 and 5, respectively |
    | its `wire` | A cause for each of what is one word today, `refused`: `untrusted`, `gate`, `not-started`, `git`, `config`, `taken-down`, `key-changed`. The page picks the next step by it |
    | `operations` | The same for the library; `Catalogue`; the comparison of two versions; `Inspect` with the signature verified, title, licence, network, schema and the answer of the gate |
    | `approval` | The kind `trust`; in a request, who may vote, from which surface, and a time of its own |
    | `tenants` | The rule that keeps the last `tenant-admin`. It is in `admin-api` today, and a page would go past it |
    | `dist/dist.yaml` | `aiops/web` among the consumers of `pluginManager` and `secretsAdmin`; of `operations` and `platformSql` never |

24. **The pages are on `api`, the manager is on `worker`, and nothing between them is a connection.** Both shipped sites run one process with every
    role, so a page calls the manager there. A process of `api` alone has none, and the page says so, as the route does with 503. When the roles are
    split (S4b), a provider of `pluginManager` on `api` hands an act over as a job and reads its record, and no page changes. Refused: a call from
    `api` to the worker, with a credential that may do everything; the manager on `api`, which would need `platformSql` there.

## The order of the pull requests

By road and not by layer. The sizes S, M and L are a guess, and an L is cut again where it can be.

1. **Ground (M).** This record; the installers name a `platform-admin`; the landing; the definitions ask for the permission; the three commands print
   a fingerprint.
2. **To read (L).** The library reads the `--patch` files; `--trust`, `kernel.trust` and `additions`; `Site`; `plugins`, one plugin and `trust`.
   `Site` has the names of the settings and of the secrets, and no value. The schemas come with 4, and the shelf of the release with 6.
3. **By address (L).** Records of acts, the fresh sign-in, `activity`; `add` with `registries`; on, off, remove and undo. A purge from a page comes
   with 5, since it waits for a second person in the record of its act. Until then a row that says who a person is goes on by `aiopsctl` alone.
4. **Settings and secrets (L).** Decisions 13 to 16, with the marks in each schema and the mended manifests. *A pack of a publisher whom `kernel.trust`
   names is finished in the browser.*
   Note of 2026-12-30: a form writes `set` with the fields that changed (ADR-059, the addition of that date), and the text writes `config`. A field
   that Git sets holds that field and *Edit as text*, and not the other fields of its row. An undo follows the same rule.

**Goals for 0.3.0 (not complete):**

5. **Trust from a page (M).** The ticket, the confirmers, the change of key. The goal is for users to add their own plugins: packs entirely in the
   browser, and remote code on Compose with one command on the host as well.
6. **The catalogue (L).** The shelf of the release; indexes: add, widen, take away; what was taken down. **Publish the project's index with at least
   one signed pack that installs from the browser.** Without it the shelf of a new site would be nearly bare.
7. **Remote code on a cluster (M).** It depends on 4 alone, and can go beside 5 and 6.
8. **Another version (M).** Decision 9.
9. **People (S).** Bindings, and platform users on a route of their own.

**Later, in records of their own:** decision 22; senders; the audit chain of the platform as a page.
**What waits for the enterprise edition:** prices, billing, entitlement and paid plugins; a service that verifies publishers, reviews, curates or
ranks; third-party plugins on hosted. A community can have its own index, and so its own catalogue here, without us.

## Refused for ever

- A plugin that its install switches on, an update that installs itself, and a page of a plugin inside the administration.
- An upload of code or of a private key; a key taken without its fingerprint; a page that writes `trust.yaml`, `allowUnsigned` or a file of Git.

## Consequences

- The process that faces the internet can be asked to install, where the operator turned `administration` on.
- A registry credential reaches the kernel, where the operator gives one. It should be able to pull and nothing else.
- A site with one administrator chooses `additions: one-person`, or adds signers in `trust.yaml`.
- The manager gets a schema with one table, and Compose one more writable directory, `trust/`. The commits that build it edit `00` sections 3.3, 4.4,
  5.4 and 6.1, `02` section 2.3, `03` sections 2, 3 and 9, `docs/install/`, and ADR-067 by a dated note.

## Tests

- Every form of the administration is sent as every role, and each but its own is refused. None is there with `administration: false`.
- A write is refused with an old sign-in, another origin, or a sign-in for another form. A form that is sent late loses nothing but the secret.
- A vote on trust from chat, from the API, from a person who is not named, or from who asked counts for nothing.
- Markup in an index or a manifest comes out as text. A secret is in no answer, record or log. The form of each schema gives a valid config.
- `trust/added.yaml` with each thing that it may not say counts for nothing. A removed key leaves no denied row. Another key gets no secret of an id.
- A version with another address arrives off. A digest that was taken down is refused by its reference and by Undo.
- The bundles of the closed list patch no row that they do not insert.
- For each layer: who set the value, a refusal with nothing written, the lines for Git. The process ended at each stage of an install.
- The whole road on the distribution, on Compose and on the chart: index, trust, install, settings, secret, on, another version, off, remove.

## Not verified at this date

- Nothing was run: what the chart refuses is read from the code.
- **Which issuers send `auth_time` for `max_age`**, as OpenID Connect demands. Before pull request 3 those that the guide names are tried, and
  `docs/install/web.md` gets the table.
- How a GitOps tool treats the volume of the home when it prunes, and whether a file lock holds on network storage.
- Who signs and serves the index of the project, and whether publishers will show a fingerprint. The guide for authors has to ask for one.
