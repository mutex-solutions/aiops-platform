// SPDX-License-Identifier: Apache-2.0

// Command aiops-contrib is the server binary aiops with a wider module table, which adds
// the in-process plugins under contrib/ (dist/contrib): the same launcher, limits, bundles
// and profiles, with the rows of each of those plugins disabled until an operator enables
// one (08-profiles-roadmap-adrs.md section 1.5). The release image is built by the
// builder from dist/contrib.yaml. It links no test plugin and no fake, as cmd/aiops, and
// serves the network allow-list of a remote plugin and shows the request of the update check in
// the same way.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist/contrib"
	"github.com/mutex-solutions/aiops-platform/internal/egress"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "egress" {
		ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		os.Exit(egress.Run(ctx, os.Args[2:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "update-check" {
		if err := updatecheck.Describe(os.Stdout, os.Getenv); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(boot.ExitInternal)
		}
		return
	}
	reg, signed, lim, err := contrib.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(boot.ExitInternal)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	os.Exit(serve.Run(context.Background(), "aiops", serve.Env{
		Args: os.Args[1:], Getenv: os.Getenv, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Signals: sigs,
	}, serve.Distribution{Registry: reg, Signed: signed, Limits: lim, Shipped: contrib.Shipped()}))
}
