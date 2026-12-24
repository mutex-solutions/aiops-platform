// SPDX-License-Identifier: Apache-2.0

// Command examples is a remote test plugin that serves the Plugin value of
// examples/echoer, of examples/stamper or of examples/notifier-remote, unchanged, through the generated adapter of its
// registry (ADR-063 decisions 14 and 28): AIOPS_REMOTEWIRE_EXAMPLE names which, the echoer
// when it is not set. Its main passes the value, its version and its plugin.yaml to
// sdk/remotehost, which listens in the form that AIOPS_REMOTE_LISTEN and
// AIOPS_REMOTE_CREDENTIALS give (ADR-041 decision 23) until an interrupt or a SIGTERM.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/examples/echoer"
	notifierremote "github.com/mutex-solutions/aiops-platform/examples/notifier-remote"
	"github.com/mutex-solutions/aiops-platform/examples/stamper"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remotenotifiers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/notifiers/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// Example is the variable that names the example that the process serves.
const Example = "AIOPS_REMOTEWIRE_EXAMPLE"

// version is the version of each manifest, which Identify carries.
const version = "0.1.0"

// manifest is the plugin.yaml of the example that serves registry, under the id of its
// Plugin value, which Identify carries: what install keeps of a remote artifact of it.
func manifest(id, registry string) []byte {
	return []byte(`manifestVersion: "1.0"
id: ` + id + `
version: ` + version + `
title: Remote ` + registry + `
license: Apache-2.0
publisher: {id: aiops}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./examples
uses: []
provides: []
registers:
  - {key: ` + registry + `, major: 0}
hooks: []
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {` + registry + `: ["0.2"]}}
`)
}

// served is the value, the manifest and the adapter that the process serves for which.
func served(which string) (kernel.Plugin, []byte, remote.Adapter) {
	if which == "stamper" {
		return stamper.Plugin, manifest(stamper.ID, "stampers"), remotestampers.Adapter
	}
	if which == "notifier" { // it has a manifest of its own, with the gate that it listens on
		return notifierremote.Plugin, notifierremote.Manifest, remotenotifiers.Adapter
	}
	return echoer.Plugin, manifest(echoer.ID, "echoers"), remoteechoers.Adapter
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	p, m, a := served(os.Getenv(Example))
	err := remotehost.Serve(ctx, p, version, m, a)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "examples:", err)
		os.Exit(1)
	}
}
