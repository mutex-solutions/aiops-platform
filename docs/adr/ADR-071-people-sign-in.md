# ADR-071: Roles by group, and a sign-in for aiopsctl

- Status: **decided 2026-12-29 under the owner's delegation of 2026-12-05**, for the version after 0.1.1. The owner asked
  for both after the first install for a team whose tools sign in through one Keycloak realm. Built with this record;
  the last section has what no test stands behind.
- Scope: how a group of the issuer gives a role, what of that is kept and for how long, how a person gets a token for
  `aiopsctl`, where the token lies, and what the installers and the chart ask for.
- Related: ADR-065 decision 13 (`authz`, the roles), ADR-066 decisions 2 to 6 (verifiers, the approval floor) and its
  additions on P04 (`http-server`, the steps of a request) and on the Slack bundle, ADR-067 decisions 9 and 10 (the site
  operator, `aiopsctl` on the home), ADR-068 as built, "auth-endpoints" (the open route), ADR-042 (schema versions).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

**Roles.** A role belongs to a platform subject, `<issuer>#<sub>`. It stands in `tenant_binding`, by the row config
`admins` of `tenant-directory` or by `PUT /v1/admin/bindings`, and `Authz.Check(ctx, subject, permission)` reads it at each
call. So whoever installs a site looks up the `sub` of each person, and somebody has to remember who leaves.
Grafana and Argo CD take the groups of the token.

`Check` gets a subject and no token, and it is not only asked inside the request of that person:

| Who asks | Is a token there? |
|---|---|
| `http-server`, for the route; `approval`, for the vote that is cast now | Yes, in the context: `identities.FromContext` |
| `tools` and `harnesses`, for each tool of a run that a person began. A worker may do it, minutes later | No, a subject alone |
| `approval`, for votes given earlier: at the next vote on the ticket, and in `Recheck` before the action | No |
| `chat` and `chat-surface-slack`, for a linked Slack account | No, and there never was one |

A design that reads the groups of the request and nothing else lets a person ask a question and gives the run no tools, and
it voids an approval before the action is made.

**Tokens.** Seven commands take `AIOPS_API_URL` and `AIOPS_API_TOKEN`, each with its own copy of the code. Two of them,
`command-signals` and `command-harness`, call the internal listener alone. A
person takes the token from the issuer by hand. Many issuers let it live for five minutes. A realm that signs people in by
a code in a mail has no password that a command could send, so a browser is needed, and the terminal is often on another
machine than the browser.

## Decision: roles by group

1. **The verifier reads the groups, the directory gives the roles.** `identity-oidc` takes the groups from the token that
   it has verified and puts them into the claim. `identities` hands them on in `Caller`, which no plugin can make. The
   row config of `tenant-directory` says which group gives which role, beside `admins`.
   Why: `identities` says who somebody is and `authz` what he may do (`sdk/def/identities/v0`), and this keeps it so.
   Refused: roles out of `identity-oidc`, by which each verifier could give any role; the user information endpoint or the
   admin API of the issuer, which is a call at each request, or a credential that reads everybody.

2. **One claim at the top level of the token, a list of texts: `groupsClaim`, by default `groups`.** Nothing else of the
   token is asked, and no header, query or answer of the issuer counts. Where the claim is missing, or is
   anything but a list of texts, the token is as good as before and has no groups: who has a role by `sub` keeps it.
   - *Nested claims* such as `realm_access.roles`: no. A dot is a legal character of a name (`https://example.com/groups`), so a path needs
     a syntax of its own, and Keycloak writes groups or roles under any flat name.
   - *A single text* in place of a list, as some issuers write one group: no. It has none, and `aiopsctl whoami` says why.
   - *Huge*: the server takes 64 KiB of headers in all, so no second limit. A proxy before it often takes 8 KiB for one
     header and answers 400 by itself. An issuer that leaves the claim out when it is too long, as Entra ID does, gives no groups. For both,
     have the issuer send what this site needs alone: at Keycloak the roles of the client, given to groups there, by the mapper
     `oidc-usermodel-client-role-mapper` with the claim name `groups`.
   - *What a person can edit is no claim for this.* A mapper that writes an attribute of the user's own profile gives him each role
     that he types.

