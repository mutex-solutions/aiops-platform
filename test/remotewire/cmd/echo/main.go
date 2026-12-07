// SPDX-License-Identifier: Apache-2.0

// Command echo is the remote Go echoer of the S2b part of ADR-034, apart from the echoer
// of the exit: a remote test plugin whose config has the two Volatile fields of the toy
// consumer, note and tag, and whose echoer shows both in each reply, with the count of the
// Apply calls that its process ran (ADR-034, the S2b part, Tests). Its main passes the
// plugin, its version and its plugin.yaml, and the generated adapter of echoers, to
// sdk/remotehost, which listens in the form that AIOPS_REMOTE_LISTEN and
// AIOPS_REMOTE_CREDENTIALS give (ADR-041 decision 23) until an interrupt or a SIGTERM.
//
// Given the one argument manifest, it prints its plugin.yaml and ends, for a harness that
// installs it (ADR-063 decision 31, its note of 2026-12-05).
//
// The config of a row: name, the name that the echoer registers under, echo when it is
// empty; note and tag, volatile; and hang, a duration for which a disposer of each
// activation ignores its context, so that the plugin answers no Deactivate within its
// bound (ADR-063 decision 65). Its Validate, which runs on each config that the process
// is given, at an Activate and at an UpdateConfig, logs a line, so that a case counts the
// messages that carried a config to the instance.
//
// Under IDVar the process is the plugin of that id, with the manifest of that id, so that
// a case runs the instances of two remote rows (case 4 of the S2b part of ADR-034).
package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	remoteechoers "github.com/mutex-solutions/aiops-platform/sdk/remote/def/echoers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/remotehost"
)

// ID and version are those of manifest, which Identify carries. IDVar is the variable of
// the environment that gives the process another plugin id.
const (
	ID      = "aiops-test/echo"
	version = "0.1.0"
	IDVar   = "AIOPS_TEST_ECHO_ID"
)

// manifest is the plugin.yaml of the plugin, which Identify names by its digest.
var manifest = Manifest(ID)

// Manifest is the plugin.yaml of the plugin of id, whose configSchema marks note and tag
// volatile, and which a case keeps as install would.
func Manifest(id string) []byte {
	return []byte(`manifestVersion: "1.0"
id: ` + id + `
version: ` + version + `
title: Echo
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./echo
uses: []
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  additionalProperties: false
  properties:
    name: {type: string}
    note:
      type: string
      x-aiops-volatile: true
    tag:
      type: string
      x-aiops-volatile: true
    hang: {type: string}
durable: []
requires: {remoteProtocol: [0], definitions: {echoers: ["0.2"]}}
`)
}

// Config is the config of a row.
type Config struct {
	Name string `default:"echo"`
	Note plugin.Volatile[string]
	Tag  plugin.Volatile[string]
	Hang time.Duration
}

// applies counts the Apply calls of the process.
var applies atomic.Int64

// define is the echoer of the plugin id.
func define(id string) kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID:        id,
		Inject:    []kernel.Dep{kernel.Need(echoers.Key)},
		Registers: []kernel.AnyKey{echoers.Key},
		Validate: func(cfg *Config) error {
			fmt.Fprintf(os.Stderr, "echo: a config of %s\n", id)
			return nil
		},
		Apply: func(c *kernel.Context, cfg *Config) error {
			n := applies.Add(1)
			if cfg.Hang > 0 {
				c.Defer("hang", func(context.Context) error { time.Sleep(cfg.Hang); return nil })
			}
			return echoers.Key.Of(c).Register(c, cfg.Name, echo{c, cfg, n})
		},
	})
}

// echo answers "<note> <tag> <applies> <msg>" while its fiber is live.
type echo struct {
	c   *kernel.Context
	cfg *Config
	n   int64
}

func (e echo) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := e.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s %d %s", e.cfg.Note.Get(), e.cfg.Tag.Get(), e.n, msg), nil
}

func main() {
	id := cmp.Or(os.Getenv(IDVar), ID)
	if len(os.Args) == 2 && os.Args[1] == "manifest" { // what a harness keeps as install would
		os.Stdout.Write(Manifest(id))
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := remotehost.Serve(ctx, define(id), version, Manifest(id), remoteechoers.Adapter)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "echo:", err)
		os.Exit(1)
	}
}
