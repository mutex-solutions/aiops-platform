# The cross-plugin transaction, measured

ADR-064 decision 25 asks for two numbers on the typed surface, under the protocol that
[the S0 criteria](../../../../docs/design/s0-spike-criteria.md) froze in sections 4 and 5:

| Metric, at 500 transactions a second | Bound |
|---|---|
| Entry of the jobs role and its restoration | p99 at or below 2 ms |
| The complete caller transaction | p99 at or below 25 ms |
| Partial commits, reads and writes across scopes, unauthorised schema writes, leaked settings | none |

## The command

On the dedicated host, with a PostgreSQL 16.15 server that nothing else uses and
`AIOPS_TEST_DSN` naming a superuser on it:

```sh
GOMAXPROCS=8 go test -count=1 -timeout 82m -run '^TestMeasureS3$' ./test/spike/s3/onetx \
  -args -repetitions 10 -warmup 30s -window 120s -rate 500 -out "$PWD/test/spike/s3/results/<date>"
```

The values are the defaults. Ten repetitions of two arms take about 52 minutes. Without `-rehearsal`
the command refuses a binary with the race detector, another `GOMAXPROCS`, a smaller run,
another rate, `fsync`, `synchronous_commit` or `full_page_writes` off, and data in memory.
With `-rehearsal` it runs anywhere and at any size, and its result is no evidence;
`measure-s3.yml` does that on a hosted runner. `-out` is a new directory, relative to the
package when it is not absolute.

## What runs

Each repetition of each arm has a fresh database with `sql-postgres`, `sql-platform`,
`durable`, `kv-postgres`, `jobs-queue` and `events-outbox` on it, all real. The arms alternate
in order. Arrivals come on their schedule whatever became of the ones before, for two
tenants, on a pool of eight connections and at most 32 transactions at once. One transaction
is a typed insert, `jobs.EnqueueTx` (which is River's `InsertTx`), `events.EmitTx`, `kv.SetTx`
and the insert of a `sqlDriver` participant that stands for `audit` until S5.

- **protected**: the four participants each enter their role and give the caller's back,
  which is eight round trips. The one of `jobs-queue` is timed where it happens, around the
  insert, so the measurement adds no statement to the transaction.
- **cost-control**: the same providers and statements on another database, where the caller's
  role may make all five writes and no participant switches. Its role switches are what the
  difference between the arms shows; it is held to no isolation.

Latency runs from the scheduled arrival, with the wait for a slot. An attempt that fails, or
ends after 5 s, counts in the quantiles as slower than any that did not fail. The jobs of the
transactions are worked while the load runs. The event has no subscriber: the relay hands the
events of a tenant on one after the other, at a rate that ADR-064 decision 40 bounds, and this
run asks only whether each is in the outbox.

After the window every acknowledged id has to be there within 30 s: its five rows once each,
of its own tenant, and its job completed. Ten times a second, a probe tries a way out of the
caller's scope with raw SQL, which no plugin has, and counts only the refusal that it expects:
`42501`, no row, or a clean session on a connection that comes back from the pool.

## The files

- `record.json`: the settings, the revision, the hash of the binary, the preflight of the
  host and of the server, and why the run is no evidence, if it is none. It names no host,
  user or path.
- `runs.jsonl`: one line for each repetition of an arm, written as it ends. `outcomes` is of the
  window and `ledger` of the warm-up too, with the two transactions that open a run. `warm_up`
  counts what became of the arrivals before the window, which no bound holds, so
  `whole` is those two and every arrival that committed. The output of the command says why the
  first twenty that did not commit in time failed.
- `summary.json`: both arms over all their repetitions, the overhead, and the verdict:
  `pass`, `fail`, `repeat` when the host throttled or swapped or the throughput varied by
  more than 10 per cent, or `rehearsal`. Commit the three files whatever the verdict says.
