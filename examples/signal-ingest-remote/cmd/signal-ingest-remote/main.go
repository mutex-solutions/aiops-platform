// SPDX-License-Identifier: Apache-2.0

// Command signal-ingest-remote is the process of example/signal-ingest-remote: it serves the Plugin
// of its package through sdk/remotehost, with the adapter of signals, in the form that
// AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give, until a termination signal ends its context
// (ADR-061 decision 51). It exits 1 when Serve returns an error, and holds nothing else.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	signalingestremote "github.com/mutex-solutions/aiops-platform/examples/signal-ingest-remote"
	remotesignals "github.com/mutex-solutions/aiops-platform/sdk/remote/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// version is the version of plugin.yaml; plugin check and the handshake catch a drift
// (G3-D17).
const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, signalingestremote.Plugin, version, signalingestremote.Manifest, remotesignals.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "signal-ingest-remote:", err)
		os.Exit(1)
	}
}
