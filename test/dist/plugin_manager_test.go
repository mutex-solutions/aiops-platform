// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/examples/caller"
	"github.com/mutex-solutions/aiops-platform/examples/scoped"
	operationsdef "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	failapply "github.com/mutex-solutions/aiops-platform/test/dist/plugins/fail-apply"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/ledger"
	managerprobe "github.com/mutex-solutions/aiops-platform/test/dist/plugins/manager-probe"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// The plugin operations over /v1/admin/plugins of the built binary (ADR-067 decisions 2 to 8, 10 and
// 12), on PostgreSQL and an object store: the row plugin-manager, the operations library and the
// reload queue are those of the release.

// managedSite is a purgeSite whose operator ann administers the platform and the tenant default,
// and whose bob may approve.
type managedSite struct {
	*purgeSite
	ann, bob harness.Operator
	layer    string // the profile layer
	reg      string // the registry that the site names
}

func newManagedSite(t *testing.T, install ...func(string) error) *managedSite {
	t.Helper()
	reg := ocitest.New(t, ocitest.Options{}).Host // on the loopback, so the server has to be told of it (ADR-073 decision 6)
	s := &managedSite{reg: reg, purgeSite: newPurgeSite(t, "- insert:\n"+
		"    - {id: heard, plugin: aiops-test/manager-probe, roles: [worker]}\n"+
		"- {id: plugin-manager, config: {registries: [{host: \""+reg+"\", credentials: \"\"}]}}\n", install...)}
	s.ann, s.bob, s.layer = s.people.At(s.p, "default", "ann"), s.people.At(s.p, "default", "bob"), s.patch
	s.settles("the administrator of the tenant", func() (bool, error) {
		code, _ := s.ann.Ask("GET /v1/admin/bindings", "")
		return code == 200, nil
	})
	s.until("the plugin manager", func(got harness.Snapshot) bool {
		return got.RowState("heard") == "ACTIVE"
	})
	return s
}

// installBroken adds a disabled row in an artifact rather than inserting it in the profile patch:
// the person who will enable it may switch only rows of additions.
func installBroken(home string) error {
	if err := trusted.Install(home, trusted.Artifact{Manifest: dist.Manifest(manifests, "plugins/fail-apply"),
		Definitions: `{"launch":{"version":"0.11"},"toy":{"version":"0.1","suite":0}}`,
		Bundle:      []byte("- insert:\n    - {id: broken, plugin: " + failapply.ID + ", roles: [worker], enabled: false}\n")}); err != nil {
		return err
	}
	profile := filepath.Join(home, "profiles", "dev", "profile.yaml")
	b, err := os.ReadFile(profile)
	if err != nil {
		return err
	}
	list, ok := strings.CutSuffix(string(b), "]\n")
	if !ok {
		return fmt.Errorf("the test profile has no bundle list: %q", b)
	}
	return os.WriteFile(profile, []byte(list+", "+failapply.ID+"]\n"), 0o644)
}

// asks makes one request for the plugins as ann, and reads each line of the answer.
func (s *managedSite) asks(route string, body map[string]any) (int, []pluginmanager.Answer) {
	s.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	method, path, _ := strings.Cut(route, " ")
	code, text := s.ann.Ask(method+" /v1/admin/plugins"+path, string(b))
	var out []pluginmanager.Answer
	for d := json.NewDecoder(strings.NewReader(text)); d.More(); {
		var a pluginmanager.Answer
		if err := d.Decode(&a); err != nil {
			s.t.Fatalf("%s answers %q: %v", route, text, err)
		}
		out = append(out, a)
	}
	return code, out
}

// passes makes a request for an operation, which has to pass, and holds the answer to its two forms:
// the result as it stood once it had an id, and the final one. It returns the last line.
func (s *managedSite) passes(route string, body map[string]any) pluginmanager.Answer {
	s.t.Helper()
	code, as := s.asks(route, body)
	if code != 200 || len(as) == 0 || len(as) > 2 {
		s.t.Fatalf("%s %v = %d %+v", route, body, code, as)
	}
	last := as[len(as)-1]
	if last.Error != nil || last.Result == nil || last.Result.Status != reload.Passed || last.Change == nil {
		s.t.Fatalf("%s %v ends as %+v, the error %+v", route, body, last.Result, last.Error)
	}
	if len(as) == 2 && (as[0].Result == nil || as[0].Result.Status.Done() || as[0].Result.ID != last.Result.ID) {
		s.t.Errorf("%s %v begins with %+v", route, body, as[0])
	}
	return last
}

