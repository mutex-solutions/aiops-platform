# Change log fragments

A pull request that changes the product adds one file here, `<slug>.md`, so that no two pull requests edit
`CHANGELOG.md`. The entries read as they will in the change log, under one or more of these headings:

```markdown
### Upgrade notes
### Added
### Changed
### Fixed
### Security

- **The update check.** A site hears of a newer version. See #12.
```

Tests, documents and CI alone need none. `scripts/ci/changelog.py check` reads the fragments.

**At a release**, a maintainer runs `scripts/ci/changelog.py join X.Y.Z YYYY-MM-DD` in the pull request of the
release. It writes the section of `CHANGELOG.md`, makes `docs/release-notes-X.Y.Z.md` from the same entries where
there is none, and removes the fragments. The maintainer then edits the notes for a reader of the release page, with
full links, and the release goes on as `.github/workflows/release.yml` says.
