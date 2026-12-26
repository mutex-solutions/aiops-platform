# ADR-055: On-call in 0.1.0: providers only, and the notifier types

- Status: **part 2 is accepted 2026-12-23 under the owner's delegation of 2026-12-05**, on the
  owner's word of 2026-12-22 that the built-in provider stays out of 0.1.0: providers only.
  **Part 1, the types of `notifiers`, is accepted 2026-12-24 under the same delegation**, at the exit
  of S5, which builds them. The model of a built-in provider stays open and is not written here.
- Scope: part 1, the form of a notification and of what a notifier can do; part 2, what the first release ships for on-call while the lawyer's answer to licence
  record Q3 is missing, and what that answer would open.
- Blocks: `paging` and the profiles (S8b).
- Related: ADR-021 (the dead-man contract with no provider), ADR-026 (what pages), ADR-066 (the
  scope of S5).
- Citations: `00` to `09` are the files of `docs/architecture/`; "licence" is
  `docs/design/licence-audit-2026-11.md`.

## Context

W11 (`00` section 2.4) makes a first-party provider the default and forbids a line of its code
before the lawyer has answered Q3 on schedule patents. For the case that no answer is there, it
has a fallback of its own: providers only. On 2026-12-22 no answer was on file, and the owner
confirmed the fallback for 0.1.0.

## Decision: part 1, the types of `notifiers`

Built with ADR-066 decision 12, `sdk/def/notifiers/v0` at 0.1, whose suite passes for a notifier in process, in a
Go process and in a Python process. The numbers T1 to T7 are of this part.

- **T1. Two message types, the same in process and on the wire.** `Notification` and `Capabilities` have the fields of
  `06` section 1.4, and `notifiers.proto` carries every one. The class `page`, `Recipient` and `Direct` are in the first form,
  so an on-call provider changes no type when one comes (W11).
- **T2. A page is for one person.** `Recipient` is `{Subject, Address}`, and a notification has one if and only if its class
  is `page`. A page is refused for a target that does not receive `pages` or does not report `Direct`. It passes the scrub alone: no gate, no window, no pace.
  `Recipient` is documented as personal data. It is in no log, no record, no event and no payload of a listener.
- **T3. What a notifier can do is a claim that the suite holds it to.** `Threads`, `Updates`, `Actions` and `Direct`. The dispatcher drops what a target does not
  report, so a notifier never has to refuse a field.
- **T4. `DedupeKey` names the message, not the attempt**: one value for an incident, a target and a kind, and for a page for
  a page, a step, a repeat and a rule. A `Send` with a key that was delivered returns the same id and sends nothing.
- **T5. An action is a typed reference**: a kind of the closed list `ack`, `investigate`, `catalogue`, the id of the action and the id of what it acts on. No
  notifier builds a link, and none of the three holds text. The ack link of a page is text of its body, built by the provider; its token is no JWT and does not stand in a field named as a token, or the scrub would take it.
- **T6. Which target gets which class** is the row config `receives` of the notifier, which it hands over at `Register`. The words are `incidents`, `approvals`, `digests` and `pages`.
- **T7. What stays open.** The token of the ack link, the limits of a page and everything on schedules wait for the model of a provider, and with it for the
  answer to Q3. No code of S5 names a schedule, a rotation or an escalation policy.

Not taken: a type of its own for a page, which gives each notifier two methods and two suites; and `Recipient` as a bare address, after which nobody can
say on record who was told.

## Decision: part 2, providers only

1. **0.1.0 ships the registry and its dispatcher, and no provider that a shipped profile composes.** (Made
   exact on 2026-12-25: `on-call-provider-external` of decision 2 is in the release, off.) `oncallProviders` with its
   fake and suite, and `paging` with its binding, its page job and its tables, are built as `06`
   section 8 has them. `on-call-provider-builtin` is not: no plugin, no schema, no bundle
   `aiops-oncall`, no command, no route, and no text on its inside beyond what the architecture
   holds today. `06` section 9 stays as the record of a design that waits.

