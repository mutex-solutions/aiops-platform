module github.com/mutex-solutions/aiops-platform/contrib/signal-ingest-sample

go 1.26.0

toolchain go1.26.8

require (
	github.com/mutex-solutions/aiops-platform/sdk v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/kernel v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/testkit v0.0.0
)

require go.uber.org/goleak v1.3.0 // indirect

replace (
	github.com/mutex-solutions/aiops-platform/sdk => ../../sdk
	github.com/mutex-solutions/aiops-platform/sdk/kernel => ../../sdk/kernel
	github.com/mutex-solutions/aiops-platform/sdk/testkit => ../../sdk/testkit
)
