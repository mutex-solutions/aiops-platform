module github.com/mutex-solutions/aiops-platform/sdk/remote

go 1.26.0

toolchain go1.26.8

// sdk/kernel, whose errors cross the boundary (ADR-041 decision 10); sdk, whose contrib
// definitions the generated adapters under def/ stand for (ADR-063 decision 44); gRPC and
// the message library of the remote protocol (ADR-063 decision 42); and sdk/remotehost,
// which the cross tests of the kernel side alone require, a module cycle for tests only
// (ADR-063 decision 43, its note of 2026-11-30). sdk/testkit is for tests alone too: the
// kernel in which the fakes of the bound keys stand (ADR-063 decision 43, its note of
// 2026-12-23), and the mark of a test that is expected to fail (decision 29). So are
// the OTLP messages, which the cross tests read of what sdk/remotehost sends.
require (
	github.com/mutex-solutions/aiops-platform/sdk v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/kernel v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/remotehost v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/testkit v0.0.0
	go.opentelemetry.io/proto/otlp v1.10.0
	google.golang.org/grpc v1.82.1
	google.golang.org/protobuf v1.36.11
)

// The modules that the packages of gRPC reach, at the versions of the build list of the
// root module rather than the older ones that the go.mod of gRPC names, so that every
// module of the repository selects one version of each (ADR-054 decisions 6 and 28).
require (
	golang.org/x/net v0.59.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260523011958-0a33c5d7ca68 // indirect
)

replace (
	github.com/mutex-solutions/aiops-platform/sdk => ../
	github.com/mutex-solutions/aiops-platform/sdk/kernel => ../kernel
	github.com/mutex-solutions/aiops-platform/sdk/remotehost => ../remotehost
	github.com/mutex-solutions/aiops-platform/sdk/testkit => ../testkit
)
