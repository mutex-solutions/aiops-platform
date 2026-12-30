# Write a plugin and publish it

This guide is for somebody outside the project who wants to write a plugin and have others install it. You need `aiopsctl` of the release
you build against, and the SDK of your language: the Go module `github.com/mutex-solutions/aiops-platform/sdk`, or `aiops-sdk` for Python.
You never need a kernel checkout. Every `aiopsctl` command below is one it really has, in the form its help prints. They exit 0 on success, 1 on a
denial, a failed step, `rebuild-required`, an interrupt or a failed boot, with the reason on stderr, and 2 on a usage error.

## Which kind fits

A plugin id is `<owner>/<name>`, each segment kebab-case. The owners `aiops` and `contrib` are reserved to the release pipeline, so your id uses
your own publisher id. `aiopsctl plugin new` writes a template for one of four registries — `commands`, `echoers`, `signals` and `stampers` — or
`connector`, the pack with no code. The remote and Python forms exist for `echoers`, `signals` and `stampers`.

| Kind | What it holds | Where it runs | How a site admits it |
|---|---|---|---|
| A pack, no code | Rows of instantiable first-party plugins, their config, content and fixtures; `runtimes: []` | No code of its own runs; its rows run first-party code under the pack's own secret scope | `plugin install`, then `plugin enable`; no rebuild and no instance to start |
| A remote plugin | One contribution in Go or Python, in a process of its own; `runtimes: [remote]` and an entrypoint | A container image the site's runtime runs | `plugin install`, `plugin start`, then `plugin enable`; no rebuild |
| In-process Go | A Go module in the server's process; `runtimes: [inproc]` | The server process itself | `plugin install`, which answers `rebuild-required`; the site builds a distribution that holds the module, then installs again |

In-process Go is trusted code, not a sandbox: it shares the server's address space, and a hosted site runs every third-party plugin remote. A pack
is the only kind that may hold a `content/` directory. `wasm` is a reserved value of `runtimes`: it validates, and the gate denies it.

## A pack with no code

```sh
aiopsctl plugin new connector acme/connector-x
cd connector-x
```

`plugin new` writes into `./connector-x`, the name of the id, and refuses a directory that holds files. It writes `plugin.yaml`, `bundle.yaml` with
one row per instantiable plugin of the release, `README.md`, `LICENSE`, `fixtures/README.md` and a CI workflow that runs the check. Then, in order:

1. Edit `plugin.yaml`: the title, the description, the source and the support. Keep the publisher, the license and the stability.
2. Delete from `bundle.yaml` the rows the system does not need. State the system in `integrates`, and the hosts and the secrets in `capabilities`,
   as the comments of `plugin.yaml` show.
3. Record the fixtures under `fixtures/`, as `fixtures/README.md` says. This needs the system's server and `aiopsctl` alone: no toolchain and no
   container runtime.
4. Run the check, then run it again until it passes:

```sh
AIOPS_SNAPSHOT=record AIOPS_RECORD_ENDPOINT=<the endpoint of the server> aiopsctl plugin check ./ --write
aiopsctl plugin check ./
```

The first run records the fixtures and writes the generated half of `plugin.yaml`, the `requires` of the rows; the second replays them. A fresh pack
fails step 5 with one line per failed obligation of the suites of the registries its rows feed; that list is the work list. When the suites pass,
step 8 runs the scenario of the pack: the server of the release boots the profile `aiops-only` with the pack and replays the recording, on the
PostgreSQL of `AIOPS_TEST_DSN` or on one that `aiopsctl` starts for it.

`contrib/pack-host-disk` and `contrib/pack-service-alerts` of this repository are two small working packs.

## A remote plugin

The remote form of `echoers` in Go:

```sh
aiopsctl plugin new echoers acme/echoer --runtime remote
cd echoer
aiopsctl plugin check --write ./
go mod tidy
```

