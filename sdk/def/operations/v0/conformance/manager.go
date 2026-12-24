// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	reloadfake "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0/fake"
)

// The cases of a caller in the process that runs the profile (0.8; ADR-067 decisions 2 and 4).
const (
	caseQueue    = "operations.O68 a caller that hands over the queue of its process has each change submitted there, and is told before the end"
	casePurger   = "operations.O69 a caller that hands over the purge of its process has it asked once, under the lock"
	caseIncoming = "operations.O70 an install by a digest reads what was left under incoming, and answers what it installed"
)

// queued is what the queue of the process answers, and the result with which it is told to end.
func queued(t *testing.T, mount Mount) {
	for _, end := range []reload.Result{{Status: reload.Passed, Generation: 7}, {Status: reload.RolledBack, Err: reload.ErrVerdict}} {
		u := use(t, mount, Setup{})
		if err := u.install(u.signedPack(), "dev"); err != nil {
			t.Fatal(err)
		}
		before := u.homeOf("dev")
		q, _ := reloadfake.New()
		q.Next = &reload.Result{Status: reload.Running}
		r := operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: PackSummary.ID}
		var told []reload.Status
		r.Reload, r.Told = q, func(w wire.Result) { told = append(told, w.Status); q.Finish(w.ID, end) }
		ch, err := u.ops.Remove(t.Context(), r)
		passed := end.Status == reload.Passed
		if passed != (err == nil) || !passed && !errors.Is(err, operations.ErrSubmission) || ch.Result == nil || ch.Result.Status != end.Status || ch.Result.Generation != end.Generation {
			t.Errorf("an operation that ended %s: %+v, %v", end.Status, ch, err)
		}
		if !slices.Equal(told, []reload.Status{reload.Running}) || len(q.Submissions()) != 1 || q.Submissions()[0].Source != reload.SourcePrefix+reload.CommandRemove {
			t.Errorf("told %q of the submissions %+v; want one of plugin remove, running", told, q.Submissions())
		}
		if after := u.homeOf("dev"); passed == reflect.DeepEqual(after, before) {
			t.Errorf("after an operation that ended %s the home holds %+v, before it %+v", end.Status, after, before)
		}
	}
	u := use(t, mount, Setup{})
	if ch, err := u.ops.Settle(t.Context(), operations.SettleRequest{Caller: u.caller(), Home: u.s.Home, ID: 1}); err != nil || len(ch.Notes) != 0 {
		t.Errorf("Settle with nothing to settle = %+v, %v", ch, err)
	}
}

func purger(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	u.trust(operations.TrustRequest{KeyFile: u.key("author"), IDs: []string{"acme/*"}}) // which makes the home
	var asked []string
	r := operations.PurgeRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", Scope: ledger, Confirm: true, ExternalCleared: []string{"mail"}}
	r.Purger = func(_ context.Context, scope string, cleared []string) (*wire.Purged, *wire.Error) {
		asked = append(asked, scope+" "+cleared[0])
		return &wire.Purged{Scope: scope, Namespaces: []wire.Namespace{{Kind: "kv", Name: ledger}}}, nil
	}
	p, err := u.ops.Purge(t.Context(), r)
	if err != nil || len(p.Namespaces) != 1 || !slices.Equal(asked, []string{ledger + " mail"}) {
		t.Errorf("Purge = %+v, %v, and the process was asked for %q", p, err, asked)
	}
}

func incoming(t *testing.T, mount Mount) {
	u := use(t, mount, Setup{})
	layout := u.signedPack()
	digest := u.inspect(layout).Digest
	// As aiopsctl leaves it. A fake that writes no layout has nothing to copy, and knows what it packed.
	_ = os.CopyFS(filepath.Join(u.s.Home, "incoming", strings.Replace(digest, ":", "-", 1)), os.DirFS(layout))
	q, _ := reloadfake.New()
	c := u.caller()
	c.Reload = q
	ch, err := u.ops.Install(t.Context(), operations.InstallRequest{Caller: c, Home: u.s.Home, Profile: "dev", Incoming: digest})
	if err != nil || ch.Artifact != (operations.Locked{ID: PackSummary.ID, Digest: digest}) {
		t.Errorf("Install = %+v, %v; want %s at %s", ch, err, PackSummary.ID, digest)
	}
}
