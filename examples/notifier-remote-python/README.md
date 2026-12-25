# Notifier Remote in Python

`example/notifier-remote-python` is a remote notifier in Python (ADR-066 decisions 7 and 12): it
contributes to the `notifiers` registry as remote code, in a process of its own, which
`python -m example_notifier_remote_python` starts, and listens on the gate `notify/pre-send`. It
writes each message as one JSON line to its standard output, and in the quiet hours of its config
it has every notice but the most severe wait. It is what `examples/notifier-remote` is in Go.

What a notifier receives and can do crosses once, in the spec of its registration, which the
method `registration_spec` returns. Every text that the plugin sees is scrubbed.

## Writing it

1. Run `aiops-sdk manifest ./`, which writes the whole of `plugin.yaml` from `plugin.toml`
   and the decorators of the package `example_notifier_remote_python`. Fill in the methods there: one per call
   of the registry, with the call's context and then one argument per request field.
2. Run `make python-env` in the repository. Copy the dependency wheels from the
   `WHEELHOUSE` and the `aiops-sdk` wheel from the `$(PYLOCAL)/wheelhouse` of its
   `Makefile` into `wheels/`. They are not committed: `.gitignore` keeps `wheels/` out
   of the tree.
3. Record the responses of the external system in `fixtures/`: the tests replay them, so
   they pass with the network off.
4. Run `aiopsctl plugin check ./` until it passes. It prints one line per failed obligation
   of the `notifiers` suite, with the obligation id, and that list is the work list.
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

    aiopsctl plugin start example/notifier-remote-python
    aiopsctl plugin enable notifier-remote-python:notifier-remote-python

## Permissions on the vendor side

None: the plugin calls no system. It needs no network and no secret.
