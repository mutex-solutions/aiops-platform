// SPDX-License-Identifier: Apache-2.0

// Command harness-remote is the process of example/harness-remote: it serves the Plugin of its package
// through sdk/remotehost, with the adapter of harnesses, which carries the runs, and those of llm and tools,
// whose callbacks they make, in the form that AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give, until a
// termination signal ends its context (ADR-061 decision 51). It exits 1 when Serve returns an error, and
// holds nothing else.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	harnessremote "github.com/mutex-solutions/aiops-platform/examples/harness-remote"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// version is the version of plugin.yaml; plugin check and the handshake catch a drift
// (G3-D17).
const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, harnessremote.Plugin, version, harnessremote.Manifest, remoteharnesses.Adapter, remotellm.Adapter, remotetools.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "harness-remote:", err)
		os.Exit(1)
	}
}