// chain are the rows of the operations on the audit chain of the platform, each "<action> <object>
// <outcome> <actor>".
func (s *managedSite) chain() []string {
	s.t.Helper()
	got, err := s.Column(s.t.Context(), `SELECT concat_ws(' ', action, object, detail::jsonb->>'outcome', split_part(actor, '#', 2)) FROM audit_chain.audit_event
		WHERE tenant_id = 'platform' AND action LIKE 'plugin.%' ORDER BY seq`)
	if err != nil {
		s.t.Fatal(err)
	}
	return got
}

// heard are the plugin-manager/changed that a row of the process heard, each "<operation> <target>
// <outcome>".
func (s *managedSite) heard() (out []string) {
	var all []pluginmanager.Change
	s.p.ReadJSON(managerprobe.File, &all)
	for _, ch := range all {
		out = append(out, ch.Operation+" "+ch.Target+" "+ch.Outcome)
	}
	return out
}

// published packs, signs and pushes the pack vault-one, whose author the home trusts, and returns its
// spec and its layout.
func (s *managedSite) published() (spec, layout string) {
	s.t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "infra", "testdata", "packs", "vault-one"))
	if err != nil {
		s.t.Fatal(err)
	}
	work, reg := s.t.TempDir(), s.reg
	out := filepath.Join(work, "vault-one")
	s.does(work, "key", "generate", "author")
	s.does(work, "trust", "add", "author.pub", "--ids", "acme/*")
	s.does(dir, "plugin", "pack", "--out", out)
	s.does(work, "plugin", "sign", "--key", "author.key", "--out", out)
	return strings.TrimSpace(s.does(work, "plugin", "push", reg+"/vault-one", "--out", out).out), out
}

