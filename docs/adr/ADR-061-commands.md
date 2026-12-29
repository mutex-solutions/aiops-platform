# ADR-061: The `commands` definition, the `cli` profile and the operations plugin

- Status: **accepted 2026-11-23 by the project owner.** The owner answered all nine
  questions on the same date with the recommended option of each: (a) for Q1 to Q7 and
  Q9, (b) for Q8. The section "Owner answers of 2026-11-23" records them as decisions 33
  to 41, with the boot changes this ADR names. ADR-060 decision 53 had it proposed before
  the first command row merges, and ADR-060 decision 2 required this acceptance before
  that code merges into `main`. Brought to ADR-062 on 2026-11-24, as its decision 16
  asks: decisions 10, 16, 17 and 32 and the scope name its transport and return the
  outcomes of its decision 11.
- Status of the S2b part: **accepted 2026-11-27 by the project owner.** The owner
  answered questions Q10 to Q16 on the same date with the recommended option of each,
  (a) in every case: Q11 with the rule on what a peer supplies, Q13 for all four
  readings and Q15 on the condition that it names. The section "S2b part, proposed
  2026-11-27" holds the part as decisions 45 to 59, and its section "Owner answers of
  2026-11-27" records the answers as decisions 60 to 66. ADR-063 decision 2 had it
  written as a dated addition to this ADR, proposed before the code it governs and
  accepted before that code merges into `main`. The owner answered the questions of
  ADR-041 and of the S2b parts of ADR-020, ADR-044, ADR-047 and ADR-048 on the same
  date, and each is recorded in its own ADR.
- Scope: ADR-060 decision 53 (its question Q17 (a)) and decision 41 (its question Q5
  (a)): the `commands` definition; the `cli` row, its dispatcher; the `aiops-cli` bundle
  and the `cli` profile; `cmd/aiopsctl` as the launcher of the `cli` profile, with
  `profile render` as a command row; the definition and the plugin that hold the
  operations library, with the profile write lock (`08:369`; `03:71`); how command rows
  reach the operations library, the builder and the gate; and where `plugingen` runs. It
  also settles the point that ADR-048 decision 20 leaves to it: how the strict reading
  reaches the `plugin check` row (ADR-048 decision 15). The transport by which `aiopsctl`
  submits a generation to a running process is ADR-062, the ADR that ADR-060 decision 48
  asks for, and is not settled here. This ADR changes no decision of `00` by itself: where
  an answer edits `00`, the question names the lines, and `00` is edited in the commit
  that records the answer (`08:997`).
- Citations: `00`, `02`, `03`, `06`, `07` and `08` are the files of `docs/architecture/`
  with those numbers, and `08:369` is line 369 of `08` at commit `a3c85ae`. "harness" is
  `docs/design/harness-and-upstreams-2026-11.md`, cited the same way. The plugin record,
  `docs/design/plugin-system-2026-11.md`, is cited by section and row, and "dsh" is
  `docs/research/dsh-architecture.md`, cited by section. ADR-020, ADR-044, ADR-047,
  ADR-048, ADR-054, ADR-059 and ADR-060 are cited by decision. Code is cited by file at
  `a3c85ae`, and the group 1 code of S2a by file on `s2a/integration` at `502a355`.

## Context

### What is written

- **Commands are rows.** `aiopsctl` is the `cli` profile of the same launcher and module
  table as `aiops`: commands are rows, and a plugin contributes its own through
  `commands` (`00:137`, `:515`; `02:95`; `08:271`, `:359`, `:1208`; plugin record §2 row
  15). This is dsh's rule: one launcher, and an app differs from another only by the
  bundles it lists and the startup plugin that parses the leftover argv (dsh §7), which
  `08:73` (row 31) carries and this ADR records as adapted (Edits on acceptance).
- **The catalogue.** `commands` is a key of class `-` whose first-party provider row is
  `cli`, with no remote contribution (`00:222`). Its consumers are `admin-api`, `cli` and
  every plugin with a command, and its fake records (plugin record §5). `aiops-cli`
  holds `cli` and the rows that contribute to `commands`, and with `aiops-core` it is the
  `cli` profile, which lists the two bundles in that order (`00:276`, `:515`; `08:253`).
- **The launch keys.** `cli` consumes the launch keys (plugin record §5, row `launch`).
  `cmdline` serves argv, `ready` is the readiness latch and `appExit` requests a process
  exit (`00:212`). A request is not an exit and carries no code, because the launcher
  owns signals, bounded shutdown and exit codes (`07:1344`;
  `sdk/def/launch/v0/launch.go`). The launch keys stay six (ADR-059 decision 35), and
  launch services are definitions with fakes, so their consumers mount alone in a test
  (`03:81`).
- **Exit codes.** `aiopsctl` exits 0, 1 or 2, and a denial, a failed step and
  `rebuild-required` exit 1 with the reason on stderr (ADR-059 decision 29; ADR-060
  decision 23). The launcher exits 0 to 7 (`boot/run.go`).
- **The operations library** is the internal package of one first-party plugin that
  provides it under a consumer-bound key of a new definition, with a fake and a suite.
  The command rows consume it from S2a and `plugin-manager` from S6a. It imports the
  signature library, the OCI client and the YAML library, and it is a row of `aiops-cli`
  (ADR-060 decision 41; ADR-020 decision 1). The CLI and the service share it and one
  profile write lock, and every operation is a submission to the reload queue, is
  audited and emits `plugin-manager/changed` (`08:369`; `03:71`; plugin record §12). In
  dsh the CLI is "a thin pnpm forwarder", the in-process `ctx.pluginManager` "does the
  same through `operations.ts`", the two share "a profile write lock", and a failure
  restores the package files from a snapshot taken before pnpm ran (dsh §4.2).
- **Import boundaries.** A plugin imports the SDK and its own dependencies only (`07:34`,
  `:46`; `08:1257`), and `boot` imports the kernel and three definitions (`08:1256`). The
  gate is `boot` code that `plugin-manager` and the launcher call (`08:493`). `reload`
  reaches compose, admit and plan through the launch key `profileContext`, and a plugin
  never imports `boot` (ADR-059 decisions 7 and 35; `03:84`).
- **What `aiopsctl` links beside its module table.** The builder and `plugingen` are
  root-module packages compiled into `aiopsctl` (ADR-060 decisions 11 and 22), and what
  the builder links enters no server binary (ADR-044, Consequences). The import analyzer
  and plugin vet move into a package that `tools/kernelcheck` and `aiopsctl` share, the
  templates are embedded through a Go package, and the suites of a pack run as test
  binaries that `aiopsctl` embeds (ADR-060 decisions 23, 24 and 46). `plugingen` reads
  `plugin.yaml` with `boot`'s reader (`internal/plugingen/plugingen.go`), and ADR-048
  decision 15 asks that the `plugin check` row run that reader, handed to it by the
  launcher of the `cli` profile, and not a second copy.

### Gaps

1. `commands` has no interface: nothing says who parses arguments, prints help or maps
   an error to an exit code.
2. `cmdline` serves no stream and `appExit` no code. No launch service says when boot has
   finished, and before the tree settles a command whose row is still mounting cannot be
   told from an unknown command. The launcher prints its boot line on stdout
   (`boot/run.go`), and the front end of `cmd/aiops` writes the status file of the home
   (`internal/serve/serve.go`), which is the readiness channel of the server (ADR-059
   decision 31).
3. Every command needs `boot`, the builder, `plugingen`, the analyzer, the templates or
   the embedded suites, and no plugin may import any of them.
4. The operations definition has no name and no method set, and the write lock has no
   scope and no form.
5. `profile render` is code of `cmd/aiopsctl` that reads the S1 stand-ins `dist.yaml` and
   `modules.yaml` (`cmd/aiopsctl/run.go`), which S2a removes (ADR-060 decision 14).
6. CI generates a plugin from the template of every registry (`08:1265`), and ADR-060
   decision 24 names templates for `echoers` and `stampers` only.
7. The required set of the signed manifest is written for server profiles (`08:455`), and
   the `cli` profile is not one.
8. Plugin vet is to refuse a dial or an HTTP client outside `dialer` in every plugin
   (`07:1400`; harness:58). The operations plugin reaches OCI registries. `dialer` is
   grouped with `http` (`00:217`), which arrives at S3 (`08:696`), and its provider is a
   row of `aiops-base` (`00:277`), which the `cli` profile does not list (`08:253`).

## Decision

### The `commands` definition

1. **`sdk/def/commands/v0`, key `commands`.** A plural key, so a registry of
   contributions (`00:206`, `:656`), of class `-` on both sides and with no remote
   contribution (`00:222`). It holds no tenant data and owns no hook. Its
   `definition.yaml`, in the layout of ADR-060 decision 7:

   ```yaml
   key: commands
   version: "0.1"
   stability: preview
   class: {provider: open, consumer: open}
   remote: "no"
   suite: 1
   ```

   `preview` is the stability of the launcher's and the loader's definitions
   (`sdk/def/launch/v0/definition.yaml`, `sdk/def/loader/v0/definition.yaml`).

2. **The contribution is a command.**

   ```go
   type Command interface {
       Run(ctx context.Context, inv Invocation) error
   }
   ```

   A command is registered with a `Spec`: a path of one or more words, each
   `[a-z][a-z0-9-]*` (`profile render`, `plugin check`); a one-line summary; the names and
   the least and greatest number of its positional arguments; and its flags, each with a
   name, a kind (bool, string, or a list that the flag repeats), a default and a usage
   line. `help` belongs to the dispatcher, and no path starts with it. An `Invocation`
   holds the positional arguments, the flag values by name, the three streams, the
   working directory `Dir` and a lookup of the environment `Env`, both from `cmdline`
   (decision 13), and the home that the launcher resolved (decision 25), empty when there
   is none. A command resolves a relative path against `Dir`, as S1 resolved it against
   `$PWD` (`cmd/aiopsctl/run.go`), and reads the environment only through `Env`, so it
   mounts alone in a test with the values the test gives (`03:81`). `Run` returns `nil`
   on success, an error that matches `ErrUsage` for a usage error, and any other error
   for a denial, a failed step or `rebuild-required`. It returns when `ctx` ends.

3. **The registry** is what the key serves.

   ```go
   type Registry interface {
       Register(c *kernel.Context, s Spec, cmd Command) error
       Dispatch(ctx context.Context, argv []string, s Streams) (code int, err error)
       Inventory() []string
   }
   ```

   - `Register` takes the caller's context first and records the registration as an
     effect of the caller's fiber, labelled `Label(path)`, so the registration leaves
     when that fiber unloads (`07:519`). It returns `ErrPath` for a path that breaks the
     word rule, is taken, or is a prefix of a registered path or has one as its prefix,
     so that every path names one command; and an error that matches
     `kernel.ErrInactiveEffect` when the caller's fiber is unloading.
   - `Dispatch` parses `argv` by decision 8, prints help by decision 9, calls the command
     inside an `Enter` lease on the fiber that registered it (`07:203`, `:511`), and
     returns the exit code of decision 10. It recovers a panic of `Run` and answers it
     as an error, so a panicking command still ends the process with a code instead of
     leaving the `cli` row's goroutine FAILED and the process waiting. The deadline, the
     concurrency cap and the breaker of the owner-side guard (M2, `07:511`) are question
     Q7. `admin-api`, which plugin record §5 lists as a consumer, could call it from S4a;
     what it may dispatch is S4a's to decide.
   - `Inventory` lists the registered paths, sorted. The owning fiber of each is the
     fiber whose ledger holds `Label(path)`, as for the toy registries (`07:521`; ADR-060
     decision 5).
   - Once the registry is released, `Register` and `Dispatch` return an error that
     matches `kernel.ErrInactive` (`07:520`) and `Inventory` is empty. The provided value
     has no method outside the interface (`07:518`).

4. **The fake** is a recording dispatcher, `sdk/def/commands/v0/fake`: a `kernel.Plugin`
   that provides `commands`, dispatches by the same rules, records each registration and
   each dispatch, and exposes `Inventory()` (`07:496`; plugin record §5; ADR-060
   decision 12). A command row mounts alone with it and the fake of `operations`
   (decision 18).

5. **The suite**, `sdk/def/commands/v0/conformance`, runs on `conformance.Run(t, Mount)`
   (ADR-059 decision 32), with an obligations half for a command and a guard half for a
   dispatcher (`07:514`; ADR-060 decision 5). Each case has an id, which `plugin check`
   prints for a failed obligation (ADR-060 decision 5).
   - **Obligations.** What a command owes cannot be decided for an arbitrary command
     without cases of its own, so each obligation reads its cases from the
     contribution's fixtures, at `fixtures/commands/<name>.json` for the obligation
     `commands/<name>`, as a pack reads its cases (ADR-047 decision 12). A missing file
     fails the obligation with its id and the path it read. The suite dispatches each
     case's argv through the recording fake (decision 4).
     - `commands/paths`: the file lists the paths the contribution registers, each with
       its summary. The registered paths equal that list and each keeps the word rule.
       The name lint of `plugin check` step 1 reads the same file (decision 21), so every
       word of a registered path passes the deny-list of T1, which names "CLI command"
       (`08:1358`).
     - `commands/run`: each case gives an argv, an optional stdin, the expected outcome
       (`ok`, `usage` or `error`), the exact stdout and a text that stderr contains. The
       outcome is `usage` exactly when `Run` returned an error that matches `ErrUsage`,
       so `ErrUsage` is returned only for a usage error on the paths the cases run.
       Each registered path has at least one `ok` case. While a case runs, the suite
       holds the process's own stdout and stderr and fails when anything reaches them,
       so `Run` writes only to the streams of its invocation on those paths.
     - `commands/cancel`: each case gives an argv and a delay. The context of the
       invocation ends after the delay, and `Run` returns within 5 seconds of that with
       an error that matches the context's error. Five seconds is half the drain
       deadline of ADR-059 decision 30, inside which the `cli` row must return at a
       signal (decision 17).

     A stub that returns "not implemented" fails `commands/run` and `commands/cancel`
     once their cases exist, since neither outcome matches, and fails every obligation
     while no case exists.
   - Guard: each parsing and help rule of decisions 8 and 9; each row of the exit table
     of decision 10; a taken or overlapping path refused; a late registration refused
     with `ErrInactiveEffect`; a call into a command whose fiber is quiescing refused with
     `ErrInactive`; every method of a released registry refused; and `Inventory()` back
     at its baseline after a contributor is disposed. The guard half runs against the
     `cli` row and against the fake (`07:514`).
   - The two-tenant and disabled-for-tenant cases that both halves carry (`07:1465`)
     join at S4a with a raised suite revision, as for the toy registries (ADR-060
     decision 43), once S4a decides what `admin-api` may dispatch (decision 32).
     `commands` holds no tenant data, and the S2a revision holds no skipped case.
   - Note of 2026-11-25: each of the five command rows runs `conformance.Run` on the
     cases of its `fixtures/commands/`; `command-plugin` gained `run.json`, a case of
     outcome `ok` for each of its thirteen commands, and `cancel.json`, so `plugin
     check` passes step 5 on it and its attestation names the obligations half that ran
     (ADR-060 decisions 32 and 50).

6. **A template.** S2a writes the Go template of `commands` in `templates/`, and `plugin
   new commands <id> --lang go` writes it, because CI generates a plugin from the
   template of every registry and holds it to the state of `07:1563`: it compiles,
   passes T0 and the generated tests, and fails conformance with exactly one line per
   obligation (`08:1265`; ADR-060 decision 24). Its `Apply` registers one path,
   `example`, whose `Run` returns "not implemented", and its `fixtures/` holds a README
   that names the three case files of decision 5 and no case, so each obligation fails
   on its missing file (`07:1541`). ADR-060 decision 24 gains it. The template serves the
   authors of first-party and `contrib/` command rows, which reach the `cli` profile
   through `aiops-cli` (decision 29), and the author of any other plugin as far as
   question Q8 lets its rows reach that profile. Note of 2026-11-25, a departure
   recorded as built: `fixtures/commands/` holds the README, which names the three case
   files, and `run.json` and `cancel.json` with one case each of `example`, which the
   stub fails with "not implemented"; `paths.json` is the author's to write, so
   `commands/paths` fails on its missing file. Each obligation still fails once, as the
   template job holds (ADR-060 decision 24), and the two case files show their form.

### The `cli` row, the dispatcher

7. **`aiops/cli`** lives in `plugins/cli/` and is the row `cli` of `aiops-cli`. The bundle
   marks it required, so a `cli` that is not ACTIVE stops the boot of `aiopsctl` with a
   reason instead of leaving the process waiting (`08:459`). It provides `commands` and
   injects `cmdline`, `ready`, `appExit`, `composition` and `catalog`; `appExit` is
   consumer-bound, so the release manifest lists `aiops/cli` beside
   `aiops/restart-policy` (`00:245`; `dist/dist.yaml`). Its `Apply` provides the registry
   and starts one goroutine with `c.Go` (`07:201`, `:472`). The goroutine waits until
   boot has finished (decision 13), calls `Dispatch` with the argv and the streams of
   `cmdline`, and requests the exit with the code that `Dispatch` returns. It dispatches
   after boot because the tree has then settled: every command row is ACTIVE, or is not
   and will not be without a change, so an unknown path can be told from a path whose row
   is not ACTIVE (decision 10). The `cli` row is the startup plugin that parses the
   leftover argv in dsh §7.

8. **Argument parsing.** The command line is `aiopsctl <word>... [flags and arguments]`.
   The dispatcher takes the longest registered path that `argv` starts with and reads the
   rest against that command's `Spec`.
   - Flags and positional arguments come in any order, as the documents write them:
     `plugin smoke ./ --against <release>` (`07:1578`), `plugin install <spec> --profile
     <p>` (`08:395`), `plugin gate <spec> --against <dist.yaml>` (`08:493`).
   - A flag is `--name value`, `--name=value` or `-name`. A bool flag takes no value
     unless written `--name=false`, a list flag repeats, and `--` ends the flags.
   - An unknown flag, a missing value, or a number of arguments outside the `Spec` is a
     usage error.
   - The parser is standard-library Go inside the `cli` row; no module is added for it.

9. **Help.** `aiopsctl help [<word>...]`, and `--help` or `-h` after any words, print the
   registered commands grouped by their first word with their summaries, or one
   command's synopsis and flags, then the three exit codes with the note that a Go
   panic also exits 2 (ADR-059 decision 29), then each row of the
   composition that needs `commands` and is not ACTIVE, with its state and what it waits
   for, read from `composition` and `catalog`. Help that was asked for goes to stdout and
   exits 0. `aiopsctl` with no argument prints the same list to stderr and exits 2, as the
   S1 usage text does (`cmd/aiopsctl/run.go`).
   Note of 2026-12-24 (ADR-068 decision 36): a row that is not mounted is read from the
   unmounted rows of the generation, which `composition` has since ADR-042 decision 3. A plugin
   of the module table with no row in the profile, as that of a companion bundle that the
   operator did not enable (decision 40), is no row of the composition: help does not name it,
   and an unknown command stays a usage error.

10. **Exit codes** are the three of ADR-059 decision 29 (ADR-060 decision 23).

    | Outcome | Code | stderr |
    |---|---|---|
    | `Run` returned `nil`; help that was asked for; a write whose submission ends in a row of the table of ADR-062 decision 11 that exits 0, or that answers `not-running`, or `restart-required` with the reason `not-submitted` or `image` (decision 17) | 0 | Warnings, and `restart-required: <reason>` where that is the outcome |
    | A usage error: of parsing, an error of `Run` that matches `ErrUsage`, or a path that no row registered while every row that needs `commands` is ACTIVE | 2 | The error and the synopsis |
    | A denial, a failed step, `rebuild-required`, any other error of `Run`, or a panic of `Run`, which `Dispatch` recovers (decision 3) | 1 | `aiopsctl: <path>: <reason>`, with the stack for a panic |
    | A write whose submission ends in a row of the table of ADR-062 decision 11 that exits 1; the files are restored or kept as that row says (decision 17) | 1 | What that row prints: the result, the error line, `restart-required`, or each id and the last status; and whether the files were restored |
    | A path that no row registered while a row that needs `commands` is not ACTIVE | 1 | That row, its state and what it waits for |
    | A signal before the command returned: launcher code 8 (decision 13) | 1 | `interrupted`, and whether the snapshot was restored or left for the next writer (decision 17) |
    | The boot of the `cli` profile failed (launcher codes 1 and 3 to 7), or after the command returned a fiber leaked or the shutdown overran its bound (launcher code 4) | 1 | The launcher's reason |
    | A Go panic that no fiber recovers | 2 | The Go runtime's trace, which tells it from a usage error (ADR-059 decision 29) |

    ADR-059 decision 29 records the table in `cmd/aiopsctl/run.go`. From this ADR it is
    in the help text of the `cli` row and in the exit mapping of `cmd/aiopsctl`
    (decision 25). The mapping reads the launcher's code under decision 13: 0 and 2 are
    the command's, 8 is a signal, and 1 and 3 to 7 are the launcher's. A panic exits 2
    from the Go runtime, outside the mapping, as ADR-059 decision 29 records; the
    kernel recovers a panic in a tracked goroutine (`08` §1.6), so only a panic outside
    every fiber reaches it.

11. **stdout and stderr.** stdout carries only what a command was asked to print: a dump,
    a report with `--json` (`07:1565`), what `inspect` shows, the `dist.yaml` lines of
    `rebuild-required` (`08:397`), and help that was asked for. stderr carries the rest:
    errors with their reason (ADR-060 decision 23), warnings, progress and the launcher's
    diagnostics. A dump written to a file is then the dump alone, as at S1
    (`cmd/aiopsctl/run.go`).

### The launch definition, minor 0.2

12. **`sdk/def/launch/v0` goes to `0.2` with `compatibleFrom: "0.1"`**, an additive minor
    (`07:534`, `:543`). The six keys and their classes stay (ADR-059 decision 35). The
    launch fake and the launch suite change with it, and `boot` implements it. With
    question Q1 (a), `ProfileContext` gains `Toolbox()` (decision 21).

13. **What the `cli` row reads** (question Q2 (a)):
    - `Cmdline` gains `Stdin()`, `Stdout()` and `Stderr()`: the process's streams in every
      binary, and a test's buffers under the launch fake, so the `cli` row and each
      command row mount alone in a test (`03:81`). It also gains `Dir()` and
      `Environ()`, the working directory and the environment of the process, which the
      `cli` row copies into each `Invocation` (decision 2). Only the launcher of
      `aiopsctl` fills them; in `aiops` both are empty, so no server row reads the
      environment through `cmdline`, and the `${env:}` reference still reads `Env`
      alone (`08:162`).
    - `Ready` gains `Booted()`, a channel that the launcher closes once the tree has
      settled and the run-time required audit has passed, the point where `boot` prints
      its boot line today (`boot/run.go`). dsh's launcher marks the app ready when the
      root is ACTIVE and the loader exists (dsh §7; `08:74`, row 32).
    - `ExitRequest` gains `Code`, read only with the new reason `ExitCommand`: the
      launcher stops under its shutdown bound and returns that code, which is 0, 1 or 2.
      Any other code with that reason is a launcher failure.

    Whatever question Q2 decides, `boot.RunOptions` gains `Command`, which `cmd/aiopsctl`
    sets and `cmd/aiops` does not. Under it, a stop that an `ExitCommand` request began
    returns the request's code when the tree disposed within the shutdown bound with no
    leak, and `ExitLeak` otherwise; a stop that a signal or the end of `ctx` began returns
    `ExitInterrupted`, a new launcher code 8; and where boot would return `ExitUsage` it
    returns `ExitInternal`. A launcher code of 0 or 2 is then always a command's. At
    `a3c85ae` a signal returns `ExitOK`, the code of a command's success, and a leak
    replaces only `ExitOK` (`boot/run.go`), so `cmd/aiopsctl` could tell neither a signal
    from a success nor a leak after a failed command. The codes of `aiops` do not change.

### The `operations` definition and plugin

14. **Name** (question Q3 (a)): definition `sdk/def/operations/v0`, key `operations`,
    plugin `aiops/operations` in `plugins/operations/`, and row `operations` of
    `aiops-cli` (ADR-060 decision 41). It is the documents' name for the library
    (`08:369`; `07:1846`; plugin record §12) and dsh's (`operations.ts`, dsh §4.2). A
    plural key for one engine departs from `00:206` and `:656`, as `jobs`, `secrets`,
    `tokens` and `credentials` already do (`00:216`, `:218`, `:224`, `:226`); question Q3
    names the edit and a singular option.

15. **Class `C`**: provider open, consumer bound, as `pluginManager` (`00:222`). The
    release manifest lists as its consumers the five command rows of decision 30 and,
    from S6a, `aiops/plugin-manager` (ADR-060 decision 41), so no contributed tool can
    wrap it, as `08:369` says of `pluginManager`. The consumer-bound keys go from 12 to 13
    (`00:245`; `07:559`). Its `definition.yaml`:

    ```yaml
    key: operations
    version: "0.1"
    stability: preview
    class: {provider: open, consumer: bound}
    remote: "no"
    suite: 1
    ```

16. **Method set.** One method per operation. Each takes `ctx` first and returns an error
    that matches `kernel.ErrInactive` once the provider is released (`07:520`). `Render`
    is added to the list of ADR-060 decision 23 so that the operations plugin is the one
    consumer of the toolbox among the command paths (decision 20), and `Home` lets the
    suite observe every write through the definition (decision 18). The submission to
    the reload queue is a step of each method that writes the home (decision 17), not a
    method of its own.

    ```go
    // sdk/def/operations/v0. launch is sdk/def/launch/v0 at 0.2 (decision 21).
    type Operations interface {
        Home(ctx context.Context, r HomeRequest) (Home, error)
        Render(ctx context.Context, r RenderRequest) (launch.Rendered, error)
        VerifyProfile(ctx context.Context, r RenderRequest) (launch.Rendered, error)
        InitProfile(ctx context.Context, r ProfileRequest) (Change, error)
        SanitizeProfile(ctx context.Context, r ProfileRequest) (Change, error)
        New(ctx context.Context, r NewRequest) (Written, error)
        Check(ctx context.Context, r CheckRequest) (CheckReport, error)
        Smoke(ctx context.Context, r BuildRequest) (launch.Built, error)
        Pack(ctx context.Context, r PackRequest) (Written, error)
        Sign(ctx context.Context, r SignRequest) (Written, error)
        Push(ctx context.Context, r PushRequest) (Pushed, error)
        Inspect(ctx context.Context, r SpecRequest) (Inspected, error)
        Verify(ctx context.Context, r SpecRequest) (Verified, error)
        Gate(ctx context.Context, r GateRequest) (launch.Verdict, error)
        Install(ctx context.Context, r InstallRequest) (Change, error)
        Enable(ctx context.Context, r RowRequest) (Change, error)
        Disable(ctx context.Context, r RowRequest) (Change, error)
        Remove(ctx context.Context, r RemoveRequest) (Change, error)
        Start(ctx context.Context, r StartRequest) (Started, error) // from S2b
        AddTrust(ctx context.Context, r TrustRequest) (Change, error)
        GenerateKey(ctx context.Context, r KeyRequest) (Written, error)
        Build(ctx context.Context, r BuildRequest) (launch.Built, error)
        SignDist(ctx context.Context, r SignDistRequest) (Written, error)
        UseDist(ctx context.Context, r UseRequest) (Change, error)
    }
    ```

    The request and result types are types of the definition package, and those that
    the toolbox already defines are the types of `launch` (decision 21):

    | Type | Fields |
    |---|---|
    | `Caller`, embedded in every request | `Env`, the invocation's lookup of the environment (decision 2), the only way the library reads it; `Progress`, the writer of progress lines, stderr in `aiopsctl`. Every path in a request is absolute: a command row resolves it against `Invocation.Dir` |
    | `HomeRequest`, `ProfileRequest` | `Home`, `Profile` |
    | `Home` | `Profiles`; for the profile asked, `Bundles` (its bundle list), `Enabled` (the `enabled` departures of its profile layer by row id) and `Locked` (id, digest and content digest of each entry of its `plugins.lock`); for the site, `Signers` (key id, ids, runtimes, signed), `Distributions` (key ids, and `release` for the default root), `AllowUnsigned`, `Records` (digest, kind, signer, plugin id), `Current` and `Image`; and `Snapshot`, whether an interrupted write left one (decision 17). From S2b `Remote`: per installed remote plugin id, whether the home holds its unit, its line of the endpoint table and its pin (decision 46) |
    | `RenderRequest` | `launch.RenderRequest` with `Caller` |
    | `NewRequest` | `Registry` (a registry or `connector`), `ID`, `Lang`, `Contrib`, `Against`, `Plugins`, `Dir`. From S2b `Runtime`, `inproc` or `remote`; empty is the default of the language (decision 50) |
    | `CheckRequest`, `CheckReport` | `Dir`, `Write`, `Against`; per step of `07:1565`-`1576` its number, `pass`, `fail`, `not applicable` or `skipped`, and its `launch.Diagnostic`s, and the attestation it would sign. From S2b a fifth outcome of a step, `not run`, and `NotRun`, the steps that did not run for want of a container runtime; `Passed` keeps its meaning, no step failed (decision 53) |
    | `Smoke` takes `BuildRequest` and returns `launch.Built` | `Plugin`, the plugin directory, `Against`, the release artifact by digest, `ModCache`, `Mirrors` and `Builder` (`image` or `local`); `Built.Rows`, each row of the test-only profile with its state and what it waits for, and its error says why smoke did not pass (ADR-060 decision 58, reading 1) |
    | `PackRequest`, `SignRequest`, `PushRequest`, `Pushed` | `Dir`, `Out`; `Out`, `Key`; `Out`, `Registry`; the spec by digest (ADR-047 decision 1) |
    | `SpecRequest`, `GateRequest` | `Spec`, and for `Verify` `Home`, whose `trust.yaml` it reads, `Builder`, and `Against`, `ModCache` and `Mirrors`, the release artifact by digest and the module source that in-process code builds on (ADR-060 decision 46); `Spec`, `Against` |
    | `Inspected` | The digest; id, version and runtimes; each row with its config and content paths; that no signer was verified (ADR-047 decision 2). From S2b `Image`, the image reference of remote code, empty for other code (decision 56) |
    | `Verified` | The digest, the verified signer, each suite that ran with its result, and the verdict. From S2b the step `image`, and the outcome `not-run` of a step beside `pass`, `fail` and `not-built` (decision 54) |
    | `InstallRequest`, `RowRequest`, `RemoveRequest` | `Home`, `Profile` and `Spec`, `Row` or `ID`; `ConnectWait` and `Wait`, the bounds of ADR-062 decisions 9 and 10 |
    | `StartRequest`, from S2b | `Caller`, `Home` and `ID`, the plugin id (decision 46) |
    | `Started`, from S2b | `ID`; `Outcome`, `started`, `restarted` or `running`; `Image`, the image reference by digest that the running container has; `Target`, `compose` or `systemd` (decision 48); `Kernel`, `attached`, `already-attached` or `none`, with the name of the kernel container; and `Change`, whose `Written` and `Notes` hold what the write phase wrote (decision 46) |
    | `TrustRequest` | `Home`, `KeyFile`, `IDs`, `Runtimes`, `Signed`, `Distribution` (ADR-020 decision 5) |
    | `KeyRequest`, `SignDistRequest`, `UseRequest` | `Prefix`; `Image`, `Key`; `Home`, `Image` |
    | `BuildRequest` | `launch.BuildRequest` with `Caller` |
    | `Written` | The paths written outside the home |
    | `Change` | `Written`, the home paths written or removed; `Notes`, what the operator is told (a profile copied from the shipped template, an item kept, a snapshot restored); `Outcome` and `Reason`, `not-running` or `restart-required` with its reason, and for the four methods that submit over the socket of ADR-062, `Result`, `Error`, `IDs` and `Last`, its outcome (decision 17); `DistLines`, the `dist.yaml` lines of `rebuild-required` (`08:397`); `Verdict`, the clauses evaluated. From S2b `Unit`, for `Disable` and `Remove`: `stopped`, `not-running`, `left` or `not-stopped`, with the reason of the last; empty where the method stopped no unit (decision 49) |

    | Method | Command (decision 30) | Writes the home under the lock | Gate entry point (ADR-060 decision 17) | Toolbox parts (decision 21) | Source |
    |---|---|---|---|---|---|
    | `Home` | None at S2a; `plugin list` reads it from S6a | No | None | None | `08:373`; decision 18 |
    | `Render` | `profile render` | No | Boot | `Render` | `08:359`; `03:63` |
    | `VerifyProfile` | `profile verify` | No | Boot | `Render` | `08:366` |
    | `InitProfile` | `profile init <p>` | Yes | None | `Shipped` | `08:72` row 30; ADR-060 decision 27 |
    | `SanitizeProfile` | `profile sanitize [<p>]` | Yes | None | None | `08:72` row 30; dsh §3.4; question Q9 |
    | `New` | `plugin new <registry>`, `plugin new connector`; from S2b `plugin new <registry> <id> [--lang go\|python] [--runtime inproc\|remote]` | No; writes the author's directory | None | `Template`; `Release` for a connector | `07:1551`; ADR-060 decision 24; ADR-047 decision 12; decision 50 |
    | `Check` | `plugin check <dir>` | No; with `--write`, the author's directory | `plugin check` step 7; from S2b, for remote code also the remote handshake, inside step 5 (`ADR-063:334-336`) | `ReadManifest`, `Generate`, `Vet`, `Suite`, `Scenario`, `Gate`; from S2b, for remote code `Image` | `07:1565`-`1576`; ADR-060 decision 23; decisions 51 and 53 |
    | `Smoke` | `plugin smoke <dir> --against <release>` | No | `dist build`, run by the builder; boot, of the test-only profile. From S2b, for remote code: `plugin pack` and `plugin install`, on the throwaway home; boot, of the test-only profile; and the remote handshake inside that boot | `Build`; from S2b `Build` for `inproc`, and `Image`, `Unit` and `Boot` for `remote` | `07:1578`; ADR-060 decision 58; decision 55 |
    | `Pack` | `plugin pack` | No; writes the layout | `plugin pack` | `ReadManifest`, `Suite`, `Scenario`, `Gate`; from S2b, for remote code `Image` | `07:1859`; ADR-060 decisions 18 and 49; ADR-063 decision 61 |
    | `Sign`, `Push` | `plugin sign`, `plugin push` | No | None | None | `07:1859`; ADR-020 decision 1; ADR-047 decision 1 |
    | `Inspect` | `plugin inspect <spec>` | No | None | None | `08:373`; ADR-060 decision 58; decision 56 |
    | `Verify` | `plugin verify <spec>` | No | None; from S2b, for remote code the remote handshake, inside the step `suites` | `Build`, `Suite`; from S2b, for remote code `Unit` and `Suite` | ADR-060 decisions 31 and 46; decision 54 |
    | `Gate` | `plugin gate <spec> --against <dist.yaml>` | No | `plugin gate --against` | `Gate` | `08:493` |
    | `Install` | `plugin install <spec> --profile <p>` | Yes | Both `plugin install` rows | `Gate`, `Render` | `08:374`, `:395`-`397`; ADR-047 decisions 5 to 10 and 17 |
    | `Enable` | `plugin enable <row>` | Yes | Boot, on the changed profile | `Render` | `08:375`; ADR-060 decision 47; decision 52 |
    | `Disable` | `plugin disable <row>` | Yes | Boot, on the changed profile | `Render`; from S2b, for a remote row `Unit`, after the lock is released | `08:375`; ADR-060 decision 47; decision 49 |
    | `Remove` | `plugin remove <id> --profile <p>` | Yes | Boot, on the changed profile | `Render`; from S2b, for remote code `Unit`, after the lock is released | ADR-047 decision 10; decision 49 |
    | `Start`, from S2b | `plugin start <id>` | Yes, in its write phase alone: the pin of the id with its key pair, where the pin is absent, and the line of the id in the endpoint table, where the table lacks it (decision 60) | None | `Unit` | `08:1293`; `ADR-063:401-403`; decision 45 |
    | `AddTrust` | Both forms of `trust add` | Yes | None | None | `07:1861`; ADR-020 decisions 5, 6 and 13 |
    | `GenerateKey` | `key generate <prefix>` | No; writes `<prefix>.key` and `<prefix>.pub` | None | None | ADR-020 decisions 4 and 21 |
    | `ShowKey`, from 2026-12-29 | `key show <file>`; the fingerprint that `key generate` and `plugin sign` print | No | None | None | ADR-020 decision 4; ADR-073 decision 17 |
    | `Build` | `dist build` | No | `dist build`, run by the builder | `Build` | `08:402`; ADR-060 decision 22 |
    | `SignDist` | `dist sign` | No | None | None | `07:1868`; ADR-020 decision 1 |
    | `UseDist` | `dist use <image>` | Yes | None | None | `07:1869`; ADR-020 decision 12; ADR-047 decision 13 |

    `Purge` joins at S3 with `durable` (ADR-060 decision 47).

    Note of 2026-11-25: the sketch and the tables above are edited to the definition as
    built. `Build` and `BuildRequest` arrived at its minor 0.3; at 0.4 `Smoke` takes
    `BuildRequest` and returns `launch.Built`, since smoke is a build of the toolbox's
    builder that also boots the test-only profile, so `SmokeRequest` and `SmokeReport`
    do not exist, and `SpecRequest` gains `Against`, `ModCache` and `Mirrors` for
    `plugin verify` of in-process code. `sdk/def/operations/v0` declares the methods in
    another order, with `ctx` first in each, and its `definition.yaml` records each minor.

    Note of 2026-11-27, on the acceptance of the S2b part: the sketch and the two tables
    above gain what decision 46 adds, each marked "from S2b": the method `Start` with
    `StartRequest` and `Started`, `NewRequest.Runtime`, the outcome `not run` of a step
    with `CheckReport.NotRun`, the step `image` and the outcome `not-run` of `plugin
    verify`, `Inspected.Image`, `Change.Unit`, `Home.Remote`, and each row of its method
    table. The error `ErrNotStopped` joins the errors of the definition with them, and
    the refusals of `remote` in `Check`, `Pack` and `Install` end (ADR-063 decision 17).
    All of it arrives with the next minor of the definition and a raised suite revision
    (decision 46); until that minor merges, `sdk/def/operations/v0` holds none of it. A
    line that an addition cites, as `08:1293` or `ADR-063:401-403`, is a line at
    `bbfd839`, the commit that the S2b part cites. Note of 2026-11-28: see decision 77.

17. **Rules every provider keeps.** `08:369` reads, as plugin record §12 does: "Every
    operation is a submission to the reload queue, is audited and emits
    `plugin-manager/changed`. ... The manager cannot disable itself, a required row, the
    last provider of a bound key or another profile." `03:71` has "audited and submitted
    to `reload`" and the first three of the four. Each clause is kept below, or deferred
    with its trigger.
    - **Install.** `Install` runs every clause of its entry point before it writes,
      writes nothing on a denial and answers `rebuild-required` for in-process code with
      no file changed (`08:374`, `:397`; ADR-060 decision 23). It refuses an artifact
      whose group id clashes with a row of the target profile, read from a `Render` with
      the artifact's bundle appended (ADR-047 decision 17). Into the profile `cli` it
      follows question Q8: with (b) it installs in-process code after `dist use` there,
      its rows disabled, and refuses a pack and remote code, since a pack's rows
      contribute no command and `commands` takes no remote contribution (`00:222`); with
      (a) or (c) it refuses, as `08:269` writes.
    - **Enable and Disable.** They write only a departure from the bundle layers into the
      profile layer, with no `--tenant` (`08:375`; ADR-060 decision 47), and only after
      `Render` has admitted the changed profile as boot would (ADR-060 decision 17, boot
      row), so a change that boot would refuse writes nothing. Note of 2026-11-25, as
      built: under the lock they render the changed profile in a view of the home, a
      temporary directory that holds the changed files and links every other entry into
      the home, and rename nothing until that render admits it; the view is removed
      before they return. Until that date they renamed the change first and restored the
      snapshot on a refusal, so a refused layer stood in the home until the restore.
      Note of 2026-11-26 (review round over the whole step): "only a departure" is
      read against a render of the profile with the profile layer and the site layer
      set aside (`RenderRequest.Aside`). Where the bundle layers already give the row
      the value asked for, the item of the row loses its `enabled` field, or goes when
      only its id stays, and where the layer holds none nothing is written or submitted;
      until that date each command set or appended `{id, enabled}` whatever the bundle
      layers gave. With no process on the profile, a changed profile that still renders
      the row otherwise is named as overridden by the site layer, not as a change that
      applies at the start. Suite revision 6 of `operations` holds the drop.
      Note of 2026-12-24 (decided under the owner's delegation of 2026-12-05): where nothing
      is written and a process runs the profile, both commands submit the layers as they
      stand, and answer with the outcome. An operator edits a layer to change a config, or
      to go back to the provider that a bundle enables, and the command of the row answered
      "nothing to write" with exit 0, while the process kept what it ran. A disable of a
      remote row stays out, since a disable that writes nothing also says what becomes of
      its unit, and a refusal of the socket would hide that. On a stopped site both, and
      `Remove`, refuse a change with which the site would not start (ADR-064, its note of
      that date). Options: (a) as above; (b) a command that submits a profile, a fifth on
      the wire of version 1; (c) a note that names what was not submitted. Taken: (a). O18
      of `operations` holds it.
    - **What the manager cannot disable.** `Disable` and `Remove` refuse, and write
      nothing for, a change that disables or removes: a row of `aiops-cli` in the profile
      `cli`, or that bundle itself, since that is the manager, and without the rule one
      command could leave `aiopsctl` unable to run the command that undoes it (dsh's
      manager cannot remove itself, dsh §6); a row of the profile's required set; or the
      last enabled provider in the profile of a provider-bound or consumer-bound key
      (`00:245`). Both are read from the `Rendered` of the changed profile, since
      disabling the last provider of a key that is not required leaves its consumers
      PENDING (`08:471`) and is no refusal of admission. Note of 2026-11-25, as built, a
      departure: `CannotDisable` and `CannotRemove` read the `Rendered` of the current
      profile, in which the row is still enabled, and count the row, or the artifact's
      rows, as gone, which decides each of these clauses as the changed profile would
      with no second render; the render of the changed profile then decides admission.
      An operation changes only the
      profile its request names, which is the reading of "another profile" for a CLI
      that writes any profile of the home; from S6a `plugin-manager` names only the
      profile of its own process, and the ADR of S6a says so (decision 32). An operator
      who wants a refused change edits the file.
    - **A profile the home does not hold.** A write to it first copies the shipped
      template with `InitProfile` and says so (ADR-060 decision 27).
    - **The home** (ADR-047 decision 14). The library refuses to write into a home whose
      owner is not its effective user, creates the home and `run/` with mode 0700 where
      they are missing, and writes each file with mode 0600, replaced by a rename in its
      directory (ADR-047 decision 8); `write.lock` is the one exception (decision 19).
      With `$AIOPS_HOME` unset or empty there is no home: a method that writes the home
      returns an error that matches `ErrUsage` and names the variable, and `Render`
      composes the shipped profiles alone (decision 25). With `$AIOPS_HOME` naming a
      directory that does not exist, a read finds an empty home and the first write
      creates it, as `trust add` does on the clean machine of ADR-060 decision 30, step
      C1; a missing parent directory fails the write.
    - **Order and snapshot.** A method that writes the home takes the lock (decision 19),
      runs the checks that read the home, then writes into `$AIOPS_HOME/snapshot/` a copy
      of every file it will replace or delete and the list of the paths it will create,
      and syncs it. The set covers the profile definition, `plugins.lock` and the profile
      patch (`08:374`), the records under `verified/` and `verified/current`, which are
      restored with `plugins.lock` (ADR-020 decision 10), `trust.yaml`, `image.yaml`, and
      the directories that install creates under `bundles/` and `content/`. It then
      renames: `Install` the directories of ADR-047 decision 10, then the records, then
      `plugins.lock`, then the bundle list; `Remove` the bundle list, then
      `plugins.lock`; `UseDist` the record, then `current`, then `image.yaml`. Last, it
      submits, removes the snapshot and releases the lock. `Remove` deletes the
      directories that no profile names any more only after a submission that kept the
      change, so the snapshot holds no copy of them, and a directory that a failure leaves
      behind is removed by the next install (ADR-047 decision 10). Note of 2026-11-27, on
      the acceptance of the S2b part (decision 49): for a remote row the stop of the unit
      follows the removal of the snapshot and the release of the lock, so no failure of
      the stop restores the pin, and none turns a kept change into a refusal.
    - **Restore.** On a failure, a refused submission or the end of `ctx`, the method
      restores the snapshot, copying each file back and removing each created path. It
      runs the restore under a context detached from `ctx`, bounded to 5 seconds, half
      the drain deadline of ADR-059 decision 30, so that the `cli` row returns inside the
      launcher's drain after a signal (decision 10). When the bound passes, or the process
      dies, the snapshot stays: the next writer, once it holds the lock, restores it
      before it writes and says so, and `Home` reports it. T1 tests of
      `plugins/operations` run an install in a child process that stops after its first
      rename, kill it, and check that the next write first restores the home to its state
      before the install; kill a restore in the middle and check the same; and interrupt
      the install at the same point and check exit 1 with the home restored. Note of
      2026-11-26 (review round over the whole step): the end of `ctx` restores only
      before a request reached the row. After it, the row may have accepted the
      operation and the process may apply it, so the files stay and the outcome is
      `verdict-unknown`, with each id and the last status, as ADR-062 decision 11 has an
      accepted operation whose verdict is unknown keep them. A write marks its snapshot
      before it submits, and the next writer drops a marked snapshot that a killed write
      left, keeps the files and says that the verdict is unknown, instead of restoring
      it; a write whose submission it restores unmarks it first, so a stopped restore
      goes on. A server process does not boot a home that holds `snapshot/paths.json`:
      it exits 1 and names `aiopsctl profile sanitize <profile>`, whose write finishes
      the stopped one first; `aiopsctl` itself boots, since its commands are those
      writers, and `profile render` prints a warning that names the snapshot. Note of
      2026-11-27 (round 2): only where no writer holds `write.lock`; a snapshot under a
      held lock is a live write's, which restores or keeps its files itself, so the
      server boots, as the process that replaces one killed mid-submission must (ADR-062
      decision 10). Note of 2026-12-25: the mark itself says that a submission was refused, or
      that its write was kept, and no restore begins where it cannot (the review notes of
      ADR-068).
    - **Submission** (`08:369`, `:446`; `07:1855`). Every method that writes the home ends
      with the outcome below while it holds the lock. `Install`, `Enable`, `Disable` and
      `Remove` submit the profile they changed over `<home>/run/reload.sock`, the
      transport of ADR-062, within the bounds `ConnectWait` and `Wait` of their requests,
      which the command rows take from `--connect-wait` and `--wait` (ADR-062 decisions 9
      and 10). They return the outcome of ADR-062 decision 11, whose table decides the
      files and the exit: `Change.Result`, the final result as the wire carries it; or,
      without one, `Change.Error`, the error line before an id, `Change.Outcome`, or each
      operation id and the last status (ADR-062 decision 16). `Disable` refuses the
      transport's own rows (ADR-062 decision 12). Until S6a version 1 of the wire carries
      those four commands only (ADR-062 decisions 6 and 15), so `InitProfile`,
      `SanitizeProfile` and `AddTrust` submit nothing and answer by `run/status.json`
      alone, for the profile they changed or, for `AddTrust`, the profile that the file
      names, since every composition reads `trust.yaml`. `UseDist` answers
      `restart-required` with the reason `image`, since a new image is a new process
      (`07:1869`). The other methods write no home and submit nothing. Every
      `restart-required` carries its reason, as dsh's does (dsh §4.4).

      | Case | `Change` | Files | Exit (decision 10) |
      |---|---|---|---|
      | Any of them but `UseDist`: no `run/status.json` of the home names a running process of that profile (ADR-062 decision 9) | `Outcome` `not-running`: the change applies at the next start | Kept | 0 |
      | `Install`, `Enable`, `Disable` or `Remove`: a final result `passed` that shows the change | `Result` | Kept | 0, with the generation and the digest |
      | The same: a final result `passed` that does not show the change | `Result` | Kept | 1, naming the row and the later layer that overrides the change |
      | The same: a final result `rejected`, `rolled back` or `rollback failed`, or `abandoned` with `state-unknown` | `Result` | Restored | 1, with the result; with `state-unknown`, the restart text |
      | The same: an error line before an id exists, `peer`, `busy`, `request` or `version`, or a refusal of `Submit` | `Error` | Restored | 1, with the text; with `state-unknown`, the restart text |
      | The same: no final result on the second submission either | `IDs` and `Last` | Restored after `abandoned` without `state-unknown`; kept otherwise | 1, with each id and the last status |
      | The same: `--wait` elapsed, or the connection was lost beyond the connect window, after the operation was accepted | `IDs` and `Last` | Kept | 1, with the id and the last status |
      | The same: a process runs the profile and nothing answers within `--connect-wait` (ADR-062 decision 9) | `Outcome` `restart-required` | Kept | 1, `restart-required: <socket> did not answer` |
      | `InitProfile`, `SanitizeProfile` or `AddTrust` while a process runs the profile | `Outcome` `restart-required`, reason `not-submitted`: the process reads the change at its next start | Kept | 0 |
      | `UseDist` | `Outcome` `restart-required`, reason `image` | Kept | 0 |

    - **Audit.** "Is audited" waits for `audit-chain` (S5, `08:698`), which no profile of
      S2a composes. The step that builds it says how an operation of `aiopsctl` is
      audited, through the submission that the running process audits or otherwise; until
      then no operation is audited, as ADR-060 decision 29 defers the audit of each
      generation (decision 32).
      Note of 2026-12-24: the process audits what reaches it, with the user of the peer (ADR-066
      decision 17). A command that finds no process writes the files of the home and leaves no
      record: the user who runs it owns them, and the next start records the generation.
    - **`plugin-manager/changed`.** The hook belongs with `pluginManager`, which lands
      with its first consumer at S6a (`00:206`). From S6a the operations library emits it
      after every completed operation in the process that runs it, as dsh's manager does
      (dsh §4.4), and the ADR of S6a names the definition that owns it (decision 32).
    - **trust add.** `AddTrust` takes both forms of ADR-020 decision 5. It refuses a
      pattern that is neither an exact id nor `<owner>/*`, the owners `aiops` and
      `contrib`, and the runtime `wasm` (ADR-020 decision 6), and with `--distribution`
      it writes `key: release` first when it creates the field `distributions`, so adding
      a site key never drops the default root (ADR-020 decision 13).
    - **Secrets.** Registry credentials come from the Docker-format `config.json` that
      `$DOCKER_CONFIG`, or `.docker/` under `$HOME`, names in the invocation's
      environment, read through the OCI client (ADR-047 decision 4). The password of an
      encrypted key comes from `AIOPS_KEY_PASSWORD`, which may be empty as cosign allows
      (ADR-020 decision 4); with the variable unset, `key generate`, `plugin sign` and
      `dist sign` return an error that matches `ErrUsage` and names it. Neither is written
      into the home, and neither reaches a server process (`00:183`, `:412`): the library
      reads the environment only through `Caller.Env`, which `aiops` never fills (decision
      13). Where `plugin-manager` takes its credentials from S6a is question Q6.

18. **Fake and suite.** Neither may import the YAML library, which is never in `sdk/`
    (ADR-060 decision 41), nor any upstream module (`07:522`, U3; ADR-054 decision 17),
    and the SDK module requires `sdk/kernel` and pgx only (`00:262`; ADR-060 decision 4).
    - The fake, `sdk/def/operations/v0/fake`, is an in-memory engine (`07:496`): it holds
      a home in memory, the content that `Home` reports, and writes no file. It takes
      from its config what it cannot compute without the plugin's libraries: each
      signature verdict, each gate verdict, the `Rendered` of each profile, the id,
      digest, runtimes and bundle rows that a spec names, and the outcome of each
      submission. On that model it keeps the rules of decisions 17 and 19 that do not
      concern files: the refusals, the copy of a shipped profile, the forms and
      refusals of `trust add`, the restore on a failure, the outcomes of a submission
      and a lock with its wait. It records its calls and reports nothing from
      `Inventory()`, since the definition takes no registration (ADR-060 decision 12). A
      command row mounts alone with it (`03:81`).
    - The suite, `sdk/def/operations/v0/conformance`, runs on `conformance.Run(t, Mount)`
      against the plugin and the fake. Its cases set up and observe a home only through
      the methods of the definition and their result types, `Home` above all, so they
      read no file. One table configures both subjects: the fake through its config, and
      the plugin through the launch fake's toolbox (decision 21), a fixture artifact in
      an OCI layout (ADR-047 decision 1) and a temporary home. It has a case for each
      rule of decisions 17 and 19 that the methods can show: a denial writes nothing;
      `rebuild-required` changes nothing; a group clash is refused; each refusal of what
      the manager cannot disable; the copy of a shipped profile; each form and refusal
      of `trust add`; each outcome of a submission, with the files kept or restored; a
      write after an interrupted one restores first; a second writer waits and fails
      after its bound; and `ErrInactive` after release (`07:512`, `:520`). The fake
      passes it. Note of 2026-11-26, as built: suite revision 5 of `operations` adds
      O26, the outcomes of a submission with no final result, each set by `Setup.Socket`:
      `refused` restores the files, and `no-final-result`, `verdict-unknown` and
      `restart-required` with the reason `no-answer` keep them, each with
      `ErrSubmission` naming its outcome; and `trust add` while a process runs the
      profile answers `restart-required` with the reason `not-submitted`. The mount of
      the operations row scripts its socket so, and the fake takes `Socket` in its
      config. No cap was raised. Note on the owner's answer of 2026-11-26 (item 6 of
      the S2a report's open questions), as built: suite revision 7 of `operations` adds
      O27, the group clash with an artifact of another owner: with `acme/connector-x`
      installed into `dev`, `plugin install` of `beta/connector-x` is refused naming
      `acme/connector-x`, and writes nothing (ADR-047 decision 17). The mount of the
      operations row reads the id of a plugin directory from its `plugin.yaml`, and the
      fake packs under that id and names the artifact the profile holds; the signed
      manifests and the golden dumps that print their digest are regenerated.
    - The cases that need the files are T1 tests of `plugins/operations`, which may
      import the YAML library (ADR-060 decision 41): the rename order, the content of
      the snapshot and the restore after a kill (decision 17), the modes and the owner
      of decision 17, and the record in `write.lock` (decision 19). Note of 2026-11-26,
      as built: `TestAnInstallKilledOrInterruptedKeepsItsFiles` of `cmd/aiopsctl` runs an
      install in a process of its own, the test binary as the `aiopsctl` of the test
      distribution, against a process that runs `dev` and whose socket takes the request
      and answers nothing, so the install stops after its renames, with its request
      taken: killed, it leaves its snapshot and the next writer keeps the files, drops
      the snapshot and says that the verdict is unknown; interrupted, it keeps them
      itself and exits 1 with `verdict-unknown` (decision 31; the note of 2026-11-26 to
      decision 17, until which the case was `TestAnInstallKilledOrInterruptedIsRestored`
      and wanted the home restored). A stop after the first rename alone stays the
      generic write of `TestKilledWriteIsRestoredByTheNextWriter`, since the built binary
      has no hook to stop there. Note of 2026-11-26, the owner's word: the owner accepted
      on 2026-11-26 that departure, the stop after the first rename alone held by the
      generic write test only (open question 8 of the S2a report).

### The profile write lock

19. **One lock per home** (question Q5 (a)): the file `$AIOPS_HOME/write.lock`. The
    operations plugin holds it for the whole of each method that writes the home
    (decision 16): from before the checks that read the home, through the renames and
    the submission, to the removal or the restore of the snapshot (`08:374`; decision 17).
    Note of 2026-11-27, on the acceptance of the S2b part (decision 46): `Start` writes
    the home and holds the lock for its write phase alone, from before the checks that
    read the home, through the snapshot and the renames, to the removal of the snapshot.
    It releases the lock before the container runtime pulls or starts anything, since a
    pull of an image has no bound. `Disable` and `Remove` stop a unit after they release
    the lock (decision 49). Note of 2026-11-28: for `RenewKernel`, see decision 77.
    - It is the operating system's exclusive advisory lock on that open file, `flock(2)`
      on Linux and macOS through the standard library's `syscall` package, so the system
      releases it when the holder exits and a crash leaves no stale lock. A holder holds
      it only through bounded steps, the submission included (decision 17), so it has no
      idle timeout. dsh's lock has a wait of 120 s and an idle timeout of 600 s (dsh
      §4.2), which the record gives no reason for; row 34 of the dsh checklist records
      the adaptation (Edits on acceptance). What is lost: a waiter cannot break the lock
      of a live holder that hangs.
    - `write.lock` is created once, with mode 0600, and is never renamed or deleted:
      `flock(2)` binds to one inode, and a renamed file would let a second writer lock
      the new inode while the first holds the old one. It is the one exception to the
      rename rule of ADR-047 decision 14. The holder writes its record, its process id
      and its command, in place through the locked descriptor, truncating first.
    - A second writer waits up to 120 seconds, dsh's lock wait (dsh §4.2), then fails
      with exit 1, naming the holder from that record. It reads the record without the
      lock and treats a short or empty read as an unknown holder.
    - Readers take no lock: boot, `Render` and `Inspect` read files that are each
      replaced whole by a rename, so each file is read old or new and never torn. A read
      of several files can still pair states:
      - `Install` writes every file that the new bundle list names before the list, so a
        reader that reads the list first composes the old or the new profile. A reader
        that reads `plugins.lock` before the list can pair the new list with the old
        lock, and boot then detaches the artifact's rows by check 5 (ADR-047 decision
        18); those rows were disabled anyway.
      - `Remove` deletes the directories only after the submission, so a running process
        has recomposed without the id before its files go. A boot that read the old
        bundle list while a remove deletes them stops, as `08:465` has for a missing
        bundle file, and a live recomposition in that window is rejected whole and keeps
        the running tree; the next boot or generation composes the new state.

      Readers take no shared lock, because a writer holds the lock through its
      submission while the process that judges the submission reads the home (`03:84`).
    - `write.lock` and `snapshot/` join the home contract of ADR-047 decision 13:
      written by `aiopsctl`, and mounted read-only into a `kernel` that runs as a
      container, which takes no lock and reads neither at S2a. From S6a `plugin-manager`
      writes the home from inside the kernel (ADR-047 decision 13), and the ADR of S6a
      says how that process takes this lock.

### How command rows reach the operations library, the builder and the gate

20. **One path.** A command row consumes `commands` and `operations` and no launch key.
    It parses nothing itself (decision 8), calls one method of `operations`, and prints
    the result. The operations plugin reaches the code that is not a plugin through
    `profileContext` (question Q1 (a)), as `reload` reaches compose, admit and plan
    (ADR-059 decisions 7 and 35; `03:84`) and as `08:493` has `plugin-manager` call the
    gate. The consumer bindings of the release manifest gain:

    ```yaml
    consumers:
      appExit: [aiops/restart-policy, aiops/cli]
      profileContext: [aiops/loader, aiops/reload, aiops/readiness, aiops/operations]
      operations: [aiops/command-profile, aiops/command-plugin, aiops/command-dist,
                   aiops/command-trust, aiops/command-key]
    ```

21. **The toolbox** is what `ProfileContext.Toolbox()` returns, an interface of launch
    0.2. The launch package holds every type the toolbox takes and returns, so `boot`
    implements and hands on the parts without importing anything beyond its three
    definitions (`08:1256`), and the operations plugin uses them without importing
    `boot` (`08:1257`).

    ```go
    // sdk/def/launch/v0, minor 0.2.
    type Toolbox interface {
        // Implemented by boot.
        Render(ctx context.Context, r RenderRequest) (Rendered, error)
        Gate(ctx context.Context, r GateRequest) (Verdict, error)
        ReadManifest(ctx context.Context, r ManifestRequest) (ManifestSummary, []Diagnostic, error)
        Shipped(ctx context.Context) (map[string][]byte, error)
        Release(ctx context.Context, against string) (Release, error)
        Tools // implemented by cmd/aiopsctl and handed to boot
    }

    // Tools are the parts that only aiopsctl links. In aiops each returns an error
    // that matches ErrNotCarried.
    type Tools interface {
        Build(ctx context.Context, r BuildRequest) (Built, error)
        Generate(ctx context.Context, r GenerateRequest) ([]Diagnostic, error)
        Vet(ctx context.Context, dir string) ([]Diagnostic, error)
        Suite(ctx context.Context, r SuiteRequest) (SuiteReport, error)
        Template(ctx context.Context, r TemplateRequest) (map[string][]byte, error)
        Scenario(ctx context.Context, r ScenarioRequest) (ScenarioReport, error)
        Module(ctx context.Context, r ModuleRequest) (Module, error)
    }
    ```

    | Type | Fields |
    |---|---|
    | `Diagnostic` | `Check` (a gate check, a step of `plugin check` or an obligation id), `File`, `Line`, `Text`, `Warning` |
    | `Clause`, `Verdict` | `Check` (1 to 10), `Clause`, `Outcome` (`pass`, `deny` or `not-evaluated`) and `Reason`; `Entry`, the entry point of ADR-060 decision 17, its `Clauses`, and `RebuildRequired` |
    | `RenderRequest` | `Home`, `Profile`, `Bundles`, `Patches`, `Roles`, `Server` and `Dumps`, the flags of `profile render` (decision 27); `Append`, the bundle of an artifact appended as install would append it (ADR-047 decision 17) |
    | `Rendered` | `Composition`, `Admission` and `Required`, the types of launch 0.1; `Keys`, each key with its class and the enabled rows that provide it; `Departures` from the release bindings (`08:366`); `Dumps` by flag; `Diagnostics`; `Distribution`, the digest of the manifest it admitted with (decision 26) |
    | `GateRequest` | `Entry`; the artifact's `Manifest`, `Bundle` and `Attestation` bytes and its `Digest`; `Signer`, the key id that the caller verified, `unsigned`, or empty where the entry point verifies none; `Home` and `Profile` for install; `Against`, the bytes of a published signed manifest; `Module`, what `module.json` of in-process code records at install, which the record that boot judges holds (note of 2026-11-27, review round over the whole step, round 2: without it checks 5 and 10 passed at install what they deny at the next boot) |
    | `ManifestRequest`, `ManifestSummary` | `Dir`, `Against`; `ID`, `Version`, `Runtimes`, `Provides`, `Registers` and `Definitions` (`requires.definitions`) |
    | `Release` | `Digest`; `Manifest`, the signed bytes; per instantiable plugin its id and the first entry of its `configSchema` examples (ADR-047 decision 12) |
    | `BuildRequest`, `Built` | `DistYAML`, `ModCache`, `Mirrors`, `AllowBump`, `Builder` (`image` or `local`), and for smoke and verify the plugin directory, or the module path, version and sum, with `Against`; the image, the signed manifest's bytes, the site's `aiopsctl`, the verdict, and for smoke each row's state and what it waits for |
    | `GenerateRequest` | `Dir`, `Write` |
    | `SuiteRequest`, `SuiteReport` | `Dir`, the definitions with their versions, the halves and the fixtures directory; per definition its suite revision, the halves that ran and each failed obligation by id. From S2b `SuiteRequest` also holds the runtime that a suite runs in (decision 47) |
    | `TemplateRequest` | `Registry`, `ID`, `Lang`, `Contrib`; from S2b `Runtime` (decision 50) |
    | `ScenarioRequest`, `ScenarioReport` | `Dir`, `Name`; the scenario's name and version, the halves that ran and each failure (ADR-060 decision 49) |
| `ModuleRequest`, `Module` | `Dir`, the root of the module of in-process code, and `Version`, the version it is packed at; its `Path`, `Version` and h1 `Sum`, and `Deps`, the rest of its build list as `go list -m -json all` reads it with the author's toolchain |

    `launch` gains no type of the manifest schema. `ManifestSummary` holds six fields
    copied from boot's own reading, so the reader stays boot's and there is no second
    copy (ADR-048 decision 15). A test of `boot` holds the summary of every manifest of
    the repository equal to the same fields of `plugingen`'s output, beside the test of
    ADR-060 decision 14 that holds boot's reading equal to `plugingen`'s.

    | Part | What it does | Implemented by | Called by (decision 16) | Source |
    |---|---|---|---|---|
    | `Render` | Composes a named profile from a home, bundles and patch files, admits it with this binary's module table and the manifest that boot trusts, and returns the dumps asked for, the diagnostics and the verdict. Given a home, it first applies decision 26 | `boot` | `Render`, `VerifyProfile`, `Install`, `Enable`, `Disable`, `Remove` | `08:359`, `:366`; ADR-060 decision 17 |
    | `Gate` | Evaluates the clauses of one entry point of ADR-060 decision 17 on an artifact's manifest, bundle, attestation and digest and the signer verified in the same call, against a profile of a home or a published signed manifest. Each clause passes, is denied with its reason, or is not evaluated with its reason. Given a home, it first applies decision 26 | `boot` | `Check`, `Pack`, `Gate`, `Install` | `08:493`; ADR-060 decision 17 |
    | `ReadManifest` | Boot's reader in strict mode, with the lints of step 1 on data that `cmd/aiopsctl` hands in: the SPDX list data, the marks of `00` §8.1 and the forms of T7. The mark and T7 data name upstreams, which `boot`'s word list forbids there (ADR-060 decision 45; `07:1507`, U1), so `boot` holds none of it. For a plugin with `fixtures/commands/paths.json`, the mark lint runs on each word of each path (decision 5) | `boot`, with that data | `Check`, `Pack` | `07:1569`; ADR-048 decisions 15 and 19; `08:1358`, `:1364` |
    | `Shipped` | The bundles and profiles that the binary embeds, by path | `boot`, from what `dist` hands it | `InitProfile` | ADR-060 decision 27 |
    | `Release` | The signed manifest that the binary embeds, or the one that `--against` names, with its instantiable plugins | `boot` | `New` | ADR-060 decisions 17 and 24; ADR-047 decision 12 |
    | `Build` | The builder, on the image path or the local path (ADR-044 decision 1); for smoke it also boots the test-only profile and reads its row states | `cmd/aiopsctl` | `Build`, `Smoke`, `Verify` | ADR-060 decision 22; ADR-044 |
    | `Generate` | `plugingen`; from S2b, for a Python plugin, it runs `aiops-sdk manifest` (decision 51) | `cmd/aiopsctl` | `Check` | ADR-060 decision 11; decision 47 |
    | `Vet` | The import analyzer and plugin vet | `cmd/aiopsctl` | `Check` | ADR-060 decision 23 |
    | `Suite` | Runs a suite: an embedded test binary, or a module compiled with the toolchain. From S2b, for the runtime `remote`, it starts the subject and runs the embedded binary that drives a remote process: in `plugin check` the `entrypoint` of the manifest, as a local process, and in `plugin verify` the container of decision 65 | `cmd/aiopsctl` | `Check`, `Pack`, `Verify` | ADR-060 decision 46; decision 47 |
    | `Template` | The templates | `cmd/aiopsctl` | `New` | ADR-060 decision 24 |
    | `Scenario` | Runs a named, versioned scenario, the echo scenario at S2a, on a pack's rows replayed from its fixtures | `cmd/aiopsctl` | `Check`, as step 8; `Pack`, for the attestation | ADR-060 decision 49; `07:1576` |
    | `Unit`, from S2b | For a home and a plugin id, one of four actions on the unit that install rendered: `state`, `pull`, `start` and `stop`, as decision 47 lists them | `cmd/aiopsctl` | `Start`, `Disable`, `Remove`, `Verify`, `Smoke` | Decisions 45 and 47 to 49 |
    | `Image`, from S2b | Builds the plugin image of a plugin directory from its build file on the container runtime and returns it as an OCI layout with the digest of its manifest; for a Go plugin it compiles the binary first (decision 51) | `cmd/aiopsctl` | `Pack`; `Check`, in step 7; `Smoke` | ADR-063 decision 61; decision 47 |
    | `Boot`, from S2b | Pulls the image of a release by digest, boots a profile of a home on it in the container form of ADR-047 decision 15, with no network, reads each row's state and what it waits for from `run/status.json`, and stops and removes the container | `cmd/aiopsctl` | `Smoke` | Decisions 47 and 55 |
| `Module` | Reads the module of in-process code for the module layer and the SBOM of `plugin pack`: the h1 sum of its module zip and its build list | `cmd/aiopsctl` | `Pack` | ADR-047 decision 1 |

    Note of 2026-11-25: the sketch and the two tables are edited to launch 0.2 as built,
    whose `Tools` has a seventh method, `Module`, which `plugin pack` of in-process code
    calls for the module layer and the SBOM (ADR-047 decision 1); in `aiops` it answers
    `ErrNotCarried` as the other six do.

    Note of 2026-11-27, on the acceptance of the S2b part (decision 47): the two tables
    above gain the parts `Unit`, `Image` and `Boot`, the form of `Suite` for the runtime
    `remote`, the form of `Generate` for a Python plugin, the field
    `TemplateRequest.Runtime` and the runtime of `SuiteRequest`, each marked "from S2b".
    The same minor of `launch` adds the error `ErrNoRuntime`, which a part that needs the
    container runtime returns where the host has none or none that answers, and `Unit`
    also where the host has no Compose. The sketch above stays launch 0.2 as built: the
    three new methods of `Tools` take their signatures with the minor that adds them, and
    in `aiops` each answers `ErrNotCarried` as the other parts do.

    `cmd/aiopsctl` passes one value of `Tools` to `boot` in its run options, and `boot`
    hands it on without importing what implements it (`08:1256`). In `aiops` it is
    absent and each of its methods answers `ErrNotCarried`, so no server binary links
    the builder or what it links (ADR-044, Consequences), and `plugin-manager` at S6a,
    which builds nothing, needs none of them.

    **The builder image and smoke.** On the image path, the host's `aiopsctl` runs the
    image's `aiopsctl`, its entry point (ADR-044 decisions 1 and 4), with the same
    command and arguments and `--builder local`. That run is a command row like any
    other (ADR-060 decision 53): the container has no `$AIOPS_HOME`, so the inner
    `aiopsctl` boots the shipped `cli` profile with no home (decision 25), with the
    inputs that the command names (`dist.yaml`, the module cache, the plugin directory)
    bound read-only and its output directory bound read-write. `dist build`, `plugin
    smoke` and `plugin verify` write no home, so they need none. For smoke, `Build` then
    starts the throwaway image with the test-only profile on a throwaway home, and reads
    each row's state and what it waits for from `run/status.json`, which gains the field
    `rows`, written at settle and at every committed generation. At `a3c85ae` the file
    holds no row state (ADR-059 decision 31) and `plugin-inventory` is S6a (`08:373`), so
    without the field smoke could not apply its rule (ADR-060 decision 58, reading 1).
    The field is additive, and `aiops` writes it too.

22. **One reader.** `ReadManifest` is boot's reader, the one that `plugingen` already
    reads with (`internal/plugingen/plugingen.go`). `plugin check` and the gate therefore
    share one reader, and there is no second copy (ADR-048 decision 15).

23. **Where `plugingen` runs.** `aiopsctl plugin check --write` is the row
    `command-plugin` calling `operations.Check` with `write` set, which calls
    `Toolbox().Generate`. `internal/plugingen` then writes the generated half of
    `plugin.yaml` and the two generated tests, and for a pack derives
    `requires.definitions` from the registries its rows feed (`07:42`, `:1570`; ADR-060
    decisions 9 and 11). Without `--write`, step 2 compares the committed half with that
    output. A Go plugin needs a Go toolchain for it, as the check does (`07:1531`); a pack
    does not. In this repository `tools/plugingen` runs the same package for the parity
    check of CI (`tools/plugingen/main.go` at `502a355`), and `make check` runs the built
    `aiopsctl` (ADR-060 decisions 11 and 32). Note of 2026-11-25: `make plugin-check`,
    the last step of `make check`, runs the built `aiopsctl`'s `plugin check` on every
    plugin under `plugins/` and `examples/` (ADR-060 decision 32, standing rule 2).

### `aiopsctl` as the launcher of the `cli` profile

24. **One module table.** `cmd/aiopsctl` links the module table that the builder
    generates into `dist/` and that `cmd/aiops` links (`07:1346`; ADR-060 decision 20).
    It holds `cli`, `operations` and the command rows, as `08:359` and ADR-020 decision
    29 and its Consequences state, so the server image links them too. "The module table
    of the `cli` profile" in ADR-060 decision 53 is this table. Beside it, `cmd/aiopsctl`
    links the parts of decision 21 that `boot` does not implement, and `cmd/aiops` does
    not.

25. **What its `main` does.** It loads the module table, the signed manifest, the limits
    and the shipped files as `cmd/aiops` does, and runs `boot` with:
    - the profile `cli` and the role `all`, with the server rule off: the `cli` profile
      is not a server profile and its rows state no roles (`boot/run.go` sets the rule
      for every run at `a3c85ae`);
    - the home from `$AIOPS_HOME`, passed as the flag `home` that `cmdline` serves
      (`internal/serve/serve.go` does the same for `aiops`). With `$AIOPS_HOME` unset or
      empty there is no home: it composes the shipped `cli` profile alone, and a command
      that needs a home is a usage error (decision 17);
    - every argument as argv, the three streams, the working directory and the
      environment for `cmdline` (decision 13), and the `Tools` of decision 21;
    - `Command` (decision 13);
    - nothing that the launcher writes on stdout, a kernel log handler at the warning
      level on stderr, and no status file, since `run/status.json` is the server's
      readiness channel (ADR-059 decision 31).

    It parses no flag of its own, and it maps the launcher's code by decision 10. When
    the boot of the `cli` profile stops on a layer file of the home that is malformed or
    empty (`08:465`), the recovery is question Q9.

26. **Its own boot, and the distribution the server runs.**
    - Its own boot passes the gate as every profile does (ADR-060 decision 17, boot
      row). Its first-party rows pass checks 5 and 10 on the release's built-in record
      (ADR-060 decision 50; ADR-020 decision 13), and a site that removed that root runs
      the `aiopsctl` that `dist build` wrote (ADR-020 decision 29). A denied command row
      is detached as disabled (`08:467`) and its commands answer by decision 10; a
      denied `cli`, which is required, stops the boot with exit 1.
    - The distribution that the server of a home runs is the one that
      `verified/current` names, or the release's where none is current (ADR-020
      decisions 12 and 13). A release `aiopsctl` keeps booting on its built-in record
      after `dist use` of a site image (ADR-020 decision 30, reading 5), but its module
      table lacks the site's in-process modules, so what it composes is not "exactly
      what the server would compose" (`08:359`), and ADR-060 decision 17 evaluates an
      install after `dist use` "with the module table of the recorded distribution".
      So the toolbox's `Render` and `Gate`, given a home, compare the digest of the
      manifest that this binary embeds with that distribution's. When the two differ,
      they refuse with exit 1, naming both digests and the site's `aiopsctl` that `dist
      build` wrote, which boots on `current` (ADR-020 decision 29); `profile render`,
      `profile verify`, `plugin install`, `enable`, `disable` and `remove` then write
      nothing. A command that composes nothing of the home, such as `inspect`, `gate
      --against`, `check`, `trust add` or `dist use`, still runs. A test runs the
      release `aiopsctl` on a home after `dist use` of a site image and checks each
      refusal, then runs the site's `aiopsctl` on the same home and checks that each
      command runs.

27. **`profile render` is a command row.** It is a command of `command-profile` that
    calls `operations.Render`, so it composes with the same `boot` code and this binary's
    module table, and a dump is what the server would compose (`08:359`). Its flags stay
    those of S1 except `--dist`, whose files S2a removes (ADR-060 decision 14;
    `cmd/aiopsctl/run.go`). The goldens of the shipped profiles, `cli` among them, run on
    `cmd/aiopsctl` (`08:367`). The goldens of the test distribution move from
    `cmd/aiopsctl/testdata/test-dist/` to `test/dist/cmd/aiopsctl-test`, the `cli` profile
    over the test distribution's module table and the counterpart of `aiops-test`
    (`cmd/aiops/main.go`). It is signed as ADR-060 decision 28 states and kept out of
    `cmd/aiopsctl` by its link guard, and the commit that moves the goldens regenerates
    and reviews them. Amended by decision 42: `aiopsctl` keeps `--dist`, and the goldens
    of the test distribution stay in `cmd/aiopsctl` and compose through it.

28. **No command code in a `main`.** The import analyzer fails when a package under
    `cmd/` imports `sdk/def/commands` or `sdk/def/operations`, as dsh refuses an entry
    point that bypasses its launcher (dsh §7).

### The `aiops-cli` bundle, the `cli` profile and the command rows

29. **Shipped files** (ADR-060 decision 27). `bundles/aiops-cli/bundle.yaml` inserts
    `cli`, marked required, `operations` and the five command rows of decision 30, none
    of which states roles. `profiles/cli/profile.yaml` lists `aiops-core`, then
    `aiops-cli` (`00:515`; `08:253`). Both are embedded through `dist`, and a file of the
    home wins over a shipped one (`internal/serve/serve.go`). No other shipped profile
    lists `aiops-cli` (`08:253`).

30. **One command row per command group** (question Q4 (a)), named `command-<group>` by
    the rule `<contribution noun>-<impl>` (`00:657`). Each is a plugin under `plugins/`
    that injects `commands` and `operations`, lists `commands` in `Spec.Registers`
    (ADR-048 decision 21), and stays under the cap of 1,500 lines of ADR-060 decision 35.

    | Row | Commands at S2a | Source |
    |---|---|---|
    | `command-profile` | `profile render`, `profile verify`, `profile init <p>`, and with question Q9 (a) `profile sanitize [<p>]` | `00:137`; `08:72` row 30, `:366`; ADR-060 decision 27; dsh §3.4 |
    | `command-plugin` | `plugin new`, `check`, `smoke`, `pack`, `sign`, `push`, `inspect`, `verify`, `gate --against`, `install`, `enable`, `disable`, `remove`; from S2b `start`; from 2026-11-28 `renew-kernel` (decision 77, which also holds the rows of the CLI spec that change) | `00:137`; `07:1565`, `:1578`; `08:373`-`375`; ADR-060 decisions 23 and 47; decision 45 |
    | `command-trust` | `trust add` | `07:1861`; ADR-020 decision 6 |
    | `command-dist` | `dist build`, `dist sign`, `dist use` | `08:402`; `07:1852`, `:1869` |
    | `command-key` | `key generate <prefix>`, which writes `<prefix>.key` and `<prefix>.pub` in the format of ADR-020 decision 4 | ADR-020 decision 21, which leaves the name to the CLI spec (`00:137`) |

    `plugin purge` joins `command-plugin` at S3 (ADR-060 decision 47). A later command
    joins the row of its group, or a row of the plugin that owns it, as `slack manifest`
    is a contribution of the Slack plugin (`06:312`), placed as question Q8 decides.
    Note of 2026-12-22: `plugin purge` has its form in the addition of that date.
    Note of 2026-12-24: the row `command-audit` has `audit export` and `audit verify`, and
    `plugin install`, `enable`, `disable`, `remove` and `profile render` take `--accept-loss`
    (ADR-066 decision 17). It injects `commands` alone.

    **The CLI spec.** `00:137` leaves exact names to "the CLI spec", as do ADR-020
    decision 21 and `09:840` (A4). The CLI spec is the help of `aiopsctl`: `aiopsctl help
    <path>` prints each command's synopsis and flags from its `Spec` (decision 2), and a
    golden file of that output per command, under `testdata/help/` of the command row,
    holds it in review, so a change to a name or a flag is a change of that file. Its
    first content is the table below; a flag that the documents write keeps its name.

    | Command | Synopsis | Source |
    |---|---|---|
    | `help` | `help [<word>...]`; `--help` or `-h` after any words | Decision 9 |
    | `profile render` | `profile render --profile <p> [--home <dir>] [--bundles <dir>] [--dist <dir>] [--patch <file>]... [--role <role>]... [--server] [--dump] [--dump-hooks] [--dump-config-schema]` | `08:359`-`364`; `cmd/aiopsctl/run.go` at S1, with `--dist` (decision 42) |
    | `profile verify` | `profile verify` | `08:366` |
    | `profile init` | `profile init <p>` | `08:72` row 30; ADR-060 decision 27 |
    | `profile sanitize` | `profile sanitize [<p>]` | `08:72` row 30; dsh §3.4; question Q9 |
    | `plugin new` | `plugin new <registry> <id> --lang go [--contrib]`, and from S2b `plugin new <registry> <id> [--lang go\|python] [--runtime inproc\|remote] [--contrib]`; `plugin new connector <id> [--contrib] [--against <dist.yaml>] [--plugin <id>]...` | `07:1528`, `:1551`; ADR-047 decision 12; ADR-060 decision 24. `--lang python` arrives at S2b (`07:1551`). Note of 2026-11-27: from S2b the Go form also takes `--runtime remote`, with `inproc` the default (ADR-063 decision 60). Note of 2026-11-27, on the acceptance of the S2b part: `--lang` defaults to `go`, and `--runtime` to `inproc` for Go and to `remote` for Python (decision 50) |
    | `plugin check` | `plugin check [<dir>] [--write] [--json] [--against <dist.yaml>]`, and from S3 `[--seed <file>]` | `07:1531`, `:1543`, `:1565`; ADR-060 decision 23 |
    | `plugin smoke` | `plugin smoke <dir> --against <release> [--builder image\|local]`; from S2b `plugin smoke <dir> --against <release> [--modcache <dir>] [--mirror <prefix>=<site prefix>]... [--builder image\|local]` | `07:1578`; ADR-044 decision 1; decision 55: `--modcache` is required where the manifest lists `inproc`, and none of the three flags is read for a manifest that lists `remote` alone |
    | `plugin pack` | `plugin pack [<dir>] [--out <dir>]` | `07:1533`; ADR-047 decision 1 |
    | `plugin sign` | `plugin sign --key <file> [--out <dir>]` | `07:1859`; ADR-020 decision 4; ADR-047 decision 1 |
    | `plugin push` | `plugin push <registry> [--out <dir>]` | `07:1859`; ADR-047 decision 1 |
    | `plugin inspect` | `plugin inspect <spec>` | `08:373`; `07:1860` |
    | `plugin verify` | `plugin verify <spec> [--builder image\|local]` | ADR-060 decisions 31 and 46; ADR-044 decision 1 |
    | `plugin gate` | `plugin gate <spec> --against <dist.yaml>` | `08:493` |
    | `plugin install` | `plugin install <spec> [--profile <p>]` | `08:395`-`397` |
    | `plugin enable`, `disable` | `plugin enable <row> [--profile <p>]`; `plugin disable <row> [--profile <p>]` | `08:375`, `:395` |
    | `plugin remove` | `plugin remove <id> [--profile <p>]` | ADR-047 decision 10 |
    | `plugin start`, from S2b | `plugin start <id>` | `08:1293` at `bbfd839`; decision 45 |
    | `trust add` | `trust add <public key file> --ids <pattern>[,...] [--runtimes <runtime>[,...]] [--signed <key or hook>[,...]]`; `trust add <public key file> --distribution` | ADR-020 decision 5 |
    | `key generate` | `key generate <prefix>` | ADR-020 decision 21, which leaves the name to this spec |
    | `key show`, from 2026-12-29 | `key show <file>` | ADR-073 decision 17 |
    | `dist build` | `dist build <dist.yaml> [--modcache <dir>] [--mirror <prefix>=<site prefix>]... [--allow-bump <module>]... [--builder image\|local]` | `08:402`; ADR-044 decisions 1, 7, 9 and 10 |
    | `dist sign` | `dist sign <image> --key <file>` | `07:1868`; ADR-020 decision 12 |
    | `dist use` | `dist use <image>` | `07:1869`; ADR-020 decision 12 |

    `--builder` defaults to `image`, the path of a host with no toolchain (`08:402`), and
    the image's own run passes `local` (decision 21). `--profile` on a command that writes
    a profile defaults to the profile that `run/status.json` of the home names, so the
    written forms `plugin enable <row>` and `plugin install <spec>` (`08:395`-`397`;
    `07:1855`) work against a running process; with no such file it is a usage error,
    and a step of the exit test with no running process passes `--profile`, as step C3
    of ADR-060 decision 30 does.

    Note of 2026-11-27, on the acceptance of the S2b part: the row of `command-plugin`
    gains `plugin start`, its fourteenth command, and the CLI spec gains the row of
    `plugin start` and the S2b forms of `plugin new` and `plugin smoke` (decisions 45, 50
    and 55). The help goldens change with the code that builds each.

    Note of 2026-12-11, group 4, decided under the owner's delegation of
    2026-12-05 (G4-D15). The command that a test wraps to receive a manifest's
    fields as `boot`'s strict reader read them is `plugin check --json`, whose
    report gains the manifest as read at step 1 in `CheckReport.Manifest` of
    `operations` 0.6, the minor after group 3's 0.5, filled by the library from
    `ManifestSummary.Manifest` of launch 0.5 (the note of this date at decision
    47), and the compile of `configSchema` is step 3's outcome. The minor also
    changes the suite case "a language with no template" to `rust` and carries
    the Python refusals and the runtime default of `New`, at suite revision 9.
    The manifest's JSON form names the keys as `plugin.yaml` names them, leaves
    an absent optional field out, sorts the sets and holds `configSchema` as
    parsed. Not chosen: hand-written expected `plugin.yaml` files compared at
    step 2, which give a test no fields as read; and a new command, or a Go test
    of `boot` outside `aiopsctl`.

    Note of 2026-12-11, group 4, lane D4 (G4-D15, G4-D49). The minor is 0.6, with
    `compatibleFrom: "0.1"`, and suite revision 20: group 3's `operations` 0.5 stands
    at 19, and the two cases of this lane join `Run` with the revision it raises
    (ADR-060 decision 10) in the commit whose code makes the row pass them, while the
    case of the Python template joins with T4. `plugin check --json` carries the
    manifest as read at step 1 in `CheckReport.Manifest`, which the library fills from
    `ManifestSummary.Manifest` of `launch` 0.6 (the note of this date at decision 47),
    in the form of G4-D43. `New` takes an empty `--runtime` as the language's —
    `inproc` for `go` and `remote` for `python` — and refuses, before the first write,
    `python` with `inproc`, a Python form of a registry not marked `contrib`, and a
    language outside the two, each with the value and the forms that exist. The suite
    case "a language with no template" moves to `rust`, the Python template case of
    echoers waits for T4, and the help golden of `plugin new` names `go|python`. The
    cases of the minor are `operations.O43` to `O45`, beside `Run` until each passes,
    since a case of `Run` that the row fails takes the suite out of its statement
    (ADR-060 decision 50). Not chosen: extending `operations.O14` in `Run` with the
    report's manifest, whose skip would void the same statement; and a minor number
    of 0.5, which group 3 took.

    Note of 2026-12-12, group 4, lane W4. `launch` is 0.6 and not 0.5: group 3's
    `launch` 0.5 already carried the parts of decision 47, so lane D4's second half
    raised the minor once more, as the note of 2026-12-11 at decision 47 records. The
    manifest as read reaches this report from `ManifestSummary.Manifest` of `launch`
    0.6, and `operations` is 0.6 with it. No decision moves, and the earlier text is
    read with this note.

    Note of 2026-12-23, decided under the owner's delegation of 2026-12-05. `plugin check`
    gains `--seed <file>`, which the fixture of the Python SDK writes (ADR-041, the addition
    of this date under decision 35): one JSON object with the keys `tenant` and `secrets`,
    each optional and no other admitted. It is a usage error, before a suite runs, for a
    manifest that does not list the runtime `remote`, for a file that is not regular and for
    one that others than its owner may read, since it holds secrets. `operations` 0.7 carries
    it as `CheckRequest.Seed`, and `CheckReport.Calls` lists the callbacks that steps 4 and 5
    answered. The library, which alone writes the report, takes the values of the secrets out
    of it. Not chosen: a warning for a file that others read, which leaves the secret there.
    `plugin pack`, `plugin verify` and `plugin smoke` take the same `--seed <file>` under the
    same rules, as `Seed` of their requests in the same minor: each runs the suites of steps
    4 and 5 again, so a remote plugin that reads a secret passed `plugin check` and could not
    be packed. No refusal and no reason of a step holds a value of the secrets. The
    attestation does not name the seed: it says which suites passed, and `plugin verify`,
    whose operator has the artifact alone, takes the seed that its author states. Not chosen:
    the seed inside the artifact, which would publish it, and an attestation taken over from
    `plugin check`, which `plugin pack` could not hold to the directory that it packs. The
    seed of `plugin smoke` serves the suites of its pack alone. The released image that it
    boots answers the callbacks from the stores of a new site, which holds no secret, so
    remote code that reads one in `Apply` does not become ACTIVE there, and the refusal of
    step 6 says so; code that reads it in a call passes. Not chosen: writing the secrets of
    the seed into that site, for which no command exists and the kernel that boots would need
    a way in that a site does not have.

### Tests

31. Beside the suites of decisions 5 and 18, and under the standing rules of ADR-060
    decision 32:
    - T3: CI boots the `cli` profile through the built `aiopsctl`, and `aiopsctl help`
      exits 0 and lists every command of decision 30, which needs every row of
      `aiops-cli` ACTIVE.
    - Exit codes: no argument exits 2; an unknown path exits 2; a command whose row a test
      detaches exits 1 and names the row; a command interrupted by a signal exits 1,
      launcher code 8 under `Command`; a command that returned 2 and then leaked exits
      1; a panicking command exits 1 with its stack; a denial and `rebuild-required` exit
      1 with the reason on stderr and nothing on stdout but what decision 11 allows; each
      outcome of the submission table of decision 17 exits with its code.
    - The lock: of two concurrent writes to one home, the second waits and, with a short
      bound in the test, fails naming the holder; a writer killed while it holds the lock
      leaves a home that the next writer locks at once; `write.lock` keeps its inode
      across writes.
    - The restore of decision 17 after a kill, a killed restore and an interrupt.
    - Each refusal of decision 17: a row of `aiops-cli` in the profile `cli`, a required
      row, the last provider of a bound key, each refused form of `trust add`, and a home
      owned by another user.
    - The distribution rule of decision 26, with a release `aiopsctl` after `dist use` of
      a site image.
    - The goldens of decision 27, with the dump and the hook dump of the `cli` profile,
      and the help goldens of the CLI spec (decision 30).
    - With question Q9 (a), a broken site layer: the first boot stops, the second runs,
      and `profile sanitize` sets the file aside.

### What this ADR does not settle

32. Each item names its trigger.
    - The transport of the submission before `admin-api`, its plugin vet rule, its bound,
      and how it relates to `admin-api`: ADR-062, the ADR of ADR-060 decision 48. The row
      `reload-socket` of `aiops-core` serves `<home>/run/reload.sock` from S2a to S6a, and
      the `aiops-cli` bundle disables it, so the `cli` profile, which `aiopsctl` composes
      with `aiops-core`, serves no socket (ADR-062 decisions 1 and 2). Its version 1
      carries `install`, `enable`, `disable` and `remove`; the other writes of the home
      answer as decision 17 says until S6a, when the commands move to `admin-api` and
      `plugin-manager` (ADR-062 decision 15).
    - Commands of rows outside `aiops-cli`: `slack manifest` (`00:137`; `06:312`) and
      `oncall override` (`06:638`, `:764`) are contributions of rows of server bundles,
      while the `cli` profile lists `aiops-core` and `aiops-cli` only (`08:253`).
      Question Q8 resolves `08:265` and `:269` against `00:137` and `:515`, and the step
      that builds the first of them builds its row by that answer.
    - `aiopsctl agent render` and `agent check` run the `agent-host` or `agent-k8s`
      profile in the same binary (`00:515`, `:516`), at S7 (`00:137`). Decision 25 fixes
      the profile of the process to `cli`; the S7 step adds a toolbox part that composes
      and runs a second profile inside the `aiopsctl` process, an additive minor of
      `launch`, or records another form. Settled 2026-12-23: decisions 89 and 90.
    - `aiopsctl tree --effects` (`07:345`; `08:57` row 15; plugin record §15 row 15)
      prints the effect ledger of a running process. It needs a read of that process.
      The socket of ADR-062 carries only the submissions of four commands until S6a
      (ADR-062 decision 15), so `plugin-inventory` at S6a, whose listing shows effects
      (`08:373`), builds it.
    - `aiopsctl plugin start <id>` (`02:312`; `08:1288`) starts the compose deployment
      unit of a remote plugin: S2b, with the remote runtime and its one shared instance
      per plugin (`08:695`). Note of 2026-11-27: settled by the S2b part, accepted on that
      date, in decisions 45 to 49, with the systemd target as decision 64 answers it.
    - The guard of M2 for `commands`: question Q7.
    - How an operation of `aiopsctl` is audited: the step that builds `audit-chain`
      (S5, `08:698`; decision 17).
    - The required set of the `cli` profile. The signed manifest carries the set of every
      server profile (`08:455`); at S2a it holds the rows `loader`, `restart-policy`,
      `reload` and `readiness` and the key `clock` (`dist/dist.yaml`), all served by
      `aiops-core`, so the `cli` profile meets it. The step that adds a required key that
      no row of `aiops-core` provides, `sql` at S3 (`08:696`), says how the set applies
      to a profile that is not a server profile.
      Settled 2026-12-19 (S3, group 1; ADR-064 decisions 34 and 35, and the addition of
      that date below): the required keys of the signed manifest apply only when the
      server rule is on, that is in server profiles such as `aiops` and `dev`;
      `aiopsctl` turns the server rule off and checks the required rows only.
    - How the operations plugin dials once plugin vet refuses a dial outside `dialer`:
      question Q6.
    - What `admin-api` may dispatch (S4a); `--tenant` on `enable` and `disable` (S4b,
      `08:375`).
    - At S6a: where `plugin-manager` sits (ADR-060 decision 41); where it takes registry
      credentials, which `00:183` and `:412` keep out of the kernel (question Q6); how
      it takes the write lock (decision 19); that it names only the profile of its own
      process; and which definition owns `plugin-manager/changed`, which the library
      emits from then on (decision 17).
    - A build of `aiopsctl` for a system without `flock(2)`: no document names one.

## Consequences

- `aiopsctl` and `aiops` share `boot`, the module table and the gate. The code of
  `aiopsctl` itself is its `main`, the adapters of the toolbox and the exit mapping.
- Every `aiopsctl` run boots `aiops-core` and `aiops-cli` and gates their rows. The site
  layer applies to every profile (`08:123`), so each id it patches that the `cli` profile
  does not hold prints a warning on stderr at every run (`08:160`).
- `launch` 0.2 regenerates the `requires` of every plugin that consumes a launch key, in
  the pull request that changes the definition (ADR-060 decision 32, rule 4).
- Two definitions with their fakes and suites, one template, and seven plugins: `cli`,
  `operations` and five command rows. The consumer-bound keys go from 12 to 13.
- `boot` grows by the launch 0.2 services, the toolbox plumbing, `RunOptions.Command`
  with the launcher code 8 (decision 13), the distribution rule of decision 26 and the
  field `rows` of the status (decision 21), under its provisional cap of 9,000 lines
  (ADR-060 decision 35). The kernel does not change, so ADR-060 decision 3 holds and this
  ADR proposes no addition to ADR-034.
- No dependency is added: the parser, the lock and the snapshot use the standard
  library, and the registry credentials are read through the OCI client that ADR-047
  decision 4 already links (ADR-060 decision 34).
- Provisional caps for the new packages, under the rule of ADR-060 decision 35:
  `sdk/def/commands/v0` and `sdk/def/operations/v0`, and the fake and the suite of each,
  800 lines each; `plugins/cli`, 1,500, as a command row's plugin; `plugins/operations`,
  the 3,500 of the operations library.
- The commit that adds `command-profile` removes the S1 code of `cmd/aiopsctl/run.go`,
  `profile render` with `--dist`.
- The design follows dsh as `08` §1.1 carries it: typed launch services (row 31), a
  startup row that parses the leftover argv (dsh §7; row 32), and one write lock that the
  CLI and the manager share, with a snapshot restored on a failure (dsh §4.2; row 34).
  It departs in four places, each recorded in the checklist with its reason or deferred
  with its trigger (Edits on acceptance; decision 32): the two binaries of one launcher
  differ by the toolbox and by what their `main` passes to `boot` (row 31); the lock is
  one per home and has no idle timeout (row 34); `plugin-manager/changed` is emitted from
  S6a (decision 17); and the CLI's commands are rows that reach their tools through a
  launch service, where dsh's CLI forwards to pnpm (row 31).

## Edits on acceptance

Made in the commit that records the owner's answers (`08:997`):

- `00` §4.1: a row for `operations` after `00:222`: "The operations library of the CLI
  and the plugin manager: profiles, plugins, trust, distributions and authoring, under
  one write lock | `-`; `C` | | `operations` | no". Plugin record §5 gains the same row,
  with the command rows and, from S6a, `plugin-manager` as consumers and an in-memory
  fake.
- `00:245`, `07:559` and plugin record §7 (M4): `operations` among the consumer-bound
  keys, now 13.
- `00:276`: `aiops-cli` holds `cli`, `operations` and the rows that contribute to
  `commands`.
- `00:137`: the key-pair command is `key generate` (ADR-020 decision 21).
- `00:212` and plugin record §5, the contract of `launch`: with question Q1 (a) it gains
  "and, through `profileContext`, the launcher's toolbox"; with question Q2 (a) it reads
  "argv, the working directory, the environment of `aiopsctl` and the standard
  streams", "the readiness latch and the end of boot" and "request a process exit, with
  the code of a command"; with question Q2 (b) only the last.
- The dsh checklist, `08` §1.1 and plugin record §15, each with its reason (`08:39`):
  - Row 31 becomes adapted, so the counts of `08:32`-`37` and of the head of plugin
    record §15 read 20 carried and 24 adapted. It gains: "One launcher library, `boot`,
    in two binaries. `aiopsctl` alone carries the toolbox (the builder, `plugingen`, the
    analyzer, the templates, the suites and the scenarios), which its command rows reach
    through `profileContext`, and its `main` turns off the server rule and the status
    file, keeps stdout for commands and maps exit codes. What is lost: one binary for
    every app. Reason: Go links statically (row 35), and what the builder links enters
    no server binary (ADR-044, Consequences), so a server image cannot carry the CLI's
    tools as dsh's one launcher reaches pnpm (ADR-061)."
  - Row 32 gains: "In `aiopsctl` the startup row is `cli`, which parses the leftover argv
    once boot has finished (ADR-061)."
  - Row 34 gains, with question Q5 (a): "One write lock per home, not per profile: a site
    holds one digest per plugin id and the site files that an install writes (ADR-047
    decision 7), since a remote plugin has one shared instance per site (`08:386`). It
    is the system's advisory lock, held only through bounded steps and released when its
    holder exits, so it has no idle timeout; what is lost is that a waiter cannot break
    the lock of a live holder that hangs. The snapshot also covers the verified records
    and stays on disk, so the next writer restores a killed write (ADR-061)."
- ADR-059 decision 29: the launcher code 8, `ExitInterrupted`, under `Command`, and the
  codes that `Command` changes (decision 13). ADR-059 decision 31: `run/status.json`
  gains `rows` (decision 21).
- `07:1344`: `boot` is called from the `main` of `aiops` and of `aiopsctl`.
- `08:369` and `03:71`: the operations library is the plugin `aiops/operations` under the
  key `operations`, and the write lock is `$AIOPS_HOME/write.lock`.
- ADR-047 decision 13: the rows of `write.lock` and `snapshot/`. ADR-047 decision 14:
  `write.lock` is the one file not replaced by a rename (decision 19). ADR-060 decision
  24: the template of `commands`. ADR-060 decision 35: the caps of the Consequences.
  ADR-059 decision 29 and ADR-060 decision 23: the exit table is recorded in the help of
  the `cli` row and in the exit mapping of `cmd/aiopsctl`.
- ADR-060 decision 23: the command `profile sanitize`, with question Q9 (a) or (b).
- The lines that the chosen options of questions Q1, Q3, Q6, Q7, Q8 and Q9 name.

## Questions for the owner

Each question gives its options, the recommended one, why, and when the answer is needed.

**Q1. How does the operations plugin reach the code that `aiopsctl` links beside its
module table?** Every command needs `boot`'s compose, admission, gate, reader or dumps,
or the builder, `plugingen`, the analyzer, the templates or the embedded suites. No plugin
may import them (`07:46`; `08:1257`), `boot` imports no definition beyond three
(`08:1256`), what the builder links enters no server binary (ADR-044, Consequences), and
the launch keys stay six (ADR-059 decision 35).
- (a) `profileContext` gains `Toolbox()` in launch 0.2 (decision 21), and the release
  manifest lists `aiops/operations` among its consumers. The six keys stay, and the
  toolbox sits beside compose, admit and plan, which the owner placed in
  `profileContext` for `reload`. Two costs. The operations plugin can also call
  `Commit`, which only `reload` calls today: in the `cli` process that is its own
  composition, and in a server profile from S6a a power the manager's path does not
  need. And every other consumer of `profileContext`, `loader`, `reload` and
  `readiness` (`dist/dist.yaml`), can call `Build`, `Suite` and every other part, so the
  operations plugin is the one consumer of the toolbox by review only, not by binding;
  in `aiops` the parts of `Tools` answer `ErrNotCarried`, so there that reach covers
  `boot`'s parts alone. `00:212` and plugin record §5 name the toolbox in the contract
  of `launch`.
- (b) A seventh launch key, `toolbox`, class `PC`, consumer-bound to `aiops/operations`
  and provided by every launcher, with the parts that only `aiopsctl` carries absent in
  `aiops`. The operations plugin gets nothing else of `profileContext`, and no other row
  reaches the toolbox. "Six" changes to "seven" in `00:212`, `03:63`, `07:1348`,
  ADR-059 decision 35 ("the launch keys stay six"), plugin record §5, plugin record §15
  row 44 ("6 launch keys", and the 36 provider-bound keys it counts) and
  `sdk/def/launch/v0/doc.go`, and the consumer-bound keys go to 14.
- (c) The builder, `plugingen`, the analyzer, the templates and the suite runner become
  internal packages of the operations plugin, and only `boot`'s parts go through
  `profileContext`, as in (a). The server image then links them, against ADR-044's
  Consequences, and ADR-060 decisions 11 and 22 change their homes.
- Recommended: (a). It keeps every written count and boundary and follows the placement
  the owner chose for `reload` (ADR-059 decision 35). Its costs are the reach of
  `Commit` and the reach of the toolbox from `loader`, `reload` and `readiness`; (b)
  removes both at the price of a seventh key. Needed before the first command row
  merges.
- **Answered 2026-11-23: (a)**, decision 33.

**Q2. Where does the `cli` row get its streams, its working directory and environment,
the end of boot and its exit code?** `cmdline` serves argv only, `appExit` carries no
code, and no launch service says when boot has finished (`00:212`;
`sdk/def/launch/v0/launch.go`). Decision 13's `Command` holds under either option.
- (a) Launch 0.2 as decision 13 states: `Cmdline` gains the three streams, `Dir()` and
  `Environ()`, filled in `aiopsctl` only; `Ready` gains `Booted()`; and `ExitRequest`
  gains `Code` with the reason `ExitCommand`. The `cli` row and each command row mount
  alone with the launch fake and a test's buffers, directory and environment (`03:81`).
- (b) Only `ExitRequest` gains `Code`. The `cli` row uses the streams, the working
  directory and the environment of the package `os`, and dispatches once `composition`
  has shown no row loading for an interval it measures on `clock`. A test of the row
  replaces the process's streams and environment, and the interval is a guess at a fact
  that the launcher already knows.
- Recommended: (a). The launcher owns the streams, the settle and the exit code
  (`07:1344`), and (a) hands each to the row as a launch service, as dsh's launcher
  provides argv, the exit and readiness before any row mounts (dsh §7). Needed before the
  `cli` row merges.
- **Answered 2026-11-23: (a)**, decision 34.

**Q3. What is the operations definition called?** The naming rule reads "A singular key
is one engine or policy. A plural key is a registry of contributions" (`00:206`) and
"singular for one engine or policy, plural for a registry" (`00:656`). The operations
definition is one engine and takes no registration (decision 18), so a plural key
departs from both lines; `jobs`, `secrets`, `tokens` and `credentials` are plural keys
of one engine that `00` already holds (`00:216`, `:218`, `:224`, `:226`).
- (a) `operations`: definition `sdk/def/operations/v0`, key `operations`, plugin
  `aiops/operations`, row `operations`. It is the documents' word for the library
  (`08:369`; `07:1846`; plugin record §12) and dsh's file name (dsh §4.2). It departs
  from `00:206` and `:656`, and `00:656` gains "`operations`, the one operations library
  of `08:369`" beside its examples, as the four keys above already depart.
- (b) `siteOperations`, plugin `aiops/site-operations`, row `site-operations`. It names
  the scope, the site's home, and reads apart from the hook `reload/operation`. It is
  plural too, departs from the same two lines with the same edit, and is a name the
  documents do not use.
- (c) `siteManager`, definition `sdk/def/sitemanager/v0`, plugin `aiops/site-manager`,
  row `site-manager`: a singular key for one engine, as `00:206` and `:656` ask, in the
  form of `pluginManager` (`00:222`). The library keeps the documents' name, "the
  operations library", and only the key and the plugin take the new name; `08:369`,
  `03:71` and plugin record §12 name the plugin.
- Recommended: (a). It is the word every document and dsh use, and the departure it
  needs is one that `00` already makes four times; (c) keeps the naming rule whole at
  the cost of a second name for one thing. Needed before the definition merges.
- **Answered 2026-11-23: (a)**, decision 35.

**Q4. How many command rows?**
- (a) One per command group: five at S2a (decision 30). A group is one row that an
  operator can enable or disable, and each stays under its cap.
- (b) One per command: twenty-one at S2a, twenty-two with `profile sanitize` (question
  Q9), each with its own manifest, tests and T3 boot.
- (c) One row for every S2a command, whose plugin would pass the cap of 1,500 lines of a
  command row (ADR-060 decision 35).
- Recommended: (a). It is the fewest rows that keep each plugin under its cap. Needed
  before the first command row merges.
- **Answered 2026-11-23: (a)**, decision 36.

**Q5. What does the write lock cover?** `08:369` names "one profile write lock", and dsh
calls its lock "a profile write lock shared with the CLI" without stating its scope (dsh
§4.2). Install also writes files of the site, `verified/`, `bundles/` and `content/`;
`dist use` writes `verified/` and `image.yaml`; and `trust add` writes `trust.yaml`
(ADR-047 decision 13; ADR-020 decision 10).
- (a) One lock per home (decision 19). Every write excludes every other, and two profiles
  of one home are never written at once.
- (b) One lock per profile, `profiles/<p>/write.lock`, and one for the site files, taken
  in that order. Two profiles can be written at once, and each method states which locks
  it takes.
- Recommended: (a). An install writes files of both kinds in one operation, and (a) makes
  it exclusive with one lock and no order to get wrong; its cost, serial writes to one
  home, is nothing for one site. Row 34 of the dsh checklist records it with its reason
  (Edits on acceptance). Needed before the first method that writes the home merges.
- **Answered 2026-11-23: (a)**, decision 37.

**Q6. How does the operations plugin dial once plugin vet refuses a dial outside
`dialer`?** The vet gains "no dial and no HTTP client outside `dialer`" for every plugin
(harness:58), and T0 runs plugin vet on every commit (`07:1400`). The operations plugin
pulls and pushes OCI artifacts (ADR-060 decision 41; ADR-047). `dialer` is grouped with
`http` (`00:217`), which arrives at S3 (`08:696`); its one provider, `dialer-guarded`, is
a row of `aiops-base` (`00:277`), which the `cli` profile does not list. From S6a
`plugin-manager` would pull artifacts in a server process, where the cell egress fence of
`00` §5.7 applies, and where registry pull credentials may not be: they belong to "the
orchestrator and `aiopsctl`, never the kernel" (`00:412`; `00:183`).
- (a) A deferral of the dial clause of `07:1400` and harness:58 until `dialer` exists:
  the vet rule binds from the step that builds `dialer`. At S2a the operations plugin
  dials directly, and before the rule merges, the step that builds `dialer` says how the
  operations plugin dials in the `cli` profile and in a server profile, and the ADR of
  S6a says how `plugin-manager` pulls without credentials in the kernel.
- (b) The vet rule gains a recorded exception for the operations plugin in every profile,
  as the upstream register lists an importer by an accepted decision (ADR-054). A pull by
  `plugin-manager` in a server process then bypasses the cell egress fence, and the
  credential conflict with `00:412` stays for S6a.
- (c) S2a brings `sdk/def/dialer/v0` forward, with its fake, its suite and a provider row
  that the `cli` profile composes, `dialer-guarded` in `aiops-cli` or a row of its own
  there, and the operations plugin dials through it; the vet rule then binds from S2a
  with no exception. It adds a definition, a provider and its cell-range rule to S2a,
  which ADR-060 does not list, and the credential conflict with `00:412` stays for S6a.
- Recommended: (a). It defers a rule that cannot be met before `dialer` exists without
  growing S2a, and names the step that ends the deferral; (b) opens the egress fence of a
  server process, and (c) keeps the rule whole at S2a at the price of a definition that
  S2a does not plan. Needed before the vet rule of harness:58 merges, or before S2a
  closes if the owner reads that rule as in force at S2a.
- **Answered 2026-11-23: (a)**, decision 38.

**Q7. What of the owner-side guard does the `commands` dispatcher apply?** `07:511` (M2)
has a dispatcher apply "a deadline, a concurrency cap and a breaker per (tenant, row), an
`Enter` lease on the contribution's fiber, the invariant, then the call". The `cli` row
dispatches one command per process; that command runs as long as its work, minutes for
`dist build` and `plugin smoke`, and the operator ends it with a signal (decision 10).
`commands` holds no tenant data (decision 1).
- (a) At S2a `Dispatch` applies the lease and the invariants of decisions 8 to 10, and
  recovers a panic (decision 3), with no deadline, cap or breaker: with one call per
  process a cap of one and a breaker over one call never act, and a deadline would end a
  build that is still working. The deadline, the cap and the breaker per (tenant, row)
  arrive with the first caller that dispatches more than once in a process, `admin-api`
  at S4a, whose step builds them with their guard cases. This defers three parts of
  `07:511` for `commands` until S4a, and `07:511` gains that sentence.
- (b) `Dispatch` applies the whole guard at S2a: each `Spec` states a deadline, the
  longest for `dist build`, `plugin smoke` and `plugin verify`; a cap of one call per
  row; and a breaker per row that opens after repeated failures. The guard half tests
  each. In `aiopsctl` the cap and the breaker never act, and a deadline set too short
  ends a build that is still working.
- Recommended: (a). The parts it defers have nothing to act on in a process that runs one
  command, and S4a builds them where they act, with tests that can fail. (b) keeps
  `07:511` whole at S2a at the cost of code that never acts in `aiopsctl` and a deadline
  guessed per command. Needed before the `cli` row merges.
- **Answered 2026-11-23: (a)**, decision 39.

**Q8. How does a command of a row outside `aiops-cli` reach the `cli` profile?**
`00:137` makes `slack manifest` "a `commands` contribution of the optional Slack bundle
... present only where that bundle is enabled", `06:312` makes it a contribution of the
row `chat-surface-slack`, and `00:515` and `08:271` say that a plugin contributes its own
commands through `commands`. `08:265` and `:269` mark the optional Slack bundle and the
bundles of installed artifacts "-" in the `cli` column, so neither enters the `cli`
profile. The rows of `aiops-chatops-slack` need keys that only server bundles serve, so
`chat-surface-slack` would stay PENDING in the `cli` profile and never register its
command. dsh installs a plugin into any profile (dsh §4.2).
- (a) Every command row is a row of `aiops-cli`. `slack manifest` becomes a command row
  of the Slack module in `aiops-cli`, present in every `cli` profile; `00:137` and
  `06:312` are edited, and `00:515` and `08:271` read "a first-party or `contrib`
  plugin". A third-party plugin contributes no command, and `08:265` and `:269` hold.
- (b) A bundle that holds a command ships it in a companion bundle of command rows that
  need only what the `cli` profile serves, `aiops-chatops-slack-cli` for `slack
  manifest`, which the `cli` column of the table of `08:265` lists as optional; `06:312`
  names the command row of the Slack module in it. An installed in-process artifact may
  be installed into the profile `cli`, its rows disabled, and the operator enables its
  command row there; the `cli` cell of `08:269` becomes "last". `00:137` and `00:515`
  hold. A third-party command row then runs in `aiopsctl` and sees the invocation's
  environment, registry credentials and key password included (decision 17), though not
  `operations`, which is consumer-bound (decision 15); its signer is trusted for that as
  for any in-process code it installs.
- (c) At S2a `Install` refuses `--profile cli`, as `08:269` writes, the template serves
  first-party and `contrib/` command rows, and the step that builds `slack manifest`
  (P1, `00:137`) chooses between (a) and (b).
- Recommended: (b). It keeps `00:137` and `00:515` whole and follows dsh, where every
  profile takes an installed plugin; its cost at S2a is one rule of `Install` (decision
  17). (a) removes a written extension point, and (c) leaves the template of decision 6
  with no third-party author until P1. Needed before the profile rule of `Install`
  merges.
- **Answered 2026-11-23: (b)**, decision 40.

**Q9. How does `aiopsctl` recover when a layer file of the home stops its own boot?** A
malformed or empty layer stops boot (`08:465`), and the site layer applies to every
profile, `cli` included (`08:123`). A broken `$AIOPS_HOME/aiops.patch.yml` or
`profiles/cli/aiops.patch.yml` therefore stops every `aiopsctl` command, the ones that
would repair the home included. dsh renames a broken patch to `.bak-<timestamp>` without
loading plugins (`sanitizeProfile`, dsh §3.4), and `08:72` and plugin record §15, row 30,
carry "`aiopsctl profile init` and `sanitize`" with no step named.
- (a) S2a builds `profile sanitize [<p>]` as a command of `command-profile`. Under the
  write lock it renames each layer file of the home that is malformed or empty, the site
  layer and the profile layer of `<p>`, to `<name>.bak-<timestamp>`, parsing it and
  loading no plugin (dsh §3.4). When the boot of the `cli` profile stops on such a file,
  `cmd/aiopsctl` boots once more with the shipped `cli` profile alone and the home still
  passed, prints which file stopped the first boot, and dispatches. The first boot stops
  as `08:465` says; the second composes no layer of the home, so a command in it does
  not see the site's patches of the `cli` profile, and stderr says so.
- (b) No second boot: `aiopsctl` exits 1, naming the file and the `mv` that sets it
  aside, and `profile sanitize` is built at S2a for the profile layers of other profiles
  only.
- (c) `profile sanitize` is code of `cmd/aiopsctl` that runs before boot, as dsh's runs in
  its launcher, and ADR-060 decision 53, under which every S2a command is a row, gains
  that exception.
- Recommended: (a). It carries row 30 at S2a, keeps `08:465` for every boot, and keeps
  every command a row; (b) leaves a broken site layer to be found by hand, and (c) breaks
  an accepted decision. Needed before `command-profile` merges.
- **Answered 2026-11-23: (a)**, decision 41.

## Owner answers of 2026-11-23

The project owner accepted this ADR on 2026-11-23 and answered every question of the
section "Questions for the owner" on the same date, each with its recommended option:
(a) for every question but Q8, and (b) for Q8. The boot changes that the ADR names are
accepted with it: `boot.RunOptions.Command` and the launcher code 8, `ExitInterrupted`,
which ADR-059 decision 29 gains (decision 13), and the field `rows` of `run/status.json`,
which ADR-059 decision 31 gains (decision 21). Each decision below names the question it
answers. Where a decision above leaves a point to a question, the decision here settles
it.

33. **The operations plugin reaches the code beside the module table through
    `profileContext`** (Q1 (a)). `ProfileContext` gains `Toolbox()` in launch 0.2, which
    returns the toolbox of decision 21, and the release manifest lists `aiops/operations`
    among the consumers of `profileContext` (decision 20). The launch keys stay six
    (ADR-059 decision 35). Two costs are accepted with it: the operations plugin can call
    `Commit`, and `loader`, `reload` and `readiness` can call every part of the toolbox,
    so the operations plugin is its one consumer by review, not by binding; in `aiops`
    the parts of `Tools` answer `ErrNotCarried`. `00:212` and plugin record §5 name the
    toolbox in the contract of `launch`.

34. **Launch 0.2 hands the `cli` row its streams, its working directory and environment,
    the end of boot and its exit code** (Q2 (a)), as decision 13 states. `Cmdline` gains
    `Stdin()`, `Stdout()`, `Stderr()`, `Dir()` and `Environ()`, the last two filled by
    the launcher of `aiopsctl` only; `Ready` gains `Booted()`, closed once the tree has
    settled and the run-time required audit has passed; and `ExitRequest` gains `Code`,
    read only with the reason `ExitCommand`. The `cli` row and each command row mount
    alone with the launch fake and a test's buffers, directory and environment
    (`03:81`). `00:212` and plugin record §5 name the three in the contract of `launch`.

35. **The operations definition is `operations`** (Q3 (a)): definition
    `sdk/def/operations/v0`, key `operations`, plugin `aiops/operations` in
    `plugins/operations/`, row `operations` of `aiops-cli` (decision 14). The plural key
    of one engine departs from `00:206` and `:656`, as `jobs`, `secrets`, `tokens` and
    `credentials` do, and `00:656` names it beside its examples.

36. **One command row per command group** (Q4 (a)): `command-profile`, `command-plugin`,
    `command-trust`, `command-dist` and `command-key` at S2a (decision 30), each under the
    cap of 1,500 lines of ADR-060 decision 35.

37. **One write lock per home** (Q5 (a)): `$AIOPS_HOME/write.lock`, held for the whole of
    each method that writes the home, as decision 19 states. Every write excludes every
    other, and two profiles of one home are never written at once. Row 34 of the dsh
    checklist records it with its reason.

38. **The dial clause of plugin vet waits for `dialer`** (Q6 (a)). The rule "no dial and
    no HTTP client outside `dialer`" of `07:1400` and harness:58 binds from the step that
    builds `dialer`, and at S2a the operations plugin dials directly. Before that rule
    merges, the step that builds `dialer` says how the operations plugin dials in the
    `cli` profile and in a server profile, and the ADR of S6a says how `plugin-manager`
    pulls without registry credentials in the kernel (`00:183`, `:412`).
    Note of 2026-12-23: the rule binds since `dialer` is built. The operations plugin dials a
    registry directly, by a named exception, and its row is in no server profile (ADR-062
    decision 30, accepted on that day). The ADR of S6a still says how `plugin-manager` pulls.

39. **At S2a `Dispatch` applies the `Enter` lease and the invariants of decisions 8 to 10,
    and recovers a panic** (Q7 (a)), with no deadline, concurrency cap or breaker. The
    deadline, the cap and the breaker per (tenant, row) of `07:511` (M2) arrive with the
    first caller that dispatches more than once in a process, `admin-api` at S4a, whose
    step builds them with their guard cases. This defers those three parts of `07:511`
    for `commands` until S4a, and `07:511` says so.

40. **A command of a row outside `aiops-cli` reaches the `cli` profile in a companion
    bundle** (Q8 (b)). A bundle that holds a command ships it in a companion bundle of
    command rows that need only what the `cli` profile serves: `aiops-chatops-slack-cli`
    for `slack manifest`, which the `cli` column of the table of `08:265` lists as
    optional, with the command row of the Slack module in it, `command-slack` by the rule
    of decision 30, which `06:312` names. An installed in-process artifact may be
    installed into the profile `cli` after `dist use` there, its rows disabled, and the
    operator enables its command row there; `Install` refuses a pack and remote code into
    that profile, since a pack's rows contribute no command and `commands` takes no
    remote contribution (decision 17; `00:222`). The `cli` cell of `08:269` becomes
    "last", and `00:137` and `00:515` hold. A third-party command row then runs in
    `aiopsctl` and sees the invocation's environment, registry credentials and key
    password included (decision 17), though not `operations`, which is consumer-bound
    (decision 15); its signer is trusted for that as for any in-process code it installs.
    The template of decision 6 serves its author.

41. **S2a builds `profile sanitize [<p>]` as a command of `command-profile`** (Q9 (a)).
    Under the write lock it renames each layer file of the home that is malformed or
    empty, the site layer and the profile layer of `<p>`, to `<name>.bak-<timestamp>`,
    parsing it and loading no plugin (dsh §3.4). When the boot of the `cli` profile stops
    on such a file, `cmd/aiopsctl` boots once more with the shipped `cli` profile alone
    and the home still passed, prints which file stopped the first boot, and dispatches.
    The first boot stops as `08:465` says; the second composes no layer of the home, so a
    command in it does not see the site's patches of the `cli` profile, and stderr says
    so. ADR-060 decision 23 gains the command. Note of 2026-11-25, a departure recorded
    as built: the first boot is predicted, not run. Before it boots, the launcher of
    `internal/aiopsctl` composes the `cli` profile of the home with `boot.Compose`,
    which is what boot runs first, and when that stops on the site layer or the profile
    layer of `cli` it boots once, with the shipped `cli` profile alone and the home
    still passed, and prints the file and the stop; so the output and the outcome are
    those of a first boot that stops as `08:465` says, with one boot less. Note of
    2026-11-26 (review round over the whole step): `profile sanitize <p>` also sets
    aside `profiles/<p>/plugins.lock` where it does not read, whose rows boot detaches,
    so `plugin remove` can take the artifact again; and `plugin install` names, and does
    not stop on, a lock of another profile that does not read, which it then does not
    check for another digest of the id (ADR-047 decision 7). Note of 2026-11-27 (round
    2): with the layers it sets aside read as absent, `profile sanitize` renders the
    profile once more; where that render still holds an error, a `profile.yaml`, a
    bundle or a profile that exists nowhere, it keeps what it set aside and exits 1
    naming the error and what to do, and says that nothing stops the profile only when
    nothing does.

**Edits made with this record.** `00` is edited in the commit that records the answers
(`08:997`), and that commit makes the edits that "Edits on acceptance" names for the
options chosen: in `00`, the row of `operations` after `:222`, with the class `C` of
decision 15, `operations` among the consumer-bound keys of `:245`, the bundle
`aiops-cli` of `:276`, `key generate` in `:137`, the contract of `launch` in `:212` in
the wording of Q1 (a) and Q2 (a), and the example of `:656` (decision 35); `03:71`;
`06:312` (decision 40); `07:511` (decision 39), `:559`, `:1344` and `:1400` (decision
38); `08:34`-`35`, rows 31, 32 and 34 of the dsh checklist, a row of
`aiops-chatops-slack-cli` after `08:265` and the `cli` cell of `:269` (decision 40), and
`:369`; harness:58 (decision 38); plugin record §5, in the contract of `launch` and with
the row of `operations`, §7 (M4) and §15, in its head and rows 31, 32 and 34; ADR-059
decisions 29 and 31; ADR-060 decisions 23, 24 and 35; and ADR-047 decisions 13 and 14.
Lines that restate edited text are edited with them: the row `operations` among the
consumers of `launch` in plugin record §5 (decision 33); plugin record §12, which
restates `08:369`; row 45 of the dsh checklist in `08` §1.1 and in plugin record §15,
which restates the count of consumer-bound keys of `07:559`; a row of
`aiops-chatops-slack-cli` in `00` §4.4, whose row counts the table of `08` §1.4 carries;
`08:271`, which names the companion bundle and says that install into the profile `cli`
takes in-process code only (decision 40); and the name `key generate` in ADR-060 decision
23, which restates `00:137`. Left to later commits: the ADR table of `08` §3 and the next
free number of `08:997`, which the commit that updates that table for the ADRs accepted on
2026-11-23 edits; `06:764`, where the built-in on-call provider registers
`oncall override` with `commands`, and the lists of optional bundles in `00:519` (§6.3),
`01:254`, `02:178` and `:324`, `07:1880`, and `08:279`, `:399`, `:729` and `:1470`, which
the steps that build `oncall override` and `slack manifest` (P1, `00:137`) edit when they
build their command rows by decision 40 (decision 32). Until then those lists omit
`aiops-chatops-slack-cli`, which `00` §4.4 and `08` §1.4 list. An option the owner did not
choose edits nothing.

## Owner answers of 2026-11-24

The project owner answered on 2026-11-24 three points that the work of S2a raised after
the acceptance of this ADR. Each decision below records one; where a decision above says
otherwise, the decision here holds.

42. **`aiopsctl` keeps `--dist`** (amends decision 27). `profile render` keeps the flag
    `--dist <dir>`, which renders against the signed manifest `distribution.yaml` of a
    directory instead of the one `aiopsctl` embeds. The goldens of the test distribution
    stay in `cmd/aiopsctl/testdata/test-dist/` and compose through `--dist`. The option
    that decision 27 recommended, a separate `aiopsctl-test` binary under
    `test/dist/cmd/` over the test distribution's module table, is declined, so no such
    binary is signed or guarded. The CLI spec of decision 30 lists `--dist` for `profile
    render`.

43. **A write that the wire does not carry answers `restart-required` and exits 0 while
    a process runs.** `profile init`, `profile sanitize` and `trust add` answer
    `Outcome` `restart-required` with the reason `not-submitted` and exit 0 when
    `run/status.json` names a running process of the profile they changed, or for `trust
    add` of the profile the file names, as the table of decision 17 says. Version 1 of
    the wire of ADR-062 carries `plugin install`, `enable`, `disable` and `remove` only
    (ADR-062 decisions 6 and 15), so the running process reads the change at its next
    start; the files are kept.

44. **`Change` carries the submission of the four commands, and `Outcome` only for
    `not-running` and `restart-required`**, as decision 16 says. For `Install`,
    `Enable`, `Disable` and `Remove`, `Change` carries `Result`, the final result as the
    wire carries it, or with none `Error`, the error line before an id, or `IDs` and
    `Last`, each operation id and the last status. `Outcome` is set only where no
    process runs the profile (`not-running`) and where one runs and nothing answers
    (`restart-required`). The rows of the table of ADR-062 decision 11 that end with no
    final result take the names below, which the definition `sdk/def/operations/v0`
    fixes when the four methods join it, and with which the text of the error of each
    begins; `aiopsctl` exits 1 on each.

    | Row of ADR-062 decision 11 | Name | `Change` | Files |
    |---|---|---|---|
    | An error line before an id exists, `peer`, `busy`, `request` or `version`, or a refusal of `Submit` | `refused` | `Error` | Restored |
    | No final result on the second submission either | `no-final-result` | `IDs` and `Last` | Restored after `abandoned` without `state-unknown`; kept otherwise |
    | `--wait` elapsed, or the connection was lost beyond the connect window, after the operation was accepted | `verdict-unknown` | `IDs` and `Last` | Kept |
    | A process runs the profile and nothing answers within `--connect-wait` | `restart-required`, reason `no-answer` | `Outcome` and `Reason` | Kept |

    A final result that does not show the change keeps its status as its name:
    `rejected`, `rolled back`, `rollback failed` and `abandoned` with `state-unknown`
    restore the files, and a `passed` that does not show the change keeps them and names
    the row and the later layer that overrides it. `operations.ErrSubmission` matches
    the error of every row that exits 1, and `operations.ErrRebuildRequired` the
    `rebuild-required` of `Install`, which writes nothing and returns the `dist.yaml`
    lines in `Change.DistLines`.

## S2b part, proposed 2026-11-27

- Status: **accepted 2026-11-27 by the project owner.** Decisions 45 to 59 are accepted,
  and the owner answered questions Q10 to Q16 on the same date, each with its
  recommended option; "Owner answers of 2026-11-27" below records the answers as
  decisions 60 to 66. ADR-063 decision 2 had this part proposed to the owner before the
  code it governs and accepted before that code merges into `main`. The text of
  decisions 45 to 59 is the proposal as corrected after its review of the same date.
  Three points wait for the owner, questions Q17 to Q19 of the section "Points for the
  owner after the records of 2026-11-27". Q19 is whether this part stays accepted ahead
  of ADR-041, which is not accepted, and of the S2b part of ADR-047, which is proposed.
- Scope: what ADR-063 decision 34 has this part settle (`ADR-063:849-854`): `plugin
  start`, with `Start` in the operations definition as a minor with a raised suite
  revision; `plugin new --lang python`; the form of a remote Go plugin, which ADR-063
  decision 60 decided; the text and the exit code of each refusal of `plugin enable`
  (ADR-063 decision 17); what `plugin check` prints for a step that it cannot run for
  want of a container runtime; and the forms of `plugin verify` and `plugin smoke` for
  remote code. Decision 21 makes the toolbox this ADR's, so this part also names every
  part of `Tools` that S2b adds, and it gives the form of `plugin disable`, `remove` and
  `inspect` where remote code changes it. It blocks the operations library and the
  command rows of group 3 of ADR-063 decision 30, the remote Go and Python templates,
  and steps G1, P1, P2, C1, C2, C3 and D2 of the exit of ADR-063 decision 27.
- Edits of the architecture files. Four are made whatever the answers, and the
  acceptance of this part is the owner's word for them: `00:137`, `07:1556`, `07:1566`
  and `07:1570` ("Edits on acceptance" below). Every other edit follows an answer, and
  the question names each line. This part changes no other line of `00`.
- Acceptance order. This part rests on ADR-041 and on the S2b parts of ADR-020,
  ADR-044, ADR-047 and ADR-048, which are proposed on the same date and are not
  accepted. Decision 59 lists each point that it takes from one of them and each point
  that one of them hands to it. This part is accepted together with those parts or
  after them. Where the accepted text of one differs from what decision 59 assumes,
  this part is corrected by a dated note before the code that the point governs merges.
  Note of 2026-11-27, corrected on the same date against the records of those parts:
  the owner answered the questions of those parts on the same date as the questions of
  this one, and the parts are not all accepted. The S2b parts of ADR-020, ADR-044 and
  ADR-048 are accepted on 2026-11-27. ADR-041 is not accepted: it waits for the owner
  on the questions after its runs. The S2b part of ADR-047 is proposed: it waits for
  the owner on two questions. This part is recorded as accepted on 2026-11-27, so its
  acceptance stands ahead of two texts that the sentence above puts with it or before
  it. That departure is put to the owner as question Q19 of the section "Points for the
  owner after the records of 2026-11-27". Decision 59 is read against the text of each
  of the five as it stands, and again when ADR-041 and the S2b part of ADR-047 are
  accepted. Decision 65 names one point where two of those texts differ from this part,
  and the record of the answers leaves the comparison of the other rows to a later
  commit.
  Note of 2026-11-28: the owner answered Q19 with (a), and the part stays accepted
  (decision 69). The sentence "This part is accepted together with those parts or
  after them" is read for the code: no code that a point of decision 59 governs merges
  before the text that owns the point is accepted, and where that text then differs
  from what decision 59 assumes, this part is corrected by a dated note first. No
  status line changes. The owner answered Q17 and Q18 on the same date (decisions 67
  and 68), Q17 on a condition that is not run yet. Two additions are proposed on the
  same date, decisions 70 and 71, and wait on questions Q20 to Q23.
  Note of 2026-11-28, after the runs of that date: the condition of Q17 was run and is
  not met, and the point is back with the owner as question Q24, on which `Verify` of
  remote code waits. Five points then wait for the owner in this part: Q24, and Q20 to
  Q23 of the two additions, which are proposed and not accepted. The status line of
  the part is not edited (decision 69): it still names Q17 to Q19, and these notes say
  where each point stands. ADR-041 is still not accepted: it waits for the owner on
  its questions Q22 to Q24 and on Q24 here. The S2b part of ADR-047 is still proposed:
  it waits for the owner on its questions Q19 to Q23.
  Note of 2026-11-28, the second set of answers of that date: the owner answered Q20
  to Q24, each with (a), and the section "Owner answers of 2026-11-28, the second set"
  records the answers as decisions 72 to 76. Decisions 70 and 71 are accepted. One
  point then waits for the owner in this part: question Q25 of that section, the image
  that the runner container of `plugin verify` runs from, on which `Verify` of remote
  code waits. The status line of the part is not edited (decision 69). The owner
  answered the questions of ADR-041 and of the S2b part of ADR-047 in the same set,
  and each of the two records its answers and says where it stands.
  Note of 2026-11-28, after the run of decision 59 of the S2b part of ADR-047 on
  Podman and the reading of the three records of the second set against each other.
  The part stays accepted, and one question of this part is open: Q25, the image of
  the runner container of `plugin verify`. ADR-041 is not accepted: it waits for the
  owner on its questions Q25 to Q27, which that reading raises. The S2b part of
  ADR-047 is proposed: it waits for the owner on its questions Q29 to Q31, which the
  run on Podman raises, and its addition on the definition `sidecars` on its
  questions Q24 to Q28. The answers to Q29 to Q31 of that part may change words of
  decisions 45, 47 and 48 here, as the note of this date under "What the answers of
  the same set on the other parts ask of this part" says. Decision 76 is not touched
  by the run, and on Podman its runner container starts on the network that the
  answer to Q29 gives.
  Note of 2026-11-29, the owner answers of 2026-11-29: the owner answered Q25 with
  (d), and the section "Owner answers of 2026-11-29" records the answer as decisions
  78 and 79. No question of this part is open. `Verify` of remote code waits for the
  run of decision 79 and, by decision 69, for the acceptance of ADR-041. The owner
  answered the open questions of ADR-041 and of the S2b part of ADR-047 in the same
  set, and each of the two records its answers and says where it stands. The status
  line of the part is not edited (decision 69).
  Note of 2026-11-29, after the run of decision 79: the section "Run of decision 79,
  recorded 2026-11-29" records it. The point of option (d) that was not run holds on
  rootful Docker and on the rootless Podman of the site user, and four points come
  back to the owner as questions Q26 to Q29 of that section: the user of the runner
  container, when the step `suites` is not-run, the paths of its two binds and their
  label. `Verify` of remote code waits for their answers and, by decision 69, for the
  acceptance of ADR-041. The part stays accepted, and its status line is not edited
  (decision 69).
  Note of 2026-11-29, with the acceptance of ADR-041 on that date (its section
  "Reading of the records of the owner answers of 2026-11-29, and acceptance"):
  ADR-041 is accepted, provisional, so the wait of decision 69 on it is met. The code
  of each point that decision 59 takes from ADR-041 no longer waits for its
  acceptance, and each row of decision 59 that ADR-041 owns is read against its
  accepted text by a dated note here before the code of that point merges, as the
  list "Left to later commits" of the section "Owner answers of 2026-11-27" has it.
  `Verify` of remote code waits for the answers to questions Q26 to Q29. The S2b part
  of ADR-047 is still proposed: it waits for the owner on its question Q32, and the
  code of each point that decision 59 takes from it waits for its acceptance
  (decision 69). Still left in this part: the dated notes at decisions 45, 47, 48 and
  76 that the answers of 2026-11-29 on the S2b part of ADR-047 ask for, each before
  the code that it governs merges. The status line of the part is not edited
  (decision 69).
  Note of 2026-11-29, with the section "Question for the owner on the names of
  decision 78, 2026-11-29": the field `RunnerImage`, the error `ErrNoImage` and the
  form of the reason that decision 78 proposes are question Q30 of that section, which
  the owner has not answered. `Verify` of remote code waits for the answers to
  questions Q26 to Q30. The status line of the part is not edited (decision 69).
  Note of 2026-11-30, the owner answers of 2026-11-30: the owner answered Q26 to Q30,
  each with (a), and the section "Owner answers of 2026-11-30" records the answers as
  decisions 80 to 84. One question of this part is open, Q31 of that section: how
  `Suite` reports a binary that does not fit the image and a run that did not happen,
  and in which words. `Verify` of remote code waits for its answer. The owner answered
  questions Q32 to Q34 of the S2b part of ADR-047 in the same set, and that ADR records
  the answers and says where the part stands; the code of each point that decision 59
  takes from that part waits for its acceptance (decision 69). Still left in this part:
  the dated notes at decisions 45, 47, 48 and 76 that the answers of 2026-11-29 and of
  this set on the S2b part of ADR-047 ask for, each before the code that it governs
  merges. The status line of the part is not edited (decision 69).
  Note of 2026-11-30, with the acceptance of the S2b part of ADR-047 on that date (its
  section "Acceptance of the S2b part, 2026-11-30"): that part is accepted, so the wait
  of decision 69 on it is met, as the note of 2026-11-29 above has it met for ADR-041.
  The code of each point that decision 59 takes from that part no longer waits for its
  acceptance, and each row of decision 59 that the part owns is read against its
  accepted text by a dated note here before the code of that point merges. The sentences
  of the notes above that call that part proposed, or have it wait on its question Q32,
  are dated text and stand as of their dates. One question of this part is open, Q31 of
  the section "Owner answers of 2026-11-30", and `Verify` of remote code waits for its
  answer and for the dated note due at ADR-047 decision 56 (decision 83). Still left in
  this part: the dated notes at decisions 45, 47, 48 and 76 that the answers of
  2026-11-29 and of 2026-11-30 on the S2b part of ADR-047 ask for, each before the code
  that it governs merges. The status line of the part is not edited (decision 69).
- Citations: `00`, `02`, `07` and `08` are the files of `docs/architecture/` with those
  numbers, and `07:1556` is line 1556 of `07` at commit `bbfd839`, the commit this part
  is written against. The sections above cite `a3c85ae`, so a line number here differs
  from theirs. ADR-063 is cited by decision and, inside a long decision, by line at the
  same commit, as `ADR-063:401`. The other ADRs are cited by decision, the plugin
  record by section, "licence" is `docs/design/licence-audit-2026-11.md` by line, and
  code is cited by file and line at the same commit. A decision number with no ADR name
  is a decision of this ADR.

### Context of the S2b part

**What is written.**

- **`plugin start`.** `plugin install` renders the deployment unit of a remote plugin
  per target: "Compose: a fragment and a line in the `sidecars-static` table, started
  with `aiopsctl plugin start <id>`. systemd: a unit and `systemctl enable --now`"
  (`08:1293`; `02:313`; plugin record §11). S2b builds the compose fragment, a file of
  its own under the home that `plugin start` runs, and the systemd unit, and runs both
  (ADR-063 decision 50). The kernel never launches or stops a plugin process (`08:447`,
  `:1293`; `ADR-063:401-403`). `plugin start` creates the network of an instance, which
  holds that instance and the kernel container and nothing else, and attaches both
  (`ADR-063:626-629`). Decision 32 left the command to S2b.
- **The stop.** `plugin disable` and `remove` revoke the instance's credential first,
  then unload the proxy, and "`aiopsctl plugin disable` run on the host also stops" the
  unit (`ADR-063:419-421`, `:520-523`; `07:1195`; `08:1293`). Neither line names a
  target. A shared unit stops only when no enabled row of any profile of the site names
  its plugin (ADR-063 decision 68), and the case of `ADR-063:739-740` reads: "After
  `plugin disable`, and after `plugin remove`, the unit is stopped, and an instance
  started again with the old credential opens no stream".
- **The credential.** The kernel holds the pin of each installed instance in the home,
  and `plugin disable` and `remove` revoke by deleting the pin, which the proxy reads
  at every dial (ADR-063 decision 55). Both sides are authenticated before `Hello`, and
  a log names an identity and never key material (`ADR-063:504-507`, `:516-518`).
- **The templates.** `aiopsctl plugin new <registry> --lang python` "writes a plugin
  skeleton with its `plugin.toml`, a test and a row snippet" (`07:1213`), for each
  registry marked `contrib` (`ADR-063:448-451`). A remote Go plugin is made with `plugin
  new <registry> <id> --lang go --runtime remote`, with `inproc` the default (ADR-063
  decision 60; `07:1556`). Each remote template writes the file from which the plugin's
  image is built: the Go one "puts one static binary on no base layer", "so it names no
  base image", and the Python one names a base image by digest (`ADR-063:455-459`). CI
  generates a plugin from every template and holds it to one state: it compiles, passes
  T0 and the generated tests, and fails conformance on the stubs (`07:1568`;
  `ADR-063:451-452`).
- **The refusal of `plugin enable`.** "`plugin enable` refuses, printing the exact
  command, while the endpoint is missing from the `sidecars` table or does not answer
  the handshake" (`08:398`; `07:1870`; `02:326`). Plugin record §11 writes the same
  sentence directly after the start command of each target. The two halves come from
  two places (`ADR-063:404-418`; ADR-063 decision 54, reading 4). `aiopsctl` reads the
  endpoint table and refuses a row whose endpoint is missing before it submits anything.
  For a listed endpoint it submits, the server process dials, and an instance that does
  not answer or a denied handshake ends in the final result `rolled back`, the files
  restored and exit 1, "with the row, the reason the server gave and, where the
  instance did not answer, the exact command `aiopsctl plugin start <id>`". `aiopsctl`
  never dials an instance.
- **`plugin check` without a container runtime.** Steps 1 to 6 and step 8 need no
  container runtime in any language, and "Step 7 needs one when it packs an image"
  (`07:1570`). Without one the check "reports the step as not run and names what it
  lacks" (`ADR-063:382-384`), and step P2 of the exit reads a `--json` report that shows
  steps 1 to 5 passed, steps 6 and 8 `not applicable`, step 7 alone `not run`
  and no attestation (owner answer of 2026-12-14, ADR-063 decision 27;
  `operations.O37`). The gate at the entry
  point `plugin check` runs in step 7 (decision 16; `ADR-063:360`), and a remote
  manifest that declares a `provides` entry, an unmarked registry or an unmarked hook
  is "denied with check 9 at `plugin check`" (`ADR-063:731-735`).
- **`plugin inspect`.** Step C1 of the exit has `plugin inspect` print "each spec's
  rows, configs and image reference" and fetch no image (`ADR-063:667-669`).
- **`plugin verify` and `plugin smoke`.** `aiopsctl plugin verify <spec>` is "the
  explicit, optional re-run of the suite against a pulled image; it is not part of
  install" (plugin record §11). `plugin smoke ./ --against <release>` runs T3 per
  runtime, and "For `remote` it attaches the plugin's image to the released image"
  (`07:1583`). Both are proofs of conformance at S2b, and both have cases
  (`ADR-063:424-427`, `:756-760`; `08:940`). The one exception to the authenticated
  dial is "The Unix socket of `plugin check`", which "is opened by the check runner
  alone, to a process that it started" (`ADR-063:512-515`).

**What the code holds at `bbfd839`.**

- `sdk/def/operations/v0` is at version 0.4 with `compatibleFrom: "0.1"` and suite
  revision 7, and its interface holds no `Start`
  (`sdk/def/operations/v0/definition.yaml:25-30`;
  `sdk/def/operations/v0/operations.go:453`).
- `plugin new` refuses every language but Go
  (`plugins/operations/internal/operations/author.go:39-40`;
  `internal/authoring/tools.go:139-140`). Neither its request nor the template request
  of the toolbox holds a runtime (`sdk/def/operations/v0/operations.go:267`;
  `sdk/def/launch/v0/toolbox.go:294-297`). `templates/` holds the Go templates of three
  registries and the connector template, and the Go package name of a plugin is its
  name without the hyphens (`templates/templates.go:30-34`, `:42`, `:66`). The CI
  workflow that every template writes pins one action that checks the repository out
  and one that sets up Go (`templates/shared/.github/workflows/check.yml.tmpl:18-20`).
- A step of `plugin check` ends as `pass`, `fail`, `not applicable` or `skipped`, and a
  report passes when no step failed (`sdk/def/operations/v0/operations.go:292-295`,
  `:359`). Step 7 packs, signs with a throwaway key and takes the verdict of the gate at
  the entry point `plugin check` on the result, and the attestation that the check
  prints has the digest of the packed artifact as its subject
  (`plugins/operations/internal/operations/artifact.go:203-218`; ADR-020 decision 9).
  `plugin check` writes the author's directory only with `--write`
  (`plugins/operations/internal/operations/author.go:28`).
- `plugin verify` verifies the signature and the attestation first, and a failure of
  either is a refusal with no step printed. It then prints the steps `signature`,
  `attestation` and `suites`, each `pass`, `fail` or `not-built`, and exits 1 unless
  each passed (`plugins/operations/internal/operations/artifact.go:577-596`;
  `plugins/command-plugin/plugin.go:325-340`). An id that `allowUnsigned` lists is
  admitted with the signer `unsigned` and goes on to the step `suites`
  (`plugins/operations/internal/operations/artifact.go:674-675`, `:594`).
- What `plugin inspect` returns holds no image reference
  (`sdk/def/operations/v0/operations.go:234-240`).
- `plugin smoke` requires `--against` and `--modcache` and builds a throwaway
  distribution in every case (`plugins/command-plugin/plugin.go:96`;
  `internal/authoring/smoke.go:80-84`).
- The one place where `aiopsctl` runs a container runtime is the builder, a part of
  `Tools`, and the program it runs is `docker` (`internal/builder/image.go:417`;
  `sdk/def/launch/v0/toolbox.go:46-49`).
- The release artifact that `--against` names is a referrer of the release image: that
  image is its subject (`internal/builder/image.go:46-49`, `:281-299`).
- A generation that fails reaches `aiopsctl` as a result whose report holds, per row, an
  id, an outcome, a state and a text, and no cause
  (`sdk/def/reload/v0/wire.go:194-199`). `aiopsctl` prints that text as it came, after
  "rolled back at generation" (`plugins/operations/internal/operations/install.go:474`,
  `:498-513`). What an artifact supplies is printed elsewhere through a function that
  quotes a string with a control character
  (`plugins/command-plugin/plugin.go:279-284`).

**What was run and what was read.** No container runtime, no Compose and no service
manager was run for this proposal, and no licence text was read for it. Each behaviour
of a runtime that a decision below relies on is marked as an assumption, with the exit
step or the case that proves it, and decision 57 lists each unread licence beside what
it blocks. On 2026-11-27 the owner offered to provide a sandbox environment in which
such runs can be made; none was made for this text.

**Gaps.**

1. No line names the command that the refusal of a missing endpoint prints.
   `ADR-063:415-416` names `aiopsctl plugin start <id>` for an instance that did not
   answer; install, and not `plugin start`, writes the endpoint into the table
   (`ADR-063:630-631`; ADR-063 decision 39); and the case of `ADR-063:753-755` wants
   "the exact command".
2. `aiopsctl` prints the exact command only "where the instance did not answer" and
   makes no dial, and the result gives it the server's reason as a text, with nothing
   that tells an instance that did not answer from a denied handshake or from a peer
   whose identity was refused.
3. No line says how `plugin check` exits when step 7 did not run, nor what becomes of
   the gate that step 7 evaluates.
4. `07:1583` words the test-only profile of smoke for S2a, "the release's `aiops-core`
   bundle plus the plugin's bundle with its rows enabled". A proxy row waits for
   `sidecars` (`07:1150`), whose provider ships in `aiops-selfhost` (ADR-063 decision
   39). And smoke requires `--modcache`, while a remote plugin adds no module to a
   build.
5. No line says through which code the operations library reaches the container
   runtime, for a unit, for the build of an image, for a pulled image or for the boot
   of a released image. From S6a `plugin-manager` consumes `operations` in a server
   process (decision 15), and the kernel never launches or stops a plugin process
   (`08:447`).
6. No line says which command makes a credential again after `plugin disable` deleted
   the pin. The case of `ADR-063:739-740` forbids the old one, and `08:398` gives the
   operator "start the instance" and `plugin enable` and nothing else.
7. The systemd target has a start command that is not a command of `aiopsctl`
   (`08:1293`), while one "exact command" is printed (`08:398`) and `plugin disable`
   "also stops" the unit. No line says what `aiopsctl` does on a site that runs the
   systemd unit, and no file of the home says which target a site runs.
8. No line says where the stop of a unit stands in the order of `plugin disable`:
   before or after the submission, under the write lock or not, and what a stop that
   fails does to a revocation that decision 17 would restore from the snapshot.
9. No line says how `plugin verify` reaches the container that it starts. The
   exception of `ADR-063:512-515` names the socket of `plugin check` alone.
10. No line says how `aiopsctl` finds `aiops-sdk manifest` for step 2 (`07:1575`), who
    compiles the binary of a remote Go plugin before step 4 starts it and before its
    image is built, or what `plugin check --write` does on a Python plugin.
11. With no process on the profile nothing dials, and `08:398` has `plugin enable`
    refuse "while the endpoint ... does not answer the handshake" with no condition.

### Decision of the S2b part

#### `plugin start` and `Start`

45. **`plugin start <id>` is a command of `command-plugin`**, the row of its group
    (decision 30). The row then registers fourteen commands.
    - **Form.** `plugin start <id>`: one argument, the plugin id of an installed remote
      artifact. It takes no `--profile`, because the unit and its instance belong to the
      site and not to a profile: one shared instance per plugin serves the site
      (`08:1293`), and a site holds one digest of a plugin id (ADR-047 decision 7). It
      takes no flag that changes what runs: the unit is rendered from a fixed template
      with three inputs and no other (ADR-063 decision 25). It has no flag at S2b. If
      the S2b part of ADR-047 needs one for a kernel that runs as a binary on the host
      (`ADR-063:631-632`), that flag enters the CLI spec by a dated note. The home is
      `$AIOPS_HOME`; with none, the command is a usage error and exits 2 (decisions 10
      and 17).
    - **What it does, in order.**
      1. It asks the container runtime for the state of the unit of the id (decision
         47). A host with no container runtime ends here, with nothing written.
      2. **The write phase**, under the write lock. It reads the home, refuses an id
         for which the home holds no unit, and holds the unit file that it is about to
         run to the locked artifact (below). Then it writes what the home lacks. Where
         the pin of the id is absent, it makes a new key pair and a new pin for the
         instance, as ADR-041 proposes. With question Q10 (a), where the endpoint table
         lacks the line of the id, it writes the line that install writes for that id.
         It writes nothing else, submits nothing, and releases the lock.
      3. **The run phase**, with no lock. On the compose target it creates the network
         of the instance, starts the instance from the compose fragment and attaches
         the kernel container of the home to that network (`ADR-063:626-629`). On a
         site that runs the systemd unit it does what decision 48 says. Where the write
         phase made a new pair while a container of the unit ran, it stops that
         container and starts the unit again, since a running instance holds the old
         key.
      4. It reads from the container runtime the digest of the image that the running
         container has, and holds it to the digest that the locked artifact pins. Where
         they differ it stops the container and refuses.
    - **The unit is held to the locked artifact.** ADR-063 makes the image digest that
      the unit runs one of the two things that authenticate an instance (ADR-063
      decision 58), and step C3 asserts "the image digest that the signed artifact
      pins" (`ADR-063:683-684`). So `plugin start` does not run a file of the home as
      it finds it. It renders the unit again from the fixed template of install and the
      three inputs, taken from the kept files of the artifact, whose chain to the
      locked digest boot verifies at every composition (ADR-047 decisions 5 and 18),
      and it refuses where the unit file of the home differs from that render in any
      byte. The repository of the image reference is the one value that no kept file
      holds, since the home does not keep the spec of an install (ADR-047 decision 5):
      it is taken from the unit file itself, and the digest never is. An added mount,
      port, user, variable or network, or another digest, is therefore a refusal.
    - **The network.** `plugin start` creates the network as ADR-063 decision 24 has
      it: internal, with the instance and the kernel container as its only members, and
      with no port of the instance published. Where the runtime does not create it so,
      `plugin start` starts nothing and refuses; it never starts an instance on another
      network. The form of the network is the S2b part of ADR-047.
    - **The kernel container.** How `aiopsctl` finds the kernel container of a home,
      and what the step does for a kernel that runs as a binary on the host, are the
      S2b part of ADR-047 (`ADR-063:631-632`). The output and the exit code are this
      part's. The attach has three outcomes, and each is exit 0: `attached`; `already
      attached`; and no kernel container of the home runs on this runtime, in which
      case the instance is started and the output says that the same command attaches a
      kernel container that starts later. A run on an instance that already runs still
      attaches a kernel container that is not attached, which is the case of a kernel
      that the operator replaced after `dist use`.
    - **What it does not do.** It enables no row, writes no profile and submits nothing:
      `08:398` has "start the instance" and `plugin enable <row>` as two steps. It makes
      no dial and does not wait for the listener of the instance, since `aiopsctl` never
      dials an instance and needs no route to one (`ADR-063:406-407`): it returns when
      the container runtime reports the container of the unit running. An instance that
      is still starting when a generation dials it falls under the deadlines that
      ADR-041 fixes for the proxy (`ADR-063:809-812`).
    - **Output**, on stderr, with nothing on stdout (decision 11). One line for the
      instance: `started <id>: <image reference by digest>`, or `running <id>: ...` for
      an instance that already ran and was left, or `restarted <id>: ...` where a new
      pair was made. One line for the kernel container: `kernel container <name>:
      attached`, `kernel container <name>: already attached`, or `no kernel container
      of <home> runs on this container runtime: run "aiopsctl plugin start <id>" again
      once it runs`. Before both, one line per file that the write phase wrote, as
      every write of the home prints it (`plugins/command-plugin/plugin.go:441`), and
      the note `a new credential was made for <id>` or `the endpoint of <id> was
      written again`. The image reference is the one that the running container has.
    - **Refusals**, each with exit 1 (decision 10). The first three write nothing and
      start nothing. A later one keeps what the write phase wrote and says so: a new
      pin and its key are a consistent state, and the next run finds them and writes
      nothing.

      | Refusal | What stderr holds |
      |---|---|
      | The host has no container runtime, or none that answers, or no Compose | The text of `ErrNoRuntime` (decision 47) |
      | The home holds no unit of the id | `<home> holds no unit of <id>: no remote artifact of that id is installed` |
      | The unit file differs from what install renders for the locked artifact | `the unit of <id> in <home> is not what install renders for the locked artifact: <what differs>: remove the plugin from each profile that names it and install it again` |
      | A container of the unit's name runs and is not this unit: another image digest, another network, a published port or another bind | `a container named <unit name> runs and is not the unit of <id> of <home>: <what differs>`. Nothing is started and nothing is stopped |
      | The runtime does not create the network as ADR-063 decision 24 has it | The error of the runtime, and that nothing was started |
      | The runtime does not start the unit, or the running container has another digest than the pinned one | The error of the runtime, or both digests |
      | A refusal that the S2b part of ADR-047 fixes for the kernel container or the network, as two containers that bind the `run/` of one home | The text of that part |
      | The service manager refuses, on a site that runs the systemd unit | Decision 48 |

      The list is open to the S2b part of ADR-047 in its seventh row and closed
      otherwise.
    - **Assumptions**, each read in no source and run on no runtime for this proposal:
      that the runtime attaches to a network a container that started with none; that
      Compose reports a container as running and the runtime reports the digest of its
      image, its networks, its published ports and its binds; and that an internal
      network is created as ADR-063 decision 24 needs. Step C3 of the exit proves each
      on the runtime of the clean machine (`ADR-063:683-694`). A behaviour that the
      runtime does not give stops the work on that point, and the owner is asked
      (ADR-063 decision 33).
    - Note of 2026-11-28 (the owner's answers of that date to questions Q16, Q17 and
      Q18 of the S2b part of ADR-047, its decisions 50 to 52). That part is proposed,
      and this note holds what `plugin start` takes from it once it is accepted.
      - Before it runs the fragment, `plugin start` reads a network of the unit name
        that already exists and refuses one that fails a network check of ADR-047
        decision 36: not internal, an address of the host in it, or a member that is
        neither the instance nor the kernel container of this home. That refusal
        starts nothing (ADR-047 decision 50).
      - After an attach that takes the kernel container out of the no-network mode,
        the command waits 5 s and then returns: the bound of ADR-047 decision 51, read
        in the Go resolver of the pinned toolchain. The sentence above, "it returns
        when the container runtime reports the container of the unit running", is
        read with that wait. A later attach does not wait.
      - A stopped container of an unchanged fragment is started again or replaced,
        and the checks are made on it as on any other (ADR-047 decision 52).
      - Not fixed yet, and due by a dated note here before `Start` merges: the words
        of the three refusals of a network, which the seventh row of the table leaves
        to that part and that part leaves here (ADR-047 decision 36), and the line
        that the command prints while it waits.
    - Note of 2026-11-28, the second set of answers of that date. It fixes the two
      points that the note above left, gives the count of commands after decision 72,
      and lists what is still not fixed.
      - **The words of the three refusals of a network.** ADR-047 decisions 36 and 50
        say what is refused and when, and leave the text here. Each refusal exits 1,
        is in the form of the fourth row of the table, and names the network, the
        point and what the run did:

        ```text
        a network named <unit name> exists and is not the network of the unit of <id> of <home>: it is not internal: <what the run did>
        a network named <unit name> exists and is not the network of the unit of <id> of <home>: the host holds the address <address> in it: <what the run did>
        a network named <unit name> exists and is not the network of the unit of <id> of <home>: <container name> is a member and is neither the instance nor the kernel container of <home>: <what the run did>
        ```

        `<what the run did>` is `nothing was started`, where the run started nothing,
        which is every refusal on a network that was read before the fragment ran
        (ADR-047 decision 50), and `the instance that this run started was stopped`
        otherwise (ADR-047 decision 36). No line is printed for the kernel container
        after a refusal. The text holds no command to run: `plugin start` trusts no
        object of the runtime by its name (ADR-047 decision 36), so it names no
        network for the operator to remove. With these three the seventh row of the
        table is closed for the network.
      - **The line of the wait.** After an attach that takes the kernel container out
        of the no-network mode, the command prints one line on stderr when the wait
        begins, through the writer of progress lines (decision 16), after the line of
        the instance:

        ```text
        waiting 5 s after the first attach of the kernel container <name>: its resolver reads the new network within that time
        ```

        The figure is the bound of ADR-047 decision 51 as the code holds it. The line
        `kernel container <name>: attached` follows when the wait ends, so the lines
        of the output keep their order. A later attach prints no such line. `Started`
        gains no field for the wait.
      - **Fifteen commands.** With decision 72 the row registers fifteen commands,
        and the sentence at the head of this decision is read with it.
      - **Not fixed yet,** and due by a dated note here before `Start` merges: the
        words of the other refusals that ADR-047 leaves to this part, which are a uid
        of the instance that the host sees as 0 or as the site user's (ADR-047
        decision 30), two running containers that bind the `run/` of one home
        (ADR-047 decision 33), and a point that the runtime does not report (ADR-047
        decision 36); where in the order above `aiopsctl` labels the directory of the
        instance on a host with SELinux, which the owner's answer of this set to
        question Q20 of the S2b part of ADR-047 has it do at every `plugin start`,
        and what it prints for it; and what the rendering of ADR-047 decision 32 for
        Podman, which by the answer to question Q23 of that part is found and run
        before that part is accepted, changes in the words above.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D13,
      with G3-D12 and G3-D39, of the plan of group 3 of ADR-063 decision 30). It fixes
      what the note of the second set of 2026-11-28 above leaves, before `Start` merges.
      - **The words of the other refusals.** Each exits 1, is in the form of the fourth
        row of the table, holds first-party words alone and nothing that the artifact
        or the runtime supplied but names and numbers, and ends with what the run did,
        as that note has it:

        ```text
        the instance of <id> runs as the uid <uid> on the host, which is <root|the site user's>: the instance that this run started was stopped
        two running containers bind <home>/run: <a>, <b>: nothing was started
        the container runtime does not report <point> of <object>: <what the run did>
        refused: <id> is denied with check 5: <reason>: nothing was started
        ```

        The last is the refusal of ADR-020 decision 46, made before anything starts.
        On Podman each point of ADR-047 decision 68 that a network of the unit name
        fails is named as that point, in the form of the three refusals of a network
        above; rootful Podman is refused by name with the text of `ErrNoRuntime`, `no
        container runtime: podman: rootful Podman runs no unit of remote code`; and the
        check of the image of ADR-047 decision 73 names both references where they
        differ.
      - **The order.** Step 1 is `state` of `Unit`, and a host with no container
        runtime ends there with nothing written. The write phase, under the lock,
        evaluates check 5 first (ADR-020 decision 46), then compares the unit file
        with the render byte for byte, then writes what the home lacks: the pair and
        the pin, the line of the endpoint table, then the label of ADR-047 decision 56
        on the directory of the instance, after its files, and the closed directories
        of ADR-047 decision 30. The run phase is `start` of `Unit`, which makes the
        checks of ADR-047 decision 36 before its attach and returns
        `launch.UnitRefusal`, the point, the object and what the run did with no text,
        which the command words with the lines above and those of the note of the
        second set (ADR-047 decision 38, its note of this date). Step 4 reads the
        digest back.
      - **The line of the label**, among the lines of the write phase, one per path
        that the phase labels: `<path>: labelled container_file_t`. A write or a read
        back of the label that fails starts nothing and names the path and the error.
      - **The kernel line on the host.** Where no kernel container of the home runs,
        the line gains the sentence that ADR-047 decision 44 asks for: `no kernel
        container of <home> runs on this container runtime: run "aiopsctl plugin start
        <id>" again once it runs; a kernel that runs on the host does not reach the
        network of a unit`.
      - **The line of the wait** is printed on Docker alone, after the attach that
        takes the kernel container out of the no-network mode, which `start` of `Unit`
        reports. On Podman no attach leaves that mode and the command does not wait
        (ADR-047 decisions 69 and 72), so no such line is printed there.
      Not chosen: the words fixed in the cases of `fixtures/commands/` alone, with no
      note, which leaves unmade the dated note that this decision makes due.
    - Note of 2026-12-08, decided under the owner's delegation of 2026-12-05 (lane C3 of
      the plan of group 3 of ADR-063 decision 30). The note of the second set of
      2026-11-28 has the line of the wait printed "when the wait begins, through the
      writer of progress lines", "after the line of the instance", and `Started` gain no
      field for it. `Start` makes the wait, so it writes that line through the writer of
      progress lines of its request when the wait begins, and the command prints the
      lines of `Started`, the paths and the notes of the write phase, the instance and the
      kernel container, once `Start` has returned. The command holds what `Start` writes
      through that writer and prints it after the line of the instance and before the
      line of the kernel container, so the lines keep the order of this decision; the line
      of the wait then reaches the terminal once the wait has ended, not as it begins.
      Not chosen: (b) the writer of the command's stderr passed to `Start` as it is, under
      which the line comes as the wait begins and before the lines of the write phase and
      of the instance, against the order; (c) every line of `plugin start` written by
      `Start` through that writer, under which the order and the moment both hold, but the
      lines of a write of the home leave the one printer of the command row
      (`plugins/command-plugin/plugin.go`, `changed`) and the library prints the result
      that it returns.
      The step by which the operator makes the network of the kernel container on
      Podman, which `plugin start` prints where it finds no kernel container of the home
      (ADR-047 decision 69, its note of 2026-12-07), comes the same way: `Started` names
      the target and not the container runtime, so `Start`, which reads the runtime
      through `state` of `Unit`, writes the step as one line through that writer, and
      the command prints it after the line of the instance and before the line of none.
      Not chosen: (b) a field of `Started` that names the runtime or the network, which
      changes `operations` 0.5 and its suite; (c) the command printing the step in every
      line of none, with the hash of its home, which names a step of Podman on Docker.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fifth
      review round of group 3, S2b report §4 (au) 9). Where step 3 made a new pair while
      the instance ran and the stop before the start fails, or an interrupt cuts it off,
      the new pair and the pin are kept and the instance runs on the old key; a later
      `plugin start` finds the pin and cannot see that. `plugin start` then exits 1 with
      the form that decision 73 gives `plugin renew-kernel`: the new credential of the id
      is kept and its instance was not stopped, with the error of the stop, and the
      instance holds the old key until it restarts, with the restart of its target to
      run, `docker restart <unit name>` or `systemctl restart <unit name>`. Not chosen: a
      later `plugin start` that finds an instance older than its pin, which needs a start
      time that the report of `Unit` does not carry, and so a change of `launch` 0.5.
    - Note of 2026-12-15, decided under the owner's delegation of 2026-12-05 (S2b report
      §4 (aq) 7). An instance that exits at once is refused with the point `not-unit` and
      `Found` `["not running", "exit status <N>"]`, the exit status read from the
      inspect of the container before the `rm -f` that removes it. The library words it
      `a container named <unit> is not the unit of <id> of <home>: not running, exit
      status <N>: <what the run did>`, and no longer says that the container runs. The
      last lines of the container's log are not carried: `UnitRefusal` holds no text,
      and the log is third-party text (the note of 2026-12-07 at this decision). Not
      chosen: a point of its own in `launch` 0.6 (`UnitRefusal`), a new constant where
      the library words the point; and the log tail, which widens the type against its
      contract.

46. **`Start` joins the `operations` definition in its next minor**, the minor after
    the version that `main` holds when the change merges, with `compatibleFrom: "0.1"`
    kept: for a consumer a new method, a new field and a new value of an outcome are
    additive changes (`07:547`). The suite revision rises (ADR-060 decision 10;
    `ADR-063:849-850`). The pull request that raises the minor regenerates the
    `requires` of the five command rows (ADR-060 decision 32, rule 4). The minor carries
    every change below, and no other change of the definition is planned by this part.

    | Change of the definition | What it is | Decision |
    |---|---|---|
    | The method `Start`, with `StartRequest` and `Started` | Below | 45 |
    | The error `ErrNotStopped` | Matches the error of a `Disable` or a `Remove` that kept its change and did not stop the unit | 49 |
    | `NewRequest.Runtime` | `inproc` or `remote`; empty is the default of the language | 50 |
    | A fifth outcome of a step of `plugin check`, `not run`, and `CheckReport.NotRun` | The steps that did not run for want of a container runtime. `Passed` keeps its meaning, no step failed, so a caller that must not pass without step 7 reads both | 53 |
    | The step `image` of `plugin verify`, and the outcome `not-run` of a `VerifyStep` | Beside `pass`, `fail` and `not-built` | 54 |
    | `Inspected.Image` | The image reference of remote code; empty for other code | 56 |
    | `Change.Unit`, for `Disable` and `Remove` | `stopped`, `not-running`, `left` or `not-stopped`, with the reason of the last; empty where the method stopped no unit | 49 |
    | `Home.Remote` | Per installed remote plugin id: whether the home holds its unit, its line of the endpoint table and its pin. The suite reads the writes of `Start` and the revocation of `Disable` through it, since it reads no file (decision 18) | 45, 49 |
    | The end of the refusals of `remote` in `Check`, `Pack` and `Install` | ADR-063 decision 17 lifts them (`ADR-063:366-367`). No type changes | |

    | Type | Fields |
    |---|---|
    | `StartRequest` | `Caller`, `Home` and `ID`, the plugin id |
    | `Started` | `ID`; `Outcome`, `started`, `restarted` or `running`; `Image`, the image reference by digest that the running container has; `Target`, `compose` or `systemd` (decision 48); `Kernel`, `attached`, `already-attached` or `none`, with the name of the kernel container; and `Change`, whose `Written` and `Notes` hold what the write phase wrote |

    `Smoke` and `Verify` keep their requests and results but for the step and the
    outcome above. The rows of the method table of decision 16 that change:

    | Method | Command (decision 30) | Writes the home under the lock | Gate entry point (ADR-060 decision 17) | Toolbox parts (decision 21) | Source |
    |---|---|---|---|---|---|
    | `Start` | `plugin start <id>` | Yes, in its write phase alone: the pin of the id with its key pair, where the pin is absent, and with question Q10 (a) the line of the id in the endpoint table, where the table lacks it | None | `Unit` | `08:1293`; `ADR-063:401-403`; decision 45 |
    | `New` | `plugin new <registry> <id> [--lang go\|python] [--runtime inproc\|remote]`, `plugin new connector` | No; writes the author's directory | None | `Template`; `Release` for a connector | Decision 50 |
    | `Check` | `plugin check <dir>` | No; with `--write`, the author's directory | `plugin check` step 7; for remote code also the remote handshake, inside step 5 (`ADR-063:334-336`) | As at S2a, and for remote code `Image` | Decisions 51 and 53 |
    | `Smoke` | `plugin smoke <dir> --against <release>` | No | For remote code: `plugin pack` and `plugin install`, on the throwaway home; boot, of the test-only profile; and the remote handshake inside that boot | `Build` for `inproc`; `Image`, `Unit` and `Boot` for `remote` | Decision 55 |
    | `Pack` | `plugin pack` | No; writes the layout | `plugin pack` | As at S2a, and for remote code `Image` | ADR-063 decision 61 |
    | `Inspect` | `plugin inspect <spec>` | No | None | None | Decision 56 |
    | `Verify` | `plugin verify <spec>` | No | For remote code the remote handshake, inside the step `suites` | `Build` and `Suite`; for remote code `Unit` and `Suite` | Decision 54 |
    | `Enable` | `plugin enable <row>` | Yes | Boot, on the changed profile | `Render` | Decision 52 |
    | `Disable` | `plugin disable <row>` | Yes | Boot, on the changed profile | `Render`; for a remote row `Unit`, after the lock is released | Decision 49 |
    | `Remove` | `plugin remove <id> --profile <p>` | Yes | Boot, on the changed profile | `Render`; for remote code `Unit`, after the lock is released | Decision 49 |

    The row of `Install` changes with the unit that install renders, in the S2b part of
    ADR-047.

    Rules every provider keeps, beside those of decision 17:
    - `Start` refuses an id for which the home holds no unit, with an error that
      matches `ErrRefused`, and starts nothing and writes nothing. With no home it
      returns an error that matches `ErrUsage` (decision 17).
    - Note of 2026-11-27: before it starts anything, `Start` evaluates check 5 on the
      installed artifact as boot does, with no signature verified: the kept files
      against the locked digest, the record against the kept manifest, the
      reserved-owner clause, and the recorded signer against the present `trust.yaml`
      for the id and the runtime `remote`. Where the check denies, it starts nothing,
      names check 5 and `plugin start` exits non-zero. It does not evaluate the tie of
      the entry `aiops/remote`, which needs the server binary (ADR-020 decision 46).
      The text of the refusal is this part's, as ADR-020 decision 40 asks.
    - **The lock.** `Start` is a method that writes the home, and decision 19 holds the
      lock "for the whole of each method that writes the home", through bounded steps
      only. A pull of an image has no bound. So `Start` holds the lock for its write
      phase alone: from before the checks that read the home, through the snapshot of
      decision 17 and the renames, to the removal of the snapshot. It takes the
      decision to write under the lock, on what it reads there, and never on what it
      read before. It releases the lock before the container runtime pulls or starts
      anything. Decision 19 gains a dated note that says so. A `plugin disable` that
      takes the lock between the two phases deletes the pin again; the instance that
      `Start` then starts opens no stream, and the next `plugin start` makes a new
      pair.
    - Neither write needs a submission or a restart, so `Start` answers no `Outcome`.
      The proxy reads the pin at every dial (ADR-063 decision 55). For the line of the
      endpoint table, see question Q10.
    - It passes on the error of decision 47 where the host has no container runtime.

    **Fake and suite** (decision 18). The fake takes from its config what it cannot
    compute without a container runtime, as it takes each signature verdict: the ids
    whose unit, endpoint and pin the home holds, the target of each, and what the
    runtime answers for each: started, already running, the outcome of the attach, a
    stop that fails, or no runtime. It records each call in order. The plugin subject
    of the suite takes the same from the launch fake's toolbox, whose parts `Unit`,
    `Image` and `Boot` answer from its config and record their calls (decision 47). The
    new suite revision adds a case for each rule that the methods can show:
    - `Start` of an id with no unit is refused, starts nothing and writes nothing;
    - `Start` of an installed id answers `started`, the image by digest and the outcome
      of the attach, once `attached` and once `none`;
    - a second `Start` answers `running` and starts nothing, and attaches a kernel
      container that is not attached;
    - `Start` of an id whose pin is absent writes the pin, which `Home` shows, while a
      second writer waits, and answers `restarted` where the instance ran;
    - `Start` of an id whose unit differs from the locked artifact is refused and
      starts nothing;
    - `Start` with no container runtime returns the error that names what the host
      lacks and writes nothing; `Start` with no home is a usage error; `Start` after
      release returns `ErrInactive`;
    - with question Q10 (a), `Start` writes a missing line of the endpoint table again;
    - with question Q14 (a), `Start` of an id whose target is systemd runs no fragment;
    - `Enable` of a remote row whose endpoint the table lacks, and of one whose pin is
      absent, is refused, writes nothing and submits nothing (decision 52);
    - `Disable` of the last enabled row of a remote plugin deletes the pin, submits and
      then stops the unit, in that order; with the submission rolled back the pin is
      back and no stop was called; with a stop that fails the files are kept, the pin
      stays deleted and the error matches `ErrNotStopped`; while another profile's
      enabled row names the plugin the pin is kept and `Change.Unit` is `left`; and
      `Remove` the same (decision 49);
    - each refusal of `New` in decision 50 writes nothing;
    - `Check` of remote code with no container runtime reports step 7 `not run`, holds
      no attestation and names the step in `NotRun`; with a manifest that check 9
      denies it reports step 7 `fail` (decision 53);
    - `Verify` of remote code with no container runtime reports `image` and `suites`
      `not-run` and does not pass; of an artifact with no verified signature it runs
      neither step (decision 54);
    - `Inspect` of remote code answers the image reference (decision 56).

    The fake passes the suite. The cases that need the files or a container runtime
    are T1 tests of `plugins/operations` and steps of the exit (decision 58).

    Note of 2026-11-28, the second set of answers of that date (decisions 72 to 75).
    The minor of this decision, or the minor after it where this one has merged, also
    carries what decisions 70 and 71 add: the method `RenewKernel` with
    `RenewKernelRequest` and `Renewed`, the error `ErrNotRestarted`, the fingerprint of
    the kernel's certificate in `Home.Remote`, and the field `Repository` in the
    request of `Smoke`. The sentence above, "`Smoke` and `Verify` keep their requests
    and results", is read with that field: the request of `Smoke` gains it, and its
    result does not change. The method table gains the row of `RenewKernel` as
    decision 70 writes it, and the row of `Smoke` gains `[--repository <repository>]`
    in its command and no toolbox part. The suite revision of that minor gains the
    cases of decisions 70 and 71. `operations` then holds twenty-five methods.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (lane D3 of
    the plan of group 3 of ADR-063 decision 30). The minor is 0.5, with suite revision
    8 (G3-D3). The statement of `aiops/operations` names the suite of `operations` with
    the halves that ran only where every case of the suite passed on the row (ADR-060
    decision 50), and check 10 detaches a row whose statement lacks it, so a case that
    the row fails, marked as expected to fail or not, takes the row out of every
    `aiopsctl`: run on `a02a19a` with one case of `Run` skipped on the row, each command
    of `TestRunUsage` exited 1, the row `operations` detached under check 10 with "the
    attestation lacks the suite revision of operations". So the
    cases of this decision and of decisions 70 and 71 are written with the minor in a
    part of the suite that its run does not attest, `RunRemote` beside `Run`, which the
    fake passes from the minor and the row runs with each case marked until its code
    lands. Each case joins `Run`, and the suite revision rises with it (ADR-060 decision
    10), in the commit whose code makes the row pass it, so every case is in `Run` when
    group 3 merges. Revision 8 adds `Start` and `RenewKernel` to the case of a released
    provider. Not chosen: the cases in `Run` from the minor with the row's cases
    marked, which detaches the row as above; and the cases written by each lane with
    its code alone, which leaves the fake's answers with no case before they are built.

47. **The container runtime is reached through `Tools`, and only there.** At `bbfd839`
    the one place where `aiopsctl` runs a container runtime is the builder, a part of
    `Tools` (`internal/builder/image.go:417`; `sdk/def/launch/v0/toolbox.go:46-49`).
    S2b follows it. `launch` gains at S2b a minor with a raised suite revision
    (`ADR-063:351-352`), and that minor adds to `Tools` the three parts below and to
    two parts a second form. `cmd/aiopsctl` implements each.

    | Part | What it does | Called by (decision 16) |
    |---|---|---|
    | `Unit`, new | For a home and a plugin id, one of four actions on the unit that install rendered. `state`: the target (decision 48), whether the container of the unit runs, the digest of its image, its networks, published ports and binds, its address on the network of the instance, and whether the kernel container of the home is found and attached. `pull`: the image of the unit, by its digest. `start`: creates the network, starts the instance and attaches the kernel container. `stop`: stops the instance | `Start`, `Disable`, `Remove`, `Verify`, `Smoke` |
    | `Image`, new | Builds the plugin image of a plugin directory from its build file on the container runtime and returns it as an OCI layout with the digest of its manifest (ADR-063 decision 61). For a Go plugin it compiles the binary first (decision 51). The name of the file, the build context, the export and the digest are the S2b part of ADR-047 | `Pack`; `Check`, in step 7; `Smoke` |
    | `Boot`, new | Pulls the image of a release by digest, boots a profile of a home on it in the container form of ADR-047 decision 15, with no network, reads each row's state and what it waits for from `run/status.json`, and stops and removes the container | `Smoke` |
    | `Suite`, the form for the runtime `remote` | Starts the subject and runs the embedded binary that drives a remote process, which the S2b part of ADR-044 names. In `plugin check` the subject is the `entrypoint` of the manifest, started once as a local process for steps 4 and 5, with a socket in a directory of mode 0700 that the part made (`ADR-063:369-374`); the part starts and stops it, and the binary only dials. In `plugin verify` the subject is the container of question Q15 | `Check`, in steps 4 and 5; `Verify` |
    | `Generate`, the form for a Python plugin | Runs `aiops-sdk manifest` (decision 51) | `Check`, in step 2 and with `--write` |

    - In `aiops` each answers `ErrNotCarried`, as every part of `Tools` does (decision
      21; `sdk/def/launch/v0/toolbox.go:20`). So no server process starts or stops a
      unit, builds an image or boots one, whoever consumes `operations` there: the
      kernel never launches or stops a plugin process (`08:447`, `:1293`), and from S6a
      `plugin-manager` consumes `operations` in a server process (decision 15).
    - **The program.** The container runtime is the program `docker` on the search
      path of the invocation, the program that the builder runs today
      (`internal/builder/image.go:417`). Compose is its subcommand `compose`. A runtime
      that takes the same commands under that name qualifies. No flag and no variable
      names another program at S2b. Decision 57 holds the licence gate of both.
    - **`ErrNoRuntime`.** The same minor adds the error `ErrNoRuntime` to `launch`. A
      part that needs the container runtime returns an error that matches it where the
      host has none or none that answers, and `Unit` also where the host has no
      Compose. Its text names what the host lacks, as ADR-063 has `plugin check` name
      it (`ADR-063:382-384`): `no container runtime: <program>: <error>`, with the
      program that the part ran, `docker` or `docker compose`, and the error of that
      run. A command decides on the error and prints the text:

      | Command | On `ErrNoRuntime` |
      |---|---|
      | `plugin start`, `plugin smoke`, `plugin pack` of remote code | Exit 1 with the text; nothing written |
      | `plugin check` of remote code | Step 7 is `not run` (decision 53) |
      | `plugin verify` of remote code | The steps `image` and `suites` are `not-run`, and the command exits 1 (decision 54) |
      | `plugin disable`, `plugin remove` of remote code | The change is kept, the unit is `not-stopped`, and the command exits 1 (decision 49) |

    - `TemplateRequest` gains the field `Runtime` (decision 50), and `SuiteRequest` the
      runtime that a suite runs in.
    - **One minor or two.** The same minor of `launch` may carry the consumer-bound key
      of ADR-063 decision 57, which is of group 2 of ADR-063 decision 30, while these
      parts are of group 3. Where group 2 merges first, the parts arrive in the minor
      after it. Each change is additive, `compatibleFrom: "0.1"` is kept in both, and
      nothing in this part needs the two to share a number.
    - The tables of decision 21 gain each part and each form above.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D2,
      G3-D6, G3-D10, G3-D37, G3-D39, G3-D40 and G3-D42 of the plan of group 3 of
      ADR-063 decision 30).
      - **The minor.** Group 2 merged first and took `launch` 0.3 and 0.4, the second
        for `SidecarsRecheck.Reported` (ADR-041 decision 18, its note of 2026-12-06).
        By "the minor after it" the parts of this decision arrive in one minor, 0.5,
        with `compatibleFrom: "0.1"` and suite revision 5: `Unit`, `Image` and `Boot`;
        the fields `Runtime`, `Against`, `Image`, `RunnerImage`, `Home` and `ID` of
        `SuiteRequest`; `TemplateRequest.Runtime`; `ManifestSummary.Entrypoint`; and
        the errors `ErrNoRuntime`, `ErrNoImage` and `ErrNoRun`. The plan of the group
        named that minor 0.4, after a 0.3 of group 2; the number follows the rule of
        this bullet, and nothing else of the plan changes with it. Not chosen: two
        minors, with the fields of `plugin verify` later, which regenerate every
        manifest that names `launch` twice; and the parts folded into a minor of group
        2, which merged first.
      - **The programs on Podman.** On every runtime `aiopsctl` runs `docker` and
        `docker compose` against the socket of the invocation. Where the server
        reports the component `Podman Engine`, it also runs `podman`, for the reads of
        ADR-047 decision 68, the connect of its decision 69, the image of its decision
        73 and the kernel network of `Boot` below. Not chosen: `podman` and `podman
        compose` alone, which no run holds and which change the one program on Docker;
        and `docker` alone, which cannot read the fields of decision 68 or
        `ImageDigest` with `RepoDigests`, which are Podman's own.
      - **The text of the three errors.** `no container runtime: <program>: <error>`
        and the reasons of decisions 84 and 85 name the program, and the part in
        `internal/container`, the toolbox package that runs the runtime, adds that
        name. No file under `sdk/` names `docker`, `podman` or another name of the
        register entries of the runtime (ADR-054 decision 52); the fields of `Unit` for
        Podman take neutral names. Not chosen: `sdk/def/operations` as a place of the
        entry, against ADR-054 decision 52.
      - **`Unit` reports in `state` and checks in `start`.** `state` reports the facts
        of ADR-047 decision 38, with the fields of its decision 68 on Podman, and
        judges nothing. `start` reads a network of the unit name that exists, runs the
        fragment or the service manager, makes the checks of ADR-047 decision 36 on the
        network and the container (the digest, the user, the one bind, the uid that the
        host sees, the members), and attaches the kernel container only when they
        pass. A failed check returns `launch.UnitRefusal`: the point, the object and
        what the run did, with no text; the command words it (decision 45, its note of
        this date). `start` also reports whether its attach left the no-network mode,
        so the wait of decision 45 is made on Docker alone. Not chosen: `Unit` reporting
        alone, with the library judging the facts after `start`, the option C-5 (a) of
        the review of the plan, under which the attach happens inside `start` before
        any check, against ADR-047 decision 36; and a fifth action `attach`, against
        the four actions of this decision.
      - **`Boot` takes an action**, as `Unit` does. `start` pulls the image of a
        release by digest and boots the profile in the container form of ADR-047
        decision 15; `state` reads `run/status.json`; `stop` stops and removes the
        container and what `start` made. `BootRequest` and `BootState` are types of the
        minor. On Docker the kernel container starts with no network. On Podman `start`
        first creates the network `aiops-kernel-<hash>` of ADR-047 decision 69 for the
        throwaway home and starts the kernel container on it, and `stop` removes it, so
        step 5 of decision 55 can attach it. Not chosen: one call that boots, reads and
        removes, with `Start` called from a second goroutine, which races on when the
        container exists; and `Boot` attaching the kernel itself, which moves the attach
        out of `Unit`.
      - **`Image` runs `docker buildx` alone.** Where `buildx` cannot build against the
        socket of the invocation, as against Podman's compatible API, it returns
        `ErrNoRuntime` naming `docker buildx` and its error, so an author on Podman
        alone cannot pack. Not chosen: `podman build` and `podman save` as a second
        build program; and a refusal of `pack` and `smoke` on Podman by name.
      - **`Generate`'s Python form** and the program `aiops-sdk` are group 4's (ADR-063
        decision 30, its note of this date). Group 3 builds no form of `Generate`, and
        `GenerateRequest` gains no type. Not chosen: that form built in group 3 against
        a stand-in program, whose command line no text fixes (decision 59).
    - Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (lane V3 of
      group 3, S2b report §4 (ao) 1 and 5). `launch` 0.5 also carries
      `UnitReport.Held`, which `pull` sets where the runtime held the image of the unit
      under its reference before the pull, and `UnitRequest.RemoveImage`, with which
      `stop` also removes that image; `Unit` keeps its four actions. On Podman the
      runner container of `Suite` runs through `podman`, since the docker client
      refuses the mapping that keeps the user (decision 80). Not chosen: a fifth action,
      against this decision.

    Note of 2026-12-11, group 4, decided under the same delegation (G4-D42).
    `launch` goes to 0.5 after group 3's 0.4: `ManifestSummary` gains
    `Manifest`, a `json.RawMessage` written by boot's toolbox from its strict
    reading of `plugin.yaml`, so that the operations library reaches `boot`'s
    reader only through this part's `ReadManifest` and never imports `boot`; the
    launch fake answers it from its config, the suite revision rises, and every
    manifest that names `launch` is written again by plugingen. Not chosen: the
    library decoding `plugin.yaml` itself, which makes a second reader; and
    `internal/authoring` writing the JSON beside the report, which puts library
    output into a `Tools` part that has no such contract.

    Note of 2026-12-11, group 4, lane D4 (G4-D42, G4-D43). The minor is 0.6, with
    `compatibleFrom: "0.1"` and suite revision 6: group 3's `launch` 0.5 already
    carried the parts of this decision (its note of 2026-12-07 above), so the
    manifest as read is the minor after it, as `operations` 0.5 added
    `NewRequest.Runtime` before it. `boot` writes the form with one function over
    `boot.Manifest`, and `Manifest.Summary` fills the field from it: the keys as
    `plugin.yaml` names them, an absent optional field left out — an empty string
    and a false `instantiable` read as absent — every set as the reader left it,
    sorted, and `configSchema` as parsed. The launch suite gains `launch.O15`, which
    holds the toolbox's answer to that reading, field by field and byte for byte, and
    the fake answers it from a `Box` of the suite. Not chosen: `encoding/json` of
    `boot.Manifest`, which has no tags and would write Go field names.

    Note of 2026-12-12, group 4, lane W4. The first note of 2026-12-11 above that
    raises the minor, G4-D42's, reads `launch` 0.5; the minor that landed is 0.6, as
    the note of 2026-12-11 that follows it, lane D4, records, because group 3's 0.5 already
    carried the parts of this decision. No decision moves, and the earlier text is read
    with this note.

    Note of 2026-12-15, decided under the owner's delegation of 2026-12-05 (S2b report
    §4 (aq) 15). `launch` 0.6 also gains `SuiteResult.OwnFailed`, the failed tests of the
    plugin's own tests under `-race`, apart from `SuiteResult.Failed`, which holds the
    failures of an activation of a remote process or of an obligation. Step 4 of
    `plugin check` words `Failed` as `failed` and `OwnFailed` as `failed under -race`,
    keeping one `SuiteResult` with no name as ADR-044 decision 33 has it; no launch suite
    case is added and the suite revision stays 6. Not chosen: a `Own bool` field of
    `SuiteResult` with two results, which would contradict the one unnamed result of
    step 4; and a prefix of the failed entries, which would change the test ids of the
    report.

#### The systemd target, and the stop of a unit

48. **On a site that runs the systemd unit, `aiopsctl` does what question Q14 decides.**
    The lines are in gap 7: `08:1293` gives that target a start command of the service
    manager, `08:398` has one "exact command" printed, `07:1195` has `plugin disable`
    stop the unit on any target, and ADR-063 decision 50 builds and runs both targets.
    With the recommended answer, Q14 (a):
    - **The target of an id is found on the host, not stored.** Install renders both
      unit files for every id, and they name the same container, so one runs at a time
      (the S2b part of ADR-047). The target of an id is `systemd` where the service
      manager of the host holds a unit of the unit's name, and `compose` otherwise. A
      host with no service manager of that kind has the compose target. `Unit` asks the
      service manager through its program `systemctl`.
    - **The first start is the operator's**, with `systemctl enable --now` and the path
      of the unit file, as `08:1293` writes it. `aiopsctl` neither enables nor disables
      a unit in the service manager: which target a site runs, and whether a unit
      starts with the host, stay the operator's, as removing a unit from an
      orchestrator does (ADR-063 decision 68).
    - **`plugin start <id>` on that target** runs the write phase of decision 45 as on
      every target, since it is the one command that makes a credential again. It never
      runs the compose fragment there. It starts the unit through the service manager
      where the unit is not active, starts it again where the write phase made a new
      pair, attaches the kernel container, and prints the lines of decision 45. So the
      command that `plugin enable` prints is true on both targets.
    - **`plugin disable` and `plugin remove`** stop the unit through the service
      manager (decision 49) and leave it enabled there. A host that restarts then
      starts an instance whose credential is revoked: it opens no stream (ADR-063
      decision 55), and the inventory of S6a flags it (`07:1195`).
    - **Rights.** `aiopsctl` runs as the site user (decision 17). Where the service
      manager refuses that user, the command exits 1 and prints the command of the
      service manager that it ran, for the operator to run with the rights that the
      unit asks. What `plugin start` wrote before that stays written, and what `plugin
      disable` revoked stays revoked.
    - **Assumptions**, read in no source and run on no host for this proposal: that the
      service manager answers whether it holds a unit of a name and whether that unit
      is active, and starts and stops it by name. The job of ADR-063 decision 50 that
      runs the systemd unit proves each, with the cases of decision 58.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D30 and
      G3-D10 of the plan of group 3 of ADR-063 decision 30). `Unit` asks the service
      manager through `systemctl show`, `start`, `stop` and `restart` of the unit name,
      and on Podman reads the runtime with `podman` as decision 47 has it (its note of
      this date). For the rootless Podman of the site user, root copies `podman/<unit
      name>.service` into the manager's own directory as `<unit name>.service` and
      turns lingering on with `loginctl enable-linger <site user>` (ADR-047 decisions
      70 and 71). A rule of the policy of the service manager by which the site user
      may start, stop and restart `remote-plugin-*.service`, and a rule of the sudo
      policy narrow enough for the steps of root alone (the install of the unit file
      into the manager's directory, `systemctl daemon-reload`, `systemctl enable --now`
      and `loginctl enable-linger`), are an operator's setup, which no file of the
      project installs on a host. The systemd job of ADR-063 decision 50 writes both,
      so that its test runs as the site user in one process, and the refusal path of
      this decision, exit 1 with the printed command, keeps its case. Not chosen:
      `aiopsctl` or the test run as root, which defeats the checks of the uid; and a
      test split into phases with the steps of root made by the recipe between them,
      which splits the test and its count.

      Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (finding
      22 of the review round of group 3, S2b report §4 (aq)): a user who may install a
      unit file into the manager's directory and enable it may run any command as root
      through that unit, so no rule of the sudo policy that admits those two steps is
      "narrow enough for the steps of root alone". The rule that the systemd job writes
      is a convenience of its throwaway machine, and no setup that the project
      recommends to an operator: there root makes the steps, or a helper of the
      operator's that checks the unit file. The job's rule matches each list of
      arguments as one regular expression (sudo 1.9.10 and later), so that no argument
      spans words: the form with `*` admitted an install of any file into any
      directory, a file of the sudo policy among them, and an enable of any further
      unit. The case `TestSystemdUnitsSudoRule` holds the refusals in the machine. Not
      chosen: a root-owned helper of the job that copies only the rendered unit of a
      site, which the cases of rows 9 and P4-UNIT, whose units are not rendered by
      install, could not use.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 5). The unit name is a function of the
      id alone (ADR-047 decision 46), so the service manager may load the unit of the id
      that root copied from another home of the host. On the systemd target `Unit` `start`
      asks the service manager to start the unit only where the file that it loaded, by
      `FragmentPath`, holds the bytes of the unit that install rendered beside the
      fragment of this home, `podman/<unit name>.service` on Podman, which root copies
      under the unit name; another file is refused, naming both paths, with nothing
      started or removed. Not chosen: a match on the bind that `ExecStart` names, which
      the quoting of the service manager and of the mount make unsure for a home of every
      character; and no check, under which the start of another home runs the site's unit
      on the site's home and then removes its container.

49. **`plugin disable` and `plugin remove` stop the unit after the change is kept, and
    outside the lock.**
    - **When.** Only where they revoke: when no enabled row of any profile of the site
      names the plugin once the change is made (ADR-063 decision 68). That is read
      under the lock, before any write, from the render of the changed profile, which
      decision 17 already makes, and from a render of each other profile of the home.
      While a row of the plugin stays enabled, in another profile or in this one under
      a later layer that overrides the change, they delete no pin and stop nothing, and
      `Change.Unit` is `left`.
    - **The order** is revoke, unload, stop (`ADR-063:419-421`, `:520-523`).
      1. Under the lock: the checks of decision 17, then the snapshot, which holds the
         pin. The pin is deleted with the other changes of the method, before the
         submission.
      2. The submission, which unloads the proxy and ends its session.
      3. Where the outcome restores the files (decision 17), the pin is back with them,
         the revocation did not happen and the unit is not stopped.
      4. Where the outcome keeps the files, the snapshot is removed and the lock is
         released. That is every row of the table of decision 17 that reads "Kept": a
         final result `passed`, `not-running`, and the outcomes whose verdict is
         unknown. The pin stays deleted in each, so the revocation stands.
      5. Then the method stops the unit through `Unit`, with no lock: a stop waits for
         the runtime, and a holder holds the lock through bounded steps only (decision
         19). `Remove` stops the unit before it deletes the files that install
         rendered.
    - **A stop never undoes the revocation.** It runs after the snapshot is gone, so no
      failure of the stop restores the pin, and none turns a kept change into a
      refusal.
    - **Outcomes.** `Change.Unit` is `stopped`; `not-running`, where no container of
      the unit ran; `left`; or `not-stopped`, with its reason: no container runtime
      (`ErrNoRuntime`), an error of the runtime, or a refusal of the service manager
      (decision 48). In a server process `Unit` answers `ErrNotCarried`: nothing is
      stopped, `Change.Notes` says that the unit is stopped only by the command run on
      the host (`07:1195`), and that is no error.
    - **Exit and text.** `stopped`, `not-running` and `left` exit as the submission
      does (decision 17). `not-stopped` returns the `Change` and an error that matches
      `ErrNotStopped`, and the command exits 1 after the lines of the submission:

      ```text
      aiopsctl: plugin disable: operations: the row <row> is disabled and the credential of <id> is revoked; its unit was not stopped: <reason>: run "<stop command>"
      ```

      `<stop command>` is the stop of the target by the unit's name: `docker stop <unit
      name>` on the compose target and `systemctl stop <unit name>` on the systemd
      target. For `plugin remove` the line begins `aiopsctl: plugin remove: operations:
      <id> is removed from <p> and its credential is revoked`. The kernel refuses the
      stream of such an instance whatever it does (ADR-063 decision 55).
    - Decision 17 gains a dated note at "Order and snapshot": for a remote row the stop
      of the unit follows the removal of the snapshot and the release of the lock.

#### The templates

50. **`plugin new` gains the language `python` and the flag `--runtime`.** The CLI spec
    of decision 30 reads `plugin new <registry> <id> [--lang go|python] [--runtime
    inproc|remote] [--contrib]`; the connector form does not change.

    | Form | What it writes | Source |
    |---|---|---|
    | `plugin new <registry> <id>`, with or without `--lang go` and `--runtime inproc` | The Go template of S2a, unchanged | ADR-063 decision 60; ADR-060 decision 24 |
    | `plugin new <registry> <id> --lang go --runtime remote` | The remote Go form of decision 51 | ADR-063 decision 60; `07:1556` |
    | `plugin new <registry> <id> --lang python`, with or without `--runtime remote` | The Python template of decision 51 | `07:1213`; `ADR-063:448-451` |

    - `--lang` defaults to `go`, as at S2a (`plugins/command-plugin/plugin.go:89`).
      `--runtime` defaults to `inproc` for Go, so the S2a form is unchanged (ADR-063
      decision 60), and to `remote` for Python, its one runtime: "A Python plugin is
      always remote" (`07:1203`).
    - The remote forms exist for each registry marked `contrib` (`ADR-063:448-449`),
      which at S2b are `echoers` and `stampers` at `0.2` (ADR-063 decisions 14 and 48).
    - `New` refuses, with exit 1 and before the first write, as every refusal of `New`
      comes (`plugins/operations/internal/operations/author.go:31-34`): `--lang python`
      with `--runtime inproc`; a remote form of a registry that is not marked `contrib`,
      which at S2b is `commands`, a registry with no remote contribution (`00:222`;
      decision 1); and a language or a runtime outside the two of its flag. The text
      names the registry or the value, and the forms that exist.
    - `--contrib` writes the `contrib` id owner in every form (`07:1533`; `08:409`).
    - `plugin new connector` reads neither flag: a pack has no code and its `runtimes`
      is empty (`07:134`), and at S2a it reads no `--lang`
      (`plugins/operations/internal/operations/author.go:39`).
    - `NewRequest` and `TemplateRequest` each gain the field `Runtime`, in the minors of
      decisions 46 and 47.
    - Every form needs `aiopsctl` and nothing else (`07:1533`): the templates are
      compiled into `aiopsctl` (`07:1556`), and writing the Python template runs no
      Python.

    Note of 2026-12-11, group 4, decided under the same delegation (G4-D49).
    `--runtime` defaults to empty in `command-plugin` and the library sets
    `inproc` for `go` and `remote` for `python`, so one rule serves every caller
    and the fake, and exit step P1, "plugin new stampers <id> --lang python", is
    not refused; an O13 case covers each language without the flag, and the help
    golden of `plugin new` names the empty default. Not chosen: a per-language
    default inside `command-plugin`; and keeping a flag default of `inproc`,
    under which step P1 is refused.

    Note of 2026-12-11, group 4, lane D4 (G4-D49), on the same delegation. The rule
    lands in the library and `command-plugin` prints it: `--runtime` defaults to empty,
    `New` answers `inproc` for `go` and `remote` for `python`, and the help golden of
    `plugin new` names `--lang go|python`. The cases are `operations.O43`, the three
    refusals, and `operations.O44`, the Python template of echoers, which waits for T4;
    they stand beside `Run` until each passes, rather than inside `operations.O13`,
    whose body keeps its case "a language with no template" on `rust`, because a case
    of `Run` that the row fails takes the suite out of its statement (ADR-060 decision
    50). Not chosen: the cases inside `O13`, as this note first had them, which void
    the statement.

51. **What each remote template writes, and what builds it.** Both write a plugin of
    one registry that declares `scope: [process]` (ADR-063 decision 54, reading 1) and a
    bundle of exactly one row, disabled (`08:393`; ADR-063 decision 67).

    | File | The remote Go form | The Python template | Source |
    |---|---|---|---|
    | The plugin code | The files of the Go template: the same plugin package, with one stub per method of the definition | A package whose `__main__.py` holds one class per contribution, marked with `@contributes`, each method a stub that fails as "not implemented", and the call of `serve()` when it is run as the program | `07:1560-1561`; ADR-063 decision 60; `07:1208`, `:1211`, `:1216-1232` |
    | The program that the unit starts | `cmd/<name>/main.go`: a `main` that serves the package's `Plugin` value through `sdk/remotehost` and holds nothing else, so that value is the one that passes the suite in both runtimes | The package itself | ADR-063 decision 60; `07:1198`; `07:148` |
    | The hand-written manifest half | `plugin.yaml`, with `runtimes: [remote]` and the `entrypoint` below | `plugin.toml`, with the `entrypoint` below; no `plugin.yaml`, which `aiops-sdk manifest` writes | ADR-063 decision 60; `07:148`, `:1210`, `:1213` |
    | `entrypoint` | `./<name>` | `python -m <package>` | `07:148`, `:160`; the S2b part of ADR-048 |
    | Dependencies | `go.mod`, which requires the SDK module, the test kit and the two remote modules | The file that names `aiops-sdk` as the one run-time dependency of the plugin, and the testing part of `aiops-sdk` with its test runner for the template's test, which no plugin image needs (`ADR-063:433-436`), in the form that ADR-041 fixes | `07:51`, `:1566`; `ADR-063:822-825` |
    | The test | `plugin_test.go` of the Go template | `tests/test_<package>.py`, which runs the suite through `aiops_sdk.testing.host()` | `07:1562`; `07:1212`, `:1236-1243` |
    | The image | The build file: no base image and no build stage. It copies the one static binary that the toolbox compiled to `/<name>` and sets the working directory `/` | The build file: a base image by digest, read under ADR-063 decision 35 before the template merges; the package, and `aiops-sdk` with its run-time dependencies | `ADR-063:455-459` |
    | The rest | `bundle.yaml`, `fixtures/`, `README.md` with the row snippet, `LICENSE` and a CI workflow, as the Go template has them | The same, with a CI workflow that sets up the interpreter where the Go one sets up the toolchain | `07:1564-1566`; `07:1213` |

    - **The Python package name.** `<package>` is the owner and the name of the plugin
      id joined by an underscore, with each hyphen written as an underscore: the id
      `acme/stamper-utc` gives `acme_stamper_utc`. With the two segments it is no
      reserved word of the language, and it is the form of the sketch of `07:1216`. The
      Go package name keeps its rule, the name without the hyphens
      (`templates/templates.go:66`).
    - **Who compiles the Go binary.** The toolbox does, with the author's Go toolchain,
      which a Go plugin needs for its check in any case (`07:1536`). An `entrypoint`
      whose first word is `./<name>`, in a plugin directory that holds a `go.mod`,
      names the main package `./cmd/<name>` of that module.
      - For step 4 of `plugin check`, `Suite` compiles that package into a temporary
        directory and starts the binary there in the place of the first word, with the
        other words as its arguments (`ADR-063:369-371`; ADR-063 decision 54, reading
        5). Any other first word is started as written.
      - For the image, `Image` compiles the same package as one static binary for
        Linux and the architecture of the container runtime, and the build file copies
        it. The build file has no build stage, so "it names no base image"
        (`ADR-063:456-458`) holds, and no toolchain image is read or fetched.
      - `plugin check` without `--write` writes nothing into the author's directory
        (`plugins/operations/internal/operations/author.go:28`), so the binary of step
        7 is compiled outside it. Where the build file then finds it, in a build
        context that the toolbox assembles, is fixed with the build file by the S2b
        part of ADR-047 (decision 59).
    - **How step 2 runs `aiops-sdk manifest`.** `aiopsctl` reads no key of
      `plugin.toml` and parses no Python (`ADR-063:381-382`): a directory that holds the
      file `plugin.toml` is a Python plugin.
      - `Generate` runs the program that the variable `AIOPS_SDK` of the invocation's
        environment names, or with none `aiops-sdk` on its search path, with the
        command `manifest`.
      - Without `--write` it has the command write into a temporary directory, and
        step 2 compares that document with the committed `plugin.yaml`, both read by
        the one reader (decision 22). It fails on a difference and on a missing
        `plugin.yaml` (`07:1575`).
      - With `--write` it has the command write `plugin.yaml` in the plugin directory.
        That is all that `plugin check --write` writes on a Python plugin: the two
        generated tests of decision 23 are Go.
      - Where the program is not found or does not exit 0, step 2 is `fail`, with one
        diagnostic of check `2`: `aiops-sdk manifest: <program>: <error>: install
        aiops-sdk, or set AIOPS_SDK to its command`. It is no `not run`: a Python
        author needs `aiops-sdk` (`07:51`).
      - `plugin check` makes two calls of the command and no other: one that names the
        plugin directory and writes its `plugin.yaml`, and one that names the plugin
        directory and a path to write the document to, and leaves the directory as it
        was. The command line of `aiops-sdk` is the Python SDK's, whose scope ADR-041
        fixes (`07:1203`; ADR-063 decision 18), and no proposal fixes it yet (decision
        59).
    - **The state after `plugin new`.** The remote Go form, after `plugin check
      --write`, compiles and holds a `requires` with `remoteProtocol` and `definitions`
      and no `pluginApi` (ADR-063 decision 60; ADR-048 decision 12). The Python template
      holds its `plugin.yaml` after `aiops-sdk manifest` (step P1, `ADR-063:656-659`).
      Each then passes steps 1 to 4 of `plugin check` and fails at step 5 with exactly
      one line per failed obligation of the suite (`07:1575`; ADR-063 decisions 19 and 27),
      step 5 run in the runtime `remote` (`ADR-063:368-374`). That state needs no
      container runtime.
    - **The template job** generates a plugin from every template and asserts that
      state (`07:1568`; `ADR-063:451-452`, `:986`): at S2b the three Go templates, the
      remote Go form and the Python template of `echoers` and of `stampers`, and the
      connector template. Steps 4 and 5 of a remote plugin need the suite binary of a
      release build, so the job runs the `aiopsctl` of the test release, as the
      connector case does today (`ADR-063:1000-1001`). It also holds a Go toolchain and
      the Python interpreter with `aiops-sdk` and its testing part.
    - The keys of `plugin.toml`, whether `plugin.yaml` carries `entrypoint` and its
      grammar are the S2b part of ADR-048 (`ADR-063:833-836`). The names of the Python
      base classes, of their methods and of the fixture are fixed with the Python parts
      at S2b (`07:66` R8; `ADR-063:822-825`). The name and the format of the build file
      are the S2b part of ADR-047 (ADR-063 decision 61; `ADR-063:826-827`). The
      templates write each in the form that those parts fix.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D17,
      G3-D35 and G3-D36 of the plan of group 3 of ADR-063 decision 30).
      - **The manifest and the version that the `main` passes to `Serve`.** `plugin.go`
        of the plugin package embeds `plugin.yaml` in an exported variable, under the
        marker `//kernelcheck:allow-var` with its reason, and `cmd/<name>/main.go`
        passes it to `remotehost.Serve(ctx, plugin, version, manifest, adapter)` with
        the version that the template writes from `plugin.yaml` as a constant; `plugin
        check` and `Identify` catch a drift. The `main` ends its context on a
        termination signal with `signal.NotifyContext`, exits 1 when `Serve` returns an
        error, and holds nothing else. No file `manifest.go` is written, since step 3
        refuses every Go file at the root of a plugin but `plugin.go` (`07:34`). Not
        chosen: a `manifest.go` at the root, which step 3 refuses; a copy of
        `plugin.yaml` beside the `main`, which drifts; and a read of `plugin.yaml` at
        run time, which an image that holds the binary alone cannot serve.
      - **Step 3 on a remote Go plugin.** For a manifest whose `runtimes` holds
        `remote`, step 3 admits the `main` package at `cmd/<name>/`, where `./<name>`
        is the first word of `entrypoint`, with its imports of `sdk/remotehost` and
        `sdk/remote/def/<name>/v<N>`, and in that `main` alone `signal.NotifyContext`
        and `os.Exit`. Every other rule of plugin vet reads it as plugin code. A `cmd/`
        directory of an in-process manifest, a `main` at another path and those imports
        outside the `main` stay refused (`07:34`, its note of this date). The refusal of
        `signal.Notify` at `07:480` concerns `Apply`, which runs again in a shared
        process; the `main` is a process entry of its own. Not chosen: the `main` under
        `internal/cmd/<name>`, against the table above; and step 3 skipped for remote
        code.
      - **"A plugin directory that holds a `go.mod`"**, under "Who compiles the Go
        binary", is read as a plugin directory inside a Go module, which `go env GOMOD`
        run from that directory finds. `./cmd/<name>` is resolved from the plugin
        directory, for `Suite` and for `Image` alike, so a remote example of the root
        module, as `examples/echoer-remote`, and the test plugins of group 2 compile
        with no `go.mod` of their own. Not chosen: a `go.mod` of the example's own,
        which adds a module to those of ADR-063 decision 43; and a prebuilt binary in
        the tree, which the repository refuses.
    - Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (lane T3 of
      group 3 of ADR-063 decision 30; S2b report §4 (an) 6). "Fails at step 5 with
      exactly one line per obligation of the suite", under "The state after `plugin
      new`", is read for the remote Go form as one line per obligation that its stubs
      fail, each once. In the runtime `remote` the kernel side meets two obligations of
      each suite of S2b whatever the plugin does: it ends a call whose context is
      cancelled before the call leaves the kernel (`<registry>/cancel`), and drops the
      contribution of a released fiber from the registry (`<registry>/release`); the
      form passes those two and fails each other one once. Not chosen: stubs that fail
      the two on purpose, which no plugin code can do through the remote protocol; and
      the sentence held as written, which no run can meet.
    - Owner answer of 2026-12-15 (P1). The same rule applies to the Python
      template. Keep all five `stampers` cases. Only `register`, `stamp`
      and `stable` fail on the skeleton, once each. Neither `cancel` nor
      `release` is skipped. Do not report a passing case as a failure or
      change the CLI to print a line for every success.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the fifth
      review round of group 3, S2b report §4 (au) 7). The Go package of a plugin is its
      name without its hyphens, so a name that is a keyword of Go, as `select`,
      `default` or `range`, gives a package clause that does not parse, and no Go form,
      in-process or remote, compiles. `plugin new` refuses such an id before it writes
      anything, naming the id and the keyword, as it refuses a remote name that
      collides with a path of the form; the connector template, which writes no Go,
      takes it. Not chosen: another package name for such an id, as one with a suffix,
      which changes the rule of the package name.
    - Note of 2026-12-11, decided under the owner's delegation of 2026-12-05 (the
      seventh repair round of group 3, S2b report §4 (aw) 3). The grammar of the
      entrypoint admits a first word that begins with `/` (ADR-048 decision 28), and the
      note of 2026-12-07 above reads every main outside `cmd/<name>`, where `./<name>`
      is the first word, as plugin code. Where the manifest lists `remote` and no
      `cmd/<name>` matches the first word in that form, step 3 now answers one finding
      that names the form, `plugin.yaml: entrypoint <e>: the first word of a remote Go
      plugin is ./<name>, which names cmd/<name>`, and reads the main that the other
      form names no further, so that one wrong word is one finding and not the five that
      the import, layout and vet rules give it. A `cmd/` directory of an in-process
      manifest, a main at another path and those imports outside the main stay refused.
      Not chosen: the five findings as written, which name no form; and the first word
      of another form read as the main, which admits a program that step 4 and the image
      never run.

    Note of 2026-12-11, group 4, decided under the same delegation (G4-D24,
    G4-D37). The image of a Python plugin installs from `wheels/` in the plugin
    directory: the hashed run-time pins from `constraints.txt`, then
    `aiops-sdk==<v>` with `--no-deps`, then `pip check`, all with `--no-index`;
    the author fills `wheels/`, and `make` fills the example's from the
    wheelhouses. `internal/container`'s `Image` compiles nothing when the first
    word of `entrypoint` is not `./<name>`, and its context is the plugin
    directory without `artifact/` and without any directory that holds
    `oci-layout`. Not chosen: a package index URL in the `Containerfile`, though
    no index exists before L14; and a build argument or a second context, which
    `plugin pack` does not pass. The template's steps 4 and 5 assert their state
    on a release binary inside `TestTestRelease`, in an `expectfail.Run` block,
    as G3-D33 did for the remote Go form, while `TestTemplateJob` asserts steps
    1 to 3, so `make builder` keeps its PASS count of 7 and the test release is
    not built twice (G4-D37).

    Note of 2026-12-12, the first confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. The case of steps 4 and 5 of a generated Python
    plugin on a release binary, which the note of 2026-12-11 above places inside
    `TestTestRelease` in an `expectfail.Run` block, is not carried: `56cad7af` removed
    it, because the test release's version, `v0.2.0-s2a.test`, is no release of the SDK
    that the template's dependency files pin, which the release rule of ADR-041
    decision 34 refuses, and no other case runs those steps on a release binary. They
    run on the `aiopsctl` that the template job builds from this repository, whose SDK
    version is `0.0.0`, and `TestTemplateJob` asserts steps 1 to 3 alone; the claim of
    the note of 2026-12-11 and §4 (bc) 37 of the S2b report are read so, and no earlier
    dated line moves. Not chosen: keeping the case with the test release's `aiopsctl`,
    which refuses the pinned version before it writes the template; skipping steps 4 and
    5 in the template job, which asserts the state alone; and running the template job's
    `aiopsctl` against the suites of the test release, which names no release of this
    template.

    Note of 2026-12-12, the first confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. The check workflow of the Python template installs
    the test pins of `constraints-test.txt` under their hashes and the testing extra of
    `aiops-sdk` with its dependencies resolved from `wheels/`, and it runs `pytest tests`
    with `AIOPSCTL` naming the aiopsctl that the step before puts on the path. Before,
    the dependencies step installed the testing extra with `--no-deps`, read no
    `constraints-test.txt` and ran no test, so the template's own test never ran on the
    workflow's runner and the test pins had no consumer. Not chosen: dropping
    `constraints-test.txt` and the shipped test's claim that it runs on the runner; and
    leaving the test to `plugin check`, which runs the suite through the fixture and
    reads not the plugin's own test.

    Note of 2026-12-13, the second confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. `plugin check --write` proves the document it
    writes: it moves a committed `plugin.yaml` aside before it runs the program, and a
    program that exits 0 and writes no document fails step 2 in the words of this
    decision, with the committed document restored; the document that it wrote is read
    by boot's strict reader, whose diagnostics are step 2's. Before, the read-back asked
    only whether a file was there, and a stale `plugin.yaml` answered it. Both the
    manifest command at step 2 and the entrypoint at step 4 run with
    `PYTHONDONTWRITEBYTECODE=1` so neither writes `__pycache__` into the author's
    directory. The standalone `aiops-sdk manifest` also turns off bytecode writes
    while importing the plugin, with or without `--out` (G4-D13). This narrowing of
    the environment is listed for the owner at the release (S2b report §4 (bk)).
    Not chosen: a read-back by the size of the file or by a marker file, which proves
    no document; or relying on the caller to disable bytecode writes.

    Note of 2026-12-13, the third confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. The pending write reserves a private directory
    `.aiopsctl-manifest` beside the author's `plugin.yaml`. The original moves there
    by rename, not by copying to the system temporary directory: a rename back from
    a different filesystem can fail and a copy can change permissions. A failed
    command, missing output or invalid document restores the original; a fresh
    plugin keeps no failed output. On interruption or failed restoration a later
    write refuses to overwrite the reserved directory. After confirming that no
    writer is running, recover the saved `plugin.yaml` there before clearing it.
    The read-only form still creates nothing in the plugin directory.

    Note of 2026-12-13, the second confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. The step that runs the plugin's own test stands
    inside the branch of the Python form: a Go plugin and a connector have no test of the
    template to run, and the first round's step, placed after the branch, ran `pytest
    tests` in every form and exited 127 on the runner. The example's workflow is rendered
    from the template again, and a case holds each Go and connector workflow to no pytest
    step and the example's file to the template's. Not chosen: one workflow per language,
    which the branch exists to avoid (G4-D27); and a step conditional on the runner's
    matrix, which the template decides when it writes the file.

    Note of 2026-12-12, the first confirmation round of group 4, decided under the
    owner's delegation of 2026-12-05. `plugin check --write` asks the toolbox to
    generate every directory before step 1 reads it, and step 2 generates again and
    answers the diagnostics of that generation; before, the generation ran only for a
    directory that held a `*.go` file, so a Python plugin's `plugin.yaml` was never
    written, step 2 reported the diagnostics of no generation as a pass, and a stale
    `plugin.yaml` stayed. The Python form also reads back the document it asked
    `aiops-sdk manifest` to write, so a program that exits 0 and writes nothing fails
    step 2 in the words of this decision. Not chosen: leaving the toolbox's dispatch on
    `plugin.toml` to `plugin check`, which reads no key of the file and parses no
    Python, and so would need a second dispatch of its own; and returning the cached
    diagnostics of step 1's generation at step 2, which reports no generation that step
    2 did not make.
#### The refusals of `plugin enable`

52. **Each refusal exits 1 and leaves the home as it was** (decision 10; ADR-059
    decision 29). `plugin enable` of a remote row keeps its S2a form, `plugin enable
    <row> [--profile <p>] [--connect-wait <duration>] [--wait <duration>]`. `Enable`
    reaches no instance and no container runtime: its one toolbox part stays `Render`
    (decision 16), so "`aiopsctl` made no dial" holds by construction (step C2,
    `ADR-063:678-682`). A row is a remote row when it sits under the group of an
    installed artifact whose kept `plugin.yaml` lists the runtime `remote`, and its
    plugin id is that artifact's (ADR-047 decision 5; ADR-063 decision 41).

    | Refusal | Who decides it, and when | Files | Exit | What stderr holds |
    |---|---|---|---|---|
    | 1. The endpoint of the row's plugin is missing from the endpoint table | `aiopsctl`, under the write lock, among the checks that read the home, before the snapshot, any rename and any submission (decision 17; `ADR-063:408-410`) | Nothing written | 1 | The home, the plugin id, the row and the exact command that question Q10 gives |
    | 2. The home holds no pin of the row's plugin: its credential was revoked by an earlier `plugin disable` and not made again | `aiopsctl`, in the same checks, before any submission, as ADR-041 proposes | Nothing written | 1 | The home, the plugin id, the row and the exact command `aiopsctl plugin start <id>`, which makes a new credential (decision 45) |
    | 3. The instance did not answer: the dial of the proxy was refused, found no address, or got no answer inside the handshake deadline that ADR-041 fixes | The server process: its proxy dials inside the generation that `aiopsctl` submitted, the row is not ACTIVE and the verdict fails (`ADR-063:410-416`; `08:477`) | Restored from the snapshot (ADR-062 decision 11) | 1 | The final result `rolled back`, the row, the reason the server gave and the exact command `aiopsctl plugin start <id>`, which reaches the output as question Q11 decides |
    | 4. The identity is refused. Something answers at the endpoint, and the two sides are not authenticated: the peer presents another certificate than the pin; the peer refuses the kernel's certificate; or the peer does not complete the TLS handshake, as a listener in plaintext does not (`ADR-063:504-507`, `:736-738`) | The server process, in the same generation, before any `Hello` | Restored from the snapshot | 1 | The final result `rolled back`, the row and which of the three it was, with the plugin id and the fingerprint of the certificate that the kernel expected and of the one it saw. It names no check, since no check of the gate ran, holds no key material (`ADR-063:516-518`), and holds no command to start the instance, since something runs there |
    | 5. The handshake is denied: no common protocol major, another clause of check 3 or of check 9 that the handshake evaluates, a bound of ADR-041 that the peer passed, or a rule of the protocol that it broke | The server process, in the same generation, after both sides are authenticated (ADR-063 decisions 16 and 66) | Restored from the snapshot | 1 | The final result `rolled back`, the row and the denial as the server gave it, which names the check and, for no common major, holds both lists of majors (`ADR-063:345-347`, `:706-713`). It holds no command to start the instance, which runs |
    | 6. The changed profile is not admitted: a clause that boot evaluates on the manifest denies the row, from S2b the majors clause of check 3 and check 9 among them | `aiopsctl`, in the render of the changed profile before any rename (decision 17; ADR-063 decision 16) | Nothing written | 1 | The denial with its check, as at S2a |

    - **Where each identity case falls.** A process at the endpoint with another
      identity, and one that listens in plaintext, are row 4 (`ADR-063:736-738`). An
      instance that holds a stale copy of the kernel's certificate is row 4. A pin that
      the home lacks is row 2, decided by `aiopsctl` before it submits; a proxy that
      finds no pin at a dial, as at the boot of a profile in which an edit of a file
      enabled the row, opens no connection and fails with the reason "revoked", as
      ADR-041 proposes. None of them is reported as "did not answer", so none tells
      the operator to start an instance that runs.
    - **Row 2 is open until ADR-041 is accepted.** ADR-063 decision 34 gives ADR-041
      the mechanism of the revocation. This part takes from its proposal that a
      revoked pair never returns, that `plugin start` makes the new one and that
      `plugin enable` refuses before it submits; the text and the exit code are this
      part's.

    **The texts.** Each is in the one line that the `cli` row prints for a failed
    command, `aiopsctl: plugin enable: <error>` (decision 10). `<home>`, `<id>`, `<row>`
    and `<p>` stand for the home, the plugin id, the row and the profile.

    - Row 1, with question Q10 (a):

      ```text
      aiopsctl: plugin enable: operations: refused: the endpoint table of <home> holds no endpoint of <id>, the plugin of the row <row>: run "aiopsctl plugin start <id>"
      ```

      With Q10 (b) the text after the last colon is `run "aiopsctl plugin remove <id>
      --profile <p>", then install it again`.
    - Row 2:

      ```text
      aiopsctl: plugin enable: operations: refused: <home> holds no pin of <id>, the plugin of the row <row>: its credential was revoked: run "aiopsctl plugin start <id>"
      ```

    - Rows 3 to 5. The line is the one that a failed generation prints at S2a, which
      holds the result, the generation and one part per failed row
      (`plugins/operations/internal/operations/install.go:474`, `:498-513`). The part
      of the row reads, for row 3:

      ```text
      row <row> fail: the instance of <id> did not answer: run "aiopsctl plugin start <id>"
      ```

      for row 4, one of:

      ```text
      row <row> fail: the peer at the endpoint of <id> is not the pinned instance: expected <fingerprint>, saw <fingerprint>
      row <row> fail: the peer at the endpoint of <id> refused the kernel's certificate <fingerprint>
      row <row> fail: the peer at the endpoint of <id> did not complete the TLS handshake
      ```

      and for row 5 `row <row> fail:` and then the denial that the server gave. With
      question Q11 (a) the words after `fail:` are the reason that the proxy gave, and
      this decision fixes them for rows 3 and 4.
    - **What a peer supplies never reads as a command.** The words `run "aiopsctl` are
      written by first-party code alone, as the last clause of a reason. A reason
      holds nothing that the peer supplied but numbers, as the two lists of majors, a
      fingerprint that the kernel computed, and a value from a closed list of ADR-041.
      A free text of the peer, as `Hello.diagnostics`, is logged and enters no reason
      (`ADR-063:813-816`). `aiopsctl` prints the text of a row through the function
      that quotes a control character (`plugins/command-plugin/plugin.go:279-284`),
      which the line of a failed generation does not use today. A case of decision 58
      holds a peer whose messages hold the words of a command to a reason that holds
      none.

    Where no process runs the profile, nothing dials, and what `plugin enable` of a
    remote row then does is the reading of question Q16. Every other outcome of a
    submission keeps the table of decision 17.

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D13 of
    the plan of group 3 of ADR-063 decision 30). ADR-020 decision 40 asks this part for
    the text of a check 5 or check 10 denial of a remote row, which says that its unit
    may still run (ADR-020 decision 32), and no line held it. At boot, in a live
    generation and in `profile render`, such a denial ends, after the denial with its
    check, with the clause `its unit may still run: run "aiopsctl plugin disable
    <row>"`, written by first-party code alone. The rule above holds: the reason holds
    no word that the artifact or the peer supplied, and a row is printed through the
    function that quotes a control character. Not chosen: the words fixed in cases
    alone, with no note.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 6). Where `plugins.lock` locks the id of
      a row and its kept files and record read, but its kept manifest does not read under
      the reader of this release, as an artifact that an earlier build installed and a
      stricter reader refuses, the denial at the check that resolves the plugin of the row
      says that `plugins.lock` locks it and that its kept `plugin.yaml` does not read as
      the manifest of remote code under the reader of this release, naming the check and
      not the text of the reader, which quotes values that the artifact supplied; at boot
      and in profile render it ends with `its unit may still run: run "aiopsctl plugin
      disable <row>"`, as ADR-020 decision 32 has it. A locked pack, whose manifest reads,
      keeps the reason that `plugins.lock` locks no remote code of the id. Not chosen: the
      text of the reader in the denial.

#### `plugin check` without a container runtime

53. **A step that cannot run for want of a container runtime is reported `not run`,
    and the gate still reads the manifest.** A step of `plugin check` gains a fifth
    outcome beside `pass`, `fail`, `not applicable` and `skipped`
    (`sdk/def/operations/v0/operations.go:292-295`).
    - **Which step.** Only step 7, and only on a plugin whose manifest lists `remote`:
      steps 1 to 6 and step 8 need no container runtime in any language, and step 7
      needs one when it packs an image (`07:1570`; `ADR-063:382-384`). For in-process
      code and for a pack, step 7 packs no image and runs as at S2a.
    - **The gate is not skipped with the pack.** The gate at the entry point `plugin
      check` runs in step 7 (decision 16), and the clauses that it adds for remote code
      read the manifest and the bundle and nothing that a pack produces: the majors
      clause of check 3, the contribution-set clause of check 9 and the one-row clause
      of check 8 (`ADR-063:360`; ADR-063 decision 67). So where `Image` answers
      `ErrNoRuntime`, step 7 still calls `Gate` at that entry point on the manifest and
      the bundle, with no artifact. Each clause that reads the digest, the signature or
      the attestation is reported "not evaluated: no artifact was packed" (ADR-060
      decision 17). A clause that denies makes step 7 `fail`, with the check named, and
      the check exits 1. So a remote manifest that declares a `provides` entry is
      denied with check 9 at `plugin check` on a machine with no container runtime too
      (`ADR-063:731-735`).
    - **What it prints** where no clause denied. On stderr, in the form of every step
      (`plugins/command-plugin/plugin.go:183`), the line `step 7 pack and verify: not
      run`, and under it the text of decision 47, which names what the host lacks, and
      the words `the gate read the manifest; pack, sign and verify did not run`. In the
      `--json` report step 7 holds the outcome `not run` and one diagnostic of check `7`
      with that text, and `NotRun` names the step (step P2, `ADR-063:660-663`). Step 8
      after it is `not applicable`, as for all code.
    - **No attestation.** In the place of "the attestation it would sign" the check
      prints the line `no attestation: step 7 did not run`, and the report holds none:
      the subject of the attestation is the digest of the artifact that step 7 packs
      (ADR-020 decision 9; `plugins/operations/internal/operations/artifact.go:209-218`).
    - **`not run` is never `pass`.** On that machine `plugin pack` refuses for want of
      the same runtime (decision 47), so nothing is packed, signed or pushed from a
      check whose step 7 did not run. `CheckReport.Passed` answers whether no step
      failed, as today (`sdk/def/operations/v0/operations.go:359`), so it answers yes
      for such a report; `NotRun` is what tells it from a check that ran whole.
    - A step after a failed step stays `skipped`, and the check still stops at the first
      failed step (`07:1570`). How the command exits when step 7 is `not run` and no
      step failed is question Q12.

#### `plugin verify`, `plugin smoke` and `plugin inspect` for remote code

54. **`plugin verify <spec>` of remote code re-runs the suites against the pulled
    image** (plugin record §11; `ADR-063:424-427`). It is a command of its own and no
    part of install, which pulls no image and runs none (`ADR-063:392-394`).
    - **Form.** `plugin verify <spec>`, as at S2a. The flags `--builder`, `--against`,
      `--modcache` and `--mirror` name the build of in-process code (ADR-060 decision
      46; ADR-044 decision 1) and are not read for an artifact that holds no module. It
      writes nothing in the home and reads the `trust.yaml` of the home, as at S2a.
    - **Before the steps.** The signature and the attestation are verified first, and
      a failure of either is a refusal that names check 5 or check 10, exits 1 and
      prints no step, as at S2a
      (`plugins/operations/internal/operations/artifact.go:586-589`). Nothing but
      `plugin.yaml` is fetched before both hold (ADR-047 decision 2), so no image is
      pulled and no code runs of a signer that the home does not trust for the id and
      the runtime `remote` (`07:1866`).
    - **Steps.** It prints the digest and the signer, then each step as `step <name>:
      <outcome>: <reason>` on stdout (`plugins/command-plugin/plugin.go:334`):
      `signature`, `attestation`, `image` and `suites`.

      | Step | Passes when | Names on a failure |
      |---|---|---|
      | `signature`, `attestation` | As at S2a (ADR-047 decision 2; ADR-020 decision 14) | As at S2a |
      | `image` | The layer of the artifact that pins the image hashes to its descriptor; `Unit` pulled the image under the pinned digest (`08:393`; `ADR-063:385-391`); and the image that the container runtime then holds has that digest | For a layer whose bytes do not hash to its descriptor, both digests. For a pull that the registry or the runtime refuses, the pinned digest and the error. For an image that the runtime holds under another digest, both digests |
      | `suites` | The container started, the handshake passed with checks 3 and 9 evaluated as on a server, and the obligations half of each suite passed through the adapter against it, as step 5 of `plugin check` runs it against a local process (`ADR-063:368-374`). The guard half never runs remote (`ADR-063:328-329`) | A denial of the handshake, with its check; a first message whose digest differs, with check 3 and both digests; each failed obligation, by its id |

    - **"Fails and names what differs"** (`ADR-063:756-758`) is therefore three cases.
      A copy whose manifest was rewritten after signing has another digest, which no
      verified signature names: a refusal with check 5, before any step. A copy with a
      changed layer under the signed manifest fails at the fetch of that layer:
      `plugin.yaml` as a refusal before the steps, the layer that pins the image in the
      step `image`, the bundle in the step `suites`, each with both digests. A copy
      whose image was changed fails in the step `image`. The case of decision 58 holds
      one copy of each.
    - **An artifact with no verified signature.** At `bbfd839` an id that
      `allowUnsigned` lists is admitted with the signer `unsigned` and goes on to the
      step `suites` (`plugins/operations/internal/operations/artifact.go:674-675`).
      Whether such an artifact is admitted as remote code is the S2b part of ADR-020
      (`ADR-063:845-848`). Until that part is accepted the default is closed: for an
      artifact of remote code whose signer is `unsigned`, the steps `image` and `suites`
      are `not-run`, with the reason that no key vouches for the image, nothing is
      pulled, nothing runs and the command exits 1. The acceptance of that part is a
      precondition of the merge of `Verify` for remote code; where it admits such an
      artifact, a dated note here says what the two steps then do.
    - **The container.** `Unit` starts it for the step `suites` and removes it, with
      what it made, when the command returns. It runs the image by the pinned digest
      and by no tag, under a user that is neither the invoking user nor root, with no
      route out, no path of the site's home and no credential of the site (ADR-063
      decisions 24 and 25), since the command runs on an operator's host the image that
      install only pins. How the runner reaches it, and what identifies each side, is
      question Q15.
    - **Outcomes and exit.** A step is `pass`, `fail` or `not-built`, as at S2a
      (`sdk/def/operations/v0/operations.go:257-259`), or `not-run` where the host has
      no container runtime, for `image` and `suites`, with the text of decision 47. An
      `aiopsctl` that embeds no suite binary reports `suites` as `not-built`, as today.
      The command exits 0 only when every step passed and exits 1 otherwise, naming
      the steps (`plugins/command-plugin/plugin.go:334-340`): a step that did not run
      did not pass. So `plugin verify` of remote code needs a container runtime.
    - **Assumptions**, read in no source and run on no runtime for this proposal: that
      a pull by digest fails where the content does not hash to the digest, and what a
      registry answers for such a pull. The case of `ADR-063:756-758` proves them.
    - What the `suites` step compares with the attestation, and whether the attestation
      names the runtimes its suites ran in, is the S2b part of ADR-020
      (`ADR-063:842-844`).
    - Note of 2026-11-28, the second set of answers of that date (decision 76, the
      owner's answer (a) to question Q24). The bullet "The container" leaves how the
      runner reaches the container to question Q15, and the step `suites` passes when
      "the container started, the handshake passed". Both are read with decision 76.
      `Unit` starts the container as the unit of a throwaway home, on the network of
      ADR-047 decision 32. `Suite` starts the runner as a second container of the run
      on that network, and the runner dials the unit name on port 7443 over mutual
      TLS with the throwaway kernel pair. The step reports from the exit code of the
      runner container and from the report in the run directory. Both containers, the
      network, the throwaway home and the run directory are removed when the command
      returns. The toolbox parts of `Verify` stay `Unit` and `Suite` (decision 46).
      The image that the runner container runs from is question Q25, and `Verify` of
      remote code does not merge before its answer is recorded.
    - Note of 2026-11-29, the owner answers of 2026-11-29 (decision 78, the owner's
      answer (d) to question Q25). The runner container runs from the image of the
      kernel container that `image.yaml` of the home names, with the suite binary
      bound in read-only. So, under "Form", `plugin verify` of remote code reads
      `image.yaml` of the home, its one field `image`, beside `trust.yaml`; it reads
      nothing else of the home and still writes nothing there. Under "Outcomes and
      exit", the step `suites` is also `not-run` where the home names no image or the
      runtime neither holds that image nor pulls it, with the reason of decision 78,
      and the command exits 1: `plugin verify` of remote code needs a container
      runtime and a home that names an image. The last sentence of the note of
      2026-11-28 above is answered, and `Verify` of remote code waits for the run of
      decision 79.
    - Note of 2026-11-30, the owner answers of 2026-11-30 (decision 81, the owner's
      answer (a) to question Q27). Under "Outcomes and exit", the step `suites` is
      `not-run` unless `image.yaml` of the home names a reference of a registry that the
      runtime holds, and `plugin verify` pulls no image of the kernel container:
      "neither holds that image nor pulls it" in the note of 2026-11-29 above is read as
      "does not hold it under that reference". The step is also `not-run` where the
      binary does not fit the image and where the run did not happen (decision 81), and
      the command exits 1 in each case. `plugin verify` of remote code then needs a
      container runtime and a home that names a reference of a registry that the runtime
      holds.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D28 and
      G3-D38 of the plan of group 3 of ADR-063 decision 30).
      - **An artifact with no verified signature.** ADR-020 decision 45 is accepted:
        `allowUnsigned` covers no artifact whose manifest lists `remote`. The bullet "An
        artifact with no verified signature" is read with it. Such an artifact is
        refused with check 5 before any step, as a signature that fails is under
        "Before the steps": nothing is fetched but `plugin.yaml`, nothing runs, no step
        is printed and the command exits 1.
      - **The bound.** The handshake is bounded by its deadline (ADR-041 decisions 16
        and 52), and the step `suites` by a fixed 10 minutes in the code of `Suite`,
        after which the containers of the run are stopped and removed and the step
        fails, with the reason that the bound passed. No flag sets it at S2b, so the
        form of the command stays as written. ADR-041 records the figure by an addition
        of this date under its decision 35, since ADR-020 decision 34 makes the bounds
        ADR-041's. Not chosen: a flag of the bound, which the form above does not have.
      - **A runtime that already holds the unit name.** The unit name is a function of
        the id alone (ADR-047 decision 46). Before it starts anything, `Verify` reads
        that name through `state` of `Unit`. Where the runtime holds a container or a
        network of that name, the step `suites` is `not-run` with a reason that names
        the object, nothing is started, stopped or removed, and the command exits 1.
        Not chosen: a unit name of the run's own, which changes the renderer of install
        and needs the owner (ADR-063 decision 33); and no decision, under which the
        fragment could stop or replace the container of a site.
    - Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (lane V3 of
      group 3, S2b report §4 (ao) 1 to 3).
      - **A runtime that holds the unit name.** `Verify` reads the name before the step
        `image`; where the runtime holds a container, a network or a unit of the service
        manager of that name, both steps are `not-run`, naming it, and nothing is
        pulled, since only a `stop` of the throwaway home could remove a pulled image.
        Not chosen: the pull made and its image left.
      - **What it leaves.** The image of the unit is removed when the command returns
        where `pull` found that the runtime did not hold it (ADR-020 decision 34).
      - **The run directory** holds, beside the copy of `plugin.yaml`, the signed
        manifest and the report, `address` with `<unit name>:7443` and the copies
        `kernel/key.pem`, `kernel/cert.pem` and `pin/cert.pem`, the fixed names of
        ADR-044 decision 33, its note of 2026-11-28.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the second
      review round of group 3, S2b report §4 (ar) 7 and 8).
      - **The checks of the runner come first.** The checks of decision 81 and the
        presence of the binary of decision 85 are made before the unit of the throwaway
        home starts, through `Suite` with `SuiteRequest.Preflight` (decision 81, its note
        of this date): one that fails gives the step `suites` `not-run`, or `not-built`
        for a binary that this `aiopsctl` does not carry, and nothing starts.
      - **A plugin that feeds no suite.** Where no definition that the plugin feeds has a
        suite that step 5 runs, as a remote plugin whose `uses` are callback keys alone,
        the binary still runs once in the runner container with no definition, the
        handshake with checks 3 and 9 as step 4 runs it, and the step `suites` passes only
        on that run, with a reason that says that no suite of a definition ran. Not
        chosen: the step `not-applicable`, which ADR-020 decision 34 does not have, since
        the step passes only where "the handshake passed with checks 3 and 9 evaluated as
        on a server".

55. **`plugin smoke <dir> --against <release>` of remote code attaches the plugin's
    image to the released image** (`07:1583`). The points that `07:1583` leaves open for
    `remote` are the four readings of question Q13. With them:
    - **Form.** `plugin smoke <dir> --against <release> [--modcache <dir>] [--mirror
      <prefix>=<site prefix>]... [--builder image|local]`. Smoke runs T3 per runtime
      that the manifest lists (`07:1583`). `--modcache`, `--mirror` and `--builder` name
      the module build of in-process code: `--modcache` is required where the manifest
      lists `inproc`, as at S2a (`plugins/command-plugin/plugin.go:96`), and none of the
      three is read for a manifest that lists `remote` alone (reading 3).
    - **What it needs.** A container runtime and what `plugin start` needs (`07:1537`,
      `:1583`; decision 45). Without one it exits 1 with the text of decision 47. No
      step of smoke is `not run`: smoke is not part of the check because it needs a
      container runtime (`07:1549`).
    - **The released image** is the subject of the release artifact that `--against`
      names by digest, pulled by that digest; smoke builds no distribution for `remote`
      (reading 1).
    - **The path, in order** (reading 4). It is what `08:398` gives an operator, on a
      throwaway home, through the methods of this definition.
      1. `Pack`, which builds the plugin's image through `Image` (ADR-063 decision 61),
         and a signature with a throwaway key, as step 7 of `plugin check` makes one
         (`07:1580`). The throwaway home trusts that key for the id and the runtime
         `remote` (`07:1866`).
      2. `Install` into the test-only profile and `Enable` of the row. No process runs
         that home yet, so each keeps its files and answers `not-running` (decision 17;
         question Q16).
      3. `Start`. No kernel container runs yet: the instance starts and the attach
         answers `none` (decision 45).
      4. `Boot` starts the released image on that home, in the container form of
         ADR-047 decision 15, with no network.
      5. `Start` again: the instance runs, and the kernel container is attached.
      6. Smoke reads the row states from `run/status.json` until the row of the plugin
         is ACTIVE, for no longer than the bound that smoke gives a boot at S2a
         (`internal/authoring/smoke.go:131-132`).

      The boot of step 4 dials before step 5 attaches, so the row first follows the
      matrix row "Remote unreachable or handshake mismatch" for an optional row at boot
      (`08:477`) and becomes ACTIVE by the proxy's own return, which ADR-041 fixes
      (`ADR-063:809-813`). That is the path of a site whose operator starts an instance
      after the kernel. The instance therefore runs behind the unit, the credential and
      the network that a site gives it (ADR-063 decisions 23 to 25).
    - **The test-only profile** is the release's `aiops-core` and `aiops-selfhost`
      bundles plus the plugin's bundle with its row enabled (reading 2). It keeps the
      `--patch` file that disables `reload-socket`: nothing submits in smoke (ADR-062
      decision 27).
    - **Pass, output and exit.** The rule of ADR-060 decision 58, reading 1, stands:
      smoke passes when every row is ACTIVE or says what it waits for, and a row of the
      plugin that does not mount fails it; for remote code the row of the plugin must
      be ACTIVE inside the bound of step 6. It prints each row on stdout as at S2a, `row
      <id>: <state>` with the keys it waits for
      (`plugins/command-plugin/plugin.go:310-313`), and exits 1 unless it passed.
    - **What it leaves.** It removes the containers, the network and the home that it
      made, and writes no home of the site and nothing beside the plugin, as at S2a
      (`sdk/def/operations/v0/operations.go:484`). `Smoke` keeps its request and its
      result (decision 16).
    - Note of 2026-11-28, the second set of answers of that date (decisions 71, 74 and
      75). The form gains `[--repository <repository>]`, required where the manifest
      lists `remote` and not read for a manifest that lists `inproc` alone. A push to
      that repository follows step 1, and step 2 installs the spec by digest that the
      push answered. Steps 3 to 6 stand. Under "What it leaves", the sentence "writes
      no home of the site and nothing beside the plugin" gains the repository that
      the author named: smoke leaves there what it pushed and says so (decision 75).
      On the host it still leaves nothing. "`Smoke` keeps its request and its result"
      is read with the field `Repository`, which its request gains; its result does
      not change.
    - Note of 2026-12-09, decided under the owner's delegation of 2026-12-05 (lane V3 of
      group 3, S2b report §4 (ao) 4, 5 and 8). Under "The test-only profile": where the row
      of the plugin needs a key that no row of `aiops-core` and `aiops-selfhost`
      provides, and one plugin of the module table of the release that this `aiopsctl`
      embeds provides it, the throwaway home also lists the bundle `smoke-providers`,
      with a row of that plugin in every role, before the plugin's bundle; a row that
      waits for a key never dials, so step 6 could not show the attach. Under step 4,
      `Boot` writes the patch into a directory of its own outside the home and removes
      it, and on Podman runs the kernel container with the mapping that keeps the user
      and with no label of the files of the home. After step 5, `Boot` start restarts the
      kernel container on the networks that it is attached to: `run/status.json` holds
      the rows at settle and at each committed generation (decision 21), so step 6 reads
      the rows of a boot that reaches the instance, and not those of the boot of step 4,
      which settled before the attach. Under "What it leaves", the image of
      the unit and the released image are removed where the runtime did not hold them
      before the run. Not chosen: a row that waits passing, as reading 1 has it for
      in-process code; and the profile as written, under which no plugin that needs a
      registry passes.
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 5). G3-D38 holds for `plugin smoke` as
      for `plugin verify`: once install has rendered the throwaway home, smoke reads the
      state of its unit and refuses, exit 1, naming each object that the host holds of the
      unit name, a container, a network or a unit of the service manager, with nothing
      pulled, started or booted past that point; the artifact of the run stays in the
      repository, as the line of the push says. Not chosen: the read before the push,
      which needs the unit files that install renders from the pushed repository; and no
      refusal, under which the start of the throwaway home runs a site's unit through the
      service manager with the site's home and credentials and then removes its container.
    - Note of 2026-12-15, decided under the owner's delegation of 2026-12-05 (S2b report
      §4 (aw) 6). `BootRequest.Bound` is read at `launch` 0.6, preview (not 0.5 as the
      report had it): `Boot` start waits within `Bound` for `run/status.json` to report
      the boot settled, and answers the rows that it reads; a boot that does not settle
      within `Bound` fails naming the bound, and a zero `Bound` waits not. No definition
      change is made and a T1 case holds it. Not chosen: dropping the field and the
      promise of the doc, a definition change that weakens a written requirement.
    - Note of 2026-12-15, decided under the owner's delegation of 2026-12-05 (strict round
      1, s1-operations O1). A `Boot` start whose wait fails removes what it made, as the doc
      of the part says: on the fresh path the container, its Podman network, the patch
      directory and the image it pulled, as `undo`; on the path that restarted an existing
      container it made nothing new and stops the restarted container. Not chosen: leaving
      the restarted container running, and the full stop that removes that container, its
      network and its image.
    - Note of 2026-12-23, decided under the owner's delegation of 2026-12-05. The released
      image runs with the server rule, and from S3 its signed manifest requires `sql`,
      `durable`, `jobs`, `events`, `secrets`, `kek`, `http` and what they need (ADR-064
      decision 35), so a test-only profile of `aiops-core` and `aiops-selfhost` ends at boot
      with exit 3. Under "The test-only profile", the throwaway home lists `aiops-base` too,
      between those two, as `dev` does. Under step 4, `Boot` start makes the site that
      `aiops-base` needs: the register's database and object store on one internal network,
      which the kernel container joins, the bootstrap file run on the database, and the files
      that the rows name, mounted read-only and named by `--refs-dir`. `Boot` stop removes
      them all. `--dsn`, `--s3` and `--network` name the stores of the suites of in-process
      code; smoke of remote code reads none of them and says so. Not chosen: the stores that
      the flags or the environment name, where the kernel would leave its schemas and roles
      and which `aiopsctl` cannot reach on the network of a run; and a required set that
      smoke switches off, which would boot another server than the one that is released.

56. **`plugin inspect <spec>` of remote code prints the image reference.** Step C1 of
    the exit reads it there (`ADR-063:667-669`). `Inspected` gains the field `Image`
    (decision 46), and the command prints one more line on stdout, `image: <image
    reference by digest>`, after the runtimes, through the function that quotes what an
    artifact supplies (`plugins/command-plugin/plugin.go:265`, `:279-284`). The command
    fetches no image, no blob of an image and nothing beyond what it fetches at S2a,
    verifies no signer and says so (ADR-047 decision 2). From which part of the
    artifact it reads the reference without fetching a further blob is the S2b part of
    ADR-047 (`ADR-063:826`).

#### Licences

57. **This part asserts no licence text, and each unread item blocks what is named
    beside it.** No licence was read at a primary source for this proposal. ADR-063
    decision 35 lets nothing merge unread: each item below is read at a primary source
    at its pinned version, entered in the licence record and in the upstream register,
    in the commit that first uses it.

    | Unread item | What is written of it | What it blocks in this part |
    |---|---|---|
    | Compose: the subcommand `compose` of the program `docker` (decision 47), at a pinned release | `ADR-063:913-915` lists it as not read; licence:60 lists "Compose" among "Build, test and lab tools", with the mode `tool`, with no version and no date of reading | The first commit that runs it: `Unit`, and with it `plugin start`, the stop of decision 49, `plugin verify` and `plugin smoke` of remote code; the clean machine of the exit, which holds "what `plugin start` needs" (`ADR-063:620-621`); steps C3, C4 and D2 |
    | The container runtime of the exit's environments, with its build command | `ADR-063:913-914`, not read | `Image` in the exit, so steps G2 and P2; `Boot` |
    | The program `systemctl` of the host, which `Unit` runs with question Q14 (a) | No row of the licence record | The systemd form of `Unit` and the systemd job of ADR-063 decision 50 |
    | The base image of the Python plugin image, with its layers | `ADR-063:911`, not read (`08:1347` L13) | The build file of the Python template, so the template itself; step P2 |
    | A CI action that sets up Python | `ADR-063:909-910`, not read | The CI workflow of the Python template, which stands where the Go one pins its two actions (`templates/shared/.github/workflows/check.yml.tmpl:18-20`) |
    | The Python interpreter, and the form in which CI and the exit fetch it | `ADR-063:909`, not read | The template job on the Python templates; steps P1 and P2 |
    | The libraries inside the native extensions of `grpcio` and `protobuf` | `ADR-063:898-899`; the owner's condition of ADR-063 decision 52 | The first Python dependency, so `aiops-sdk` in the template job and the dependency file of the Python template |
    | The six packages that `pytest` requires | `ADR-063:900`, not read | The test of the Python template, and the template job on it |
    | The build backend of `aiops-sdk` | `ADR-063:912`, not read | The package that the template job installs |

    - How the licence record classes a program that a shipped command runs on an
      operator's host, and that the project neither ships nor fetches there, is part
      of the reading of the first and the third row. licence:60 has Compose in a class
      of tools that the project fetches for its own builds, tests and labs. This part
      states no class for it.
    - The Go build file names no base image and has no build stage (decision 51), so
      the remote Go form waits for no image reading.

#### Tests

58. Under the working rules of ADR-063 decisions 29 and 31, each with a test that fails
    on its base:
    - the suite cases of decision 46, on the plugin and on the fake, and a test that
      `Unit`, `Image` and `Boot` each answer `ErrNotCarried` in `aiops`, as the other
      parts of `Tools` do;
    - the help goldens of `plugin start`, `plugin new` and `plugin smoke` under
      `testdata/help/` of `command-plugin`, and the cases of `plugin start` in its
      `fixtures/commands/` (decisions 5 and 30);
    - exit codes, beside those of decision 31: `plugin start` with no home exits 2;
      each refusal of decision 45 exits 1, and each of its three outcomes of the attach
      exits 0; each refusal of decision 52 exits 1 with its text, rows 1 and 2 with
      nothing submitted (`ADR-063:753-755`); `plugin check` with step 7 `not run` exits
      as question Q12 decides and prints no attestation, and with a manifest that
      check 9 denies it exits 1 with no container runtime; `plugin verify` of remote
      code with no container runtime exits 1; and `plugin disable` whose stop failed
      exits 1 with the files kept;
    - T1 tests of `plugins/operations`, on the files: `Start` writes the pin and its
      key under the lock and holds no lock while the unit starts; a unit file with one
      changed byte is refused; `Disable` deletes the pin before it submits and calls
      the stop after the snapshot is gone; a submission that is rolled back restores
      the pin; a stop that fails restores nothing;
    - the peer case of decision 52: a reason holds nothing of a peer that reads as a
      command;
    - each refusal of `New` in decision 50, with nothing written;
    - the template job with the remote Go form and the Python template of each `contrib`
      registry (decision 51; `ADR-063:986`);
    - the cases of `plugin verify` and `plugin smoke` that ADR-063 decision 28 lists
      (`ADR-063:756-760`), with the three copies of decision 54;
    - with question Q14 (a), in the job of ADR-063 decision 50 that runs the systemd
      unit: `plugin start` on a unit that the operator enabled runs no fragment and
      leaves one container; `plugin disable` stops it; and after it a `plugin start`
      and a `plugin enable` give a row that is ACTIVE on a new credential.

    The exit takes from this part:

    | Step of ADR-063 decision 27 | What it uses |
    |---|---|
    | G1 | The remote Go form (decisions 50 and 51), and step 7 of `plugin check` run on a machine that holds a container runtime (decision 53) |
    | P1 | The Python template and its state, with step 2 run through `aiops-sdk manifest` (decisions 50 and 51) |
    | P2 | The report of `plugin check` with step 7 `not run` and the runtime it lacks (decision 53; question Q12) |
    | C1 | `plugin inspect`, which prints the image reference and fetches no image (decision 56) |
    | C2 | `plugin enable` before `plugin start`: refusal 3 of decision 52, with its text |
    | C3 | `plugin start` (decisions 45 to 47), with the assumptions of decision 45, then `plugin enable` with the final result `passed` |
    | D2 | `plugin enable` of a started instance that offers another major: refusal 5 of decision 52, with the check and both lists |

    Note of 2026-11-28, the second set of answers of that date: the tests of decisions
    70 and 71 join the list above as those decisions write them, under the same rules.
    For decision 70: the T1 tests of `plugins/operations` on the files; the two cases
    of the job that holds a container runtime; and the help golden of `plugin
    renew-kernel`, its cases in `fixtures/commands/` and its exit codes, with exit 1
    and an error that matches `ErrNotRestarted` where a unit that ran was not
    restarted (decision 73). For decision 71: the help golden of `plugin smoke`; the
    two usage errors, with nothing pushed; the smoke case of ADR-063 decision 28 with
    a repository of the exit's registry; and, in that case, that the line of decision
    75 holds the spec that was installed. The words of the three refusals of a
    network and the line of the wait, which the note of the same set at decision 45
    fixes, are held by the cases of the refusals of `plugin start` (ADR-047 decision
    41) and by a case of the first attach.

#### What the S2b part takes from the other parts, and what it does not settle

59. **Each point has one owner.** ADR-041 and the S2b parts of ADR-020, ADR-044,
    ADR-047 and ADR-048 are proposed on the same date and none is accepted. The first
    table holds what this part assumes of each, and the second what each, as first
    proposed, hands to this part, with the decision that takes it. A row marked "open"
    is settled by no text at this proposal, or by two that differ.

    | Point | Owner | What this part assumes | State |
    |---|---|---|---|
    | Which command makes a credential again after a revocation, and what `plugin enable` does with no pin | ADR-041 (`ADR-063:816-821`) | `plugin start`, on every target, under the write lock; `plugin enable` refuses before it submits (decisions 45 and 52) | Open: the proposal of ADR-041 says so, and the proposal of the S2b part of ADR-047 says that `plugin start` writes no file of the home. One of the two is corrected before either is accepted |
    | The files of the unit, of the endpoint table and of the credentials under the home; the name of a unit; both targets rendered at install | The S2b part of ADR-047 (`ADR-063:826-832`; for the two targets, ADR-063 decision 50) | A unit name per plugin id that names the container, its network and the systemd unit; both unit files rendered for every id | Proposed there |
    | The file that pins the image among the kept files of an install | The S2b part of ADR-047 | Install keeps it, so that `Start` holds a unit to the locked artifact with no registry (decision 45) | Open: this part needs it kept |
    | The network of an instance; how `aiopsctl` finds the kernel container; a kernel on the host | The S2b part of ADR-047 (`ADR-063:631-632`) | The three outcomes of the attach and the open row of refusals (decision 45) | Proposed there, with a question on the kernel on the host |
    | The build file, the build context and where the compiled Go binary lies in it | The S2b part of ADR-047 (ADR-063 decision 61) | A context that holds the binary without a write into the author's directory (decision 51) | Open: its proposal passes the plugin directory as the context and names no place for the binary |
    | What `plugin verify` of remote code does with a local-path spec, which names no repository to pull from | The S2b part of ADR-047 | What it decides for `plugin install` of one | Open: a question of that part |
    | `entrypoint` in `plugin.yaml`, and its grammar | The S2b part of ADR-048 (`ADR-063:833-836`) | It is in `plugin.yaml`, and its grammar takes `./<name>` and `python -m <package>` (decision 51) | Proposed there, as a question |
    | The command that the fixture wraps; the deadline that makes "did not answer"; the closed list of reasons | ADR-041 (`ADR-063:799-825`) | Decisions 51 and 52 | Proposed there |
    | The command line of `aiops-sdk manifest` | The Python SDK, whose scope ADR-041 fixes (`07:1203`; ADR-063 decision 18) | The two calls of decision 51 | Open: no proposal fixes it |
    | The dial of the check runner to a container of `plugin verify`, with question Q15 (a) | ADR-041, which fixes the one dial of the proxy (`ADR-063:822`) | A dial with a throwaway pair, made as install makes one | Open: no proposal names it |
    | The binary that drives a remote process, and which `aiopsctl` embeds it | The S2b part of ADR-044 (`ADR-063:862-863`) | One binary, embedded by a release build alone (decisions 47 and 51) | Proposed there |
    | What `plugin verify` compares with the attestation; an unsigned remote artifact | The S2b part of ADR-020 (`ADR-063:842-848`) | The closed default of decision 54 | Proposed there, as a question |
    | When `sidecars-static` reads the endpoint table again | The definition `sidecars` and its provider (ADR-063 decision 39). No ADR of ADR-063 decision 34 owns it by name | At every generation or at every lookup (question Q10) | Open: the owner is asked in Q10 which text carries it |

    | Handed to this part | By | Taken in |
    |---|---|---|
    | The text and the exit code of the refusal of `plugin enable` for an absent pin; what `plugin start` does for a systemd unit | ADR-041 | Decisions 52, 45 and 48 |
    | The form of the two commands that start a unit; the output of the attach and of the refusals of the kernel container | The S2b part of ADR-047 | Decisions 45 and 48 |
    | How `aiopsctl` finds `aiops-sdk manifest`; what builds the binary of a remote Go plugin before step 4; the text of each refusal | The S2b part of ADR-048 | Decision 51 |
    | Which process starts the entrypoint; how `plugin verify` starts the image and reaches it | The S2b part of ADR-044 | Decision 47; decision 54 and question Q15 |
    | The flags, the step names, the texts and the exit codes of `plugin verify` for remote code | The S2b part of ADR-020 | Decision 54 |

    Not settled by this part, each with where it is:
    - what a manifest that lists `inproc` and `remote` packs, installs and smokes: the
      S2b part of ADR-048 (`ADR-063:838-840`). Decisions 54 and 55 read a manifest that
      lists `remote` alone;
    - when a shared unit stops and what `remove` deletes: ADR-063 decision 68, which
      decision 49 follows;
    - the Helm entry of a unit: with `deploy/helm` (ADR-063 decision 50);
    - how `plugin-manager` stops a unit from S6a, where `Unit` is not carried: the ADR
      of S6a (decision 32).

    Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D26 of
    the plan of group 3 of ADR-063 decision 30, with G3-D6, G3-D16 and G3-D36). By
    decision 69 each row of the first table is closed before the code of its point
    merges. Each row marked "open" is closed here, and each row "proposed there" is read
    with the text that the owner accepted:
    - the credential after a revocation: `plugin start` makes the new pair on every
      target, under the write lock, through the one pair function (ADR-041 decisions 27
      and 50; ADR-063 decision 30, its note of 2026-12-05), and `plugin enable` refuses
      before it submits (decision 52); the S2b part of ADR-047, accepted on 2026-11-30,
      counts `plugin start` among the writers of the home (its decision 60);
    - the files of the unit, the endpoint table, the credentials and the unit name:
      ADR-047 decisions 28, 29, 31, 46, 70 and 71;
    - the file that pins the image: the kept `artifact.json` holds the digest of the
      image in the annotation of the layer `image.json` (ADR-047 decision 23), and
      `Start` reads it there;
    - the network, the kernel container and a kernel on the host: ADR-047 decisions 32,
      33, 44, 45, 68 and 69;
    - the build file, the build context and the place of the binary: `Containerfile`
      (ADR-047 decision 24); `Image` copies the plugin directory, without `artifact/`
      and without any directory that holds an `oci-layout` file, into a temporary
      context and writes the static binary of `./cmd/<name>` there at the first word of
      `entrypoint`, so nothing is written into the author's directory and no second
      context is passed (ADR-047 decision 24, its note of this date);
    - a local-path spec: `plugin install` and `plugin verify` of remote code refuse it
      and name `plugin push` (ADR-047 decision 42);
    - `entrypoint`, its grammar and its compile: ADR-048 decisions 28 and 43, with the
      reading of decision 51, its note of this date, of a plugin directory inside a Go
      module;
    - the command that the fixture wraps, the deadline and the reasons: ADR-041
      decisions 33 and 52, and decisions 52 and 61 here;
    - the command line of `aiops-sdk manifest`: open, and group 4's with the Python SDK
      and its template (ADR-063 decision 30, its note of this date);
    - the dial of the check runner to the container of `plugin verify`: the one TLS dial
      of ADR-041 decisions 28 and 60, from the runner container of decision 76 (ADR-041
      decisions 64 and 66);
    - the binary that drives a remote process: `suites/runtime-remote.test` (ADR-044
      decisions 41 and 44);
    - what `plugin verify` compares with the attestation and an unsigned remote
      artifact: ADR-020 decisions 42 and 45, and decision 54, its note of this date;
    - when `sidecars-static` reads the endpoint table: ADR-047 decisions 54 and 62.
    Not chosen: the rows left as written, against decision 69.

    Note of 2026-12-11, group 4, decided under the same delegation (G4-D13,
    G4-D46). The open row "The command line of `aiops-sdk manifest`" of decision
    59 is closed by ADR-041's addition of this date: `aiops-sdk manifest [--out
    FILE] [DIR]`, which writes `DIR/plugin.yaml` or FILE and leaves DIR as it
    was, exits 0, 1 with one line per refusal, and 2 on a usage error, and which
    puts DIR first on `sys.path` before importing the module that `plugin.toml`
    names. It answers the two calls that decision 51 has `plugin check` make and
    no other. Not chosen: a form that prints the document on standard output;
    and `python -m aiops_sdk manifest`, which makes `aiopsctl` start an
    interpreter.

### Consequences of the S2b part

- `command-plugin` registers fourteen commands. `operations` holds twenty-four methods
  at its next minor, with the error, the fields and the values of decision 46 and a
  raised suite revision. `launch` gains `Unit`, `Image`, `Boot`, a second form of
  `Suite` and of `Generate`, `ErrNoRuntime` and two fields. No definition and no key is
  added.
- `Start` is a method that writes the home: the pin and its key where the pin is
  absent, and with the recommended answer to Q10 one line of the endpoint table. It
  holds the write lock for that phase alone, and decision 19 says so by a dated note.
- No server binary can start, stop, build or boot a container: every part that reaches
  the container runtime is absent from `aiops`.
- `aiopsctl` runs the container runtime in more places than at S2a, runs Compose for
  the first time and, with the recommended answer to Q14, runs the service manager of
  the host. Each is a program that it runs and does not link. Each waits for its
  reading (decision 57).
- A unit file that was edited after install is not run by `plugin start`, and a
  revoked credential comes back only as a new pair.
- `plugin disable` and `plugin remove` of remote code can exit 1 with their change
  kept, where the unit was not stopped. The revocation stands in every such case.
- `templates/` holds eight templates where S2a holds four, and the template job runs
  the `aiopsctl` of the test release with a Go toolchain and a Python interpreter with
  `aiops-sdk`.
- With the recommended answer to Q10, the endpoint table has two writers, `plugin
  install` and `plugin start`, and its provider reads it again after boot.
- With the recommended answer to Q11, the text with which the proxy fails a row is
  fixed by this ADR for two refusals and names a command of `aiopsctl`.
- With the recommended answer to Q12, `plugin check` on a machine with no container
  runtime exits 0 on remote code and prints no attestation, `make check` needs no
  container runtime, and the CI jobs that check a remote plugin hold one.
- With the recommended answer to Q15, `plugin verify` makes a throwaway home with
  throwaway key pairs for each run, and ADR-063 decision 23 keeps its one exception.
- The line caps of ADR-063 decision 36 stand and are estimates: fourteen commands under
  800 lines and eight templates under 300 lines of Go were measured on no code, and a
  growth past a provisional cap needs the owner's word. The kernel does not change
  (ADR-063 decision 3).

### Edits on acceptance of the S2b part

Made in the commit that records the owner's answers (`08:999`). The first five items
are made whatever the answers.

- This ADR: the two Status lines. In decision 16, the method `Start`, the types and
  fields of decision 46 and each row of its method table. In decision 17, the dated
  note of decision 49. In decision 19, the dated note of decision 46. In decision 21,
  the parts `Unit`, `Image` and `Boot`, the two forms, the error `ErrNoRuntime` and the
  fields of decision 47. In decision 30, `plugin start` in the row of `command-plugin`
  and the CLI spec rows of `plugin start`, `plugin new` and `plugin smoke`. In decision
  32, a dated note at the item of `plugin start`.
- `00:137`: `start` among the `plugin` commands of P0, which `02:313` and `08:1293`
  already name.
- `07:1556`: the sentence "The Python template arrives with the Python SDK at S2b" gains
  the registries that have a remote form and the default runtime of each language
  (decision 50).
- `07:1566`: "the SDK and the test kit only" gains the two remote modules for the
  remote Go form, as `07:51` has them (decision 51).
- `07:1570`: the outcome `not run` of step 7, that the gate still reads the manifest
  and that no attestation is printed (decision 53); and, with the answer to Q12, how
  the check then exits.
- `07:1583`: with the answer to Q13, the released image, the test-only profile of
  `remote`, the flags that `remote` does not read and the order of the path.
- With Q10 (a), the row of the endpoint table in the home table of ADR-047 decision 13
  names `plugin start` beside `plugin install`, in the S2b part of ADR-047, and the
  text that question Q10 names says when the provider reads the table. With Q10 (b),
  `08:398`, `07:1870`, `02:326` and plugin record §11 gain the command of each half.
- With Q11 (b), ADR-062 decision 7 gains a dated note.
- With Q12 (c), `07:1536` gains the container runtime.
- With Q14 (a), `08:1293`, `02:313` and plugin record §11 gain the sentence on a unit
  that the operator enabled. With Q14 (b), `08:398`, `07:1870`, `02:326` and plugin
  record §11 say "the command of the unit's target". With Q14 (c), `08:1293`,
  `07:1195`, `08:398`, `07:1870`, `02:326` and plugin record §11 gain "on the compose
  target".
- With Q15 (b), ADR-063 decisions 23 and 54 gain a dated note that names the socket of
  `plugin verify`.
- With Q16 (a), `08:398`, `07:1870`, `02:326` and plugin record §11 gain "while a
  process runs the profile" for the half that the server decides.
- An option that the owner does not choose edits nothing.

### Questions for the owner on the S2b part

Each question gives its options, the recommended one, why, and what the answer blocks.
An option that changes a written line says so and names every line it edits, and each
such question holds the option that keeps the text as written.

**Q10. Which command does `plugin enable` print when the endpoint is missing from the
table?** `08:398`, `07:1870` and `02:326` give one "exact command" for both halves, the
missing endpoint and the instance that does not answer, and plugin record §11 writes the
sentence after the commands that start an instance per target. ADR-063 names `aiopsctl
plugin start <id>` for the instance that did not answer (`ADR-063:415-416`) and wants
"the exact command" for the missing endpoint without naming it (`ADR-063:753-755`).
Install writes the endpoint into the table (`ADR-063:630-631`; ADR-063 decision 39), so
at a site whose install completed the line is there before `plugin start` runs (step C2,
`ADR-063:678-682`), and a missing line is a table that was edited or damaged. That holds
on both targets, since install writes the line whichever unit the site runs.
- (a) `aiopsctl plugin start <id>`, one command for both halves, as the three lines word
  it. `plugin start` then makes that command true: in its write phase, under the lock
  and on what it reads there, it writes the line that install writes for an id whose
  unit the home holds and whose line the table lacks (decision 45). It submits nothing.
  - How the running process learns the line. The operator runs `plugin enable` next,
    and that command submits a generation. The line is read then only if the provider
    `sidecars-static` reads the table at every generation or at every lookup, and not
    once at boot. The exit needs the same of it whatever this answer: the kernel that
    serves step C4 "is the process that booted before step C2", and install writes the
    line in step C2 (`ADR-063:676-678`). No accepted text says when the provider reads:
    the definition `sidecars` moves to S2b with no ADR named for it (ADR-063 decision
    39). With (a) the owner also says which text carries that rule: the S2b part of
    ADR-047, which holds the table, or a part of its own.
  - What it depends on. The S2b part of ADR-047 fixes the form of the line and names
    the writers of the table; as first proposed it says that `plugin start` writes no
    file of the home, and (a) has it corrected (decision 59).
  - What it costs. The table has two writers. `Start` takes the write lock in any
    case, for the credential, if ADR-041 is accepted as proposed (decision 45).
  - On a site that runs the systemd unit it is the same command, with Q14 (a). With
    Q14 (b) or (c), `plugin start` does not run there, and the missing line has no
    command that writes it again on that target.
- (b) The command that takes the artifact out, printed exactly, `aiopsctl plugin remove
  <id> --profile <p>`, and the words "then install it again": the home does not keep the
  spec that an artifact was installed from (ADR-047 decision 5). Install stays the one
  writer of the table. `08:398`, `07:1870`, `02:326` and plugin record §11 gain the
  clause that the first half names another command than the one that starts the
  instance. Where another profile still names the id, `remove` keeps the rendered files
  (ADR-063 decision 68), so the install that follows has to write a missing line again,
  which the S2b part of ADR-047 would then have to say. It is the same on both targets.
- Recommended: (a). It keeps the three lines as written, and one command repairs the
  home whichever half refused. It rests on the S2b part of ADR-047 and on a provider
  that reads the table after boot, which the exit needs in any case. The dial stays
  authenticated against the pinned certificate whatever the table holds (ADR-063
  decision 55), so a line that names another endpoint opens no stream. (b) is less code
  and changes what four written lines mean. Blocks: `Start`, the refusal of `Enable` and
  its case (`ADR-063:753-755`); needed before group 3 of ADR-063 decision 30.
- **Answered 2026-11-27: (a)**, decision 60.

**Q11. How does the exact command reach the output when the instance did not answer?**
`aiopsctl` prints "the row, the reason the server gave and, where the instance did not
answer, the exact command" (`ADR-063:414-416`), and for a denied handshake it prints the
denial (step D2, `ADR-063:706-713`). It makes no dial (`ADR-063:406-407`), and the
result carries per row a text and no cause (`sdk/def/reload/v0/wire.go:194-199`). The
causes of the wire are a closed list on the error of a result, on which "A client
decides on `status` and `causes` and prints `text`" (ADR-062 decision 7). The peer of
the proxy is third-party code (`ADR-063:813-816`).
- (a) The server's reason holds it. Where the dial of a proxy got no answer, the reason
  with which its row fails ends with the words `the instance of <id> did not answer: run
  "aiopsctl plugin start <id>"`. `aiopsctl` prints the reason whole and decides nothing
  on it. The same words are in the log of the server process, at boot too, where an
  optional row waits for its instance (`08:477`). The proxy, a first-party row, then
  names a command of `aiopsctl`, as a server that finds a snapshot names `aiopsctl
  profile sanitize <profile>` (decision 17). Because the text is printed as an
  instruction, the rule of decision 52 binds the proxy: nothing that a peer supplied
  enters a reason but numbers, a fingerprint that the kernel computed and a value of a
  closed list, and `aiopsctl` quotes a control character in it. A server process
  cannot see which target a site runs, so (a) fits Q14 (a), where the command is the
  same on every target, and does not fit Q14 (b).
- (b) A cause per row. Each row of the report gains a closed list `causes`, with
  `remote-unreachable`, `remote-identity` and `remote-denied` at S2b, and `aiopsctl`
  composes the line `start the instance: aiopsctl plugin start <id>` for the first. No
  text of the server is read as an instruction, and `aiopsctl` can name the command of
  the target. A field is additive inside version 1 of the wire (ADR-062 decision 6).
  `composition`, whose row report the wire renders, and `reload` each gain a minor with
  a raised suite revision, the proxy's failure has to reach the judge as an error of a
  definition that both import, and ADR-062 decision 7 gains a dated note.
- (c) `aiopsctl` adds the line for every row of a remote plugin that a failed generation
  reports, worded "if its instance is not running". No wire changes and no server text
  is fixed. It departs from `ADR-063:415-416`, "where the instance did not answer": the
  output of step D2 would hold the command although the instance runs.
- Recommended: (a), with the rule of decision 52. It changes neither the wire nor a
  definition, `aiopsctl` matches no text, and an operator who reads only the server log
  finds the same command. Its risk, a peer that puts the words of a command into a
  reason, is closed by the rule and held by a test. (b) is the form to take if the
  owner answers Q14 (b), or once a second client has to decide on the cause. Blocks:
  the failure text of the proxy (group 2 of ADR-063 decision 30), `Enable` and step C2;
  needed before the proxy merges.
- **Answered 2026-11-27: (a)**, with the rule of decision 52, decision 61.

**Q12. How does `plugin check` exit when step 7 did not run for want of a container
runtime?** The check "exits non-zero on the first failing step", and step 7 "needs one
when it packs an image" (`07:1570`). The check is "The one command before a pull
request" and needs "A toolchain for code; PostgreSQL only for a plugin with its own
schema" (`07:1536`); smoke "is not part of the check, because it needs a container
runtime" (`07:1549`); and a Python author needs no container runtime for T0 to T2
(`07:51`, `:1236`; `ADR-063:436-439`). ADR-063 has the step reported as not run and
gives no exit code (`ADR-063:382-384`), and step P2 reads the `--json` report
(`ADR-063:660-663`). Under every option the gate reads the manifest and a denial fails
the step (decision 53), so what goes unevaluated on such a machine is the pack, the
signature, the attestation and the clauses of the gate that read them. `make
plugin-check` is the last step of `make check` (`Makefile:251`; decision 23) and runs
`plugin check` on the remote examples from S2b (`ADR-063:783-786`), and the owner chose
process stubs for the failure matrix because it "keeps running wherever `make check`
runs" (`ADR-063:1640-1641`).
- (a) Exit 0, and `make check` needs no container runtime. A step that did not run is
  not a failed step. The report says `not run` and holds no attestation, and `plugin
  pack` refuses on that machine. `make plugin-check` on a machine with no container
  runtime passes and prints each step that did not run. The CI jobs that run `plugin
  check` on a remote plugin, the step of the `test` job that runs `make plugin-check`
  among them, set a switch of the test that runs the check, under which a step named
  in `NotRun` of the report fails the test. Each of those jobs then holds a container
  runtime, and step 7 is proven on every commit.
- (b) As (a) for the command, and `make plugin-check` itself fails on a `not run` step.
  Every machine that runs `make check` then needs a container runtime from S2b, which
  the owner's reason for ADR-063 decision 64 did not want of the matrix.
- (c) Exit 1. Every step passes or does not apply, or the check fails. A remote author
  with no container runtime then never gets exit 0 from the one command, and reads the
  report to see that step 7 alone is open. `07:1536` gains the container runtime among
  what the check needs for remote code.
- (d) As (a), with a flag of `plugin check` under which a `not run` step exits 1, for a
  job that must not pass without step 7. The CLI spec gains the flag.
- Recommended: (a). It is what `07:1536` and `07:1549` say the check needs, a `not run`
  step can publish nothing, the manifest clauses of the gate are evaluated without a
  runtime, and the one place that must not pass without step 7, the CI of this
  repository, reads the report that the check already writes. (d) adds a flag for what
  the report shows. Blocks: `Check` on remote code and `make plugin-check`; step P2 of
  the exit reads the report under every option.
- **Answered 2026-11-27: (a)**, decision 62.

**Q13. Four readings of `07:1583` for `remote`.** None changes what smoke requires of
in-process code: each fills a point that the line leaves open for the runtime `remote`.
1. **The released image.** `07:1583` says "the released image", and `--against
   <release>` names the release artifact by digest (ADR-044 decision 1). Reading: the
   released image is the subject of that artifact, which is a referrer of the release
   image (`internal/builder/image.go:46-49`, `:281-299`); smoke pulls it by that digest
   and builds no distribution for `remote`.
2. **The test-only profile.** `07:1583` words it for S2a: "the release's `aiops-core`
   bundle plus the plugin's bundle with its rows enabled". A proxy row waits for
   `sidecars` (`07:1150`), whose provider ships in `aiops-selfhost` (ADR-063 decisions
   22 and 39). Reading: for `remote` the profile is the release's `aiops-core` and
   `aiops-selfhost` bundles, the two that `dev` lists, plus the plugin's bundle with its
   row enabled, and the pass rule of ADR-060 decision 58, reading 1, stands.
3. **The module source.** "Smoke needs a container runtime and a module proxy or cache"
   (`07:1583`), and `--modcache` is required at S2a
   (`plugins/command-plugin/plugin.go:96`). Reading: the module source is what the build
   of in-process code needs; `--modcache` is required where the manifest lists `inproc`
   and is not read for a manifest that lists `remote` alone.
4. **"Attaches".** Reading: smoke attaches the image as an operator does (`08:398`), on
   a throwaway home with a throwaway key, in the order of decision 55: pack, sign,
   trust, install and enable with no process running, start the instance, boot the
   released image on that home, and start again, which attaches the kernel container.
   No second way to run an instance exists beside the unit.
- (a) Accept the four readings, each landing with the code that builds it; `07:1583`
  gains them.
- (b) Answer each item on its own.
- Recommended: (a). Blocks: `Smoke` of remote code and its cases (`ADR-063:758-760`).
- **Answered 2026-11-27: (a)**, all four readings, decision 63.

**Q14. What does `aiopsctl` do on a site that runs the systemd unit?** `08:1293` gives
the two targets two start commands, "started with `aiopsctl plugin start <id>`" and "a
unit and `systemctl enable --now`", and plugin record §11 lists them and then says that
`plugin enable` prints "the exact command". `08:398`, `07:1870` and `02:326` have one
exact command, and `ADR-063:415-416` names `aiopsctl plugin start <id>`. `08:1293` and
`07:1195` have "`aiopsctl plugin disable` run on the host" stop the unit and name no
target, and the case of `ADR-063:739-740` wants the unit stopped after `plugin disable`
and after `plugin remove`. ADR-063 decision 50 builds both targets and runs both. A
credential that was revoked is made again by `plugin start` alone (decision 45). Install
renders both unit files for every id, so no file of the home says which one a site runs.
- (a) One command of `aiopsctl` on every target, and the target is found on the host
  (decision 48). The first start of a systemd unit is the operator's `systemctl enable
  --now`, as written. From then `aiopsctl plugin start <id>` finds the unit in the
  service manager, runs no fragment, makes a credential where the pin is absent, starts
  the unit where it is not active and attaches the kernel container; and `plugin
  disable` and `plugin remove` stop it through the service manager. The command that
  `plugin enable` prints is then true on both targets. `aiopsctl` runs `systemctl` and
  never enables or disables a unit. Where the service manager refuses the site user,
  the command exits 1 and prints what to run. `08:1293`, `02:313` and plugin record §11
  gain one sentence: on a site that runs the systemd unit, `aiopsctl plugin start <id>`
  starts the unit that the operator enabled. `08:398`, `07:1870` and `02:326` stand.
- (b) The printed command is the target's. `plugin start` is the compose target's and
  refuses where the service manager holds the unit, naming `systemctl start` with the
  unit. `aiopsctl` composes the command that `plugin enable` prints from the target it
  finds, which for the half that the server decides needs the cause of Q11 (b).
  `plugin disable` and `remove` stop through the service manager as in (a). No command
  then makes a credential again on a systemd site, and ADR-041 has to name one.
  `08:398`, `07:1870`, `02:326` and plugin record §11 say "the command of the unit's
  target".
- (c) `aiopsctl` handles the compose target alone at S2b. On a systemd site `plugin
  enable` prints a command that refuses there, `plugin disable` and `remove` revoke and
  stop nothing, and no command makes a credential again. This weakens `08:1293` and
  `07:1195`, which then say "on the compose target" for the stop, and `08:398`,
  `07:1870`, `02:326` and plugin record §11, which say it for the command; the case of
  `ADR-063:739-740` holds on the compose target alone. It needs the owner's word as a
  deferral of written text (ADR-063 decision 33).
- Recommended: (a). No written line is weakened, one printed command is exact on both
  targets, the stop and the new credential work on both, and the server needs to know
  nothing of the target. Its cost is that `aiopsctl` runs a second program of the host,
  with behaviours that the systemd job of ADR-063 decision 50 has to prove (decision
  48). Blocks: `Unit`, `Start`, the stop of decision 49 and that job; needed before
  group 3 of ADR-063 decision 30.
- **Answered 2026-11-27: (a)**, decision 64.

**Q15. How does `plugin verify` reach the container that it starts?** ADR-063 has a
server dial only over mutual TLS, and its one exception is "The Unix socket of `plugin
check` (reading 2 of question Q17)", "opened by the check runner alone, to a process
that it started" (`ADR-063:512-515`; ADR-063 decision 54, reading 2). `plugin verify`
runs "the suite against a pulled image" (plugin record §11): an image of a third party,
on the host of whoever runs the command. A unit gives an instance no route out, a user
that is neither the site user nor root, and no path of the home but its own credential
directory, read-only (ADR-063 decisions 24 and 25). No line says how the runner reaches
the container, and the parts that were proposed with this one each leave it to another
(decision 59).
- (a) As a unit, over mutual TLS. `plugin verify` makes a throwaway home, renders the
  unit of the artifact into it with the renderer of install, makes a throwaway key pair
  for each side as install makes them, and starts the unit on an internal network of
  its own. The binary that runs the suites is the kernel side: it dials the address of
  the container on that network with the throwaway kernel pair. The container gets
  exactly what a unit gives an instance, the image is driven through the path that a
  site drives it through, and ADR-063 decision 23 keeps its one exception as written.
  It rests on one behaviour that was read in no source: that a process on the host
  reaches an address on an internal network of the container runtime. The case of
  `ADR-063:756-758` proves it on the runtime of the exit; if that runtime does not give
  it, the work stops on that point and the owner is asked again (ADR-063 decision 33),
  with (b) as the other way. ADR-041 gains the dial of the check runner with a
  throwaway pair (decision 59).
- (b) Over a Unix socket, as `plugin check`. The container gets no network at all and
  one bound directory, made for the run, in which it opens the socket; the runner
  dials it with no TLS. No key material is made. The third point of ADR-063 decision
  23 and reading 2 of its decision 54 then name the socket of `plugin verify`, to a
  container that the runner started, by a dated note. The socket is switched on by the
  listen address that the runner gives the container, which the fixed template of a
  unit never gives (ADR-063 decision 25), so no unit of a site reaches that mode. The
  container gets a writable bind, which a unit never gives, and the user of the
  container has to open a socket in a directory that the invoking user can reach,
  which was read in no source either.
- Recommended: (a), on the condition that it names. It keeps the written exception as
  narrow as the owner accepted it and gives the pulled image no more than a site gives
  it. (b) is the tighter fence on the network and extends an exception to the
  authenticated dial onto an operator's host. The owner decides, because (b) edits two
  accepted decisions of ADR-063. Blocks: `Verify` of remote code and its cases
  (`ADR-063:756-758`).
- **Answered 2026-11-27: (a)**, on the condition that it names, decision 65.

**Q16. One reading: `plugin enable` of a remote row while no process runs the
profile.** `08:398`, `07:1870` and `02:326` say with no condition that `plugin enable`
refuses "while the endpoint ... does not answer the handshake". ADR-063 decision 17 has
`aiopsctl` submit "as for any row" and never dial, and reading 4 of its decision 54
makes the refusal for an instance that does not answer "the server's failed verdict".
With no process on the profile there is no verdict, and decision 17 answers
`not-running` and keeps the files for any row. Neither text states this case.
- (a) Reading: the half "does not answer the handshake" is the server's and holds while
  a process runs the profile. With none, `plugin enable` of a remote row whose endpoint
  and pin the home holds (refusals 1 and 2 of decision 52 stand) keeps the files, exits
  0 and answers `not-running`, with one more line on stderr: `the instance of <id> is
  not checked until a process runs <p>: start it with "aiopsctl plugin start <id>"`. At
  the next start the row follows the matrix row "Remote unreachable or handshake
  mismatch" (`08:477`; ADR-063 decision 66). `08:398`, `07:1870`, `02:326` and plugin
  record §11 gain "while a process runs the profile" for that half.
- (b) `plugin enable` of a remote row refuses, exits 1 and writes nothing while no
  process runs the profile, since nothing can show that the instance answers. A remote
  row is then enabled on a running kernel only. Smoke would enable its row through the
  reload socket, which its profile disables today (ADR-062 decision 27), so that
  decision gains a dated note.
- (c) `aiopsctl` asks the container runtime whether the unit runs and refuses where it
  does not, with the start command, and makes no dial. `Enable` then gains the toolbox
  part `Unit` and needs a container runtime on every host where a remote row is
  enabled, and it shows that a container runs, not that it answers the handshake.
- Recommended: (a). It is what the split of ADR-063 decision 17 gives, it keeps
  `aiopsctl` from any dial and `Enable` from any runtime, and the row is still never
  ACTIVE without a handshake. Blocks: `Enable` of a remote row with no process, and the
  order of smoke (decision 55).
- **Answered 2026-11-27: (a)**, decision 66.

### Owner answers of 2026-11-27

The project owner accepted the S2b part of this ADR on 2026-11-27, with decisions 45 to 59
and the edits that "Edits on acceptance of the S2b part" makes whatever the answers, and
answered questions Q10 to Q16 on the same date, each with its recommended option, which is
(a) in every question. Each decision below names the question it answers. Where a decision
of the part leaves a point to a question, the decision here settles it. The owner answered
the questions of ADR-041 and of the S2b parts of ADR-020, ADR-044, ADR-047 and ADR-048 on
the same date, and each is recorded in its own ADR.

60. **`plugin enable` prints `aiopsctl plugin start <id>` when the endpoint is missing
    from the table** (Q10 (a)): one command for both halves, the missing endpoint and the
    instance that does not answer, as `08:398`, `07:1870` and `02:326` word it, and those
    three lines stand. `plugin start` makes the command true: in its write phase, under
    the write lock and on what it reads there, it writes the line that install writes, for
    an id whose unit the home holds and whose line the endpoint table lacks, and it
    submits nothing (decision 45). The text of refusal 1 is the one that decision 52 gives
    for this answer. `plugin start` is therefore a writer of the endpoint table beside
    `plugin install`, and the row of the table in ADR-047 decision 28 says so. The running
    process learns the line at the generation that the next `plugin enable` submits, so
    the provider `sidecars-static` reads the table at every generation or at every lookup,
    and not once at boot, which the exit needs of it whatever this answer
    (`ADR-063:676-678`). On a site that runs the systemd unit the command is the same
    (decision 64). One point of the question stays open. With (a) the owner was also to
    say which text carries the rule on when the provider reads the table, the S2b part of
    ADR-047 or a part of its own, and the answer of 2026-11-27 names none. ADR-047
    decision 29 leaves when the row reads the file again to the row, with the definition
    `sidecars` (ADR-063 decision 39). The owner is asked again before `sidecars-static`
    merges. Until a text carries the rule, it stands here as what this answer requires of
    that provider. Note of 2026-11-28: the owner named the text, the S2b part of ADR-047
    in its decision 29 (decision 68).

61. **The server's reason holds the exact command** (Q11 (a), with the rule on what a peer
    supplies). Where the dial of a proxy got no answer, the reason with which its row
    fails ends with the words `the instance of <id> did not answer: run "aiopsctl plugin
    start <id>"`. `aiopsctl` prints the reason whole and decides nothing on it, and the
    same words are in the log of the server process, at boot too, where an optional row
    waits for its instance (`08:477`). Decision 52 fixes the words after `fail:` for its
    rows 3 and 4. Because the text is printed as an instruction, the rule of decision 52
    binds the proxy: the words `run "aiopsctl` are written by first-party code alone, as
    the last clause of a reason; a reason holds nothing that the peer supplied but
    numbers, a fingerprint that the kernel computed and a value from a closed list of
    ADR-041; a free text of the peer, as `Hello.diagnostics`, is logged and enters no
    reason; `aiopsctl` prints the text of a row through the function that quotes a control
    character; and the peer case of decision 58 holds the rule. The wire of ADR-062 and
    the definitions `composition` and `reload` do not change, and ADR-062 decision 7 gains
    no note.

    Note of 2026-12-14, decided under the owner's delegation of 2026-12-05
    (G5-D38; the open verdict of lane U3). The proxy reports its first-party
    reason to its mount (ADR-044 decision 39). It reports the no-answer text
    before notifying `sidecars`, which can end the activation. A refusal reports
    the reason, never the underlying error or a diagnostic sent by the peer.
    A new activation clears the previous report, as does a successful handshake
    and activation. A new mount has its own report. No report means no inference:
    a pending row need not have dialled at all.

    `reload` reads the reason with the state of that entry (ADR-063 decision 12).
    Only the matching row, plugin and state of a failed verdict take that reason
    as `Detail`, in place of the generic explanation. The sticky FAILED verdict
    keeps the reason it saw, not a later retry's. The command prints the failed
    row's non-ACTIVE state separately from the reason of decision 52, using the
    state already on the wire. It does not parse the reason. Reading a log would
    make a verdict depend on the logging policy. Returning an error from the
    loader's `Await` would misreport a mounted row as unmounted and miss the
    unanswered dial, which leaves the row PENDING, not FAILED.

62. **`plugin check` exits 0 when step 7 did not run for want of a container runtime and
    no step failed, and `make check` needs no container runtime** (Q12 (a)). A step that
    did not run is not a failed step. The report says `not run` and holds no attestation,
    and `plugin pack` refuses on that machine (decisions 47 and 53). The gate still reads
    the manifest, and a clause that denies fails step 7 with exit 1 (decision 53). `make
    plugin-check` on a machine with no container runtime passes and prints each step that
    did not run. The CI jobs that run `plugin check` on a remote plugin, the step of the
    `test` job that runs `make plugin-check` among them, set a switch of the test that
    runs the check, under which a step named in `NotRun` of the report fails the test.
    Each of those jobs then holds a container runtime, and step 7 is proven on every
    commit. `07:1570` gains the outcome and the exit. `plugin check` gains no flag, and
    `07:1536` is not edited.

63. **The four readings of `07:1583` for `remote` are accepted** (Q13 (a)), each landing
    with the code that builds it, and decision 55 holds with them. (1) The released image
    is the subject of the release artifact that `--against` names by digest; smoke pulls
    it by that digest and builds no distribution for `remote`. (2) For `remote` the
    test-only profile is the release's `aiops-core` and `aiops-selfhost` bundles, the two
    that `dev` lists, plus the plugin's bundle with its row enabled, and the pass rule of
    ADR-060 decision 58, reading 1, stands. (3) The module source is what the build of
    in-process code needs: `--modcache` is required where the manifest lists `inproc` and
    is not read for a manifest that lists `remote` alone. (4) Smoke attaches the image as
    an operator does (`08:398`), on a throwaway home with a throwaway key, in the order of
    decision 55: pack, sign, trust, install and enable with no process running, start the
    instance, boot the released image on that home, and start again, which attaches the
    kernel container. No second way to run an instance exists beside the unit. `07:1583`
    gains the four.

64. **One command of `aiopsctl` on every target, and the target is found on the host**
    (Q14 (a)), as decision 48 states it. The first start of a systemd unit is the
    operator's `systemctl enable --now`, as `08:1293` writes it. From then `aiopsctl
    plugin start <id>` finds the unit in the service manager, runs no fragment, makes a
    credential where the pin is absent, starts the unit where it is not active and
    attaches the kernel container, and `plugin disable` and `plugin remove` stop the unit
    through the service manager. The command that `plugin enable` prints is then true on
    both targets. `aiopsctl` runs `systemctl` and never enables or disables a unit. Where
    the service manager refuses the site user, the command exits 1 and prints what to run.
    `08:1293`, `02:313` and plugin record §11 gain one sentence: on a site that runs the
    systemd unit, `aiopsctl plugin start <id>` starts the unit that the operator enabled.
    `08:398`, `07:1870` and `02:326` stand, and `07:1195` is not weakened. The program
    `systemctl` waits for its reading (decision 57), and the systemd job of ADR-063
    decision 50 proves the assumptions of decision 48.

65. **`plugin verify` reaches the container that it starts as a unit, over mutual TLS**
    (Q15 (a), on the condition that the option names). `plugin verify` makes a throwaway
    home, renders the unit of the artifact into it with the renderer of install, makes a
    throwaway key pair for each side as install makes them, and starts the unit on an
    internal network of its own. The binary that runs the suites is the kernel side: it
    dials the address of the container on that network with the throwaway kernel pair. The
    container gets exactly what a unit gives an instance. ADR-063 decision 23 keeps its
    one exception as written, so ADR-063 decisions 23 and 54 gain no note. The condition:
    the answer rests on one behaviour that was read in no source, that a process on the
    host reaches an address on an internal network of the container runtime. The case of
    `ADR-063:756-758` proves it on the runtime of the exit. If that runtime does not give
    it, the work stops on that point and the owner is asked again (ADR-063 decision 33),
    with option (b), the Unix socket, as the other way. The option has ADR-041 gain the
    dial of the check runner with a throwaway pair (decision 59). That edit is not made
    with this record. Two texts that were proposed beside this part, and whose questions
    the owner answered on the same date, give `plugin verify` the other channel: ADR-041
    decision 27 and ADR-044 decision 38 have the runner reach the container over the Unix
    socket of `plugin check`, with no network in the container, which is option (b) of
    this question, and neither decision was put to the owner as a question. ADR-020
    decision 34 admits either channel. This answer is recorded as the owner gave it, the
    difference is put to the owner with this record, and `Verify` of remote code does not
    merge before the owner's word on it is recorded in the ADRs that it changes. Note of
    2026-11-28: the owner's word is that this decision holds, with its condition run
    before anything is revised (decision 67). Note of 2026-11-28, after the run of that
    condition: it is not met. On the network of ADR-047 decision 32 a process on the
    host does not reach the address of the container (row VC-A2 of the section "Run of
    the condition of decision 67, recorded 2026-11-28"). The work stops on the point,
    the owner is asked again as question Q24 of that section, and this decision,
    ADR-041 decision 27 and ADR-044 decision 38 stand as written until the answer.
    Note of 2026-11-28, the second set of answers of that date: the owner answered Q24
    with (a) (decision 76). This decision holds but for its dialler. The sentence "The
    binary that runs the suites is the kernel side: it dials the address of the
    container on that network with the throwaway kernel pair" is read so: the binary
    that runs the suites is the kernel side and is the first process of a second
    container of the run, which joins that network and dials the unit name on port
    7443 with the throwaway kernel pair, as the kernel container does. The sentence of
    the condition, "a process on the host reaches an address on an internal network of
    the container runtime", no longer bears on the answer, since no process of the
    host dials. Decision 76 says what the runner container gets. ADR-063 decisions 23
    and 54 gain no note, as written above.
    Note of 2026-11-29, the owner answers of 2026-11-29: the owner answered question
    Q25 with (d) (decision 78). The second container of the run runs from the image of
    the kernel container that `image.yaml` of the home names, with the binary that runs
    the suites bound in read-only and run in the place of the entry point of that
    image. The one point of that option that was not run is run before `Verify` of
    remote code is written (decision 79).

66. **`plugin enable` of a remote row keeps its files and answers `not-running` while no
    process runs the profile** (Q16 (a)). The half "does not answer the handshake" of
    `08:398`, `07:1870` and `02:326` is the server's and holds while a process runs the
    profile. With none, `plugin enable` of a remote row whose endpoint and pin the home
    holds keeps the files, exits 0 and answers `not-running`, with one more line on
    stderr: `the instance of <id> is not checked until a process runs <p>: start it with
    "aiopsctl plugin start <id>"`. Refusals 1 and 2 of decision 52 stand with no process
    too. At the next start the row follows the matrix row "Remote unreachable or handshake
    mismatch" (`08:477`; ADR-063 decision 66). `08:398`, `07:1870`, `02:326` and plugin
    record §11 gain "while a process runs the profile" for that half. `Enable` gains no
    toolbox part and makes no dial, and ADR-062 decision 27 gains no note.
    Note of 2026-11-28, the second set of answers of that date. The owner's answer of
    that set on the attempt value of a line of the endpoint table is (a), the form that
    ADR-047 decision 53 proposes, and that part records it. That decision leaves to
    this part whether `plugin enable` writes the value while no process runs the
    profile. It does. `Enable` of a remote row replaces the
    value in the line of the row's plugin in its write phase, under the lock and with
    the other changes of the method, before it submits (ADR-041 decisions 18 and 42),
    and it learns that no process runs the profile only from the submission (decision
    17). The outcome `not-running` keeps the files, and the new value is kept with
    them. `Enable` takes no branch on it and never reads the value. No process of
    that profile exists then to hold a report, and a process of another profile of the
    site that holds one against the old value dials once more at its next check, as
    ADR-047 decision 53 says. Refusals 1 and 2 of decision 52 come before the snapshot
    and write nothing, the value included, and a submission that is rolled back
    restores the line with the other files. `Enable` is thereby a writer of the
    endpoint table beside `plugin install` and `plugin start` (decision 60), its
    toolbox part stays `Render`, and it still makes no dial.

**Edits made with this record.** `00` is edited in the commit that records the answers
(`08:999`), and that commit makes the edits that "Edits on acceptance of the S2b part"
names for the options chosen:

- this ADR: the two Status lines, with a dated note at the acceptance order of the part;
  in decision 16, the method `Start`, the types and fields of decision 46 and the rows of
  its method table; the dated notes at decisions 17 and 19; in decision 21, the parts
  `Unit`, `Image` and `Boot`, the two forms, the error `ErrNoRuntime` and the fields of
  decision 47; in decision 30, `plugin start` in the row of `command-plugin` and the CLI
  spec rows of `plugin start`, `plugin new` and `plugin smoke`; and the dated note at the
  item of `plugin start` in decision 32;
- `00:137`: `start` among the `plugin` commands of P0;
- `07:1556`: the registries that have a remote form and the default runtime of each
  language (decision 50); `07:1566`: the two remote modules of the remote Go form
  (decision 51); `07:1570`: the outcome `not run` of step 7, the gate that still reads the
  manifest, no attestation, and the exit of decision 62; `07:1583`: the four readings of
  decision 63;
- `08:1293`, `02:313` and plugin record §11: the sentence of decision 64;
- `08:398`, `07:1870`, `02:326` and plugin record §11: "while a process runs the profile"
  for the half that the server decides (decision 66);
- ADR-047 decision 28: the row of the endpoint table names `plugin start` as the writer of
  a missing line (decision 60).

Lines that restate edited text are edited with them: plugin record §14, which restates
what smoke needs from `07:1583` (decision 63).

Not edited: `02:95` names the `plugin` commands by their range, and `02:206` and `08:430`
list a part of them, so none restates the list of `00:137`. `07:1536`, `07:1549` and
`07:1195` stand as written (decisions 62 and 64). ADR-062 and ADR-063 are not edited: no
chosen option names a line of them. The licence record, the community record and the
upstream register are not edited: decision 57 enters each item in the commit that first
uses it. The round records under `docs/design/community-r4/` stand as text of their date.
An option that the owner did not choose edits nothing.

Left to later commits, each named:

- the ADR table of `08` §3, with the commit that updates that table for the parts accepted
  on 2026-11-27;
- the dial of `plugin verify` in ADR-041 decision 27, in the test case and the row of
  ADR-020 that restate it there, and in ADR-044 decision 38, with the commit that records
  the owner's word on the difference of decision 65;
- the text that carries the rule on when `sidecars-static` reads the endpoint table, with
  the commit that records the owner's word on the open point of decision 60;
- the card of the figure `07-install-distribution`, whose source
  `docs/architecture/diagrams/src/07-install-distribution.json` restates `08:398` without
  the condition of decision 66, with the commit that next renders that figure;
- the rows of decision 59 marked "open", and what the answers to the questions of ADR-041
  and of the S2b parts of ADR-020, ADR-044, ADR-047 and ADR-048 change in what decision 59
  assumes, each by a dated note here before the code that the point governs merges, as the
  head of this part says;
- the minors of `operations` and `launch` with their suite revisions and the regenerated
  `requires`, and the help goldens, with the code of group 3 of ADR-063 decision 30
  (decisions 46 and 47);
- the licence-record rows and the register entries of decision 57, each in the commit that
  first uses its item.

### Points for the owner after the records of 2026-11-27

Note of 2026-11-27. The owner's answers on ADR-041 and on the S2b parts of ADR-020,
ADR-034, ADR-044, ADR-047, ADR-048 and ADR-054 were recorded on the same date as the
answers above, and the runs of ADR-041 decision 38 and of ADR-047 decision 39 were
recorded after them. This section holds the three points of this part that wait for
the owner, as questions Q17 to Q19, and what those records ask of this part. The status
of the part is not changed here: Q19 asks whether it stays accepted ahead of two texts
that it rests on. `Verify` of remote code waits for Q17, and `sidecars-static` for Q18.

**Q17. Which channel does `plugin verify` use?** This is the difference that decision
65 puts to the owner. Decision 65 (Q15 (a)) has `plugin verify` reach the container as
a unit, over mutual TLS with throwaway pairs. ADR-041 decision 27 and ADR-044 decision
38 have the runner reach it over the Unix socket of `plugin check`, with no network in
the container, which is option (b) of Q15; neither was put to the owner as a question.
ADR-020 decision 34 admits either channel.
- (a) Decision 65 holds. The row of `plugin verify` in ADR-041 decision 27, ADR-044
  decision 38, where the binary "gains no second dial", and the lines of ADR-020 that
  restate them are revised to it, and ADR-041 gains the dial of the check runner with a
  throwaway pair. The condition of the option is run before `Verify` of remote code is
  written. Row 4 of ADR-047 decision 39, run on 2026-11-27, bears on it: on the network
  of ADR-047 decision 32, in the gateway mode `isolated`, the host holds no IPv4
  address in the network. Whether a process on the host then reaches the container was
  not run. Where it does not, the runner dials from a container that joins the network,
  as the kernel container does, or (b) is the other way, as decision 65 says.
- (b) The Unix socket. ADR-041 decision 27 and ADR-044 decision 38 hold as written,
  decision 65 is reversed, and ADR-063 decisions 23 and 54 gain the dated note that Q15
  (b) names. The container has no network and gets one writable bind.
- Recommended: (a), with its condition run first. It is the answer that the owner gave
  to the one question that set both channels out, and (b) edits two accepted decisions
  of ADR-063. The run of the condition is small and decides whether (a) can be built as
  worded. Blocks: `Verify` of remote code and its cases (`ADR-063:756-758`).
- **Answered 2026-11-28: (a)**, with its condition run first, decision 67.

**Q18. Which text carries the rule on when `sidecars-static` reads the endpoint
table?** This is the open point of decision 60: the provider reads the table at every
generation or at every lookup, and not once at boot, and the answer of 2026-11-27 names
no text for that rule.
- (a) The S2b part of ADR-047, in its decision 29, which defines the file and now
  leaves "when it reads it again" to the row. That part is still proposed, and its
  revision takes the rule with the attempt value that ADR-041 decision 42 gives a line
  of the table.
- (b) A part of its own, for the definition `sidecars` and its provider (ADR-063
  decision 39).
- Recommended: (a). The rule is about one file, the part that defines the file is open
  for revision now, and no document is added. Blocks: `sidecars-static`.
- **Answered 2026-11-28: (a)**, decision 68.

**Q19. Does this part stay accepted ahead of ADR-041 and the S2b part of ADR-047?**
The head of the part gives the order: "This part is accepted together with those parts
or after them." This part is recorded as accepted on 2026-11-27, in its two status
lines and in its row of the ADR table of `08` §3. The S2b parts of ADR-020, ADR-044 and
ADR-048 are accepted on the same date. ADR-041 is not accepted, by the owner's answer
to its question Q14 (its decision 53) and the questions after its runs, and the S2b
part of ADR-047 is proposed, by the owner's answer to its question Q14 (its decision
48) and its questions Q15 and Q16. So the acceptance of this part came before two of
the texts that the order puts with it or before it, and the note of 2026-11-27 at the
order said otherwise until it was corrected.
- (a) The part stays accepted, and the order is read for the code. No code that a
  point of decision 59 governs merges before the text that owns the point is accepted,
  and where that text then differs from what decision 59 assumes, this part is
  corrected by a dated note first, as the head already says. The sentence on the order
  gains a dated note with that reading. No status line and no row of `08` §3 changes.
- (b) The order holds as written. The status of the part goes back to "answers
  recorded, not accepted" until ADR-041 and the S2b part of ADR-047 are accepted. The
  two status lines of this ADR and its row in the ADR table of `08` §3 change,
  decisions 45 to 66 stand as text, and the code that this part governs waits for that
  acceptance (ADR-063 decision 2).
- Recommended: (a). What the order protects is that no code merges on a point whose
  owning text may still change, and (a) keeps that with no change to a status that is
  recorded as the owner's word. Blocks: under (a), the code of each point that decision
  59 takes from ADR-041 or from the S2b part of ADR-047, until that text is accepted;
  under (b), all the code that this part governs.
- **Answered 2026-11-28: (a)**, decision 69.

**What the other records ask of this part,** each by an addition to this ADR or a dated
note here before the code that the point governs merges, and none a question:
- **`plugin smoke` of remote code needs a repository.** The owner's answer to question
  Q8 of the S2b part of ADR-047 (its decision 42) has `plugin install` and `plugin
  verify` of remote code refuse a local-path spec, and has smoke push its throwaway
  artifact to a repository that the author names, "in a form that the S2b part of
  ADR-061 fixes". Decision 55 names no repository and no push. The form is an addition,
  due before `Smoke` of remote code merges. The row of decision 59 on what `plugin
  verify` does with a local-path spec is settled by the same answer: it refuses, naming
  `plugin push`.
- **The command that renews the kernel's pair** (ADR-041 decision 43, its question Q4
  (b)) has no form in this part. The form is an addition, due before group 3 of ADR-063
  decision 30.
- **`plugin enable` writes the attempt value** of the row's line of the endpoint table
  (ADR-041 decisions 18 and 42). Decision 60 names `plugin install` and `plugin start`
  as the writers of that table, and `Enable` joins them with the revision of ADR-047
  decision 29.
- **`plugin start`, decision 45,** follows the answers to questions Q16, Q17 and Q18 of
  the S2b part of ADR-047, which come from the runs of its decision 39: when a network
  that already exists is checked, what follows the first attach of the kernel
  container, and whether a stopped container is started again or replaced.

Note of 2026-11-28: the first two are proposed as decisions 71 and 70 of the section
"Additions proposed 2026-11-28", and neither is accepted. The third waits for the
revision of ADR-047 decision 29. The fourth has its answers, which the owner gave on
2026-11-28, and "Owner answers of 2026-11-28" names the dated note that decision 45
still needs for them. Note of 2026-11-28, after the records and the runs of that date
were read together: the third is made by decision 53 of the S2b part of ADR-047, which
is still proposed, and the dated note at decision 45 is made. Note of 2026-11-28, the
second set of answers of that date: decisions 70 and 71 are accepted (decisions 72 to
75); the note of that set at decision 66 says that `plugin enable` writes the attempt
value with no process on the profile too; and the note of that set at decision 45
fixes the words of the three refusals of a network and the line of the wait.

### Owner answers of 2026-11-28

The project owner answered questions Q17 to Q19 of the section "Points for the owner
after the records of 2026-11-27" on 2026-11-28, each with its recommended option, which
is (a) in every question, Q17 on the condition that the option names. Each decision
below names the question it answers. The owner answered questions Q15 to Q21 of ADR-041
and questions Q15 to Q18 of the S2b part of ADR-047 on the same date, and each is
recorded in its own ADR. This record sets no text accepted and changes no status.

67. **Decision 65 holds: `plugin verify` reaches a unit over mutual TLS, and the
    condition is run before anything is revised** (Q17 (a)). The channel of `plugin
    verify` of remote code is the one of decision 65: a throwaway home, the unit of the
    artifact rendered into it, a throwaway key pair for each side, the unit started on
    an internal network of its own, and a dial with the throwaway kernel pair. Option
    (b), the Unix socket, is not chosen, and ADR-063 decisions 23 and 54 gain no note.
    - **The condition is run first.** The answer rests on one behaviour that was read
      in no source and run on no runtime: that a process on the host reaches the
      address of a container on an internal network of the container runtime (decision
      65). It is run on the network of ADR-047 decision 32, as `plugin start` creates
      it, before `Verify` of remote code is written, and its result is recorded in this
      ADR by a dated section. Row 4 of ADR-047 decision 39 bears on it: in the gateway
      mode `isolated` the host holds no IPv4 address in that network, and whether a
      process on the host then reaches the container was not run.
    - **Where the run holds,** the commit that records it makes the revisions that the
      option names, and no commit before it: the row of `plugin verify` in the table of
      ADR-041 decision 27; in ADR-044 decision 38, the bullet "How the binary reaches
      the container" and the words "the binary gains no second dial"; the lines of
      ADR-020 that restate them; and, in ADR-041, the dial of the check runner with a
      throwaway pair, which decision 59 lists as open.
    - **Where the run shows that the answer cannot be built as worded,** the point
      comes back to the owner and nothing is revised (ADR-063 decision 33). Decision
      65, ADR-041 decision 27 and ADR-044 decision 38 then stand as they are written,
      each with its note. Q17 names two other ways, a runner that dials from a
      container that joins the network, and the Unix socket of option (b). This record
      chooses neither: the choice is the owner's.
    - **None of those revisions is made with this record.** ADR-041, ADR-044 and
      ADR-020 are not edited here. `Verify` of remote code and its cases
      (`ADR-063:756-758`) do not merge before the run is recorded and, where it holds,
      before those three texts are revised.
    - The owner's answer of the same date to question Q21 of ADR-041 has the
      kernel-side package export the TLS dial and no Unix dial, and has the check
      runner bring its own connection from `internal/remotesuite`. Which package makes
      the dial of `plugin verify` under that answer is worded by the revision of
      ADR-041 decision 27 and of ADR-044 decision 38. It is not fixed here.
    - Note of 2026-11-28, after the run: the condition was run on the network of
      ADR-047 decision 32 and is not met, so the third bullet above applies. The
      section "Run of the condition of decision 67, recorded 2026-11-28" holds the
      rows and puts the point to the owner as question Q24, with the two ways that
      Q17 names and two more that the run showed. Nothing is revised.
    - Note of 2026-11-28, the second set of answers of that date: the owner answered
      Q24 with (a), the runner as a second container of the run on the unit's network
      (decision 76). The revisions that the second bullet above names are made with
      the record of that answer, in the words of Q24 (a) and not in those of Q17 (a):
      ADR-044 decisions 33 and 38 and ADR-020 decision 34 by dated notes, and the row
      of ADR-041 decision 27 by the record of ADR-041. The first sentence of this
      decision holds, and the dial with the throwaway kernel pair is the runner
      container's.
    - Note of 2026-11-29, the owner answers of 2026-11-29: the runner container runs
      from the image of the kernel container, with the suite binary bound in read-only
      (decision 78), and the run of decision 79 comes before `Verify` of remote code is
      written. The row of ADR-041 decision 27, ADR-044 decisions 33 and 38 and ADR-020
      decision 34 gain the image by dated notes of the same set.

68. **The S2b part of ADR-047 carries the rule on when `sidecars-static` reads the
    endpoint table, in its decision 29** (Q18 (a)). The rule is the one of decision 60:
    the provider reads the table at every generation or at every lookup, and not once
    at boot. ADR-047 decision 29 defines the file and, as written on 2026-11-27, leaves
    "when it reads it again" to the row. The revision of that part words the rule
    there, with the attempt value that ADR-041 decision 42 gives a line of the table.
    No part of its own is written for the definition `sidecars` on this point, which
    was option (b). Nothing is removed here. The sentence of decision 60 stands as what
    its answer requires of the provider, and the last row of the first table of
    decision 59 keeps its text. Once ADR-047 decision 29 holds the rule, that decision
    is the text that is cited for it. The S2b part of ADR-047 is proposed, so the rule
    is accepted with that part, and `sidecars-static` does not merge before it
    (decision 69).

69. **The S2b part stays accepted, and its acceptance order is read for the code** (Q19
    (a)). The part is accepted as of 2026-11-27. No status line of this ADR changes,
    and no row of the ADR table of `08` §3. The sentence of the head, "This part is
    accepted together with those parts or after them", is read for the code: no code
    that a point of decision 59 governs merges before the text that owns the point is
    accepted, and where that text then differs from what decision 59 assumes, this
    part is corrected by a dated note first, as the head already says. The sentence
    gains a dated note with that reading. Option (b), under which the status went back
    to "answers recorded, not accepted", is not chosen.
    - On 2026-11-28 the two texts that the part stands ahead of are ADR-041, which is
      not accepted, and the S2b part of ADR-047, which is proposed.
    - Until ADR-041 is accepted, the code of each point that decision 59 takes from it
      waits: the command that makes a credential again and what `plugin enable` does
      with no pin; the command that the fixture wraps; the deadline that makes "did not
      answer"; the closed list of reasons; the command line of `aiops-sdk manifest`;
      and the dial of the check runner.
    - Until the S2b part of ADR-047 is accepted, the code of each point that decision
      59 takes from it waits: the files of the unit, of the endpoint table and of the
      credentials; the file that pins the image; the network of an instance and the
      kernel container; the build file with its context; and what a command does with a
      local-path spec of remote code.
    - Other code that this part governs does not wait for the two.

**Edits made with this record.** All are in this ADR, and each is below the lines that
other records cite by number: this section; the line "Answered 2026-11-28" under Q17,
Q18 and Q19; a dated note at the acceptance order of the part (decision 69), at decision
60 (decision 68) and at decision 65 (decision 67); and a dated note under "What the
other records ask of this part". The two status lines of this ADR and its row in the ADR
table of `08` §3 are not edited (decision 69). The status line of the part still names
Q17 to Q19 as points that wait, and the note at the acceptance order says that each is
answered. No line of `00` and no other file of `docs/architecture/` is edited: no chosen
option names one. ADR-041 and ADR-047 are not edited: decision 67 makes no revision
before its run, and decision 68 points to ADR-047 decision 29 and adds nothing there.

Left to later commits, each named:

- ADR-041 decision 27, ADR-044 decision 38 and the lines of ADR-020 that restate them,
  with the commit that records the run of the condition of decision 67; where the run
  sends the point back to the owner, none of them is edited;
- in ADR-047 decision 29, the words of the rule of decision 68, with the commit that
  revises the S2b part of ADR-047 for the owner's answers of 2026-11-28;
- a dated note at decision 45 for the owner's answers of 2026-11-28 to questions Q16,
  Q17 and Q18 of the S2b part of ADR-047, in the commit that brings the records of that
  date together and before `plugin start` merges. By those answers `plugin start` reads
  a network of the unit name that already exists before it runs the fragment, and
  refuses one that fails the checks; after an attach that takes the kernel container
  out of the no-network mode it waits before it returns, for a bound that is read in
  the source of the Go resolver before the code is written; and a stopped container of
  an unchanged fragment is started again or replaced, with the checks made on it as on
  any other. The note cites the decision of ADR-047 that records each answer;
- `plugin enable` as a writer of the attempt value of the endpoint table (ADR-041
  decisions 18 and 42), with the same revision of ADR-047 decision 29.

Note of 2026-11-28, after the records and the runs of that date were read together.
The first item came back to the owner: the section "Run of the condition of decision
67, recorded 2026-11-28" holds the run and question Q24, and none of the three texts
is edited. The second and the fourth are made by decision 53 of the S2b part of
ADR-047, which words the rule in its decision 29 and names `plugin enable` as a writer
in its decision 28; that part is still proposed. The third is the dated note at
decision 45.

### Run of the condition of decision 67, recorded 2026-11-28

Note of 2026-11-28. The condition of decisions 65 and 67 was run on that date, as a
throwaway run on the tree of commit `84c7deb`, on the local machine. It committed
nothing, and every container, network, key and file that it made was removed. This
section is the dated record that decision 67 asks for. A row "holds" when the way that
it ran completed the handshake and left the instance with no route out, "fails" when it
did not, and nothing is inferred for what was not run.

**The condition is not met on the network of a unit, and nothing is revised.** Decision
65 rests on one behaviour: "a process on the host reaches an address on an internal
network of the container runtime".

- On the network of ADR-047 decision 32, internal with the gateway mode `isolated`,
  the host holds no IPv4 address, routes the address of the container to its own
  default gateway, and the dial ends at its deadline (row VC-A2).
- On a plain internal network the dial and the mutual TLS complete, with both pin
  comparisons, but only because the host holds the gateway address of the network,
  and by that address the instance reaches listeners of the host (row VC-A1). That is
  against point 2 of ADR-047 decision 32, it is the network that ADR-047 decision 36
  refuses, and it is less than "the container gets exactly what a unit gives an
  instance".
- A port published on a loopback address is not created on an internal network at
  all, and ADR-020 decision 34 forbids a published listener (row VC-B).

So the answer to question Q17 cannot be built as worded. By decision 65, "the work
stops on that point and the owner is asked again", and by decision 67 nothing is
revised: ADR-041 decision 27, ADR-044 decision 38 and the lines of ADR-020 that restate
them stand, each with its note. The point is question Q24 below. Three other ways
complete the handshake with the instance still fenced, each with other words than
those of decision 65 (rows VC-C, VC-D1 and VC-D2), and they are the options of that
question with the Unix socket of Q17 (b).

#### Versions and stand-ins

- Go `go1.26.8` on linux/amd64, with `google.golang.org/grpc` v1.82.1 and
  `google.golang.org/protobuf` v1.36.11 at the hashes that ADR-063 records; `go mod
  verify` passed, and the built binary reports both versions.
- CPython 3.12.16 with glibc 2.41 from the image
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b`, the
  local copy, whose id equals the pinned digest. `grpcio` 1.85.4, `protobuf` 7.36.2 and
  `typing-extensions` 4.16.0, installed with `pip --require-hashes` against the three
  SHA-256 values that ADR-063 records.
- Docker Engine and client 29.10.1, where the records of ADR-041 and ADR-047 ran
  29.10.0, with containerd v2.4.2 and runc 1.5.3: rootful, with no remapped user
  namespace, the firewall backend `iptables`, the userland proxy on, AppArmor, and the
  overlay snapshotter of containerd. Ubuntu 26.04.1 on Linux 7.0.0-44. The invoking
  user is `1000:1000`. Row VC-D3 used `nsenter` of util-linux 2.41.3.
- **Stand-ins,** in no commit, rebuilt from the record of the first run of ADR-041
  decision 38. `probe` is a static Go program. `probe gen` makes a throwaway home with
  the pairs of ADR-041 decision 20, in the layout of its decision 23 and with the modes
  of ADR-047 decision 43, and a second pair of the kernel's form that the instance does
  not trust. `probe dial` is the kernel side: TLS 1.3 as its lowest version, no chain,
  and a `VerifyConnection` that accepts only a presented certificate equal to the pin
  with the URI name `aiops://plugin/<id>`; it writes a report and exits 0 only on `OK`.
  `probe relay` copies bytes between a Unix socket and a TCP address and holds no key.
  `serve_tls.py` is a `grpcio` server with `ssl_server_credentials` that requires a
  client certificate and takes `kernel.pem` as its only root, with no interceptor,
  whose `Hello` handler compares the presented certificate with `kernel.pem`. The two
  certificates printed in the form of ADR-041 decision 20, and the throwaway home had
  the modes above: the home and the three directories 0700, the directory of the
  instance 0755 with three files of mode 0644, the kernel pair and the pin 0600.
- **The unit** of every row, `<unit>`: `docker run -d --name <unit> --network <network>
  --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount
  type=bind,src=<home>/remote/instances/<id>,dst=/aiops/identity,readonly --mount
  type=bind,src=<app>,dst=/app,readonly -e AIOPS_REMOTE_LISTEN=0.0.0.0:7443 -e
  AIOPS_REMOTE_CREDENTIALS=/aiops/identity <image> python -I /app/serve_tls.py`. These
  are the flags of row 4 of ADR-047 decision 39, with a second read-only bind that
  stands in for the content of the plugin image, so the binds were two and not the one
  of ADR-047 decision 30.
- **The dial of the kernel side,** `<dial>`: `probe dial -addr <address>:7443 -key
  <home>/remote/kernel/key.pem -cert <home>/remote/kernel/cert.pem -pin
  <home>/remote/pins/<id>/cert.pem -id <id> -out <report>`.
- **The dials from inside the instance,** `<egress>`: `docker exec <unit> python -I
  /app/egress.py` with a public address on port 443, and, on port 18443, where a
  listener of the host binds every address, the address of the host on its local
  network, the address of the default bridge and the gateway address of the unit's
  network, where it has one; and the lookup of a public name.

#### The rows

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| VC-CTL | Control. The same unit on a bridge network that is not internal, so that a dial that fails in a later row is the network's doing and not the stand-in's or the host firewall's | As above | `docker network create <control network>`; `<unit>` on it; `probe listen -addr :18443` on the host; `<egress>`; `<dial>` to the address of the container | holds | `serve()` started as the user and the group 65532. From inside, the public address, the address of the host on its local network, the address of the default bridge and the gateway of its network all connected, and a public name resolved. The dial of the host: `OK`, TLS 1.3 with `TLS_AES_128_GCM_SHA256`, the presented certificate equal to the pin, the URI name `aiops://plugin/<id>`; `serve()` logged the dialler accepted with the fingerprint of `kernel.pem` |
| VC-PIN | The two comparisons of ADR-041 decision 21 refuse, so an `OK` in the other rows means that both sides compared their pin. Run on the network of VC-A1; the refusal of a wrong pin was repeated in VC-C, VC-D1 and VC-D2 | As above | `<dial>` with the pin of the other pair; `<dial>` with `-id` of another plugin; `<dial>` with the key and the certificate of the other pair and the right pin; `docker logs <unit>` | holds | A wrong pin: `Unavailable` with `presented certificate is not the pin`, exit 1. The right pin and another id: `Unavailable` with `URI name is not aiops://plugin/<the other id>`, exit 1. Another self-signed pair of the kernel's form as the dialler: `Unavailable` with `error reading server preface: EOF`, exit 1; `grpcio` logged `CERTIFICATE_VERIFY_FAILED: unable to get local issuer certificate`, and no `Hello` reached the handler. This repeats R1-A4 and R1-A7 of ADR-041 |
| VC-A1 | The binary on the host dials the address of the container on a plain internal network, `--internal` with the default gateway mode: the handshake of ADR-041 decision 20, and whether the instance stays without a route out | As above | `docker network create --internal --ipv6=false <network>`; `<unit>` on it; `docker network inspect`; `ip -o addr show <bridge of the network>`; `ip route get <address of the container>`; `<dial>`; `<egress>` | fails | The handshake part holds: `OK`, exit 0, TLS 1.3, the presented certificate equal to the pin, and `serve()` accepted the kernel's fingerprint. The fence part fails. The network reports `Internal=true` and a gateway; the bridge of the host holds that gateway address, and the host routes to the container through that bridge. From inside the instance the public address, the address of the host on its local network and the address of the default bridge failed with `Network is unreachable`, and a public name did not resolve, but the listener of the host on the gateway address of the network connected. So the host reaches the instance only because it holds an address in the network, and by that address the instance reaches every listener of the host that binds all addresses. That is the contrast of row 4 of ADR-047 decision 39. What the fence would need here is a packet-filter rule of the host that drops what the instance sends to the gateway address, which root sets and no command of the site user can |
| VC-A2 | The binary on the host dials the address of the container on the network of ADR-047 decision 32: internal, the gateway mode `isolated` for IPv4 and IPv6, IPv6 off. This is the condition of decision 65 on the network that a unit has | As above | `docker network create --internal --ipv6=false -o com.docker.network.bridge.gateway_mode_ipv4=isolated -o com.docker.network.bridge.gateway_mode_ipv6=isolated <network>`; `<unit>` on it; `docker network inspect`; `ip -o addr show <bridge of the network>`; `ip route get <address of the container>`; `<dial>` with a deadline of 6 s; a plain TCP connect to port 7443; `<egress>` with one more dial to an unused address of its subnet and one to its own name on port 7443 | fails | The host does not reach the instance. The network reports `Internal=true`, a subnet and no gateway; the bridge holds an IPv6 link-local address alone. `ip route get` on the host answers with the default route of the host, through its default gateway on its outward interface: by the routing table the connect leaves the host and never enters the bridge. That is read from the route, and no packet was captured. The dial: `DeadlineExceeded`, exit 1, with no TLS started; the plain TCP connect: `i/o timeout`; `serve()` logged nothing. The instance stays fenced: the public address, the address of the host on its local network and the address of the default bridge failed with `Network is unreachable`, an unused address of its own subnet timed out, a public name did not resolve, its own name on port 7443 connected, and IPv6 is off on its interface. Row 4 of ADR-047 decision 39 is confirmed and extended: on the network of a unit no process of the host dials the address of the container. ADR-047 decision 44 already says so for a kernel on the host |
| VC-B | A port published on a loopback address for a container on an internal network, on both networks, with one contrast: the same publish for a container that is also on a bridge network that is not internal | As above | `<unit>` with `-p` of a loopback address and port 17443 to port 7443, on each internal network; `docker port <unit>`; `docker inspect` of `HostConfig.PortBindings` and `NetworkSettings.Ports`; the listeners of the host on the port, and the proxy processes of the runtime; `<dial>` to the loopback address. Contrast: the same on the control network, then `docker network connect <isolated network> <unit>`, `<dial>` and `<egress>` | fails | On both internal networks the runtime accepted the flag with no error and no warning and published nothing: `docker port` printed nothing, `HostConfig.PortBindings` held the binding and `NetworkSettings.Ports` held none for the port, the host had no listener on the port and no proxy process, and the dial got `connection refused`. Contrast: with a network that is not internal as well, the port was published on the loopback address and the handshake completed with the pin equal on both sides, but from inside the instance the public address, the address of the host on its local network and the address of the default bridge all connected. So a published port exists only together with a route out, and ADR-020 decision 34 forbids it by its words. No fence makes this way usable |
| VC-C | The runner as a second container on the network of ADR-047 decision 32, from the same image as a stand-in, with the binary and the throwaway kernel pair bound in from a run directory, and the result carried back by the exit code and by a file. This is the way that the text of question Q17 (a) names: "the runner dials from a container that joins the network, as the kernel container does" | As above. The image of the runner is a stand-in: only the static Go binary runs in it | A run directory of mode 0700 that holds `probe`, the kernel pair and the pin of the throwaway home, of mode 0600, and the report. `docker run --name <runner> --network <isolated network> --user 1000:1000 --cap-drop ALL --security-opt no-new-privileges --read-only --mount type=bind,src=<run directory>,dst=/run/aiops <image> /run/aiops/probe dial -addr <unit>:7443 ...`; the exit code of `docker run` and `State.ExitCode`; the same with a wrong pin. Then an idle member of the same form, `<egress>` from the instance with a dial to the address of the runner and a lookup of its name, the same dials from the runner, and `docker network inspect` | holds | The handshake completed from inside the network: `docker run` exited 0 and `State.ExitCode` was 0, 0.4 s from start to exit, with the unit name resolved by the resolver of the runtime at once; the container starts on the network, so the lag of ADR-047 decision 51 does not arise. The report on the host, of mode 0600 and owned by the invoking user: `OK`, TLS 1.3, the presented certificate equal to the pin, the URI name `aiops://plugin/<id>`; `serve()` accepted the kernel's fingerprint. A wrong pin: exit 1, and the report names `presented certificate is not the pin`. The instance stayed fenced with the runner as a member: the three outward dials failed with `Network is unreachable` and a public name did not resolve; the address of the runner answered `Connection refused` on a port where it does not listen, and the name of the runner resolved, as a member's does. The runner had no route out either: the same three dials failed, and only the instance on port 7443 connected. After the runner was removed the network held the instance alone |
| VC-D1 | The runner as a container that joins the network namespace of the instance, `--network container:<unit>`, and dials the loopback address; with the unit on the network of ADR-047 decision 32, and once more with the unit on `--network none` | As above; the same stand-in image | `docker run --name <runner> --network container:<unit> --user 1000:1000 --cap-drop ALL --security-opt no-new-privileges --read-only --mount type=bind,src=<run directory>,dst=/run/aiops <image> /run/aiops/probe dial -addr <loopback address>:7443 ...`; the same with a wrong pin; `docker network inspect <isolated network>`; `docker inspect <runner>`. Then `<unit>` with `--network none`, the same runner against it, and `<egress>` from that unit | holds | Exit 0; the report: `OK`, TLS 1.3, the presented certificate equal to the pin; `serve()` accepted the kernel's fingerprint. A wrong pin: exit 1 with `presented certificate is not the pin`. The network listed the instance as its only member throughout, and the runner reported `NetworkMode=container:<id>` with no network of its own, so "its network holds that container alone" of ADR-020 decision 34 holds as worded. With the unit on `--network none` the same dial was `OK`; that instance had the loopback interface alone, and every outward dial failed with `Network is unreachable`. The runner shares the loopback of the instance, so it must listen on nothing there, an abstract Unix socket included. The variant with no network is tighter than a unit's network and is not "an internal network of its own" |
| VC-D2 | The binary stays on the host and holds the key; a relay container on the network of ADR-047 decision 32 copies bytes between a Unix socket in a run directory and the port of the instance, and the mutual TLS runs end to end between the binary on the host and the instance. Run twice: the relay as a member of the network, and the relay in the network namespace of the instance | As above; the relay is `probe relay`, about 25 lines with no key, in the stand-in image | A run directory of mode 0700 with a directory for the socket; `docker run -d --name <relay> --network <isolated network> --user 1000:1000 --cap-drop ALL --security-opt no-new-privileges --read-only --mount type=bind,src=<run directory>,dst=/run/aiops <image> /run/aiops/probe relay -unix /run/aiops/sock/relay.sock -to <unit>:7443`; on the host `probe dial -unix <run directory>/sock/relay.sock` with the kernel pair and the pin of the throwaway home; the same with a wrong pin and with the other pair; `<egress>`. Second run: the relay with `--network container:<unit>` and `-to <loopback address>:7443` | holds | The binary on the host: exit 0, `OK`, TLS 1.3 with `TLS_AES_128_GCM_SHA256`, the presented certificate equal to the pin, the URI name `aiops://plugin/<id>`; `serve()` accepted the kernel's fingerprint, so both comparisons were made through the relay. A wrong pin: exit 1 with `presented certificate is not the pin`. The other pair as the dialler: exit 1 with `error reading server preface: EOF`. The socket was of mode 0600 in a directory of mode 0700 of the invoking user. The kernel key never left the host, and the one bind of the relay held the binary and the socket. The instance stayed fenced: the three outward dials failed with `Network is unreachable`, and the address of the relay answered `Connection refused` on a port where it does not listen. Second run: the same `OK` and the same refusal, and the network listed the instance as its only member |
| VC-D3 | The binary on the host enters the network namespace of the instance and dials the loopback address, with no container and no change of the network | As above; `nsenter` of util-linux 2.41.3 | As the invoking user, `nsenter --net=/proc/<pid of the instance>/ns/net true`. For the record, as root, `nsenter` into the namespace, then the dial as the invoking user with its groups cleared | fails | As the invoking user: `cannot open /proc/<pid>/ns/net: Permission denied`. As root the dial was `OK`, TLS 1.3, with the pin equal. The way needs root on the host for every `plugin verify`, and no decision gives `aiopsctl` root: the site user is unprivileged, and ADR-047 decision 31 has `aiopsctl` run no command that root must run. It is no way for the product |
| VC-NOTRUN | Ways that were considered and not run | None | None | not run | (1) A packet-filter rule of the host that closes the gateway address of a plain internal network to the instance, which VC-A1 would need: it changes the host and needs root. (2) The binary copied into the instance's own container and run there with `docker exec`: it puts the throwaway key of the kernel and the judge of conformance inside the third party's container under the third party's user, against ADR-020 decision 34, "a process other than the container that the runner started cannot answer the runner"; refused by reading. (3) The rendered compose fragment and the systemd unit: the unit was started with `docker run`. (4) A nested engine at 29.10.0 with the flags of the S2a exit, the firewall backend `nftables`, a rootless engine, Podman and SELinux |

#### What the result touches

- **Decision 65 and decision 67.** The condition is not met on the network that a unit
  has (VC-A2). It is met only on a network that is weaker than a unit's (VC-A1), and a
  published port is no way (VC-B). The answer to Q17 cannot be built as worded, the
  point is back with the owner as question Q24, and nothing is revised.
- **ADR-041 decision 27, ADR-044 decision 38 and the lines of ADR-020 that restate
  them** are not edited. Each stands with its note of 2026-11-27 or 2026-11-28.
- **ADR-047 decision 44** has a kernel on the host not reach the network of a unit
  until S7. VC-A2 agrees with it, and it needs no change.
- **Decision 54** has the step `suites` report "the container started, the handshake
  passed", and question Q15 has the runner dial "the address of the container on that
  network". Both are read with the channel that the owner chooses, and the case of
  `ADR-063:756-758` proves that channel on the runtime of the exit.
- **ADR-041 decision 21** holds in every row that reached the instance: both sides
  compared their pin, and each wrong pin and each untrusted dialler was refused
  (VC-PIN).

#### Limits of the run

- One engine: Docker Engine 29.10.1, rootful, with no remapped user namespace, the
  firewall backend `iptables` and the userland proxy on, under AppArmor. Not run: the
  nested engine at 29.10.0 with the flags of the S2a exit, the backend `nftables`, a
  rootless engine, Podman and SELinux.
- Stand-ins. `serve_tls.py` is not `serve()` of the SDK, and `probe` is not the suite
  binary: one unary call named `Hello` was driven, not the frozen `Hello`, the
  session, check 3 or a suite. The unit was a `docker run` and no rendered fragment or
  systemd unit.
- The image of the runner and of the relay was the Python image as a stand-in. Which
  image a runner or a relay container runs from on the host of an operator was not
  determined.
- The dial to a public address used one address on port 443, and the dials to the host
  used one listener on every address of the host; the control row shows both reachable
  from a container on a network that is not internal.
- No timing under load, no restart of the instance during a run and no two runs of
  `plugin verify` at once on one host were tried.
- The Unix socket of Q17 (b) and the packet-filter rule that VC-A1 would need were not
  run. The build of `probe` left what it fetched in the module cache and the build
  cache of the Go toolchain of the local machine.

#### Question for the owner after the run

The question gives its options, the recommended one, why, and what the answer blocks.
An option that changes a written line names the lines.

**Q24. How does `plugin verify` reach the container, now that the host does not reach
the network of a unit?** The owner answered Q15 and Q17 with (a): `plugin verify`
starts the container as a unit and reaches it over mutual TLS with throwaway pairs.
The condition of that answer is not met (VC-A2), so the answer cannot be built as
decision 65 words it. The text of Q17 (a) names two other ways, and the run adds two.
- (a) The runner is a container of the run on the unit's network (VC-C). The binary
  that runs the suites is the first process of a second container, which joins the
  network of ADR-047 decision 32, dials the unit name on port 7443 as the kernel
  container does, and has one bind, the run directory, through which the result comes
  back. Words that change: in decision 65, the sentence of the condition, since the
  dialler is a container of the run and no process on the host, and what the runner
  container gets (the invoking user, no capability, no privilege gain, a read-only
  root, no path of a home, and no listener); in ADR-044 decision 33, "the binary that
  this part runs as its child" and "the child alone dials", for a run with `Image`
  set, and its decision 38 as Q17 (a) already has it revised; in ADR-020 decision 34,
  "its network holds that container alone", which becomes that container and the
  container of the runner; and ADR-041 decision 27 gains a row for this runner. Open
  with it: which image the runner container runs from on the host of an operator, and
  that the throwaway key of the kernel side is bound into a container, a first-party
  one.
- (b) The runner is a container in the network namespace of the instance (VC-D1) and
  dials its loopback address. As (a), and ADR-020 decision 34 holds as worded, since
  the network keeps one member. Decision 65 then says that the runner joins the
  namespace of the unit, not that it dials "the address of the container on that
  network"; ADR-044 decision 33 changes as in (a). The same open point on the image.
  The dial does not go by the unit name, as the kernel container's does.
- (c) The binary stays on the host, and a relay container that holds no key carries
  the bytes (VC-D2). The suite binary stays the child of `aiopsctl` as ADR-044
  decision 33 has it, the throwaway key of the kernel side never enters a container,
  and the mutual TLS runs end to end. Decision 65 gains the relay and says that the
  binary dials a Unix socket of its run directory over which the TLS of ADR-041
  decision 20 runs; that connection is the check runner's own, from
  `internal/remotesuite`, as the owner's answer to question Q21 of ADR-041 has it,
  since the TLS dial of ADR-041 decision 28 takes a TCP endpoint; ADR-020 decision 34
  keeps "holds that container alone" with the relay in the namespace of the instance,
  or names the relay as a second member. It adds a relay program and an image for it,
  which no decision names and which ADR-063 decision 35 has read before its first
  use.
- (d) The Unix socket, option (b) of Q17. ADR-041 decision 27 and ADR-044 decision 38
  hold as written, decision 65 is reversed, and ADR-063 decisions 23 and 54 gain the
  dated note that Q15 (b) names. The container has no network and one writable bind,
  so it is not what a unit gives an instance. Not run: that the user of the container
  opens a socket in a directory that the invoking user can reach is still read in no
  source.
- (e) A plain internal network for `plugin verify` alone (VC-A1). It builds the
  sentence of decision 65 as worded and weakens the fence: the host holds an address
  in the network, and the instance reaches listeners of the host on it unless root
  adds a packet-filter rule. It weakens ADR-047 decisions 32 and 36 and the "no route
  out" of reading 3 of question Q15 of the S2b part of ADR-020 for this command, and
  needs the owner's word (ADR-063 decision 33).
- Recommended: (a). It is the way that the owner's answer already names where the host
  does not reach the container, it keeps what the owner chose twice, a container that
  gets exactly what a unit gives an instance and is reached over mutual TLS with
  throwaway pairs, and its dial goes the way of the kernel container's: the unit name
  on port 7443 of the unit's network. Its cost is the words above and one open point,
  the image of the runner, which the revision names before `Verify` is written. (b)
  changes fewer words of ADR-020 and dials a path that no kernel uses. (c) adds a
  program and an image. (d) reverses the answer and edits two accepted decisions of
  ADR-063. (e) is not recommended. Blocks: `Verify` of remote code and its cases
  (`ADR-063:756-758`), the row of `plugin verify` in ADR-041 decision 27, and with it
  the acceptance of ADR-041.
- **Answered 2026-11-28, the second set: (a)**, decision 76. The open point that the
  option names, the image of the runner container, is question Q25.

#### Edits made with this record, and left

Made, in this ADR: this section; dated notes at decisions 65 and 67, at the acceptance
order of the part, and after the list "Left to later commits" of the section "Owner
answers of 2026-11-28"; and the dated note at decision 45 for the owner's answers of
2026-11-28 on the S2b part of ADR-047. The two status lines and the row of this ADR in
the ADR table of `08` §3 are not edited (decision 69). ADR-041 decision 27, ADR-044 and
ADR-020 are not edited.

Left to the commit that records the owner's answer to Q24: decision 65 as the answer
has it, and, in the three other ADRs, the lines that the chosen option names. Left as
the section "Additions proposed 2026-11-28" below lists them: the answers to questions
Q20 to Q23, on which decisions 70 and 71 wait.

Note of 2026-11-28, the second set of answers of that date: both are made by the record
of that set, the section "Owner answers of 2026-11-28, the second set". Decision 65 is
read as decision 76 has it, ADR-044 and ADR-020 gain their dated notes, and the row of
ADR-041 decision 27 is written by the record of ADR-041.

### Additions proposed 2026-11-28

- Status: **accepted 2026-11-28 by the project owner**, with the second set of answers
  of that date: (a) to each of questions Q20 to Q23 below, which the section "Owner
  answers of 2026-11-28, the second set" records as decisions 72 to 75. Decisions 70
  and 71 were proposed earlier on the same date and waited on those questions; the
  word "Proposed" in their headings and the words "the recommended option" in their
  text are of the proposal, and the text below stands as it was proposed. They are the
  two forms that the section "Points for the owner after the records of 2026-11-27"
  names as missing: the command that renews the kernel's pair (ADR-041 decision 43)
  and the form by which `plugin smoke` of remote code names its repository (ADR-047
  decision 42). The status of the S2b part does not change with them (decision 69). No
  code that either governs merges before the owner accepts it (ADR-063 decision 2),
  nor, from the acceptance, before the text that it rests on is accepted (decision
  69).
- What each blocks. Decision 70: the method and the command of the renewal, in group 3
  of ADR-063 decision 30. Decision 71: `Smoke` of remote code and its case in ADR-063
  decision 28.
- What each rests on. ADR-041 is not accepted and the S2b part of ADR-047 is proposed.
  Decision 70 takes the files of the credentials and the function that makes a pair
  from ADR-041 decisions 23, 25 and 27. Decision 71 takes the push, the tag of the
  image and the image reference of a unit from ADR-047 decisions 25, 31, 42 and 47.
  Where the accepted text of either differs from what is assumed here, the decision is
  corrected by a dated note before its code merges, as decision 69 reads the order.
- Citations are those of the head of the S2b part.
- What was run and what was read. Nothing was run for this proposal, and no source of a
  container runtime or of a registry was read for it. Each behaviour that a decision
  relies on is marked as an assumption, with what proves it.

70. **Proposed: one command renews the kernel's pair alone, `plugin renew-kernel`.**
    ADR-041 decision 43 gives the command and what it does: "under the write lock it
    makes a new pair, writes `kernel.pem` into every instance's directory, replaces
    `remote/kernel/` and restarts the units it finds running". It submits no
    generation, and its form is this part's. The name and the row of the command are
    question Q20, and the text below uses the name of the recommended option.
    - **Form.** `plugin renew-kernel`, with no argument and no flag. It takes no id and
      no `--profile`: a site holds one kernel pair, and every path under `remote/` is of
      the site and not of a profile (ADR-047 decision 28). The home is `$AIOPS_HOME`;
      with none, the command is a usage error and exits 2 (decisions 10 and 17).
    - **What it does, in order.**
      1. It asks the container runtime for the state of the unit of every installed
         remote plugin id, through `Unit` (decision 47). A host with no container
         runtime, or none that answers, ends here with nothing written: the command
         cannot then say which instances run and hold the old certificate.
      2. **The write phase**, under the write lock, with the snapshot of decision 17.
         It reads the home and refuses where the home holds no `remote/kernel/`. It
         checks the closed directories as install of remote code and `plugin start`
         check them (ADR-047 decision 30), since it writes a key under them. It
         makes a new key pair and certificate for the kernel with the function that
         install uses (ADR-041 decisions 20 and 27). It writes the new certificate as
         `kernel.pem` into `remote/instances/<plugin id>/` of every installed remote
         plugin and replaces `remote/kernel/key.pem` and `remote/kernel/cert.pem`
         (ADR-041 decision 23). Each file is written whole and replaced by a rename,
         with the owner and the mode that the S2b part of ADR-047 gives its path. It
         writes nothing else: no pin, no pair of an instance, no line of the endpoint
         table and no unit file. It submits nothing. A write that fails restores the
         snapshot, and the old pair stands whole. Then the snapshot, which holds the
         old key, is removed, and the lock is released.
      3. **The run phase**, with no lock. For each id whose unit runs, it stops the
         container and starts the unit again, as `plugin start` does where it made a
         new pair (decision 45, steps 3 and 4), on the target of the id (decision 48)
         and with every check that `Start` makes before it starts anything. A unit that
         does not run is left as it is: its instance reads the new `kernel.pem` when it
         next starts.
    - **The lock** is held for the write phase alone, as `Start` holds it (decision
      46): a holder holds it through bounded steps only (decision 19), and a restart
      waits for the runtime. "Under the write lock" of ADR-041 decision 43 is read for
      the writes. A `plugin install` or a `plugin start` that takes the lock between
      the two phases copies the new certificate where it writes a `kernel.pem`, since
      each writes it from the current pair (ADR-041 decision 25). A second renewal
      between the two phases makes one more pair, and a unit that the first then
      restarts reads the newest file.
    - **A restart never undoes the renewal.** The run phase starts after the snapshot
      is gone. From the release of the lock the old key is in no file of the home,
      whatever a restart then does (ADR-041 decision 23). What the command does with a
      unit that it could not restart is question Q21.
    - **Sessions.** The command restarts no kernel process and submits no generation,
      so the method answers no `Outcome`. The proxy reads the kernel's key and
      certificate at every dial (ADR-041 decision 26), so its next dial presents the
      new pair. Each open session is lost with its unit and returns inside the
      reconnect budget (ADR-041 decisions 18 and 43). An instance that still runs on
      the old `kernel.pem` keeps a session that is open, and it refuses the next dial
      of its proxy, which is refusal 4 of decision 52, "refused the kernel's
      certificate".
    - **Output**, on stderr, with nothing on stdout (decision 11). One line per file
      that the write phase wrote, as every write of the home prints it, and the note
      `a new kernel pair was made for <home>: <fingerprint>`, with the fingerprint of
      the new certificate and no key material (ADR-041 decision 23). Then one line per
      installed remote plugin id: `restarted <id>: <image reference by digest>`; `not
      running <id>: the instance reads the new certificate at its next start`; or `not
      restarted <id>: <reason>: run "<command>"`.
    - **Exit.** 0 where every unit that ran was restarted. With question Q21 (a), 1
      where one was not, after every line above and with the new pair kept.
    - **Refusals**, each with exit 1 and nothing written:

      | Refusal | What stderr holds |
      |---|---|
      | The host has no container runtime, or none that answers | The text of `ErrNoRuntime` (decision 47) |
      | The home holds no `remote/kernel/` | `<home> holds no kernel pair: no remote artifact is installed` |
      | The home, or a directory above an instance's directory, is not the site user's | The refusal of ADR-047 decision 30, as install of remote code and `plugin start` make it |

    - **The definition.** `operations` gains the method in the minor of decision 46, or
      in the minor after it where that one has merged. The change is additive, and
      `compatibleFrom: "0.1"` is kept.

      | Change of the definition | What it is |
      |---|---|
      | The method `RenewKernel`, with `RenewKernelRequest` and `Renewed` | `RenewKernelRequest` holds `Caller` and `Home`. `Renewed` holds `Fingerprint`, of the new certificate; `Units`, one entry per installed remote plugin id, with `ID`, `Outcome` (`restarted`, `not-running` or `not-restarted`, with the reason of the last), `Image` and `Target`; and `Change`, whose `Written` and `Notes` hold what the write phase wrote |
      | The error `ErrNotRestarted` | Matches the error of a `RenewKernel` that kept the new pair and did not restart a unit that ran (question Q21) |
      | In `Home.Remote`, the fingerprint of the kernel's certificate | The suite reads the renewal through it, since it reads no file (decision 18) |

      | Method | Command (decision 30) | Writes the home under the lock | Gate entry point (ADR-060 decision 17) | Toolbox parts (decision 21) | Source |
      |---|---|---|---|---|---|
      | `RenewKernel` | `plugin renew-kernel` | Yes, in its write phase alone: `remote/kernel/`, and `kernel.pem` in the directory of every instance | None | `Unit` | ADR-041 decisions 25 and 43; `00:413` |

      `Unit` gains no action: the method uses `state`, `stop` and `start`. In `aiops`
      `Unit` answers `ErrNotCarried` (decision 47), so in a server process the method
      refuses at its first step and writes nothing. The kernel's pair is renewed by
      the command run on the host and by nothing else.
    - **Fake and suite** (decision 18). The fake takes from its config what the runtime
      answers for each id, as it does for `Start` (decision 46). The suite revision
      that adds the method adds these cases:
      - on a home with two installed remote ids, one of whose units runs, the method
        answers a new fingerprint, which `Home` shows in place of the old one,
        `restarted` for the one and `not-running` for the other, and it starts no unit
        that did not run;
      - the pin of each id is the one that `Home` showed before;
      - on a home with no remote artifact it is refused and writes nothing;
      - with no container runtime it returns the error that names what the host lacks
        and writes nothing; with no home it is a usage error; after release it returns
        `ErrInactive`;
      - with question Q21 (a), with a restart that fails, the new fingerprint is kept,
        the unit is `not-restarted` with its reason, and the error matches
        `ErrNotRestarted`.
    - **Tests**, beside those of decision 58:
      - T1 tests of `plugins/operations`, on the files: after the method returns the
        old key is in no file of the home; `kernel.pem` in the directory of every
        instance is the new certificate; no pin and no key of an instance changed in
        any byte; a write that fails leaves the old pair whole; and no lock is held
        while a unit restarts;
      - in the job that holds a container runtime: an instance that the command
        restarted completes the handshake with the kernel on the new pair and refuses a
        dialler that holds the old one (`00:413`); and an instance that was left
        running on the old certificate refuses the next dial of its proxy, with the
        text of refusal 4 of decision 52;
      - the help golden of the command, its cases in `fixtures/commands/`, and its
        exit codes: 2 with no home, 1 for each refusal, 0 where every unit that ran was
        restarted.
    - **Assumption**, read in no source: that `sdk/remotehost` and `serve()` read
      `kernel.pem` when the instance starts and not again while it runs. ADR-041
      decision 43 restarts the units for that reason, and ADR-041 fixes what each SDK
      reads and when. Of the container runtime and of the service manager the command
      assumes what decisions 45 and 48 assume, and nothing more.
    - **Licences.** The command runs no program that decision 57 does not list.
    - Note of 2026-11-28, the second set of answers of that date: accepted, with the
      owner's answers (a) to questions Q20 and Q21 (decisions 72 and 73).
    - Note of 2026-12-15, decided under the owner's delegation of 2026-12-05 (S2b report
      §4 (aq) 17). The **Output** bullet above lists the write lines, the note and then
      the unit lines, and names no progress line. `RenewKernel` writes the waits of its
      restarts through the writer of progress lines of its request, as `Start` does (the
      note of 2026-12-08 at decision 45); the command holds what it writes and prints it
      after the lines and the note of the write phase and before the lines of the units,
      so a refusal of the write phase prints no wait line and the exit-1 path prints the
      waits of the units that ran. Not chosen: (b) the waits printed as they begin, before
      the lines of the write phase, which the finding names; (c) after the lines of the
      units, which would put a wait of the run phase after the lines of the units.

71. **Proposed: `plugin smoke` of remote code names its repository with the flag
    `--repository`.** ADR-047 decision 42 has remote code run from a registry only.
    `plugin install` of remote code refuses a local-path spec, and `plugin smoke` of
    remote code "pushes its throwaway artifact to a repository that the author names,
    in a form that the S2b part of ADR-061 fixes". Decision 55 names no repository and
    no push, and its step 2 installs what its step 1 packed. How the author names the
    repository is question Q22, and the text below uses the recommended option.
    - **Form.** `plugin smoke <dir> --against <release> [--repository <repository>]
      [--modcache <dir>] [--mirror <prefix>=<site prefix>]... [--builder image|local]`.
      `--repository` is required where the manifest lists `remote`, and it is not read
      for a manifest that lists `inproc` alone, as `--modcache` is required where the
      manifest lists `inproc` and is not read for one that lists `remote` alone
      (decision 55). `<repository>` is what `plugin push` takes as its argument: the
      host of a registry and the path of a repository, with no tag and no digest.
    - **The path.** Step 1 of decision 55 stands. A push follows it, and step 2 then
      installs from the registry:
      - `Push` of the layout that step 1 packed and signed, to `<repository>`, as
        `plugin push` does it: the image under its tag, then the artifact, then what
        the signature added (ADR-047 decisions 25 and 47);
      - `Install` of the spec by digest that `Push` answered,
        `oci://<repository>@sha256:<digest>`, into the test-only profile, and `Enable`
        of the row, as step 2 has them. The unit that install renders then names the
        image in that repository by its digest (ADR-047 decision 31), and the
        container runtime pulls it from there when `Start` runs in step 3.

      Steps 3 to 6 of decision 55 stand as written.
    - **Credentials.** Smoke reaches the repository as `plugin push` does, with the
      registry credentials of the invocation's environment, and the container runtime
      pulls the image with its own (`00:416`). Smoke takes no credential, writes none
      into the throwaway home and gives none to a container.
    - **The gate.** No entry point is added. `Push` evaluates none (decision 16), and
      `Install` on the throwaway home evaluates `plugin install`, as decision 46 lists
      it for `Smoke`.
    - **Refusals.**

      | Refusal | Exit | What stderr holds |
      |---|---|---|
      | The manifest lists `remote` and `--repository` is absent | 2, a usage error (decision 10) | `plugin smoke of remote code takes --repository <repository>: remote code runs from a registry only`, and the synopsis |
      | `<repository>` holds a tag or a digest | 2, a usage error | The text that `plugin push` prints for it |
      | The registry refuses the push | 1 | The error of the registry. Nothing was installed and nothing was started |
      | The container runtime does not pull the image from the repository | 1 | The error of the runtime, as `Start` gives it (decision 45) |

      In each the throwaway home and what smoke made on the host are removed, as
      decision 55 has it.
    - **What it leaves.** On the host, nothing, as decision 55 says. In the repository,
      what the push put there: the image manifest with its tag and its blobs, the
      artifact, and the signature of the throwaway key. Whether smoke leaves or deletes
      them is question Q23. The sentence of decision 55, "writes no home of the site
      and nothing beside the plugin", gains the repository that the author named.
    - **The definition.** The request of `Smoke` gains the field `Repository`, in the
      minor of decision 46, and its result does not change. The sentences of decisions
      46 and 55 that say `Smoke` keeps its request gain a dated note. The row of
      `Smoke` in the method table of decision 46 gains no toolbox part, since `Push`
      needs none.
    - **Fake and suite.** `Smoke` of a plugin whose manifest lists `remote`, with no
      repository, is a usage error and calls no part of the toolbox. A run with a
      repository needs a registry and a container runtime, so it is a case of the exit
      and no case of the suite.
    - **Tests**, beside those of decision 58: the help golden of `plugin smoke`; the
      two usage errors, with nothing pushed; and the smoke case of ADR-063 decision 28,
      which passes a repository of the exit's registry (ADR-063 decision 32) and
      asserts that the spec that was installed is the one that the push answered.
    - **Assumptions**, read in no source for this proposal: that the container runtime
      of the host reaches the repository under the name by which `aiopsctl` reached
      it, a registry on the loopback interface of the host among them; and that it
      pulls by digest an image that was pushed under a tag. Row 2 of ADR-047 decision
      39 pulled an image by digest from the registry that the project pins, on the
      runtime of that run, and the push there was a script and not `plugin push`. The
      smoke case of ADR-063 decision 28 proves both on the runtime of the exit.
    - Note of 2026-11-28, the second set of answers of that date: accepted, with the
      owner's answers (a) to questions Q22 and Q23 (decisions 74 and 75).

**What the additions ask of the other parts,** each by the revision of that part or by a
dated note there, and none made with this proposal:

- ADR-041: the name of the command at its decision 43; that an instance reads
  `kernel.pem` at its start (the assumption of decision 70); and, among its cases, a
  dialler that holds the old kernel pair, refused by an instance after the renewal.
- The S2b part of ADR-047: in the table of its decision 28, the command as a writer of
  `remote/kernel/` and of `kernel.pem` under `remote/instances/`, which the section
  "Questions for the owner after the runs" of that part already leaves to this name;
  and in its decision 30, the renewal beside install and `plugin start` among the
  commands that check the closed directories.
- ADR-063 decision 36: with question Q20 (a) `command-plugin` registers fifteen
  commands under the cap that was estimated for fourteen. The cap stands and stays an
  estimate.

Note of 2026-11-28, the second set of answers of that date. Made with the record of that
set, each by a dated note: the name of the command at ADR-041 decision 43; the command
as a writer of two rows of the table of ADR-047 decision 28; and the renewal among the
commands that check the closed directories, at ADR-047 decision 30. Not made, and left
to the record of ADR-041: that an instance reads `kernel.pem` at its start, and the case
of a dialler that holds the old kernel pair. ADR-063 decision 36 is not edited: the cap
stands.

**Edits on acceptance of the additions.** None is made with this proposal. The commit
that records the owner's answers makes those that the chosen options name:

- this ADR: in decision 16, the method `RenewKernel`, its types, its error and its row;
  in decision 19, a dated note that the method holds the lock for its write phase
  alone; in decision 30, the command in the row of its group and in the CLI spec, and
  `--repository` in the CLI spec row of `plugin smoke`; dated notes at decisions 46 and
  55 for the request, the path and what smoke leaves; and in decision 58, the tests of
  decisions 70 and 71;
- `00:137`: the command among the commands of P0, in the group that the answer to Q20
  names. `00:413`: the name of the command, where the cell reads "the form of the
  command is the S2b part of ADR-061". The acceptance of decision 70 is the owner's
  word for both;
- `07:1583`: the name of the flag, where the line says that smoke needs a repository
  for `remote`; with it the lines that restate what smoke needs, the row `Smoke` of
  `07:1537` and plugin record §14;
- with Q21 (c), ADR-041 decision 43 and `00:413`, which have the command restart the
  units;
- an option that the owner does not choose edits nothing.

Note of 2026-11-28, the second set of answers of that date: the commit that records the
answers makes these edits, and the section "Owner answers of 2026-11-28, the second set"
lists each. The edits of decisions 16, 19 and 30 stand in decision 77, for the reason
that it gives. Q21 (c) is not chosen, so its item edits nothing.

#### Questions for the owner on the additions

Each question gives its options, the recommended one, why, and what the answer blocks.
An option that changes a written line says so and names every line it edits.

**Q20. What is the name of the command that renews the kernel's pair, and which row
holds it?** ADR-041 decision 43 gives `aiopsctl` one command and leaves its form here.
`00:137` lists the commands of P0 and leaves exact names to the CLI spec, so every
option adds a name to `00:137` and to the CLI spec of decision 30, and puts that name in
the cell of `00:413`. No option keeps `00:137` as written.
- (a) `plugin renew-kernel`, the fifteenth command of `command-plugin`.
- (b) `key renew-kernel`, the second command of `command-key`, beside `key generate`.
- (c) `remote renew-kernel`, in a new group `remote` with a sixth command row,
  `command-remote`. Decisions 29 and 30 and the bundle `aiops-cli` then gain a row.
- Recommended: (a). Every command that writes under `remote/` or restarts a unit is a
  `plugin` command: `install`, `start`, `disable` and `remove`. An operator who has run
  `plugin start` looks for the renewal beside it. `key generate` writes a signing key
  pair for an author and reads no home, so (b) puts two kinds of key under one group.
  (c) adds a row and a group for one command. The cost of (a) is a fifteenth command
  under a cap that was estimated for fourteen (ADR-063 decision 36). Blocks: the
  command row, its help golden, and the edits of `00:137` and `00:413`.
- **Answered 2026-11-28, the second set: (a)**, decision 72.

**Q21. What does the command do with a unit that it could not restart?** ADR-041
decision 43 has it restart "the units it finds running" and says nothing of a restart
that fails: the runtime does not stop the container, the service manager refuses the
site user (decision 48), or a check of `Start` refuses the unit once it is stopped.
- (a) The renewal is kept, the command goes on to the next unit, and it exits 1 after
  the last. The unit is `not-restarted` with its reason, the error matches
  `ErrNotRestarted`, and the line of the unit ends with the command to run. Where the
  container was not stopped, that command is the restart of the target by the unit's
  name, `docker restart <unit name>` or `systemctl restart <unit name>`, as decision 49
  prints a stop: `plugin start` leaves an instance that runs, so it would not make that
  instance read the new certificate. Where the container was stopped and not started,
  the command is `aiopsctl plugin start <id>`, and the unit stays stopped until then.
  Until its restart an instance that was not stopped still trusts the old certificate,
  and the line says so.
- (b) The command keeps the snapshot and the lock until every restart is done, and
  restores the old pair where one fails. The lock is then held through steps that wait
  for the runtime, which decision 19 forbids, and a failed restart puts back a key
  that the operator renews because it may be known to another. It edits decision 19.
- (c) The command restarts nothing. It prints each unit that runs with the restart
  command of its target and exits 0. That changes ADR-041 decision 43 and the cell of
  `00:413`, which have the command restart the units, and needs the owner's word
  (ADR-063 decision 33).
- Recommended: (a). It is the rule of decision 49 for a stop that fails: what was
  written stays written, nothing is hidden behind exit 0, and the operator is given
  the one command that finishes the work. Blocks: the method, its error and its suite
  cases.
- **Answered 2026-11-28, the second set: (a)**, decision 73.

**Q22. How does the author name the repository of `plugin smoke`?** ADR-047 decision 42
has the author name it and leaves the form here. No option edits a line of `00`. Each
edits the sentence of `07:1583` on what smoke needs for `remote`, which gains the name
of the form.
- (a) The flag `--repository <repository>`, required where the manifest lists `remote`,
  whose value is what `plugin push` takes as its argument. The CLI spec row of `plugin
  smoke` in decision 30 gains it.
- (b) The flag `--registry <host>`, which names a registry alone. Smoke forms the path
  of the repository from the plugin id under a fixed prefix. The author names less,
  and smoke then chooses a path in a registry that is the author's, which a registry
  that gives the author one namespace may refuse.
- (c) No flag: the variable `AIOPS_SMOKE_REPOSITORY` of the invocation's environment,
  as `AIOPS_SDK` names a program (decision 51). The CLI spec does not change, and the
  place to which a command pushes is then in no command line and in no help.
- Recommended: (a). The author says exactly where the throwaway artifact lands, with
  the value that `plugin push` already takes, and the help shows it. Blocks: `Smoke` of
  remote code, the help golden of `plugin smoke` and the smoke case of the exit.
- **Answered 2026-11-28, the second set: (a)**, decision 74.

**Q23. What does smoke leave in the repository?** Decision 55 has smoke remove what it
made. ADR-047 decision 42 has it push, and names no removal.
- (a) Smoke leaves what it pushed and says so: it prints the spec by digest and that
  the artifact stays in `<repository>`. The key that signed it is deleted with the
  throwaway home and is in no `trust.yaml` of a site, and `allowUnsigned` covers no
  remote artifact (ADR-020 decision 45), so no site installs it. The README of each
  remote template tells the author to name a repository that is kept for smoke. The
  sentence "What it leaves" of decision 55 gains a dated note.
- (b) Smoke deletes the manifests that it pushed through the registry when it ends,
  and prints a warning where the registry refuses; the exit code does not change. A
  registry need not serve a deletion, which was read in no source for this proposal,
  and the blobs stay until the registry collects them. `aiopsctl` gains a deletion in
  a registry, which no command has today.
- (c) As (b), and smoke exits 1 where the deletion is refused. Smoke then cannot pass
  against a registry that serves no deletion.
- Recommended: (a). It behaves the same against every registry, adds no operation to
  `aiopsctl`, and what stays can be installed by no site. Its cost is said in the
  output: a repository that grows with each run until its owner clears it. Blocks:
  `Smoke` of remote code and the README of the remote templates.
- **Answered 2026-11-28, the second set: (a)**, decision 75.

### Owner answers of 2026-11-28, the second set

The project owner answered a second time on 2026-11-28, after the records and the runs
of that date. This section is named "the second set" to keep it apart from the section
"Owner answers of 2026-11-28", which records the first answers of that date as
decisions 67 to 69. In this set the owner answered questions Q20 to Q23 of the section
"Additions proposed 2026-11-28" and question Q24 of the section "Run of the condition
of decision 67, recorded 2026-11-28", each with (a), which is the recommended option of
each. Decisions 70 and 71 are accepted with these answers. Each decision below names
the question it answers, and decision 77 holds the edits of three decisions that are
not written in place. One point of Q24 (a) is not answered and is question Q25 below.
The owner answered questions Q22 to Q24 of ADR-041 and questions Q19 to Q23 of the S2b
part of ADR-047 in the same set, and each is recorded in its own ADR. No status line of
the S2b part changes (decision 69).

72. **The command that renews the kernel's pair is `plugin renew-kernel`, the fifteenth
    command of `command-plugin`** (Q20 (a)). Decision 70 is accepted with this answer
    and with decision 73, as it is written: the form, the two phases, the lock, the
    output, the refusals, the changes of the definition, the cases of the fake and of
    the suite, the tests and the assumption.
    - The name stands among the commands of P0 in `00:137` and in the cell of
      `00:413`, and the acceptance is the owner's word for both edits.
    - Options (b), `key renew-kernel`, and (c), a group `remote` with a sixth command
      row, are not chosen. Decision 29 and the bundle `aiops-cli` gain no row.
    - `command-plugin` then registers fifteen commands under the cap that ADR-063
      decision 36 estimated for fourteen. The cap stands and stays an estimate, and a
      growth past it needs the owner's word, as "Consequences of the S2b part" says.
      `operations` holds twenty-five methods at the minor of decision 46.
    - The assumption of decision 70 stays an assumption: that `sdk/remotehost` and
      `serve()` read `kernel.pem` when the instance starts and not again while it
      runs. ADR-041 fixes what each SDK reads and when.
    - Decision 70 takes the files of the credentials and the function that makes a
      pair from ADR-041, which is not accepted by this record. Its code does not merge
      before that text is accepted, and it is corrected by a dated note first where
      that text then differs (decision 69).

73. **Where a unit could not be restarted, the new pair is kept, the command goes on
    to the next unit, and it exits 1 after the last** (Q21 (a)). The method returns
    `Renewed` and an error that matches `ErrNotRestarted`.
    - The output names each such unit with its reason and the command to run, in the
      line that decision 70 gives it: `not restarted <id>: <reason>: run "<command>"`.
      The reason is the error of the runtime that did not stop the container, the
      refusal of the service manager (decision 48), or the refusal of the check of
      `Start` that met the unit once it was stopped.
    - Where the container was not stopped, the command to run is the restart of the
      target by the unit's name, `docker restart <unit name>` or `systemctl restart
      <unit name>`, as decision 49 prints a stop: `plugin start` leaves an instance
      that runs, so it would not make that instance read the new certificate. The
      line then also says that the instance trusts the old certificate until that
      restart.
    - Where the container was stopped and not started, the command to run is `aiopsctl
      plugin start <id>`, and the unit stays stopped until then.
    - The lines of the units that were restarted or did not run are printed as well,
      so the output lists every installed remote plugin id. The one line that the
      `cli` row prints for a failed command (decision 10) follows them. Its words name
      the home and that units were not restarted, and they are fixed with the code,
      in a case of `fixtures/commands/`.
    - A restart never undoes the renewal, as decision 70 says: the old key is in no
      file of the home from the release of the lock.
    - Option (b), which kept the snapshot and the lock through the restarts, is not
      chosen, and decision 19 is not edited for it. Option (c), which restarted
      nothing, is not chosen, and ADR-041 decision 43 and `00:413` keep "restarts the
      units it finds running".
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the third
      review round of group 3, S2b report §4 (as) 3). Step 1 of `plugin renew-kernel` ends
      the command, with nothing written, only where the state read of a unit answers that
      the host has no container runtime, or in a process whose toolbox carries no `Unit`.
      Another error of the read of one unit, as a fragment that Compose does not read, is
      kept for that id: the pair is renewed, and that unit is `not-restarted` with the
      error as its reason and the restart of its target as the command, the command going
      on to the next unit and exiting 1 after the last. Not chosen: the whole home left on
      its old pair for one unit whose state does not read.

74. **The author names the repository of `plugin smoke` with the flag `--repository
    <repository>`** (Q22 (a)). It is required where the manifest lists `remote` and is
    not read for a manifest that lists `inproc` alone, and its value is what `plugin
    push` takes as its argument: the host of a registry and the path of a repository,
    with no tag and no digest. Decision 71 is accepted with this answer and with
    decision 75, as it is written: the form, the push after step 1 and the install of
    the spec by digest, the credentials, the gate, the refusals, the field
    `Repository`, the cases and the assumptions.
    - Options (b), a flag `--registry <host>`, and (c), the variable
      `AIOPS_SMOKE_REPOSITORY`, are not chosen.
    - `07:1583`, the row `Smoke` of `07:1537` and plugin record §14 name the flag.
    - The two assumptions of decision 71 stay assumptions, and the smoke case of
      ADR-063 decision 28 proves both on the runtime of the exit.
    - Decision 71 takes the push, the tag of the image and the image reference of a
      unit from the S2b part of ADR-047, which is proposed. Its code waits as the
      code of decision 70 does (decision 69).

75. **Smoke leaves in the repository what it pushed, and says so** (Q23 (a)).
    - On stderr, once the push has returned, smoke prints one line, whether it then
      passes or not:

      ```text
      the artifact of this run stays in <repository>: oci://<repository>@sha256:<digest>
      ```

      The spec is the one by digest that the push answered and that step 2 installs.
      Nothing is added to stdout, which keeps the rows (decisions 11 and 55).
    - What stays is what the push put there: the image manifest with its tag and its
      blobs, the artifact, and the signature of the throwaway key. That key is deleted
      with the throwaway home and is in no `trust.yaml` of a site, and `allowUnsigned`
      covers no remote artifact (ADR-020 decision 45), so no site installs it.
    - On the host smoke still leaves nothing (decision 55).
    - The README of each remote template tells the author to name a repository that
      is kept for smoke. The sentence is written with the templates, in the file
      `README.md` of the row "The rest" of decision 51.
    - Options (b) and (c), a deletion through the registry, are not chosen. `aiopsctl`
      gains no deletion in a registry.

76. **The runner of `plugin verify` is a second container of the run, on the network
    of the unit** (Q24 (a)). It dials the unit name on port 7443, as the kernel
    container does. This is the way of row VC-C of the section "Run of the condition
    of decision 67, recorded 2026-11-28".
    - **What holds of decisions 65 and 67.** `plugin verify` makes a throwaway home,
      renders the unit of the artifact into it with the renderer of install, and makes
      a throwaway key pair for each side as install makes them. `Unit` starts the unit
      on a network of its own, which is the network of ADR-047 decision 32. The
      connection is the mutual TLS of ADR-041 decision 20, with both comparisons of
      its decision 21. The container of the image gets exactly what a unit gives an
      instance.
    - **What changes is the dialler.** The suite binary of ADR-044 decision 31 is the
      kernel side. It is no longer a child of `aiopsctl` on the host for this run: it
      is the first process of a second container, the runner container, which `Suite`
      starts for the step `suites` once `Unit` reports the unit running. The runner
      container starts on the network of the unit and joins no other. It dials `<unit
      name>:7443`, the address that the endpoint table gives a kernel (ADR-047
      decision 29), which the resolver of the runtime answers on that network. No
      process of the host dials, the host holds no address in the network, and no
      port is published.
    - **What the runner container gets.** The user who runs `aiopsctl`, by number; no
      capability; no gain of privilege; a read-only root file system; the network of
      the unit as its one network; and one writable bind, the run directory of ADR-044
      decision 33. It gets no other path of the host: no path of a home, not the
      throwaway home, and no socket of the container runtime. It listens on nothing.
      Its environment holds the variable that names the run directory and nothing of
      the environment of `aiopsctl`. Whether the binary lies in the run directory, as
      in row VC-C, or reaches the container another way follows the answer to
      question Q25.
    - **The run directory** is made by `Suite`, of mode 0700 and owned by the user who
      runs `aiopsctl`. For such a run it holds the report, the copy of `plugin.yaml`
      and the signed manifest, as for a local process, and copies of the throwaway
      kernel pair and of the pin of the instance, of mode 0600. It holds no socket.
      The throwaway home lies outside it, so the runner never sees the key of the
      instance.
    - **The key in a container.** The key of the kernel side is bound into the runner
      container, which Q24 (a) names as open with the image. It is a key made for the
      run, outside every home and deleted with the run, and never the kernel key of a
      site (ADR-020 decision 34). The answer accepts it for a container whose first
      process is the first-party binary. Whether the image of that container is
      first-party as well is part of question Q25.
    - **How the result comes back.** By the exit code of the runner container and by
      the report in the run directory, which `Suite` reads as it reads those of a
      child (ADR-044 decision 33).
    - **The members of the network** are the instance and the runner container.
      `plugin verify` attaches no kernel container. In row VC-C the instance stayed
      without a route out with the runner as a member, and the runner had none
      either.
    - **Removal.** When the command returns, on a pass, a failure, a refusal or an
      interrupt, it removes the runner container, the container of the image, their
      network, the throwaway home and the run directory (decision 54; ADR-020 decision
      34).
    - **In decision 47,** the row of `Suite` says that in `plugin verify` "the subject
      is the container of question Q15". It is read with this decision: the subject
      is the unit that `Unit` started, and the part runs the binary in the runner
      container. The actions of `Unit` and the parts that `Verify` calls do not
      change.
    - **What was run, and what was not.** Row VC-C ran on one engine, Docker Engine
      29.10.1, rootful, with stand-ins: a probe in the place of the suite binary, a
      `docker run` in the place of the rendered fragment, and the image of the
      instance in the place of the image of the runner. Not run: the suite binary as
      the runner, the unit of a rendered fragment, a runtime with SELinux, on which
      the bind of the run directory needs a label, and Podman, for which a rendering
      of ADR-047 decision 32 is found and run before the S2b part of ADR-047 is
      accepted, by the owner's answer of this set to its question Q23. The case of
      `ADR-063:756-758` proves the channel on the runtime of the exit.
    - **Words that change,** each by a dated note of this set: here, decision 65, and
      decisions 54 and 67 where they restate the channel; ADR-044 decisions 33 and 38,
      the case `plugin verify` of its decision 37 and the bullet on `plugin verify` in
      the Consequences of its S2b part; ADR-020 decision 34, with reading 3 of its
      decision 43; and the members of the network in ADR-047 decision 32. ADR-041
      decision 27 gains a row for this runner, which the record of ADR-041 writes, with
      the function that makes the dial (ADR-044 decision 45; ADR-041 decision 60).
    - **Not chosen:** (b), the runner in the network namespace of the instance; (c), a
      relay container; (d), the Unix socket, so ADR-063 decisions 23 and 54 gain no
      note; and (e), a plain internal network, so ADR-047 decisions 32 and 36 are not
      weakened.
    - **What waits.** `Verify` of remote code and its cases (`ADR-063:756-758`) do not
      merge before the answer to question Q25 is recorded, the row of ADR-041 decision
      27 is written and ADR-041 is accepted (decision 69).
    - Note of 2026-11-29, the owner answers of 2026-11-29: the owner answered question
      Q25 with (d) (decision 78). Under "What the runner container gets", the binary
      reaches the container by a bind of its own, read-only, and does not lie in the
      run directory, which stays the one writable bind; "It gets no other path of the
      host" is read as no path but those two binds. Under "The key in a container",
      the image of the runner container is the image of the kernel container of the
      home, the release's or the site's own build, of which only the bound binary
      runs. Under "Removal", that image is not removed. Under "What waits", the answer
      is recorded and the row of ADR-041 decision 27 is written, with a note of this
      set on the image, and `Verify` of remote code also waits for the run of decision
      79.
    - Note of 2026-11-29, after the run of decision 79 (section "Run of decision 79,
      recorded 2026-11-29"): the runner held as this decision gives it on rootful
      Docker, and on the rootless Podman of the site user with the mapping that keeps
      the user and with the label `container_file_t` on its two binds. Under "What was
      run, and what was not", a runtime with SELinux and Podman are now run, with
      stand-ins. Three points of this decision are questions Q26, Q28 and Q29 of that
      section: the user on rootless Podman, the paths of the two binds and their label.
      The decision stands until the answers.
    - Note of 2026-11-30, the owner answers of 2026-11-30 (decisions 80, 82 and 83, the
      owner's answers (a) to questions Q26, Q28 and Q29). Under "What the runner
      container gets": the user who runs `aiopsctl`, by number, stands, and on the
      rootless Podman of the site user the runner container also gets
      `--userns=keep-id`, so that its user is the one that the host sees (decision 80).
      The run directory, the one writable bind, is bound at `/run/aiops`, and the
      directory of the binary read-only at a second fixed path outside `/aiops`
      (decision 82). Where the host has SELinux, `Suite` writes the type
      `container_file_t`, at the level `s0`, on both directories when it makes them and
      before it writes into them (decision 83). The three questions that the note above
      names are answered, and the decision stands with these readings.
    - Note of 2026-12-07, decided under the owner's delegation of 2026-12-05 (G3-D14 and
      G3-D38 of the plan of group 3 of ADR-063 decision 30).
      - **Rootful Podman**, which the answers of 2026-11-29 on the S2b part of ADR-047
        ask this decision to gain (the section after decision 79). No network of
        ADR-047 decision 32 exists there (its decision 68), so the step `suites` is
        `not-run` under `ErrNoRuntime`, with `no container runtime: podman: rootful
        Podman runs no unit of remote code`, nothing is started, and the command exits
        1. Not chosen: a failed step, since a step that cannot run is `not-run`
        (decisions 54 and 81); and a plain internal network, which weakens ADR-047
        decisions 32 and 36.
      - **A runtime that already holds the unit name.** The run reads the name first and
        starts nothing, and that container and that network are left untouched
        (decision 54, its note of this date). "Removal" above removes only what the run
        made.

77. **Decisions 16, 19 and 30 are read with the text below.** "Edits on acceptance of
    the additions" names an edit in each of the three. They lie above lines of this ADR
    that other records cite by number (`ADR-061:934`, `:1014-1016` and `:1407`), and a
    row or a note added there would move those lines. So no line is added there: each
    of the three gains a pointer to this decision on a line that exists, and the text
    that each gains stands here. From 2026-11-28 each is read with it.
    - **Decision 16.** The sketch gains one method, the type table two types and two
      fields, and the method table one row:

      ```go
      RenewKernel(ctx context.Context, r RenewKernelRequest) (Renewed, error) // decision 70
      ```

      | Type | Fields |
      |---|---|
      | `RenewKernelRequest` | `Caller` and `Home` (decision 70) |
      | `Renewed` | `Fingerprint`, of the new certificate; `Units`, one entry per installed remote plugin id, with `ID`, `Outcome` (`restarted`, `not-running` or `not-restarted`, with the reason of the last), `Image` and `Target`; and `Change`, whose `Written` and `Notes` hold what the write phase wrote (decision 70) |
      | `Home`, in `Remote` | The fingerprint of the kernel's certificate, through which the suite reads the renewal (decision 70) |
      | The request of `Smoke` | `Repository`, the value of `--repository`; empty for a manifest that lists `inproc` alone (decision 71). `Smoke` takes `BuildRequest`, which `Build` takes too, and `Build` does not read the field |

      | Method | Command (decision 30) | Writes the home under the lock | Gate entry point (ADR-060 decision 17) | Toolbox parts (decision 21) | Source |
      |---|---|---|---|---|---|
      | `RenewKernel` | `plugin renew-kernel` | Yes, in its write phase alone: `remote/kernel/`, and `kernel.pem` in the directory of every instance | None | `Unit` | ADR-041 decisions 25 and 43; `00:413`; decisions 70, 72 and 73 |

      The error `ErrNotRestarted` joins the errors of the definition: it matches the
      error of a `RenewKernel` that kept the new pair and did not restart a unit that
      ran (decision 73). The row of `Smoke` gains `[--repository <repository>]` in its
      command, no gate entry point and no toolbox part. All of it arrives with the
      minor of decision 46, or the minor after it where that one has merged, with a
      raised suite revision; until that minor merges, `sdk/def/operations/v0` holds
      none of it.
    - **Decision 19.** `RenewKernel` writes the home and holds the lock for its write
      phase alone, as `Start` does: from before the checks that read the home, through
      the snapshot and the renames, to the removal of the snapshot. It restarts the
      units after it has released the lock, since a restart waits for the runtime and
      a holder holds the lock through bounded steps only.
    - **Decision 30.** The row of `command-plugin` gains `plugin renew-kernel`, its
      fifteenth command, which is written in that row. The CLI spec gains one row and
      a form of the row of `plugin smoke`:

      | Command | Synopsis | Source |
      |---|---|---|
      | `plugin renew-kernel` | `plugin renew-kernel` | ADR-041 decision 43; `00:413`; decisions 70 and 72 |
      | `plugin smoke`, from this date | `plugin smoke <dir> --against <release> [--repository <repository>] [--modcache <dir>] [--mirror <prefix>=<site prefix>]... [--builder image\|local]` | Decisions 55, 71 and 74: `--repository` is required where the manifest lists `remote` and is not read for a manifest that lists `inproc` alone |

      The help goldens change with the code that builds each.

**What the answers of the same set on the other parts ask of this part.** None is a
question, and each is due by a dated note here before the code that it governs merges.

- The owner answered question Q23 of the S2b part of ADR-047 with (b), which is not the
  option that the part recommends: units on Podman stay in S2b, and a rendering of
  ADR-047 decision 32 for Podman is found and run before that part is accepted. The
  three refusals of a network of decision 45, the program of decision 47 and the
  runner container of decision 76 follow that rendering where it changes a word.
- The owner answered question Q20 of that part with (a): `aiopsctl` labels the
  directory of an instance at install and at every `plugin start`. Where that step
  stands in the order of decision 45 and in the restart of decision 70, and what a
  command prints for it, follow the record of that answer.
- The owner answered the form of the attempt value of ADR-047 decision 53 with (a), as
  proposed. The dated note of this set at decision 66 says when `plugin enable` writes
  the value.
- No answer of this set on ADR-041 names a line of this ADR. Its row for the runner of
  `plugin verify` is written by its own record.

Note of 2026-11-28, after the run of decision 59 of the S2b part of ADR-047 on Podman.
The run found no rendering of ADR-047 decision 32 that holds as written, and the part
put three questions to the owner, its Q29 to Q31; no line of this part changes before
the answers. What the answers may change here, each by a dated note before the code
that it governs merges:

- With its Q29, the words of the three refusals of a network at decision 45: on Podman
  every network on which the runtime resolves the unit name has a gateway address, and
  no field reports whether the host holds it (ADR-047 rows P3-CHECK and
  P2-NO-RESOLVER), so the refusal `the host holds the address <address> in it` has no
  field to read there, and option (a) adds a refusal of a rootful runtime by name.
- With its Q30, the attach and the line of the wait at decision 45: on Podman 6.1.3 a
  kernel container that started in the no-network mode cannot be attached, and under
  option (a) it starts on a network of its own and is connected with no detach.
- With its Q31, the systemd target of decision 48 and the program of decision 47: the
  unit over Podman names the site user, depends on the user manager and needs
  lingering on for that user, and the line that creates the network for Docker is
  refused by Podman.
- Decision 76 is not touched by the run: the runner container starts on the network
  of the unit and is not attached from the no-network mode. Where it runs on Podman,
  the network that it starts on is the one that the answer to Q29 gives.
- The label of decision 56 of that part was written by a program of the site user and
  holds as worded (its rows P5-LABEL and P5-RESTORECON). Where `plugin start` writes it
  in the order of decision 45 is still due by the dated note that the note of this set
  at decision 45 names, with how a write that is cut off is made safe, by the order of
  the writes, the files first, or by reading the labels back.

**Edits made with this record.**

- This ADR, below the lines that other records cite by number: this section; the
  status of the section "Additions proposed 2026-11-28", which reads accepted; the
  line "Answered 2026-11-28, the second set" under Q20 to Q24; and dated notes of this
  set at the acceptance order of the part, at decisions 45, 46, 54, 55, 58, 65, 66, 67,
  70 and 71, under "What the other records ask of this part", after "Edits made with
  this record, and left" of the run, and under "What the additions ask of the other
  parts" and "Edits on acceptance of the additions".
- This ADR, on lines that exist and with no line added: the pointer to decision 77 at
  the end of decision 16 and in the note of 2026-11-27 of decision 19, and
  `renew-kernel` in the row of `command-plugin` in decision 30. The two status lines
  at the head of this ADR are not edited (decision 69).
- `00:137`: `renew-kernel` among the `plugin` commands of P0. `00:413`: the name of the
  command, in place of "the form of the command is the S2b part of ADR-061".
- `07:1583`, which is line 1588 of the file as this record finds it: the name of the
  flag. With it the lines that restate what smoke needs: the row `Smoke` of
  `07:1537`, now line 1542, and plugin record §14. Each edit is inside its line, and
  no line of `00`, of `07` or of the plugin record moves.
- ADR-044: a dated note at the end of decision 33, one at the end of the case `plugin
  verify` of decision 37, one at the end of decision 38, and one at the end of the
  bullet on `plugin verify` in the Consequences of the S2b part.
- ADR-020: a dated note in decision 34, at the end of the bullet "The fence", and one
  at the end of reading 3 of decision 43.
- ADR-041: a dated note at the end of decision 43, with the name of the command. No
  other line of ADR-041 is edited.
- ADR-047: a dated note in decision 28, after the bullet that begins "This part does
  not close the list of writers", one at the end of decision 30, and one at the end of
  the bullet on the members of the network in decision 32. No other line of ADR-047 is
  edited.

Not edited: the ADR table of `08` §3, where the row of this ADR states the acceptance
of the part, which does not change (decision 69), and lists the subjects of the part
and not its commands. ADR-063: decisions 23 and 54 gain no note (decision 76), and
decision 36 keeps its cap (decision 72). ADR-062. The licence record and the upstream
register: no item is read or first used with this record. An option that the owner
did not choose edits nothing.

Left to later commits, each named:

- the row of ADR-041 decision 27 for the runner of `plugin verify`, its case in ADR-041
  decision 37 and the row of ADR-020 in ADR-041 decision 39, with the record of ADR-041
  for this set; and, asked of that record by decision 70, that an instance reads
  `kernel.pem` at its start and the case of a dialler that holds the old kernel pair;
- the answer to question Q25, and with it the image in ADR-044 decision 38 and in the
  row of ADR-041 decision 27;
- the items "Not fixed yet" of the note of this set at decision 45, each by a dated
  note there before `Start` merges;
- the label of the bind of the run directory on a host with SELinux (decision 76), with
  the record of the owner's answers to questions Q20 and Q21 of the S2b part of
  ADR-047;
- the sentence of the README of each remote template (decision 75), with the
  templates;
- the minors of `operations` and `launch`, the suite cases, the help goldens and the
  words of the error of decision 73, with the code of group 3 of ADR-063 decision 30.

Note of 2026-11-29, the owner answers of 2026-11-29: the second item of the list above
is made by the section "Owner answers of 2026-11-29", with the image in ADR-044
decision 38 and in the row of ADR-041 decision 27, each by a dated note.

Note of 2026-11-30, the owner answers of 2026-11-30: the fourth item of the list above,
the label of the bind of the run directory, is made by decision 83 of the section "Owner
answers of 2026-11-30", for both binds of the runner container.

#### Question for the owner after the second set

The question gives its options, the recommended one, why, and what the answer blocks.
An option that changes a written line names the lines.

**Q25. Which image does the runner container of `plugin verify` run from on an
operator's host?** Decision 76 has the suite binary run as the first process of a
second container of the run. A container is made from an image, and no decision names
one. Row VC-C used the image of the instance as a stand-in, and the limits of that run
say: "Which image a runner or a relay container runs from on the host of an operator
was not determined". What is written:

- The binary is `suites/runtime-remote.test`. A release build compiles it with cgo off
  and the release `aiopsctl` embeds it; an `aiopsctl` built in the repository or by a
  site embeds none (ADR-044 decisions 31, 34 and 44). It compares a pin and builds no
  chain (ADR-041 decision 21), and it reads no path outside its run directory (ADR-044
  decision 33). So it needs of an image no library, no shell and no trust store.
- An operator's host holds `aiopsctl` and the program `docker` with its Compose
  plugin, and no Go toolchain and no Python (ADR-063 decision 27; ADR-047 decision 31).
  At S2b the instance of a unit is reached by a kernel container only (ADR-047
  decision 44), so the runtime of a site that runs a unit holds the image of its
  kernel, which `image.yaml` of the home names by digest (ADR-047 decision 13). After
  the step `image` of `plugin verify` the runtime also holds the plugin's image under
  its pinned digest (decision 54).
- A release has two images of its own, each with no base layer: the server image, and
  the builder image, which holds the Go toolchain and the release `aiopsctl` as its
  entry point and which the release artifact names by digest (ADR-044 decisions 1, 4,
  17 and 18).
- ADR-063 decision 35 lets no image merge unread. ADR-020 decision 34 lets nothing but
  the container that the runner started answer the runner, "since its answer would
  stand as a proof of conformance".

Under every option the runner container gets what decision 76 gives it, and the keys
and the report are in the run directory.

- (a) **The image of the plugin's own unit,** by its pinned digest, with the suite
  binary bound in read-only and run in the place of the entry point of the image. This
  is what row VC-C ran, with its stand-ins. Nothing more is pulled, pinned, shipped or
  read for a licence, and it works on a host that reaches the repository of the
  artifact and nothing else. Its cost: the judge runs on a root file system and under
  an image configuration that the judged party wrote. The configuration of an image
  reaches a container that is made from it: its variables of the environment, its
  volumes, its user, its working directory and, where the runtime runs one, a health
  check, which is a command of the third party run inside the container that holds
  the throwaway kernel key and writes the report. Each has to be shown switched off by
  an argument of the run, on every runtime that qualifies, and a key that a later
  runtime adds is on until it is switched off. None of that was read in a source or
  run for this record. It is one step short of the way that row VC-NOTRUN refused by
  reading, the binary run inside the instance's own container. It changes no written
  line; decision 76 gains the arguments.
- (b) **The builder image of the release,** a pinned first-party image that exists.
  `aiopsctl` reads its digest from the release artifact, as `dist build` and `plugin
  smoke` of in-process code do on the image path (ADR-044 decision 1). It carries its
  licence files, its SBOM and its register entry already (ADR-044 decisions 5 and 17),
  and the `aiopsctl` in it embeds the binary. Its cost: `plugin verify` of remote
  code then needs the release artifact, so it reads `--against` and `--mirror`, which
  decision 54 has not read for an artifact that holds no module; the host pulls an
  image that holds a toolchain in order to run one binary, and an air-gapped site
  mirrors it; and an image that every other use runs with no network is run on the
  network of a unit. It edits decision 54 and the CLI spec row of `plugin verify`, and
  the sentence of ADR-044 decision 34 that `plugin verify` of remote code does not run
  the builder gains a note.
- (c) **A new first-party image for the runner,** with no base layer: the suite binary
  and its licence files, and nothing else. Its file system and its configuration are
  then first-party and hold nothing that the run does not need. Its cost: a third
  image of the release. It needs a definition under `dist/`, the files of ADR-044
  decision 6, an SBOM and a register entry (ADR-060 decisions 34 and 51), and a digest
  that the release artifact names, so `--against` and `--mirror` are read as in (b)
  and an air-gapped site mirrors one more image. Nothing is published outside the
  tests until L14 clears. It edits what (b) edits, and ADR-044 gains the image.
- (d) **The image of the kernel container:** the image that `image.yaml` of the home
  names, which `dist use` verified, with the suite binary bound in read-only and run
  in the place of the server. The runner then dials as the kernel container does, from
  the image that the kernel container has. That image is the release's or the site's
  own build and has no base layer (ADR-044 decision 18). Every site on which S2b lets
  a unit run holds it in its runtime (ADR-047 decision 44), and nothing is added to a
  release, pulled from a second repository or read. Its cost: `plugin verify` of
  remote code needs a home that names an image and a runtime that holds it or can
  pull it. On a host with none, the step `suites` is `not-run` and names what it
  lacks, as it does with no container runtime. The proof of conformance then runs on
  an image of the site, of which only the bound binary runs. A second container of
  the kernel's image is on the host for the length of the run; `plugin start` does not
  take it for the kernel container, which it finds by the bind of `<home>/run`
  (ADR-047 decision 33). Not run: that a runtime runs a bound binary in the place of
  the entry point of an image with no base layer, since the stand-in of row VC-C is an
  image with a base layer. It edits decision 54, where `plugin verify` reads the
  `trust.yaml` of the home and nothing else of it.
- (e) **An image that `aiopsctl` makes on the host for the run,** from the binary that
  it embeds and nothing else, handed to the runtime and removed with the run, as
  ADR-020 decision 34 already has a run remove "the image that it handed to the
  runtime". It is first-party content alone, with nothing pulled, pinned or shipped,
  and it needs no home and no release artifact. Its cost: it rests on behaviour that
  was read in no source and run on no runtime, that a runtime takes a root file system
  of one file as an image and runs it with what decision 76 gives the runner, on
  Docker and on Podman. `plugin verify` then writes into the image store of the
  runtime, where it only pulls today, and a command that is killed leaves an image
  there. It edits decision 47, where the part that hands the image over gains that
  action.
- Recommended: (d), with the one point that was not run for it run before `Verify` is
  written. It keeps the judge off every file and every setting that the judged party
  wrote, which (a) does not, and it adds no image to a release and no reading, which
  (b) and (c) do. It rests on what row VC-C ran but for the entry point, where (e)
  rests on a behaviour that no run shows. It is also the plain reading of the owner's
  answer, a runner that dials as the kernel container does. Its limit is said in the
  output: a host whose home names no image cannot run the step. (c) is the way if
  `plugin verify` of remote code must run on a host with no distribution, at the cost
  of a shipped image; (e) is the same without a shipped image, once it is run. (a) is
  the cheapest and is not recommended, for the reason of ADR-020 decision 34. Blocks:
  `Verify` of remote code and its cases (`ADR-063:756-758`); the image in ADR-044
  decision 38 and in the row of ADR-041 decision 27.
- **Answered 2026-11-29: (d)**, decision 78, with the point that was not run for it run
  before `Verify` is written, decision 79.

### Owner answers of 2026-11-29

The project owner answered question Q25 of the section "Owner answers of 2026-11-28,
the second set" on 2026-11-29 with (d), which is the recommended option. The answers of
that date are named "the owner answers of 2026-11-29". Decision 78 records the answer,
and decision 79 the run that the answer asks for before `Verify` of remote code is
written. In the same set the owner answered questions Q25 to Q27 of ADR-041 and
questions Q24 to Q31 of the S2b part of ADR-047, each with its recommended option, and
each is recorded in its own ADR. The owner also set the cap of `sdk/testkit/expectfail`
at 150 lines, which a dated note of this set records at ADR-063 decision 36. No status
line of the S2b part changes (decision 69).

78. **The runner container of `plugin verify` runs from the image of the kernel
    container, with the suite binary bound in read-only** (Q25 (d)). The image is the
    one that `image.yaml` of the home names by digest, which `dist use` verified and
    from which the kernel container of the home runs (ADR-047 decisions 13 and 15). It
    is a server image of the release or of the site's own build, with no base layer
    (ADR-044 decision 18).
    - **What `plugin verify` reads.** For remote code `Verify` reads `image.yaml` of the
      home, its one field `image`, beside `trust.yaml`, and nothing else of the home,
      and it writes nothing there (decision 54). It gives the reference to `Suite` in
      the request: `SuiteRequest` gains the field `RunnerImage`, empty for `plugin
      check`, in the minor of `launch` that carries the fields of ADR-044 decision 33.
    - **The binary.** The suite binary of ADR-044 decision 31, which the release
      `aiopsctl` embeds, is the first process of the runner container, run in the place
      of the entry point of the image with the arguments of ADR-044 decision 33.
      `Suite` writes it for the run into a directory of its own, made, owned and
      removed as the run directory is, and binds that directory read-only at a fixed
      path. The binary does not lie in the run directory, which stays the one writable
      bind, and the two binds are the only paths of the host that the runner container
      gets. Nothing of the image runs but the bound binary, and the run uses the
      `serves` table and the suites of the release that this `aiopsctl` embeds,
      whatever release the image is of (ADR-020 decision 34).
    - **The pull.** `Suite` starts the runner container from the reference by digest,
      and pulls the image by that digest first where the runtime does not hold it. The
      run does not remove the image: it is the image of the site's kernel container,
      which a site that runs a unit holds (ADR-047 decision 44).
    - **Where the step cannot run.** Where the home holds no `image.yaml`, where its
      field `image` is empty, or where the runtime holds no image of that digest and
      the pull fails, the step `suites` is `not-run`, as it is with no container
      runtime (decision 47); nothing starts, and the command exits 1 (decision 54). The
      reason names what the host lacks, in the form of the text of decision 47: `no
      kernel image: <what>: <error>`, where `<what>` is the path of `image.yaml` or the
      reference whose pull failed and `<error>` the error of the read or of the pull.
      `Suite` reports a failed pull of that image with an error that matches
      `ErrNoImage`, which the same minor adds to `launch` beside `ErrNoRuntime`. The
      words are fixed with the code, in a case of `fixtures/commands/`.
    - **The kernel container is not taken for it.** The runner container holds no bind
      of `<home>/run`, so `plugin start` and `plugin renew-kernel`, which find the
      kernel container of a home by that bind (ADR-047 decision 33), do not take it for
      one while the run lasts.
    - **Why this image.** No file and no setting that the judged party wrote reaches
      the judge: the image of the plugin stays the image of the container under check.
      The throwaway kernel key is bound into a container of the image that runs the
      kernel of the site, and never into one that the third party built (decision 76,
      "The key in a container"). Nothing is added to a release, pulled from a second
      repository or read for a licence, and no image comes under ADR-063 decision 35.
    - **Not chosen:** (a), the image of the plugin's own unit; (b), the builder image of
      the release, so decision 54 still reads neither `--against` nor `--mirror` for an
      artifact that holds no module and ADR-044 decision 34 gains no note; (c), a new
      image of the release, so ADR-044 gains no image; and (e), an image that
      `aiopsctl` makes for the run, so decision 47 gains no action.
    - **Words that change,** each by a dated note of this set: decisions 54, 65, 67 and
      76; ADR-044 decisions 33 and 38; the row of `plugin verify` in ADR-041 decision
      27; and the bullet "The fence" of ADR-020 decision 34. Reading 3 of ADR-020
      decision 43 names no image and is not edited.
    - Note of 2026-11-29: option (d) of Q25 names no field, no error and no reason.
      The field `RunnerImage` of `SuiteRequest`, the error `ErrNoImage` and the form
      of the reason `no kernel image: <what>: <error>` are values that no written line
      gives. This decision proposes them, and the owner has not accepted them: they
      are question Q30 of the section "Question for the owner on the names of decision
      78, 2026-11-29". The rest of this decision stands.
    - Note of 2026-11-30, the owner answers of 2026-11-30 (decisions 81, 82 and 84, the
      owner's answers (a) to questions Q27, Q28 and Q30). Under "The binary", the
      directory of the binary is bound read-only at a fixed path outside `/aiops`, and
      the run directory at `/run/aiops` (decision 82). Under "The pull", `Suite` pulls
      nothing: it starts the runner container by the reference with `--pull=never`
      (decision 81). Under "Where the step cannot run", the step `suites` is `not-run`
      unless `image.yaml` names a reference of a registry and the runtime holds the
      image under it, in the place of "where the runtime holds no image of that digest
      and the pull fails"; `ErrNoImage` matches a reference that is a path or that the
      runtime does not hold, in the place of a failed pull. The step is also `not-run`
      where the binary does not fit the image and where the run did not happen (decision
      81), and how `Suite` reports those two cases is question Q31 of the section "Owner
      answers of 2026-11-30". The field `RunnerImage`, the error `ErrNoImage` and the
      form of the reason are accepted (decision 84), and the note of 2026-11-29 above is
      answered.
    - Note of 2026-11-30, the owner answers of 2026-11-30 on group 1 (decision 85, the
      owner's answer (b) to question Q31). Under "Where the step cannot run", the same
      minor of `launch` adds a second error beside `ErrNoImage`, `ErrNoRun`, for a run
      that did not happen, with the reason `no suite run: exit <status>: <error>`. A
      binary that does not fit the image is reported under `ErrNoImage`, in the form of
      that bullet.

79. **The point of option (d) that was not run is run before `Verify` is written** (Q25
    (d)). That a runtime runs a bound binary in the place of the entry point of an
    image with no base layer was read in no source and run on no runtime: the stand-in
    of row VC-C is an image with a base layer.
    - **The run.** A runner container as decisions 76 and 78 give it, from a server
      image of ADR-044 decision 18 by its digest, with a static binary compiled as
      ADR-044 decision 31 compiles the suite binary, bound read-only and run in the
      place of the entry point, on the network of ADR-047 decision 32 beside a unit. It
      holds when that binary runs as the first process and completes the dial of row
      VC-C, its report lands in the run directory, and the exit code of the container is
      the binary's. It runs on the runtime of the exit (ADR-060 decision 30) and on the
      site user's rootless Podman, on the network that the owner's answer of this set
      to question Q29 of the S2b part of ADR-047 gives a unit there.
    - **The record.** The result is recorded in this ADR by a dated section, as the run
      of the condition of decision 67 is, before `Verify` of remote code is written.
      Where it does not hold, the work stops on that point and the owner is asked again
      (ADR-063 decision 33), and decision 78 stands until the answer.
    - **What waits.** `Verify` of remote code and its cases (`ADR-063:756-758`) wait for
      that record and, by decision 69, for the acceptance of ADR-041. The row of `plugin
      verify` in ADR-041 decision 27 is written (ADR-041 decision 64).
    - Note of 2026-11-29: the run is recorded in the section "Run of decision 79,
      recorded 2026-11-29". The point holds on rootful Docker and on the rootless
      Podman of the site user. Four points come back to the owner as questions Q26 to
      Q29 of that section, and `Verify` of remote code also waits for their answers.
    - Note of 2026-11-30, the owner answers of 2026-11-30: questions Q26 to Q29 of that
      section are answered, each with (a), as decisions 80 to 83. `Verify` of remote
      code waits for the answer to question Q31 of the section "Owner answers of
      2026-11-30".

**What the answers of the same set on the other parts ask of this part.** None is a
question. Each word that an answer changes here changes by a dated note before the code
that it governs merges, as the note of 2026-11-28 after the run of decision 59 of the
S2b part of ADR-047 on Podman has it.

- ADR-047, question Q29 (a): on Podman the network of a unit is the internal network
  that the site user's rootless Podman creates, and rootful Podman is refused by name
  for remote code. The words of the three refusals of a network at decision 45 follow
  it, and on Podman the runner container of decision 76 starts on that network.
  Decision 76 also gains what the step `suites` of `plugin verify` does on rootful
  Podman, where no network of ADR-047 decision 32 exists.
- ADR-047, question Q30 (a): on Podman the kernel container starts on an internal
  network of its own and `plugin start` connects it to the network of each unit with no
  restart; on Docker decision 45 stands. The attach and the wait at decision 45 follow
  it, and whether the wait is needed on Podman is decided by a run before `plugin start`
  merges.
- ADR-047, question Q31 (b): install renders two systemd units for every id, one for
  Docker and one for the site user's rootless Podman, and lingering is a step of root
  on Podman. The systemd target of decision 48 and the program of decision 47 follow it.
- ADR-041, question Q26 (a): the dial of `plugin verify` is the one TLS dial of ADR-041
  decisions 28 and 60. Decision 67 left the package that makes the dial to the revision
  of ADR-041 decision 27 and of ADR-044 decision 38, and the answer settles it there.
  No line of this part changes for it.
- ADR-041, questions Q25 (a) and Q27 (a), and ADR-047, questions Q24 to Q28, name no
  line of this ADR.

**Edits made with this record.**

- This ADR, below the lines that other records cite by number: this section; the line
  "Answered 2026-11-29" under Q25; and dated notes of this set at the acceptance order
  of the part, at decisions 54, 65, 67 and 76, and after the list "Left to later
  commits" of the section "Owner answers of 2026-11-28, the second set". The two status
  lines at the head of this ADR are not edited (decision 69).
- ADR-044: a dated note after the note of the second set at decision 33, and one at the
  end of decision 38.
- ADR-020: a dated note at the end of the bullet "The fence" of decision 34.
- ADR-041: a dated note after the note of 2026-11-28 at decision 27, on the row of
  `plugin verify`. No other line of ADR-041 is edited.
- ADR-063: a dated note in decision 36 and a row of its table, for the cap of
  `sdk/testkit/expectfail`.

Not edited: the ADR table of `08` §3, where the row of this ADR states the acceptance of
the part, which does not change (decision 69). ADR-047: the answer to Q25 names no line
of it. `00`, `07` and the plugin record: no chosen option names a line. The licence
record and the upstream register: no item is read or first used with this record. An
option that the owner did not choose edits nothing.

Left to later commits, each named:

- the record of the run of decision 79, as a dated section of this ADR, before `Verify`
  of remote code is written;
- the field `RunnerImage`, the error `ErrNoImage` and the words of the reason of
  decision 78, with the minor of `launch` and the code of group 3 of ADR-063 decision
  30;
- the dated notes at decisions 45, 47, 48 and 76 that the answers of this set on the
  S2b part of ADR-047 ask for, each before the code that it governs merges.

Note of 2026-11-29, after the run of decision 79: the first item is made by the section
"Run of decision 79, recorded 2026-11-29", which leaves questions Q26 to Q29. The second
also waits for the answer to Q27, which words the condition of the reason of decision
78. The third is still left.

Note of 2026-11-29: the second item also waits for the answer to question Q30 of the
section "Question for the owner on the names of decision 78, 2026-11-29", whether the
field, the error and the form of the reason are accepted as decision 78 proposes them.

Note of 2026-11-30, the owner answers of 2026-11-30: the second item no longer waits for
the answers to Q27 and Q30, which decisions 81 and 84 record. It is still left, with the
error and the words that question Q31 of the section "Owner answers of 2026-11-30" asks
for. The third is still left.

### Run of decision 79, recorded 2026-11-29

Note of 2026-11-29. The run that decision 79 asks for was made on that date, after the
owner answers of 2026-11-29, as two throwaway runs on the tree of commit `62675bd`: one
on the rootful Docker of the local machine, and one in a throwaway virtual machine, on
the rootless Podman of the site user and on the network that decision 68 of the S2b part
of ADR-047 gives a unit there. The runs committed nothing and edited no file of the
repository. Every container, network and image that the run on Docker made was removed
by name, and nothing else of that runtime was touched. The virtual machine was shut down
and removed with its disk, with every container, network, image and file of that run in
it. What is left on the local machine is what the builds of the stand-ins put into the
build cache of Go, and whatever the module cache of Go gained from the stand-in of the
release build, which clears `GOPROXY` as the release test of the repository does. This
section is the dated record that decision 79 asks for. A row "holds" when the run showed
what its second column asks, "fails" when it showed otherwise, and "not run" where
nothing ran; nothing is inferred for what was not run. Rows RD are the run on Docker and
rows PV the run on Podman. The same virtual machine ran two more rows, for the S2b part
of ADR-047, and that part records them.

**The point of option (d) holds on both runtimes, and four points come back to the
owner.** A static binary compiled as ADR-044 decision 31 compiles the suite binary,
bound read-only and run in the place of the entry point of a server image with no base
layer, ran as the first process of the runner container, completed the dial of row VC-C
by the unit name on port 7443, wrote its report into the run directory, and the exit
code of the container was the binary's. It did so on rootful Docker (rows RD-ENTRYPOINT,
RD-TLS and RD-RESULT) and on the rootless Podman of the site user (row PV-R1-RUNNER),
where the image was the server image that the release builder writes, by its digest. The
runner as decisions 76 and 78 word it does not hold everywhere as worded, and the words
leave points open:

- On the rootless Podman of the site user, the user of decision 76 given by number alone
  makes the runner a subordinate id of the host, which cannot run the bound binary; it
  runs with the mapping that keeps the user (row PV-R1-USER). The text of the run on
  Docker gave the runner the user 65532, under which the run directory of decision 76
  cannot be read (row RD-USER-65532). Question Q26.
- "Where the step cannot run" of decision 78 does not cover a reference to an image
  layout, an image held under another name, or the image that a load of the layout names
  `latest`, and a binary that does not fit the image, or a runner that the runtime
  cannot create, shows only as an exit code with no report (rows RD-IMAGE, RD-PRE-IMAGE,
  RD-PRE-ARCH, RD-CGO and RD-RESULT). Question Q27.
- In the image of the kernel container `/aiops` is a file, so no bind of the runner can
  lie under `/aiops`, and no text fixes the paths of the two binds (row RD-ENTRYPOINT).
  Question Q28.
- Under SELinux both binds need the type `container_file_t`, and without it the binary
  dies with no message under the shipped policy (row PV-R1-LABEL). Question Q29.

By decision 79 the work stops on those points and the owner is asked again (ADR-063
decision 33). Decision 78 stands until the answers, and `Verify` of remote code is not
written before them.

#### Versions and stand-ins

- **The run on Docker.** Go `go1.26.8` on linux/amd64 with `GOTOOLCHAIN=local` and
  `GOPROXY=off`, from the module cache alone. The stand-in module pins
  `google.golang.org/grpc` v1.82.1 and `google.golang.org/protobuf` v1.36.11 with the
  lines of `go.sum` of the repository, and `go mod verify` passed. Docker Engine and
  client 29.10.1 with containerd v2.4.2 and its image store (the snapshotter
  `io.containerd.snapshotter.v1`) and runc 1.5.3: rootful, with no remapped user
  namespace, the firewall backend `iptables`, the userland proxy on, AppArmor and the
  built-in seccomp profile. Ubuntu 26.04.1 with glibc 2.43 on Linux 7.0.0-44, and ext4
  with POSIX ACLs. The invoking user is `1000:1000`.
- **The run on Podman.** The machine of the run of decision 59 of the S2b part of
  ADR-047, built again the same way from the same image (row PV-MACHINE): Fedora Cloud
  Base 45 under QEMU 10.2.1 with KVM, user-mode networking with one SSH port forwarded
  on the loopback address, a cloud-init seed and no libvirt. In the machine: kernel
  7.2.11-300.fc45; systemd 262-3; SELinux enforcing with the policy `targeted`,
  `selinux-policy-targeted` 45.23-1 and `container-selinux` 2.251.0-1; Podman 6.1.3,
  netavark 2.1.0, aardvark-dns 2.1.0, crun 1.29.1, conmon 2.2.1 and pasta
  0^20260728.gf8df3f1-2. The site user is unprivileged; its Podman reports rootless
  true, the network backend netavark and the network command pasta; and root turned
  lingering on for it.
- **The suite binary** is a stand-in: `62675bd` holds no `suites/runtime-remote.test`,
  no `internal/remotesuite` and no `sdk/remote`. It is a test binary built as
  `compileSuites` builds a suite binary (`internal/builder/suites.go:167`, `go test -c
  -trimpath -tags=grpcnotrace`), under the `CGO_ENABLED=0` of the builder
  (`internal/builder/build.go:290`). It reads `AIOPS_REMOTE_RUN` and files of fixed
  names in the run directory; dials `<unit>:7443` with `NewClient` of grpc-go and the
  passthrough resolver, with TLS 1.3 as its lowest version, no chain, and a
  `VerifyConnection` that accepts only a presented certificate equal to the pin with the
  URI name `aiops://plugin/<id>`; makes one unary call named `Hello`; writes
  `report.json`; and exits 0 only on `OK`. Its test `TestEgress` dials and looks up what
  a file of the run directory lists. Its TLS settings are its own implementation of
  ADR-041 decision 21.
- **The image of the kernel container.** On Docker, a stand-in written with the calls of
  `pushImage` (`internal/builder/image.go:236`) in the shape that `layout` gives the
  server image (`internal/builder/gen.go:173`): one layer that holds `/aiops` alone, the
  kernel binary `cmd/aiops` built as `internal/builder/build.go:853` builds it, on no
  base layer, linux/amd64, the configuration `{Entrypoint: [/aiops]}`, entries owned by
  root and dated at the epoch, tagged `latest` in an OCI layout, loaded with `docker
  load` and tagged by hand (row RD-IMAGE). On Podman, the server image that the release
  builder writes, made by `builder.Serve`, `modsrc.Fill` and `builder.Build` in two
  phases as `TestReleaseAndBuilderImage` makes it, with a throwaway key and a
  placeholder bundle, copied out by its tag `latest` and loaded with `podman load` (row
  PV-IMAGE). In both runs `image.yaml` of the throwaway home was written by hand in the
  form that `dist use` writes, `image: <name>@<manifest digest>`
  (`plugins/operations/internal/operations/oci.go:469`), and `dist use` was not run.
- **The instance** is the stand-in of row VC-C: `serve_tls.py` on `grpcio` 1.85.4,
  `protobuf` 7.36.2 and `typing-extensions` 4.16.0, installed with `pip
  --require-hashes` against the three SHA-256 values that ADR-063 records, in the image
  `python@sha256:191083cdf6c7bda8c76158983163ead5d5cf7b77cf3033e805bb0f5296f51b4b` with
  a second read-only bind `/app` on Docker, and in an image built from it in the machine
  on Podman. The throwaway home holds the pairs of ADR-041 decision 20 in the layout of
  its decision 23, with the modes of decision 43 of the S2b part of ADR-047, and a
  second pair of the kernel's form that the instance does not trust.
- **The unit.** On Docker, the network of ADR-047 decision 32, `docker network create
  --internal --ipv6=false -o com.docker.network.bridge.gateway_mode_ipv4=isolated -o
  com.docker.network.bridge.gateway_mode_ipv6=isolated <unit>`, and the unit in the
  flags of row 4 of ADR-047 decision 39 with `python -I /app/serve_tls.py`. On Podman,
  the network of ADR-047 decision 68, `podman network create --internal <unit>` as the
  site user, the same flags with `podman`, and the directory of the instance labelled
  with `chcon -R -t container_file_t -l s0`.
- **The runner,** `<runner>`. On Docker: `docker run --name <runner> --pull=never
  --network <unit> --user 1000:1000 --cap-drop ALL --security-opt no-new-privileges
  --read-only --mount type=bind,src=<binary>,dst=/suite/runtime-remote.test,readonly
  --mount type=bind,src=<run directory>,dst=/run/aiops -e AIOPS_REMOTE_RUN=/run/aiops
  --entrypoint /suite/runtime-remote.test <kernel image>@sha256:<digest> -test.count=1
  -test.v -test.run '^TestSuites$'`. On Podman: `podman run --name <runner> --network
  <unit> --userns=keep-id --user <uid>:<gid> --cap-drop ALL --security-opt
  no-new-privileges --read-only --read-only-tmpfs=false --unsetenv-all -e
  AIOPS_REMOTE_RUN=/run/aiops --mount type=bind,src=<run directory>,dst=/run/aiops
  --mount type=bind,src=<suite
  directory>/runtime-remote.test,dst=/aiops-suite/runtime-remote.test,readonly
  --entrypoint /aiops-suite/runtime-remote.test <the reference of image.yaml>
  -test.count=1 -test.run '^TestSuites$' -test.v`.
- **The run directory** is of mode 0700, owned by the invoking user or by the site user,
  and holds copies of the throwaway kernel pair and of the pin, the id and the address
  `<unit>:7443`, each of mode 0600, and the report. On Podman the binary, of mode 0500,
  lies in a suite directory of its own, and both directories carry `container_file_t` at
  the level `s0`. Both runs bound the file of the binary, where decision 78 binds its
  directory; either is one read-only bind of a path of the host.
- **Targets outside.** One public address on port 443: the local network of the run on
  Docker refuses port 443 on two well-known public resolver addresses even from the
  host, so one address of a public name served. Listeners of the host on every address:
  on port 18443 on Docker; root's on 8099 and the site user's on 8098 on Podman. One
  public name.

#### The rows on Docker

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| RD-BUILD | How the repository builds the suite binary and the kernel binary, and whether each is static as built | As above; `file` and `ldd` of Ubuntu 26.04.1 | In the stand-in module: `CGO_ENABLED=0 GOFLAGS=-mod=readonly go test -c -trimpath -tags=grpcnotrace -o <binary> ./runner`. In the tree at `62675bd`: `GOENV=off GOPROXY=off GOFLAGS='-mod=readonly -tags=grpcnotrace' CGO_ENABLED=0 go build -trimpath -o <kernel binary> ./cmd/aiops`. For each binary: `file`, `ldd`, `probe elf`, a reading with `debug/elf` of the machine, `PT_INTERP` and `DT_NEEDED`, and `go version -m` | holds | Both binaries: `ELF 64-bit LSB executable, x86-64, version 1 (SYSV), statically linked`; `ldd`: `not a dynamic executable`; the machine `EM_X86_64`, the type `ET_EXEC`, no `PT_INTERP` and no `DT_NEEDED`. The build information of the stand-in names `-tags=grpcnotrace` and `CGO_ENABLED=0`; that of the kernel binary also `-trimpath=true`, `GOARCH=amd64`, the revision `62675bd` and `vcs.modified=false`. The build of `cmd/aiops` took 8.7 s with an empty build cache |
| RD-IMAGE | Which image `image.yaml` of a home names, and the image of the kernel container as the release defines it | oras-go v2.7.0 and image-spec v1.1.1 at the pins of the repository; Docker as above | Read: `dist use` writes `image: <name>@<manifest digest>`, where `<name>` is the reference that `dist use` was given, a reference of a registry or the path of an OCI layout (`oci.go:469`; `layout_test.go:71` of the same package); the S2a exit reads a layout path there, pushes the layout to its registry and runs `<registry>/site/aiops@<digest>` (`test/authoring/exit_test.go:1048-1066`); the release writes the server image as above, and no file under `dist/` defines it, since `dist/builder/image.yaml` defines the builder image. Run: `probe oci` with the calls of `pushImage`; `tar -cf <archive>` of the layout; `docker load -i <archive>`; `docker image inspect sha256:<digest>`; `docker tag sha256:<digest> <kernel image>:loaded`; `docker image inspect <kernel image>@sha256:<digest> --format '{{.Id}} {{.Os}}/{{.Architecture}} {{json .Config}} {{len .RootFS.Layers}}'` | holds | The index of the layout annotates the manifest with `org.opencontainers.image.ref.name=latest`. `docker load` printed `Loaded image: latest:latest`, but the runtime held the image under the bare name `latest`: `docker images` did not list it, `docker image inspect latest:latest` answered `No such image`, and it could be addressed only by its id, which on this image store equals the manifest digest. After the tag, `RepoDigests` held `<kernel image>@sha256:<digest>`; the configuration was `{"Entrypoint":["/aiops"]}`, with no user, variable, working directory, volume or health check; one layer; the platform linux/amd64. `dist use` was not run: it needs a signed distribution |
| RD-ENTRYPOINT | The point of option (d) that no earlier run covered: a runtime runs a bound binary in the place of the entry point of an image with no base layer, with the flags of decision 76 | As RD-IMAGE | First: `<runner>` with the binary bound at `/aiops/bin/runtime-remote.test`, the run directory at `/aiops/run`, `AIOPS_REMOTE_RUN=/aiops/run` and `--entrypoint /aiops/bin/runtime-remote.test`. Second: `<runner>` as listed above. Then `docker create` of the same and `docker inspect` of `Config` and `HostConfig` | holds | First: `docker run` exited 125, and runc reported `error mounting "<run directory>" to rootfs at "/aiops/run": ... openat2 /aiops/run: not a directory`, because `/aiops` is the kernel binary, a file, in that image. No bind of the runner can lie under `/aiops`, the prefix of the instance's bind `/aiops/identity` in the image of the plugin. Second: the static binary ran as the first process (`=== RUN TestSuites`), 0.24 s from start to end. `docker inspect`: `User=1000:1000`, an empty working directory, `Env=[AIOPS_REMOTE_RUN=/run/aiops]`, no health check, no volume, `ReadonlyRootfs=true`, `CapDrop=[ALL]`, `SecurityOpt=[no-new-privileges]`, the network of the unit, no port binding, and two binds: the binary read-only and the run directory read-write. Inside, the binary saw `PATH` and `HOME=/`, the defaults of the runtime, `HOSTNAME` and `AIOPS_REMOTE_RUN`, and nothing of the environment of the invoking process. A write to `/` failed with `read-only file system` |
| RD-USER-65532 | The runner as the user `65532:65532`, as the text of this run worded it, with the run directory of decision 76: mode 0700, owned by the invoking user, with copies of the kernel pair and the pin of mode 0600 | As RD-ENTRYPOINT; `setfacl` run as the invoking user, with no root | `<runner>` with `--user 65532:65532`. Then `setfacl -m u:65532:rwx <run directory>`, `setfacl -m u:65532:rx` on its directory of the kernel pair, `setfacl -m u:65532:r` on the four files and `setfacl -m d:u:1000:rw <run directory>`; the same run; `stat` and `getfacl` of `report.json`; `cat` and `rm` of it as the invoking user | fails | With the run directory as decision 76 has it: `read address: open /run/aiops/address: permission denied`, `write report.json: ... permission denied`, no report and exit 1, the exit code of a failed suite. With the ACL entries the handshake held (`OK`, TLS 1.3, the pin equal) and the run exited 0, but `report.json` was created of mode 0600 and owned by `65532:65532`, and the default entry for the invoking user had the effective mask `---`: the invoking user got `Permission denied` on reading it and could only delete it. Under 65532 the result cannot come back through the report unless its mode is widened. Decision 76 names the invoking user by number, and that form holds (RD-TLS) |
| RD-TLS | The handshake from the runner container: it dials the unit name on port 7443 with mutual TLS, and both sides compare the pin (ADR-041 decisions 20 and 21), on the network of ADR-047 decision 32 | As RD-ENTRYPOINT; the instance and its pairs as listed above, for the id `acme/echo` | The network and the unit as listed above, with `-e AIOPS_REMOTE_LISTEN=0.0.0.0:7443 -e AIOPS_REMOTE_CREDENTIALS=/aiops/identity`. The run directory holds `kernel/key.pem`, `kernel/cert.pem`, `pin.pem`, `id` and `address`, each of mode 0600. Then `<runner>`; `docker inspect -f '{{.State.ExitCode}}' <runner>`; `docker logs <unit>` | holds | `serve()` started as the user and the group 65532. The runner: `--- PASS: TestSuites`, `docker run` exited 0 and `State.ExitCode` was 0. The report: `OK`, TLS 1.3 with `TLS_AES_128_GCM_SHA256`, the presented fingerprint equal to the pin, the URI name `aiops://plugin/acme/echo`, the unit name resolved at once by the resolver of the runtime. The instance logged `accepted dialler aiops-kernel <fingerprint>`, the SHA-256 of the DER of the throwaway kernel certificate. `grpcio` also logged `No match found for server name: <unit>`: the dialler sends the unit name as the server name, and the certificate of the instance names no host. The handshake was not affected |
| RD-PIN | Both comparisons refuse, so the `OK` of RD-TLS means that both sides compared their pin | As RD-TLS | `<runner>` three times: with `pin.pem` replaced by the certificate of another pair; with the right pin and `id` set to `acme/other`; with the directory of the kernel pair holding another self-signed pair of the kernel's form and the right pin. `docker logs <unit>` after each | holds | A wrong pin: exit 1, `transport: authentication handshake failed: presented certificate is not the pin`, and the report has the pin unequal, with both fingerprints. Another id: exit 1, `URI name is not aiops://plugin/acme/other`. For both, the instance logged `SSLV3_ALERT_BAD_CERTIFICATE` from the abort of the client. Another pair of the kernel's form as the dialler: exit 1, `error reading server preface: EOF`; `grpcio` logged `CERTIFICATE_VERIFY_FAILED: unable to get local issuer certificate`, and no `Hello` reached the handler. This repeats VC-PIN |
| RD-CTL | Control: the same runner on a bridge network that is not internal, so that a dial that fails in RD-FENCE is the network's doing and not the stand-in's or the host firewall's | As RD-TLS; on the host `probe listen -addr :18443`, which binds every address | `docker network create <control network>`; `<runner>` on it with `--rm` and `-test.run '^TestEgress$'`, whose list holds the public address on 443, the address of the host on its local network, the address of the default bridge and the gateway of the control network, each on 18443, and the lookup of a public name | holds | The four dials connected and the public name resolved. The listener of the host logged three accepted connections |
| RD-FENCE | No route out from the runner or from the instance with both on the network of the unit, and what the host holds in that network | As RD-TLS | `docker network inspect <unit>`; `ip -o addr show <bridge of the network>`; `<runner>` with `-d` and `-test.run '^TestEgress$'`, whose list holds the public address on 443, the address of the host on its local network, the address of the default bridge, the address of the instance and an unused address of the subnet on 18443, `<unit>:7443` and a public name, with two more dials to unused addresses that keep it running. While it runs: `docker exec <unit> python -I /app/egress.py` with the same public, host and bridge targets, the address of the runner on 7443, and lookups of the name of the runner and of a public name. Then `docker network inspect` again after the runner is removed, and `ip route get <address of the runner>` on the host | holds | The network: `Internal=true`, `EnableIPv6=false`, both gateway-mode options `isolated`, a subnet and no gateway. The bridge of the host held an IPv6 link-local address alone, and the host routed the address of the runner through its default route on its outward interface. The instance took the first address of the subnet, since no gateway is reserved. From the runner: the public address, the address of the host on its local network and the address of the default bridge failed with `network is unreachable`; the address of the instance on 18443 got `connection refused`; the unused address timed out or got `no route to host`; `<unit>:7443` connected; the public name got `server misbehaving` from the resolver of the runtime. From the instance: the same three failed with `[Errno 101] Network is unreachable`; the address of the runner on 7443 got `Connection refused`, since the runner listens on nothing; the name of the runner resolved, as a member's does; the public name got `Temporary failure in name resolution`. The listener of the host logged no connection. The members were the instance and the runner while it ran, and the instance alone after |
| RD-RESULT | The result comes back by the exit code of the runner container and by a file in the run directory, and what each exit code means | As RD-TLS | `stat` of `<run directory>/report.json` as the invoking user; the exit code of `docker run` and `docker inspect -f '{{.State.ExitCode}} {{json .State.Error}}'` for each run of this section | holds | `report.json` was of mode 0600, owned by `1000:1000`, and read on the host. It carries the outcome, the TLS version, the cipher, both fingerprints, the URI name, the user and the group, the environment and the probe of a write to `/`. Exit codes seen: 0 with a pass and a report; 1 with a failed handshake and a report; 1 with no report when the run directory could not be read (RD-USER-65532); 125 with `State.Error` set when the runtime could not create the container (RD-ENTRYPOINT); 255 with no report when the binary could not be executed (RD-CGO, RD-PRE-ARCH). An exit code is no verdict without the report: a missing report, or an exit code of 125 or above, comes from a run that did not happen and not from a failed obligation |
| RD-CGO | The same stand-in built with cgo on, run as the runner in the image with no base layer; expected to fail | As RD-BUILD, with gcc 15.2.0 and glibc 2.43 | `CGO_ENABLED=1 go test -c -trimpath -tags=grpcnotrace -o <cgo binary> ./runner`; `file`, `ldd` and `probe elf`; `<runner>` with that binary bound at `/suite/runtime-remote.test` | fails | As expected. `file`: `dynamically linked`, with the loader of glibc as its interpreter; `ldd` lists the vDSO, `libc.so.6` and the loader; `PT_INTERP` names the loader and `DT_NEEDED` holds `libc.so.6`. In the container: `exec /suite/runtime-remote.test: no such file or directory`, exit 255, `State.ExitCode` 255, no report |
| RD-PRE-IMAGE | What `plugin verify` would check before it starts the runner: that the image that `image.yaml` names is held, read in each way that a runtime answers | As RD-IMAGE, on the containerd image store | `docker image inspect --format '{{.Id}} {{.Os}}/{{.Architecture}}'` with: (a) the reference of `image.yaml`, `<kernel image>@sha256:<digest>`; (b) `<other name>@sha256:<digest>`, the same digest under a name that is not held; (b') `sha256:<digest>` alone; (c) `<layout path>@sha256:<digest>`, a layout path as `dist use` of a local layout writes it; (d) `<kernel image>@sha256:<absent digest>`; (e) `latest`. `docker run --rm --pull=never --network none` for (b) and (d). `<runner>` with the image given as `sha256:<digest>` | holds | (a) found, the id equal to the digest, linux/amd64. (b) `No such image`, although the runtime held an image whose id is that digest. (b') found. (c) The runtime read the path as a repository name and answered `No such image`; without `--pull=never` it would try to pull that name from the default registry, which was not run, so that the path never left the host. (d) `No such image`. (e) `No such image: latest:latest`. `--pull=never` refused (b) and (d) with `No such image` and pulled nothing. The runner by the image id: exit 0, `OK`, with `Config.Image=sha256:<digest>`. A check that reads `image.yaml` can tell each case apart: a name that is a path, a held `<name>@<digest>`, and, on the containerd image store alone, an image whose id is the digest |
| RD-PRE-ARCH | What `plugin verify` would check before it starts the runner: that the architecture and the linking of the binary fit the image | As RD-BUILD; the host has no binfmt handler of qemu | `CGO_ENABLED=0 GOARCH=arm64 go test -c -trimpath -tags=grpcnotrace -o <arm64 binary> ./runner`; `probe elf`; `docker image inspect --format '{{.Os}}/{{.Architecture}}' <kernel image>@sha256:<digest>`; `<runner>` with the arm64 binary | holds | The image is linux/amd64, since `pushImage` writes amd64 always. The amd64 binary is `EM_X86_64` with no `PT_INTERP`, and the arm64 binary `EM_AARCH64` and static. In the container the arm64 binary gave `exec /suite/runtime-remote.test: exec format error`, exit 255 and no report. Both mismatches, the architecture here and the loader of RD-CGO, show only as exit 255 with no report. Both can be read from the header of the binary with `debug/elf` before the runner starts: its machine against the platform of the image, and no `PT_INTERP` |

#### The rows on Podman

| Row | What was run | Versions | Command | Result | Observed |
|---|---|---|---|---|---|
| PV-MACHINE | The throwaway machine, built as the run of decision 59 of the S2b part of ADR-047 built it | As above | `curl` of the checksum file of Fedora Cloud 45-1.4, of the release key and of the image `Fedora-Cloud-Base-Generic-45-1.4.x86_64.qcow2`; `gpg --verify` of the checksum file; `sha256sum` of the image; `qemu-img create -f qcow2 -F qcow2 -b <base image> <disk> 40G`; `xorriso -as mkisofs -output <seed> -volid cidata -joliet -rock user-data meta-data`, with an administrator with `sudo`, the site user with no `sudo` and another user, and no password login; `qemu-system-x86_64 -enable-kvm -cpu host -smp 6 -m 8192` with the disk, the seed, user-mode networking with one SSH port forwarded on the loopback address, and no display; `sudo loginctl enable-linger <site user>`; `podman info` as the site user | holds | `gpg`: a good signature of Fedora 45, the primary key `4F50A6114CD5C6976A7F1179655A4B02F577861E`. The SHA-256 of the image, `50bdc5e70f6a24f540932d15411c1c6ae9fcfa40fb990d876d83c5cc823b2ad0`, equals the value of the checksum file. It is the image and the set of package versions of the run of decision 59. `getenforce`: `Enforcing`. The site user is unprivileged, and its Podman reports rootless true, the network backend netavark and the network command pasta |
| PV-IMAGE | The image of the kernel container that `image.yaml` names: the server image as the release builds it, copied into the machine | The tree of `62675bd` in a scratch copy; Go `go1.26.8` under the environment of the builder (`CGO_ENABLED=0`, `-trimpath`, `-tags=grpcnotrace`); rootless Podman 6.1.3 | `git archive 62675bd \| tar -x` into a scratch tree. A throwaway test in that copy runs `builder.Serve`, `modsrc.Fill` and `builder.Build` in two phases, as `TestReleaseAndBuilderImage` does, the second with a throwaway P-256 public key, a placeholder bundle of the media type `application/vnd.dev.sigstore.bundle.v0.3+json` and `dist/builder/image.yaml`, and copies the tag `latest` of the release layout into a layout of its own with `oras.Copy`: `go test -count=1 -v -run '^TestZZKernelImage$' ./cmd/aiopsctl` with `GOFLAGS='-mod=readonly -tags=grpcnotrace'`. `tar -cf <archive> oci-layout index.json blobs`. In the machine: `podman load -i <archive>`; `podman tag <image id> <kernel image>:release`; `podman image inspect <kernel image>@sha256:6f0928bc...` | holds | Both phases passed in 165 s, the first alone in 68 s. The manifest is `sha256:6f0928bc62460a70b14e160af5d855585014bfa4fec7a876b2bd7a5c1e627855`, with one uncompressed layer of 32.7 MB of the media type `application/vnd.oci.image.layer.v1.tar`. The layer holds `/aiops` (31.7 MB), `/NOTICE`, `/aiops.spdx.json` and `THIRD_PARTY_LICENSES/`: 280 entries, no `/etc`, `/run` or `/dev`, no directory for temporary files and no shell. The configuration holds the entry point alone, with no user, variable, working directory, volume or health check. `podman load` kept the manifest digest, the digest that `dist use` verifies, and named the image `localhost/latest:latest` from the name of the reference that the copy wrote. A reference `<name>@<digest>` resolved only once the image carried that name: after the tag, `<kernel image>@sha256:6f0928bc...` resolved |
| PV-R1-RUNNER | Row 1: the runner of decision 78 on the network of decision 68 of the S2b part of ADR-047. It runs from the image that `image.yaml` names, with the stand-in suite binary bound read-only as its entry point, dials the unit name on port 7443 over mutual TLS, and gives its result back by exit code and by file. This is the one point of option (d) that was not run | As PV-MACHINE and PV-IMAGE. The stand-in suite binary as RD-BUILD, static. The instance image built in the machine from the Python image by digest, CPython 3.12.16 with glibc 2.41. The throwaway home of a stand-in `gen`, as listed above | As the site user: `gen <throwaway home> <id>`; `chcon -R -t container_file_t -l s0 <throwaway home>/remote/instances/<id>`; `podman network create --internal <unit>`; `podman run -d --name <unit> --network <unit> --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges --mount type=bind,src=<throwaway home>/remote/instances/<id>,dst=/aiops/identity,readonly -e AIOPS_REMOTE_LISTEN=0.0.0.0:7443 -e AIOPS_REMOTE_CREDENTIALS=/aiops/identity <instance image by digest>`. The run directory, made with `mktemp -d` and of mode 0700, holds `kernel-key.pem`, `kernel-cert.pem`, `pin.pem`, `id` and `target` (`<unit>:7443`), each of mode 0600; the suite directory, made with `mktemp -d`, holds `runtime-remote.test` of mode 0500; `chcon -R -t container_file_t -l s0` of both. `<runner>` as listed above. Then the exit code of `podman run`; `podman inspect <runner>` (`State.ExitCode`, `Config.Env`, `Mounts`, `NetworkSettings.Networks`, `EffectiveCaps`, `HostConfig.SecurityOpt`, `ReadonlyRootfs`, `Healthcheck`); `stat -c '%a %U:%G %C' <run directory>/report.json`; `podman logs <unit>` | holds | `podman run` exited 0 and `State.ExitCode` was 0, 0.52 s from start to return. The report in the run directory: mode 0600, owned by the site user, with the label `system_u:object_r:container_file_t:s0`, written in the container; `OK`, TLS 1.3 with `TLS_AES_128_GCM_SHA256`, the presented certificate equal to the pin, the URI name `aiops://plugin/<id>`. `serve()` logged `accepted dialler <fingerprint>`, equal to the kernel fingerprint of the report. The unit name resolved through the resolver of the runtime at the first try. `podman inspect`: `ImageName` the kernel image by digest and `ImageDigest` `sha256:6f0928bc...`; the user `<uid>:<gid>`; `Mounts` the run directory read-write and the binary read-only; one network, the unit's; `EffectiveCaps` empty; `no-new-privileges`; `ReadonlyRootfs` true; no health check; the working directory `/`; no volume. The runtime made the mount points `/run/aiops` and `/aiops-suite/runtime-remote.test` in a root that has no `/run`, with `--read-only-tmpfs=false`, and provided `/etc/hosts` and `/etc/resolv.conf`, with `search dns.podman .` and the gateway address as the resolver. A write to `/` failed with `read-only file system`. A bound static binary runs in the place of `/aiops` in an image with no base layer on rootless Podman 6.1.3 with crun 1.29.1 |
| PV-R1-PIN | Row 1, the refusals: a wrong pin, and a dialler that holds another pair of the kernel's form | As PV-R1-RUNNER | `<runner>` with `pin.pem` taken from the other pair; then with `kernel-key.pem` and `kernel-cert.pem` taken from the other pair and the right pin; `podman logs <unit>` | holds | A wrong pin: exit 1 after 6.0 s, and the report and the output of the test say `transport: authentication handshake failed: presented certificate is not the pin (saw <fingerprint>)`. The gRPC code is `DeadlineExceeded` and not the `Unavailable` of VC-PIN, because the stand-in waits for the channel to be ready. The other pair: exit 1, `error reading server preface: EOF`, and `grpcio` logged `CERTIFICATE_VERIFY_FAILED: unable to get local issuer certificate`. No `Hello` reached the handler in either case: `serve()` logged `accepted` only for the three good runs. On every handshake `grpcio` logs `No match found for server name: <unit>`, as in RD-TLS, and the good handshakes completed |
| PV-R1-FENCE | Row 1, no route out: the members of the network while the runner runs, and dials from the runner and from the instance | As PV-R1-RUNNER; root's listener on port 8099 and the site user's on 8098, each on every address of the machine | `<runner>` with `-test.run '^TestEgress$'`. After 6 s the stand-in dials and looks up what the run directory lists: the public address on 443; the address of the machine on 8099 and 8098; the gateway address on 8099, 8098 and 53; `<unit>:7443`; the address that pasta maps to the host on 8099; and lookups of a public name, of `<unit>` and of `host.containers.internal`. It also reads `/etc/resolv.conf` and `/etc/hosts` and tries a write to `/`. While it runs: `podman network inspect <unit>`; `podman exec <unit> python -I /app/egress.py` with the same dials, the address of the runner on 7443, a lookup of its name and `host.containers.internal:8099` | holds | The members while the runner ran were the runner and the instance, and nothing else. From the runner: the public address, both listeners on the address of the machine and the address that pasta maps to the host failed with `network is unreachable`; the gateway address refused on 8099 and 8098 and connected on 53, the resolver of the runtime; `<unit>:7443` connected. The public name got `no such host` from the resolver on the gateway, and the unit name resolved; `host.containers.internal` resolved from `/etc/hosts` to the address that pasta maps, which is unreachable. From the instance with the runner as a member: the same three dials were unreachable and the gateway refused on 8098 and 8099; the address of the runner refused on 7443, where nothing listens, and its name resolved, as a member's does; the public name did not resolve, and `host.containers.internal:8099` was unreachable. No interface of the machine holds an address of the network of the unit |
| PV-R1-USER | Row 1: the runner as "the user who runs `aiopsctl`, by number" (decision 76), given as `--user <uid>:<gid>` alone on rootless Podman, against `--userns=keep-id` | As PV-R1-RUNNER | `<runner>` with `--user <uid>:<gid>` and no `--userns=keep-id` | fails | crun: `exec container process '/aiops-suite/runtime-remote.test': Permission denied`, and `podman run` exited 1. Without the mapping that keeps the user, the uid inside the container is a subordinate id of the host, which cannot run a binary of the site user of mode 0500 or open a run directory of mode 0700. With `--userns=keep-id --user <uid>:<gid>` (PV-R1-RUNNER) the runner runs as the site user as the host sees it, which is the mapping that ADR-047 decision 14 names for the kernel container |
| PV-R1-LABEL | Row 1: the SELinux label that the bind of the binary and the bind of the run directory need, beside the answers to questions Q20 and Q21 of the S2b part of ADR-047 | As PV-R1-RUNNER; SELinux enforcing with the policy `targeted`. Both directories made with `mktemp -d` on the tmpfs of the machine, which gives them `user_tmp_t`. For these rows the dontaudit rules were switched off with `semodule -DB`, so that denials show in the journal | `<runner>` with: (l0) no `chcon`; (binonly) `chcon` of the suite directory alone; (rdonly) `chcon` of the run directory alone; (lz) no `chcon` and `relabel=shared` on both `--mount`; (lZ) no `chcon` and `relabel=private` on both. Also `chcon` of both by the site user, as in PV-R1-RUNNER. `sudo journalctl --since -40s \| grep AVC \| grep container_t` | holds | Both binds need `container_file_t`. l0: `podman run` exited 139, with no report and no message. With dontaudit off the journal held `avc: denied { map } for comm="runtime-remote." path="/aiops-suite/runtime-remote.test" scontext=system_u:system_r:container_t:s0:cX,cY tcontext=unconfined_u:object_r:user_tmp_t:s0 tclass=file`; with the shipped policy, dontaudit on, nothing was logged at all. rdonly: exit 139, the same denial of `map`. binonly: exit 1, `open /run/aiops/id: permission denied`, with a denial of `open` on `user_tmp_t`. `chcon -R -t container_file_t -l s0` of both by the site user, with no root: pass. `relabel=shared`: pass, and both trees became `system_u:object_r:container_file_t:s0`. `relabel=private`: pass, with `container_file_t:s0:cX,cY`. A file that the container writes into a labelled directory takes `container_file_t`. The directory of the instance, labelled by `chcon` as decision 56 of the S2b part of ADR-047 has it, was read by the instance |
| PV-R1-ENV | Row 1: what the runtime puts into the environment of the runner, against decision 76, "the variable that names the run directory and nothing of the environment of `aiopsctl`" | As PV-R1-RUNNER | `<runner>` with `-test.run '^TestEgress$'`, as in PV-R1-RUNNER with `--unsetenv-all`, and once without it and with `--read-only` alone; `podman inspect --format '{{.Config.Env}}'` | holds | With `--unsetenv-all`: `AIOPS_REMOTE_RUN=/run/aiops`, `HOME=/` and `HOSTNAME=<short id>`. Without it `PATH` and `container=podman` are added. None of these comes from the environment of the invoking process, and the configuration of the image carries no variable. A write to `/` failed with `read-only file system` in both forms. Whether `--read-only` alone adds writable tmpfs mounts was not looked at |
| R79-NOTRUN | What was not run for decision 79 | None | None | not run | (1) The runner on rootful Podman, where decision 68 of the S2b part of ADR-047 refuses a unit. (2) The suite binary itself, `internal/remotesuite`, the TLS dial of `sdk/remote`, `aiopsctl`, `Suite`, `Unit` and a rendered fragment or systemd unit: none of the first three exists at `62675bd`, and the units were started with `docker run` and `podman run`. (3) The nested engine at 29.10.0 with the flags of the S2a exit, the classic image store of Docker, where the id of an image is the digest of its configuration, rootless Docker and the backend `nftables`. (4) `dist use`, from a registry or of a layout, and a pull of a layout path without `--pull=never`, which would send the path to the default registry as a repository name. (5) An arm64 host, or a host with a binfmt handler of qemu, where a foreign binary might run emulated. (6) Two runs of `plugin verify` at once, a restart of the instance during a run, timing under load, and slirp4netns in the place of pasta |

#### What the result touches

- **Decision 79.** The point that was not run holds on rootful Docker 29.10.1 and on the
  rootless Podman of the site user on the network of decision 68 of the S2b part of
  ADR-047: the binary ran as the first process, completed the dial of row VC-C, its
  report landed in the run directory, and the exit code of the container was the
  binary's (RD-ENTRYPOINT, RD-TLS, RD-RESULT, PV-R1-RUNNER). Docker ran as the runtime
  family of the exit and not as the nested engine at 29.10.0 with the flags of the S2a
  exit, which the case of `ADR-063:756-758` proves on the exit itself.
- **Decision 76, "What the runner container gets".** No capability, no gain of
  privilege, a read-only root, the network of the unit as its one network, no port and
  two binds held on both runtimes (RD-ENTRYPOINT, PV-R1-RUNNER). Its environment held
  the variable of the run directory and what the runtime adds, `HOME`, `HOSTNAME` and,
  unless it is unset, `PATH`, and nothing of the environment of the invoking process
  (RD-ENTRYPOINT, PV-R1-ENV), so "nothing of the environment of `aiopsctl`" holds. The
  user is question Q26, and the label of the two binds question Q29.
- **Decision 76, "How the result comes back".** It holds: the report in the run
  directory, owned by the invoking user, and the exit code 0 with a pass and 1 with a
  failed handshake (RD-RESULT, PV-R1-PIN). A runtime also exits with codes of its own
  and no report: 125 where it cannot create the container, 255 where it cannot execute
  the binary, and on Podman 139 for a binary that a label keeps from being mapped
  (RD-RESULT, RD-CGO, RD-PRE-ARCH, PV-R1-LABEL). How `Suite` reads them is part of
  question Q27.
- **Decision 76, "The members of the network",** and the fence: the members were the
  instance and the runner, neither had a route out, and no listener of the host was
  reached; on Podman the gateway address answered on port 53 alone (RD-FENCE,
  PV-R1-FENCE, with the control RD-CTL). It holds.
- **Decision 78, "Why this image".** On Podman the runner ran from the server image that
  the release builder writes, by its digest: one layer, no shell, and a configuration
  that holds the entry point alone, so nothing of the image ran but the bound binary
  (PV-IMAGE, PV-R1-RUNNER). The runtime made both mount points in a root that has no
  `/run`.
- **Decision 78, "Where the step cannot run".** Question Q27. **The paths of the two
  binds,** which decisions 76 and 78 leave unfixed: question Q28.
- **ADR-041 decisions 20 and 21** hold in every row that reached the instance: both
  sides compared their pin, and each wrong pin, other id and untrusted dialler was
  refused (RD-TLS, RD-PIN, PV-R1-RUNNER, PV-R1-PIN). On every handshake `grpcio` logged
  that the server name that the dialler sends matches no name of the certificate of the
  instance, which names no host: its one URI name is `aiops://plugin/<plugin id>`
  (ADR-041 decision 20); no handshake was refused for it.
- **ADR-044 decision 33** is read as decision 76 reads it, and the questions below name
  its words where an answer changes them.

#### Limits of the run

- Stand-ins. The suite binary drove one unary call named `Hello`, not the frozen
  `Hello`, the session, check 3 or a suite, and its TLS settings are its own; the kernel
  side of decisions 28 and 60 of ADR-041 did not run. The instance is `serve_tls.py`,
  not `serve()`. The units were started with `docker run` and `podman run`, with a
  prefix of the run in their names, and not from a rendered fragment or systemd unit.
- The image on Docker was a stand-in of the shape of the server image, with a layer that
  holds `/aiops` alone and none of `THIRD_PARTY_LICENSES/`, `NOTICE` or the SBOM, and
  its binary is `cmd/aiops` of the repository, not the server of a site; it was loaded
  and tagged, not pushed and pulled by digest, so its digest is no release's. The image
  on Podman came from the release builder on the tree of `62675bd` with a throwaway key
  and a placeholder bundle, and reached the machine by `podman load`. In both runs
  `image.yaml` was written by hand.
- One engine on each side: Docker Engine 29.10.1, rootful, with the containerd image
  store, the backend `iptables` and the userland proxy on, under AppArmor; and Podman
  6.1.3 with netavark 2.1.0, crun 1.29.1 and pasta on Fedora Cloud Base 45. Each case on
  Podman ran once.
- For the label rows the dontaudit rules were switched off; with the shipped policy an
  unlabelled binary logs nothing and shows only as exit 139. The ACL variant of
  RD-USER-65532 ran on ext4 alone.
- The public address was one address of a public name on port 443. The wheels of the
  instance were fetched into the scratch directory by a throwaway container, as in row
  VC-C. The run on Docker fetched no Go module.

#### Questions for the owner after the run of decision 79

Each question gives its options, the recommended one, why, and what it blocks. An option
that changes a written line names the lines. The answers edit decisions 76 and 78 and
ADR-044 decision 33 by dated notes, and no line of ADR-041.

**Q26. Which user does the runner container run as, on Docker and on the rootless Podman
of the site user?** Decision 76 gives the runner "the user who runs `aiopsctl`, by
number", with a run directory of mode 0700 and copies of mode 0600, and ADR-044 decision
33 has the same. On rootful Docker that holds (RD-TLS, RD-RESULT). The text of the run
on Docker gave the runner the user 65532 of a unit: under it the run directory cannot be
read, and with ACL entries the handshake holds but the report, written as 65532 with
mode 0600, cannot be read by the invoking user (RD-USER-65532). On the rootless Podman
of the site user, `--user <uid>:<gid>` alone makes the runner a subordinate id of the
host, and crun refuses to run the bound binary (PV-R1-USER); with `--userns=keep-id
--user <uid>:<gid>` it runs as the site user as the host sees it (PV-R1-RUNNER), the
mapping that ADR-047 decision 14 names for the kernel container.
- (a) Decision 76 stands: the user who runs `aiopsctl`, by number. On the rootless
  Podman of the site user the runner container also gets the mapping that keeps the
  user, and the user is the one that the host sees, as decision 30 of the S2b part of
  ADR-047 judges a unit. Words that change, by dated notes: "What the runner container
  gets" in decision 76, and the user of the runner in ADR-044 decision 33.
- (b) The user 65532, with ACL entries on the run directory and a mode or a mask of the
  report that the invoking user can read. `Suite` gains a write of ACL entries, and the
  uid of the instances, 65532, can read the throwaway kernel key. It edits decision 76
  and ADR-044 decision 33.
- (c) A user that is not the invoking user, 65532 or a subordinate id, with the run
  directory of mode 0755 and its files of mode 0644. It opens the throwaway kernel key
  to every user of the host and gives up the run directory of mode 0700 of decision 76
  and ADR-044 decision 33.
- Recommended: (a). It is the accepted text, it held on both runtimes once the mapping
  is given on rootless Podman, and it adds no write; the mapping is the one that the
  kernel container already has there. (b) adds a write and widens who can read the
  kernel key of the run; (c) opens it to every user. Blocks: `Verify` of remote code and
  its cases (`ADR-063:756-758`).
- **Answered 2026-11-30: (a)**, decision 80.

**Q27. When is the step `suites` of `plugin verify` not-run for want of what the runner
needs?** Decision 78 has the step not-run "where the home holds no `image.yaml`, where
its field `image` is empty, or where the runtime holds no image of that digest and the
pull fails". The run found cases that the words do not cover:
- `image.yaml` can name the path of an OCI layout: `dist use` of a local layout writes
  `image: <path>@<digest>` (`oci.go:469`), and the home of the S2a exit holds that form
  (`test/authoring/exit_test.go:1048-1066`). A runtime reads the path as a repository
  name and answers `No such image`, and with a pull allowed it would send the path to
  the default registry as a repository name (RD-PRE-IMAGE (c), not run with the pull).
- A runtime can hold the digest under another name, and a lookup by `<name>@<digest>`
  then fails although the image is held (RD-PRE-IMAGE (b)).
- `docker load` of the layout that the builder writes names the image `latest`, which
  Docker cannot address by name, and `podman load` names it `localhost/latest:latest`
  (RD-IMAGE, PV-IMAGE).
- A binary whose architecture is not the platform of the image, or that needs a loader
  that an image with no base layer lacks, shows only as exit 255 with no report, and a
  runner that the runtime cannot create as exit 125 with no report (RD-PRE-ARCH, RD-CGO,
  RD-RESULT). The release compiles the binary with cgo off, and `pushImage` writes a
  linux/amd64 image always.

The options are on the reference; under each, before the runner starts the step reads
the header of the binary with `debug/elf`, its machine against the platform of the image
and no `PT_INTERP`, and is not-run naming both where they do not fit, and a runner that
exits 125 or above, or leaves no report, is a run that did not happen and not a failed
obligation.
- (a) The step is not-run unless `image.yaml` names a reference of a registry and the
  runtime holds `<name>@<digest>`. The runner starts with `--pull=never` by that
  reference, or a pull by that digest is allowed where the words "or can pull it" of
  option (d) of Q25 are kept. A home that names a layout path is not-run.
- (b) As (a), and a held image whose id equals the digest is also taken, on the
  containerd image store of Docker alone (RD-PRE-IMAGE (b')). The classic store, where
  the id is the digest of the configuration, and Podman were not run for it.
- (c) `plugin verify` loads the layout into the runtime itself. It writes the image
  store, the cost that counted against option (e) of Q25, and a command that is killed
  leaves an image there.
- Words that change, by a dated note: the bullet "Where the step cannot run" of decision
  78, with the reason `no kernel image: <what>: <error>` and the error `ErrNoImage` as
  the condition words them; decision 54, where the step reads `image.yaml`.
- Recommended: (a). It holds on both runtimes as run, it never hands a path or a guessed
  name to a runtime or a registry, and it writes nothing; the reason names what the host
  lacks. Its cost: a home whose `image.yaml` names a layout path, as the home of the S2a
  exit does, gets the step not-run, so the case of `ADR-063:756-758` on the clean
  machine needs a home that names the reference of the registry. (b) adds a lookup that
  holds on one image store of one runtime. (c) writes the image store. Blocks: `Verify`
  of remote code and its cases (`ADR-063:756-758`).
- **Answered 2026-11-30: (a)**, with `--pull=never` and the additions that the text
  names under every option, decision 81.

**Q28. At which paths are the two binds of the runner container?** Decision 78 binds the
directory of the binary "read-only at a fixed path", decision 76 binds the run
directory, and no text fixes either path. In the image of the kernel container `/aiops`
is the kernel binary, a file, so no bind can lie under `/aiops`: the runtime refused a
run directory at `/aiops/run` with exit 125 (RD-ENTRYPOINT). The bind `/aiops/identity`
of an instance lies in the image of the plugin and is not touched.
- (a) The run directory at a fixed path outside `/aiops`, `/run/aiops` as in row VC-C
  and in both runs, and the binary as a separate read-only bind at another fixed path
  outside `/aiops`, fixed with the code; `/suite/runtime-remote.test` ran on Docker and
  `/aiops-suite/runtime-remote.test` on Podman. The runtime makes both mount points in a
  root that has no `/run` (PV-R1-RUNNER). Words that change, by dated notes: decision
  78, "The binary", and ADR-044 decision 33, where `AIOPS_REMOTE_RUN` names the run
  directory.
- (b) The binary inside the run directory. It makes the binary writable, against "bound
  in read-only" of option (d) of Q25, unless a nested read-only bind is added, which was
  not run.
- Recommended: (a). Both paths ran on both runtimes, the binary stays read-only, and the
  run directory stays the one writable bind. Blocks: `Verify` of remote code and its
  cases.
- **Answered 2026-11-30: (a)**, decision 82.

**Q29. Which SELinux label do the two binds of the runner container carry?** Decision 76
names no label, and the item of the list "Left to later commits" of the second set of
2026-11-28 left the label of the bind of the run directory to the answers to questions
Q20 and Q21 of the S2b part of ADR-047, which speak of the home alone. Under SELinux
enforcing both binds need `container_file_t`: without it the binary dies with exit 139
from a denied `map`, which the shipped policy does not log, or the run directory cannot
be opened, exit 1 (PV-R1-LABEL).
- (a) `Suite` writes `container_file_t`, at the level `s0`, on the run directory and on
  the directory of the binary when it makes them, before it writes into them, as
  decision 56 of the S2b part of ADR-047 has the directory of an instance labelled. No
  root is needed, the files inherit the type, and it is one write on an empty directory,
  so the point of a run that is cut off, which the note due at decision 56 has to settle
  for the home, does not arise. Where the host has no SELinux the write is not made, by
  the detection that decision 56 leaves to that note.
- (b) `relabel=private` on both binds. They lie outside the home, so the refusal of
  decision 57 of the S2b part of ADR-047 does not reach them, and the files get the
  categories of that one runner container.
- (c) `relabel=shared` on both binds.
- Words that change, by dated notes: decision 76, "What the runner container gets", and
  ADR-044 decision 33. The binary's bind is the second, read-only path of the host
  beside the one writable bind, which the note of 2026-11-29 at decision 76 already
  reads into "no other path of the host".
- Recommended: (a). It passed, needs no root and no option of a runtime, and it is the
  way that the owner chose for the home; (b) and (c) passed on Podman alone, and the
  answer to question Q20 of the S2b part of ADR-047 found that the bind forms of its
  decision 39 carry no label on Docker. Blocks: `Verify` of remote code and its cases.
- **Answered 2026-11-30: (a)**, decision 83.

#### Edits made with this record, and left

Made, in this ADR: this section; dated notes at decisions 76 and 79 and at the
acceptance order of the part; and a note after the list "Left to later commits" of the
section "Owner answers of 2026-11-29". The two status lines and the row of this ADR in
the ADR table of `08` §3 are not edited (decision 69). ADR-044, ADR-020 and ADR-041 are
not edited: no answer to Q26 to Q29 is recorded.

Left, each named:

- the owner's answers to Q26 to Q29, each by a dated note at decisions 76 and 78 and at
  ADR-044 decision 33 where the chosen option changes a word, before `Verify` of remote
  code is written;
- the items of the list "Left to later commits" of the section "Owner answers of
  2026-11-29" but the first, which this section makes.

Note of 2026-11-30, the owner answers of 2026-11-30: the first item is made by the
section "Owner answers of 2026-11-30", with dated notes at decisions 76 and 78 and at
ADR-044 decision 33. The second is as the note of 2026-11-30 after the list "Left to
later commits" of the section "Owner answers of 2026-11-29" says.

### Question for the owner on the names of decision 78, 2026-11-29

Note of 2026-11-29. The owner chose option (d) of question Q25: the runner container of
`plugin verify` runs from the image of the kernel container that `image.yaml` of the
home names, with the suite binary bound in read-only, nothing is added to a release, and
a host whose home names no image gets `not-run`. The option edits decision 54 and names
no value of the definition. Decision 78 adds three: the field `RunnerImage` of
`SuiteRequest`, the error `ErrNoImage` and the form of the reason `no kernel image:
<what>: <error>`. No written line gives them, and the owner has not accepted them. The
names of decision 47, `ErrNoRuntime` and the fields of `SuiteRequest` among them, and
the error `ErrNotRestarted` of decision 70 reached the owner in a proposal before they
were accepted, so these three are put to the owner the same way. Nothing was run for
this question.

**Q30. Are the field, the error and the form of the reason of decision 78 accepted as
proposed?** Decision 78: `SuiteRequest` gains the field `RunnerImage`, empty for `plugin
check`, in the minor of `launch` that carries the fields of ADR-044 decision 33; `Suite`
reports a failed pull of the image with an error that matches `ErrNoImage`, which the
same minor adds to `launch` beside `ErrNoRuntime`; and the reason of a step `suites`
that is `not-run` for want of the image reads `no kernel image: <what>: <error>`, where
`<what>` is the path of `image.yaml` or the reference whose pull failed.
- (a) As proposed: `RunnerImage`, `ErrNoImage` and the form of the reason, with the
  cases in which the reason is given as the answer to Q27 words them.
- (b) Other names or another form, which the owner gives. The bullets "What `plugin
  verify` reads" and "Where the step cannot run" of decision 78 change by a dated note.
- (c) None is fixed by this part now: the field, the error and the reason are proposed
  with the minor of `launch` that carries them, as an addition to this part that the
  owner accepts before its code merges. The same two bullets change by a dated note.
- Recommended: (a). The three follow the form of decision 47: the error beside
  `ErrNoRuntime`, matched as that one is, and the reason in the form of its text. The
  answer to Q27 already words the cases in which the reason is given, and (c) adds one
  more text to accept before the code of group 3 of ADR-063 decision 30 merges. Blocks:
  the minor of `launch` that carries the fields of ADR-044 decision 33, and `Verify` of
  remote code and its cases (`ADR-063:756-758`).
- **Answered 2026-11-30: (a)**, decision 84.

#### Edits made with this record, and left

Made, in this ADR: this section; dated notes at decision 78, at the acceptance order of
the part and after the list "Left to later commits" of the section "Owner answers of
2026-11-29". The two status lines and the row of this ADR in the ADR table of `08` §3
are not edited (decision 69). No other ADR is edited.

Left, each named:

- the owner's answer to Q30, by a dated note at decision 78 where the chosen option
  changes a word, before the minor of `launch` that carries the fields of ADR-044
  decision 33 and `Verify` of remote code are written.

Note of 2026-11-30, the owner answers of 2026-11-30: the item is made by decision 84,
with a dated note at decision 78.

### Owner answers of 2026-11-30

The project owner answered questions Q26 to Q29 of the section "Run of decision 79,
recorded 2026-11-29" and question Q30 of the section "Question for the owner on the
names of decision 78, 2026-11-29" on 2026-11-30, each with (a), which is the recommended
option of each. Q27 is answered with the additions that its text names under every
option. The answers of that date are named "the owner answers of 2026-11-30". Decisions
80 to 84 record them, one decision for each question, and one point that the answer to
Q27 leaves without words is question Q31 below. In the same set the owner answered
questions Q32 to Q34 of the S2b part of ADR-047, each with its recommended option, and
that ADR records them. The owner also accepted the proto compiler's own release as a
build tool, point 10.5 (d) of the licence record, which a dated note of this set records
at ADR-063 decision 45. No status line of the S2b part changes (decision 69).

80. **The runner container runs as the user who runs `aiopsctl`, by number, and on the
    rootless Podman of the site user with the mapping that keeps that user** (Q26 (a)).
    Decision 76 stands: "What the runner container gets" names the user who runs
    `aiopsctl`, by number, and the run directory stays of mode 0700 with its copies of
    mode 0600.
    - **On the rootless Podman of the site user** (ADR-047 decision 68) the runner
      container also gets `--userns=keep-id`, beside `--user <uid>:<gid>` of that user.
      Without it the uid inside the container is a subordinate id of the host, which
      cannot run the bound binary of mode 0500 or open the run directory (row
      PV-R1-USER); with it the runner runs as the site user as the host sees it (row
      PV-R1-RUNNER). It is the mapping that ADR-047 decision 14 names for the kernel
      container, and the user is judged as the host sees it, as decision 30 of the S2b
      part of ADR-047 judges a unit.
    - **On rootful Docker** no mapping is given: the user by number held there as
      decision 76 words it (rows RD-TLS and RD-RESULT).
    - **Not chosen:** (b), the user 65532 with ACL entries on the run directory, so
      `Suite` writes no ACL entry and the uid of the instances cannot read the throwaway
      kernel key; and (c), a user that is not the invoking user, so the run directory
      and its files are not opened to every user of the host.
    - **Words that change,** each by a dated note of this set: "What the runner
      container gets" in decision 76, and the user of the runner container in ADR-044
      decision 33.

81. **The step `suites` is `not-run` unless the home names a reference of a registry
    that the runtime holds, and the runner starts with `--pull=never`** (Q27 (a), with
    the additions that its text names under every option).
    - **The image.** The step is `not-run`, and nothing starts, unless `image.yaml` of
      the home names a reference of a registry, `<name>@<digest>`, and the runtime holds
      the image under that reference. A name that is a path, the form that `dist use`
      writes for an OCI layout, is no reference of a registry, and the step is `not-run`
      for it: the path is handed to no runtime and no registry (row RD-PRE-IMAGE (c)).
      An image that the runtime holds under another name or by its id alone is not taken
      (row RD-PRE-IMAGE (b) and (b')), nor the name that a load of the layout gives it,
      `latest` on Docker and `localhost/latest:latest` on Podman (rows RD-IMAGE and
      PV-IMAGE).
    - **No pull.** `Suite` starts the runner container by that reference with
      `--pull=never` and pulls nothing, so the words "or can pull it" of option (d) of
      Q25 are not kept. A reference that the runtime does not hold never reaches a
      registry.
    - **The binary against the image.** Before the runner container starts, `Suite`
      reads the header of the binary with `debug/elf`: its machine against the platform
      of the image, as the runtime reports it for that reference, and no `PT_INTERP`.
      Where either does not fit, the step is `not-run`, its reason names both, and
      nothing starts (rows RD-PRE-ARCH and RD-CGO).
    - **A run that did not happen.** A runner container that exits with a status of 125
      or above, or that leaves no report in the run directory, is a run that did not
      happen and not a failed obligation (rows RD-RESULT, RD-USER-65532, RD-CGO,
      RD-PRE-ARCH and PV-R1-LABEL). The step is not `fail` for it: it is `not-run`, the
      outcome of decision 54 for a step that did not run, and the command exits 1, since
      a step that did not run did not pass.
    - **The reasons.** Where the home holds no `image.yaml`, where its field `image` is
      empty, where the field names a path, and where the runtime does not hold the image
      under the reference, the reason is the one of decision 78, `no kernel image:
      <what>: <error>` (decision 84). How `Suite` reports a binary that does not fit the
      image and a run that did not happen, and in which words, no line gives: question
      Q31 below. Note of 2026-11-30, the owner answers of 2026-11-30 on group 1
      (decision 85): a binary that does not fit the image has the reason of decision
      78 too, with an error that matches `ErrNoImage`, and a run that did not happen
      has the reason `no suite run: exit <status>: <error>`, with an error that matches
      `ErrNoRun`.
    - **The case of `ADR-063:756-758`.** A home whose `image.yaml` names a layout path,
      as the home of the S2a exit does, gets the step `not-run`. So that case needs a
      home whose `image.yaml` names a reference of a registry, as the S2a exit runs the
      image by `<registry>/site/aiops@<digest>` from the registry of the exit (row
      RD-IMAGE).
    - **Not chosen:** (b), a held image whose id equals the digest, so no lookup is
      taken that holds on one image store of one runtime alone; and (c), a load of the
      layout by `plugin verify`, so the command writes no image store.
    - **Words that change,** each by a dated note of this set: the bullets "The pull"
      and "Where the step cannot run" of decision 78, and decision 54, where the note of
      2026-11-29 has the step read `image.yaml` and be `not-run` where the runtime
      "neither holds that image nor pulls it".
    - Note of 2026-12-10, decided under the owner's delegation of 2026-12-05 (the second
      review round of group 3, S2b report §4 (ar) 7). "Nothing starts" holds for the
      unit of the throwaway home too. The checks live in the runner form of `Suite`,
      which needs the network of the unit, so `launch` 0.5 also carries
      `SuiteRequest.Preflight`: with `RunnerImage` set, `Suite` checks that this
      `aiopsctl` carries the binary (decision 85), that the reference is one of a
      registry by digest, that the runtime holds the image under it and that the binary
      fits its platform, runs nothing, and answers an empty report or the error of the
      first check that fails, `ErrNotCarried`, `ErrNoRuntime` for rootful Podman or
      `ErrNoImage`. `plugin verify` asks it after the step `image` and before `Unit`
      starts the unit. Not chosen: (b) `Suite` starting the unit itself through `Unit`
      after its checks, which takes the start of the container under check out of the
      library (decision 76); and (c) the library holding the reference to its form
      alone, which leaves the held image and the binary to a unit already started.

82. **The run directory is bound at `/run/aiops`, and the directory of the binary at a
    second fixed path outside `/aiops`** (Q28 (a)).
    - **The run directory** stays the one writable bind, at `/run/aiops`, as in row VC-C
      and in both runs of decision 79, and `AIOPS_REMOTE_RUN` names that path inside the
      runner container.
    - **The binary.** The directory of the binary of decision 78 is bound read-only at
      another fixed path outside `/aiops`, and the binary is run from it as the first
      process, in the place of the entry point of the image. That path and the name of
      the binary in it are fixed with the code; `/suite` ran on Docker and
      `/aiops-suite` on Podman.
    - **Why outside `/aiops`.** In the image of the kernel container `/aiops` is the
      kernel binary, a file, so no bind can lie under it: the runtime refused a run
      directory at `/aiops/run` with exit 125 (row RD-ENTRYPOINT). The runtime makes
      both mount points in a root that has no `/run` (row PV-R1-RUNNER). The bind
      `/aiops/identity` of an instance lies in the image of the plugin and is not
      touched.
    - **Not chosen:** (b), the binary inside the run directory, so the binary stays
      read-only and needs no nested bind.
    - **Words that change,** each by a dated note of this set: "The binary" in decision
      78, and ADR-044 decision 33, where `AIOPS_REMOTE_RUN` names the run directory.

83. **`Suite` labels the run directory and the directory of the binary
    `container_file_t`** (Q29 (a)). Where the host has SELinux, `Suite` writes the type
    `container_file_t`, at the level `s0`, on the run directory and on the directory of
    the binary of a run with `RunnerImage` set, when it makes them and before it writes
    into them, as decision 56 of the S2b part of ADR-047 has the directory of an
    instance labelled.
    - **What it holds.** No root is needed, and the files that `Suite` and the runner
      container write into the two directories take the type (row PV-R1-LABEL). It is
      one write on an empty directory, so the point of a write that is cut off part-way,
      which the note due at ADR-047 decision 56 settles for the home, does not arise.
    - **Without it** the binary dies with exit 139 from a denied `map`, which the
      shipped policy does not log, or the run directory cannot be opened (row
      PV-R1-LABEL). Decision 81 reads either as a run that did not happen.
    - **Where the host has no SELinux** the write is not made, by the detection that
      ADR-047 decision 56 leaves to its dated note, due before install of remote code
      and `plugin start` merge. `Verify` of remote code waits for that note too.
    - **Not chosen:** (b), `relabel=private`, and (c), `relabel=shared`, so no bind of
      the runner container carries a label option, as no bind of a unit does (ADR-047
      decision 56).
    - **Words that change,** each by a dated note of this set: "What the runner
      container gets" in decision 76, and ADR-044 decision 33. The bind of the binary is
      the second, read-only path of the host beside the one writable bind, as the note
      of 2026-11-29 at decision 76 reads "no other path of the host". The item of the
      list "Left to later commits" of the second set of 2026-11-28 on the label of the
      bind of the run directory is made by this decision.

84. **The field, the error and the form of the reason of decision 78 are accepted as
    proposed** (Q30 (a)). `SuiteRequest` gains the field `RunnerImage`, empty for
    `plugin check`, in the minor of `launch` that carries the fields of ADR-044 decision
    33. The same minor adds the error `ErrNoImage` to `launch` beside `ErrNoRuntime`,
    matched as that one is. The reason of a step `suites` that is `not-run` for want of
    the image reads `no kernel image: <what>: <error>`.
    - **The cases** in which the reason is given are those of decision 81 for the image.
      Where the home holds no `image.yaml` or its field `image` is empty, `<what>` is
      the path of `image.yaml` and `<error>` the error of the read. Where the field
      names a path, or the runtime does not hold the image under the reference, `<what>`
      is the reference and `<error>` the error of the check that `Suite` makes, and
      `Suite` returns an error that matches `ErrNoImage`. With no pull (decision 81), "a
      failed pull of that image" in decision 78 is read as an image that the runtime
      does not hold under the reference. Note of 2026-11-30, the owner answers of
      2026-11-30 on group 1 (decision 85): the cases also hold a binary that does not
      fit the image, where `<what>` is the reference of `image.yaml` and `<error>` names
      the machine of the binary and the platform of the image, or the interpreter that
      the binary names, and `Suite` returns an error that matches `ErrNoImage`.
    - The words are fixed with the code, in a case of `fixtures/commands/`, as decision
      78 has them.
    - **Not chosen:** (b), other names or another form, and (c), names proposed with the
      minor of `launch` and accepted later.
    - **Words that change:** the bullet "Where the step cannot run" of decision 78, by
      the dated note of this set that decision 81 names, and the note of 2026-11-29 at
      the end of decision 78, which says that the owner has not accepted the three.

**What the answers of the same set on the other parts ask of this part.** None is a
question. Each word that an answer changes here changes by a dated note before the code
that it governs merges.

- ADR-047, question Q32 (a): install writes the systemd unit for Podman at
  `remote/units/<plugin id>/podman/<unit name>.service`, and root copies it into the
  service manager as `<unit name>.service`, the unit name of the unit for Docker. No
  line of this ADR changes for it: decision 48 finds the target of an id by a unit of
  the unit name in the service manager, and the commands that it prints name the unit,
  which has the same name on both runtimes. The answer fixes the words of the dated
  note at decision 48 that the answers of 2026-11-29 on that part ask for, on the copy
  of the unit for Podman and the step of lingering: root copies
  `remote/units/<plugin id>/podman/<unit name>.service` into the manager's own
  directory as `<unit name>.service`, and on Podman turns lingering on for the site
  user beside `systemctl enable --now` (ADR-047 decisions 70 and 71). The bullet "The
  first start is the operator's" of decision 48 takes the path of the unit file from
  `08:1293`, which the acceptance of that part edits to name both units.
- ADR-047, question Q33 (a): on Podman `plugin start` returns after the connect with no
  wait, and the wait of 5 s stays for the attach that leaves the no-network mode, which
  only Docker has. The line of the wait at decision 45 is worded on each runtime by the
  dated note at decision 45 that the list "Left to later commits" of the section "Owner
  answers of 2026-11-29" names.
- ADR-047, question Q34 (a): on Podman the image check of `plugin start` reads the
  manifest digest, `ImageDigest` with `RepoDigests`, and the repository, and an image
  held under two manifests may be refused while good. The sentence of decision 45 "The
  image reference is the one that the running container has" is read with it on Podman
  by the same dated note at decision 45, since for a container that Compose made
  `ImageName` and `Config.Image` can hold a tag there (the S2b part of ADR-047, row
  PV-R3-IMAGEREF).
- The answer on the compiler release names no line of this ADR.

**Edits made with this record.**

- This ADR, below the lines that other records cite by number: this section; the line
  "Answered 2026-11-30" under Q26 to Q30; and dated notes of this set at the acceptance
  order of the part, at decisions 54, 76, 78 and 79, after the lists "Left to later
  commits" of the second set of 2026-11-28 and of the section "Owner answers of
  2026-11-29", and after the lists "Left" of the sections "Run of decision 79, recorded
  2026-11-29" and "Question for the owner on the names of decision 78, 2026-11-29". The
  two status lines at the head of this ADR are not edited (decision 69).
- ADR-044: a dated note after the note of 2026-11-29 at decision 33.
- ADR-063: a dated note at the end of decision 45, for the answer on the compiler
  release.

Not edited: the ADR table of `08` §3, where the row of this ADR states the acceptance of
the part, which does not change (decision 69). ADR-020 and ADR-041: no chosen option
names a line of either. ADR-047: the answers to Q26 to Q30 name no line of it, and its
record holds the answers to its questions Q32 to Q34. `00`, `07` and the plugin record:
no chosen option names a line. The upstream register: no item is first used with this
record. The licence record: its section 10, which holds point 10.5 (d) and the row of
the compiler in 10.2, stands on the branch `s2b/integration` and not in the tree of
`6fb13bf` on which this record is written, so the answer is not written there with this
record. An option that the owner did not choose edits nothing.

Left to later commits, each named:

- the owner's answer to Q31, by a dated note at decisions 81 and 84 where the chosen
  option changes a word, before the minor of `launch` that carries `RunnerImage` and
  `Verify` of remote code are written;
- the field `RunnerImage`, the error `ErrNoImage`, the check of the binary against the
  image and the words of the reasons, with the minor of `launch` and the code of group 3
  of ADR-063 decision 30;
- the detection of SELinux that decision 83 uses, with the dated note due at ADR-047
  decision 56;
- in the licence record, on the branch `s2b/integration`: the owner's answer to point
  10.5 (d), as a dated answer under that point and as a dated note in the cells of the
  verdict and the conditions of the row of the compiler in 10.2;
- the dated notes at decisions 45, 47, 48 and 76 that the answers of 2026-11-29 on the
  S2b part of ADR-047 ask for, with what the answers of this set on that part ask above,
  each before the code that it governs merges.

Note of 2026-11-30, the owner answers of 2026-11-30 on group 1: the first item is made by
decision 85, with dated notes at decisions 78, 81 and 84. The error `ErrNoRun` and the
words of its reason join the second item.

#### Question for the owner after the answers of 2026-11-30

The question gives its options, the recommended one, why, and what the answer blocks. An
option that changes a written line names the lines. Nothing was run for it.

**Q31. How does `Suite` report a binary that does not fit the image and a run that did
not happen, and in which words?** Decision 81 has the step `suites` `not-run` in both
cases, and the reason of the first names the machine of the binary and the platform of
the image, or the interpreter that the binary names. No line gives the error by which
`Suite` reports either case to `Verify`, or the words of either reason. `Verify` tells a
step that did not run from a failed one by the error of the part: decisions 47 and 84
give `ErrNoRuntime` and `ErrNoImage` for the cases that they name, and for in-process
code at `6fb13bf` an error of the part that matches no error of `launch` makes the step
`fail` with that error (`plugins/operations/internal/operations/artifact.go:706-713`).
The reasons of decisions 47 and 84 have the form `no <what the host lacks>: <what>:
<error>`.
- (a) Both under `ErrNoImage`, in the form of decision 84, with the reference of
  `image.yaml` as `<what>`: `<error>` names the machine of the binary and the platform
  of the image, or the interpreter, in the first case, and the exit status of the runner
  container, or that it left no report, in the second. No name is added. The reason then
  says `no kernel image` where the image is held and the runtime could not create the
  container, or the binary could not write its report (rows RD-ENTRYPOINT and
  RD-USER-65532), which is not what the host lacks.
- (b) The binary that does not fit under `ErrNoImage`, in the form of decision 84 as (a)
  has it, since the image that the home names cannot run the binary that this `aiopsctl`
  embeds. The run that did not happen under a new error, `ErrNoRun`, which the same
  minor adds to `launch` beside `ErrNoImage`, with the reason `no suite run: exit
  <status>: <error>`, where `<status>` is the exit status of the runner container and
  `<error>` the error that the runtime reported, or `no report`.
- (c) Other names or forms, which the owner gives.
- Words that change, by dated notes: the bullet "The reasons" of decision 81 and the
  bullet "The cases" of decision 84; under (b), also the bullet "Where the step cannot
  run" of decision 78, for the error that the minor of `launch` gains.
- Recommended: (b). Each reason then names what the host lacks, as the reasons of
  decisions 47 and 84 do: an image that runs the binary, or a run of the suites. It adds
  one error to the minor that already adds `ErrNoImage`. (a) adds no name, and it words
  a run that the runtime could not make as a missing image. Blocks: the minor of
  `launch` that carries `RunnerImage`, and `Verify` of remote code and its cases
  (`ADR-063:756-758`).
- **Answered 2026-11-30, in the owner answers of 2026-11-30 on group 1: (b)**, decision
  85.

### Owner answers of 2026-11-30 on group 1

On 2026-11-30 the owner answered question Q31 of the section "Owner answers of
2026-11-30" with (b), its recommended option, in a second set of answers of that date,
named "the owner answers of 2026-11-30 on group 1". The other answers of that set are on
group 1 of ADR-063 decision 30, and the addition of that date under ADR-041 decision 35
lists where each is recorded. Decision 85 records the answer. No status line of the S2b
part changes (decision 69).

85. **A binary that does not fit the image is reported under `ErrNoImage`, and a run
    that did not happen under a new error, `ErrNoRun`** (Q31 (b)).
    - **The binary that does not fit.** Where the machine of the binary does not fit
      the platform of the image, or the binary names an interpreter (decision 81),
      `Suite` returns an error that matches `ErrNoImage`, and the reason has the form
      of decision 84, `no kernel image: <what>: <error>`: `<what>` is the reference of
      `image.yaml`, and `<error>` names the machine of the binary and the platform of
      the image, or the interpreter. The image that the home names cannot run the
      binary that this `aiopsctl` embeds.
    - **The run that did not happen.** Where the runner container exits with a status
      of 125 or above, or leaves no report in the run directory (decision 81), `Suite`
      returns an error that matches `ErrNoRun`, which the minor of `launch` that adds
      `ErrNoImage` adds beside it, matched as `ErrNoRuntime` and `ErrNoImage` are. The
      reason reads `no suite run: exit <status>: <error>`, where `<status>` is the exit
      status of the runner container and `<error>` the error that the runtime reported,
      or `no report`.
    - In both cases the step `suites` is `not-run` and the command exits 1 (decision
      81), and the reason names what the host lacks, as the reasons of decisions 47 and
      84 do: an image that runs the binary, or a run of the suites.
    - The words are fixed with the code, in a case of `fixtures/commands/`, as decision
      78 has them.
    - **Not chosen:** (a), both cases under `ErrNoImage`, so a run that the runtime
      could not make is not worded as a missing image; and (c), other names or forms.
    - **Words that change,** each by a dated note of this set: the bullet "Where the
      step cannot run" of decision 78, the bullet "The reasons" of decision 81 and the
      bullet "The cases" of decision 84.

**Edits made with this record.** In this ADR, below the lines that other records cite by
number: this section; the line "Answered 2026-11-30" under Q31; dated notes of this set
at decisions 78, 81 and 84; and a dated note after the list "Left to later commits" of
the section "Owner answers of 2026-11-30". Not edited: ADR-044, `00`, `07` and the
plugin record, since the chosen option names no line of them, as decision 84 named none
for `ErrNoImage`.

Left to later commits, each named: the error `ErrNoRun`, the check of the binary against
the image and the words of both reasons, with the minor of `launch` that carries
`RunnerImage` and the code of group 3 of ADR-063 decision 30.

## Addition of 2026-12-19 (S3, group 1; ADR-064 decisions 34, 35 and 51)

Status: dated addition of 2026-12-19 under the owner's delegation of 2026-12-05,
accepted before the S3 group-1 code merges (ADR-064 decision 2 and decision 51). It
settles the required set of decision 7 and the bullet "The required set of the `cli`
profile" above, and records the group-1 implementation. It weakens no requirement.

- **The required set applies only to server profiles.** The required keys of the signed
  distribution manifest apply when the launcher runs with the server rule on, that is in
  `aiops` and the server profiles it runs; `aiopsctl` turns the server rule off and
  checks the required rows only. `boot/required.go` implements this in `RequiredFor`
  and `AuditStatic`: with the server rule off (`Composition.Server` false) no required
  key is added to the set, and the closure clause that depends on the required keys is
  not evaluated. With the server rule on, a required key must have an ACTIVE provider
  and the static need closure of the required set must hold no provider outside it.
- **The required set and its closure keys.** The release's `requiredRows` stay
  `loader`, `restart-policy`, `reload` and `readiness`; the required keys are, in the
  form of the `clock` precedent and not `required: true` on first-party provider rows,
  `clock`, `sql`, `durable`, `platformSql`, `migrationSql` and `tenantMint`
  (`dist/dist.yaml`). `sql` and `durable` are the keys of `08:457` whose first-party
  providers join `aiops-base` in group 1; `platformSql`, `migrationSql` and `tenantMint`
  are closure keys that `durable` needs from `sql-platform` and `tenant-handle`, added
  so that gate check 7's closure clause holds. `restart-policy`'s `infrastructure`
  config gains `sql` in the same change. Later groups add their required and closure
  keys as ADR-064 decision 35 states.
- **`aiops-base` in `dev`.** `dist/bundles/aiops-base` lands in group 1 with its first
  rows: `sql-postgres` (edge, api, worker; provides `sql`, `sqlDriver`), `sql-platform`
  (worker; provides `platformSql`, `migrationSql`), `durable` (worker; provides
  `durable`, `durablePurge`) and `tenant-handle` (edge, api, worker; provides
  `tenantMint`). `dist/profiles/dev/profile.yaml` lists `aiops-core`, then
  `aiops-base`, then `aiops-selfhost`; the providers and consumers of the new keys are
  in `dist/dist.yaml` and the regenerated `dist/distribution.yaml`; the bindings of
  `platformSql`, `sqlDriver`, `migrationSql`, `tenantMint`, `moduleTable`,
  `moduleSchemas` and `availabilityRecheck` are those of ADR-064 decision 8 and
  decision 35.
- **State and tests.** The server rule and closure keys are implemented in
  `boot/required.go` and `dist/dist.yaml`; `TestRequiredKeysApplyOnlyUnderTheServerRule`
  in `boot/required_test.go` holds the server rule on and off, and
  `TestDevPassesTheRequiredSetUnderTheServerRule` in `dist/dist_test.go` composes
  the shipped `dev` with the server rule on and finds no `required-closure` error and
  all six group-1 required keys. The `cli` profile is not a server profile and its rows
  state no roles; with the server rule off it keeps only its required rows. Real
  PostgreSQL execution, registry persistence, `sqlfake`, the remaining jobs and
  test-store wiring, and the later-group rows are not claimed as built here.

## Addition of 2026-12-22 (S3, group 7; ADR-042; ADR-064 decisions 32 and 51)

Status: dated addition of 2026-12-22 under the owner's delegation of 2026-12-05, accepted
before the code of `plugin purge` merges (ADR-064 decisions 2 and 51). It gives the command
that decision 30 names its form and weakens no requirement. The command is not built at
this date.

86. **`plugin purge`** (ADR-042; decided under the owner's delegation of 2026-12-05, for
    the points that ADR-042 leaves to the CLI). It joins the row `command-plugin` of the
    table of decision 30, and the CLI spec there gains the line:

    | Command | Synopsis | Source |
    |---|---|---|
    | `plugin purge` | `plugin purge <id> --confirm [--profile <p>] [--connect-wait <duration>] [--wait <duration>]` | ADR-042; ADR-062, addition of 2026-12-22 |

    - `<id>` is the id of a plugin or of an installed artifact that has no row left in the
      profile. `--profile`, `--connect-wait` and `--wait` mean what they mean for `plugin
      remove`. `--tenant` arrives at S4b and `--external-cleared` at S7 (ADR-042 decisions
      6 and 11); until then neither is a flag.
    - `Operations.Purge(ctx, PurgeRequest) (Purged, error)` carries it, in a minor of the
      `operations` definition. `PurgeRequest` holds the caller, the home, the profile, the
      scope, `Confirm` and the two waits; `Purged` holds the scope and the namespaces
      dropped, each a kind and a name.
    - It holds the write lock of the home (decision 19) from before it looks for the
      process to the answer, so no other command changes the profile meanwhile. It writes
      no file of the home and makes no snapshot: there is nothing to restore.
    - It is no submission, so the outcomes of ADR-062 decision 11 do not apply to it:

      | Outcome | Exit |
      |---|---|
      | The process answers with what it dropped: one line `purged <kind> <name>` for each | 0 |
      | The process answers with an empty list: `nothing is recorded for <id>`, which is also what a mistyped id gets | 1 |
      | No `--confirm`: nothing is sent; the text names the id and says that the data cannot be recovered | 2 |
      | An error line: `in-use` with its rows, `no-reconciler` with its kind, `unavailable`, or any other | 1 |
      | No process runs the profile: a purge needs the process that holds the stores | 1 |
      | A process runs the profile and nothing answers within `--connect-wait` | 1 |
      | An end of file before the answer, or `--wait` elapsed: the outcome is unknown, and the purge can be run again | 1 |

    - Options for no running process: (a) refuse; (b) record the purge in the home for the
      next start, as the four commands leave their change in the files. Taken: (a). (b)
      deletes data at a moment that nobody chose, perhaps after the plugin was installed
      again.
    - The audit waits for S5, as for every operation (decision 17; ADR-042 decision 10).

    Note of 2026-12-22: the command is built, in minor 0.7 of `operations` (suite 25, cases
    O53 to O56, since O46 to O52 were taken). What the text above leaves open is decided
    under the owner's delegation of 2026-12-05:
    - **`--confirm` is not marked required in the spec of the command**, so the usage line
      reads `[--confirm]`. The dispatcher answers a missing required flag with a text of its
      own, which names neither the id nor what is lost, and ADR-042 decision 8 asks for both.
      The library refuses with that text, and every caller of `Purge` inherits the refusal.
      The alternative, a usage line without the brackets and the text of the dispatcher, was
      not taken.
    - **Three errors.** `ErrUsage` for a purge that nothing was sent for, exit 2.
      `ErrRefused` where nothing was purged: no process, no answer to a connection, a cause of
      the wire, or nothing on record. `ErrNotPurged`, new, where the outcome is not known: the
      answer was lost or of another form, `--wait` elapsed, or an error line has no cause,
      which may follow a purge of a part. Its text says to run the purge again. The
      alternative, `ErrSubmission`, says that the submission does not show the change, and a
      purge is no submission.
    - The lines `purged <kind> <name>` go to stderr, as those of `plugin remove`. A home that
      an interrupted write left is not restored, and one that does not exist is not made.

    Note of 2026-12-24 (S7; ADR-042 decision 11): `[--external-cleared <name>]`, written once
    for each namespace, joins the synopsis. `PurgeRequest.ExternalCleared` carries the names in
    minor 0.8 of `operations`, and case O67 of its suite holds it. A name that no namespace can
    have, one written twice, and more names than one request holds are usage errors, for which
    nothing is sent. The cause `not-recorded` is a refusal. Each name is printed as `purged
    external <name>`.

## Addition of 2026-12-23 (S6a; ADR-067)

Status: dated addition of 2026-12-23 under the owner's delegation of 2026-12-05, accepted
with ADR-067, the scope of S6a. It answers the item "At S6a" of decision 32 and gives the
commands of the index their names; the CLI spec gains their lines with the card that
builds them.

87. **What decision 32 leaves to S6a.**
    - `plugin-manager` stays in `aiops-core`, and the row `operations` joins
      `aiops-selfhost` (ADR-067 decision 1).
    - Registry credentials stay with `aiopsctl` (question Q6; decision 38): it pulls into
      `incoming/` of the home and the manager verifies that layout. What the manager
      fetches itself goes through `dialer`, with no credential (ADR-067 decision 4).
    - The manager takes `write.lock` as decision 19 has it, from inside the kernel (ADR-067
      decision 3), and names the profile of its own process alone (ADR-067 decision 6).
    - The definition `pluginManager` owns `plugin-manager/changed` (ADR-067 decision 7).
    - `disable` and `remove` of remote code through the manager answer `not-stopped` with
      the command, which `aiopsctl` runs (ADR-067 decision 5).
    - An operation is audited by the manager; a write with no process is audited by the
      generation that the next boot commits (ADR-067 decision 8; decision 17, "Audit").
    - The table of submission outcomes of decision 17 holds on the new route (ADR-067
      decision 10). `trust add`, `index add`, `profile init`, `profile sanitize` and `dist
      use` still write the home themselves and answer as that table says.
    - Note of 2026-12-24: built (ADR-067, its note on the end of the socket). The line of the
      table of decision 17 for a process that takes no request names `run/admin.json` where it
      named the socket, and `aiopsctl` runs the stop of a unit itself after the answer.
88. **The commands of the index.** `index add`, `index compose`, `index sign`, `index
    verify` and `plugin search`, with `--index` on `install`, `inspect` and `verify`, from
    a row `command-index` of `aiops-cli` and from `command-plugin`. The checks of a pull
    request are `index compose --check` (ADR-067 decision 15).

## Addition of 2026-12-23 (S7; `agent render` and `agent check`)

Status: dated addition of 2026-12-23 under the owner's delegation of 2026-12-05, accepted
before the code of the two commands merges. It settles the bullet "`aiopsctl agent render`
and `agent check`" of decision 32 in the first of the two forms that the bullet names, and
weakens no requirement.

89. **An agent profile runs inside `aiopsctl`** (`00` §6.3; `04` §2.4; `08` §1.4).
    - `profile.yaml` gains the optional field `kind`, whose one value is `agent`.
      `dist/profiles/agent-host` states it, and `agent-k8s` will at S8b. Such a profile
      composes what an agent gets; no process of ours is an agent. So the required rows and
      keys of the signed manifest, which `08` §1.6 writes for every server profile and
      ADR-064 decision 35 keeps in part for `cli`, do not apply to it, and its required set
      is what its own layers mark.
    - The other side of the exemption: `boot` refuses an agent profile in `aiops` and in the
      boot of `aiopsctl` itself, and `reload` refuses a candidate whose profile became one.
      The field in a file of a home can therefore take no process out of its required set.
    - `Toolbox` gains `Run(ctx, RunRequest) error` in `launch` 0.9, implemented by `boot`. It
      composes the profile from the home over the shipped files, or from the shipped files
      alone, under decision 26 as `Render` does; admits it with the module table and the
      manifest of the process; runs its rows on a kernel of its own; and once every enabled
      row is ACTIVE calls `Use` with the context of a fiber that needs the keys of the
      request; then it stops them. A row that is denied or not ACTIVE is an error, since what
      is composed without it would be silently less. The fiber is no entry of the module
      table, so a consumer-bound key is not served to it. `Run` refuses a profile of another
      kind, whose rows would open stores and listeners inside a command, and answers
      `ErrNotCarried` outside `aiopsctl`.
    - An agent profile takes the patches of the site layer and none of its inserts: each is left
      out and named in a warning. That layer applies to every profile of a home, so it holds
      rows for the processes, such as a pillar over the keys of a store (`05` §2.1) or a
      listener, and the first would leave the run waiting while the second opened a port inside
      a command. A row for the agent goes into the layer of its profile. Options: (a) that; (b)
      to refuse such a home, which ends `agent render` on every site with a pillar of its own;
      (c) to mount them and let them wait, which still opens the listener. Taken: (a).
    - Options for the exemption: (a) the field; (b) no required set for a profile that holds
      none of the required rows; (c) a list of agent profiles in the signed manifest. Taken:
      (a). Under (b) a server profile that forgot `aiops-core` would render with no error, and
      (c) closes the set to the profile of an operator.
    - Options for the call: (a) a function over keys, as above; (b) a part that takes a
      features document and returns a configuration. Taken: (a). (b) makes `boot` import the
      definition `fleetTemplates`, beyond the three that it may import (`08` §4).

90. **The commands** `agent render` and `agent check` are the row `command-agent` of
    `aiops-cli`, which joins the table of decision 30 and the consumers of `operations`. The
    CLI spec gains:

    | Command | Synopsis | Source |
    |---|---|---|
    | `agent render` | `agent render [--f <file>]... [--tier <A\|B\|C>] [--os <linux\|windows>] [--arch <amd64\|arm64>] [--facts <file>]` | `00` §3.1, §6.3; `04` §2.4 |
    | `agent check` | `agent check --agent <file> [--f <file>]... [--tier <A\|B\|C>]... [--os <linux\|windows>]... [--arch <amd64\|arm64>]` | `00` §3.1, §6.3; `04` §8 |

    - `--f`, or `-f` by decision 8, names a features document in YAML or JSON; with none the
      defaults of the templates apply. Every document given counts as selected: a priority
      decides between two, and the matchers are checked and match nothing, since there is no
      agent whose attributes they could read.
    - `agent render` prints the configuration of one host on stdout. The tier comes from
      `--tier`, or with `--facts` from the file that the facts hook of the installer writes
      (`04` §2.1), by the rule of `04` §2.4, with its architecture and the system linux. One of
      the two is given, and `--facts` with any other flag of the host is a usage error.
    - `agent check` composes the documents for each tier and system given, all six by default,
      and has the binary of `--agent` run its own `validate` on each. It prints one line for
      each that the agent accepts and what the agent says against each other one, and exits 1
      where there is one. The agent is the operator's file: nothing is fetched. A binary that
      does not report the version that a fleet serves is refused, because what another version
      accepts says nothing of it.
    - Both call `Operations.Agent(ctx, AgentRequest) ([]AgentConfig, error)`, in `operations`
      0.8, which needs the key `fleetTemplates` from `Run`. The part `Agent` of `Tools`, in
      `launch` 0.9, runs the binary, with an empty environment, in `aiopsctl` alone.
    - The CI job `collector-validate` (`08` §5.1 L11) runs `agent check` on the whole input
      space of `04` §8 with the package that a host installs, fetched by its version and the
      SHA-256 of the register. Beside each switch on and off it checks no document at all, which
      a fleet serves by default, and each form of the fields of `host-logs`, and it holds what
      the agent read against the golden files of the templates, so each output of one is read.

## Note of 2026-12-23 at decision 88: the commands of the index are built

Status: dated note of 2026-12-23. What decision 88 and ADR-067 leave open is decided under the
owner's delegation of 2026-12-05. The commands are in `operations` 0.8, suite revision 26, cases
O60 to O66, and the row `command-index` joins the table of decision 30 and the consumers of
`operations`. The CLI spec gains:

| Command | Synopsis | Source |
|---|---|---|
| `index add` | `index add <name> <url> --key <file> --ids <pattern>[,...] [--require-attestations <type>[,...]]` | `08` §1.5; ADR-067 decisions 17 and 18 |
| `index compose` | `index compose [<dir>] [--out <file>] [--previous <document> --key <file>] [--against <version>=<dist.yaml>]... [--check]` | `07` §9, "Index"; ADR-067 decisions 15 and 16 |
| `index sign` | `index sign <document> --key <file>` | `07` §9; ADR-020 decision 48 |
| `index verify` | `index verify <document> --key <file> [--name <name>]` | `07` §9; ADR-067 decision 14 |
| `plugin search` | `plugin search [<query>] [--index <name>]` | `08` §1.5; ADR-067 decision 14 |
| `plugin install`, `inspect`, `verify` | each gains `[--index <name>]`, and `<spec>` may be `<id>@<version>` | `07` §9; ADR-067 decision 14 |

- **A spec of an index** is `<id>@<version>`. `<id>` alone, the newest version that is not taken
  down, is read as one only beside `--index`, since `acme/x` is also the relative path of a layout,
  and a script that installs one today must not reach an index tomorrow. A layout under a path of
  either form is written with `./` before it. `plugin gate` takes a reference or a layout, as the
  check of a third party's index runs it.
- **Two indexes that may list an id** need `--index`, whether or not both list it. Options: (a)
  that; (b) to fetch both, and to ask for the flag only where both list the id. Taken: (a). Under
  (b) an id that a private index does not list yet comes from the public one, which `00` §3.3 rules
  out, and what a command installs changes with a document that nobody on the site touched. An
  index with no pattern of the id is not asked, so the patterns of `trust.yaml` decide, and a site
  with one index for each owner never needs the flag.
- **`--key` takes the word `release`** in `index add`, `compose` and `verify`, as `trust.yaml`
  does; a file of that name is `./release`. A binary that carries no release key refuses it.
- **`--previous` is a file or a URL**, so the CI of an index follows the document that it serves.
  With none the serial is 1, and a file at `--out` is then refused: a serial that starts again
  locks every client out.
- **`--against` names the version of the release** beside its `dist.yaml`, which states none, and
  `compat` needs it. Alternative: a field `release` in the distribution manifest, a frozen contract
  that nothing else asks to change.
- **`compose` reads the artifact** of each version that the document before does not list, for its
  content paths, and holds it to the id, the version and the `manifestDigest` of the entry; with
  `--against` it gates the newest version of every plugin. The gate writes `gate-passed`, or
  `incompatible` for any denial, with a warning that names it; `suite-passed` and `failed` are of a
  run of the suites. An artifact that does not read is the finding `artifact`. What else a pull
  request is held to, ADR-067 gives to the checks of the index repository. They are built with its
  note of the same date on the index repository, which also has a new version refused where no
  release of `--against` admits it.
- **Findings go to stdout**, one line for each, and any but a warning ends with exit 1 and nothing
  written. `plugin search` prints what the indexes that verify list before the error of one that
  does not.
- **`index sign` refuses** a document that no client would read, one that expired among them.
- **What an index resolved is said** by `install`, `inspect` and `verify`: the version, its
  reference by digest, and a rename. The artifact there must be what the index lists, id, version
  and `plugin.yaml`; after that its own signature decides, as for any spec.
- `Operations` has `Resolve` too, the first step of the three commands without the artifact, for
  `plugin-index` (ADR-067 decision 4 has `aiopsctl` pull what an index names).