`check --write` resolves the modules of the plugin into `go.mod` and `go.sum`, and writes the generated half of `plugin.yaml` and the generated tests
`zz_cycle_test.go` and `zz_tenants_test.go`; `go mod tidy` adds the modules of the tests. Then:

1. Fill in the stub under `internal/echo/`: every method returns `ErrNotImplemented` until it is written. A client of an external API is built on the
   injected dialer, and its credentials come from `secrets`, never from a log or a fixture.
2. Record the responses of the external system under `fixtures/`, so the tests replay them and pass with the network off.
3. Run `aiopsctl plugin check ./` until it passes. A fresh scaffold fails step 5 with one line per failed obligation of the suite of the registry;
   that list is the work list. Steps 1 to 6 need no container runtime. Step 7 packs the image on one; on a machine with none, step 7 is reported not
   run and no attestation is signed.
4. Run the smoke against the release you target:

```sh
aiopsctl plugin smoke ./ --against <release> --repository registry.example/smoke
```

`--against` names the release artifact, by digest, to build against. `--repository` names where smoke pushes the throwaway image and artifact of its
run, with no tag and no digest; it leaves them there, so name a repository that is kept for smoke. Smoke needs a container runtime, and passes when
every row of the test-only profile is ACTIVE or says what it waits for.

`plugin check`, `plugin pack`, `plugin verify` and `plugin smoke` take `--seed <file>`: for remote code, the tenant and the secrets of its callbacks,
as JSON in a file of mode 0600. A plugin whose callbacks read `kv`, `secrets` or `tenants` needs one; the site that boots holds none.

The Python form is `aiopsctl plugin new echoers acme/echoer --lang python`, and Python runs as remote code alone. It writes `plugin.toml` in place of
`plugin.yaml`; run `aiops-sdk manifest ./`, which writes the whole of `plugin.yaml` from `plugin.toml` and the decorators of the package, and fill in
the methods there. The image installs everything from the wheels of `wheels/`, which you fill, and nothing is fetched while it builds. The check
compares `plugin.toml` and `plugin.yaml` on every field. The working ones in this repository are `examples/stamper-remote` and
`examples/notifier-remote-python`.

## Describe the settings

Give each setting a short `title` and a `description` that tells an operator what to enter and what happens if they leave it blank. Give both to every
credential field and mark it as secret. In Go, put the metadata on the config struct:

```go
type Config struct {
    Endpoint string `title:"Service URL" description:"Base HTTPS URL of the service; this is required."`
    APIKey   string `title:"API key" description:"API key issued by the service; requests fail without it." aiops:"secret"`
}
```

Use `aiops:"tenant,secret"` on a tenant-writable `plugin.Volatile[string]`. In a Python config dataclass, use
`field(metadata={"title": "API key", "description": "API key issued by the service; requests fail without it.", "x-aiops-secret": True})`.
Regenerate `plugin.yaml` from the config type instead of editing `configSchema` by hand.

These annotations require a distribution that serves `pluginApi` 0.7 or later. `x-aiops-secret` is for a string that holds a credential, not a name
used to look one up. A marked value is hidden in settings, where only `${secret:<name>}` is accepted. The mark does not change what Git or host config
accepts. `plugin check` warns if a field name looks like a credential and lacks the mark. List an outbound address set in config under
`capabilities.network` as a JSON Pointer, for example `config:/endpoint`.

## What the checks mean when they fail

`aiopsctl plugin check` runs eight steps in order and stops at the first that fails; the steps after it are skipped. `--json` prints the report. A
step that did not run is not a failed step: where no step failed, the check exits 0 and the report names the step.

