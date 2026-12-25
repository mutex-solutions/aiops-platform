// SPDX-License-Identifier: Apache-2.0

// Package notifierremote is example/notifier-remote, a notifier that runs in a process of its own
// (ADR-066 decisions 7 and 12). It writes each message as one JSON line to its standard output,
// where the container runtime of the site keeps it, so it needs no network and no credential. It
// also listens on notify/pre-send, the gate before a notice: in the quiet hours of its config it
// has every notice but the most severe wait.
//
// What both see is scrubbed: the kernel sends no text that aiops/pii-pseudonym did not go over.
// Its main, cmd/notifier-remote, serves Plugin over the remote protocol; the same value passes the
// suite of notifiers in process, in its own tests, and in the runtime remote. It is in no module
// table, in no shipped bundle and not in examples.Plugins. examples/notifier-remote-python is the
// same plugin in Python.
package notifierremote

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"time"

	notifiers "github.com/mutex-solutions/aiops-platform/sdk/def/notifiers/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"

	"github.com/mutex-solutions/aiops-platform/examples/notifier-remote/internal/channel"
)

// ID is the plugin id.
const ID = "example/notifier-remote"

// Manifest is plugin.yaml, which the main passes to sdk/remotehost, so that the handshake
// names its digest (ADR-061 decision 51, its note of 2026-12-07; G3-D17).
//
//go:embed plugin.yaml
//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time and never written
var Manifest []byte

// Config is the row config.
type Config struct {
	// Name is the name that the notifier registers under: a target of the site.
	Name string `default:"notifier-remote"`
	// Receives are the classes that it takes: incidents, approvals, digests. With none it takes
	// the three. It delivers to no single person, so a page to it is refused.
	Receives []string
	// QuietFrom and QuietTo are the hours of the day, in UTC, between which a notice below P1
	// waits. The same hour twice is no quiet time.
	QuietFrom int
	QuietTo   int
}

func validate(cfg *Config) error {
	if min(cfg.QuietFrom, cfg.QuietTo) < 0 || max(cfg.QuietFrom, cfg.QuietTo) > 23 {
		return errors.New("quietFrom and quietTo are hours, 0 to 23")
	}
	_, err := notifiers.Receives(cfg.Receives)
	return err
}

// Plugin is the plugin.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(notifiers.Key)},
	Registers: []kernel.AnyKey{notifiers.Key},
	Hooks:     []kernel.HookUse{notifiers.PreSend.Use("window")},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		o, err := notifiers.Receives(cfg.Receives)
		if err != nil {
			return err
		}
		if len(o.Receives) == 0 {
			o.Receives = []notifiers.Class{notifiers.Incident, notifiers.Approval, notifiers.Digest}
		}
		notifiers.PreSend.On(c, "window", func(_ context.Context, r notifiers.PreSendRequest) (notifiers.SendVerdict, error) {
			if r.Severity != "P1" && channel.Quiet(time.Now().UTC().Hour(), cfg.QuietFrom, cfg.QuietTo) {
				return notifiers.Delay, nil
			}
			return notifiers.Allow, nil
		})
		return notifiers.Key.Of(c).Register(c, cfg.Name, o, channel.New(c, os.Stdout))
	},
})
