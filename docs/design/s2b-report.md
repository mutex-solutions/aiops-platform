# S2b report: working record

- Date: 2026-11-28; the answers to the check of the line, the owner's answers on decision 29 and on the cap of the mark, and the answers to the second check of the line, recorded 2026-11-29.
- For: the project owner.
- Status: **a working record, not the exit report.** S2b is open. [`ADR-063`](../adr/ADR-063-s2b-scope.md) decision 32 closes it on the owner's approval of this file "in the form of the S2a report: every decision of this ADR with its status and its evidence". That table is written at the exit. Until then this file holds what the work must not lose before it: how the history meets a working rule (§1), work that was held back (§2), the limits that the fixes of the first review left (§3) and the points that wait for the owner (§4).
- Covers: the first batch of S2b with the answers to its review, the 41 commits `fbb1e73` to `3eb10d7` on `62675bd`, and the commit that adds this file. The answers that concern the mark of a test expected to fail stand at the head of the line, before the first commit that marks a test of other code (`a461874` to `93c0236`); the others follow the commits they fix (`91c07fe` to `3f6a334`), and the cap that the owner set for the mark comes last (`3eb10d7`).
- Status vocabulary, as in the S2a report: **met**, **met with recorded exception**, **pending** (a run, an edit or a decision is still needed), **not met**.

## 1. Decision 29, test first: met

Decision 29 has the acceptance test of each deliverable committed, failing, before the code that makes it pass, marked as expected to fail "in a way that `make check` reports and counts", with the mark removed by the commit that makes the test pass, "so no commit on the branch fails `make check`". It names the S2a history as the failing it is meant to prevent (s2a-report, rows 32b and §6.2).

Every commit of this line passes `make check` (§5), and no test of a deliverable lands with its code. The line was written again on `62675bd` after the owner's answers of 2026-11-29, so that no exception to the decision remains, and once more after the second check of the line, which found that `make check` neither listed nor counted the eight marks of the stand-ins in `fbb1e73`.

The mark, `sdk/testkit/expectfail`, and the report that reads it come first, before the first commit that marks a test of other code:

- `fbb1e73` states the mark and its report in their tests: `expectfail.Run`, for a body that takes a `testing.TB`, with `Set` for the cases of a table test, and `kernelcheck expectfail`, which lists and counts the marks. `Run`, the `Run` of a `Set` and the report are stubs that do nothing, so the eight tests fail. The mark cannot mark its own tests, so each of the two test files holds a stand-in of a few lines, `xfail`, with its reason as a string literal: it runs the test again, alone, in a second process of the test binary, passes when the test fails there and logs the line of its mark, the test, that it was expected to fail and why, and fails when the test passes there. The report does not exist in this commit, so its last step of `make check` and its step of the test job run the tests of the two packages with `-v`, list the log line of each stand-in and count them: `make check` reports and counts the eight marks, and a marked test that passes fails it. The package has its provisional cap from this commit.
- `c1cc69d` adds the mark and its report, the last step of `make check` and a step of the test job in place of the step of `fbb1e73`, and removes the two stand-ins with their marks; the eight tests pass. A marked test whose body passes fails and says to remove the mark.
- `a461874` and `0be42f2` add `expectfail.Test`, for a body that needs a `*testing.T`, as a suite run through `conformance.Run` does: it runs the marked test again, alone, in a second process of the test binary. Its test carries the mark in the form `Run`.
- `756ddee` and `93c0236` have the report read every Go file, know the form `Test`, and fail on a mark that the source does not show: a dot import, a function value, a conversion, `make`, a typed variable, a case written after the literal. Before them a failing test could sit behind a mark that `make check` neither reported nor counted.

Each test commit carries its failing tests marked expected to fail, each with its reason as a string literal, and the commit that makes them pass removes the marks. That commit is the next one for every test commit but `343f147`, whose code, the adapter generator, is not in this batch:

