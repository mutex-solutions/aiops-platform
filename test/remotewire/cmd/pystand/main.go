// SPDX-License-Identifier: Apache-2.0

// Command pystand stands in for the process of a Python plugin where the interpreter is
// not at hand: a check runner starts it in the place of `python -m <package>`, with the
// words of the entrypoint, in the plugin directory and with the environment of the
// caller, and it serves the protocol of a plugin of the test definition probe as
// python/tests/plugins/probe_user does (ADR-063 decision 51; ADR-044 decision 33).
//
// It writes the words it was started with, its working directory and the variable
// AIOPS_TEST_CALLER to the file that AIOPS_TEST_OBSERVED names, so that a case reads that
// the runner started the entrypoint as written, and it appends one line per listener call
// to AIOPS_TEST_LISTENED. It listens on probe/seen at the two stages of the hook, calls
// the callback Echo inside the listener, and answers that echo, so that a dispatch of the
// hook reaches a listener and its callback. Its plugin.yaml is embedded and is the one of
// the fixture whose directory the authoring case runs, whose digest Identify carries: a
// test holds the two equal, as TestTheProberEmbedsItsManifest holds the copy of the
// prober.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
	probe "github.com/mutex-solutions/aiops-platform/test/dist/def/probe/v0"
	wire "github.com/mutex-solutions/aiops-platform/test/remotewire/probe/v0"
)

// version is the version of the plugin.yaml that manifest holds, which Identify carries.
const version = "0.1.0"

//go:embed testdata/plugin.yaml
var manifest []byte

// manifestHooks are the hooks and stages that the manifest lists, in its order.
var manifestHooks = []struct{ Hook, Stage string }{{"probe/seen", "early"}, {"probe/seen", "late"}}

func main() {
	if err := observe(); err != nil {
		fmt.Fprintln(os.Stderr, "pystand:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, plugin(), version, manifest, wire.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pystand:", err)
		os.Exit(1)
	}
}

// observe writes what the process was started with and where, for the case that reads
// that the runner started the entrypoint as written.
func observe() error {
	file := os.Getenv("AIOPS_TEST_OBSERVED")
	if file == "" {
		return nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	said := fmt.Sprintf("args: %s\ncwd: %s\ncaller: %s\n", strings.Join(os.Args, " "), cwd, os.Getenv("AIOPS_TEST_CALLER"))
	return os.WriteFile(file, []byte(said), 0o600)
}

// note appends one line to the file that AIOPS_TEST_LISTENED names.
func note(line string) {
	file := os.Getenv("AIOPS_TEST_LISTENED")
	if file == "" {
		return
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err == nil {
		_, _ = fmt.Fprintln(f, line)
		_ = f.Close()
	}
}

// hooks are the hooks of probe by the names that the manifest lists.
var hooks = map[string]*kernel.Event[string]{probe.Seen.Name(): probe.Seen, probe.Signed.Name(): probe.Signed}

// plugin is the value of the process: it listens on each hook and stage of the manifest,
// calls the callback Echo inside the listener and answers that echo, so that a dispatch
// of the hook reaches a listener and its callback (ADR-063 decision 51).
func plugin() kernel.Plugin {
	var uses []kernel.HookUse
	for _, h := range manifestHooks {
		uses = append(uses, hooks[h.Hook].Use(h.Stage))
	}
	return kernel.Define(kernel.Plugin{ID: "acme/pyprobe", Inject: []kernel.Dep{kernel.Need(probe.Key)}, Hooks: uses,
		Apply: func(c *kernel.Context, _ any) error {
			p := probe.Key.Of(c)
			var mu sync.Mutex
			for _, h := range manifestHooks {
				hook, stage := hooks[h.Hook], h.Stage
				if err := p.Listen(c, hook, stage, func(ctx context.Context, msg string) (string, error) {
					got, err := p.Echo(ctx, msg)
					if err == nil && got != msg {
						err = fmt.Errorf("the callback Echo answered %q, want %q", got, msg)
					}
					mu.Lock()
					note(h.Hook + "@" + h.Stage + ": " + msg)
					mu.Unlock()
					if err != nil {
						return "", err
					}
					return got, nil
				}); err != nil {
					return err
				}
			}
			return nil
		}})
}
