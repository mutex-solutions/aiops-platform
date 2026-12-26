// SPDX-License-Identifier: Apache-2.0

// Package connector runs the connector scenario of the release (00-decisions.md section 6.2): with the default
// pack on stores that the project does not deploy, which is leg B of the first release (testdata/default-pack),
// and with the reference pack for a store outside the default stack, which is that of leg C1
// (examples/reference-pack). pack_test.go takes the second one the whole way through aiopsctl.
package connector

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/connector"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
)

func scenario(t *testing.T, dir string, patience time.Duration) []string {
	t.Helper()
	dsn := needsDatabase(t)
	reg, signed, lim, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	r, err := connector.Run(t.Context(), connector.Request{Dir: dir, DSN: dsn, Progress: t.Output(), Patience: patience,
		Site: serve.Distribution{Registry: reg, Signed: signed, Limits: lim, Shipped: dist.Shipped()}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "connector" || r.Version != "1" || !slices.Equal(r.Halves, []string{"kernel"}) {
		t.Errorf("the report is of %s %s with the halves %q", r.Name, r.Version, r.Halves)
	}
	return r.Failures
}

// TestTheDefaultPackOnDSN is the script of leg B: aiops-only, with aiops-stack absent and the default pack on
// recorded stores.
func TestTheDefaultPackOnDSN(t *testing.T) {
	if fails := scenario(t, filepath.Join("testdata", "default-pack"), 0); len(fails) > 0 {
		t.Errorf("the scenario fails:\n%s", strings.Join(fails, "\n"))
	}
}

// edit copies the reference pack and replaces old by new in the file of it, removes the file where old is "",
// and writes it where that is "new".
func edit(t *testing.T, file, old, new string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(reference)); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, filepath.FromSlash(file))
	if old == "new" {
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o755), os.WriteFile(f, []byte(new), 0o644)); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if old == "" {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	b, err := os.ReadFile(f)
	if err != nil || !strings.Contains(string(b), old) {
		t.Fatalf("%s holds no %q: %v", file, old, err)
	}
	if err := os.WriteFile(f, []byte(strings.ReplaceAll(string(b), old, new)), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestWhatTheScenarioCatchesOnDSN: a pack that is wrong in one point fails, and the line says in which. The
// first cases end before a server is booted, and the others boot one after the other: the limits of the release
// bound a boot, and several at once on a busy host pass them.
func TestWhatTheScenarioCatchesOnDSN(t *testing.T) {
	const at = "fixtures/victorialogs-1.53.0/"
	for name, c := range map[string]struct{ file, old, new, says string }{
		"no turns of a model":           {at + "model.cassette.jsonl", "", "", "model.cassette.jsonl"},
		"no recorded call of a tool":    {at + "calls/hits.json", "", "", "calls/hits.json"},
		"a tool with no call":           {at + "scenario.yaml", "  hits:\n", "  others:\n", "none of the tool hits"},
		"a field that nobody reads":     {at + "scenario.yaml", "signals: [logs]", "signal: [logs]", "signal not found"},
		"an unknown family":             {at + "scenario.yaml", "alert-router", "pigeon", `the family "pigeon"`},
		"a credential in a recording":   {at + "calls/query.json", "could not write", "Authorization: Bearer abcdefghijklmnopqrstuvwx could not write", "calls/query.json:29: it holds what looks like a credential"},
		"another entity":                {at + "scenario.yaml", "entity: host:ext/4c1f", "entity: host:ext/5c1f", "the incident is on host:ext/4c1f9a7be2d04f1c9a55d2e70b8c6310, and scenario.yaml expects host:ext/5c1f"},
		"a signal that is not bound":    {at + "scenario.yaml", "signals: [logs]", "signals: [logs, metrics]", `it lists the signals ["logs"] as bound, and scenario.yaml expects ["logs" "metrics"]`},
		"a runbook that is not there":   {"bundle.yaml", "runbook: runbooks/host.md", "runbook: runbooks/nope.md", "the first message names no host runbook example/connector-victorialogs/runbooks/nope.md"},
		"another tool list":             {at + "tool-list.json", "Executes LogsQL", "Runs LogsQL", "the tool list of the MCP server is not the recorded one"},
		"a call with no answer":         {at + "calls/hits.json", "30m", "45m", "the harness calls hits with "},
		"an alert that no resolve ends": {at + "alert-resolved.json", `"fingerprint":"6314`, `"fingerprint":"7314`, `the recorded resolve leaves the incident open, with the alerts ["6314b1f187fbc8dc"] still firing`},
		"a payload of another family":   {at + "alert-firing.json", `"version":"4"`, `"version":"5"`, "alert: "},
		"an alert of no rule of it":     {"content/rules/x.yaml", "new", "groups: [{rules: [{alert: A, labels: {rule_id: a, rule_pack: x, signal_type: down}}]}]", "it carries the rule_id and the rule_pack of no rule of content/rules/"},
		"rows of a plugin that is gone": {"bundle.yaml", "aiops/tool-mcp", "aiops/tool-gone", "aiops/tool-gone"},
	} {
		t.Run(name, func(t *testing.T) {
			fails := scenario(t, edit(t, c.file, c.old, c.new), 15*time.Second)
			if !slices.ContainsFunc(fails, func(s string) bool { return strings.Contains(s, c.says) }) {
				t.Errorf("the scenario fails with\n%s\nwant a line that says %q", strings.Join(fails, "\n"), c.says)
			}
		})
	}
}

// TestAPackOfLargeAnswersOnDSN: a pack is recorded from its server and passes the scenario on the turns that the
// recorder writes, with answers of the size that a store gives: 7 tools with 20 kB each are more than a model
// takes at once.
func TestAPackOfLargeAnswersOnDSN(t *testing.T) {
	needsDatabase(t)
	var names, list []string
	bundle, calls := "        allow: [", "calls:\n"
	describe := "        describe: {"
	for i := range 7 {
		name := fmt.Sprintf("read_%d", i)
		names, list = append(names, name), append(list, fmt.Sprintf(`{"name":%q,"inputSchema":{"type":"object"}}`, name))
		describe += name + `: "Reads a part.", `
		calls += "  " + name + ":\n    - {limit: 5}\n"
	}
	bundle += strings.Join(names, ", ") + "]\n" + strings.TrimSuffix(describe, ", ") + "}\n"
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     int
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		result := map[string]string{"initialize": `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"tickets","version":"2.4"}}`,
			"tools/list": `{"tools":[` + strings.Join(list, ",") + `]}`, "tools/call": `{"content":[{"type":"text","text":"` + strings.Repeat("ticket 17 is open. ", 1100) + `"}]}`}[q.Method]
		w.Header().Set("Content-Type", "application/json")
		if result == "" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, q.ID, result)
	}))
	defer far.Close()

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "every-row"))); err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(dir, "fixtures", "tickets-2.4")
	change := func(file string, do func(string) string) {
		t.Helper()
		b, err := os.ReadFile(file)
		if err == nil {
			err = os.WriteFile(file, []byte(do(string(b))), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	change(filepath.Join(dir, "bundle.yaml"), func(s string) string {
		head, rest, _ := strings.Cut(s, "        allow: ")
		_, tail, _ := strings.Cut(rest, "        toolListDigest: ")
		return head + bundle + "        toolListDigest: " + tail
	})
	change(filepath.Join(at, "scenario.yaml"), func(s string) string { head, _, _ := strings.Cut(s, "calls:"); return head + calls })
	change(filepath.Join(at, "tool-list.json"), func(string) string { return `{"names": []}` })
	if err := errors.Join(os.Remove(filepath.Join(at, "model.cassette.jsonl")), os.RemoveAll(filepath.Join(at, "calls"))); err != nil {
		t.Fatal(err)
	}
	if _, err := connector.Record(t.Context(), dir, far.URL, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	d := newDesk(t)
	d.passes(d.checks(dir, "--write"))
}
