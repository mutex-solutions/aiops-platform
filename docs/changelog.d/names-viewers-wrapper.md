### Added

- **Separate PostgreSQL names for each site** let two installs share a server. See #23.
- **Viewers by claim `sub`** can be named in the chart and Compose installers. See #29.

### Fixed

- **The logs store's rollout operator stays off** when the chart is a dependency of another chart. See #33.
