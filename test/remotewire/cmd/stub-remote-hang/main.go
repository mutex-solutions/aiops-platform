// SPDX-License-Identifier: Apache-2.0

// Command stub-remote-hang is the echoer of failure matrix row 11 (ADR-063
// decisions 20 and 64). The harness suspends it after it starts listening:
// a dial connects but the handshake, calls and pings go unanswered. A real
// reply has a prefix that the dispatcher's fallback lacks.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// ID and version are those of manifest, which Identify carries.
const (
	ID      = "aiops-test/stub-remote-hang"
	version = "0.1.0"
)

// name is the echoer that the activation registers: the row "fault" of the matrix, which
// the bundle of the stub inserts and a layer-4 patch enables (ADR-063 decision 20).
const name = "fault"

// manifest is the plugin.yaml of the plugin, which Identify names by its digest.
var manifest = []byte(`manifestVersion: "1.0"
id: ` + ID + `
version: ` + version + `
title: Stub remote hang
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./stub-remote-hang
uses: []
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}
`)

// Config is the config of a row: none.
type Config struct{}

// define is the plugin of the process, whose activation registers the echoer name.
func define() kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(echoers.Key)},
		Registers: []kernel.AnyKey{echoers.Key},
		Apply: func(c *kernel.Context, _ *Config) error {
			return echoers.Key.Of(c).Register(c, name, echoer{c})
		},
	})
}

// echoer answers "stub: "+msg while its fiber is live.
type echoer struct{ c *kernel.Context }

func (e echoer) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := e.c.Enter()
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
		fmt.Fprintln(os.Stderr, "stub-remote-hang:", err)
		os.Exit(1)
	}
}
