### Upgrade notes

- **A person who is no longer in the configuration loses the role.** The first start after the upgrade takes a role from everybody whom an earlier configuration named and today's does not, also where the same person was given that role by hand. See `docs/adr/ADR-071-people-sign-in.md`.

### Added

- **`aiopsctl login`, `logout`, `whoami` and `token`**: sign in to a site with a browser, with no token to paste. See #51.
- **Roles by the groups of the issuer**, in `kernel.people.groups` of the chart. See #50.