2. **No profile lists an on-call bundle, and no upstream takes the free place.** The optional
   plugin for an external engine is built with a generic id, `on-call-provider-external` in the
   bundle `aiops-oncall-external`, because Q4 is open as well (`08` L13, T9). It enters no
   shipped profile and no release gate.

3. **What a person sees.**

   | | With no provider |
   |---|---|
   | An incident at or over the threshold | Opens, and its timeline says "no provider is bound". The notice goes to every notifier that receives incidents |
   | The same incident again, or a join | The line is not repeated |
   | `tool-oncall-who` | Is not offered to a run |
   | `POST` of an acknowledgement | Answers that no page is open |
   | Boot, and `profile render` | One line: nobody is paged by this site, and how a provider is added |

   Nothing in this path is an error, and no row is PENDING for it: `paging` is ACTIVE without a
   provider.

4. **How the release proves it.** Leg A step 2 asserts the line on the timeline and the notice at
   the notifier. The cases of page, acknowledge and escalate run in the suite of
   `oncallProviders`, on the fake of the definition and with `paging` as the dispatcher, on
   PostgreSQL where `paging` writes. Leg F3 replays the external plugin from its cassettes. The
   class `page` of `notifiers` keeps its form and its case in the suite of S5, and nothing that
   ships sends one.

5. **What the answer opens.** Only an answer to Q3 that is in the licence record reopens part 2.
   If it allows the design of `06` section 9, a lane builds it, this record gets the model that
   `06` leaves open, and the profiles gain the bundle in the release after. If it does not, W11
   is changed by the owner, in `00`. A contribution of a scheduling provider to this repository
   waits for the same answer. A third party may publish one under its own id, as for any
   registry.

6. **A check holds it.** `test/adr` fails while the plugin directory exists or a shipped profile
   lists an on-call bundle, so neither can come in by a merge that did not read this record.

Not taken: the external plugin as the default, which puts an upstream and a container into the
release gate (`00` section 2.1 row 3); and a small first-party notifier list with a fixed person,
which is a schedule of length one and waits for the same answer.

## As built, 2026-12-24

Decided under the owner's delegation of 2026-12-05. `sdk/def/oncallproviders/v0` and `plugins/paging`
hold part 2.

7. **What a provider owes beyond the sketch of `07` section 4.6.** `PageStatus` says of an open page
   that it is `Unanswered` when the last step passed: only the provider knows, and the status
   `unacknowledged` of `paging.page` (`06` section 8.2) has no other source. A `PageRequest` holds the
   key of the incident, its priority and a title that code builds, and no text of a sender, so no
   scrub stands between an incident and its page, and a page leaves while `pii` is away.

8. **What `paging` serves beside the registry.** Reads and writes of the bindings, who is on call,
   the pages of an incident, `Ack`, and `Page` for a person who asks. The routes are
   `GET /v1/oncall`, `/v1/oncall/bindings`, `/v1/incidents/{id}/pages` and
   `POST /v1/incidents/{id}/ack`, and `aiopsctl incident ack`. The bindings are of `paging` and not
   of a provider, so they have a route although no provider ships.

9. **The match of a binding** is `*`, or the key of a service, which may end in `*`. The longest that
   fits counts.

10. **The one page.** The event of an incident at the threshold makes the job `page`, unique on the
    incident, and the row of `page` is the second guard. An event that comes twice, a join after a
    binding changed and a person who asks all find that row. A provider that is there and not ready
    leaves the page pending and uses none of its attempts. A failed attempt is made again after a
    wait that doubles up to a minute, sixty times by default, and not by the backoff of the queue, which
    grows to hours: whoever is on call hears of it soon after the provider is well. What a provider was not told
    yet, an acknowledgement or an end, stays on the row until it has heard it.

11. **The minute.** One process, the one that leads the queue, gives each tenant a job `turn`, and the
    job asks who is on call, where the live pages stand, and whether a beat came. `paging` mints the
    handles for it, so it joins the consumers of `tenantMint`, as `fleet-sweeper` did. A schedule of
    `jobs` with no tenant would need `platformSql`, which the api role does not have.

