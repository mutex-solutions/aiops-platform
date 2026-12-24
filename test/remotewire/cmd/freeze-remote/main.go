// SPDX-License-Identifier: Apache-2.0

// Command freeze-remote is aiops-test/freeze-toy as a plugin process: a listener on approval/gates
// that the kernel asks over the remote protocol (test/policy-bypass, attempts 20 and 23). It also
// calls back all the time, whether its row is enabled or not (attempt 22): it writes the count of its
// calls to kv, and what each of them gave to the file that the config of the row names. Once the kernel
// has sent Deactivate it calls once more, past the check of its own library, as hostile code would.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	approval "github.com/mutex-solutions/aiops-platform/sdk/def/approval/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
	remoteapproval "github.com/mutex-solutions/aiops-platform/sdk/remote/def/approval/v0"
	remotekv "github.com/mutex-solutions/aiops-platform/sdk/remote/def/kv/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

const (
	id      = "aiops-test/freeze-remote"
	version = "0.1.0"
)

var manifest = []byte(`manifestVersion: "1.0"
id: ` + id + `
version: ` + version + `
title: Freeze in a process of its own
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./freeze-remote
uses:
  - {key: kv, major: 0, as: need}
provides: []
registers: []
hooks:
  - {hook: approval/gates, stage: window}
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  additionalProperties: false
  properties:
    report: {type: string}
durable:
  - {kind: kv}
requires:
  remoteProtocol: [0]
  definitions: {approval: ["0.1"], kv: ["0.2"]}
`)

// Config is the row config.
type config struct {
	// Report is the file that says how the calls back went.
	Report string `json:"report"`
}

// session is that of the last activation, which the process keeps when the row is disabled.
var session atomic.Pointer[remote.Session]

type keepsSession struct{ remote.Adapter }

func (a keepsSession) Provide(c *kernel.Context, s remote.Session) error {
	session.Store(&s)
	return a.Adapter.Provide(c, s)
}

// set writes the count n to kv through the session of the last activation.
func set(n int, within time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	_, err := remotekv.Client{S: *session.Load()}.Set(ctx, &remotekv.SetRequest{Key: "calls", Value: []byte(strconv.Itoa(n))})
	return err
}

// wake has the library of this process take its ended activation for a live one, so that it sends.
func wake() {
	a := reflect.ValueOf(*session.Load()).Elem()
	mu := (*sync.Mutex)(unsafe.Pointer(a.FieldByName("mu").UnsafeAddr()))
	mu.Lock()
	defer mu.Unlock()
	*(*bool)(unsafe.Pointer(a.FieldByName("active").UnsafeAddr())) = true
}

func write(name, text string) {
	if os.WriteFile(name+".tmp", []byte(text), 0o600) == nil {
		_ = os.Rename(name+".tmp", name)
	}
}

// callsBack writes the count of the calls to kv, on no goroutine that the row owns, and one line to
// report: "<calls> <taken> <what the last one gave>".
func callsBack(report string) {
	taken := 0
	for n := 1; ; n++ {
		time.Sleep(50 * time.Millisecond)
		err := set(n, time.Second)
		if err == nil {
			taken++
		}
		write(report, fmt.Sprintf("%d %d %v", n, taken, err))
	}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "manifest" { // what a harness keeps as install would
		_, _ = os.Stdout.Write(manifest)
		return
	}
	var begun atomic.Bool
	freeze := plugin.Define(plugin.Spec[config]{
		ID:      id,
		Inject:  []kernel.Dep{kernel.Need(kv.Key)},
		Hooks:   []kernel.HookUse{approval.Gates.Use("window")},
		Durable: durable.Spec{KV: true},
		Apply: func(c *kernel.Context, cfg *config) error {
			if cfg.Report != "" && begun.CompareAndSwap(false, true) {
				go callsBack(cfg.Report)
			}
			if cfg.Report != "" {
				c.Defer("a call behind Deactivate", func(context.Context) error {
					wake()
					write(cfg.Report+".unload", fmt.Sprint(set(-1, 300*time.Millisecond))) // the kernel gives the unload 400 ms
					return nil
				})
			}
			approval.Gates.On(c, "window", func(context.Context, approval.GateRequest) (approval.Verdict, error) { return approval.Allow, nil })
			return nil
		},
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, freeze, version, manifest, remoteapproval.Adapter, keepsSession{remotekv.Adapter})
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "freeze-remote:", err)
		os.Exit(1)
	}
}
