// SPDX-License-Identifier: Apache-2.0

// Command stub-remote-ignore-deactivate is the echoer of failure matrix
// cell 20.3 (ADR-063 decisions 20 and 65). Its disposer ignores its context
// long enough to miss Deactivate but returns before the harness gives up
// waiting for the process to end on SIGTERM.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// ID and version are those of manifest, which Identify carries.
const (
	ID      = "aiops-test/stub-remote-ignore-deactivate"
	version = "0.1.0"
)

// The test distribution gives Deactivate 400 ms and disposal 1 s.
const deaf = 5 * time.Second

// manifest is the plugin.yaml of the plugin, which Identify names by its digest. It has
// the same fields as the manifest of the stub of the hung call, with no configSchema
// properties, since the stub has no config.
var manifest = []byte(`manifestVersion: "1.0"
id: ` + ID + `
version: ` + version + `
title: Stub remote ignore deactivate
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./stub-remote-ignore-deactivate
uses: []
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}
`)

// define is the plugin of the id: it registers the echoer "fault" and defers the disposer
// that ignores its context for deaf, so that the instance answers no Deactivate within
// the bound of the proxy.
func define() kernel.Plugin {
	return plugin.Define(plugin.Spec[struct{}]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(echoers.Key)},
		Registers: []kernel.AnyKey{echoers.Key},
		Apply: func(c *kernel.Context, _ *struct{}) error {
			if err := echoers.Key.Of(c).Register(c, "fault", stub{c}); err != nil {
				return err
			}
			c.Defer("ignore-deactivate", func(context.Context) error { time.Sleep(deaf); return nil })
			return nil
		},
	})
}

// stub answers "stub: <msg>" while its fiber is live.
type stub struct {
	c *kernel.Context
}

func (s stub) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := s.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "stub: " + msg, nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "manifest" { // what a harness keeps as install would
		os.Stdout.Write(manifest)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, define(), version, manifest, remoteechoers.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "stub-remote-ignore-deactivate:", err)
		os.Exit(1)
	}
}