3. **The mapping is `groups: [{group: "<issuer>#<name>", role: <role>}]` of the row `tenant-directory`.** The form is that
   of `admins`. A group has the issuer before it, since two issuers may both have `admins`. The name is
   compared byte for byte, with no pattern, no prefix and no folding of case.
   - The roles are `viewer`, `operator`, `approver` and `tenant-admin`: those that a tenant administrator gives a person by
     hand. `harness` is that of a process, and is refused.
   - **`platform-admin` is refused too.** Its holder installs plugins, which is code in the server. Who gets it stands
     in the config by `sub`, so the site says so for each person. The site operator is somebody else: who holds the key
     of the home. No token makes one.
   - `tenant-admin` and `approver` do not imply each other, here as there. Nobody approves what he asked for himself: that rule
     compares subjects and knows no group, so it holds for each combination.
   Alternative: a route or a table for the mapping. It is an answer of the site like the issuer, and one
   that a tenant administrator could change would let him give away `tenant-admin` to people that he does not name.

4. **Roles by `sub` and by group add up, and nothing subtracts.** A person has the union. Every config without `groups`
   behaves as before: no query more, no write, the same answers.
   Alternative: groups in place of bindings. The site whose issuer drops the claim would then have no administrator.

5. **In a request the token of the request decides.** `Check` with the subject of the caller in the context takes the
   groups of that caller, computed at each call, where the tenant of the caller is the one of the handle. So a person who leaves a group loses the role with the next token,
   and the life of a token is the bound: at Keycloak five minutes by default. A session of the web interface has the groups of its sign-in, so
   there the bound is the session, 8 hours by default (ADR-072 decision 8).

6. **Behind the request, what was seen last counts for one day, for two askers alone.** `tenant-directory` keeps one line per
   person, `group_member`: the groups that the config maps, the roles that they gave, and when they were seen. It is written
   when it changes, and once an hour otherwise. `tenants.LastSeen(ctx)` asks for it, and only `tools` with `harnesses`, for
   the actor of a run, and `approval`, for a vote that was given before, do. Without that mark a `Check` with no
   caller reads the bindings alone, as it always did.
   - One day covers a ticket (one hour by default) and any run. A tier whose tickets are open for longer has votes that lapse:
     an approver by group then votes again, or is bound by `sub`.
   - Whoever left the group cannot do anything new with it, since no token of his says it. What he set in motion
     goes on for a day at most. A newer token without the group ends that at once, whether the claim is empty or missing.
     The line is what was seen last: an older token that is used again before it ends brings the group back. That gives nobody
     more than to show no newer token does. For the same reason each client whose tokens the site takes sends the claim, or its
     tokens take the line away.
   - The caller of the request goes before the mark: with both, the token decides. The mark is put on the context of the one `Check`, and on
     no context that a tool or a handler gets.
   - To end it at once, take the group out of the config, or have another person deny the ticket.
   - Only the roles that the config of now gives to the kept groups count. A mapping that is taken away is gone at once, and a
     role that is added waits for the next request of the person, since the chain does not have it before.
   Refused: roles written into `tenant_binding` at the sign-in, where nobody could tell them from those given by hand and
   which nothing takes back when a person never comes again; the groups inside the task of a run, which is a change of the
   definition, its remote form and the ledger, and leaves the votes unsolved; the memory for everybody who asks, which would give a
   Slack account a role on some days.

7. **The chain says where a role came from before the role counts.** When the kept line changes, the same transaction
   writes the record `tenant_member.changed` into the chain of the tenant and the event of that name: the actor and the
   object are the person, and the detail has `groups` and `roles`. If it cannot be written, the check is an error and the
   request gets 503. So for each decision the last such record before it, with the `tenant_binding` ones, has every role that the
   person had at that time, and a changed mapping shows with the next request of each person. It may have more than he had:
   nothing is written when a line lapses after its day or a mapping leaves the config, until he comes again. The time
   of the record and the config of the site say which.
   Every other record is as before: the actor is `<issuer>#<sub>`, never a group.
   Alternative: the groups in each record. They would be the same text thousands of times, in all writers.

