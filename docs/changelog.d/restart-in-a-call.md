### Fixed

- **A restart in the middle of a write no longer reports the change as failed.** Where the row of an executor ended just before its write or cut it, the change was `failed` with `inactive context`, and people were asked to approve a rollback. Nobody knows then whether the write is there, so the change is `uncertain` with `executor_lost` now, and nothing rolls back. It was never applied twice.
