# The web interface

The server has pages for people, under `/ui/` of its public listener. The design is
[ADR-072](https://github.com/mutex-solutions/aiops-platform/blob/main/docs/adr/ADR-072-web-interface.md).

- **Now**: tickets that wait, pages that nobody acknowledged, whether anybody can be paged at all, open incidents.
- **Incidents**: one incident with its alerts, what the investigation found, any listed suspect change, its change,
  its pages and its history. A suspect is not a confirmed cause. A person can acknowledge a page, ask for an
  investigation, resolve an incident, merge it into another one, and say whether the agent was right.
- **Ask**: a question to the agent, with the steps of its work as they happen, and its answer.
- **Changes**: the list shows only changes asked for here. A change reported by a sender, such as a GitOps sync,
  opens by ID or from an incident that names it. An approver votes on [tickets that wait for an approval](#voting-on-a-ticket).
  To ask for a change stays with `aiopsctl`, the API and chat.
- **[Findings, Fleet and Site](#findings-fleet-and-site)**, which read alone.

It is the row `web`, which ships **switched off**: it needs the address of your site and a client of your
issuer.

## What you need first

- **HTTPS in front of the public listener.** The server speaks plain HTTP, and the Compose files put no HTTPS in
  front of it. The cookie of a session is `Secure`, so put a proxy or an ingress with a certificate there.
- **The row `identity-oidc`**, which you have if people can sign in with `aiopsctl`. It says who a person is.
- **A client at your issuer** for these pages: confidential, authorization code flow with PKCE, with the redirect
  URL `<the address of the site>/ui/sign-in/back`.
- **The same audience.** `identity-oidc` takes the ID token of this client only if the client id is the audience
  of that row. If it is not, have the issuer put the audience of that row into an access token of this client,
  and set `token: access_token`. Do not add a second `identity-oidc` row for the same issuer with another
  audience: the two refuse each other's tokens.
- **The groups in that token**, where a role comes [by a group](self-host-full.md#the-people-and-their-issuer): give this client the
  same mapper. A token without the claim says that the person is in no group.

## Switch it on

1. Hand the secret of the client to the site, on the internal listener, with a token of a `tenant-admin`:

   ```sh
   curl --cacert <certificate> -X PUT -H "Authorization: Bearer $AIOPS_API_TOKEN" --data-binary @client-secret \
     "https://localhost:8081/v1/admin/secrets/aiops%2Fweb/client-secret"
   ```

2. Add the row to the patch of the kernel (with Helm, under `kernel.patch` of the values), and start the kernel
   with it:

   ```yaml
   - id: web
     enabled: true
     config:
       publicURL: "https://aiops.example.com"   # as people type it, with no path
       issuer: "https://login.example.com"      # that of identity-oidc, byte for byte
       clientID: "aiops-web"
       clientSecret: "${secret:client-secret}"
   ```

3. Open `https://aiops.example.com/`.

| Field | Default | What it is |
|---|---|---|
| `publicURL` | | The https address of the public listener. `http` is taken for `localhost` alone |
| `issuer`, `clientID`, `clientSecret` | | The issuer and the client. The secret is required |
| `scopes` | none | Asked for beside `openid` |
| `token` | `id_token` | Or `access_token`, see above |
| `session` | `8h` | How long a session lasts from the sign-in, `24h` at most. Use does not make it longer |
| `pillar` | `incident` | Whose agent gets a question, as in the row `ask-api` |
| `administration` | `false` | [The administration](#the-administration) in these pages |
| `freshSignIn` | `true` | Ask for [a recent sign-in](#before-an-act) before taking an administration form |

## Links to an incident

A page of the on-call provider and a notice name an incident. Give the two rows that write them the address of
the site, and they link to it: to its page under `/ui/` while the row `web` is on, and to the API while it is off.
You change nothing here when you switch `web` on or off.

```yaml
- id: paging
  set: {publicUrl: "https://aiops.example.com"}
- id: router
  set: {publicUrl: "https://aiops.example.com"}
```

These `set` entries change only `publicUrl`, so a later patch can keep settings such as `watchdog: expected` on
`paging`. If you are editing the existing `config` entry itself, as in
`deploy/compose/self-host-full/kernel.patch.yml`, add `publicUrl` to that map and keep the rest: `config` replaces
the whole config, and one patch item cannot have both `config` and `set`. In a notice the address goes through
the same scrubbing as every text, so one that is an IP address is masked: use a name. The dashboards do not
link to these pages yet.

## Who sees what

Each section of a page, and each button, asks for the permission of the API route of the same data, by the roles that
you bind or give a group (`viewer`, `operator`, `approver`, `tenant-admin`). Whoever lacks the role reads which one it takes. A person
with no role gets a page that names the subject to bind.

If a role does not open a page, the refusal names the roles that can open it and gives a link to send, without the
query. A refused form is not sent again.

Without a requested page, people with a tenant role that opens Now go there after sign-in. A `platform-admin`
without a tenant role goes to Plugins when administration is on, and stays at the landing otherwise.
Naming a `platform-admin` does not turn on the web interface.
See the [installation guide](self-host-full.md#check-the-site) to name a `platform-admin`: by the claim `sub`, since no
group gives this role. A `tenant-admin` does not get it by an upgrade.

| What | Role |
|---|---|
| Incidents, pages, changes, findings; the steps of an investigation | `viewer`, `operator`, `approver` |
| Fleet | any of the four |
| Tickets | `approver`, `tenant-admin` |
| To vote on a ticket | `approver`, and any further role that the tier table of `approval` asks for |
| To acknowledge, investigate, resolve, merge or rate | `operator` |
| To ask the agent; what the tools gave back to an investigation | `operator` |
| Site | each section [its own](#findings-fleet-and-site) |
| [Administration: plugins, settings, trust and activity](#the-administration) | `platform-admin`; some settings changes also need `tenant-admin` |
| [Administration: plugin secrets](#plugin-secrets) | `tenant-admin` |

- **A merge cannot be undone**, and it takes back the changes that wait for an approval on the incident that ends. The
  page before it says so.
- **A question and its answer** are shown to the person who asked and to nobody else, also one that was asked with
  `aiopsctl` or in chat, if you know its run id: `/ui/ask/<run>`. No service lists the questions of a person, so there
  is no list, and no page can stop a question that is under way.
- **What the tools gave back** can hold lines of your logs. If a person asked for the investigation, only that person
  sees it. Whoever else sees the incident sees what was read, when, by which query, and what the agent said of it.

## The administration

**Admin** is below `/ui/admin/` on the public listener. A `platform-admin` manages plugins. A `tenant-admin`
manages their secrets and can follow a link to a secrets page without access to Plugins. Administration is off,
and its addresses are not there, until either:

- the installer was given a `platform-admin`: `kernel.people.platformAdmins` of the chart or `--platform-admin` of `prepare.sh` switch it on, by the
  variable `AIOPS_REF_ADMINISTRATION=on` of the server;
- the row `web` has `administration: true`.

**Plugins** (`/ui/admin/plugins`) shows what this site has added and how it is running, apart from what comes with
the release. The release inventory shows which of its mounted rows are well. If a row blocks other changes,
the page shows why and offers to switch it off where the page can do so.

Choose **Add by address** to read an `oci://` address or an `owner/name@version` listed in one of the site's
indexes. The page shows what the site knows before what the
publisher says. If no trusted key signed it, the publisher's description is not shown. Read what it may do,
then confirm the install. The install is for the digest you read, and its rows arrive switched off. Nothing
switches itself on.

The server makes the pull. For a registry on a private address or one that asks for a password, the operator
names its exact OCI authority in `registries` of `plugin-manager`: `registry.example.org`, or
`registry.example.org:5443` when the port is not 443. Do not include `oci://` or a repository path. Give the
server a Docker `config.json` with permission to pull and nothing else, not a password in the Add form.
See [plugin registries](self-host-full.md#plugin-registries) for Compose and Helm. A token service or a redirect
on a different private authority also needs to be named, unless that authority is in the site's `trust.yaml` as an index.

Open an added plugin to see what is still missing, its rows and their health, and its settings and
where they are set, including overrides of settings and switches from the home or Git. The page shows what the
site knows about the installed artifact and, separately, what the publisher says it may do.

Use **Switch it on** when its rows are ready, or **Switch off or remove** to see what stops, what stays and how to
go back. Removing a plugin keeps the site's settings, its secrets and its stored data. Where Git decides a row,
make the change in the file named by the page.

A `platform-admin` can install, switch and remove added plugins here, but cannot switch on a row that identifies
people or adds a place to use chat. That would take two people in the browser, and these pages do not ask for a
second person. The operator of the host can use `aiopsctl plugin enable <row>`.

**Activity** (`/ui/admin/activity`) shows who asked for each plugin change, what happened and how the site was left.
A change goes on after you leave the page. When **Undo** is offered, it starts a new change.

**Trust** (`/ui/admin/trust`) shows the site's trust settings for plugin publishers and indexes. To trust a new
publisher, the operator names its key in the site's `trust.yaml` or in `kernel.trust` on Helm. There is no page
to change trust, browse a catalogue or replace an installed version.

On Compose, run `aiopsctl plugin start <id>` on the host before switching on remote code. After switching it
off or removing it, follow any stop command in Activity: the server does not stop that process. On a cluster,
the remote process and its certificate belong to the `plugins.remote` entry in the chart, not to these pages.
Go code that is not in the server image needs another image or a distribution built, signed and put into use
by the operator. To ask to erase a removed plugin's stored data, the host operator uses `aiopsctl plugin purge <id> --confirm`.

### Plugin settings

**Before enabling administration on an existing site**, review the settings of added plugins and bundles.
Older schemas may not mark credentials with `x-aiops-secret`. The page shows unmarked values to a
`platform-admin`. Move any literal credentials to the secret store and use `${secret:<name>}` references
instead. Upgrade every server that reads the profile before saving changes: older servers reject `set`.

Under **Plugins**, open an installed plugin or optional bundle and find **Settings**. The form comes from the
row's config schema. It shows ordinary values and where each field was set, or the default if nothing sets it.
The browser cannot edit rows of the shipped profile. Rows that identify people or provide a chat surface still
have to be configured by the host operator.

The field form saves only changed top-level fields (`set`); changing a list or map replaces that whole field.
Clearing a field removes it from the profile layer. A lower value can then take effect unless a whole `config`
in the profile replaces the lower layer. **Edit as text** replaces the row's whole `config` with YAML. If the page
hides a value, it offers **Read as text** instead, so saving the whole config cannot drop the hidden value.

The form offers **Save and restart it** for a running editable row, or **Save and switch it on** when an off row
is ready. Each save names the digest of the settings you read. If those settings have changed, nothing is
written: reopen the page and review the new values before trying again. Settings saved from the browser go in
the profile layer in the server's home. Check **Activity** to see whether the change passed and what is running.
It shows the changed fields, not their values, and offers **Undo** where available. The previous settings that
Undo needs stay in the home.

Settings from a higher layer, such as a `--patch` file from Git or `aiops.patch.yml` in the home, take precedence.
A `set` in such a layer holds only the named fields; you can still change other fields on the same row. A
`config` holds the entire row's settings. In either case you cannot replace the whole config from the page.
For settings held in Git, choose **Write the lines for Git** and apply the proposed `set` lines to the named
file yourself. The page does not write that file or add an `enabled` switch to the proposed lines.

Use `${secret:<name>}` for a field marked as taking a secret, not the token or password itself. A reference
names a secret in that plugin's scope; the stored value is never shown. The settings form does not accept
`${env:…}` or `${file:…}` references. Changing settings for a plugin with a stored secret also requires
`secrets.write`, which belongs to `tenant-admin` and does not come with `platform-admin`. With `freshSignIn: false`,
that change needs a second person. The web interface does not handle that approval yet; ask the host operator.

### Plugin secrets

Send the secrets link from the plugin or bundle page to a `tenant-admin`: `/ui/admin/secrets/<owner>/<name>` for
a plugin, or `/ui/admin/secrets/<bundle>` for a bundle. Under **What it asks for**, the page shows the rows and
destinations it knows and marks each secret as **There** or **Missing**. Check where a secret goes before you
choose **Give it** or **Replace it**. The form's digest ties the write to those destinations. If they have
changed, the site refuses the write; review the new destinations before entering the value again.

Use **Sign in again** when asked, **before** typing the value. If the sign-in is no longer fresh when you submit,
the value is discarded and you get an empty field after you sign in again. A secret goes to the site's encrypted
secret store, scoped to the tenant, plugin and name, not to the profile or Git. The audit log records the name
and scope, not the value. The value is never shown again or kept in a resumed form or an address. With
`freshSignIn: false` you can give a missing secret or take one away, but cannot replace a stored one from the page.

Saving or removing a secret does not restart a row. A row that reads a `${secret:…}` reference at startup takes
the new value when it next starts. After you give or replace a secret, **What happens next** gives the restart
steps or a link to send to a `platform-admin`. A `platform-admin` can
switch a running affected row off and then back on as two separate acts, where the site permits it. Where Git
owns the switch, make the change outside the browser. A plugin that reads a secret by name at runtime may pick
it up without a restart.

### Before an act

When an administration form needs a fresh sign-in, you go to the issuer and sign in with the same account. Back
at the site, check what will be sent and press **Go on**. The site seals one form per session for an hour, also
letting you recover ordinary entries from a refused settings act. It does not keep entries from fields marked
as taking a secret. On the [secrets page](#plugin-secrets), it keeps no form;
you enter a value only after signing in. A sign-in counts for 10 minutes from the time the issuer says you signed
in, not from when you press the button.

The issuer must honor `prompt=login` and return `auth_time` in the ID token when asked with `max_age=600`, even
when the site uses an access token for identity. If the issuer cannot do that, `freshSignIn: false` lets the session
alone authorize ordinary acts, so whoever copies a session can do those too. The restrictions on changes that
involve [plugin settings with stored secrets](#plugin-settings) and [secret replacement](#plugin-secrets) still apply.

## The live steps

The steps come over a connection that stays open (server-sent events), from `/ui/ask/<run>/steps` and
`/ui/incidents/<id>/runs/<run>/steps`. A proxy in front must not hold such an answer back, and must let it stay open
for longer than the 15 seconds between two signs of life. One person has 4 of them at once in a process, and a
process has 256; a page that gets none asks for the steps every 15 seconds. A connection ends within 15 seconds after
the session or the role.

In a process with all roles, a question ends with the process. Its page says that it failed only once the time that
it had is over, some minutes later. The same goes for a question that waits and that nobody takes up again.

## Voting on a ticket

- Read it from the top: what is written, where, what it touches, the warning, how to undo it, who asks. The buttons
  come last. Who asked for it has no vote and reads why.
- A vote is for the ticket as the page showed it. If its level, the number of approvals, its end or its votes
  changed after you opened it, the vote is not taken. The page says what is different and asks again.
- The page has no buttons where it cannot show whole what the ticket stands for, as with a very long plan or a
  ticket from before the upgrade whose change it cannot find. `aiopsctl approvals show` and the API still work.
- Approved is not written, and written is not solved. The page of the change says how far it is.

## Sessions

Signing out ends the session here, not at your issuer. A new client secret ends every session. A person
whom the issuer locks out, or takes out of a group, keeps the session and its roles until it ends. To stop them at once, take the
role away here: a bound one by the API, one by group in the configuration.

## Findings, Fleet and Site

- **Findings**: the score with what it does not know, the score of the last 14 days, the open findings, the decisions
  on risks with the time at which each ends, and the controls. The entry is in the menu where the site has the row
  `compliance`.
- **Fleet**: the agents with their last contact, version and state, why one refused its configuration or gets no new
  one, and the published documents. An agent has a page with the revisions of the documents that select it. The entry
  is in the menu where the site has the row `fleet`, which comes with the agents.
- **Site**: every person with a role can open it, and each section asks for a role of its own:

| Section of Site | Role | What it shows |
|---|---|---|
| Who is called | `viewer`, `operator`, `approver` | The bindings, who is on call now, whether anybody can be paged, and the last beat of the alert router |
| People and roles | `tenant-admin` | Who holds which role in this tenant |
| Who may send us alerts | `tenant-admin` | The names of the senders and since when each has a token, never the token |
| Audit log | `tenant-admin` | The last 20 entries and the last seal |
| Plugins | `platform-admin` | Each plugin of the process that wrote the page, with its version and state |

People and roles, the senders and the plugins were on the internal listener alone before. With the row `web` on, a
person who signed in and has the role reads them on the public listener too. A `platform-admin` needs a role in the
tenant as well to open the page. Site does not show why a plugin failed. The internal listener shows it at
`GET /v1/admin/plugins`; [Administration](#the-administration) shows the reasons for rows of an added plugin.

### Export the audit log

The page shows the end of the log. This prints all of it and then computes the seals again, with a token of a
`tenant-admin` in `AIOPS_API_TOKEN` and the address of the public listener in `AIOPS_API_URL`:

```sh
aiopsctl audit export > audit.jsonl
aiopsctl audit verify audit.jsonl
```

The page does not verify the seals. `audit verify` does, up to the last seal in the file.
