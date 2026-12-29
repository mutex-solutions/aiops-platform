### Upgrade notes

- **A plugin of your own that provides `secrets`** has one method more to bring, `PutIfAbsent`. One that only uses `secrets` runs as it is.

### Fixed

- **The first texts of a new tenant no longer fail on a busy database.** Several at once agree on the salt of their pseudonyms at the first write, in place of waiting for each other. A tenant whose first text was cut off by a stop of the process keeps the salt that it had begun with.
