// SPDX-License-Identifier: Apache-2.0

// Package index is the provider of pluginIndex (03-c3-kernel.md:72; ADR-067 decisions 1, 4 and
// 14): the signed indexes that trust.yaml of the home of this process names, read by the
// operations library, whose rules it adds nothing to. The library reads an index over the dialer
// that the row hands it, and with no credential.
//
// The row does nothing when it is applied, since the kernel contacts an index on an operator's
// command alone. Where no operations is composed it is PENDING and waits for it. A composition with
// no dialer reaches no index, and a request says so.
package index

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginindex "github.com/mutex-solutions/aiops-platform/sdk/def/pluginindex/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/plugin-index"

// Config is the row config, which has none.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:       ID,
	Inject:   []kernel.Dep{kernel.Need(operations.Key), kernel.Need(launch.CmdlineKey)},
	Provides: []kernel.AnyKey{pluginindex.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		cmd := launch.CmdlineKey.Of(c)
		home, _ := cmd.Flag("home") // with none the library refuses, by a usage error
		trust, _ := cmd.Flag("trust")
		r := &reader{act: c, ops: operations.Key.Of(c), home: home, trust: trust}
		r.with = c.When([]kernel.Dep{kernel.Need(dialer.Key)}, func(w *kernel.Context) error {
			d := dialer.Key.Of(w)
			r.dialer.Store(&d)
			w.Defer("plugin-index:dialer", func(context.Context) error { r.dialer.CompareAndSwap(&d, nil); return nil })
			return nil
		})
		return pluginindex.Key.Provide(c, view{r})
	},
})

type reader struct {
	act         *kernel.Context
	ops         operations.Operations
	home, trust string
	with        *kernel.Fiber // ACTIVE while there is a dialer
	dialer      atomic.Pointer[dialer.Dialer]
}

// caller hands the library the dialer, or what refuses each dial while there is none, and no
// environment, where a registry credential would be.
func (r *reader) caller() operations.Caller {
	return operations.Caller{Trust: r.trust, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if err := r.with.Await(ctx); err != nil { // the row and the dialer may just have been mounted
			return nil, err
		}
		if d := r.dialer.Load(); d != nil {
			return (*d).DialContext(ctx, network, address)
		}
		return nil, fmt.Errorf("%w: no dialer is composed, and the kernel reaches an index through it alone (ADR-067 decision 4)", operations.ErrRefused)
	}}
}

// view is what the key serves.
type view struct{ r *reader }

func (v view) Resolve(ctx context.Context, id, version, index string) (operations.Found, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return operations.Found{}, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return operations.Found{}, err
	}
	spec := id
	if version != "" {
		spec += "@" + version
	}
	if got, of, ok := operations.IndexSpec(spec); !ok || got != id || of != version { // an @ within the id among them
		return operations.Found{}, fmt.Errorf("%w: %q at %q names no version of a plugin", operations.ErrUsage, id, version)
	}
	return v.r.ops.Resolve(ctx, operations.SpecRequest{Caller: v.r.caller(), Home: v.r.home, Spec: spec, Index: index})
}

func (v view) Search(ctx context.Context, query string) ([]operations.Found, error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil, kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return v.r.ops.Search(ctx, operations.SearchRequest{Caller: v.r.caller(), Home: v.r.home, Query: query})
}
