// SPDX-License-Identifier: Apache-2.0

package pluginmanager

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Root is the path of the plugin operations on the internal listener, and of the list of the rows
// (ADR-067 decision 10). The route of an operation that ended is Root + "/operations/<id>".
const Root = "/v1/admin/plugins"

// Result is a result of the reload queue as the rendering of ADR-062 decision 7 has it, field for
// field.
type Result = wire.Result

// Answer is one line of what a request to Root answers, one JSON object. An operation
// answers a line with its Result as it stands once that has an id and is not final, and then the
// last line, with its Change. A request that is refused before there is an id has that line alone,
// under a status that says so (ADR-067 decision 10). An answer that is cut before its last line says
// nothing of the operation, for which its id asks.
type Answer struct {
	Result *Result            `json:"result,omitempty"`
	Change *operations.Change `json:"change,omitempty"`
	Purged *wire.Purged       `json:"purged,omitempty"`
	// Drained is nil in every other answer, and an empty list is written.
	Drained []wire.Drained `json:"drained,omitzero"`
	Error   *wire.Error    `json:"error,omitempty"`
}

// Line returns a as one line.
func (a Answer) Line() []byte {
	b, err := json.Marshal(a)
	if err != nil {
		panic(err) // the types hold strings, numbers and lists only
	}
	return append(b, '\n')
}

// Changes is the last line of an operation that did ch and ended with err.
func Changes(ch operations.Change, err error) Answer {
	a := Answer{Result: ch.Result, Change: &ch, Error: Failure(err)}
	if ch.Error != nil && a.Error != nil { // the queue took no submission, and says why
		causes := append(slices.Clone(ch.Error.Causes), wire.CauseSubmission)
		for _, cause := range a.Error.Causes {
			if !slices.Contains(causes, cause) {
				causes = append(causes, cause)
			}
		}
		a.Error = &wire.Error{Text: a.Error.Text, Causes: causes}
	}
	return a
}

// named are the errors of operations and of this definition with the cause of each.
var named = []struct {
	err   error
	cause string
}{
	{operations.ErrUsage, wire.CauseRequest}, {operations.ErrRefused, wire.CauseRefused}, {operations.ErrLocked, wire.CauseBusy},
	{operations.ErrRebuildRequired, wire.CauseRebuild}, {operations.ErrSubmission, wire.CauseSubmission}, {operations.ErrNotStopped, wire.CauseNotStopped},
	{operations.ErrNotPurged, wire.CauseNotPurged}, {ErrApproval, wire.CauseApproval}, {ErrCaller, wire.CausePeer},
	{ErrNoAct, wire.CauseUnknown}, {operations.ErrLayer, wire.CauseGit},
	{&operations.Stop{Cause: operations.StopUntrusted}, wire.CauseUntrusted},
	{&operations.Stop{Cause: operations.StopGate}, wire.CauseGate},
	{&operations.Stop{Cause: operations.StopTaken}, wire.CauseTakenDown},
	{&operations.Stop{Cause: operations.StopInstalled}, wire.CauseInstalled},
	{&operations.Stop{Cause: operations.StopKey}, wire.CauseKeyChanged},
	{operations.ErrNotAdded, wire.CauseNotAdded}, {operations.ErrTwoPeople, wire.CauseTwoPeople},
	{operations.ErrUnreachable, wire.CauseUnreachable},
	{operations.ErrChanged, wire.CauseChanged}, {ErrSecretsWriteDenied, wire.CauseSecretsWrite},
}

// Failure is err as an answer carries it, with every cause that it matches, nil for nil.
func Failure(err error) *wire.Error {
	e := wire.EncodeError(err)
	if e == nil {
		return nil
	}
	for _, c := range named {
		var matches bool
		if stop, ok := c.err.(*operations.Stop); ok {
			matches = hasStop(err, stop.Cause)
		} else {
			matches = errors.Is(err, c.err)
		}
		if matches && !e.Has(c.cause) {
			e.Causes = append(e.Causes, c.cause)
		}
	}
	if _, ok := errors.AsType[*operations.FieldError](err); ok {
		e.Causes = append(e.Causes, wire.CauseConfig)
	}
	if errors.Is(err, tenants.ErrDenied) {
		e.Causes = append(e.Causes, wire.CausePeer)
	}
	if len(e.Causes) == 0 && errors.Is(err, kernel.ErrInactive) {
		e.Causes = append(e.Causes, wire.CauseClosed)
	}
	return e
}

// A Stop names its cause by value, not by error identity. A joined error can name several.
func hasStop(err error, cause string) bool {
	stop, ok := errors.AsType[*operations.Stop](err)
	if !ok {
		return false
	}
	if stop != nil && stop.Cause == cause {
		return true
	}
	switch err := err.(type) {
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(err.Unwrap(), func(e error) bool { return hasStop(e, cause) })
	case interface{ Unwrap() error }:
		return hasStop(err.Unwrap(), cause)
	}
	return false
}

// Ended is what the method of operations returned whose Change the last line a carries: the
// reverse of Changes, for a client. A request that no operation answered, with no Change, is
// operations.ErrSubmission, with the refusal in Change.Error.
func (a Answer) Ended() (operations.Change, error) {
	if a.Change == nil {
		if a.Error == nil {
			return operations.Change{}, fmt.Errorf("%w: %s: the process answered in another form", operations.ErrSubmission, operations.VerdictUnknown)
		}
		return operations.Change{Error: a.Error}, fmt.Errorf("%w: %s: %s", operations.ErrSubmission, operations.SubmitRefused, a.Error.Text)
	}
	ch := *a.Change
	ch.Result = a.Result
	if a.Error == nil {
		return ch, nil
	}
	if ch.Result == nil && a.Error.Has(wire.CauseSubmission) {
		causes := slices.DeleteFunc(slices.Clone(a.Error.Causes), func(c string) bool { return c == wire.CauseSubmission || c == wire.CauseNotStopped })
		if len(causes) > 0 {
			ch.Error = &wire.Error{Text: a.Error.Text, Causes: causes}
		}
	}
	return ch, Err(a.Error)
}

// Err is the error that e says, which matches each error of operations and of this definition that
// e names by its cause, nil for nil.
func Err(e *wire.Error) error {
	if e == nil {
		return nil
	}
	return answered{e}
}

type answered struct{ e *wire.Error }

func (a answered) Error() string { return a.e.Text }

func (a answered) Is(target error) bool {
	if target == operations.ErrUsage && a.e.Has(wire.CauseConfig) {
		return true
	}
	for _, c := range named {
		if a.e.Has(c.cause) && errors.Is(c.err, target) {
			return true
		}
	}
	return false
}

func (a answered) Unwrap() []error {
	var stops []error
	for _, c := range named {
		if stop, ok := c.err.(*operations.Stop); ok && a.e.Has(c.cause) {
			stops = append(stops, &operations.Stop{Cause: stop.Cause, Reason: strings.TrimPrefix(a.e.Text, stop.Error())})
		}
	}
	return stops
}
