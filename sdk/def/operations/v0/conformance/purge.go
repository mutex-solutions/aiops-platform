// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
)

// The cases of plugin purge (0.7; ADR-061 decision 86; ADR-042).
const (
	casePurgeConfirm = "operations.O53 plugin purge without confirmation, or with no id, is a usage error and sends nothing"
	casePurgeAnswer  = "operations.O54 plugin purge answers what the process dropped, asks once and changes nothing in the home"
	casePurgeProcess = "operations.O55 plugin purge with no process that answers is refused, and one with a lost answer is not confirmed"
	casePurgeCleared = "operations.O67 plugin purge names what the operator cleared by hand, and refuses a name that no namespace has"
	casePurgeRefused = "operations.O56 a purge that the process refuses changes nothing, and one that fails is not confirmed"
)

const ledger = "acme/ledger"

// purging is a home whose process answers each purge as answer says, and what was asked: the
// scope, and behind it what the operator cleared.
func purging(t *testing.T, mount Mount, s Setup, answer func(scope string) (*wire.Purged, *wire.Error)) (*user, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	s.Purge = func(scope string, cleared []string) (*wire.Purged, *wire.Error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, strings.Join(append([]string{scope}, cleared...), " "))
		return answer(scope)
	}
	return use(t, mount, s), func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(asked) }
}

func (u *user) purge(scope string, confirm bool, cleared ...string) (operations.Purged, error) {
	return u.ops.Purge(u.t.Context(), operations.PurgeRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Scope: scope, Confirm: confirm, ExternalCleared: cleared,
		ConnectWait: time.Second, Wait: 5 * time.Second})
}

func dropped(ns ...wire.Namespace) func(string) (*wire.Purged, *wire.Error) {
	return func(scope string) (*wire.Purged, *wire.Error) {
		return &wire.Purged{Scope: scope, Namespaces: append([]wire.Namespace{}, ns...)}, nil
	}
}

func failing(text string, causes ...string) func(string) (*wire.Purged, *wire.Error) {
	return func(string) (*wire.Purged, *wire.Error) { return nil, wire.NewError(text, causes...) }
}

func purgeConfirm(t *testing.T, mount Mount) {
	u, asked := purging(t, mount, Setup{}, dropped(wire.Namespace{Kind: "kv", Name: ledger}))
	if _, err := u.purge(ledger, false); !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), ledger) || !strings.Contains(err.Error(), "cannot be recovered") {
		t.Errorf("a purge with no confirmation: %v; want ErrUsage that names %s and says that the data cannot be recovered", err, ledger)
	}
	for _, scope := range []string{"", strings.Repeat("x", wire.MaxScope+1)} {
		if _, err := u.purge(scope, true); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("a purge of a scope of %d bytes: %v; want ErrUsage", len(scope), err)
		}
	}
	for _, q := range []operations.PurgeRequest{{Profile: "dev"}, {Home: "relative", Profile: "dev"}, {Home: u.s.Home, Profile: "a/b"}} {
		q.Caller, q.Scope, q.Confirm = u.caller(), ledger, true
		if _, err := u.ops.Purge(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("a purge of the profile %q on the home %q: %v; want ErrUsage", q.Profile, q.Home, err)
		}
	}
	if len(asked()) != 0 {
		t.Errorf("the process was asked to purge %q; want nothing sent", asked())
	}
}

func purgeAnswer(t *testing.T, mount Mount) {
	want := []wire.Namespace{{Kind: "schema", Name: "acme__ledger"}, {Kind: "kv", Name: ledger}}
	// The home holds what an interrupted write left, which a purge leaves to the next write.
	u, asked := purging(t, mount, Setup{Interrupted: true}, dropped(want...))
	before := u.homeOf("dev")
	got, err := u.purge(ledger, true)
	if err != nil || got.Scope != ledger || !slices.Equal(got.Namespaces, want) {
		t.Errorf("Purge = %+v, %v; want %v of %s", got, err, want, ledger)
	}
	if !slices.Equal(asked(), []string{ledger}) || !reflect.DeepEqual(u.homeOf("dev"), before) {
		t.Errorf("the process was asked to purge %q, and the home reads %+v; want one purge of %s and the home %+v", asked(), u.homeOf("dev"), ledger, before)
	}
	// A mistyped id has nothing on record.
	u, _ = purging(t, mount, Setup{}, dropped())
	if got, err := u.purge("acme/legder", true); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "nothing is recorded for acme/legder") || !strings.Contains(err.Error(), "without a record is deleted") || len(got.Namespaces) != 0 {
		t.Errorf("a purge of what is not on record: %+v, %v; want ErrRefused that says so", got, err)
	}
}

