# ADR-072: The web interface

- Status: **decided 2026-12-29 under the owner's delegation of 2026-12-05**. The owner asked for the interface on 2026-12-29. Two proposals, a
  program in the browser and pages that the server renders, were set against each other, and both sides ended at the second. Of the
  order below, steps 1, 2 and 4 to 9 are built, and step 3 for the links of a page and a notice. The request for a change, the links of the
  dashboards and step 10 are a plan.
- Scope: the pages, the sign-in, the road of a request, what each section may show, and the order of the work.
- It replaces `aiops-app`, the application inside the dashboard server that `00` section 2.1 row 8 planned for P2, with its bundle
  `aiops-dashboard-app` and the rows `approval-surface-app` and `identity-dashboard-token`. ADR-006 and ADR-023 were questions about it alone
  and close. "A portal SPA" stays out of scope (`00` section 1).
- **Extended the same day by ADR-073**, by the owner's word: the administration has pages here too, the plugins and their catalogue among them.
- Related: ADR-066 (identity, the order of a request, approvals), ADR-068 decisions 2 and 34 (a credential names its tenant; the route of a
  mint point), ADR-044 (the builder), ADR-054 (the register), ADR-021 (paging), ADR-071 (roles by groups of the issuer,
  decision 8). `00` to `09` are the files of `docs/architecture/`.

## Context

What the platform does can be asked for by the API, by `aiopsctl` and in part in chat. The link in a page goes to `/v1/incidents/{id}`
(`plugins/paging/internal/core/core.go`), which answers a browser with 401. The provisioned dashboards show incidents, changes, findings and
the fleet, and decide nothing.

- A site builds its own distribution from Go modules with no network (ADR-044), so a bundle made by Node would be committed minified.
- `http-server` asks who a request is from, for its tenant, the gate `http/request` and the permission of the route before a handler runs
  (ADR-066, P04). A 401 or 403 is one line of text, which is no way in for a person.
- `identity-oidc` reads an `Authorization` header, and a browser that opens an address sends none. The api role faces the internet and has no
  provider of `platformSql` (`03` section 9).
- A definition expects its caller to have checked the permission (`sdk/def/incidents/v0/incidents.go`), and a route may drop a field that the
  definition returns: `GET /v1/oncall` empties `Watch.Target`, by which the watch could be kept quiet.

## Decision

### The pages

1. **Pages of `html/template`, in one first-party plugin `aiops/web`, one row `web` on the role `api`, under `/ui/`.** The row is in
   `aiops-selfhost` with `enabled: false`, as `identity-oidc` is in `aiops-base`: it needs the address of the site and a client of the issuer.
   With the row off, `/` and `/ui/` answer 404 as today. With it on, exactly `/` goes to `/ui/`, and every other unknown path keeps its 404.
   This is the listener of the server: `/` of the gateway keeps the page of its own (ADR-068, the additions of 2026-12-29).
   Templates, one stylesheet and small scripts are readable files, embedded with `go:embed`: no Node, no build step, no chart.
   Alternative: a program in the browser, with a JSON contract for each page, a second place that keeps permissions and a second graph of
   dependencies. What is lost: no component is shared with the sister projects, and who knows React has to learn templates.
2. **The look is the theme Terminal of the sister projects**, written again as plain CSS: warm paper, square corners, lines of 1px, IBM Plex
   Sans to read and IBM Plex Mono for labels, Blaze Orange as the one colour of an action, light and dark by the system. A state is always a
   word too, never a colour alone. The fonts are embedded (decision 18), so a page
   looks the same on every machine.
3. **Seven entries: Now, Incidents, Ask, Changes, Findings, Fleet, Site.** One is shown where its definition has a provider and the person may
   open it. That of Changes leads whoever reads tickets and no change to the tickets. A page is whole without its scripts. ADR-073 adds an
   eighth, Admin, below `/ui/admin/`.
