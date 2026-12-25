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

1. **0.1.0 ships the registry and its dispatcher, and no provider.** `oncallProviders` with its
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

## Consequences

- 0.1.0 has no page and no escalation of its own. The release notes say so in their first part,
  with the two ways to get them: the external plugin, or a push service that a notifier reaches.
- The first watcher of the dead-man contract has no provider to beat. ADR-021 decision 4 has
  `paging` tell the notifiers in its place.
- `00` section 2.4 and `06` section 9 say that the fallback is taken, and the profile table of
  `00` section 6.3 reads without the bundle for 0.1.0.
- `dev` pages no local sink. Its replay of leg A shows the notice instead.
