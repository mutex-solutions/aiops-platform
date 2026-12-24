module github.com/mutex-solutions/aiops-platform/sdk

go 1.26.0

toolchain go1.26.8

require github.com/mutex-solutions/aiops-platform/sdk/kernel v0.0.0

// pgx v5 enters the SDK with sqlDriver and migrationSql (ADR-064 decision 22).
require github.com/jackc/pgx/v5 v5.11.0

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

// sdk/testkit is required by the _test.go files only (07-c4-plugin-sdk.md:28,
// :1407). No non-test package of this module imports it, so go list -deps ./...
// does not list it.
require github.com/mutex-solutions/aiops-platform/sdk/testkit v0.0.0

replace (
	github.com/mutex-solutions/aiops-platform/sdk/kernel => ./kernel
	github.com/mutex-solutions/aiops-platform/sdk/testkit => ./testkit
)
