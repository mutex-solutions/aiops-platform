# Stamper Remote

`example/stamper-remote` is the remote Python example of the S2b test release (G4-D23): it
contributes to the `stampers` registry as remote code, in a process of its own, which
`python -m example_stamper_remote` starts. Its stamp is what `examples/stamper` stamps in
Go, the name of its config and the CRC-32 of the body, so the two examples answer alike.

`aiopsctl plugin new stampers example/stamper-remote --lang python` wrote it from the
template, and its stubs are filled.

## Writing it

1. Run `aiops-sdk manifest ./`, which writes the whole of `plugin.yaml` from `plugin.toml`
   and the decorators of the package `example_stamper_remote`. Fill in the methods there: one per call
   of the registry, with the call's context and then one argument per request field.
2. Fill `wheels/`: the wheels that `constraints.txt`, `requirements.txt` and
   `requirements-test.txt` install, which for this repository are the shared wheelhouse of
   the interpreter and the `aiops-sdk` wheel of the checkout (the `WHEELS` and `SDK_WHEEL`
   variables of its `Makefile`). They are not committed: `.gitignore` keeps the directory
   out of the tree.
3. Record the responses of the external system in `fixtures/`: the tests replay them, so
   they pass with the network off.
4. Run `aiopsctl plugin check ./` until it passes. It prints one line per obligation of the
   `stampers` suite, with the obligation id, and that list is the work list.
5. Run the plugin's own test, which runs the same suite through the fixture:
   `pytest tests`, with `AIOPSCTL` naming the aiopsctl it checks against.

## The image

`Containerfile` builds the image of the plugin on the base image of the Python plugin
image, named by the digest of its linux/amd64 manifest, and installs everything from
`wheels/`: the run-time pins under their hashes, then `aiops-sdk` with its dependencies
found in the same directory, then `pip check` (ADR-054 decisions 32 and 50). Nothing is
fetched while it builds, so a plugin builds where no index is reachable, and every
third-party file is checked against `constraints.txt`.

`aiopsctl plugin check` packs the image at step 7 on a container runtime; on a machine with
none, step 7 is reported not run, and no attestation is signed. `aiopsctl plugin smoke`
pushes the image and the artifact of its run to the repository that `--repository` names,
and leaves them there: name a repository that is kept for smoke.

## The row

`bundle.yaml` inserts one row, disabled. Once the plugin is installed and started, enable
it: `plugin start` runs its unit, and the enable of a row whose unit never started is
refused.

    aiopsctl plugin start example/stamper-remote
    aiopsctl plugin enable stamper-remote:stamper-remote

## Permissions on the vendor side

State here the permissions that the plugin needs on the system it calls, and the versions
of it that the fixtures were recorded against.