4. **Words tell the truth.** To acknowledge a page is not to own the incident. A change that is written is not a problem that is solved.
   "Nobody was paged" is not "the pager is down". Old data shows its time, and a list that is cut says so. Text of a model, a tool or a sender
   is escaped text, never markup, and the controls in it that turn the direction of a text are replaced. A link that a tool gave shows its
   host. A person is named as the issuer of the site names them, and one of another issuer with that issuer.

### The way in

5. **Sign-in is the authorization code flow, by the server, with PKCE, state and nonce.** The state of a sign-in under way is sealed into a
   cookie, as in `plugins/identity-link-slack/internal/core/signin.go`, under a key derived from the client secret, which is therefore
   required: every replica can go on with it, and a stranger makes the platform keep nothing. A stranger can still begin a sign-in and come back
   with any code, so a process gives the issuer 8 codes at once, and a refused one keeps its place a second longer; whoever finds none free is
   asked to try again. There is no limit per address: behind a proxy the row does not know one. At the callback the row checks the signature and
   the nonce of the ID token, then gives the token that the site takes to `identities.Verify`, as that file does. So `identity-oidc` alone
   says whose it is, for which tenant. Two rows `identity-oidc` of one issuer both know its token, and the one with the other audience refuses
   it, which rejects the request (`identities.Table.Ask`). So the client of the pages has the audience of the row that is there, or an access
   token with that audience is used (the field `token`).
6. **The browser holds an opaque session and never a token.** The cookie `__Host-aiops-session` is `Secure`, `HttpOnly` and `SameSite=Lax`.
   Its value is `<tenant>.<random text of 128 bits or more>.<tag>`: a credential names its tenant (ADR-068 decision 2). The tag is an HMAC
   over the rest, under a second key derived from the client secret. A cookie that somebody made up is refused by it before a handle is made
   or `kv` is read, so it takes no place among the checks of the real sessions.
7. **Sessions live in `kv`, under the tenant of the cookie.** The key is the SHA-256 of the random part and the value is issuer, subject,
   whether that is verified, and the groups: what is stored opens nothing. `kv` keeps the TTL, sweeps, and has a provider on every role. A session lasts 8
   hours from sign-in, 24 at most by config, and is not made longer by use. Sign-out deletes it, and so does the next
   sign-in in the same browser. Sign-out does not sign the person out at the issuer.

   | Option | Result |
   |---|---|
   | (a) `kv` under the tenant that the cookie names | No table and no job of our own. The row needs `tenantMint`, since the entry is read before anybody is identified |
   | (b) A platform table | `platformSql` on the role that faces the internet, where it has no provider: the row would stay PENDING once the roles are split. ADR-068 decision 2 refused the same |
   | (c) The whole session sealed in the cookie | Sign-out ends nothing: a copied cookie stays good |

   Taken: (a). A tenant id that is malformed, or is `platform`, is refused before a handle is made.
8. **The row registers a verifier, and it looks at paths below `/ui/` alone.** `Mine` is true for a request that has the cookie and such a
   path. A `__Host-` cookie goes to every path of the host, so without this rule it would be a credential for `/v1`, whose writes have no
   check of the origin. The claim is that of the stored session; one of another issuer than the config names is refused. Only `identities`
   makes a `Caller`, so a vote from a page is of a verified person exactly where the issuer's token would have been. Roles are read at each
   request (`tenants.Authz.Check`), so a role that is taken away is gone at once. A person whom the issuer locks out keeps a session to its
   end, unless the role goes too. A session keeps the groups that the token of its sign-in named, since a claim with none takes away the roles
   that they gave (ADR-071 decision 6). They are as old as the sign-in: who leaves a group at the issuer has its role on the pages until the
   session ends, and one day after that at most for what was set in motion.