| # | Step | It fails when |
|---|---|---|
| 1 | Manifest | An unknown `manifestVersion` major or an unknown field, a publisher that differs from the owner of the id, a reserved owner, a missing or non-SPDX `license`, an unknown key, hook or stage, a deny-listed mark in an id, a title or a content path, or a config schema that uses the 0.7 annotations without 0.7 support |
| 2 | Manifest parity | The generated half, `requires` included, differs from what `plugingen`, `aiops-sdk manifest` or `plugin check --write` produces now |
| 3 | Static | An import of another plugin or of a `fake` outside tests, a vet finding, a config example that does not validate against the derived schema; for a pack, a content lint, among them a row with no digest of the recorded list and recorded text from a server whose licence is not open |
| 4 | Alone | The generated cycle or two-tenant test fails, or any test of the plugin under `-race`; for remote code the runner starts the entrypoint as a local process |
| 5 | Conformance | The suite of a definition the plugin provides or contributes to, or for a pack the registries its rows feed, fails in any runtime the manifest lists |
| 6 | Effects | A `tools` or `executors` contribution performs an undeclared write in the recording sandbox |
| 7 | Pack and verify | `plugin pack` with a throwaway key, then the signature verification and the gate: signature, attestation and manifest digest must agree. For remote code without a container runtime this step is reported not run, and no attestation is signed |
| 8 | Scenario | For a pack, the connector scenario fails |

## Sign and push

Signing is in key mode, an ECDSA P-256 key pair; there is no keyless form. Make the pair:

```sh
aiopsctl key generate author
```

This writes `author.key`, the private key with mode 0600, and `author.pub`, the public key with mode 0644, neither over a file that exists. The
password of the private key is the `AIOPS_KEY_PASSWORD` environment variable; it may be empty, and with the variable unset the command is a usage
error. The command prints the fingerprint of the key too, as `plugin sign` and `aiopsctl key show author.pub` do. Publish it in a place that is not
the registry, such as your web site: whoever is to trust the key compares the two, since no index vouches for a key. Then pack, sign and push, from
the plugin's directory:

```sh
aiopsctl plugin pack --out artifact
aiopsctl plugin sign --key author.key --out artifact
aiopsctl plugin push registry.example.com/acme/echoer --out artifact
```

- `plugin pack` writes the layout of the artifact, an OCI image layout, under `artifact/`: the manifest and the bundle, the module of in-process
  code, the content and the fixtures of a pack, the SBOM and the attestation, and for remote code the image, which it builds with the `docker`
  program of your PATH. It runs the suites. The version must be a tag a registry holds, `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`, so a version with build
  metadata is refused.
- `plugin sign` writes the signature and the attestation into the layout, each a referrer of the artifact. The signature is a Sigstore bundle in key
  mode, with no transparency-log entry and no timestamp; the attestation is an in-toto Statement of the conformance predicate.
- `plugin push` copies the artifact and its referrers to `<registry>/<repository>`, tagged with its version, and prints the address by digest:
  `oci://registry.example.com/acme/echoer@sha256:<digest>`. For remote code the image goes first, so the repository holds the image and the artifact
  together. The registry credentials are the Docker-format ones, in the file `$DOCKER_CONFIG` names, or `.docker/config.json` under the home.

The artifact goes to the registry you name. `plugin gate <spec> --against <dist.yaml>` runs the gate alone, with no kernel, against the signed
manifest of a release, so you can ask whether a release you do not run admits the plugin.

## How a site installs it

A site installs by the address `push` printed. The operator compares the fingerprint of the key with the one that you publish, and trusts the key
first:

```sh
aiopsctl key show author.pub
aiopsctl trust add author.pub --ids 'acme/*' --runtimes remote
```

`--ids` takes exact ids or `<owner>/*`, and never the owners `aiops` and `contrib`. `--runtimes` takes `inproc` or `remote`; with none, the key covers
packs only. The command appends to `trust.yaml` of the home, `$AIOPS_HOME`; the change applies at the next start. Then, on the site:

```sh
aiopsctl plugin inspect oci://registry.example.com/acme/echoer@sha256:<digest>
aiopsctl plugin install oci://registry.example.com/acme/echoer@sha256:<digest> --profile aiops-only
aiopsctl plugin start acme/echoer
aiopsctl plugin enable echoer:echoer --profile aiops-only
```

