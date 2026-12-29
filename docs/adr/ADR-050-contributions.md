# ADR-050: The terms of a contribution

- Status: **decided 2026-12-29 by the owner**: decisions 1 and 4. Decisions 2, 3 and 5 carry them out, under the owner's
  delegation of 2026-12-05.
- Scope: under which terms code from outside is taken, how that is shown and checked, and who reviews.
- Related: the community record (`docs/design/community-first-2026-11.md`, O5), ADR-064 (its note of 2026-12-29 on CI).

## Context

The project is public under Apache-2.0, and no code from outside is merged until the terms are clear. Two were proposed:
a sign-off, by which a contributor states the right to give the code under the licence of the project, or an agreement
that also lets the project change the licence later.

## Decision

1. **A sign-off: the [Developer Certificate of Origin 1.1](https://developercertificate.org/).** Each commit of a
   contribution has the line `Signed-off-by: Name <address>` of its author, which `git commit -s` writes. The code comes
   in under Apache-2.0, as section 5 of that licence says, and the contributor keeps the copyright. Refused: an agreement.
   It asks a stranger to sign a contract before the first line, and it would serve a change of licence that nobody plans.
   What follows: code from outside cannot get another licence without the consent of those who wrote it.
2. **CI checks each commit of a pull request from a fork.** `scripts/ci/changes.py commits`, in the job `hygiene`, wants a
   sign-off with the address of the author of the commit. A merge commit needs none, and neither does a branch of this
   repository, which only maintainers can push.
3. **The sign-offs go to `main`.** A pull request is squashed, and the commit takes the messages of its commits as its body.
   So the same check refuses, for every pull request, a commit message with a marker by which GitHub runs no workflow
   (`[skip ci]` and its like).
4. **The maintainers are the code owners in `.github/CODEOWNERS`**, three at this date. One of them approves each pull request. A
   change below `.github/` or `scripts/` needs one of the two who own those.
5. **`contrib/` has the same terms.**

## Consequences

- `CONTRIBUTING.md` takes code from outside from this record on.
- A contributor who forgot the line repairs it with `git rebase --signoff origin/main` and pushes again.
- The name and the address of a sign-off are public for good. `CONTRIBUTING.md` says so, and that the private address
  that GitHub gives does.

## Open

Whether plugins below `contrib/` are promised free in every edition (O5, the second half) stays with ADR-049, the boundary
of the editions.

## Not verified at this date

No pull request from a fork has gone through the check yet.
