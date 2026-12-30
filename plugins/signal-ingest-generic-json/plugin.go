// SPDX-License-Identifier: Apache-2.0

// Package signalingestgenericjson is the row signal-ingest-generic-json of aiops-base: the
// contribution to signals for a sender with no parser of its own, such as a pipeline, a ticket
// system or a scheduled job (06-c3-chatops-oncall.md section 1.5). The payload is JSON of the shape
// below, one signal or a list of them. A connector pack may insert rows of it, each with the
// label map of its system and with what that system does with a busy answer.
//
//	{"signals": [{
//	  "kind": "alert", "state": "firing", "id": "disk-7", "startsAt": "2026-01-02T03:04:05Z",
//	  "labels": {"service": "cart", "severity": "high"}, "annotations": {"summary": "..."}, "url": "..."
//	}], "truncated": 0}
//
// kind is alert unless it says change or finding, and state is firing unless it says resolved. A
// change has targets, the references of what it landed on, and change; a finding has finding. A
// resolved signal has the id and the startsAt of the firing one.
package signalingestgenericjson

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id, and Name what the row of aiops-base, whose id is row, registers under.
const (
	ID   = "aiops/" + row
	Name = "generic-json"
	row  = "signal-ingest-generic-json"
)

// Config is the row config.
type Config struct {
	// LabelMap maps the labels of the sender, after those that already have the names of the
	// platform. The label maps of a tenant come after it.
	LabelMap signals.LabelMap `json:"labelMap" title:"Label mapping" description:"Map sender labels to platform labels and entities. Tenant mappings apply after these rules."`
	// Busy is what the sender is answered when the platform takes no more: 429, or 503 for one that
	// tries only a 5xx again.
	Busy int `json:"busy" default:"429" title:"Overload response" description:"HTTP status when ingestion is busy: 429, or 503 for senders that retry only server errors."`
	// NoResolve says that the sender never says that a thing is well again.
	NoResolve bool `json:"noResolve" title:"No resolution events" description:"Enable when the sender never reports that a signal has resolved."`
}

func (cfg *Config) routes() *signals.RouteList {
	return &signals.RouteList{Routes: []signals.Route{{Family: Name, Auth: signals.Bearer(), Busy: cfg.Busy, NoResolve: cfg.NoResolve,
		DefaultLabelMap: append(signals.SameNames(), cfg.LabelMap...)}}}
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(signals.Key)},
	Registers: []kernel.AnyKey{signals.Key},
	Validate:  func(cfg *Config) error { return cfg.routes().Check() },
	Apply: func(c *kernel.Context, cfg *Config) error {
		return signals.Key.Of(c).Register(c, name(c), signals.Reader(c, cfg.routes(), parse))
	},
})

// name is Name for the row of aiops-base, and the composed id for any other, such as one that a
// pack inserted.
func name(c *kernel.Context) string {
	entry, _ := composition.RowOf(c)
	if id := tenants.RowID(entry); id != "" && id != row {
		return id
	}
	return Name
}

type item struct {
	Kind        signals.Kind           `json:"kind"`
	State       signals.State          `json:"state"`
	ID          string                 `json:"id"`
	StartsAt    time.Time              `json:"startsAt"`
	EndsAt      time.Time              `json:"endsAt"`
	Labels      map[string]value       `json:"labels"`
	Annotations map[string]value       `json:"annotations"`
	URL         string                 `json:"url"`
	Targets     []entity.Ref           `json:"targets"`
	Change      *signals.ChangeDetail  `json:"change"`
	Finding     *signals.FindingDetail `json:"finding"`
}

// value is a text, or a number or a truth value as JSON spells it.
type value string

func (v *value) UnmarshalJSON(b []byte) error {
	switch {
	case b[0] == '"':
		return json.Unmarshal(b, (*string)(v))
	case b[0] == '{' || b[0] == '[':
		return signals.ErrPayload
	case string(b) != "null":
		*v = value(b)
	}
	return nil
}

func texts(m map[string]value) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = string(v)
	}
	return out
}

func parse(raw *signals.RawGroup) (*signals.Parsed, error) {
	var list struct {
		Signals   *[]item `json:"signals"`
		Truncated int     `json:"truncated"`
	}
	if err := signals.Decode(raw.Body, &list); err != nil {
		return nil, err
	}
	if list.Signals == nil { // one signal on its own
		var one item
		if err := signals.Decode(raw.Body, &one); err != nil {
			return nil, err
		}
		if one.ID == "" {
			return nil, fmt.Errorf("%w: it has neither signals nor an id", signals.ErrPayload)
		}
		list.Signals = &[]item{one}
	}
	out := &signals.Parsed{Truncated: list.Truncated}
	for _, x := range *list.Signals {
		s := signals.Signal{Kind: cmp.Or(x.Kind, signals.Alert), State: cmp.Or(x.State, signals.Firing), SourceID: x.ID, Labels: texts(x.Labels), Annotations: texts(x.Annotations),
			StartsAt: x.StartsAt.UTC(), EndsAt: x.EndsAt.UTC(), URL: x.URL, Targets: x.Targets, Change: x.Change, Finding: x.Finding}
		s.IdempotencyKey = s.SourceID
		switch {
		case s.Kind == signals.Alert && !s.StartsAt.IsZero():
			s.IdempotencyKey += "@" + s.StartsAt.Format(time.RFC3339Nano)
		case s.Kind == signals.Change && s.Change != nil:
			s.IdempotencyKey = strings.Join([]string{s.SourceID, s.Change.Source, s.Change.App, s.Change.Revision, string(s.Change.Outcome)}, "/")
		}
		out.Signals = append(out.Signals, s)
	}
	if err := out.Check(); err != nil {
		return nil, err
	}
	return out, nil
}
