# The restart runs of the four providers that changed after the full ones

ADR-064 decision 40. The review of the ninth wave changed `jobs-queue`, `events-outbox`,
`kv-postgres` and `limiter` after the [full runs](../restart/README.md). Each of the four
restarted in place 30 times under 100 operations a second once more, on commit `72689864`.
**All four passed all seven bounds**, on a host that others share. `events-outbox` changed once
more after it, and [`../restart-w10/`](../restart-w10/) has its run on that code. The strict round
changed three of the four again, and [`../restart-strict/`](../restart-strict/) has their runs;
`limiter` has the code that ran here.

| Provider | Verdict | Operations | Recovery, longest, ms | Last result, longest, s |
|---|---|---|---|---|
| `jobs-queue` | passed | 180000 of 180000 | 302 | 1.4 |
| `events-outbox` | passed | 180000 of 180000 | 308 | 1.9 |
| `kv-postgres` | passed | 180000 of 180000 | 314 | 1.5 |
| `limiter` | passed | 180000 of 180000 | 310 | 1.5 |

No operation was lost, none started more than 50 ms late, and none had two results. The command,
the files and the limits of what they say are those of the full runs: the home, the database and
the objects were in memory, so nothing here tells of a disk. The four ran at the same time in the
same container of 128 logical CPUs, beside a full gate of this repository, and the load average
of the host was between 10 and 47. `invocation.json` cannot say whether the sources are those of
the commit; the tree was a fresh clone of it with one added script, which starts the four runs.
