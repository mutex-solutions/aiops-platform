// SPDX-License-Identifier: Apache-2.0

// Command notifier-remote is the process of example/notifier-remote: it serves the Plugin of its
// package through sdk/remotehost, with the adapter of notifiers, which carries the registration of
// the notifier and that of the listener, in the form that AIOPS_REMOTE_LISTEN and
// AIOPS_REMOTE_CREDENTIALS give, until a termination signal ends its context (ADR-061 decision 51).
// It exits 1 when Serve returns an error, and holds nothing else.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	notifierremote "github.com/mutex-solutions/aiops-platform/examples/notifier-remote"
	remotenotifiers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// version is the version of plugin.yaml; plugin check and the handshake catch a drift
// (G3-D17).
const version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, notifierremote.Plugin, version, notifierremote.Manifest, remotenotifiers.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "notifier-remote:", err)
		os.Exit(1)
	}
}
