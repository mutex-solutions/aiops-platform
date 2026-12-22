module github.com/mutex-solutions/aiops-platform/sdk/testkit

go 1.26.0

toolchain go1.26.8

require (
	github.com/jackc/pgx/v5 v5.11.0
	github.com/mutex-solutions/aiops-platform/sdk v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/kernel v0.0.0
	go.uber.org/goleak v1.3.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace (
	github.com/mutex-solutions/aiops-platform/sdk => ..
	github.com/mutex-solutions/aiops-platform/sdk/kernel => ../kernel
)