9. **Six routes ask for no identity, and they are routes of a mint point.** They bring `tenantMint` (`Route.Mint`), as the sign-in of
   `identity-link-slack` does.

   | Route, on `Public` | What a stranger gets |
   |---|---|
   | `GET /{$}` | A redirect to `/ui/` |
   | `GET /ui/{$}` | The landing: the name of the product and a link to sign in. With no `code`, whoever has a session goes on to `/ui/now` |
   | `GET /ui/sign-in` | A redirect to the issuer. `to` is kept if it is a path below `/ui/` |
   | `GET /ui/sign-in/back` | The callback: a session, or one sentence |
   | `POST /ui/sign-out` | The session of the cookie ends |
   | `GET /ui/assets/{file}` | A file of the public repository |

   The consumers of `tenantMint` in the signed distribution are the list of who may have such a route, and the row needs the key for decision
   7 anyway. It could open a seventh, so a test holds the list, and that every other route names a permission.
   Alternatives: the six patterns in the definition, as `KeySet` is, which then knows the pages of one plugin and gives them to whoever
   registers first; a mark for "no identity" on a route, with which any row could open one and which ADR-068 refused.
10. **`http` gains one field, `Route.Landing`, and nothing else.** For a request that is refused with 401 or 403, the provider answers 303 to
    that path with `code`, and with `to` for a `GET`, in place of the line of text. The landing answers with that same code and says what to
    do: sign in, or ask for a role, with the subject that an administrator has to bind. The field is a path and no handler, so no code of a
    row runs for a stranger by it. Alternative: every page as a route of a mint point with an admission of its own, which never asks the gate
    `http/request` and has the order of ADR-066 twice.

### The change in the two files

11. **`sdk/def/http/v0`, minor 0.3, `compatibleFrom: "0.2"`, suite 3:**

    ```go
    // Landing is the path on the same listener to which a request goes that is refused 401 or 403, for a
    // route that a person opens in a browser: 303, with the code, and the path of a GET. "" answers the code.
    Landing string
    ```

    `AddTo` refuses with `ErrRoute` a `Landing` on a route that names no permission, and one that is no path of this host: it begins with one
    `/`, not two, and has no `\`, `?` or `#`. `http-server` acts on it in `answer`, after `admit` refused, and only for the route that it
    finds among those of the process: before identity nobody knows whose tree to ask. 404 and 503 stay as they are. The fake does the same.

    **`dist/dist.yaml`:** the module `plugins/web`, and `aiops/web` among the consumers of `tenantMint` and `identities`. The two
    distributions of the tests that mount the row get the same. `approval` lists it too, for the tickets and
    the votes on them (decisions 15 and 16). `platformSql` never does.

### The road of a request for a page

12. In this order, for `GET /ui/incidents/{id}`:
    1. `http-server` finds the route: 404 where nobody has it, 503 where the row is away.
    2. `identities.Verify`: the verifier of decision 8 reads the session. None, ended or unknown is 401, and so the landing. A `kv` that does
       not answer is 503.
    3. The handle of the tenant, the gate `http/request`, and the permission of the route, which is that of the main section.
    4. **Each section asks again.** The handler calls `authz.Check` for the permission that the public route of the same data names, then the
       definition in this process. No HTTP to ourselves. A section that is refused is one sentence that says who may see it. One whose
       definition is away or fails says so, and the rest of the page stands.
    5. **Each section copies the fields that the route shows** into a struct of the page, and a template sees nothing else. A test fills every
       text of the definitions with a marker and holds the list of those that come out.
    6. The answer: `Cache-Control: no-store`, `nosniff`, `Referrer-Policy: same-origin`, and the policy `default-src 'none'` with `'self'` for
       `script-src`, `style-src`, `font-src`, `connect-src` and `form-action`, and `'none'` for `base-uri` and `frame-ancestors`. No inline
       script or style. An asset has an `ETag` in place of `no-store`.
13. **A write is a `POST` whose `Origin` is the address of the site** and whose `Sec-Fetch-Site`, where there is one, is `same-origin`. A
    request with neither header is refused. `http.CrossOriginProtection` lets that one pass and compares `Origin` with `Host`, so it is not
    enough alone. `Referrer-Policy: no-referrer` would make browsers send `Origin: null` with a form, hence `same-origin`. The body is
    bounded. A `GET` changes nothing.
