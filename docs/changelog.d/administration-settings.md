### Upgrade notes

- **Before enabling administration**, move credentials stored as ordinary settings to the secret store and replace them with `${secret:<name>}` references. Older schemas may not mark credentials, and the settings page shows unmarked values. Upgrade all servers sharing the profile before saving, and `aiopsctl` too where it renders that profile: older versions reject `set`. Before rolling back, restore patches that the older version can read. See [Plugin settings](docs/install/web.md#plugin-settings).

### Added

- **Plugin settings and secrets in the web interface.** A `platform-admin` can edit settings of added plugins and bundles, see which layer sets each field, and get patch lines for settings held in Git. A `tenant-admin` can supply or remove plugin secrets on a separate page that shows names and destinations, never stored values. Editing the settings of a plugin with a stored secret takes both roles.
- `connect.sh --secrets` also takes a file `<owner>/<plugin>/<name>`, for a plugin that is not of `aiops`.
