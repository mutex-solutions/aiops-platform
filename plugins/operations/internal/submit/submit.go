// SPDX-License-Identifier: Apache-2.0

// Package submit is the way of a change to the process that runs a profile, internal to the
// operations plugin (ADR-062 decisions 9 to 11; ADR-067 decisions 2 and 10): what
// <home>/run/status.json says of the process, the requests of aiopsctl to its plugin manager
// (ask.go), and, in that process itself, the submission to the queue (here.go). The library's
// Install, Enable, Disable and Remove ask first and write nothing where the manager answers; where
// nobody does they write the files, and Offline says when those apply.
package submit

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// The defaults of --connect-wait and --wait (ADR-062 decisions 9 and 10), and how
// often a dial is tried again within the connect window. The default window holds the
// load, drain and dispose deadlines of the rows that a generation restarts between the reload
// queue and the listener, at the defaults of ADR-059 decision 30; a site whose --limits raises them
// raises the flag.
const (
	DefaultConnectWait = 60 * time.Second
	DefaultWait        = 10 * time.Minute
	retryEvery         = 100 * time.Millisecond
)

// Request is one submission of a command.
type Request struct {
	Home    string // $AIOPS_HOME
	Profile string // the profile the command changes
	Command string // reload.CommandEnable, CommandDisable, CommandRemove or CommandInstall
	// AcceptLoss names the definitions whose rows may be lost; the second submission has them too.
	AcceptLoss []string
	// Actor is who asked, for Here alone: the process that is asked names who its verifiers let in.
	Actor string
	// ConnectWait bounds each connection, retried every 100 ms; Wait bounds the
	// whole wait for the final result. Zero takes the default.
	ConnectWait, Wait time.Duration
	// Stage hears submitted once, as soon as Here has the first operation id.
	Stage func(string)
}

// Kind is the row of the outcome table of ADR-062 decision 11 that applies.
type Kind string

// The kinds.
const (
	// Final: a final result, in Result. With status abandoned it holds state-unknown,
	// since one without it is submitted once more.
	Final Kind = "final"
	// Refused: the queue took no submission, and says why in Error.
	Refused Kind = def.SubmitRefused
	// NotRunning: status.json is absent, says stopped or names another profile; the
	// change applies when the process starts.
	NotRunning Kind = "not-running"
	// RestartRequired: a process runs the profile and took no request within the connect
	// window; the change applies at the next start.
	RestartRequired Kind = "restart-required"
	// NoFinal: the second submission ended with no final result either.
	NoFinal Kind = def.NoFinalResult
	// Unknown: Wait elapsed, or the connection was lost beyond the connect window,
	// after a request was sent.
	Unknown Kind = def.VerdictUnknown
)

// Outcome is what a submission came to.
type Outcome struct {
	Kind   Kind
	Result *wire.Result  // Final
	Error  *wire.Error   // Refused
	IDs    []reload.ID   // every operation id, oldest first
	Last   reload.Status // the last status that was heard, "" for none
	// untouched: NoFinal where each operation was abandoned without state-unknown, so
	// no generation touched the tree; Sent: the queue took a submission.
	untouched bool
	Sent      bool
}

// Restore reports whether the command restores its snapshot, the Files column of the
// table of ADR-062 decision 11: after a refusal before an id, a final result that
// refuses or fails the generation, and a second operation abandoned before its
// generation touched the tree. Otherwise the files are kept: they apply at the next
// start, the tree runs them, or the verdict is unknown.
func (o Outcome) Restore() bool {
	switch o.Kind {
	case Refused:
		return true
	case Final:
		return o.Result.Status != reload.Passed
	case NoFinal:
		return o.untouched
	}
	return false
}

// Offline is the outcome of a write that aiopsctl made itself, since no process runs the profile or
// the one that does took no request within the connect window.
func Offline(r Request) Outcome {
	if Running(r.Home, r.Profile) {
		return Outcome{Kind: RestartRequired}
	}
	return Outcome{Kind: NotRunning}
}

// bounded returns r with the defaults of the waits that it leaves out.
func (r Request) bounded() Request {
	if r.ConnectWait <= 0 {
		r.ConnectWait = DefaultConnectWait
	}
	if r.Wait <= 0 {
		r.Wait = DefaultWait
	}
	return r
}

// Running reports whether a process runs profile on home, as ProcessOf reads it.
func Running(home, profile string) bool {
	_, ok := ProcessOf(home, profile)
	return ok
}

// ProcessOf reports whether status.json says that a process runs profile on home, and
// what it says of that process. A file that does not read as JSON names no phase, so it
// counts as running. A process.lock whose flock is free says that no server runs, whatever
// the status of a killed one says (ADR-062 decision 2); the shared lock is held for an
// instant only.
func ProcessOf(home, profile string) (st reload.ProcessStatus, runs bool) {
	if f, err := os.Open(filepath.Join(home, reload.RunDir, "process.lock")); err == nil {
		free := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == nil
		_ = f.Close()
		if free {
			return st, false
		}
	}
	b, err := os.ReadFile(filepath.Join(home, reload.RunDir, reload.StatusFile))
	if errors.Is(err, fs.ErrNotExist) {
		return st, false
	}
	if err != nil || json.Unmarshal(b, &st) != nil {
		return reload.ProcessStatus{}, true
	}
	return st, st.Phase != reload.PhaseStopped && st.Profile == profile
}