| Test commit | Marks | Form | Removed by |
|---|---|---|---|
| `fbb1e73` | 8 | the stand-in `xfail`: 5 in the tests of the mark, 3 in the tests of its report, listed and counted from their log by a step of `make check` | `c1cc69d` |
| `a461874` | 1 | `Run` | `0be42f2` |
| `756ddee` | 2 | `Run` | `93c0236` |
| `7605ee6` | 1 | `Run` | `3c0d361` |
| `2f171e5` | 2 | `Run` | `c1b1fef` |
| `75ae59f` | 1 | `Run` | `459fccf` |
| `9548964` | 8 | 1 `Run`, 6 `Test`, 1 case of a `Set` | `21d1a78` |
| `0632a0a` | 8 | 4 `Run`, 3 `Test`, 1 case of a `Set` | `794b934` |
| `343f147` | 1 | `Run` | the commit of the adapter generator, not on this line |
| `9b2da97` | 4 | `Test` | `2140eca` |
| `f064d82` | 7 | `Test` | `342c424` |
| `93d3c47` | 8 | `Test` | `1ab22aa` |
| `91c07fe` | 1 | `Run` | `fdac451` |
| `6244539` | 1 | `Run` | `78a8594` |
| `5fcd5ed` | 1 | `Test` | `ccd95d7` |
| `2d152ae` | 1 | `Test` | `0e9d5a2` |
| `6dfd2a2` | 2 | `Run` | `40d8a2b` |
| `9a277ba` | 12 | 8 `Run`, 3 `Test`, 1 case of a `Set` | `d0cece7` |
| `82162d7` | 4 | `Test` | `597900a` |

In `9548964` the suite run of each recording fake and four tests of example-dispatch need a `*testing.T`, so they carry the form `Test`. The test of plugin check on every plugin marks the one plugin whose check fails, as a case of a `Set`: example-dispatch in `9548964`, whose step 5 runs the same guard cases, and the echoer in `0632a0a` and in `9a277ba`, whose attestation names revision 1 in the first and revision 2 in the second.

The builder test and the S2a exit take each new suite revision in the test commit of its raise, `0632a0a` for revision 2 and `9a277ba` for revision 3, and the commit that raises it, `794b934` and `d0cece7`, removes their marks. Each marks with `Run` the check of the attestation that names the revision: plugin verify in `smokeAndVerify` of `cmd/aiopsctl/build_test.go`, and the author's artifact in step A3 of `test/authoring/exit_test.go`. The mark stands after every skip of its test, so a skip stays a skip, which the jobs `builder`, `s2a-exit` and `s2a-exit-local` fail on. `make check` runs neither test; it lists and counts the two marks, since the report reads the source. `make builder` and `make s2a-exit EXIT_BUILDERS=local` pass on each of the four commits (§5). The mark holds the whole check of the attestation, not the revision alone: on these two commits a failed plugin verify, a missing progress line, or a wrong subject, name or list of tests not run would pass as the expected failure too. The run of the S2a exit on `9a277ba` in the check of the line found the revision alone different: the attestation named suite revision 2 where 3 was wanted.

Six marks stand at the head of the line, each with a reason that names what it waits for: the test of the contrib rule of the definition lint (`343f147`), which the commit of the adapter generator makes pass and unmarks, and the five cells of S2b of the failure matrix, cases of a `Set` in the harness (`459fccf`), until their two stub remote plugins exist (decision 20). `make check` and the S2b step of the test job run those cells.

`3c0d361` also adds, with its code, a guard test that is no acceptance test of a deliverable: `TestGeneratedFilesAreHeldByAParityCheck` holds the generated files of the repository to a closed list, each with the parity check that writes it again. It calls `isGenerated`, which the commit adds, and passes from that commit on. The acceptance test of the deliverable, `TestLinesListsGeneratedFilesApart`, is marked in `7605ee6` and unmarked in `3c0d361`.

The definition `sidecars`, its provider `sidecars-static` and a toy consumer were built with this batch, reviewed and held back before the line was pushed. They are not in its history, and §2 keeps the two faults that the review found in them for the commits that build them again. The provisional caps of their four packages stand in the Makefile and `ci.yml` from `c1b1fef`.

Status: **met**.

## 2. Work held back: the sidecars definition and its provider

The batch built the definition `sidecars` with its fake and its suite, the provider `sidecars-static` with its line in the release module table and in the table of the test release, and a toy consumer in the test distribution. The review held the three back, and they are not in the history of this line. The provisional caps of the four packages stay in the Makefile and `ci.yml`.

ADR-063 decision 39 moves the two to S2b, "where the proxy is the first consumer". What was built is not settled:

- [`ADR-061`](../adr/ADR-061-commands.md) question Q18 is open and "Blocks: `sidecars-static`": no text carries the rule on when the provider reads the endpoint table, and decision 60 has the owner "asked again before `sidecars-static` merges". The suite obligation "a lookup reads the table as it stands" bound every provider to one half of that rule.
- [`ADR-041`](../adr/ADR-041-remote-protocol.md) decision 36, not accepted, leaves "its key, its fake, its suite, and how a provider tells which instance a consumer waits for" to the S2b part of ADR-047, which is proposed. The held-back code fixed the last point as an intercept config of the consumer's row.
- A definition lands with its first consumer (ADR-063, question Q2 and decision 39). The proxy waits for ADR-041, and the toy consumer stood in for it so that the definition lint found one.

