### Added

- **`kernel.model.apiKey`** names a Secret with the key of the model, so no run of `connect.sh` hands it over. See #22.
- **The install page lists every Secret of the chart** with its keys, its form and what a change needs, for a site whose Secrets come from GitOps or an external store. The service tokens are still made by a person. See #21.
- **`kek-key` may be the text of the key in base64**, for a store that takes text alone. See #21.
