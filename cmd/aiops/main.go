// SPDX-License-Identifier: Apache-2.0

// Command aiops is the server binary: the launcher (boot) and the module table of
// the release distribution (dist), with its shipped bundles and profiles, which a file
// of the home overrides (ADR-060 decision 27). It must never link a test plugin or a fake
// (07-c4-plugin-sdk.md:47); test/dist/cmd/aiops-test is the separate binary that does.
// With egress as its first argument it is the network allow-list of a remote plugin
// instead (internal/egress; ADR-047, addition of 2026-12-23), and with update-check it prints
// the request of the update check and sends nothing (ADR-069 decision 6).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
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
	reg, signed, lim, err := dist.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(boot.ExitInternal)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	os.Exit(serve.Run(context.Background(), "aiops", serve.Env{
		Args: os.Args[1:], Getenv: os.Getenv, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Signals: sigs,
	}, serve.Distribution{Registry: reg, Signed: signed, Limits: lim, Shipped: dist.Shipped()}))
}
