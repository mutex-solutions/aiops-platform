// SPDX-License-Identifier: Apache-2.0

// Command prober is the process of the fixture acme/prober: its Apply calls the callback
// Echo of probe with "ping" and fails unless the answer is "ping", and it serves through
// sdk/remotehost in the form that AIOPS_REMOTE_LISTEN gives until a termination signal.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

//go:embed plugin.yaml
var manifest []byte

var plugin = kernel.Define(kernel.Plugin{ID: "acme/prober", Inject: []kernel.Dep{kernel.Need(probe.Key)},
	Apply: func(c *kernel.Context, _ any) error {
		ctx, cancel := context.WithTimeout(c.Std(), 2*time.Second)
		defer cancel()
		got, err := probe.Key.Of(c).Echo(ctx, "ping")
		if err == nil && got != "ping" {
			err = fmt.Errorf("the callback Echo answered %q, want %q", got, "ping")
		}
		return err
	}})

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, plugin, "0.1.0", manifest, wire.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "prober:", err)
		os.Exit(1)
	}
}
