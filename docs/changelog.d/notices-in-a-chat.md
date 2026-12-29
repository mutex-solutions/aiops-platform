### Added

- **Notices in the form of a chat service.** The webhook notifier has a preset for the incoming webhooks of Discord and of Microsoft Teams, and a template of JSON for any other service: `kernel.notices` of the chart takes `{preset: discord}`, `{preset: teams}` or `{template: …}` beside `true`, and `prepare.sh` takes `--notices-preset`. The default body is the same as before. See #30.

### Fixed

- **A site with no receiver of notices is quiet.** Where nobody receives a class of notices, no job is made and nothing is tried again; the log says so once for each class. An address that is set later counts from the next notice on. See #55.
- **A webhook that answers `Retry-After` with a fraction of a second** gets the time that it asks for. See #30.
