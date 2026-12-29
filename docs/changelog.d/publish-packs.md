### Added

- **A release publishes each data pack of `contrib/`** as a signed OCI artifact of its own, at the version of the pack. `packs.json` lists the addresses by digest, and `packs-<version>.tar.gz` holds the same artifacts for a site without a network.
