// SPDX-License-Identifier: Apache-2.0

// Package rcacontract is the row rca-contract of aiops-base, which the worker role runs: it says what
// the answer of an investigation is to be, and reads the answer that came (ADR-030 decisions 8 to 13;
// 05-c3-pillars.md section 5.7; 09-c3-estate-and-troubleshooting.md section 5.1). It listens on
// run/answer for the pillars whose group names it. The model reasons, and this row builds each reference
// and sets each flag, whichever harness ran. It calls no model, asks for no second try, and leaves the
// text of the model as it came.
//
// This file holds the row; internal/answer reads the text and builds the reference.
package rcacontract

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mutex-solutions/aiops-platform/plugins/rca-contract/internal/answer"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	signals "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/rca-contract"

// Config is the row config. The contract is no choice of a site.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:     ID,
	Inject: []kernel.Dep{kernel.Need(harnesses.Key), kernel.Need(incidents.Key), kernel.Need(signals.Key)},
	Hooks:  []kernel.HookUse{harnesses.RunAnswer.Use(kernel.DefaultStage)},
	Apply: func(c *kernel.Context, _ *Config) error {
		r := row{incidents.Key.Of(c), signals.Key.Of(c)}
		harnesses.RunAnswer.On(c, kernel.DefaultStage, func(ctx context.Context, x *harnesses.Check, next kernel.Next[*harnesses.Checked]) (*harnesses.Checked, error) {
			got, err := next()
			if err != nil || x.Kind != harnesses.Investigate || !harnesses.Names(c, x.By) {
				return got, err
			}
			own, err := r.check(ctx, x)
			if err != nil {
				return nil, err
			}
			if got != nil { // no listener drops the flag of another one
				own.FollowUp = got.FollowUp
				for _, f := range got.Flags {
					if !slices.Contains(own.Flags, f) {
						own.Flags = append(own.Flags, f)
					}
				}
			}
			return own, nil
		})
		return nil
	},
})

type row struct {
	incidents incidents.Incidents
	signals   signals.Registry
}

// check gives the form of the answer before the run, and behind it what the answer says.
func (r row) check(ctx context.Context, x *harnesses.Check) (*harnesses.Checked, error) {
	if x.StoppedBy == "" {
		return &harnesses.Checked{Spec: incidents.RCASchema()}, nil
	}
	out := &harnesses.Checked{Contract: incidents.RCAv1}
	if x.Answer == nil || x.StoppedBy.Partial() {
		out.Flags = append(out.Flags, incidents.Incomplete)
	}
	if x.Answer == nil {
		return out, nil
	}
	a := answer.Read(x.Answer.Text)
	if a == nil {
		out.Flags = append(out.Flags, incidents.Degraded)
		return out, nil
	}
	if len(a.RootCause.Names) > 0 {
		_, alerts, err := incidents.Tell(ctx, r.incidents, r.signals, x.Subject)
		if err != nil && !errors.Is(err, incidents.ErrNotFound) {
			return nil, err
		}
		a.Reference = answer.Reference(a.RootCause, alerts)
	}
	if a.Reference == (entity.Ref{}) {
		out.Flags = append(out.Flags, incidents.Unresolved)
	}
	a.SuspectListed = a.SuspectChangeID != "" && slices.Contains(given(x.Blocks), a.SuspectChangeID)
	cite(a.Evidence, x.Results)
	answer.Bound(a)
	var err error
	out.Parsed, err = json.Marshal(a)
	return out, err
}

// given are the ids of the changes that the first message of the run lists. No listener of a tenant or
// of an installed artifact fills their stage.
func given(blocks []harnesses.Block) (out []string) {
	for _, b := range blocks {
		if b.Stage == "changes" && b.Name == "changes" {
			out = append(out, changes.CandidateIDs(b.Text)...)
		}
	}
	return out
}

// cite says of each result that the answer names what it is of, by the transcript.
func cite(evidence []incidents.Evidence, results []*harnesses.ToolResult) {
	for i := range evidence {
		e := &evidence[i]
		for _, r := range results {
			if r.Result == "" || r.Result != e.Result {
				continue
			}
			if e.Found, e.Tool = true, r.Tool; r.Reference != nil {
				e.Operation, e.Query, e.From, e.To, e.Link = r.Reference.Operation, r.Reference.Query, r.Reference.From, r.Reference.To, r.Reference.Link
			}
		}
	}
}