14. **Several replicas and a restart.** Session and sign-in need no sticky address: one is in the database, the other in the browser. A
    restart of the row or of the process signs nobody out, and meanwhile a page answers 503. A new client secret ends the sign-ins under way
    and every session, since it changes both keys. A page asks for itself again while it is seen, every 15 seconds, or every minute for
    Findings, Fleet and Site. It does not move what is being read, and says when it last had an answer. Once it is sent to the landing, it
    says that the session is over or a role is gone: the browser does not tell a script which.

### Approvals

15. **A ticket has a page of its own, and is read before it is decided.** It may stand for a change, for a risk that somebody accepts or for
    the purge of a plugin, and several changes may wait on one. In this order: what is written, where, for whom, the warning, what undoes it,
    who asked, who may vote and who has, when it ends; the buttons come after that. The ticket lacked two of these: what it stands for,
    and the roles that its tier asks for. As built, `approval` 0.2 (`compatibleFrom: "0.1"`, suite 2) has both:
    - `Ticket.For`, a kind (change, risk, purge), an id, and for what no other definition shows, the words of it. Whoever asks says it, and
      it is kept in a column of its own (version 2 of the schema). For a change it holds the id alone: the plan stays behind
      `incidents.view`, and the page takes it from the ledger where its digest, computed there, is that of the ticket.
    - `Rule`, what the tier asks for by the table as it is now. It fails while the table does not hold, and `Get` does not.
    - `GET /v1/approvals/{id}` shows both, so that the page shows no more than its route.
    - The page has buttons only where it shows whole what the ticket stands for. For a plan that is not found, that has another digest by
      now, or of which a text is over 16 KB, it says so and takes no vote. An approval is for the oldest change that waits on the ticket and
      a denial for all of them, so the page names them.
16. **A vote names the revision that was read.** `Decide` compares the digest of the plan. The tier and the quorum can rise under the same
    digest (`joins` in `plugins/approval/internal/floor/votes.go`), and `Decide` tries again on the newer ticket when it meets a vote or a
    raise. For a script that is right. A person would vote on what the page did not show.
    - The revision is a hash over the digest, the tier asked for and in force, the quorum, the warning, what the ticket stands for, the end,
      and the votes that count. The definition computes it from a `Ticket`, so there is no column.
    - `Decide` takes it as one more argument. The zero value is a surface that has none, and keeps today's behaviour.
    - With one, `decide` compares it inside the transaction, just after `hold` has locked the ticket, and returns `ErrRevision`,
      which the loop does not try again. Nothing is written. The page shows what is different and asks again: the form brings back what it
      was written for, which is believed only where the revision comes out of it, and the person ticks that they have read the ticket again.
    - A form with no revision is refused by the page, since `Decide` would take it for a surface that has none. A vote that is taken ends in
      303 to the ticket. One that is refused has written nothing, and is answered with the page under the code of the refusal. Where the
      store failed at the vote, nobody knows whether it was taken, and the page says that.
    - A change that begins or ceases to wait on the ticket does not change its revision: the plan is the same one.
    - A gate that raises the tier at this very vote does not refuse it: the vote was on what was shown, and more people are asked after it.

### The map