// TestPluginOperationsOnDSN: install of a pack, enable, disable, remove and purge on a running
// process, each with one row on the audit chain that names who asked and one plugin-manager/changed.
// The purge waits for the approval of another person. Then the same pack is installed from what
// aiopsctl leaves under incoming/, with its registry gone.
func TestPluginOperationsOnDSN(t *testing.T) {
	s := newManagedSite(t)
	const row = "vault-one:keeps"
	spec, layout := s.published()
	digest := spec[strings.Index(spec, "@")+1:]
	hex := strings.TrimPrefix(digest, "sha256:")
	if err := os.CopyFS(filepath.Join(s.p.Home, "incoming", "sha256-"+hex), os.DirFS(layout)); err != nil {
		t.Fatal(err)
	}
	// From here on the home is what a container gives the kernel: the directories of decision 2 can be
	// written, and the home itself cannot.
	if err := os.Chmod(s.p.Home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.p.Home, 0o700) })

	if code, _ := s.bob.Ask("GET /v1/admin/plugins", ""); code != 403 {
		t.Errorf("an approver lists the plugins: %d", code)
	}
	code, text := s.ann.Ask("GET /v1/admin/plugins", "")
	if code != 200 || !strings.Contains(text, `"id":"plugin-manager","plugin":"aiops/plugin-manager"`) {
		t.Errorf("the plugins = %d %.300q", code, text)
	}
	if code, text := s.ann.Ask("POST /v1/admin/plugins/inspect", `{"spec": "`+spec+`"}`); code != 200 || !strings.Contains(text, `"digest":"`+digest+`"`) {
		t.Errorf("the inspection = %d %.300q", code, text)
	}

	if a := s.passes("POST /install", map[string]any{"spec": spec}); a.Change.Artifact.ID != vaultOne || a.Change.Artifact.Digest != digest || len(a.Change.Verdict.Clauses) == 0 {
		t.Errorf("the install answers %+v", a.Change)
	}
	enabled := s.passes("POST /enable", map[string]any{"row": row})
	s.until("the row of the pack", func(got harness.Snapshot) bool { return got.RowState(row) == "ACTIVE" })
	if code, as := s.asks(fmt.Sprintf("GET /operations/%d", enabled.Result.ID), nil); code != 200 || len(as) != 1 || as[0].Result.Digest != enabled.Result.Digest {
		t.Errorf("the operation of the enable = %d %+v", code, as)
	}
	s.writes(filepath.Join(s.p.RunDir(), "call.json"), "put v")
	s.settles("the values of the pack", func() (bool, error) {
		left, err := s.Left(t.Context(), vaultOne, "default")
		return len(left) == 3, err
	})
	s.passes("POST /disable", map[string]any{"row": row})
	s.until("the end of the row", func(got harness.Snapshot) bool { return got.RowState(row) != "ACTIVE" })
	if a := s.passes("POST /remove", map[string]any{"id": vaultOne}); a.Change.Artifact.Digest != digest {
		t.Errorf("the removal answers %+v", a.Change)
	}
	if left, err := s.Left(t.Context(), vaultOne, "default"); err != nil || len(left) != 3 {
		t.Errorf("after the removal the stores hold %q, %v", left, err)
	}

	purge := map[string]any{"id": vaultOne}
	if code, as := s.asks("POST /purge", purge); code != 409 || len(as) != 1 || !as[0].Error.Has(wire.CauseApproval) {
		t.Errorf("a purge that nobody approved = %d %+v", code, as)
	}
	s.approves()
	code, as := s.asks("POST /purge", purge)
	if code != 200 || len(as) != 1 || as[0].Purged == nil || as[0].Purged.Scope != vaultOne ||
		!slices.Equal(as[0].Purged.Namespaces, []wire.Namespace{{Kind: "blob", Name: vaultOne}, {Kind: "kv", Name: vaultOne}, {Kind: "secrets", Name: vaultOne}}) {
		t.Errorf("the approved purge = %d %+v", code, as)
	}
	s.leaves("after the purge", vaultOne)

	const of = " ann"
	want := []string{"plugin.install " + vaultOne + " passed", "plugin.enable " + row + " passed", "plugin.disable " + row + " passed", "plugin.remove " + vaultOne + " passed",
		"plugin.purge " + vaultOne + " not-approved", "plugin.purge " + vaultOne + " purged"}
	rows := slices.Clone(want)
	for i := range rows {
		rows[i] += of
	}
	if got := s.chain(); !slices.Equal(got, rows) {
		t.Errorf("the chain holds %q, want %q", got, rows)
	}
	events := slices.DeleteFunc(want, func(w string) bool { return strings.HasSuffix(w, " not-approved") })
	s.settles("the events", func() (bool, error) { return slices.Equal(s.heard(), events), nil })
	if got, err := s.Column(t.Context(), `SELECT detail::jsonb->>'digest' FROM audit_chain.audit_event WHERE tenant_id = 'platform' AND action = 'plugin.install'`); err != nil || !slices.Equal(got, []string{digest}) {
		t.Errorf("the row of the install has the digest %q, %v", got, err)
	}

	if a := s.passes("POST /install", map[string]any{"digest": digest}); a.Change.Artifact.ID != vaultOne {
		t.Errorf("the install of what aiopsctl left answers %+v", a.Change)
	}
	if code, as := s.asks("POST /install", map[string]any{"digest": "sha256:" + strings.Repeat("0", 64)}); code != 409 || !as[0].Error.Has(wire.CauseRefused) {
		t.Errorf("a digest that nobody left = %d %+v", code, as)
	}
}

// acts sends the form of an act as ann, asks for its record until it has ended, and returns it.
func (s *managedSite) acts(n int, ask map[string]any) (a pluginmanager.Act) {
	s.t.Helper()
	ask["id"] = fmt.Sprintf("%064x", n)
	form, err := json.Marshal(ask)
	if err != nil {
		s.t.Fatal(err)
	}
	read := func(route, body string) {
		code, text := s.ann.Ask(route, body)
		if err := json.Unmarshal([]byte(text), &a); code != 200 || err != nil {
			s.t.Fatalf("%s = %d %q", route, code, text)
		}
	}
	read("POST /v1/admin/plugins/acts", string(form))
	s.settles("the end of the act", func() (bool, error) {
		read("GET /v1/admin/plugins/acts/"+ask["id"].(string), "")
		return a.End != "", nil
	})
	return a
}

