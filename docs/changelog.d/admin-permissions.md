### Changed

- **The plugin manager now checks `platform.plugins` itself**, on reads too, and refuses a call with no caller. The directory and the secret store
  check who may change tenant roles, platform users and secrets, even where a route misses the check. A write with no caller stays config of the
  site. A provider of one of these three definitions attests its new suite revision. See #66.
