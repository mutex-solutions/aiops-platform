### Upgrade notes

- **An older server refuses a `trust.yaml` with the fields `additions` or `confirmers`.** The chart and `prepare.sh` write `confirmers` where you
  name a `platform-admin`, so take the names out before you go back to an older version. See #66.

### Added

- **Who may sign a plugin, from the chart**: `kernel.trust` is a whole `trust.yaml`, which the server reads by its new flag `--trust` in place of the
  one in the volume. See #66.
