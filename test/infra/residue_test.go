// SPDX-License-Identifier: Apache-2.0

package infra

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	ledgertwo "github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger-two"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
	"github.com/mutex-solutions/aiops-platform/test/internal/residue"
)

// The rows of the installed artifacts.
const (
	ledgerRow    = "ledger:ledger"
	ledgerTwoRow = "ledger-two:ledger-two"
	callbacksRow = "callbacks-a:callbacks-a"
)

// ledgerKinds are the kinds under which the registry holds the namespaces of a ledger, and
// toyKinds those of a plugin with a kv prefix, a blob prefix and a secret scope.
var (
	ledgerKinds = []string{"blob", "events", "jobs", "kv", "schema", "secrets"}
	toyKinds    = []string{"blob", "kv", "secrets"}
)

// stepX6 is the residue case of ADR-064 decision 33 on the site: for a plugin of the release, a
// pack and a remote plugin, each an installed artifact that has filled every kind of namespace
// that it declares, what it wrote stays after plugin disable and after plugin remove, and
// nothing of it is left after plugin purge.
func (s *site) stepX6(t *testing.T, specs map[string]string) {
	t.Run("plugin", func(t *testing.T) {
		s.install(t, specs[ledger.ID])
		s.row(t, "enable", ledgerRow)
		s.fills(t, ledger.ID, false)
		s.goes(t, ledger.ID, ledgerRow, residue.Kinds(), ledgerKinds, drops(ledger.ID)...)
	})

	t.Run("pack", func(t *testing.T) {
		held := func(id string) []string {
			return []string{"kv entry " + id + " " + scoped.Name, "object aiops/default/" + id + "/" + scoped.Name, "secret " + scoped.Name}
		}
		for _, id := range []string{vaultOne, vaultTwo} {
			s.install(t, specs[id])
			s.row(t, "enable", path.Base(id)+":keeps")
		}
		for id, r := range s.calls(t, "put v", path.Base(vaultOne), path.Base(vaultTwo)) {
			if r.Error != "" {
				t.Fatalf("a put of %s: %s", id, r.Error)
			}
		}
		for _, id := range []string{vaultOne, vaultTwo} {
			if got := s.names(t, id); !slices.Equal(got, held(id)) {
				t.Fatalf("the pack %s holds %q, want %q", id, got, held(id))
			}
		}
		s.goes(t, vaultOne, path.Base(vaultOne)+":keeps", []string{residue.Entry, residue.Object, residue.Secret}, toyKinds,
			"blob "+vaultOne, "kv "+vaultOne, "secrets "+vaultOne)
		// The second pack instantiates the same plugin, and keeps what it holds and serves it.
		if got := s.names(t, vaultTwo); !slices.Equal(got, held(vaultTwo)) {
			t.Errorf("after the purge of the other pack %s holds %q, want %q", vaultTwo, got, held(vaultTwo))
		}
		s.records(t, "after the purge of the other pack", vaultTwo, "active", toyKinds...)
		name := path.Base(vaultTwo)
		if got, want := s.calls(t, "get", name)[name].Reply, (scoped.Values{KV: "v", Blob: "v", Secret: "v"}).Reply(name, "get"); got != want {
			t.Errorf("the second pack answers %q, want %q", got, want)
		}
	})

	t.Run("remote", func(t *testing.T) {
		s.install(t, specs[callbacks])
		s.instance(t, callbacks)
		s.row(t, "enable", callbacksRow)
		name := path.Base(callbacks)
		for _, c := range []map[string]string{
			{"op": "kv.set", "key": "k", "value": "v"}, {"op": "kv.set", "key": "k2", "value": "v"},
			{"op": "blob.put", "key": "o", "value": "v"}, {"op": "blob.put", "key": "a/b", "value": "v"},
		} {
			c["to"] = name
			msg, _ := json.Marshal(c) // strings alone
			if r := s.calls(t, string(msg), name)[name]; r.Error != "" {
				t.Fatalf("the call %s: %s", msg, r.Error)
			}
		}
		if got, want := s.names(t, callbacks), []string{"kv entry " + callbacks + " k", "kv entry " + callbacks + " k2",
			"object aiops/default/" + callbacks + "/a/b", "object aiops/default/" + callbacks + "/o"}; !slices.Equal(got, want) {
			t.Fatalf("the remote plugin holds %q, want %q", got, want)
		}
		// No path puts a secret in the scope of a remote plugin at S3, so its purge shows by
		// the record alone (decision 33).
		s.goes(t, callbacks, callbacksRow, []string{residue.Entry, residue.Object}, toyKinds, "blob "+callbacks, "kv "+callbacks, "secrets "+callbacks)
	})
}