8. **Names from the token are text of a stranger.** They travel as a JSON list, so no name can hold a separator and pass as two.
   Only a name that equals one of the config is ever kept, logged or recorded. So a hostile name can fill no
   table and write no line.
   What stays with the site: **who may make or name groups at the issuer gives out these roles.** Keycloak with
   short names calls the group `/guests/platform-admins` `platform-admins` too, so the guide maps full paths.

9. **What outlives a group.** Who has `tenant-admin` by group can bind himself or others by `sub`, and make tokens. Those stay when he
   leaves, as they do for an administrator named by hand. Each is a record of the chain with him as the actor. The guide
   says to look there.
   - **Who leaves `admins` of the config loses the role** (decided under the owner's delegation of 2026-12-05; it changes the
     note of 2026-12-24 in ADR-065). At its next start the row takes back each pair that an earlier config named and
     this one does not, in every tenant and over the platform, with the record `tenant_binding.removed` or
     `platform_user.removed`. Before, he kept the role for good with no word of it, and so would everybody
     whom a site moves from `admins` to a group. The first start of this version does it for those who left the config before, too.
     - *The config wins over the hand.* A binding does not say who made it, so a pair that was named and is bound by hand as
       well goes too. A pair that no config ever named stays. One that is named again later is given its role again, also where
       the API took it back in between.
     - *The last platform user stays*, by the rule of the definition (`ErrLast`), and each start warns of him. The last
       `tenant-admin` goes: whoever writes the config can name another one at any time.
     - A process that starts with the config of before, in the middle of a roll-out, gives the role back until the next start.
     Alternative: a warning at each start and nothing more. The one who left would then still administer the site.
   - **The API keeps the last bound `tenant-admin`, also where a group gives the role** (decided under the same delegation). An
     issuer that drops the claim would else leave nobody who may bind. An administrator by group who has to remove
     that person binds another `sub` first, such as his own, and then deletes; the answer 409 and the guide say so.

10. **Tenants, service tokens, Slack.** One `identity-oidc` row vouches for one tenant, and groups count in the tenant of the
    caller alone. A service token, the secret of an agent and the site operator have no groups. A Slack account has none
    either: it is linked to a subject and brings no token, so **who works from Slack is bound by `sub`**. What he asks there
    runs with his roles as decision 6 has it.
    Refused for now: the memory for Slack. The bound would be a day and not the life of a token, in the place where most
    approvals are given.

## Decision: aiopsctl login

11. **One flow, the device authorization grant (RFC 8628).** `aiopsctl login <address>` prints an https address and a
    code; the person opens it in any browser, on this machine or on a phone, signs in as the issuer
    asks, and the command goes on by itself. It is the same with and without a display, over ssh and in a container.
    It opens no browser: a terminal makes the address a link, and to start one is a different program on each platform.
    - *Authorization code with PKCE on a loopback address*: refused as the second flow. It needs a listener in a
      plugin, which plugin vet refuses, and pages, and it fails where the browser is on another machine, so it could not be
      the only one.
    - **The price.** A stranger can begin a device sign-in and talk a person into finishing it (RFC 8628
      section 5.4). He is that person then: a colleague who does it to an approver approves his own change, and no rule on subjects
      sees it. The code is good for ten minutes at Keycloak; it always shows the name of the client and asks
      for consent in this flow; the guide says to finish only what you began, and to leave `offline_access` out where people approve. A site whose policy
      forbids the flow leaves `clientID` out, and people use `AIOPS_API_TOKEN` as before.
    - *State, nonce, redirect*: the flow has no redirect, so there is nothing for them to protect. The token
      comes from the token endpoint over TLS, in the answer to a code that this process alone has.

12. **A public client and no secret.** A secret that each person holds is none. The device code, which is never printed, binds the
    answer to this process.

