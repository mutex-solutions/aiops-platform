# The Python SDK

`aiops-sdk` is the Python form of the plugin SDK: the decorators a plugin writes, the
manifest writer, `serve()`, the fixture, and the generated modules of each definition and
major.

The import package is `aiops_sdk/`, and `tests/` holds the tests that run under pytest.
The build files land with the interpreter of the Python job. No wheel, sdist, cache or
other build output is committed: `.gitignore` keeps these files out of the tree, and
`scripts/ci/hygiene.sh` refuses one that is tracked. The line cap counts the hand-written
Python alone, neither the tests nor the generated modules.

The directory is not a Go package: under `sdk/` its files would enter the zip of the Go
module that every author downloads (ADR-063 decision 18). Its scope is ADR-041, its
manifest ADR-048, and the checks over it ADR-054 decisions 37, 38 and 44.
