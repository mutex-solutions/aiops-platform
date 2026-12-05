// SPDX-License-Identifier: Apache-2.0

// Command probe is a remote test plugin of the test definition probe (ADR-063 decision 51;
// ADR-054 decision 56 and its note of 2026-12-05). Its main passes the plugin, its version
// and its plugin.yaml, and the plugin half of probe, to sdk/remotehost, which listens in
// the form that AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give (ADR-041 decision
// 23) until an interrupt or a SIGTERM. The plugin is a stand-in until its commit.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// version is the version of manifest, which Identify carries.
const version = "0.1.0"

// manifest is the plugin.yaml of the plugin, which Identify names by its digest and whose
// configSchema sdk/remotehost reads. No test locks the plugin yet, so no server reads the
// rest of it.
var manifest = []byte(`manifestVersion: "1.0"
id: aiops-test/probe
version: ` + version + `
title: Probe
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
uses:
  - {key: probe, major: 0, as: need}
hooks:
  - {hook: probe/seen, stage: early}
  - {hook: probe/seen, stage: late}
  - {hook: probe/signed, stage: default}
configSchema: {}
`)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, plugin(), version, manifest, wire.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}

// plugin is the plugin of the process, a stand-in that does nothing in its Apply.
func plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/probe", Inject: []kernel.Dep{kernel.Need(probe.Key)},
		Apply: func(*kernel.Context, any) error { return nil }})
}