func purgeProcess(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	if _, err := u.purge(ledger, true); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), "no process runs dev") {
		t.Errorf("a purge with no process: %v; want ErrRefused that says so", err)
	}
	for process, want := range map[string]error{operations.ReasonNoAnswer: operations.ErrRefused, operations.VerdictUnknown: operations.ErrNotPurged} {
		u := use(t, mount, Setup{Process: process})
		_, err := u.ops.Purge(t.Context(), operations.PurgeRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Scope: ledger, Confirm: true,
			ConnectWait: 200 * time.Millisecond, Wait: time.Second})
		if !errors.Is(err, want) || errors.Is(err, operations.ErrSubmission) {
			t.Errorf("a purge with the process outcome %s: %v; want %v", process, err, want)
		}
		if process == operations.VerdictUnknown && (err == nil || !strings.Contains(err.Error(), "run the purge again")) {
			t.Errorf("a purge with a lost answer: %v; want that it can be run again", err)
		}
	}
	// Whoever drops the data holds the write lock of the home, and waits no longer than its bound.
	const holder = "a holder of the suite"
	u, asked := purging(t, mount, Setup{Held: holder, LockWait: 50 * time.Millisecond}, dropped())
	if _, err := u.purge(ledger, true); !errors.Is(err, operations.ErrLocked) || !strings.Contains(err.Error(), holder) || len(asked()) != 0 {
		t.Errorf("a purge while the lock is held: %v, asked %q; want ErrLocked naming %q and nothing sent", err, asked(), holder)
	}
}

func purgeCleared(t *testing.T, mount Mount) {
	want := []wire.Namespace{{Kind: "external", Name: "metrics"}, {Kind: "external", Name: "logs"}}
	u, asked := purging(t, mount, Setup{}, dropped(want...))
	if got, err := u.purge(ledger, true, "metrics", "logs"); err != nil || !slices.Equal(got.Namespaces, want) || !slices.Equal(asked(), []string{ledger + " metrics logs"}) {
		t.Errorf("a purge with two names = %+v, %v, asked %q; want %v and both names sent", got, err, asked(), want)
	}
	for _, names := range [][]string{{""}, {"Metrics"}, {"metrics logs"}, {strings.Repeat("m", 64)}, {"metrics", "metrics"}, slices.Repeat([]string{"-"}, 2)} {
		if _, err := u.purge(ledger, true, names...); !errors.Is(err, operations.ErrUsage) || len(asked()) != 1 {
			t.Errorf("a purge that clears %q: %v; want ErrUsage and nothing sent", names, err)
		}
	}
	many := make([]string, 80) // no request holds them
	for i := range many {
		many[i] = strings.Repeat("m", 60) + strconv.Itoa(100+i)
	}
	if _, err := u.purge(ledger, true, many...); !errors.Is(err, operations.ErrUsage) || len(asked()) != 1 {
		t.Errorf("a purge that clears %d names: %v; want ErrUsage and nothing sent", len(many), err)
	}
	if _, err := u.purge(ledger, false, "metrics"); !errors.Is(err, operations.ErrUsage) || len(asked()) != 1 {
		t.Errorf("a purge that clears a name and is not confirmed: %v; want ErrUsage and nothing sent", err)
	}
	text := "durable: the registry holds no such namespace: external \"metrcis\" of " + ledger
	u, _ = purging(t, mount, Setup{}, failing(text, wire.CauseNotRecorded))
	if _, err := u.purge(ledger, true, "metrcis"); !errors.Is(err, operations.ErrRefused) || !strings.Contains(err.Error(), text) {
		t.Errorf("a purge that clears what is not on record: %v; want ErrRefused with %q", err, text)
	}
}

func purgeRefused(t *testing.T, mount Mount) {
	for cause, text := range map[string]string{
		wire.CauseInUse:        "the scope has a row in the running composition: rows [ledger]",
		wire.CauseNoReconciler: "no reconciler declared for the kind: kind [kv]",
		wire.CauseUnavailable:  "no durable row serves this process",
		wire.CauseApproval:     "the purge is not approved: it waits as the approval a1",
	} {
		u, asked := purging(t, mount, Setup{}, failing(text, cause))
		before := u.homeOf("dev")
		got, err := u.purge(ledger, true)
		if !errors.Is(err, operations.ErrRefused) || errors.Is(err, operations.ErrNotPurged) || !strings.Contains(err.Error(), text) || len(got.Namespaces) != 0 {
			t.Errorf("%s: %+v, %v; want ErrRefused with %q", cause, got, err, text)
		}
		if len(asked()) != 1 || !reflect.DeepEqual(u.homeOf("dev"), before) {
			t.Errorf("%s: asked %q, and the home reads %+v; want one request and the home %+v", cause, asked(), u.homeOf("dev"), before)
		}
	}
	// An error with no cause may follow a purge of a part.
	u, asked := purging(t, mount, Setup{}, failing("kind kv: the store is away"))
	if _, err := u.purge(ledger, true); !errors.Is(err, operations.ErrNotPurged) || errors.Is(err, operations.ErrRefused) ||
		!strings.Contains(err.Error(), "the store is away") || !strings.Contains(err.Error(), "run the purge again") || len(asked()) != 1 {
		t.Errorf("a purge that failed: %v, asked %q; want ErrNotPurged with its text, asked once", err, asked())
	}
}
