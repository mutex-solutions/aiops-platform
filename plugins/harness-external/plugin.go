// SPDX-License-Identifier: Apache-2.0

// Package harnessexternal is the row harness-external of the optional bundle aiops-harness-external: a
// harness whose loop runs in a process of the site, HolmesGPT (05-c3-pillars.md section 5.10; ADR-003). It
// is a client of the HTTP interface of that process and links nothing of it. The README has the setup, and
// what of the process nobody has seen yet.
//
// The row is of tenant scope. Its process is harness-sidecar, which sidecars names. The process reaches the
// models by the surface of the gateway, with a key that opens them while a run of this harness goes on, and
// the tools by this row, or by tools-mcp-facade.
package harnessexternal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/harness-external/internal/process"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	sidecars "github.com/mutex-solutions/aiops-platform/sdk/def/sidecars/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

const (
	// ID is the plugin id, and Name the name of the harness, which a pillar selects.
	ID   = "aiops/" + Name
	Name = "harness-external"
	// Version is that of the manifest, which a test holds it to.
	Version = "0.1.0"
	// Instance is the role name of the process (00-decisions.md section 3.2), for which its key is made.
	Instance = "harness-sidecar"
)

// The ways by which the process reaches the tools of a run (ADR-004 decision 2).
const (
	InRequest = "request" // they travel with each request, and the process waits for each result
	Facade    = "facade"  // it calls tools-mcp-facade
)

// Config is the row config.
type Config struct {
	// Tools is how the process reaches the tools of a run: request, or facade for tools-mcp-facade, with
	// which its loop runs on by itself and only the calls are seen.
	Tools string `json:"tools" default:"request" title:"Tool access mode" description:"Choose request to pass tools with each run or facade to have the process call tools-mcp-facade."`
	// Tier is the tier of the models of every run. The settings of the process name it too.
	Tier string `json:"tier" default:"standard" title:"Model tier" description:"Model tier used for every run. Match the tier set on the external process."`
	// Native turns the native mode on.
	Native Native `json:"native" title:"Native tools" description:"Declare tools the external process uses with its own credentials, outside platform access controls."`
}

// Native is the mode in which the process reads with toolsets and a credential of its own. The calls of
// those pass none of the fences of the platform, which each boot and each run says.
type Native struct {
	// Toolsets are the toolsets that the process has enabled, each with every tool of it, as they were
	// recorded. With none the mode is off, and the row fails when any is enabled.
	Toolsets map[string][]string `json:"toolsets" title:"Native toolsets" description:"List each enabled native toolset and all its tools. Leave empty to disable native mode."`
	// Reads are the permissions that a person has to hold to read all that the credential of the process
	// reads. Whoever lacks one is answered by the default harness.
	Reads []string `json:"reads" title:"Required read permissions" description:"Users must hold every listed permission to use the native toolsets; otherwise the default harness answers."`
}

func validate(cfg *Config) error {
	switch {
	case cfg.Tools != InRequest && cfg.Tools != Facade:
		return errors.New("tools must be request or facade")
	case !slices.Contains(llm.Tiers(), llm.Tier(cfg.Tier)):
		return fmt.Errorf("tier must be one of %v", llm.Tiers())
	case (len(cfg.Native.Toolsets) > 0) != (len(cfg.Native.Reads) > 0):
		return errors.New("native has toolsets and the reads that they take, or neither")
	}
	for name, tools := range cfg.Native.Toolsets {
		if name == "" || name == process.FacadeToolset || len(tools) == 0 || slices.Contains(tools, "") {
			return fmt.Errorf("native.toolsets: %q has no name of its own, or no tools", name)
		}
	}
	return nil
}

// describe says what the harness departs from. Each reading of ADR-003 decision 4 that nobody has recorded
// counts as answered by no: so the schema of an answer goes as a text, and a closed stream may not end what
// the process does.
func describe(cfg *Config) harnesses.Descriptor {
	d := harnesses.Descriptor{ID: ID, Version: Version, Upstream: "HolmesGPT " + process.Version, Kinds: harnesses.Kinds(), Instance: Instance,
		Departures: []harnesses.Departure{harnesses.InstanceKey, harnesses.OpaqueHistory, harnesses.WrappedPrompt, harnesses.NoAnswerSchema, harnesses.BestEffortCancel}}
	if cfg.Tools == Facade || len(cfg.Native.Toolsets) > 0 {
		d.Departures = append(d.Departures, harnesses.AdvisorySteps, harnesses.NoModelSteps)
	}
	if len(cfg.Native.Toolsets) > 0 {
		d.Departures = append(d.Departures, harnesses.NativeReads)
		for _, p := range cfg.Native.Reads {
			d.Reads = append(d.Reads, tenants.Permission(p))
		}
	}
	return d
}

// firstLook bounds the check of the process at the start of the row.
const firstLook = 20 * time.Second

// Plugin is the row. It takes its process in a When, by the bound view that says where that is, and the key
// below it, which says whether it is there.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(sidecars.Bound), kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{harnesses.Key},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		if err := validate(cfg); err != nil {
			return err
		}
		reg, log := harnesses.Key.Of(c), kernel.LoggerKey.Of(c).For(c)
		of, _ := tenants.Scope.From(c)
		failed := make(chan error, 1)
		fails := func(err error) { // the row fails with err, once
			select {
			case failed <- err:
			default:
			}
		}
		c.Go("the process of the harness", func(ctx context.Context) error {
			select {
			case err := <-failed:
				return err
			case <-ctx.Done():
				return nil
			}
		})
		// The connection goes to the one address that sidecars names, whatever a request says.
		beside := make(chan sidecars.Sidecars, 1)
		at := func() (sidecars.Endpoint, sidecars.Sidecars, error) {
			s := <-beside
			beside <- s
			e, err := s.Endpoint(Instance)
			return e, s, err
		}
		dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
			e, s, err := at()
			if err != nil {
				return nil, err
			}
			conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", e.Address)
			if err != nil && ctx.Err() == nil {
				s.Report(Instance, e.Attempt)
			}
			return conn, err
		}
		hc := &http.Client{Transport: &http.Transport{DialContext: dial, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		c.Defer("connections to the process", func(context.Context) error { hc.CloseIdleConnections(); return nil })
		log.Info("the harness waits for its process, whose fence is that of the chart or of the compose file; for one that the operator runs in another way the fence is the operator's",
			"instance", Instance, "tools", cfg.Tools, "tier", cfg.Tier)
		c.When([]kernel.Dep{kernel.NeedWith(sidecars.Bound, sidecars.Instances{Instance}), kernel.Need(sidecars.Key)}, func(w *kernel.Context) error {
			beside <- sidecars.Bound.Of(w)
			w.Defer("the place of the process", func(context.Context) error { <-beside; return nil })
			h := &process.Harness{Is: describe(cfg), Tier: llm.Tier(cfg.Tier), Tenant: of.Tenant(), Facade: cfg.Tools == Facade, Native: cfg.Native.Toolsets, HTTP: hc, Fails: fails,
				Quarantine: func(why error) {
					log.Error("the harness is taken out of service until its row is loaded again: its process called a tool that nobody recorded", "error", why)
					_ = w.Dispose()
				}}
			ctx, cancel := context.WithTimeout(w.Std(), firstLook)
			defer cancel()
			if err := process.Ready(ctx, h, of.Tenant()); err != nil {
				fails(err)
				return err
			}
			return reg.Register(w, Name, h)
		})
		return nil
	},
})