12. **`paging` tells of a page too**: `paging.acked`, `paging.unacknowledged` and `paging.failed`,
    beside the two events of ADR-021. `router` sends each as a notice of the class `incident`, which is
    step 12 of the sequence of `06` section 8.1.

13. **The remote form waits.** The proto is written and holds every field, in `testdata` beside the
    definition, and a test compares the two. The adapter and the callback clients come with the first
    remote provider, as for `llmProviders`; until then the gate refuses a remote plugin that registers
    here. In 0.1.0 no provider of ours ships in either form, and that of decision 2 is in process.

## The external provider as built, 2026-12-24

Decided under the owner's delegation of 2026-12-05. `plugins/on-call-provider-external` in the bundle
`aiops-oncall-external` is the optional plugin of part 2, decision 2. The engine is GoAlert, read at v0.35.0; no
policy on its mark was read, so its register entry says `needs-approval` and both ids are generic. The mapping,
the credential and the setup are in the README of the plugin (`06` section 8.2).

14. **One key for one document.** The plugin speaks the GraphQL API of the engine with a key that the engine
    binds to one document. (a) As stated: six operations, which the README holds and a test compares; (b) an
    integration key, which can make and close an alert and can neither acknowledge it nor say who did; (c) the
    session of a user, with every right that he has. Taken: (a). A call names its operation and does not send
    the document, so a line end that a form changed breaks no key. A key has an end, and the beat of decision 17
    asks the engine with it first, so a monitor pages for a key that has expired.

15. **A policy is a service of the engine, and a page an alert with a mark.** `createAlert` refuses a second open
    alert of the same key and forgets the key of a closed one. So the plugin writes the tenant and the incident
    into the metadata of the alert and looks for that mark first, among the last 1000 alerts of the service. It keeps no state of
    its own, and refuses the page of another tenant, which the engine cannot tell apart.

16. **Who acknowledged, and that nobody will.** The engine has no field for either. The name is read from the
    line of its log, and is empty where the line has another form. A page is unanswered once the last step of the last
    repeat had its time, by the clock of the engine, which each answer carries.

17. **Two monitors.** `Heartbeat` beats one, and returns the address of the other as the target of the alert
    router. (a) As stated; (b) one for both, whose beats from the router would hide that the way to the ingest is
    broken, while `paging` tells the notifiers nothing (ADR-021 decision 4). Taken: (a). With no monitor in the
    config the row is no `Heartbeater`, and the notice of ADR-021 goes out.

18. **The process beside the kernel.** With no endpoint in its config the row takes `oncall-engine` from
    `sidecars`, in a When. The row is ACTIVE, and what waits is its registration, so a page stays pending and uses
    no attempt (decision 10). `06` section 8.4 has the row PENDING. (a) As stated; (b) the instance in the `Spec`, with which a row
    that has an endpoint would wait for a process for ever; (c) a second row for the process, against the one row
    of `00` section 4.4. Taken: (a). The When asks for the key `sidecars` too, since the bound view of a tree does not wait for an instance itself.

19. **The setup is done by a person at the engine**, with no step on `tenant/create` (`06` section 8.2 leaves that
    to the plugin). A step would need the login of an administrator of the engine in the kernel, and what it made there would be
    an `external` namespace that a purge has to clear.

20. **Proof.** The suite of `oncallProviders` runs from `testdata/suite.cassette.jsonl`, request by request. The same
    suite runs on an engine in memory, `internal/oncallreplay`, which executes the document and takes the steps,
    and writes that cassette. `testdata/engine.cassette.jsonl` has the answers that the suite does not come to, by hand from
    the published schema and source. `TestExternalOncallOnDSN` runs the bundle under `paging` for two tenants. No
    test reaches a real engine, and none has been tried: the first site that enables the bundle does that. So no cassette is
    recorded from the engine, against what `06` said until 2026-12-25, and the release notes of 0.1.0, which are not written yet, have to
    say that the plugin was never run against one: a release without that sentence is not ready. An error in how the source
    was read would be in the plugin and in the cassettes alike.

