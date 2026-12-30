// SPDX-License-Identifier: Apache-2.0

package pluginmanager

import (
	"errors"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Ask is an act that a person asks for with Start (added at 0.3; ADR-073 decision 10).
type Ask struct {
	// ID is that of the form: 64 hex digits, a hash over a random number of the form, the person and the
	// request. A form that is sent twice is one act.
	ID string
	// Do is Install, Enable, Disable, Remove or Configure.
	Do string
	// Install: Spec is an oci:// reference or an id of Index, and Digest what the person read.
	Spec, Index, Digest string
	// Enable and Disable: the rows, all of one plugin, that go on or off together. Remove: Target is the id of the plugin.
	Rows   []string
	Target string
	// Configure: what was written for each row of one plugin, and whether they go on in the same act. The record has the
	// names of the fields and no value (added at 0.4).
	Settings []operations.RowConfig
	On       bool
	// Undoes is the act that this one takes back, "" for none. Do and the rest then come from its record.
	Undoes string
}

// Act is the record of one, which the page reads. It is kept for ActsKept, and the audit chain for good.
type Act struct {
	ID      string   `json:"id"`
	Do      string   `json:"do"`
	Target  string   `json:"target"` // the id of the plugin or of the bundle
	Title   string   `json:"title"`  // what its publisher calls it, "" where nobody knows
	Version string   `json:"version"`
	Digest  string   `json:"digest"`
	Spec    string   `json:"spec"`
	Index   string   `json:"index"`
	Rows    []string `json:"rows"`
	Fields  []string `json:"fields"` // of a Configure: <row>.<field> of each that was written, sorted
	On      bool     `json:"on"`
	By      string   `json:"by"` // the subject who asked
	Undoes  string   `json:"undoes"`
	Undone  string   `json:"undone"` // the act that took it back, "" while none has
	// Undo is what would take it back now, Enable, Disable, Remove or Configure, and "" where nothing would: it has not
	// passed, it was undone, or the plugin is not as it left it.
	Undo   string    `json:"undo"`
	At     time.Time `json:"at"`
	Stages []Stage   `json:"stages"`
	End    string    `json:"end"` // one of the Ends, "" while it goes on
	Ended  time.Time `json:"ended,omitzero"`
	// Cause is one of the causes of wire or of operations.Stop, and Says the error for whoever may see it. No
	// value of a config is in it.
	Cause string `json:"cause"`
	Says  string `json:"says"`
	// Restarted are the rows of the site that the generation started again, and Command what a person runs on
	// the host after it: the stop of a unit that the server did not start.
	Restarted []string `json:"restarted"`
	Command   string   `json:"command"`
}

// Stage is one stage of an act: one of those of operations, or StageAsked.
type Stage struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

// StageAsked is the first one: the record is written.
const StageAsked = "asked"

// The Ends of an act (ADR-073 decision 11).
const (
	EndPassed      = "passed"      // it is done, and the site shows it
	EndRefused     = "refused"     // nothing was written
	EndUndone      = "undone"      // the generation did not hold, and the files from before are back
	EndGit         = "git"         // a layer above decides the row, and nothing was written
	EndUnknown     = "unknown"     // nobody can tell: the site may be between two states
	EndInterrupted = "interrupted" // the process ended before it did
)

// ActsKept is how long an act is kept.
const ActsKept = 90 * 24 * time.Hour

// ErrNoAct is an id that no act has.
var ErrNoAct = errors.New("pluginmanager: there is no such act")

// Page is a part of the acts, the newest first. Next is what Acts takes for the part after it, "" for none.
type Page struct {
	Acts []Act  `json:"acts"`
	Next string `json:"next"`
}

// Review is what stands at a spec.
type Review = operations.Review