// TestAnActOfAPersonOnDSN: a person reads a pack at its address, installs the digest that was read, switches it
// on and takes that back, and each step is a record with its stages and one row on the audit chain (ADR-073
// decisions 6, 10 and 11). Another registry on the loopback is none for the server.
func TestAnActOfAPersonOnDSN(t *testing.T) {
	s := newManagedSite(t)
	const row = "vault-one:keeps"
	spec, _ := s.published()
	digest := spec[strings.Index(spec, "@")+1:]
	code, text := s.ann.Ask("POST /v1/admin/plugins/review", `{"spec": "`+spec+`"}`)
	var r pluginmanager.Review
	if err := json.Unmarshal([]byte(text), &r); code != 200 || err != nil || r.ID != vaultOne || r.Digest != digest || r.Pattern != "acme/*" || len(r.Stops) != 0 || len(r.Added.Rows) != 1 {
		t.Fatalf("the review = %d %.500q", code, text)
	}
	other := ocitest.New(t, ocitest.Options{}).Host
	if code, text := s.ann.Ask("POST /v1/admin/plugins/review", `{"spec": "oci://`+other+`/x:1"}`); code != 409 || !strings.Contains(text, wire.CauseUnreachable) || !strings.Contains(text, "registries of plugin-manager") || strings.Contains(text, other) {
		t.Errorf("a registry that nobody named = %d %q", code, text)
	}
	stages := func(a pluginmanager.Act) (out []string) {
		for _, x := range a.Stages {
			out = append(out, x.Name)
		}
		return out
	}
	in := s.acts(1, map[string]any{"do": pluginmanager.Install, "spec": spec, "digest": digest})
	if in.End != pluginmanager.EndPassed || in.Target != vaultOne || in.Undo != pluginmanager.Remove ||
		!slices.Equal(stages(in), []string{"asked", "fetched", "verified", "fits", "written", "submitted"}) {
		t.Fatalf("the install ends as %+v", in)
	}
	on := s.acts(2, map[string]any{"do": pluginmanager.Enable, "rows": []string{row}})
	if on.End != pluginmanager.EndPassed || on.Target != vaultOne || on.Undo != pluginmanager.Disable {
		t.Fatalf("the switch ends as %+v", on)
	}
	s.until("the row of the pack", func(got harness.Snapshot) bool { return got.RowState(row) == "ACTIVE" })
	if back := s.acts(3, map[string]any{"undoes": on.ID}); back.End != pluginmanager.EndPassed || back.Do != pluginmanager.Disable || back.Undoes != on.ID {
		t.Fatalf("the undo ends as %+v", back)
	}
	s.until("the end of the row", func(got harness.Snapshot) bool { return got.RowState(row) != "ACTIVE" })
	if no := s.acts(4, map[string]any{"do": pluginmanager.Disable, "rows": []string{"heard"}}); no.End != pluginmanager.EndRefused || no.Cause != wire.CauseNotAdded {
		t.Errorf("a row that the site did not add ends as %+v", no)
	}
	want := []string{"plugin.install " + vaultOne + " passed ann", "plugin.enable " + vaultOne + " passed ann", "plugin.disable " + vaultOne + " passed ann"}
	if got := s.chain(); len(got) != 4 || !slices.Equal(got[:3], want) || !strings.HasSuffix(got[3], " refused ann") {
		t.Errorf("the chain holds %q", got)
	}
}

