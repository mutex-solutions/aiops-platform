# The restart runs of the five providers that the strict round changed

ADR-064 decision 40. The repair of the strict round changed `sql-postgres`, `durable`,
`kv-postgres`, `jobs-queue` and `events-outbox` after the [full runs](../restart/README.md) and
the two sets that follow them. Each of the five restarted in place 30 times under 100
operations a second once more, on commit `73f7c812`. **All five passed all seven bounds**, on a
host that others share.

| Provider | Verdict | Operations | Recovery, longest, ms | Last result, longest, s |
|---|---|---|---|---|
| `sql-postgres` | passed | 180000 of 180000 | 455 | 1.4 |
| `durable` | passed | 180000 of 180000 | 361 | 1.3 |
| `kv-postgres` | passed | 180000 of 180000 | 311 | 1.5 |
| `jobs-queue` | passed | 180000 of 180000 | 311 | 1.1 |
| `events-outbox` | passed | 180000 of 180000 | 308 | 2.0 |

No operation was lost, none started more than 50 ms late, and none had two results. The command,
the files and the limits of what they say are those of the full runs: the home, the database and
the objects were in memory, so nothing here tells of a disk. The five ran at the same time in the
same container of 128 logical CPUs, beside a full gate of this repository for ten minutes, and the
load average of the host was between 10 and 61. `invocation.json` cannot say whether the sources
are those of the commit; the tree was a fresh clone of it with one added script, which starts the
five runs. `jobs-queue` changed once more in the closing round, and
[`../restart-close/`](../restart-close/) has its run on that, with one of `events-outbox`.