13. **The command asks the site: `GET /v1/sign-in`, with no credential.** It answers `issuer`, `clientID`, `audience`, `scopes`,
    `subjectClaim` and `groupsClaim`: what the login page of any web tool shows, and nothing of tenants, versions or people.
    `identity-oidc` serves it where its config has `login.clientID`, on the public listener. Without it, and until the row has
    registered it once, the route is 404; while the row starts again it is 503.
    The definition of `http` opens it by name, as it opens the public keys of `auth` on the edge: `Route.Open`. So no row
    opens a route of its own choice. The name alone would let a plugin of an artifact serve it where `identity-oidc` does not, and send
    everybody to its own issuer. So `http-server` takes an open route from a row of the release alone, that of the public keys too.
    One site has one issuer for this: a second row with a `clientID` fails, since the route is taken.
    Refused: the route on the internal listener too. Its certificate is of an authority of the site and its port on a home is another
    one at each start, so a sign-in for it could not be used again.
    Alternative: flags and variables for issuer, client and scopes, which each person has to be told and types wrongly.

    **A false site** can name a false issuer and collect what is typed there, or name the true one and use the
    token at the true site until it ends. The first is an address that a person sees before he opens it: the command prints site,
    issuer and client. The second shows by the client alone, and at the first login to a site only the person can compare it with
    the page of consent. Both begin with a false address in the hands of the person, which has to be https with a
    valid certificate, or this host. The command keeps the issuer, the client and the audience of a site and refuses others until `aiopsctl logout`, so
    a site that was taken over later cannot ask for a token of another site. It renews
    at the kept issuer and does not ask the site again.
    The issuer says its endpoints in its discovery document, whose `issuer` has to be the same text. Each is https, or http on this host, and
    no redirect is followed: one of 307 would carry the refresh token to another host.
    Two sites with one audience take each other's tokens, so each site gets a client of its own.

14. **Which token: the ID token where the client is the audience, the access token elsewhere.** An ID token always has the
    client as its audience (OpenID Connect Core section 2), so a site with `login.clientID` equal to `audience` works with every
    issuer and no more settings. A site with an audience of its own for an API needs an access token that is a JWT for it. The
    command derives this and has no option. It is what `identity-link-slack` offers as `token`. The server is unchanged: one
    issuer, one audience, one signature.
    The command reads the token before it keeps it, without the signature, which is the server's to check: `iss` is the
    issuer, `aud` has the audience, `exp` is there and the claim of the subject is a text. That catches a wrong setting where a
    person can read about it. It does not hold `exp` against the clock of this computer, which may be wrong (decision 16).
    Where the ID token is the one, `login.scopes` has to have `openid`: without it there is none, so the config is refused.
    Refused: the access token always. Those of Google and of some servers of Okta are no JWT for us, and Keycloak then needs one more mapper.

15. **One file for each site, in the configuration directory of the user**: `$XDG_CONFIG_HOME/aiops/sites/<address>.json`, or
    `~/.config/aiops/…`, the directory with mode 0700, the file with 0600, written beside and renamed. A file that others can read is
    refused. `aiops/site` names the site of the last login, so `aiopsctl ask` works with nothing exported.
    A key ring of the desktop is refused: hosts that one reaches by ssh have none, and it is a new module.
    The home (`AIOPS_HOME`) is refused: it is of the site and not of a person.

    | What | The order |
    |---|---|
    | Address | `AIOPS_API_URL`, then `url` of the row, then the site of the last login |
    | Token | `AIOPS_API_TOKEN`, then `tokenFile` of the row, then the sign-in to exactly this address |

    `AIOPS_API_TOKEN` goes first, since a script means it, and a set but empty one is an error, as today. `login`
    says so when it is set. A kept token never goes to another address: each has a sign-in of its own, which costs a click
    while the session at the issuer lasts.
    `command-signals` and `command-harness` stay as they are, and so does the internal listener for the others: a person hands the token over,
    `AIOPS_API_TOKEN=$(aiopsctl token) aiopsctl ingest-token create …`. Refused: the token of the last login for the process on
    the home, which may be of another site than the last login. `connect.sh` holds to the same: it asks for the sign-in to
    `AIOPS_API_URL`, which is `http://127.0.0.1:8080` for `--state` where it is not set, and which `--chart` cannot do without.