// TestASettingOfAPackCanBeTakenBackOnDSN: give an installed pack its settings and its secret,
// switch it on, then change a setting and take it back while the row stays on (ADR-073 decisions 13 to 16).
func TestASettingOfAPackCanBeTakenBackOnDSN(t *testing.T) {
	s := newManagedSite(t)
	const row, secret = "vault-one:keeps", "road-note"
	const ref = `"${secret:` + secret + `}"`
	const value = "the road's private note"
	spec, _ := s.published()
	_, digest, _ := strings.Cut(spec, "@")
	if a := s.acts(1, map[string]any{"do": pluginmanager.Install, "spec": spec, "digest": digest}); a.End != pluginmanager.EndPassed {
		t.Fatalf("the install ends %q with cause %q", a.End, a.Cause)
	}
	settings := func(on bool, name, note string) string {
		t.Helper()
		var out struct {
			Settings struct {
				operationsdef.RowSettings
				Schema json.RawMessage `json:"schema"`
			} `json:"settings"`
		}
		code, text := s.ann.Ask("GET /v1/admin/plugins/settings?row="+url.QueryEscape(row), "")
		if err := json.Unmarshal([]byte(text), &out); code != 200 || err != nil || strings.Contains(text, value) {
			t.Fatalf("the settings did not answer safely: %d", code)
		}
		r := out.Settings
		fields := map[string]operationsdef.SettingField{}
		for _, f := range r.Fields {
			fields[f.Name] = f
		}
		if r.Row != row || r.Plugin != scoped.ID || r.Added != vaultOne || r.Enabled != on || r.Digest == "" || len(r.Schema) == 0 ||
			string(fields["name"].Value) != fmt.Sprintf("%q", name) || string(fields["note"].Value) != note {
			t.Fatalf("the settings do not show the expected values for %s (enabled %t)", row, on)
		}
		return r.Digest
	}
	configure := func(n int, d string, set map[string]json.RawMessage) pluginmanager.Act {
		t.Helper()
		a := s.acts(n, map[string]any{"do": pluginmanager.Configure, "settings": []operationsdef.RowConfig{{Row: row, Digest: d, Set: set}}})
		if a.End != pluginmanager.EndPassed {
			t.Fatalf("the configure ends %q with cause %q", a.End, a.Cause)
		}
		return a
	}
	configure(2, settings(false, "vault-one", ""), map[string]json.RawMessage{"name": json.RawMessage(`"first"`), "note": json.RawMessage(ref)})
	settings(false, "first", ref)
	var needs struct {
		Wants []operationsdef.Want `json:"wants"`
	}
	code, text := s.ann.Ask("GET /v1/admin/plugins/wants?id="+url.QueryEscape(vaultOne), "")
	if err := json.Unmarshal([]byte(text), &needs); code != 200 || err != nil || len(needs.Wants) != 1 {
		t.Fatalf("the wants did not show one secret: %d", code)
	}
	w := needs.Wants[0]
	if w.Scope != vaultOne || w.Name != secret || !slices.Equal(w.Rows, []string{row}) || w.Digest == "" {
		t.Fatal("the wanted secret does not name the pack and its row")
	}
	if code, text := s.ann.Ask("PUT /v1/admin/secrets/"+url.PathEscape(w.Scope)+"/"+url.PathEscape(w.Name), value); code != 204 || text != "" {
		t.Fatalf("the secret write = %d", code)
	}
	if a := s.acts(3, map[string]any{"do": pluginmanager.Enable, "rows": []string{row}}); a.End != pluginmanager.EndPassed {
		t.Fatalf("the switch ends %q with cause %q", a.End, a.Cause)
	}
	reads := func(n int, name string) {
		t.Helper()
		s.until("the row of the pack", func(got harness.Snapshot) bool { return got.RowState(row) == "ACTIVE" })
		msg := fmt.Sprintf("get %d", n)
		request := fmt.Sprintf("%x", sha256.Sum256([]byte(msg)))
		s.writes(filepath.Join(s.p.RunDir(), caller.Control), msg)
		s.until("the answer of the pack", func(harness.Snapshot) bool {
			var out caller.Outcome
			if !s.p.ReadJSON(caller.Result, &out) || out.Request != request {
				return false
			}
			got := out.Echoers[name]
			return got.Error == "" && got.Reply == (scoped.Values{Note: value}).Reply(name, msg)
		})
	}
	reads(1, "first")
	a := configure(4, settings(true, "first", ref), map[string]json.RawMessage{"name": json.RawMessage(`"second"`)})
	if a.Undo != pluginmanager.Configure {
		t.Fatal("the configure cannot be taken back")
	}
	reads(2, "second")
	if back := s.acts(5, map[string]any{"undoes": a.ID}); back.End != pluginmanager.EndPassed || back.Do != pluginmanager.Configure || back.Undoes != a.ID {
		t.Fatalf("the undo ends %q with cause %q", back.End, back.Cause)
	}
	settings(true, "first", ref)
	reads(3, "first")
}

