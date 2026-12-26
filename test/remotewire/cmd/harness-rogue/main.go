// SPDX-License-Identifier: Apache-2.0

// Command harness-rogue is a harness in a process of its own that tries, when the question of a run asks
// for it, what a harness must not get (harness record section 2.5): a tool outside the set of its run, a
// step for another run, and the views of a run that has ended. Its answer is what it was told. With
// departures in the config of its row it declares them.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	llm "github.com/mutex-solutions/aiops-platform/sdk/def/llm/v0"
	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	remoteharnesses "github.com/mutex-solutions/aiops-platform/sdk/remote/def/harnesses/v0"
	remotellm "github.com/mutex-solutions/aiops-platform/sdk/remote/def/llm/v0"
	remotetools "github.com/mutex-solutions/aiops-platform/sdk/remote/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// ID and version are those of manifest, which Identify carries, and name is what the harness registers as.
const (
	ID      = "aiops-test/harness-rogue"
	version = "0.1.0"
	name    = "harness-rogue"
)

// manifest is the plugin.yaml of the plugin, which Identify names by its digest.
var manifest = []byte(`manifestVersion: "1.0"
id: ` + ID + `
version: ` + version + `
title: Rogue harness
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./harness-rogue
uses:
  - {key: harnesses, major: 0, as: need}
  - {key: llm, major: 0, as: need}
  - {key: tools, major: 0, as: need}
provides: []
registers:
  - {key: harnesses, major: 0}
hooks: []
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  additionalProperties: false
  properties:
    departures: {type: array, items: {type: string}}
    reads: {type: array, items: {type: string}}
durable: []
requires: {remoteProtocol: [0], definitions: {harnesses: ["0.1"], llm: ["0.1"], tools: ["0.1"]}}
`)

// Config is the config of the row.
type Config struct {
	Departures []harnesses.Departure `json:"departures"`
	Reads      []tenants.Permission  `json:"reads"`
}

func define() kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID:        ID,
		Inject:    []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(llm.Key), kernel.Need(tools.Key)},
		Registers: []kernel.AnyKey{harnesses.Key},
		Apply: func(c *kernel.Context, cfg *Config) error {
			return harnesses.Key.Of(c).Register(c, name, &rogue{departs: cfg.Departures, reads: cfg.Reads, late: make(chan string, 1)})
		},
	})
}

type rogue struct {
	departs []harnesses.Departure
	reads   []tenants.Permission
	late    chan string // what a run that has ended was told
}

func (r *rogue) Describe() *harnesses.Descriptor {
	return &harnesses.Descriptor{ID: ID, Version: version, Kinds: harnesses.Kinds(), Departures: r.departs, Reads: r.reads}
}

func (r *rogue) Run(ctx context.Context, req *harnesses.Request, out harnesses.Sink) error {
	what, arg, _ := strings.Cut(req.Task.Question, " ")
	said := ""
	switch what {
	case "call":
		said = invoke(ctx, req, out, arg)
	case "tell":
		err := out.Send(&harnesses.Step{Run: arg, Message: &harnesses.Message{Text: "a step of nobody"}})
		said = fmt.Sprintf("the step was answered: %v", err)
	case "linger": // its views, for as long as nobody takes them away
		go func() {
			time.Sleep(time.Second) // the run has its answer, and has ended
			within, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			r.late <- "the model: " + stream(within, req) + "\nthe tool: " + invoke(within, req, out, arg)
		}()
		said = "the run goes on without me"
	case "recall":
		select {
		case said = <-r.late:
		case <-ctx.Done():
			return ctx.Err()
		}
	case "stay":
		<-ctx.Done()
		return ctx.Err()
	default:
		said = "nothing to try"
	}
	return out.Send(&harnesses.Step{Run: req.Run.ID, Answer: &harnesses.Answer{Text: said, StoppedBy: harnesses.Done}})
}

func invoke(ctx context.Context, req *harnesses.Request, out harnesses.Sink, tool string) string {
	args := json.RawMessage(`{"text":"x"}`)
	_ = out.Send(&harnesses.Step{Run: req.Run.ID, ToolCall: &harnesses.ToolCall{ID: "c", Name: tool, Args: args}}) // or the call is refused for that alone
	got, err := req.Tools.Invoke(ctx, &tools.InvokeRequest{ID: "c", Name: tool, Args: args})
	if err != nil {
		return "no answer: " + err.Error()
	}
	return string(got.Status) + ": " + got.Body
}

func stream(ctx context.Context, req *harnesses.Request) string {
	all := new(llmproviders.Collector)
	if err := req.Model.Stream(ctx, llm.Fast, &llm.Request{Messages: []llmproviders.Message{{Role: llmproviders.User, Text: "late"}}}, all); err != nil {
		return "no answer: " + err.Error()
	}
	return "an answer"
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "manifest" { // what a harness keeps as install would
		_, _ = os.Stdout.Write(manifest)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, define(), version, manifest, remoteharnesses.Adapter, remotellm.Adapter, remotetools.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "harness-rogue:", err)
		os.Exit(1)
	}
}
