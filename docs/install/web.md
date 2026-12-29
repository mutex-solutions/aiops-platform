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
| [Administration](#the-administration) | `platform-admin` |

- **A merge cannot be undone**, and it takes back the changes that wait for an approval on the incident that ends. The
  page before it says so.
- **A question and its answer** are shown to the person who asked and to nobody else, also one that was asked with
  `aiopsctl` or in chat, if you know its run id: `/ui/ask/<run>`. No service lists the questions of a person, so there
  is no list, and no page can stop a question that is under way.
- **What the tools gave back** can hold lines of your logs. If a person asked for the investigation, only that person
  sees it. Whoever else sees the incident sees what was read, when, by which query, and what the agent said of it.

## The administration

**Admin** in the menu is for a `platform-admin`, below `/ui/admin/` on the public listener. It is off, and its addresses are not there, until

- the installer was given a `platform-admin`: `kernel.people.platformAdmins` of the chart or `--platform-admin` of `prepare.sh` switch it on, by the
  variable `AIOPS_REF_ADMINISTRATION=on` of the server;
- or the row `web` has `administration: true`.

**Plugins** (`/ui/admin/plugins`) shows what this site has added and how it is running, apart from what comes with
the release. The release inventory shows which of its mounted rows are well. If a row blocks other changes,
the page shows why and where to switch it off.

Open an added plugin to see what is still missing, its rows and their health, and the names of its settings and
where they are set, including overrides of settings and switches from the home or Git. The page shows what the
site knows about the installed artifact and, separately, what the publisher says it may do. It shows the names
of secrets the plugin asks for, not whether they are there. No values of settings or secrets are shown.

**Trust** (`/ui/admin/trust`) shows the site's trust settings for plugin publishers and indexes. These pages read
the plugin manager in the same process. There is no catalogue page. Nothing can be changed here; plugin management
still uses the host or the internal listener.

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
