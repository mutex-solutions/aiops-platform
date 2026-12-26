// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// The records of an operator and --accept-loss (ADR-066 decision 17; ADR-062 decision 31), in a
// running process whose plugin manager aiopsctl on the host asks as the site operator (ADR-067
// decisions 9 and 11).

// ends has the process apply its layer files with an enable of a row that is enabled already, on
// whose behalf there is nothing to write, and holds the operation to how it ends and to what its
// error says.
func (s *swapSite) ends(status, says string, acceptLoss ...string) {
	s.t.Helper()
	body, err := json.Marshal(wire.Request{Row: "clock", AcceptLoss: acceptLoss})
	if err != nil {
		s.t.Fatal(err)
	}
	var last pluginmanager.Answer
	ask := func(route, body string) (int, string) {
		code, text := harness.AskAsSite(s.t, s.home, route, body)
		if code != 200 { // which http-server may say, too, while a row restarts
			return code, text
		}
		for d := json.NewDecoder(strings.NewReader(text)); d.More(); {
			last = pluginmanager.Answer{}
			if err := d.Decode(&last); err != nil {
				s.t.Fatalf("%d %q: %v", code, text, err)
			}
		}
		return code, text
	}
	code, text := ask("POST "+pluginmanager.Root+"/enable", string(body))
	// A generation that restarts the plugin manager ends the request with the id alone, by which the
	// next one asks.
	if last.Result == nil && last.Change != nil && len(last.Change.IDs) > 0 {
		of := fmt.Sprintf("GET %s/operations/%d", pluginmanager.Root, last.Change.IDs[len(last.Change.IDs)-1])
		for end := time.Now().Add(30 * time.Second); (last.Result == nil || !last.Result.Status.Done()) && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			code, text = ask(of, "")
		}
	}
	r := last.Result
	if code != 200 || r == nil || string(r.Status) != status || says != "" && !strings.Contains(r.Error.Text, says) || says == "" && r.Error != nil {
		s.t.Fatalf("the operation ends as %d %s; want it %s with %q", code, text, status, says)
	}
}

// operator reports whether a record names the site operator.
func operator(actor string) bool {
	return strings.HasPrefix(actor, wire.SiteIssuer) && strings.HasSuffix(actor, "#"+wire.SiteSubject)
}

// record is one event of the chain of the platform.
type record struct {
	Actor, Action, Object string
	Detail                map[string]string
}

// chained makes a site whose audit-chain is the real one, with the provider of kv, and records
// returns what the chain of the platform holds, which is read as the superuser of the database.
func chained(t *testing.T, kv string) *swapSite { return newSwapSite(t, chainRows(kv)) }

func chainRows(kv string) string {
	return kvRows(kv, "") + "    - {id: chain, plugin: aiops/audit-chain, roles: [api]}\n- {id: audits, enabled: false}\n"
}

func (s *swapSite) records() (out []record) {
	s.t.Helper()
	got, err := smokeboot.Column(s.t.Context(), s.db, `SELECT json_build_object('Actor', actor, 'Action', action, 'Object', object, 'Detail', detail::json)::text
		FROM audit_chain.audit_event WHERE tenant_id = 'platform' AND action <> 'chain.sealed' ORDER BY seq`)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, line := range got {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

const oldKV, nextKV = "aiops/kv-postgres, config: {sweepEvery: 1h}", "aiops-test/kv-test"

// Who asked is what the verifier of the row says. A request that says it itself, in a field of its body,
// is refused, and so is the request of whoever has no token, or that of another certificate.
func TestAClientCannotNameItsActor(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := chained(t, oldKV)
	s.runs("kv aiops/kv-postgres", "chain aiops/audit-chain", "plugin-manager aiops/plugin-manager")
	before := len(s.records())
	for _, field := range []string{`"actor":"root"`, `"Actor":"root"`, `"source":"root"`, `"tenant":"acme"`} {
		if code, text := harness.AskAsSite(t, s.home, "POST "+pluginmanager.Root+"/enable", `{"row":"clock",`+field+`}`); code != 400 {
			t.Errorf("a request with %s = %d %s; want 400", field, code, text)
		}
	}
	base, client, _ := harness.Internal(t, s.home)
	stranger, err := wire.SiteToken(harness.SiteKey(t, s.home), wire.SiteAudience([]byte("another certificate")), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for what, token := range map[string]string{"no token": "", "a token for another certificate": stranger} {
		r, err := http.NewRequestWithContext(t.Context(), "POST", base+pluginmanager.Root+"/enable", strings.NewReader(`{"row":"clock"}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if res.Body.Close(); res.StatusCode != 401 {
			t.Errorf("a request with %s = %d; want 401", what, res.StatusCode)
		}
	}
	if got := s.records()[before:]; len(got) != 0 {
		t.Errorf("the requests that were refused left %+v", got)
	}
	s.ends("passed", "")
	got := s.records()[before:]
	if len(got) != 2 || got[0].Action != "composition.applied" || !operator(got[0].Actor) || got[0].Detail["operation"] != "aiopsctl plugin enable" ||
		got[1].Action != "plugin.enable" || got[1].Actor != got[0].Actor || got[1].Object != "clock" {
		t.Errorf("the chain holds %+v; want the generation and the operation of the site operator", got)
	}
}

// A provider of kv goes with the entries that it holds once the operator accepts their loss, and
// the chain has that before the verdict on the generation. Without the flag, and with that of another
// definition, the refusal says which flag there is, and is on record.
func TestAcceptLossIsRecordedBeforeTheSwap(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := chained(t, oldKV)
	s.runs("kv aiops/kv-postgres", "chain aiops/audit-chain", "plugin-manager aiops/plugin-manager")
	if err := smokeboot.HoldKVEntry(t.Context(), s.db, true); err != nil {
		t.Fatal(err)
	}
	s.write(s.live, chainRows(nextKV))
	before := len(s.records())
	const refusal = "lose what it holds with --accept-loss kv, which is audited"
	s.ends("rejected", refusal)
	s.ends("rejected", refusal, "blob", "kvv")
	s.runs("kv aiops/kv-postgres")
	s.ends("passed", "", "kv")
	s.runs("kv aiops-test/kv-test")
	const rows = 7 // the last of which the next activation of the plugin manager may write
	got := s.records()[before:]
	for end := time.Now().Add(30 * time.Second); len(got) < rows && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		got = s.records()[before:]
	}
	var actions []string
	for _, r := range got {
		actions = append(actions, r.Action)
		if !operator(r.Actor) || r.Action != "plugin.enable" && r.Detail["operation"] != "aiopsctl plugin enable" {
			t.Errorf("the record %+v does not name the site operator and the command", r)
		}
	}
	if want := []string{"composition.refused", "plugin.enable", "composition.refused", "plugin.enable", "composition.loss_accepted", "composition.applied", "plugin.enable"}; !slices.Equal(actions, want) {
		t.Fatalf("the chain holds %+v; want %q", got, want)
	}
	if d := got[0].Detail; d["stage"] != "admit" || d["causes"] != "not-drained" {
		t.Errorf("the refusal is on record as %v", d)
	}
	loss, applied := got[4], got[5]
	if d := loss.Detail; d["definitions"] != "kv" || d["providers"] != "kv=aiops/kv-postgres (not drained)" || d["digest"] == "" || d["digest"] != applied.Detail["digest"] || loss.Object != applied.Object {
		t.Errorf("the loss is on record as %+v, before %+v", loss, applied)
	}
	if !strings.Contains(applied.Detail["rows"], "kv") {
		t.Errorf("the verdict names no row that changed: %v", applied.Detail)
	}
}
