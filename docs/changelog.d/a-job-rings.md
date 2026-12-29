### Changed

- **An alert is in its incident sooner.** A job starts within about a tenth of a second of its commit, where it waited for up to a second, and the way from a webhook to the incident has two of them. Each process that works jobs holds one more connection to PostgreSQL for it.
