// SPDX-License-Identifier: Apache-2.0

// Package verifiers is the registry of the checks that run after a write (00-decisions.md section
// 2.2; 03-c3-kernel.md section 8.3; 05-c3-pillars.md section 5.6). A verifier is a contribution: it
// says what it found and never the verdict. The provider of Key is the ledger of changes, which
// asks every verifier and records the one verdict that Judge gives, so that a word such as
// uncertain means the same for every executor.
package verifiers

import (
	"context"
	"errors"
	"fmt"
	"slices"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the verifiers registry, an open key (00-decisions.md section 4.1).
var Key = kernel.NewKey[Registry]("verifiers", 0)

// ErrVerifier refuses a registration of no verifier, or for a question that is none. The refusals
// of a name are those of tenants.Table.
var ErrVerifier = errors.New("verifiers: the registration has no verifier or no question")

// Question is what a verifier answers.
type Question string

// The questions.
const (
	// Condition asks whether what the change was made for is gone. It is asked first, and again
	// until the window of the action ends.
	Condition Question = "condition"
	// Write asks whether the target shows the write. It is asked once the window has ended with the
	// condition not gone, since a write takes its time.
	Write Question = "write"
)

// Finding is what a verifier found.
type Finding string

// The findings: the first two answer Condition and the next two Write. Unreadable answers both: the
// verifier could not look, or has nothing to look at.
const (
	Cleared    Finding = "cleared"
	NotYet     Finding = "not_yet"
	Written    Finding = "written"
	NotWritten Finding = "not_written"
	Unreadable Finding = "unreadable"
)

// Admits reports whether f is an answer to q.
func (q Question) Admits(f Finding) bool {
	switch q {
	case Condition:
		return f == Cleared || f == NotYet || f == Unreadable
	case Write:
		return f == Written || f == NotWritten || f == Unreadable
	}
	return false
}

// Verifier is the contribution. Its method may be called at once for several changes.
type Verifier interface {
	// Verify looks at the target of c, or at what is known of its incident, and says what it
	// found. It writes nothing and may be called again for one change. ctx carries the tenant
	// handle. It returns ctx's error once ctx ends, and kernel.ErrInactive once its row is
	// released. An error counts as Unreadable, and no error holds a credential.
	Verify(ctx context.Context, c changes.Change) (Finding, error)
}

// Registration says where a verifier is filed: its tenant, "" for one of process scope, its row
// and its name.
type Registration = tenants.Registration

// Registry is what Key serves. Once the provider's activation is released every method returns
// kernel.ErrInactive or nothing.
type Registry interface {
	// Register adds v under name for the question q as an effect of c's fiber, labelled
	// Label(name). The tenant is that of the tree that c is in. It returns ErrVerifier, and
	// tenants.ErrName for an empty or taken name.
	Register(c *kernel.Context, name string, q Question, v Verifier) error
	// Inventory returns every registration, of every tenant, sorted by name, then tenant.
	Inventory() []Registration
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "verifiers:" + name }

// Answer is what one verifier said to its question. A verifier that failed, that the guard of the
// ledger cut or withheld, or that gave no answer to its question said Unreadable.
type Answer struct {
	Question Question
	Finding  Finding
}

// Judge gives the verdict on an applied change from the answers of a round, and the reason of an
// uncertain one. ok is false where it is too early for one: a round before the last can only find
// the condition gone. In the last round, the first of these that holds decides:
//
//	the condition is gone for one verifier, and no other says not yet    cleared
//	a verifier does not see the write                                    failed
//	a verifier could not read the target, or none looked                 uncertain, unreadable
//	no verifier knows of the condition                                   uncertain, no_data
//	the write is there and the condition remains                         still_present
func Judge(round []Answer, last bool) (v changes.Verdict, reason string, ok bool) {
	said := func(q Question, f Finding) bool { return slices.Contains(round, Answer{q, f}) }
	switch {
	case said(Condition, Cleared) && !said(Condition, NotYet):
		return changes.VerdictCleared, "", true
	case !last:
		return "", "", false
	case said(Write, NotWritten):
		return changes.VerdictFailed, "", true
	case said(Write, Unreadable) || !said(Write, Written):
		return changes.VerdictUncertain, changes.Unreadable, true
	case !said(Condition, NotYet):
		return changes.VerdictUncertain, changes.NoData, true
	}
	return changes.VerdictStillPresent, "", true
}

// Check returns an error that matches ErrVerifier where v is none or q is no question.
func Check(q Question, v Verifier) error {
	if v == nil || q != Condition && q != Write {
		return fmt.Errorf("%w: %q", ErrVerifier, q)
	}
	return nil
}
