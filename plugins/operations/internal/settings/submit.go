// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"fmt"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Command is the reload source of a settings write.
const Command = "plugin configure"

// Submit uses the switch's outcome rules without relaying text from a plugin's decoder.
func Submit(ctx context.Context, r def.ConfigureRequest, p Plan, ch *def.Change) (result, rollback error, wait reload.ID) {
	q := submit.Request{Home: r.Home, Profile: r.Profile, Command: Command, Actor: r.Actor, AcceptLoss: r.AcceptLoss,
		Wait: r.Wait, ConnectWait: r.ConnectWait, Stage: r.Stage}
	o := submit.Offline(q)
	var err error
	if r.Reload != nil {
		told := r.Told
		if told != nil {
			told = func(v wire.Result) {
				hideResult(&v)
				r.Told(v)
			}
		}
		o, err = submit.Here(ctx, r.Reload, told, q)
	} else if ctx.Err() != nil {
		return nil, ctx.Err(), 0
	}
	if err != nil && !o.Sent {
		return nil, err, 0
	}
	hideResult(o.Result)
	hideError(o.Error)
	target := r.Rows[0].Row
	command := q.Command
	var more []string
	if len(p.Activating) != 0 {
		command, target, more = reload.CommandEnable, p.Activating[0], p.Activating[1:]
	} else if len(p.Disabling) != 0 {
		command, target, more = reload.CommandDisable, p.Disabling[0], p.Disabling[1:]
	}
	result = submit.Record(r.Home, r.Profile, command, target, o, err, ch, nil, func(*wire.Result) string {
		return "the generation did not accept the settings"
	}, more...)
	if o.Restore() {
		return result, result, 0
	}
	if r.Reload != nil && o.Kind == submit.Unknown {
		return result, nil, o.IDs[len(o.IDs)-1]
	}
	if result == nil && o.Result != nil && o.Result.Digest != fmt.Sprintf("%x", p.Candidate.Composition.Digest) {
		result = fmt.Errorf("%w: the applied generation differs from the rendered change", def.ErrSubmission)
	}
	for _, id := range p.Disabling {
		if result == nil && o.Result != nil && !def.Shows(o.Result, reload.CommandDisable, id) {
			result = fmt.Errorf("%w: row %s did not switch off", def.ErrSubmission, id)
		}
	}
	return result, nil, 0
}

func hideError(e *wire.Error) {
	if e != nil && e.Text != "" {
		e.Text = "the generation did not accept the settings"
	}
}

// submit.Here encodes a fresh wire result for each callback and final result.
func hideResult(r *wire.Result) {
	if r == nil {
		return
	}
	hideError(r.Error)
	for i := range r.Admission.Denied {
		r.Admission.Denied[i].Reason = "the row was denied"
	}
	for i := range r.Report.Rows {
		r.Report.Rows[i].Detail = ""
	}
	if r.Rollback != nil {
		hideError(r.Rollback.Error)
		for i := range r.Rollback.Report.Rows {
			r.Rollback.Report.Rows[i].Detail = ""
		}
	}
}