- `plugin inspect` fetches only the manifest and the bundle, and prints what they say: the digest, the id, the version, the runtimes, the rows with
  their config, the content paths and, for remote code, the image. It verifies no signer.
- `plugin install` verifies the signature, the trust policy, the gate and the attestation, then writes `plugins.lock` by digest and appends the
  artifact's bundle with its rows disabled; for a pack it unpacks the content under `content/<plugin id>/` of the home. It runs no third-party code.
  A site holds one digest of a plugin id: an install of another digest of an id a profile names is refused, and a new version arrives by
  `plugin remove` and `plugin install` again.
- `plugin start` starts the unit of the installed remote plugin and attaches the kernel container to its network. A pack and in-process code have no
  unit.
- `plugin enable` enables one row, whose id is `<name>:<row>`. While a remote instance does not answer the handshake, enable refuses, printing the
  exact command that starts it.

A site can re-run the suites of an artifact, and the scenario of a pack, with `plugin verify <spec>`; install never runs them.

What a site needs for a remote plugin, beyond the above:

- A container runtime on the site's machine: the `docker` program with its compose plugin and a daemon, rootful Docker or rootless Podman. Rootful
  Podman is refused for remote code.
- The runtime pulls the image with the registry credentials of the site, which the orchestrator holds and the kernel never does.
- The instance runs as its own user, `65532:65532`, with no capabilities and one read-only identity bind. `plugin start` renders the unit under
  `remote/units/<plugin id>/` and checks the network it names. The site user itself must not have the uid 65532.

For in-process code, install answers `rebuild-required` and prints the `dist.yaml` lines. The site builds a distribution that holds the module, signs
it and uses it, then installs again:

```sh
aiopsctl dist build <dist.yaml>
aiopsctl dist sign <image> --key <file>
aiopsctl dist use <image>
```

The image is signed by a key the site lists under `distributions` in `trust.yaml`.

## Get into an index

An index is for discovery only: it says where the artifact of `<id>@<version>` is, and it gives that artifact no trust. A site still verifies the
publisher's signature, locks the digest and runs the gate. An index is a Git repository with one file per plugin, written by pull request; its CI
composes the files into one document with a detached signature, and serves the two side by side over https. The skeleton of such a repository is
`templates/index/` of the project repository.

To list a plugin: pack, sign and push it, then open a pull request with `plugins/<owner>/<name>.yaml`. The file names the publisher and its keys, the
texts of the plugin and each version: the artifact by digest, which `plugin push` prints, the digest of `plugin.yaml`, the runtimes, the licence, the
`requires`, the `integrates` and the attestations. A published version stays and does not change; take one down with `yanked: <why>`. The same check
runs on your machine as on a pull request:

```sh
aiopsctl index compose . --check --against <version>=releases/<version>/dist.yaml
```

For a pack the check replays its scenario from the artifact, on the PostgreSQL of `AIOPS_TEST_DSN` or on one that `aiopsctl` starts for it.

An operator of a site adds the index, for the ids it may list:

```sh
aiopsctl index add example https://plugins.example.com/index.json --key index.pub --ids 'acme/*'
```

Then a plugin is found and installed by its id and version:

```sh
aiopsctl plugin search connector
aiopsctl plugin install acme/connector-x@0.1.0 --index example
```

`plugin search` verifies the signature of the document first. With `--index`, the spec `<id>@<version>`, or `<id>` alone for its newest version,
resolves in that index; where two indexes list one id, `--index` names the one, and a private index never falls through to a public one. The CI of
an index runs `aiopsctl index compose`, `aiopsctl index sign` and `aiopsctl index verify`. A document carries a serial and an expiry; a client
refuses a lower serial and an expired document.