17. Where the last column says none, the public listener shows the data to nobody today. That section waits for the pull request that says
    why it may, with the permission given here as the least.

    | Page | Section: definition and call | Permission | Route of the same data |
    |---|---|---|---|
    | Now `/ui/now` | `incidents.List`, open | `incidents.view` | `GET /v1/incidents` |
    | | `approval.List`, open | `approvals.read` | `GET /v1/approvals` |
    | | `oncallProviders.Providers` and `Bindings`, for whether anybody is paged at all | `incidents.view` | `GET /v1/oncall`, `/v1/oncall/bindings` |
    | | `oncallProviders.WhoIsOnCall`, `Watch` without `Target`: on Site | `incidents.view` | `GET /v1/oncall` |
    | Incidents `/ui/incidents`, `/{id}` | `incidents.List`, `Get`, `Timeline` | `incidents.view` | `GET /v1/incidents`, `/{id}`, `/{id}/timeline` |
    | | `oncallProviders.Pages`; `changes.Get` of the change that it names | `incidents.view` | `GET /v1/incidents/{id}/pages`; `GET /v1/changes/{id}` |
    | | `harnesses.Get`, `Follow`: the steps of an investigation | `incidents.view` | none; the queries and links are in `GET /v1/incidents/{id}` |
    | | the same: what a tool gave back (step 5 says why) | `chat.ask` too | none for an incident; `GET /v1/ask/{run}` for a question |
    | Ask `/ui/ask`, `/{run}` | `harnesses.Dispatch`, `Get`, `Follow`, of the person's own questions alone | `chat.ask` | `POST /v1/ask`, `GET /v1/ask/{run}` |
    | Changes `/ui/changes`, `/{id}`; tickets `/ui/approvals`, `/{id}` | `changes.List`, `Get`; `approval.List`, `Get`, `Rule` | `incidents.view`; `approvals.read` | `GET /v1/changes`, `/{id}`; `GET /v1/approvals`, `/{id}` |
    | Findings `/ui/findings`, `/{id}`, `/controls/{id}` | `compliance.Score`, `Trend`, `Controls`, `Control`, `Findings`, `Finding`, `Decisions` | `report.view` | `GET /v1/findings` and below |
    | Fleet `/ui/fleet`, `/{id}` | `fleet.Agents`, pipelines, `Revisions`. Not `EffectiveConfigs`: no route has it, and the text may hold an address or a credential | `fleet.view` | `FleetService` `ListAgents`, `GetAgent`, `ListPipelines`, `ListRevisions` |
    | Site `/ui/site` | `oncallProviders.Providers`, `Bindings`, `WhoIsOnCall`, `Watch` without `Target`; `audit.Export` | `incidents.view`; `audit.read` | `GET /v1/oncall`, `/v1/oncall/bindings`; `GET /v1/audit` |
    | | `tenants.Bindings`: people and roles; `signals.Tokens`: names of senders and since when, with no id and no maker | `bindings.write`; `secrets.write` | none; internal `GET /v1/admin/bindings`, `/v1/admin/signals/tokens` |
    | | `pluginInventory.List`: rows of this process, with version, state, health and the keys that one waits for; not the reason of a failure, which is the text of an error | `platform.plugins` | none; internal `GET /v1/admin/plugins` |
    | | Service tokens, cost of the models by day, the newest version | not decided | none, and no definition gives a list |

    The writes ask for what their routes ask for: `incidents.act`, `chat.ask`, `approvals.decide`. Now and Site have sections of several
    permissions, so their route names `fleet.view`, the one permission that all four roles of people hold (`sdk/def/tenants/v0/roles.go`); a
    tenant-admin has no `incidents.view`. A test holds that this stays so.

    **2026-12-30:** Under `incidents.view`, an incident shows the answer's listed suspect; `/ui/changes/{id}` also reads reported changes, while `/ui/changes` lists only requested changes.

### The fonts

18. **The server embeds IBM Plex Sans and IBM Plex Mono, under OFL-1.1, which is admitted by name for these two alone.** Decided on
    2026-12-29 under the owner's delegation of 2026-12-05.
    - What: six files of 188 KB together in `plugins/web/assets/fonts`, the Latin parts that the owner itself publishes, `@ibm/plex-sans-variable`
      1.0.0 and `@ibm/plex-mono` 2.5.0, unchanged. Two of them, with the letters of Vietnamese among others, load only where a page has such a letter.
      They are served at `/ui/assets/` as the stylesheet is, with an `ETag`, so no request leaves the site and `font-src` stays `'self'`.
    - The policy: L7 of `08` section 5.1 neither allowed nor denied OFL-1.1, and ADR-054 decision 12 asks for an entry of every foreign file
      that a binary embeds. OFL-1.1 permits that a font is bundled, embedded and sold with any software, as long as it is not sold by itself,
      goes with its copyright and licence, and stays under OFL-1.1. It does not reach the program beside it. So L7 and the licence record name
      it, with the entry `ibm-plex`. The lists of `tools/register` and of the builder stay as they are: a module under OFL-1.1 is refused still.
    - The texts are beside the fonts and in `NOTICE`, which the builder puts into every artifact that links the row. A test compares the two.
    - The name: the owner reserves "Plex" for its own versions, and a subset that somebody else cuts is a changed one. So the files are the
      owner's own and not those of a publisher of subsets, and we change none.

    Alternatives: the fonts of the system, with which each machine shows another page; a font service, to which every reader's browser would
    tell its address, and which the policy of decision 12 refuses.

