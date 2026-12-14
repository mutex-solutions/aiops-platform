module github.com/mutex-solutions/aiops-platform/sdk/remotehost

go 1.26.0

toolchain go1.26.8

// sdk/remote, the protocol that the host serves; sdk/kernel, the kernel module that it
// runs inside the plugin process (ADR-063 decision 8); sdk, whose contrib definitions
// the adapters of sdk/remote stand for (ADR-063 decision 44); and gRPC and the message
// library of the remote protocol (ADR-063 decision 42). sdk/testkit, for the mark of a
// test that is expected to fail (ADR-063 decision 29), is required while a _test.go file
// marks one.
require (
	github.com/mutex-solutions/aiops-platform/sdk v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/kernel v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/remote v0.0.0
	github.com/mutex-solutions/aiops-platform/sdk/testkit v0.0.0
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
	github.com/mutex-solutions/aiops-platform/sdk/remote => ../remote
	github.com/mutex-solutions/aiops-platform/sdk/testkit => ../testkit
)
