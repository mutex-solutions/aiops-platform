### Upgrade notes

- To install through the server from a registry on a private address, name it first: `--registry` of `prepare.sh`, `kernel.registries` of the chart, or `registries` in the config of `plugin-manager`. Until then such an install is refused, with this setting in the answer. The exact authority of an index that the operator's `trust.yaml` names is also permitted. Existing installations continue to run.

### Added

- Server pulls can use a registry's pull-only Docker `config.json`. Name the registry with `--registry` on Compose, by the path of its credential file, or `kernel.registries` on Helm, by the name of an existing Secret and its key, `.dockerconfigjson` by default.
