### Added

- **The first `platform-admin` of a site**, who may manage plugins: name them in `kernel.people.platformAdmins` of the chart or with
  `--platform-admin` of `prepare.sh`. Nobody has the role by default, by a group or by an upgrade. Who leaves the list loses it at the next
  start, but the last one stays until there is another one. See #66.
- **A refused page of the web interface says who can open it**, and gives a link to send. See #66.