The review also found two faults in that code. They are recorded here for the commits that build the definition again:

- A provider whose released value answers again after a restart passed the suite. The suite needs a guard case that keeps the value of the first activation, restarts the provider and wants `kernel.ErrInactive` from the kept value, while a new consumer resolves a working one.
- The toy consumer went FAILED when its instance left the table between the availability check and `Apply`, where the definition says that a consumer that names an instance is PENDING and never FAILED. The definition has to say what a consumer does with "not ready" in `Apply`, and the suite needs a case for a line that leaves in that window. The proxy would copy the pattern.

Status: **pending**, on Q18, on the S2b part of ADR-047 and on ADR-041.

## 3. Limits that the fixes leave

- **The pin of a remote mount** (`ccd95d7`). The launcher builds the value of a locked remote plugin only at a digest that an admitted generation pinned: the committed one, the one it replaced, or the one that `Admit` admitted last. A generation that was admitted and then neither applied nor committed stays in that set until the next admission. An artifact that it pinned passed the gate, so no code that the gate denied is mounted; it is not the artifact of the committed generation. Tying the pin to the generation that the loader is asked to apply needs the digest in the entry that the loader mounts, which is a change of the `loader` and `launch` definitions.
- **The breaker of the recording fakes** (`597900a`). The dispatcher now lets only a trial call close its breaker. The fakes of echoers and stampers still close theirs on any call that succeeds: their rest is a fixed 100 ms, which leaves no test of the rule that does not depend on timing. No suite case holds either to the rule.
- **The report of the marks reads no types** (`93c0236`). A `Set` that reaches a plain map under another name, as an argument or through a conversion to `map[string]string`, can still gain a case that the report does not see.
- **The id of a manifest in `plugin.FromManifest`** (`40d8a2b`). It refuses an empty id and the id of the code that runs the manifest, and no other. The syntax of an id stays with the reader of the manifest file in `boot`, which the gate and the launcher run before a value is built.

## 4. For the owner

- (a) **Decision 29 (§1).** On 2026-11-29 the owner did not accept the two exceptions that this record named: the tests of the mark committed with its code, and the builder test and the S2a exit taking a new suite revision only in the commit that raises it. The line holds neither. The tests of the mark and of its report fail first, behind a stand-in in their own files whose eight marks `make check` lists and counts from the log of those tests (`fbb1e73`), until the report takes that step over (`c1cc69d`), and the builder test and the S2a exit mark the check that names the new revision in the test commit of each raise (`0632a0a`, `9a277ba`). Nothing waits for the owner on this point.
- (b) **The cap of `sdk/testkit/expectfail`.** On 2026-11-29 the owner set it at 150 lines, under decision 36, in place of the provisional cap of 100 lines that the table of the decision does not hold. The Makefile, `ci.yml` and the caps test hold it from `3eb10d7`. The commits before it keep the cap of 100 lines, since `0be42f2` keeps the package under that cap and says so; the package stands at 100 lines from that commit. The table of decision 36 holds the row from a dated note of 2026-11-29 on `main`.
- (c) **ADR-061 Q18 and the S2b part of ADR-047**, as §2 has them: `sidecars` and `sidecars-static` are built again after both.
- (d) **The licence record, 10.5 (g)**: an older permission notice on `third_party/cares/ares_build.h` of the `grpcio` sdist, which every build of the extension is compiled with and which 7.1 holds under no identifier (`60dd1a2`). ADR-063 decision 52 has the owner asked with the text before the first Python dependency merges.

## 5. Runs

`make check` was run on each of the 42 commits of the line, from `fbb1e73` to the commit that adds this file, each on an exported copy in a scratch repository of its own, outside the repository, at most three at once; the hand-over of the batch gives the exit code and the duration of each run. `make builder` and `make s2a-exit EXIT_BUILDERS=local` were run, one at a time, on the trees of the two test commits of a raise and of the two commits that raise the revision, `0632a0a`, `794b934`, `9a277ba` and `d0cece7`, before the second check of the line: the line written again after it changes the tree of `fbb1e73` and this file, and every other commit keeps its tree. On the commit that adds this file `make check` was also run in the working copy, with `make s1-suites`, `make templates`, `scripts/ci/hygiene.sh`, `go run ./tools/plugingen .`, `go run ./tools/register .` and `gitleaks detect --redact --source .` (v8.18.4). The results are in the hand-over of the batch; this file is not the record of a job.
