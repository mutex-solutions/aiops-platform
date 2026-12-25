# ADR-043: Hook stages

- Status: **accepted 2026-12-24 under the owner's delegation of 2026-12-05**, at the exit of S5. The text was proposed on
  2026-12-23 as decision 5 of ADR-066, and each definition below was built on it.
- Scope: which stages each definition gives its hooks, and what catches a listener on a wrong one.
- Related: ADR-066 decision 5 (the proposal), ADR-046 (a listener that is away), ADR-020 decision 44 (the mark of a remote listener).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

`00` section 4.3 orders the listeners of a hook by declared stage and then by plugin id. It left open which stages there are, the one of
`storm-mode` before the fold rules among them, and whether a golden dump of the hooks is enough to catch a listener that declares a wrong one.

## Decision

1. **A definition lists the stages of each of its hooks** in `definition.yaml`, in their order, and a listener names one of them. The list is closed: `On` with another
   stage is refused, and so is a listener that its manifest does not declare. There is no number, no "before" and no "after".

   | Hook | Definition | Kind | Stages |
   |---|---|---|---|
   | `approval/gates` | `approval` | gate | `window`, `policy` |
   | `change/pre-dispatch` | `changes` | gate | `window`, `policy` |
   | `notify/pre-send` | `notifiers` | gate | `window`, `policy` |
   | `http/request` | `http` | gate | `default` |
   | `llm/request` | `llm` | gate | `default` |
   | `llm/route` | `llm` | waterfall | `default` |
   | `tenant/create`, `tenant/purge` | `tenantLifecycle` | event | `default` |
   | `composition/applied`, `reload/operation`, `reload/committer` | `reload` | event | `default` |
   | `plugin-manager/changed` | `pluginManager` | event | `default` |
   | `loader/patch-context`, `loader/entry-init`, `loader/volatile-update` | `loader` | sealed | `default` |
   | `incident/correlate` (S8b) | with its definition | waterfall | `storm`, `fold` |

   Each definition of a later step lists its own in the same way, and its `definition.yaml` is the record: this table is that of S5. `incident/investigate` has `default`.

2. **`window` comes before `policy`.** A freeze or quiet hours answer from a calendar and cost nothing; a policy engine may take most of the deadline. The three gates of the
   write and of the notice share the two words, so one plugin listens on all three in one way, as `aiops-test/freeze-toy` does.
3. **`storm` comes before `fold` on `incident/correlate`.** Storm mode has to count an alert before a rule folds it away.
4. **A golden dump of the hooks is enough for a gate**, since the strictest verdict wins and no order changes it. `aiopsctl profile render --dump-hooks` prints each listener with its stage, and the
   goldens hold that. **A waterfall needs a test of its own**: each listener sees what the one before it returned, so the definition that owns one has a case that fails when two stages change places.
5. **A new stage is a change of the definition**: a minor when it goes between or behind the ones that are there, since nobody who listens moves; a major when one is renamed or removed.

(a) As stated; (b) a number for each listener, as many systems have, by which two authors who never met decide each other's order; (c) one stage for all, after which the storm counter depends on plugin ids. Taken: (a).

## Consequences

- `sdk/gate` asks the listeners by stage and then by plugin id, and tells a listener that did not answer in time from one that nobody asked any more. So a slow `window` shows in the log as the reason why no `policy` was asked.
- The definition lint refuses a hook with no stage.
