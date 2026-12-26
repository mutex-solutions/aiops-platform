// SPDX-License-Identifier: Apache-2.0

// Command examples is a remote test plugin that serves the Plugin value of
// examples/echoer, of examples/stamper, of examples/notifier-remote, of
// examples/signal-ingest-remote, of examples/harness-remote or of the tool of the test
// distribution, unchanged, through the generated adapter of its registry (ADR-063 decisions
// 14 and 28): AIOPS_REMOTEWIRE_EXAMPLE names which, the echoer when it is not set. Its main passes the value, its version and its plugin.yaml to
// sdk/remotehost, which listens in the form that AIOPS_REMOTE_LISTEN and
// AIOPS_REMOTE_CREDENTIALS give (ADR-041 decision 23) until an interrupt or a SIGTERM.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/examples/echoer"
	harnessremote "github.com/mutex-solutions/aiops-platform/examples/harness-remote"
	notifierremote "github.com/mutex-solutions/aiops-platform/examples/notifier-remote"
	signalingestremote "github.com/mutex-solutions/aiops-platform/examples/signal-ingest-remote"
	"github.com/mutex-solutions/aiops-platform/examples/stamper"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotenotifiers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/notifiers/v0"
	remotesignals "github.com/mutex-solutions/aiops-platform/sdk/remote/def/signals/v0"
	remotestampers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/stampers/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	toolsprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/tools-probe"
)

// Example is the variable that names the example that the process serves.
const Example = "AIOPS_REMOTEWIRE_EXAMPLE"

// version is the version of each manifest, which Identify carries.
const version = "0.1.0"

// manifest is the plugin.yaml of the example that serves registry, under the id of its
// Plugin value, which Identify carries: what install keeps of a remote artifact of it.
func manifest(id, registry, version string) []byte {
	owner, _, _ := strings.Cut(id, "/")
	return []byte(`manifestVersion: "1.0"
id: ` + id + `
version: 0.1.0
title: Remote ` + registry + `
license: Apache-2.0
publisher: {id: ` + owner + `}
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
requires: {remoteProtocol: [0], definitions: {` + registry + `: ["` + version + `"]}}
`)
}

// served is the value, the manifest and the adapters that the process serves for which.
func served(which string) (kernel.Plugin, []byte, []remote.Adapter) {
	switch which {
	case "stamper":
		return stamper.Plugin, manifest(stamper.ID, "stampers", "0.2"), []remote.Adapter{remotestampers.Adapter}
	case "notifier": // it has a manifest of its own, with the gate that it listens on
		return notifierremote.Plugin, notifierremote.Manifest, []remote.Adapter{remotenotifiers.Adapter}
	case "parser":
		return signalingestremote.Plugin, signalingestremote.Manifest, []remote.Adapter{remotesignals.Adapter}
	case "harness": // with those of its callbacks
		return harnessremote.Plugin, harnessremote.Manifest, []remote.Adapter{remoteharnesses.Adapter, remotellm.Adapter, remotetools.Adapter}
	case "tool":
		return toolsprobe.Plugin, manifest(toolsprobe.ID, "tools", "0.1"), []remote.Adapter{remotetools.Adapter}
	}
	return echoer.Plugin, manifest(echoer.ID, "echoers", "0.2"), []remote.Adapter{remoteechoers.Adapter}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	p, m, a := served(os.Getenv(Example))
	err := remotehost.Serve(ctx, p, version, m, a...)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "examples:", err)
		os.Exit(1)
	}
}
