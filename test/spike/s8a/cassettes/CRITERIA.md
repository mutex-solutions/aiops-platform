# Criteria: the cassettes of the optional external harness

Written on 2026-12-23. **Nothing is recorded.** The recording needs the image of the upstream, which
runs in a test harness alone and has not been run by this project. Until it is, each point below
counts as answered by no (ADR-003 decision 4), and what ADR-051 builds on that is safe.

The upstream is HolmesGPT at the tag 0.46.0, Apache-2.0. The requests and the settings here were
written from its source at that tag; a field that does not do what the source says is a finding, and
the recorder is then changed in a commit that says so.

## The setting

- The unmodified image, by digest, on a network that reaches the recorder and nothing else.
- Every native toolset off, and one enabled prompt section, `system_prompt_additions` (ADR-003
  decision 7).
- The model is a script inside the recorder, which speaks the OpenAI-compatible API. So the recording
  needs no accelerator, no key and no weights, and one script gives one answer. Three entries of the
  model list, `slot-a`, `slot-b` and `small`, have the one address and a key each.
- Before the first point the recorder asks `/api/info?detail=full`. It refuses another version than
  0.46.0 and any toolset that is enabled or failed.

## The six points

| # | Point (`08` section 2.2) | The script | Agrees when |
|---|---|---|---|
| 1 | Several paused tool calls in one iteration | The model asks for two tools of the client in one answer | One `approval_required` event names both, in the order of the model. After one request with both results, the next model request holds the call message and both results under their ids. The run ends with the model's text |
| 2 | `response_format` on a forced last step | After one paused call, a resume with no `frontend_tools` and with a schema | The model request that follows has no tools and has the schema unchanged, and the text of the model comes back unchanged |
| 3 | Whether closing the stream stops the upstream | A model answer that takes 20 s and then asks for a tool that does not pause; the client leaves after 2 s | The model request ends within 5 s of that (the grace of harness section 2.2), and no request of that run follows in the next 30 s |
| 4 | One base URL for every model call | A history above the context limit of `small`, so that the upstream has to compact it | The run ends with an answer, a compaction is announced by an event, and the recorder saw every model request, the one that summarises among them, on one path and under the key of `small`. **Beside it, by hand:** the log of the container names no other host that it tried |
| 5 | A virtual key per slot | Two runs at once, on `slot-a` and `slot-b`; the model answers when both have asked | Both were under way at once, each request carried the key of its slot, and each run ended with the answer of its slot |
| 6 | Whether the upstream's own prompt sections can be switched off | A persona and a first message | The first model request holds two messages, the persona and the first message, byte for byte |

What each answer decides is the table of ADR-003 decision 4. A point that ends in an error, or that the
recorder cannot judge, is a no and is recorded as such; it is not run again until it agrees.

## The record

`results/<date>/` gets one HTTP cassette for each point, with both sides of the upstream in the order
in which the requests ended, and `verdicts.json`. A cassette holds text of the upstream: the commit
that adds one adds its attribution line, the licence text and the entry in `NOTICE` (licence section
2.2) as well. The time box is one day of work; what is open after it stays a no.

Since 2026-12-25 `plugins/harness-external` is built on the answer no to each point. The recording is then copied to
`plugins/harness-external/testdata/readings/`, and a test of `dist` asks for the plugin in the release exactly where point 4
agrees (ADR-003 decision 11).

## The command

On a machine with a container engine that may pull the image. `192.0.2.0/24` is a range for
documentation, and here the range of a network that exists for the recording alone.

```sh
IMAGE=robustadev/holmes            # the image that the chart of the tag names; pull it by digest
DIGEST=sha256:...                  # of the tag 0.46.0; write it into the register entry first
docker network create --internal --subnet 192.0.2.0/24 --gateway 192.0.2.1 s8a-cassettes
docker run -d --name s8a-harness --network s8a-cassettes --ip 192.0.2.2 \
  --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges \
  -v "$PWD/test/spike/s8a/cassettes/config:/etc/holmes/config:ro" -e HOME=/tmp \
  -e MODEL_LIST_FILE_LOCATION=/etc/holmes/config/model_list.yaml \
  -e ENABLED_PROMPTS=system_prompt_additions -e ENABLED_BY_DEFAULT_TOOLSETS= \
  -e ENABLED_SCHEDULED_PROMPTS=false -e ENABLE_CONVERSATION_WORKER=false \
  --entrypoint python "$IMAGE@$DIGEST" -u server.py
S8A_HARNESS_URL=http://192.0.2.2:5050 go test -count=1 -timeout 20m -v \
  -run '^TestRecordCassettes$' ./test/spike/s8a/cassettes \
  -args -listen 192.0.2.1:8080 -out "$PWD/test/spike/s8a/results/<date>/cassettes"
docker logs s8a-harness            # read it for point 4
docker rm -f s8a-harness; docker network rm s8a-cassettes
```

If a toolset is still enabled, the recorder names it, and it goes into the configuration as
disabled before the recording starts again.