16. **It renews itself.** Before a call, a token that ends within a minute is renewed with the refresh token, under a lock of the
    directory, since a refresh token may be good for one use only and two commands may run at once: the second finds the new one.
    - *The clock*: the file has `ends`, the time of this computer when the token came plus `exp` less `iat`, or plus `expires_in` of
      the answer where that is less. So a clock that is wrong by an hour renews at the right time. A token that lives for a minute or less is renewed before each call, and used.
    - An answer with no refresh token leaves the one before in use (RFC 6749 section 6). One with no ID token, where that is the
      one to use, ends the sign-in.
    - The issuer refuses: the sign-in is over, and the error says `aiopsctl login <address>`. The issuer cannot be reached: the error says that,
      and the file stays.
    - *In the middle of a command*: a request is judged when it begins, so a stream of an answer goes to its end. A command
      with many requests asks for the token before each.
    - Without a refresh token the sign-in lasts as long as the token, and `login` says how long.
    - `scopes` is `[openid]` by default, so a sign-in ends with the session at the issuer: at Keycloak after 30 minutes with no use.
      `offline_access` makes it last for weeks. The groups are computed anew at each renewal in both cases, and a person who
      is disabled at the issuer gets no new token.

17. **`logout` revokes the refresh token (RFC 7009) and removes the file.** Where the issuer has no such endpoint or cannot be reached, it removes
    the file, says that the token was not revoked and ends with an error. The token of the last minutes stays good until it ends, as every
    signed token does.
    A login over a sign-in that is there revokes the refresh token of that one, and one whose tokens it refuses revokes theirs. Where that
    fails it says so and goes on. The old one goes before the person confirms the new one, since an issuer may
    end every sign-in of a person at a client with one token, and the new one would go with it. At such an issuer a login or a
    logout here also ends his sign-ins on other machines.

18. **`whoami` and `token`.** `aiopsctl whoami` prints the site, the subject as a binding names it, the groups, and when the
    token ends: the answer to "why may I not" and to "which `sub` do I give the administrator". It says what the token has, and no
    role, which is for the server to judge. `aiopsctl token` prints the token, renewed, for a script and for `curl`.
    It is the one place that prints one. A route that says one's own roles would need a permission that everybody has, and none exists.

19. **No secret on a command line, in a log or in an error.** No flag takes one, and a request carries them in its body or
    header. An error of an issuer shows its status and its `error` code, letters and `_` alone, and never the body. What an
    issuer sends for the terminal, the address and the code, is printed with no control character, and the address has to be https.

20. **One package, `sdk/def/commands/v0/signin`**, has the address, the token, the file and the renewal. The five commands
    of the public listener drop their copies. It is beside the definition, as `wire` is beside `pluginmanager`: a plugin may not import another one. It is on the standard
    library: three form posts are less than what `golang.org/x/oauth2` takes to be kept from writing a body into an error.
    The commands `login`, `logout`, `whoami` and `token` are the row `command-login` of `aiops-cli`.

## The issuer

Keycloak, a client that is the audience of the site. Import it, and set `issuer` to `https://login.example.org/realms/it`:

```json
{
  "clientId": "aiops",
  "name": "aiopsctl",
  "protocol": "openid-connect",
  "publicClient": true,
  "standardFlowEnabled": false,
  "implicitFlowEnabled": false,
  "directAccessGrantsEnabled": false,
  "serviceAccountsEnabled": false,
  "attributes": {"oauth2.device.authorization.grant.enabled": "true"},
  "protocolMappers": [{
    "name": "groups",
    "protocol": "openid-connect",
    "protocolMapper": "oidc-group-membership-mapper",
    "config": {"claim.name": "groups", "full.path": "true", "id.token.claim": "true", "access.token.claim": "true", "userinfo.token.claim": "false"}
  }]
}
```

With full paths a group is `/platform-admins`. A site whose audience `aiops` is taken by another client names this one
`aiopsctl` and adds a mapper `oidc-audience-mapper` with `included.custom.audience: aiops` and `access.token.claim: "true"`.

Any other issuer needs: a public client with the device grant; an ID token, or a JWT access token, signed with RS256, ES256
or EdDSA; the groups as a list of texts in it; a refresh token. **The subject has to be the same for every client.** An issuer
that gives each client another `sub`, as Entra ID does, makes two subjects of one person who signs in to `aiopsctl` and to
the Slack link by two clients, and he could then approve what he asked for. There `subjectClaim` is a claim that is one for all, such as `oid`.

## What the installers ask

