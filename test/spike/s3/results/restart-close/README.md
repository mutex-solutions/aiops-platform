# The restart runs of two providers after the closing round

ADR-064 decision 40. The repair of the closing round changed how `jobs-queue` cancels running
jobs at a commit, with a column on its table of jobs, and `boot` records which plugins keep the
data of the home as each of them starts. `jobs-queue`, and `events-outbox`, which works through
it and cancels its jobs, each restarted in place 30 times under 100 operations a second once
more, on commit `4a777bad`. **Both passed all seven bounds**, on a host that others share.

| Provider | Verdict | Operations | Recovery, longest, ms | Last result, longest, s |
|---|---|---|---|---|
| `jobs-queue` | passed | 180000 of 180000 | 296 | 1.3 |
| `events-outbox` | passed | 180000 of 180000 | 317 | 2.0 |

No operation was lost, none started more than 50 ms late, and none had two results. The command,
the files and the limits of what they say are those of the [full runs](../restart/README.md): the
home, the database and the objects were in memory, so nothing here tells of a disk. The two ran at
the same time in the same container of 128 logical CPUs, beside a full gate of this repository and
the steps of the exit for ten minutes, and the load average of the host was between 12 and 49.
`invocation.json` cannot say whether the sources are those of the commit; the tree was a fresh
clone of it with one added script, which starts the two runs.
