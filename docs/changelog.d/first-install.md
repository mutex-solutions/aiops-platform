### Added

- **`podAnnotations`** adds annotations to every pod of the chart. See #27.
- **A notice before the certificate of the gateway ends**, 30 days ahead, with the command that renews it. See #20.
- **The public address answers at `/`** with a small page that says what runs there. See #17.

### Fixed

- **The gateway waits for its first configuration** in place of restarting until it is there. See #24.
- **The dashboards know the major version of their PostgreSQL**, by `global.database`. See #25.
- **The install page** says which PostgreSQL was tried and where `bootstrap.sql` is, and names an ingest token that the site keeps. See #18 and #19.