| | Chart, under `kernel.people` | `prepare.sh`, with `--issuer` |
|---|---|---|
| People by `sub` | `admins: []`, `approvers: []`, `viewers: []` | `--admin <sub>`, `--approver <sub>`, `--viewer <sub>`, each as often as needed |
| Groups | `groups: {admins: [], operators: [], approvers: [], viewers: []}` | `--group admin=<name>`, `operator=`, `approver=`, `viewer=`, each as often as needed |
| Who manages plugins, by `sub` alone (ADR-073 decision 3) | `platformAdmins: []` | `--platform-admin <sub>` |
| Another claim | `groupsClaim: groups` | `--groups-claim <name>` |
| The sign-in | `login: {clientID: "", scopes: [openid]}` | `--client-id <id>`, `--scopes "openid offline_access"` |

A group of admins gets `tenant-admin` and `operator`, as a person of `admins` does. An issuer needs one person or one group of
admins. Nothing is written for what is not given, so the rows of a site of 0.1.1 stay as they are. `connect.sh` asks
`aiopsctl token` before each call where `AIOPS_API_TOKEN` is not set, so a token of five minutes no longer ends a run that waits for a site.

## Forms

The answer of `GET /v1/sign-in`, `Cache-Control: no-store`:

```json
{"issuer": "https://login.example.org/realms/it", "clientID": "aiops", "audience": "aiops", "scopes": ["openid"], "subjectClaim": "sub", "groupsClaim": "groups"}
```

The file of a sign-in, whose name is the address with every character outside of letters, digits and `-_.~` as `%XX`:

```json
{"issuer": "https://login.example.org/realms/it", "clientID": "aiops", "audience": "aiops", "subjectClaim": "sub", "groupsClaim": "groups", "token": "…", "refreshToken": "…", "ends": "2026-12-29T10:05:00Z"}
```

The rows:

```yaml
- id: identity-oidc
  enabled: true
  config: {issuer: "https://login.example.org/realms/it", audience: aiops, tenant: default, groupsClaim: groups, login: {clientID: aiops, scopes: [openid]}}
- id: tenant-directory
  config:
    admins: [{subject: "https://login.example.org/realms/it#<sub>", role: tenant-admin}]
    groups:
      - {group: "https://login.example.org/realms/it#/platform-admins", role: tenant-admin}
      - {group: "https://login.example.org/realms/it#/platform-admins", role: operator}
      - {group: "https://login.example.org/realms/it#/change-approvers", role: approver}
```

The table is version 2 of the schema of `tenant-directory`, an expansion: `group_member(tenant_id, subject, groups, roles, seen_at)`.
`Authz` gains `Roles(ctx, subject)`, by which a tier that asks for a role counts one that a group gives.

## Tests, one for each promise