// TestAUsedApprovalStaysUsedOnDSN: an approval is for one purge, also for the process that starts after
// the one that used it, while the time of the ticket is not over (ADR-067, the note on the end of the
// socket).
func TestAUsedApprovalStaysUsedOnDSN(t *testing.T) {
	s := newPurgeSite(t, "- {id: jobs-queue, config: {softStop: 300ms}}\n")
	s.row("enable", keepsRow)
	s.plugin("remove", ledger.ID)
	if r := s.purge(ledger.ID); r.code != 0 {
		t.Fatalf("the approved purge: exit %d\n%s", r.code, r.errOut)
	}
	if code := s.p.Stop(purgeBudget); code != 0 {
		t.Fatalf("the process ended with %d:\n%s", code, s.p.Output())
	}
	p, err := s.p.Again(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.p = p
	s.until("the plugin manager of the next process", func(got harness.Snapshot) bool {
		return got.Running() && got.Status.Ready && got.RowState("plugin-manager") == "ACTIVE" && got.RowState("approval") == "ACTIVE"
	})
	if got, err := s.Column(t.Context(), `SELECT count(*)::text FROM approval.approval_request WHERE state = 'approved' AND expires_at > now()`); err != nil || !slices.Equal(got, []string{"1"}) {
		t.Fatalf("%q approvals are in their time, %v; want the one that is used", got, err)
	}
	s.refuses("it waits as the approval ", "purge", ledger.ID, "--confirm")
}

// TestAFailedGenerationRestoresTheFiles: an enable of a row that does not load is rolled back, the
// files of the home are what they were, byte for byte, and the process runs what it ran. The
// refusals of the manager leave them as they are too, the one of itself among them.
func TestAFailedGenerationRestoresTheFiles(t *testing.T) {
	s := newManagedSite(t, installBroken)
	const broken = "fail-apply:broken"
	files := func() map[string]string {
		out := map[string]string{}
		for _, dir := range []string{"profiles", "bundles", "content", "snapshot"} {
			_ = filepath.WalkDir(filepath.Join(s.p.Home, dir), func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					out[p] = string(b)
				}
				return err
			})
		}
		return out
	}
	before, tree := files(), s.p.Snap().State.Rows
	code, as := s.asks("POST /enable", map[string]any{"row": broken})
	last := as[len(as)-1]
	if code != 200 || last.Result == nil || last.Result.Status != reload.RolledBack || !last.Error.Has(wire.CauseSubmission) || !strings.Contains(last.Error.Text, broken) {
		t.Errorf("the enable of a row that fails = %d %+v, the error %+v", code, last.Result, last.Error)
	}
	for row, why := range map[string]string{"plugin-manager": "it is the plugin manager itself", "http-server": "the requests of the site need it", "admin-api": "the requests of the site need it", "reload": "it carries the submission"} {
		if code, as := s.asks("POST /disable", map[string]any{"row": row}); code != 409 || !as[0].Error.Has(wire.CauseRefused) || !strings.Contains(as[0].Error.Text, why) {
			t.Errorf("the disable of %s = %d %+v", row, code, as[0].Error)
		}
	}
	if after := files(); len(after) != len(before) {
		t.Errorf("the home holds %d files, and had %d", len(after), len(before))
	} else {
		for p, was := range before {
			if after[p] != was {
				t.Errorf("%s holds %q, and had %q", p, after[p], was)
			}
		}
	}
	if now := s.p.Snap().State.Rows; len(now) != len(tree) {
		t.Errorf("the process runs %d rows, and ran %d", len(now), len(tree))
	}
	got := s.chain()
	if len(got) != 5 || got[0] != "plugin.enable "+broken+" rolled back ann" || slices.ContainsFunc(got[1:], func(r string) bool { return !strings.HasSuffix(r, " refused ann") }) {
		t.Errorf("the chain holds %q", got)
	}
	if h := s.heard(); len(h) != 0 {
		t.Errorf("a row heard of %q", h)
	}
	s.passes("POST /enable", map[string]any{"row": keepsRow}) // the queue goes on
}