## The order of the pull requests

1. This record; `http` 0.3 with its fake, its suite and `http-server`.
2. The row: sign-in, session, landing, sign-out, the look; Now and Incidents to read, with the pages and the timeline.
3. Links: a page and a notice open the incident here, and Grafana and an incident name each other. Built for the page and the notice:
   - `paging` and `router` build the link where their config has `publicUrl`, which `router` gains. It leads to `/ui/incidents/{id}` while the
     row of `aiops/web` is on, and else to `/v1/incidents/{id}` as before. Each reads that from the committed composition at every link.
   - The worker does not mount the row, and what it read did not tell a row of another role from one that is switched off. So `composition` 0.4
     gains `Row.Elsewhere`: enabled, and kept from this process by its role alone. A flag in the config of both rows was refused: it would go on
     saying that the pages are there after somebody switched them off. The mark does not say that the row is healthy, or that a process of its
     role runs: the link then ends at 503 or at nothing, as every page does.
   - **Open:** the dashboards of the bundle do not link to an incident here. They are fixed files, a data link in them needs the address of the
     site in full, and nothing that they read has it. It takes a value at provisioning, or a view with the address, which is a step of its own.
4. Acknowledge, investigate again, resolve, merge, feedback. Built. Each is a form below `/ui/incidents/{id}/`, with the permission
   `incidents.act` on its route, the check of decision 13, 40 KB of body at most, the call that the API route makes, and a 303. An
   acknowledgement is recorded with the way `api`.
   - A page offers what the incident admits as it stands, and the definition decides again. The drawing offers "Investigate again" while a
     change waits for an approval; `Incidents.Investigate` refuses that, so the page says when it can be asked for.
   - A merge has a page before it, a `GET`, which names the other incident and says that each change that waits is taken back. To resolve takes
     no change back, and its form says that.
   - What a person typed comes back with a refusal. After a store that did not answer, the page says that nobody knows whether it was done.
     A button that was pressed after the session ended lands at the way in, which says that nothing was done.
   - What people said of the answer is shown to whoever may see the incident, as `GET /v1/incidents/{id}` does.
5. The steps of an investigation as they come, by server-sent events, and what a tool gave back, bounded and scrubbed. Built:
   - *Who reads what a tool gave back:* `chat.ask` beside `incidents.view`. `incidents.view` alone shows what was read, by which query and link,
     how many lines came, and what the agent said, most of which the API shows it already. The text itself can hold lines of a log, the scrub is no proof
     that nothing private is left, and no route shows it to a viewer. Whoever holds `chat.ask` gets such text by a question, through the same tools.
     A run that a person asked for was offered the tools of that person, which may be more, and no step names the permission of its tool. So
     what came back in it is for that person alone. `incidents.act` was the other choice; it is about writes.
   - What a harness read with tools of its own passed no scrub, so a page shows it to nobody and says so.
   - The stream is `GET /ui/incidents/{id}/runs/{run}/steps`. It takes a run that the incident lists and whose task names the incident, and ends
     once the incident has the result. At most 40 lines or 4 KiB of one result are shown.
   - *Every stream:* the server renders each step from the template of the page, under the number of the step, so `Last-Event-ID` goes on where it broke.
     A beat goes out every 15 seconds, and with it the session and the permissions are asked again. One person has 4 streams in a process,
     which has 256; a page without one takes the steps from its look every 15 seconds.
   - `harnesses` does not say where the steps so far end. A page of a run that goes on waits 300 ms for another step and leaves the rest to the stream.
