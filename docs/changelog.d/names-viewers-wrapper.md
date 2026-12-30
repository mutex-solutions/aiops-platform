### Added

- **Two sites can share one PostgreSQL server**: `global.database` of the chart and the options of `secrets.sh` name the databases, the logins and the prefix of the roles. See #23.
- **`kernel.people.viewers`** of the chart, and `prepare.sh --viewer` with Compose, name people who only read. See #29.

### Fixed

- **The chart as a dependency of another chart** no longer starts the rollout operator of the logs store. The install page has an example. See #33.
