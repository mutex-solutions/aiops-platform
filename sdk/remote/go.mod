module github.com/mutex-solutions/aiops-platform/sdk/remote

go 1.26.0

toolchain go1.26.8

// sdk/testkit is required by the _test.go files only, for the mark of a test that is
// expected to fail (ADR-063 decision 29); sdk/kernel is in its graph.
require github.com/mutex-solutions/aiops-platform/sdk/testkit v0.0.0

replace (
	github.com/mutex-solutions/aiops-platform/sdk/kernel => ../kernel
	github.com/mutex-solutions/aiops-platform/sdk/testkit => ../testkit
)