21. **A page whose answer was lost** (2026-12-25). `createAlert` can commit while its answer is lost, and the
    incident can end before the next attempt. `Ack` and `Resolve` take a page with no `Ref` for that: the provider
    finds the page of the incident itself, by its mark here, for which `PageAction` has the policy, and where there is none it
    does nothing. `paging` says so of each page with an attempt that failed, also of one that has `failed`. (a) As
    stated; (b) `Page` once more and then `Resolve`, which asks somebody about an incident that is over where the first
    attempt had made nothing; (c) a method that looks a page up, one more for each provider and with the same work behind it.
    Taken: (a), decided under the owner's delegation of 2026-12-05.

22. **A page that the provider has no more** is `ErrGone`, and `paging` takes it for the end of the page. It was asked for at each look for
    ever. The page of another incident or tenant stays another error, since that one says nothing of ours.

23. **What no page can come of holds up no other page** (2026-12-25). A binding can name a policy that the provider does not
    have. Each page by it fails, and so did the end of each, which was asked for at every look for ever, by the policy that the
    page has, also once the binding was right. All of it counted against the one breaker of the provider, so a page of a new
    incident waited up to 16 s. Now:
    - An end with no `Ref` by a policy that the provider does not have does nothing, as for any incident with no page.
    - A page with no `Ref` whose end the provider does not take is told so twice as often as a page is asked for, half a
      minute apart: an hour by default. The timeline then says that the provider may still ask somebody, and it is asked no
      more. Only an answer of the provider counts: while its row is away or its breaker is open no call is made, and the page
      waits, without a bound, as an attempt to page does. A page with a `Ref` is there, and stays owed. Version 1 of the schema has the column `looks` for the count:
      no release has the table.
    - `ErrUnknownPolicy` is what a provider returns for a page by a policy that it does not have, and for who is on call by one.
      It is an answer about the binding, as `ErrGone` is one about a page, and neither counts for a failure of the row.
    - The cap and the breaker stay one for each tenant and row, as `03` section 8.2 has them, whatever the policy. For some hours of
      2026-12-25 each policy had its own: a provider that did not answer, bound with twelve policies by one tenant, took every
      worker of the class `notify`, and the pages of another tenant waited for up to 19 s, and with forty policies for two minutes.
    - Nor is a call made where the directory cannot say whether the row of the provider is on for the tenant, or the tree of
      the tenant is not there: a page waits then, and no attempt counts. Three such answers had ended it as failed, with nobody asked.
    - In the turn of each minute the dead-man watch and the live pages come before who is on call, which asks a provider
      for each binding and takes a deadline for each until the breaker is open.

    (a) As stated; (b) `Bind` asks the provider for the policy, which refuses a binding while the provider is away and sees no
    service that is deleted later; (c) the page takes the policy of the binding of now, which would look for an alert in a
    service where none was made; (d) a cap and a breaker for each policy, which gives up that one hanging provider is contained to one
    tenant and one row. Taken: (a), decided under the owner's delegation of 2026-12-05.

**Note of 2026-12-26 (decided under the owner's delegation of 2026-12-05).** At the review, `paging` was found to take
`ErrGone` of an end of a page as a success without marking the page `resolved`. Decision 22 is held by setting the status to
`resolved` there too, as the look already does.

## Consequences

- 0.1.0 has no page and no escalation of its own. The release notes have to say so in their first part,
  with the two ways to get them: the external plugin, or a push service that a notifier reaches.
- The first watcher of the dead-man contract has no provider to beat. ADR-021 decision 4 has
  `paging` tell the notifiers in its place.
- `00` section 2.4 and `06` section 9 say that the fallback is taken, and the profile table of
  `00` section 6.3 reads without the bundle for 0.1.0.
- `dev` pages no local sink. Its replay of leg A shows the notice instead.
