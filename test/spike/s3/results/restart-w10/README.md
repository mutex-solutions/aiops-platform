# The restart run of `events-outbox` after its batches changed

ADR-064 decision 40. The bound of a batch of `events-outbox` follows the disk since commit
`c0f2e602` (note of 2026-12-24 in ADR-064), after the [runs of the four changed
providers](../restart-w9/README.md). It restarted in place 30 times under 100 operations a
second once more, on that commit. **It passed all seven bounds**, on a host that others share.

| Provider | Verdict | Operations | Recovery, longest, ms | Last result, longest, s |
|---|---|---|---|---|
| `events-outbox` | passed | 180000 of 180000 | 318 | 1.7 |

No operation was lost, none started more than 50 ms late, and none had two results. The command,
the files and the limits of what they say are those of the [full runs](../restart/README.md): the
home, the database and the objects were in memory, so nothing here tells of a disk, and of the
longer batches least of all. A full gate of this repository ran beside it for ten minutes.
`invocation.json` cannot say whether the sources are those of the commit; the tree was a fresh
clone of it. The row changed once more in the strict round, and
[`../restart-strict/`](../restart-strict/) has its run on that.