// goes takes the installed scope, whose one row is enabled and which holds something of each of
// present, through disable, removal and purge. kinds are those of its namespaces in the
// registry, and dropped what the purge names.
func (s *site) goes(t *testing.T, scope, row string, present, kinds []string, dropped ...string) {
	t.Helper()
	held := s.data(t, scope)
	stays := func(what, state string) {
		t.Helper()
		s.presents(t, what, scope, present...)
		s.records(t, what, scope, state, kinds...)
		if changed := residue.Changed(held, s.data(t, scope)); len(changed) != 0 {
			t.Errorf("%s what %s holds changed:\n%s", what, scope, strings.Join(changed, "\n"))
		}
		s.same(t)
	}
	stays("before the disable", "active")
	s.row(t, "disable", row)
	stays("after the disable", "active")
	if r := s.purge(t, scope); r.Code != 1 || !strings.Contains(r.ErrOut, "durable: the scope has a row in the running composition: "+scope) {
		t.Errorf("the purge of %s, which has a row: exit %d, %q", scope, r.Code, r.ErrOut)
	}
	s.commits(t, "remove", scope)
	stays("after the removal", "detached")
	s.purges(t, scope, dropped...)
	s.same(t)
}

// calls has the caller of the site call every echoer with msg, a text that it has not taken
// before, and returns the replies, which are of each of names and of what else is there.
func (s *site) calls(t *testing.T, msg string, names ...string) map[string]caller.Reply {
	t.Helper()
	if err := runfile.Write(runfile.Dir(s.home), caller.Control, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	var out caller.Outcome
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
	s.settles(t, "the replies to "+msg, func() (bool, error) {
		out = caller.Outcome{}
		return s.file(caller.Result, &out) && out.Request == want, nil
	})
	for _, n := range names {
		if _, ok := out.Echoers[n]; !ok {
			t.Fatalf("the echoers are %v; want %s among them", out.Echoers, n)
		}
	}
	return out.Echoers
}

// events is the row that provides events: X3 leaves the second allowed provider in place.
func (s *site) events(st teststate.State) (now, other string) {
	if exitenv.Active(st, "events-poll") {
		return "events-poll", "events-outbox"
	}
	return "events-outbox", "events-poll"
}

// stepX7 is the purge case of decision 33 on the site, through aiopsctl plugin purge on the
// route of the manager (decision 32): with both ledgers filled, the load paused and the backlog of the relay
// drained, the digest of what every other scope owns, and of the events that this step has seen
// emitted, is the same before and after the purge of one ledger, and every row stays as it is in the same process. It comes before X6: a new
// subscriber starts at the oldest event that the outbox holds, so a ledger that is installed
// again meets the events that the fill of X6 has it refuse, and the backlog never ends.
func (s *site) stepX7(t *testing.T, specs map[string]string) {
	begun, err := s.Column(t.Context(), "SELECT clock_timestamp()::text")
	if err != nil {
		t.Fatal(err)
	}
	for id, row := range map[string]string{ledger.ID: ledgerRow, ledgertwo.ID: ledgerTwoRow} {
		s.install(t, specs[id])
		s.row(t, "enable", row)
		s.fills(t, id, true)
		s.presents(t, "after the fill", id, residue.Kinds()...)
	}
	s.settles(t, "an operation of the load in every store", func() (bool, error) {
		got, err := s.Column(t.Context(), `SELECT (count(DISTINCT via) = 2)::text FROM aiops_test__load.results`)
		return err == nil && slices.Equal(got, []string{"true"}), err
	})

	s.layer(t, loadOn, loadOff)
	s.settles(t, "the end of the backlog", func() (bool, error) {
		got, err := s.Column(t.Context(), `SELECT (events_outbox.drained() AND NOT EXISTS (SELECT 1 FROM jobs_queue.river_job WHERE finalized_at IS NULL AND state <> 'scheduled'))::text`)
		return err == nil && slices.Equal(got, []string{"true"}), err
	})
	st := exitenv.WaitState(t, s.home, func(st teststate.State) bool { return st.Ready })
	now, other := s.events(st)
	exitenv.Write(t, filepath.Join(s.work, "swap.yml"), "- {id: "+now+", enabled: false}\n- {id: "+other+", enabled: true}\n")
	if said := s.does(t, "profile", "render", "--profile", siteProfile, "--patch", "swap.yml"); !strings.Contains(said, "durable swap of events: "+now+" ") || !strings.Contains(said, "Drained() is true in the running process") {
		t.Errorf("profile render does not say that the relay has drained its backlog:\n%s", said)
	}

	s.commits(t, "remove", ledger.ID)
	digest := func() map[string]string {
		t.Helper()
		d, err := s.Digest(t.Context(), ledger.ID, begun[0])
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	rows := func() (out []string) {
		t.Helper()
		st := exitenv.WaitState(t, s.home, func(st teststate.State) bool {
			return st.Ready && !slices.ContainsFunc(st.Rows, func(r teststate.Row) bool { return strings.HasPrefix(r.ID, "ledger:") })
		})
		// The agent runtime waits for pii, which aiops-base gets with the rows of S5.
		waiting := []string{"llm-gateway", "tools", "agent-runs", "ask-api", "harness-native", "loop-budget", "loop-repeat-guard", "loop-tool-failures", "loop-compaction"}
		for _, r := range st.Rows {
			if r.Mount == "mounted" && r.State != "ACTIVE" && !(r.State == "PENDING" && slices.Contains(waiting, r.ID)) {
				t.Errorf("the row %s is %s", r.ID, r.State)
			}
			out = append(out, r.ID+" "+r.Plugin+" "+r.Mount+" "+r.State)
		}
		return append(out, fmt.Sprintf("generation %d", st.Generation))
	}
	s.refuses(t, "it waits as the approval ", "purge", ledger.ID, "--confirm")
	s.approves(t)
	// The audit chain seals at the end of the minute what was written in it, the refusal above too.
	// The notices of the approval come again and again, since no webhook of the site has a url: the
	// purge has to fit between two of them.
	s.settles(t, "the seal of the audit chain and a pause of the notices", func() (bool, error) {
		got, err := s.Column(t.Context(), `SELECT (NOT EXISTS (SELECT 1 FROM jobs_queue.river_job WHERE finalized_at IS NULL AND (scope = 'aiops/audit-chain'
			OR scope IN ('aiops/events-outbox', 'aiops/router', 'aiops/notifications') AND scheduled_at < now() + interval '30 s')))::text`)
		return err == nil && slices.Equal(got, []string{"true"}), err
	})
	mounted, before := rows(), digest()
	for _, of := range []string{"rows durable.", "rows events_outbox.", "rows jobs_queue.", "rows kv_postgres.", "rows limiter.", "rows secrets.", "rows aiops_test__ledger_two.",
		"rows events_outbox.outbox emitted by " + ledger.ID, "rows events_outbox.outbox emitted by aiops-test/load",
		"object aiops/default/" + ledgertwo.ID + "/"} {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(before)), func(item string) bool { return strings.HasPrefix(item, of) }) {
			t.Errorf("the digest before the purge holds nothing of %q", of)
		}
	}
	for _, id := range append(slices.DeleteFunc(Providers(), func(id string) bool { return id == "events-outbox" }), now, ledgerTwoRow) {
		if !slices.ContainsFunc(mounted, func(l string) bool { return strings.HasPrefix(l, id+" ") && strings.HasSuffix(l, " ACTIVE") }) {
			t.Errorf("the row %s is not ACTIVE before the purge: %q", id, mounted)
		}
	}
	if again := residue.Disturbed(residue.Changed(before, digest())); len(again) != 0 {
		t.Fatalf("the site is not at rest: with no purge the digest changes in\n%s", strings.Join(again, "\n"))
	}

	s.purges(t, ledger.ID, drops(ledger.ID)...)
	if changed := residue.Disturbed(residue.Changed(before, digest())); len(changed) != 0 {
		t.Errorf("the purge of %s changed what it does not own:\n%s", ledger.ID, strings.Join(changed, "\n"))
	}
	if after := rows(); !slices.Equal(mounted, after) {
		t.Errorf("the purge changed the rows of the process:\nbefore %q\n after %q", mounted, after)
	}
	if got := s.asks(t, ledgertwo.ID, ledger.Request{Op: "status"}); got.Holds != whole {
		t.Errorf("the other plugin reads %+v, want %+v", got.Holds, whole)
	}
	s.same(t)
	s.layer(t, loadOff, loadOn)
}
