// SPDX-License-Identifier: Apache-2.0

// Package signalingestremote is example/signal-ingest-remote, a parser of the alarms of a sample
// sender that runs in a process of its own (00-decisions.md section 4.1, the parse half of
// signals; ADR-047 decisions 78 to 80). The kernel says whose a request is, keeps the payload and
// acknowledges it before this process hears of it, so the process may be slow, stopped or wrong
// and no alarm is lost: it is read when the process is back.
//
// The sender tries again after a 5xx alone, so the route asks for 503 where the platform takes no
// more. Its payload is one alarm:
//
//	{"event": "alarm.raised", "suppressed": 0, "alarm": {"id": "42", "raised": "2026-01-02T03:04:05Z",
//	  "title": "the disk is full", "grade": "major", "fields": {"app": "cart"}}}
//
// Its main, cmd/signal-ingest-remote, serves Plugin over the remote protocol; the same value passes
// the suite of signals in process, in its own tests, and in the runtime remote, on the payloads of
// fixtures/signals. It is in no module table, in no shipped bundle and not in examples.Plugins.
package signalingestremote

import (
	_ "embed"
	"fmt"
	"maps"
	"time"

	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "example/signal-ingest-remote"

// Manifest is plugin.yaml, which the main passes to sdk/remotehost, so that the handshake
// names its digest (ADR-061 decision 51, its note of 2026-12-07; G3-D17).
//
//go:embed plugin.yaml
//kernelcheck:allow-var the bytes of plugin.yaml, embedded at build time and never written
var Manifest []byte

// Config is the row config.
type Config struct {
	// Name is the name that the parser registers under.
	Name string `default:"sample-alarms"`
	// ServiceField is the field of an alarm that names the service.
	ServiceField string `default:"app"`
}

func (cfg *Config) routes() *signals.RouteList {
	return &signals.RouteList{Routes: []signals.Route{{Family: "sample-alarms", Auth: signals.Bearer(), Busy: signals.Busy503,
		DefaultLabelMap: append(signals.SameNames(), signals.Rule{To: "service", From: []string{cfg.ServiceField}}, signals.Rule{To: "severity", From: []string{"grade"}})}}}
}

// Plugin is the plugin.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Validate:  func(cfg *Config) error { return cfg.routes().Check() },
	Apply: func(c *kernel.Context, cfg *Config) error {
		return signals.Key.Of(c).Register(c, cfg.Name, signals.Reader(c, cfg.routes(), parse))
	},
})

// parse reads one alarm. No error of it says what the payload does.
func parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	var p struct {
		Event      string
		Suppressed int
		Alarm      struct {
			ID, Title, Grade string
			Raised, Cleared  time.Time
			Fields           map[string]string
		}
	}
	if err := signals.Decode(raw.Body, &p); err != nil {
		return nil, err
	}
	state, ok := map[string]signals.State{"alarm.raised": signals.Firing, "alarm.cleared": signals.Resolved}[p.Event]
	if !ok || p.Alarm.ID == "" || p.Alarm.Raised.IsZero() {
		return nil, fmt.Errorf("%w: it is no alarm", signals.ErrPayload)
	}
	labels := map[string]string{}
	maps.Copy(labels, p.Alarm.Fields)
	if p.Alarm.Grade != "" { // an absent grade keeps one that fields gave, and invents none
		labels["grade"] = p.Alarm.Grade
	}
	out := &signals.Parsed{Truncated: p.Suppressed, Signals: []signals.Signal{{Kind: signals.Alert, State: state, SourceID: p.Alarm.ID,
		IdempotencyKey: p.Alarm.ID + "@" + p.Alarm.Raised.UTC().Format(time.RFC3339Nano), Labels: labels,
		Annotations: map[string]string{"summary": p.Alarm.Title}, StartsAt: p.Alarm.Raised.UTC(), EndsAt: p.Alarm.Cleared.UTC()}}}
	if err := out.Check(); err != nil {
		return nil, err
	}
	return out, nil
}
