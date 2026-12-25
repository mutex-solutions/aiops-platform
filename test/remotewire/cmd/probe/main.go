// SPDX-License-Identifier: Apache-2.0

// Command probe is a remote test plugin of the test definition probe (ADR-063 decision 51;
// ADR-054 decision 56 and its note of 2026-12-05). Its main passes the plugin, its version
// and its plugin.yaml, and the plugin half of probe, to sdk/remotehost, which listens in
// the form that AIOPS_REMOTE_LISTEN and AIOPS_REMOTE_CREDENTIALS give (ADR-041 decision
// 23) until an interrupt or a SIGTERM.
//
// The config of an activation says what the plugin does in its Apply. With "echo", it
// calls the callback Echo with that msg under a deadline of 2 s, and fails unless the
// answer equals "want". With "listen", a list of <hook>@<stage>, it listens on each, and
// each listener answers the msg of a call with <hook>@<stage>:<msg>, after the duration
// "late" where it is given, whatever the deadline of the call.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// version is the version of manifest, which Identify carries.
const version = "0.1.0"

// manifest is the plugin.yaml of the plugin, which Identify names by its digest and whose
// configSchema sdk/remotehost reads. The cases of the proxy keep it as install would, and
// boot's handshake entry reads it.
var manifest = []byte(`manifestVersion: "1.0"
id: aiops-test/probe
version: ` + version + `
title: Probe
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./probe
uses:
  - {key: probe, major: 0, as: need}
provides: []
registers: []
hooks:
  - {hook: probe/raw, stage: default}
  - {hook: probe/seen, stage: early}
  - {hook: probe/seen, stage: late}
  - {hook: probe/signed, stage: default}
configSchema: {}
durable: []
requires: {remoteProtocol: [0], definitions: {probe: ["0.1"]}}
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

// hooks are the hooks of probe by name.
var hooks = map[string]*kernel.Event[string]{probe.Seen.Name(): probe.Seen, probe.Signed.Name(): probe.Signed, probe.Raw.Name(): probe.Raw}

// plugin is the plugin of the process, which does what the config of each activation says.
func plugin() kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: "aiops-test/probe", Inject: []kernel.Dep{kernel.Need(probe.Key)},
		Apply: func(c *kernel.Context, cfg any) error {
			m, _ := cfg.(map[string]any)
			p := probe.Key.Of(c)
			if msg, ok := m["echo"].(string); ok {
				ctx, cancel := context.WithTimeout(c.Std(), 2*time.Second)
				answer, err := p.Echo(ctx, msg)
				cancel()
				if err != nil {
					return err
				}
				if answer != m["want"] {
					return fmt.Errorf("the callback Echo answered %q, want %v", answer, m["want"])
				}
			}
			late, _ := time.ParseDuration(fmt.Sprint(m["late"]))
			listen, _ := m["listen"].([]any)
			for _, l := range listen {
				use := fmt.Sprint(l)
				hook, stage, _ := strings.Cut(use, "@")
				if err := p.Listen(c, hooks[hook], stage, func(_ context.Context, msg string) (string, error) {
					time.Sleep(late)
					return use + ":" + msg, nil
				}); err != nil {
					return err
				}
			}
			return nil
		}})
}