| Promise | Test |
|---|---|
| The groups are those of the verified token | `identity-oidc`: a table of claims: a list, an empty one, none, a text, a map, a list with a number, a nested one. The subject is let in each time, and has groups in the first alone. A forged token with a group is refused, and a header with one changes nothing |
| No name passes as two | `identities`: names with a line end, a NUL, a comma, a quote and a bracket come back as they went in |
| Two verifiers that disagree on groups give none | `identities`, the suite |
| A group gives its roles, exact in issuer and name | `tenant-directory`: another issuer, another case, a prefix and a trailing space give nothing |
| It gives no more than an administrator can | The config with `platform-admin`, `harness` or an unknown role is refused, and with no `#` |
| Both kinds add up, and no `groups` changes nothing | A person with one role by `sub` and one by group has both. Without `groups` in the config a caller with groups writes no row and no record |
| A new token without the group ends the role | The next `Check` denies, and so does one with `LastSeen` |
| A run goes on, and for a day alone | `tenant-directory`, with no caller: denied without `LastSeen`, granted with it, denied for a line of 25 hours |
| A vote by group holds until the action, and lapses after a day | `approval`: `Recheck` with the line there and with an old one. A tier with `roles` counts a role by group |
| Nobody approves his own request by group | `approval`: the requester with the group of approvers |
| Groups count in one tenant | `tenant-directory`: a caller of one tenant, under the handle of another, has none |
| Slack has no roles by group | `tenant-directory`: a subject whose line is there is denied where the context has neither its caller nor the mark, which is how `chat` and `chat-surface-slack` ask |
| The chain explains, once | Two requests at once with a new group: one record. Fifty requests more: none. A changed mapping: one, and behind the request a role more does not count before it. The audit provider fails: `Check` is an error |
| A tenant that is removed leaves no line | The undo of the saga |
| Who leaves `admins` loses the role | Two starts of the row: the binding is gone in each tenant with its record, also where it was made by hand too; one that no config named stays, and so does the last platform user |
| `/v1/sign-in` tells its six fields, to everybody, on the public listener alone, and there is no other open route | `http`, the suite, and `identity-oidc`: closed list of the fields; 404 without `clientID` |
| Nobody else serves it | `http-server`: a row of an artifact that registers an open route gets `ErrRoute` |
| Login works with an issuer that is slow | An issuer of the test: pending, slow down, done; refused; run out. The clock of the test counts the polls |
| No redirect takes a secret along | An issuer that answers 307 at each endpoint: the other host gets no request |
| A wrong clock does no harm | A clock an hour ahead and one an hour behind: the login is kept, and the renewal comes a minute before the end |
| No secret leaves | In each of these runs and in each error of the issuer that echoes the request: the output, the errors and the arguments hold no token, device code or refresh token |
| A false setting is found | A wrong issuer in the discovery, an endpoint in clear, a token of another issuer or audience, one with no end or no subject: each has its own message, and nothing is kept |
| A token with no groups is as good as before | With no claim, or with one that is no list of texts, `login` keeps it, and `whoami` says which of the two it is |
| The issuer of a site is kept, and its client and audience | A second login with another one of the three is refused before the issuer is asked, and works after `logout` |
| No refresh token is left behind | A second login revokes the one before, and before it asks for the new one; one whose tokens are refused revokes theirs |
| The file | Modes 0700 and 0600; one that others can read is refused; two sites have two; a token goes to its own address alone |
| The order of address and token | A table over the variables, the row and the login |
| Renewal | Two commands at once with a refresh token of one use: one request at the issuer. Refused: the error names `login`. Unreachable: the file stays |
| Logout | The revocation arrives; without it the file is gone and the exit is an error |
| Both installers | The rendered chart and `prepare.sh`: groups, client and claim; a site without them renders what it did; a group with a quote, an issuer with no admin and no group of them, and a client with no issuer are refused; a group that is there twice is written once |
| `connect.sh` asks the sign-in of its site | The address for `--state`, with another port and by the variable; `--chart` without the variable is refused |
| `connect.sh` renews | With no variable and an `aiopsctl` of the test that prints another token each time |

## Consequences

- A person whose roles come by group is given access at the issuer, once, and loses it there. Who has one by `sub` loses it by the
  config or the API (decision 9). The first `sub` is needed only where the issuer has no groups.
- The issuer decides more than before: who edits groups there edits roles here. That is the wish, and the guide says it.
- `sdk/def/tenants` and `sdk/def/identities` grow by a method and a field, and `sdk/def/http` by a route. All three were released, so each
  gets its next minor with `compatibleFrom` at the one before (`07` section 4.1): `tenants` 0.3, `identities` 0.2, `http` 0.3. A provider of `authz` that is not ours has to add `Roles`.
- Back to 0.1.1: its rows know neither `groups`, `groupsClaim` nor `login`, so the patch is written again by the installer of that
  version. The table stays and is not read. Everybody who had roles by group has none.
- Caps: `sdk/def/commands/v0/signin` 400 lines and `plugins/command-login` 350, new. What grows past its cap gets the measured count
  plus ten per cent, by the rule of ADR-064 decision 54, for the packages of S3 with the row in the table of ADR-065.
- The commit that builds this edits `00` sections 4.4 and 5.1, `03` section 3 (`identity-oidc`, `tenant-directory`), and `07` section 1.1
  (`signin` beside `commands`).

## Not verified at this date

The tests use an issuer of their own, and no real one was tried. That Keycloak names the attribute and the mapper so, shows the page of consent in every device sign-in, sends an
empty list for a person with no group, and revokes a refresh token was read in its source on 2026-12-29; its timeouts are those
of its documentation as remembered. The mapper of client roles and the 8 KiB of a proxy are as remembered too. No client was imported
and no realm was tried. What is said of Entra ID, Google and Okta is from their documentation as remembered, and no test stands behind it. Which
other sign-ins an issuer ends with one refresh token (decision 17) is as remembered too.

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
