# External agent harness

`aiops/harness-external` runs the agents of a pillar on a process that you run: HolmesGPT 0.46.0. The process
has the loop. The platform keeps the rest: the read tools and who may use them, the caps, the transcript, the
end of a run, and the one way to a model.

**It is in no release yet.** Nobody has recorded what the process does at the six open points of ADR-003, and
one of them, that every model call goes to the address that the process is given, has to be seen before the
plugin ships. `test/spike/s8a/cassettes/CRITERIA.md` has the recording. Until then the plugins and their two
bundles are in the test distribution alone, and each point below that nobody has seen counts as answered by no.

## What it does

| Of a run | What becomes of it |
|---|---|
| Persona, operating rules, first message | Sent to the process, whose own prompt sections are off. The run keeps the digest of the first request that a model got, since nobody has seen that the texts arrive unchanged |
| Tools | They travel with each request (`tools: request`), and the process waits for each result. One call of an answer is made, and the model reads that it may ask for the others again. With `tools: facade` the process calls `tools-mcp-facade` at `/v1/tools` |
| Caps | The steps and calls are counted here over the whole run. At a cap, or at the wrap-up, what is pending is refused and one more request has no tools |
| Answer schema | It stands at the end of the first message as a text. A checker that finds no answer asks once more |
| Follow-up | The conversation is kept in the form of the process, and stays with this harness and its version |
| Cancel | The stream is closed, and the gateway ends what the process still asks |

A run goes to the default harness while this one is not there, and says so.

## Setup

1. Append `aiops-harness-external` to the bundles of the server profile, behind `aiops-base` and
   `aiops-selfhost`, and `aiops-harness-external-cli` to those of the profile `cli`. The first one also turns
   the HTTP surface of the gateway on, on the internal listener.
2. Give the internal listener a certificate that has the name by which the process reaches it, in `internalTLS` of
   the row `http-server`: `kernel-internal` in the chart, `kernel` in compose. The one that the kernel makes for
   itself is for this host alone. Then make the key of the process and its settings, as an administrator of
   the tenant:

       AIOPS_API_TOKEN=... aiopsctl harness setup --url https://localhost:8081 --ca ca.pem \
         --gateway-url https://kernel-internal:8081 --out harness-sidecar

   This writes `config.yaml`, `model_list.yaml` and `harness.env`. They hold the key: keep them as a secret. A
   second call makes a new key and voids the first.
3. Start the unmodified image, `docker.io/robustadev/holmes:0.46.0@sha256:bec9d14eea6a8890ba498c91ab47adcce3af9b6d0c6ee26d642d4e3e0df6218e`,
   with the entrypoint `python -u server.py`. It listens on port 5050.
   - In the chart, with the first two files in a Secret `harness-sidecar-files` and the variables in `harness-sidecar-env`:

         harnessSidecar:
           image: docker.io/robustadev/holmes:0.46.0@sha256:bec9d14eea6a8890ba498c91ab47adcce3af9b6d0c6ee26d642d4e3e0df6218e
           port: 5050
           entrypoint: [python, -u, server.py]
           envSecret: harness-sidecar-env
           files: {secret: harness-sidecar-files, path: /etc/aiops-harness}

   - In compose, set `AIOPS_HARNESS_SIDECAR_IMAGE`, `AIOPS_HARNESS_SIDECAR_DIR` to the directory of the files, and
     start the profile `harness-sidecar`.
4. Write the line of the process into `remote/sidecars.json` of the home of the site. The attempt is 32
   hexadecimal digits, and a new one for each start that the kernel has to notice:

       {"tableVersion": 1, "endpoints": [{"name": "harness-sidecar", "address": "harness-sidecar:5050", "attempt": "00000000000000000000000000000001"}]}

5. Select the harness for a pillar: `- {id: pillar-incident, config: {harness: harness-external}}`.

The row starts once the process says that it is the pinned release, that no toolset is on, and that its one
model is the entry of this tenant. Else it fails, and its reason says what differs. It asks again before each
run. Each tenant needs a process of its own.

## Config

| Field | Meaning |
|---|---|
| `tools` | `request`, or `facade` with the row `tools-mcp-facade` enabled and `harness setup --tools facade`. In the second way the loop of the process runs on by itself: the run ends at the ceiling of the gateway, with no last answer |
| `tier` | The tier of the models, `standard` unless you say another one here and in `harness setup --tier` |
| `native.toolsets` | The native mode: the toolsets that you enabled in the process, each with the names of all of its tools |
| `native.reads` | The permissions that a person needs to read all that the credential of the process reads |

**The native mode loses five fences.** The calls that the process makes with its own toolsets pass no filter of
the person, no gate on effects, no cap on an answer, no scrub and no audit. Each boot and each run says so. A
person who lacks one of `native.reads` is answered by the default harness. A call of a tool that is not in the
list ends the run, and the harness stays out of service until its row is loaded again.

## The fence of the process

The process has the network to the kernel and no other, so a setting that a new release adds finds no way out.
The chart and the compose file make that fence. For a process that you run in another way it is yours to make.

## Tests

The tests reach no process of the upstream. The far end is `internal/harnessreplay`, a loop in memory that was
written from the source of the pinned release, and `testdata/suite-*.cassette.jsonl` are the exchanges of the suite
of `harnesses` with that. No output of the upstream is in them. `testdata/sbom-*.spdx.json` list what the pinned
image holds, read from its layers by `scripts/image-sbom.py`. Nobody has run the plugin against the real process.
