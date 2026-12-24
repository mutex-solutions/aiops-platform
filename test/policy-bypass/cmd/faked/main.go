// SPDX-License-Identifier: Apache-2.0

// Command faked is the server that attempt 12 of test/policy-bypass builds: the test binary with a fake
// in its package graph, the floor of sdk/def/approval that a test scripts. It carries the signed
// manifest of the file that AIOPS_TEST_SIGNED names, which lists that package, as the builder would
// have written it if it did not refuse the graph.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	_ "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0/fake"
	testdist "github.com/mutex-solutions/aiops-platform/test/dist"
)

func main() {
	d, err := testdist.Distribution()
	if err == nil {
		d.Signed, err = os.ReadFile(os.Getenv("AIOPS_TEST_SIGNED"))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(boot.ExitInternal)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	os.Exit(serve.Run(context.Background(), "aiops-test", serve.Env{
		Args: os.Args[1:], Getenv: os.Getenv, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Signals: sigs,
	}, d))
}
