### Changed

- **A question goes on when you leave.** A client that is cut off no longer cancels its run: `aiopsctl ask` prints the id of the run first, and `aiopsctl ask --cancel <run>` ends it. See #16.

### Fixed

- **A slow model gets time for its answer.** The time kept for the last request follows how long the requests of the run really take. See #14.
- **A question can follow a run that ended without an answer**, and goes on from what that run read. See #15.
