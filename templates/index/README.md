# A plugin index

This is the skeleton of the repository of a plugin index: one file for each plugin, written by pull
request and composed by CI into one signed document. A community or a site runs one of its own with
nothing but `aiopsctl`. The index of the project has the same entries, and is signed with the release
key in its main repository (`docs/plugin-index.md` there).

An index is for discovery. It says where the artifact of `<id>@<version>` is, and it gives that
artifact no trust: a site still verifies the publisher's signature, locks the digest and runs the
gate.

| File | What it is |
|---|---|
| `index.yaml` | The name of the index and how long a document is used |
| `index.pub` | The public key that verifies the document |
| `plugins/<owner>/<name>.yaml` | One plugin: its publisher, its texts and its versions |
| `releases/<version>/dist.yaml` | The signed manifest of the current release of the platform, and of the previous minor one |
| `.github/workflows/check.yml` | The checks of a pull request |
| `.github/workflows/release.yml` | Composes, signs and publishes the document |

## Starting an index

1. Copy this directory into an empty repository, take the suffix `.tmpl` off the two workflows, and
   name the index in `index.yaml`.
2. Make its key with `aiopsctl key generate index`. Commit `index.pub`. Put the content of
   `index.key` into the secret `INDEX_KEY` and its password into `INDEX_KEY_PASSWORD`, and commit
   neither.
3. Put the `dist.yaml` that the current release of the platform publishes at
   `releases/<version>/dist.yaml`, and that of the previous minor release beside it where there is
   one.
4. Have both workflows install the `aiopsctl` of that release, by version and digest.
5. Let nobody push to the branches `main` and `published` but the maintainers and `release.yml`,
   and merge only what passes `check`.

`release.yml` puts `index.json` and `index.json.sigstore.json` on the branch `published`. Serve the
two side by side over https, from any static host. An operator then adds the index, for the ids that
it may list:

    aiopsctl index add example https://plugins.example.com/index.json --key index.pub --ids 'acme/*'

## Listing a plugin

Pack, sign and push the plugin, and open a pull request with its file, `plugins/acme/connector-x.yaml`
for `acme/connector-x`:

    id: acme/connector-x
    publisher:
      id: acme
      keys:
        - |
          -----BEGIN PUBLIC KEY-----
          ...
          -----END PUBLIC KEY-----
    title: Acme connector for X
    description: Reads the logs of X.
    source: https://git.example/acme/connector-x
    support: {url: "https://git.example/acme/connector-x/issues"}
    versions:
      - version: 0.1.0
        artifact: oci://registry.example/acme/connector-x@sha256:...
        manifestDigest: sha256:...
        runtimes: []
        license: Apache-2.0
        requires: {definitions: {tools: ["0.1"]}}
        integrates: [{system: x, versions: ">=1 <2", tested: ["1.4.0"], credential: read-only, license: MIT}]
        attestations: [{type: "https://github.com/mutex-solutions/aiops-platform/attestation/conformance/v1", digest: "sha256:..."}]

`artifact` is what `aiopsctl plugin push` prints, and `manifestDigest` the SHA-256 of `plugin.yaml`.
The other fields are those of `plugin.yaml`, word for word. A digest that is wrong is refused with
the right one beside it. The same check runs on your machine:

    aiopsctl index compose . --check --against <version>=releases/<version>/dist.yaml

## What a pull request is checked for

| Check | It refuses |
|---|---|
| The format and the names | A field that the format does not have, a file that is not that of its id, a name or a title that breaks the naming rules, two plugins of one group, a published version that changed or is gone |
| The licences | A plugin, or a process that it drives, that is not under an open licence; recorded text of an MCP server whose licence is not stated or not open |
| The artifact | One that is not there, or whose `plugin.yaml` says something else than the entry; one that carries a plugin of the dashboard server |
| The signature | One that no key of `publisher.keys` made |
| The attestation | None, one of another artifact, or one that the entry does not state as it is |
| The gate | A new version that no release under `releases/` admits |

The rules of content are warnings where `index.yaml` does not say `project: true`, which the project
index alone does. The connector scenario is not run yet: the check says so.

A line `warning: ...: review: ...` refuses nothing and asks a person. Before a maintainer merges, the
publisher confirms a change of its keys, and somebody reads the list of tools that a row of
`aiops/tool-mcp` offers. Every file outside `plugins/` is the maintainers' own.

## Changing what is listed

- A published version stays and does not change. Take one down with `yanked: <why>`: a client skips
  it, and refuses it by name with that reason.
- A plugin that has a new id keeps its file, with `renamedTo: <owner>/<name>`, and gets a new one.
- A publisher that changes its key lists the new one beside the old one for as long as a version
  that the old one signed is offered.
- With each release of the platform, add its `dist.yaml` under `releases/`, remove the one that is
  no longer the previous minor, and raise the version of `aiopsctl` in the workflows. The next
  document then says of every plugin whether that release admits it: `gate-passed` or
  `incompatible`.