The index of the project is [aiops-plugin-index](https://github.com/mutex-solutions/aiops-plugin-index). Its
[CONTRIBUTING.md](https://github.com/mutex-solutions/aiops-plugin-index/blob/main/CONTRIBUTING.md) says what an entry needs there, and
[the page of that index](../plugin-index.md) how a site adds it.

## Or give a pack to this repository

The project can keep a pack for you, under `contrib/` of this repository, by a pull request as [CONTRIBUTING.md](../../CONTRIBUTING.md) has it: with
signed-off commits and an entry for the change log. Its id is `contrib/<name>`, its directory is
`contrib/<name>`, and it has no `go.mod`. From `contrib/` of a checkout:

```sh
aiopsctl plugin new connector acme/connector-x --contrib
aiopsctl plugin check ./connector-x
```

`--contrib` puts `contrib` in place of the owner, so this writes `contrib/connector-x`; an id that names `contrib` itself is refused. Remove the
`.github/` that it writes: the CI of this repository checks the pack.

- Only the release key signs it. You run `plugin check` and `plugin pack`, which sign the replay with a throwaway key, and never `plugin sign`;
  `plugin verify` refuses the artifact until the release has signed it.
- CI replays each pack of `contrib/` (`make connector`).
- Each release checks, packs, signs and publishes the pack as an artifact of its own, at the version of its `plugin.yaml`. The file `packs.json` of
  the release has its address by digest. A published version does not change, so a pull request that changes the manifest, the bundle, the content or
  the fixtures raises `version`; otherwise the next release cannot be published.
- A site needs no `trust add` for it: `aiopsctl` of the release carries the key.

## Versions and what breaks a site

- The version is a Semantic Versioning 2.0.0 version with no leading `v`, such as `0.1.0`. It must also be a tag a registry holds, so `pack` and
  `push` refuse a version with build metadata or over 128 bytes.
- The manifest's `requires` states what the plugin needs: `pluginApi` for in-process code, the majors of `remoteProtocol` for remote code, and the
  definitions as `name: ["major.minor"]`. The gate denies a manifest a release does not admit. At a stable major a minor is additive. At major 0 a
  release serves the exact `pluginApi` minor, except that 0.7 also admits 0.6 because the new schema annotations are additive. For a definition,
  a release admits the minor it serves and older ones back to the definition's `compatibleFrom`, if set. A plugin on an incompatible minor is
  rebuilt or re-attested, and an index reports it `incompatible` until then.
- A site holds one digest of a plugin id. A new version arrives by `plugin remove` and `plugin install` again.
- In-process code always needs the rebuild chain; a remote plugin or a pack needs no rebuild.
- A yanked version is skipped, and refused by name with its reason.
- If a signer or an index starts to require an attestation it did not require before, what was installed without it is denied at the next boot.
  Install it again.
- Removing an index from `trust.yaml` detaches what came through it. To keep an artifact, install it by its OCI reference.

## What a plugin can never do

- A remote plugin cannot provide a key, isolate, mount children, register a route, a job handler or SQL, or join a transaction. It registers only
  with registries marked `contrib` and listens only on hooks marked remote, and its bundle holds exactly one row, of its own plugin.
- The bundle of an installed artifact may only insert rows, each disabled, of its own plugin or of a first-party plugin marked `instantiable`,
  setting no field but `id`, `plugin`, `roles`, `enabled` and `config`, and holding no `${env:}` or `${file:}` reference.
- A plugin imports the SDK and its own dependencies only, never another plugin or a `fake` outside tests. It holds no `init`, no package-level
  mutable state and no bare `go`, and it calls no `os.Setenv`, no `signal.Notify` and no default mux or registry. An outbound call goes through the
  injected dialer.
- A plugin reads only the secrets of its own scope, the tenant, the calling plugin and the name. No plugin reads another plugin's secret.
- The owners `aiops` and `contrib` are reserved to the release pipeline, and `trust add` refuses them. `allowUnsigned` covers no artifact whose
  manifest lists `remote`.
- `wasm` is denied by the gate.
- The kernel never launches a plugin process.
- In-process Go is not a sandbox: the gate, the bindings and the per-plugin database role stop a mistaken plugin, not hostile code. A hosted site runs
  every third-party plugin remote.
