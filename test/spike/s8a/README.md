# The two spikes of S8a

`08` section 2.2 asks for two spikes, each with criteria that are written before anything is
measured. The commit that adds a `CRITERIA.md` is older than the first commit under `results/`.

| Spike | Directory | Decides | State |
|---|---|---|---|
| Tool calling and answer-schema adherence | [toolcall](toolcall/CRITERIA.md) | ADR-052 | Two models on one server, observed on 2026-12-23: [results](results/2026-12-23/README.md). **The second server is open, and the weights are not pinned** |
| Cassettes of the optional external harness | [cassettes](cassettes/CRITERIA.md) | The departures of ADR-051; ADR-003 | Criteria and recorder written; **nothing is recorded** |

## Tool calling: the command

The client is a test binary, so that it can run where the servers are reached. The address and the key come
from the environment: `S8A_BASE_URL`, with its `/v1`, and `S8A_HEADER_FILE`, a file with one
`Authorization` header, or unset for a server that asks for none.

```sh
go test -c -o toolcall.test ./test/spike/s8a/toolcall
./toolcall.test -test.run '^TestMeasureToolCalling$' -test.v -test.timeout 3h \
  -out "$PWD/test/spike/s8a/results/<date>" -combination <server and model>   # and -text-format
```

`-transcripts <file>` keeps what the model wrote, for a person to read; it is not committed.