6. Ask. A stream that broke is taken up again; a question is never sent twice. Built:
   - The id of a run is a hash over a random number of the form, the person and what is asked. So a form that is sent twice is one run, and
     nobody can name the run of another person. The answer to the `POST` is 303 to the page of the run, once that has begun or is recorded.
   - The run does not end with the request, as that of `POST /v1/ask` does not (ADR-051, the addition of 2026-12-29): who opens the page later finds its answer. A question that cannot
     begin comes back in its form with the reason, and only the person sends it again.
   - A run that a process works itself and that has to wait after it began, as for an overloaded model, is taken up again by nobody. Its page says
     that it may not go on, and that it failed once the time of the run is over.
   - *No list of earlier questions:* no definition lists the runs of a person, and a list of our own would be a second store.
   - *No button to cancel:* `harnesses.Registry` has no such call, and `DELETE /v1/ask/{run}` knows the runs of its own route alone. The end of the context of `Dispatch` cancels a run only in the process that
     works it, which is another one once the roles are split. Both wait for a minor of `harnesses`.
7. Changes to read, and the page of a ticket to read, with the read parts of `approval`. Built, as decision 15 says.
8. The vote with its revision. Built, as decision 16 says. The request for a change follows in a pull request of its own.
9. Findings, then Fleet, then Site: on-call and audit first, then each section that has no public route. Built, to read alone. Why the
   three sections with no public route may stand there: each asks for the permission of its internal route, so nobody reads more than there,
   and the network is no longer what keeps them. They show names, roles, versions and states, and no value of a secret or a token. The history
   of an agent is that of the documents that select it now. Not on the page, since no definition gives it: when a sender was last accepted or
   refused, how many notices failed, and until when somebody is on call.
10. Panels of plugins: a plugin gives data in a closed set of blocks, and the row renders them.

## Refused for ever

- Markup, script or style of a plugin, of a sender or of a model in a page.
- A token of a person in the browser; the cookie of a session as a credential for `/v1`; a credential shown on a page.
- A builder of dashboards, a query console, a chart library: Grafana stays the place to look at data.
- A way through these pages to the internal listener; a second store of what the definitions hold. The administration calls the definitions, as
  every page does, asks for the permission of the internal route and a fresh sign-in (ADR-073 decisions 1 and 4), and is off by default.
- One click that approves what the same person asked for, and prose that turns into a write.

## Consequences

- A site needs HTTPS in front of the public listener, which speaks plain HTTP: a `__Host-` cookie wants it. The Compose files have none today.
- The api role gets one more holder of `tenantMint` that reads what strangers send. It proves a cookie by its tag first, and reads by a hash.
- The commit that builds the row edits `00` sections 4.4 and 5.1 (the rows of `aiops-selfhost`, the list of mint points), `03` sections 2, 3
  and 9, and `tools/register` (the patterns of embedded files).
- `00` and the rows of `08` that govern it say that `aiops-app` is replaced. Other places in `01` to `08` and the figures still name it as
  optional from P2; this record goes before them until their next edit.

## Not verified at this date

- No page was opened in a browser on a running site, and no issuer but the stand-in of the tests was tried. How a given issuer answers many
  refused codes of one client is not known.
- That browsers send the headers of decision 13, and take a `Secure` cookie on `http://localhost`, is from the standards and not tried.
- That the look equals that of the sister projects. A letter that is not Latin is shown in a font of the system.
- What a read of `kv` for each request and a check for each section cost on a busy page.
- The streams were not tried through a proxy, nor with an agent that works in another process. The page of an incident reads the transcript of
  its answer at each look, and what that costs is not measured.

The Grafana Labs Marks are trademarks of Grafana Labs, and are used with Grafana Labs' permission. We are not affiliated with, endorsed or sponsored by Grafana Labs or its affiliates.
