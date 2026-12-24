# The full restart runs of S3

ADR-064 decision 40: each infrastructure provider of S3 restarts in place 30 times under 100
operations a second. **All 13 passed all seven bounds, on a host that others share.** A run on
a dedicated host is owed before the release 0.1.0, beside that of
[ADR-045](../../../../../docs/adr/ADR-045-cross-plugin-transaction.md). It takes a
directory of its own, which `S3_RESTART_RESULTS` names, since no run overwrites another.

`<provider>.jsonl` is the report of one provider: its baseline, each cycle, and at the end the
bounds and the times. `invocation.json` has the commit, the binary, the settings of the
database, and for each provider the preflight of the host and what disturbed the run.
`test/infra/doc.go` describes the command, which was, for each provider in a process of its own:

```sh
GOMAXPROCS=8 make s3-restart-full PROVIDER=<provider>
```

| Provider | Verdict | Operations | Recovery, longest, ms | Last result, longest, s |
|---|---|---|---|---|
| `sql-postgres` | passed | 180000 of 180000 | 415 | 1.2 |
| `sql-platform` | passed | 180000 of 180000 | 375 | 1.2 |
| `durable` | passed | 180000 of 180000 | 368 | 1.2 |
| `kv-postgres` | passed | 180000 of 180000 | 300 | 1.7 |
| `jobs-queue` | passed | 180000 of 180000 | 310 | 1.5 |
| `events-outbox` | passed | 180000 of 180000 | 316 | 1.8 |
| `secrets` | passed | 180000 of 180000 | 289 | 4.3 |
| `kek-local-file` | passed | 180000 of 180000 | 319 | 1.9 |
| `limiter` | passed | 180000 of 180000 | 296 | 8.4 |
| `blob-s3` | passed | 180000 of 180000 | 297 | 3.2 |
| `http-server` | passed | 180000 of 180000 | 969 | none: its operations are requests |
| `telemetry` | passed | 180000 of 180000 | 305 | 4.7 |
| `tenant-handle` | passed | 180000 of 180000 | 381 | 3.8 |

The recovery is that of the longest cycle, and the last result is counted from the recovery or
the acknowledgement; the bounds are 5 s and 30 s. No operation was lost, none started more than
50 ms late, and none had two results.

## The commit

The runs were made on commit `24901b3f`, as `invocation.json` says, and decision 40 asks for the
exit commit. Since then:

- **The harness** changed in two places that no run here needed. `Cut` leaves a ledger of the
  size of what stays, which makes the process of the driver smaller at bound 6, and the case
  reads the file system of the database in CI. No bound, rate or time changed, and
  `dist/limits.yaml` changed in its comments alone.
- **The review of the ninth wave changed providers**: how `jobs-queue` cancels a job that runs,
  with a queue of its own for it, how a delivery of `events-outbox` takes over from the one
  before it, and the check of a key in `kv-postgres` and of a name in `limiter`.
- **The strict round changed five**: when a job that `jobs-queue` cancels ends, how
  `events-outbox` goes on after a clean stop of another process, what `sql-postgres` says of a
  row that waits, how `durable` answers a purge without a leadership, and the order of two
  checks in `kv-postgres`.
- **The closing round changed `jobs-queue` once more**: the order in which a commit locks the
  jobs that it cancels.
- **Code that the rows share** changed too. The catalog of `sql` refuses an operation with two
  filters on one column, which no provider has, or it would not start; the driver of `sql` has
  another text for a refused password; and `boot` records which plugins keep the data of the
  home, since the closing round from when each starts. Each later set has all 13 rows on the
  code of its commit.

So the verdicts hold by their own code for the packages of seven providers: `sql-platform`,
`secrets`, `kek-local-file`, `blob-s3`, `http-server`, `telemetry` and `tenant-handle`. For the
others, and for the site as a whole, [`../restart-w9/`](../restart-w9/) has a run of `limiter`
and of three that changed again, [`../restart-w10/`](../restart-w10/) one of `events-outbox` on a
change of its batches, and [`../restart-strict/`](../restart-strict/) one of each of the five on
the code of the strict round, and [`../restart-close/`](../restart-close/) one of `jobs-queue` and
`events-outbox` on that of the closing round. The run on a dedicated host, which is
owed before 0.1.0, is one of all 13 on the commit of the release.

## The host

- **It is shared.** A server with 224 logical CPUs. The runs had a container with 128 of them
  and 450 GiB, together with the builds and tests of this repository, whose gates ran beside
  it. Every report says so.
- **Seven providers ran at the same time, and then six**, each with a PostgreSQL 16.15 and an
  object store of its own. The load average of the whole host was between 21 and 107, with a
  mean of 49 and of 40 in the two halves.
- **Nothing waited for a disk.** The home, the database and the objects were in memory.
  `fsync` and `synchronous_commit` were on, but a flush of the log cost nothing. So these runs
  say nothing of a slow disk; the note of ADR-064 on acknowledgements in batches has what was
  measured there with a wait added to each flush.
- **The noise rule** of the S0 criteria asks for no repeat: no period was throttled and no
  page was swapped while a provider ran.
- `invocation.json` cannot say whether the sources are those of the commit, since the container
  answers no `git status`. The tree that was sent there had no change.

## Runs that are not here

Two sets came before this one, on earlier commits of the same day, with the load and the
bounds as they were before the review of the seventh wave. In the first, of five providers,
`http-server` failed bound 3, since one of its 180,000 operations started more than 50 ms late.
In the second, of 13, `sql-postgres`, `http-server` and `durable` failed it in the same way,
with one, six and one operations, in the four minutes in which other work took the load average
of the host from 26 to over 160. A late start is of the machine and not of the provider, but
the bound is strict and has no allowance. No other bound failed in either set, and the other
providers passed.
