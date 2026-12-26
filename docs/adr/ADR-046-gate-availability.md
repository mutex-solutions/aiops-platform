# ADR-046: Gate availability

- Status: **accepted 2026-12-24 under the owner's delegation of 2026-12-05**, at the exit of S5. The text was proposed on
  2026-12-23 as decision 6 of ADR-066 and accepted there for `approval/gates` with `approval`; this record holds it for every gate.
- Scope: what a gate does while a listener that it expects is away, what an operator can do about it, and how it shows.
- Related: ADR-066 decision 6 and its additions, ADR-065 decision 7 (which rows a check reaches), ADR-041 decision 15 (the deadline of a remote listener).
- Citations: `00` to `09` are the files of `docs/architecture/`.

## Context

A listener on a gate can only restrict. So a freeze window that is FAILED and is passed over is an open gate, and one that denies while it is away stops every write of its scope
until somebody acts. `08` section 1.6 takes the second. Open were whether an operator needs more than to disable the row, and how the state reads.

## Decision

1. **An expected listener that is not ACTIVE or did not answer denies.** Expected are the rows of the committed generation whose manifest names the hook, for the tenant of the check: those of process scope and the copies in the tenant's
   tree. Away is absent, PENDING, FAILED, unloading, on fewer stages than declared, behind a remote instance that does not answer, or later than the deadline of the check. An error, a panic and an answer that is no verdict count the same.
   A gate also denies before the first generation is committed and for a tenant whose tree is not mounted.
2. **A row that boot detached is expected as well**, until an operator disables it. The launcher marks it in the committed composition, with the hooks of its manifest, and on every gate where no manifest of it reads. A
   signer or a module that no longer checks out at a restart must not open a gate (ADR-066 decision 6, with the alternative).
3. **The one remedy is to disable the row**, with `plugin disable` or a patch, which `reload` writes to the platform chain with the person who asked. (a) As stated; (b) a time after which a missing listener counts as allow, which
   makes every freeze as strong as the patience of whoever wants to pass it; (c) a switch "open this gate", which is a second way to do the same thing with no row named. Taken: (a).
4. **A required row stops the boot.** A site that marks its freeze `required: true` does not start without it, and an optional one starts and denies. A generation that brings a listener that fails has a failed verdict and is rolled back.
5. **How it reads.** The denial names the gate, the row, its state and the cause: in the refusal that the caller gets as `ErrGate` or its like, and in one line at error,
   `a gate counts a listener as the strictest verdict`, with `gate`, `row`, `state` and `error`. `aiops_gate_fault_total{gate}` counts the checks that were denied so, and no verdict that a listener gave. An alert on that counter is the alert that a gate is shut for
   a fault and not by a decision; the status of the process names the row.
6. **A fault decides nothing.** A verdict of a listener ends a ticket or sends a change back. A denial for a listener that is away leaves them as they are, so they go on once it is back: a ticket stays open with its votes, and an approved change stays approved, with no token, until the listener answers. Where another listener denies beside it, that verdict counts.
   A notice is the exception: nothing keeps one that did not leave, so `notify/pre-send` drops it for a fault as for a verdict, with a record that names the row (`06`, the failure table), and it does not leave later. What each owner does is in ADR-066 (the additions on `approval`, `change-hub` and `notifications`, and the review of 2026-12-24).
7. **A page passes no gate**, so nothing here can hold one (`00` section 4.1).

## Evidence

- `test/failure-matrix`, the row "A gate listener in the expected set is absent, FAILED, PENDING, unloading or unreachable" and the row "A hook listener errors or times out", in their four process columns, on the built binary with the real providers.
- `test/policy-bypass`, attempts 20 (a row that failed, one that unloads, a remote one past its reconnect budget, one that is away as an approved change is dispatched, and one as a notice is sent) and 22.
- `sdk/gate`, whose cases hold each way to be away one by one.

The tenant column of the two rows, and a listener in a tree that unloads when it is idle, are S4b.

## Consequences

- Whoever installs a gate listener takes on that the writes of its scope wait while it is down. The docs of the three gates say so.
- `restart-policy` retries a failed listener as any row. When it gives up, the gate stays shut and the counter goes on.
