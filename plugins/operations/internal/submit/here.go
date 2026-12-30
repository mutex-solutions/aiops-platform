// SPDX-License-Identifier: Apache-2.0

package submit

import (
	"context"
	"errors"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Here submits r.Command to q, the queue of this process, for the plugin manager, and waits for the
// outcome by ADR-062 decision 10: a result that is abandoned with no generation applied, or
// that the queue does not know any more, is submitted once more. told gets each result that has an
// id and is not final. An end of ctx after the queue took the request is Unknown, with Sent.
func Here(ctx context.Context, q reload.Reload, told func(wire.Result), r Request) (Outcome, error) {
	o := Outcome{untouched: true}
	within, cancel := context.WithTimeout(ctx, r.bounded().Wait)
	defer cancel()
	for range 2 {
		id, err := q.Submit(ctx, reload.Op{Source: reload.SourcePrefix + r.Command, Actor: r.Actor, AcceptLoss: r.AcceptLoss})
		if err != nil {
			o.Kind, o.Error = Refused, wire.EncodeError(err)
			return o, nil
		}
		o.Sent, o.IDs = true, append(o.IDs, id)
		if len(o.IDs) == 1 && r.Stage != nil {
			r.Stage(def.StageSubmitted)
		}
		if now, ok := q.Result(id); ok {
			if o.Last = now.Status; !now.Status.Done() && told != nil {
				told(wire.EncodeResult(now))
			}
		}
		res, err := q.Await(within, id)
		switch {
		case errors.Is(err, reload.ErrUnknown):
			o.untouched = false
			continue
		case err != nil:
			o.Kind = Unknown
			return o, ctx.Err()
		}
		o.Last = res.Status
		if res.Status == reload.Abandoned && !errors.Is(res.Err, reload.ErrStateUnknown) {
			continue
		}
		w := wire.EncodeResult(res)
		o.Kind, o.Result = Final, &w
		return o, nil
	}
	o.Kind = NoFinal
	return o, nil
}
