// SPDX-License-Identifier: Apache-2.0

package submit

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Record describes how the submission of command on target ended. end is why nobody
// heard the verdict, where that is so.
func Record(home, profile, command, target string, o Outcome, end error, ch *def.Change, overridden *string, describe func(*wire.Result) string, more ...string) error {
	ch.Result, ch.Error, ch.IDs, ch.Last = o.Result, o.Error, o.IDs, o.Last
	restart := "; restart the process, which then boots the restored files (08:244)"
	ids := fmt.Sprintf("operation %v, last status %q", o.IDs, o.Last)
	switch { // the process may have taken the request: the files stay
	case errors.Is(end, context.Canceled) || errors.Is(end, context.DeadlineExceeded):
		ids += fmt.Sprintf("; interrupted (%v), and the process may go on to apply it", end)
	case end != nil:
		ids += "; " + end.Error()
	}
	switch o.Kind {
	case NotRunning:
		ch.Outcome = def.NotRunning
		suffix := "; the change applies when it starts"
		if overridden != nil && *overridden != "" {
			suffix = ", and " + *overridden
		}
		ch.Notes = append(ch.Notes, fmt.Sprintf("no process runs %s on %s%s", profile, home, suffix))
	case RestartRequired:
		ch.Outcome, ch.Reason = def.RestartRequired, def.ReasonNoAnswer
		return fmt.Errorf("%w: restart-required: the process that runs %s took no request where %s says; the change applies at the next start", def.ErrSubmission, profile, filepath.Join(home, "run/admin.json"))
	case Final:
		if i := slices.IndexFunc(more, func(id string) bool { return !def.Shows(o.Result, command, id) }); i >= 0 {
			target = more[i]
		}
		switch r := o.Result; {
		case r.Status != reload.Passed && r.Error.Has(wire.CauseStateUnknown):
			return fmt.Errorf("%w: %s: %s%s", def.ErrSubmission, r.Status, r.Error.Text, restart)
		case r.Status != reload.Passed:
			return fmt.Errorf("%w: %s at generation %d: %s", def.ErrSubmission, r.Status, r.Generation, describe(r))
		case !def.Shows(r, command, target):
			return fmt.Errorf("%w: passed at generation %d, and %s %s does not show: a later layer, the site layer %s or a --patch file of the process, overrides it",
				def.ErrSubmission, r.Generation, command, target, filepath.Join(home, "aiops.patch.yml"))
		}
		ch.Notes = append(ch.Notes, fmt.Sprintf("passed at generation %d, digest %s", o.Result.Generation, o.Result.Digest))
	case Refused:
		if o.Error.Has(wire.CauseStateUnknown) {
			return fmt.Errorf("%w: %s: %s%s", def.ErrSubmission, def.SubmitRefused, o.Error.Text, restart)
		}
		return fmt.Errorf("%w: %s: %s", def.ErrSubmission, def.SubmitRefused, o.Error.Text)
	default: // NoFinal, Unknown
		return fmt.Errorf("%w: %s: %s", def.ErrSubmission, o.Kind, ids)
	}
	return nil
}
