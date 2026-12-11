// SPDX-License-Identifier: Apache-2.0

// Command echoer-remote is the process of example/echoer-remote: it serves the Plugin of
// its package through sdk/remotehost, with the generated adapter of echoers, in the form
// that AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give, until a termination signal
// ends its context (ADR-061 decision 51; ADR-041 decision 35, the addition of
// 2026-12-01). It exits 1 when Serve returns an error, and holds nothing else.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	echoerremote "github.com/mutex-solutions/aiops-platform/examples/echoer-remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// version is the version of plugin.yaml; plugin check and the handshake catch a drift
// (G3-D17).
const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, echoerremote.Plugin, version, echoerremote.Manifest, remoteechoers.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "echoer-remote:", err)
		os.Exit(1)
	}
}
