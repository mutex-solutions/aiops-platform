// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// running starts aiops-test on a fresh home that holds files, with the shipped rows of a self-host on
// a database of its own, the profile dev and patches, and waits until aiopsctl can reach it.
func running(t *testing.T, files map[string]string, patches ...string) *harness.Proc {
	t.Helper()
	bin := harness.Binary(t)
	db, refs := storeRefs(t)
	base := fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]q}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]q}}
- {id: durable, config: {rolePrefix: %[1]q}}
`, db.RolePrefix) + smokeboot.AnyPorts
	p, err := harness.Start(t, bin, harness.Options{Profile: "dev", Context: t.Context(), Limits: harness.ReleaseLimits, RefsDir: refs, Patches: patches,
		Install: func(home string) error {
			return errors.Join(writeFiles(home, files), writeFiles(home, map[string]string{"profiles/dev/aiops.patch.yml": base}))
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(10 * time.Second); _ = os.RemoveAll(p.Home) })
	if s, ok := p.Until(time.Minute, harness.Snapshot.Running); !ok {
		t.Fatalf("aiops-test did not run dev: %+v\n%s", s.State.Rows, p.Output())
	}
	return p
}

// generation returns the generation of the passed final result that r prints on
// stderr, with nothing on stdout, 0 for none.
func generation(r result) uint64 {
	var g uint64
	_, line, ok := strings.Cut(r.errOut, "result passed, generation ")
	if _, err := fmt.Sscanf(line, "%d,", &g); r.out != "" || !ok || err != nil {
		return 0
	}
	return g
}

// restarted fails t unless test-state reports, of the generation of the passed result
// that r prints, that the loader restarted row.
func restarted(t *testing.T, p *harness.Proc, r result, row string) {
	t.Helper()
	if s, ok := p.Until(30*time.Second, func(s harness.Snapshot) bool {
		return s.State.Reload != nil && s.State.Reload.Generation == generation(r) && slices.Contains(s.State.Reload.Applied["restarted"], row)
	}); !ok {
		t.Errorf("the generation of %q did not restart %s: test-state reports %+v", r.errOut, row, s.State.Reload)
	}
}

// The built-binary cases of the outcomes (ADR-062 decisions 11 and 18), on the route of ADR-067
// decision 10 and on a profile with no identity-oidc row: through the aiopsctl of the test distribution
// as a process of its own, on aiops-test running dev with the rows of a self-host and, in a bundle of
// the home, test-state, the rows of the required keys and the rows extra and flaky, disabled. Enabling
// extra answers passed with the generation that test-state reports, and the row is ACTIVE. Enabling
// flaky, whose first applies fail, answers rolled back, exits 1 and restores the profile patch, and the
// tree that runs is the one that the loader mounted. A generation that restarts what carries the request
// answers passed: http-server, by a change of its config, after which aiopsctl reads another port and
// another certificate; plugin-manager, by a change of its row-level inject; and reload, by a change of
// its history, whose dependant plugin-manager restarts with it. With a site layer that disables extra,
// enabling extra answers passed without the row, exits 1 and keeps the files. Enabling a row that
// the bundle enables submits an edit of its config and writes nothing. Disabling a row that the
// requests need writes nothing and exits 1. On a process that runs dev with no plugin-manager, enable
// answers restart-required and exits 1; with no status.json it exits 0 and changes the files only.
// Beside the table: a token for the pair before is refused and nothing is written, and the
// next command makes a pair (ADR-067 decision 9). s1-suites runs it.
func TestEnableOutcomesOnARunningProcess(t *testing.T) {
	files := map[string]string{
		"profiles/dev/profile.yaml": "bundles: [aiops-core, aiops-base, aiops-selfhost, extras]\n",
		"bundles/extras/bundle.yaml": "- insert:\n    - {id: state, plugin: aiops-test/test-state, roles: [api]}\n" +
			"    - {id: spine, plugin: aiops-test/toy-spine, roles: [api], config: {workers: 2}}\n" +
			"    - {id: store, plugin: aiops-test/toy-provider, roles: [api]}\n" +
			"    - {id: extra, plugin: aiops-test/toy-consumer, roles: [api], enabled: false, config: {note: extra}}\n" +
			"    - {id: flaky, plugin: aiops-test/fail-apply, roles: [api], enabled: false, config: {failTimes: 2}}\n",
		// aiopsctl boots cli, whose required keys of the test distribution no row of
		// aiops-core provides.
		"profiles/cli/profile.yaml": "bundles: [aiops-core, aiops-cli, toys]\n",
		"bundles/toys/bundle.yaml":  "- insert:\n    - {id: spine, plugin: aiops-test/toy-spine, config: {workers: 2}}\n    - {id: store, plugin: aiops-test/toy-provider}\n",
	}
	p := running(t, files)
	if s, ok := p.Until(time.Minute, func(s harness.Snapshot) bool { return s.RowState("plugin-manager") == "ACTIVE" }); !ok {
		t.Fatalf("plugin-manager is not ACTIVE: %+v\n%s", s.State.Rows, p.Output())
	}
	env := map[string]string{"PWD": t.TempDir(), "AIOPS_HOME": p.Home}
	patch, site := filepath.Join(p.Home, "profiles", "dev", "aiops.patch.yml"), filepath.Join(p.Home, "aiops.patch.yml")
	read := func(f string) string { b, _ := os.ReadFile(f); return string(b) }
	edit := func(f, line string) {
		if err := os.WriteFile(f, []byte(read(f)+line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	say := func(r result) string {
		return fmt.Sprintf("exit %d, stdout %q; stderr:\n%s\nthe process:\n%s", r.code, r.out, r.errOut, p.Output())
	}

	r := ctlRun(t, env, "plugin", "enable", "extra", "--profile", "dev")
	if s, ok := p.Until(30*time.Second, func(s harness.Snapshot) bool {
		return s.RowState("extra") == "ACTIVE" && s.State.Reload != nil && s.State.Reload.Generation == generation(r)
	}); r.code != 0 || !ok {
		t.Fatalf("enable extra: %s; test-state reports %+v", say(r), s.State.Reload)
	}

	before := read(patch)
	r = ctlRun(t, env, "plugin", "enable", "flaky", "--profile", "dev")
	if r.code != 1 || r.out != "" || !strings.Contains(r.errOut, "result rolled back, generation ") || read(patch) != before {
		t.Errorf("enable flaky: %s; want rolled back, exit 1 and the profile patch restored to %q, not %q", say(r), before, read(patch))
	}
	if s, ok := p.Until(30*time.Second, func(s harness.Snapshot) bool { return s.RowState("flaky") != "ACTIVE" && len(s.TreeProblems()) == 0 }); !ok {
		t.Errorf("after the rollback the tree that runs is not the one the loader mounted: %v, %+v", s.TreeProblems(), s.State.Rows)
	}

	admin := filepath.Join(p.Home, "run", "admin.json")
	at := read(admin)
	edit(patch, "- {id: plugin-manager, inject: [clock]}\n")
	if r = ctlRun(t, env, "plugin", "disable", "extra", "--profile", "dev"); r.code != 0 || (r.out != "" || !strings.Contains(r.errOut, "result passed, generation ")) {
		t.Errorf("disable extra in a generation that restarts plugin-manager: %s", say(r))
	}
	restarted(t, p, r, "plugin-manager")
	if read(admin) != at {
		t.Errorf("a restart of plugin-manager moved the listener")
	}

	edit(patch, strings.Replace(smokeboot.AnyPorts, "127.0.0.1", "127.0.0.2", 1)) // of the public listener
	if r = ctlRun(t, env, "plugin", "enable", "extra", "--profile", "dev"); r.code != 0 || (r.out != "" || !strings.Contains(r.errOut, "result passed, generation ")) {
		t.Errorf("enable extra in a generation that restarts http-server: %s", say(r))
	}
	restarted(t, p, r, "http-server")
	if read(admin) == at {
		t.Errorf("a restart of http-server left run/admin.json as it was")
	}
	if r = ctlRun(t, env, "plugin", "disable", "extra", "--profile", "dev"); r.code != 0 {
		t.Errorf("disable extra after the restart: %s", say(r))
	}

	// An edit of a row that the bundle enables reaches the process with the enable of that row,
	// though the command has nothing to write.
	edit(patch, "- {id: spine, config: {workers: 3}}\n")
	before = read(patch)
	if r = ctlRun(t, env, "plugin", "enable", "spine", "--profile", "dev"); r.code != 0 || !strings.Contains(r.errOut, "result passed, generation ") || read(patch) != before {
		t.Errorf("enable spine after an edit of its config: %s; want passed and the layer as it was edited", say(r))
	}
	restarted(t, p, r, "spine")

	edit(site, "- {id: extra, enabled: false}\n")
	before = read(patch)
	r = ctlRun(t, env, "plugin", "enable", "extra", "--profile", "dev")
	if r.code != 1 || (r.out != "" || !strings.Contains(r.errOut, "result passed, generation ")) || !strings.Contains(r.errOut, "does not show") || read(patch) == before {
		t.Errorf("enable extra under a site layer that disables it: %s; want passed, exit 1 and the files kept", say(r))
	}
	if err := os.Remove(site); err != nil {
		t.Fatal(err)
	}

	edit(patch, "- {id: reload, config: {queue: 8, history: 64}}\n")
	if r = ctlRun(t, env, "plugin", "disable", "extra", "--profile", "dev"); r.code != 0 || (r.out != "" || !strings.Contains(r.errOut, "result passed, generation ")) {
		t.Errorf("disable extra in a generation that restarts reload: %s", say(r))
	}
	restarted(t, p, r, "reload")

	// The pair of the site operator goes with its directory, and the next command makes another.
	pub := filepath.Join(p.Home, "operator", "site.pub")
	first := read(pub)
	key := harness.SiteKey(t, p.Home)
	if err := os.RemoveAll(filepath.Dir(pub)); err != nil {
		t.Fatal(err)
	}
	if r = ctlRun(t, env, "plugin", "enable", "extra", "--profile", "dev"); r.code != 0 || first == "" || read(pub) == first {
		t.Errorf("enable extra after the removal of operator/: %s; want passed with a pair of its own", say(r))
	}
	base, client, audience := harness.Internal(t, p.Home)
	before = read(patch)
	for what, token := range map[string]string{"of the pair before": siteToken(t, key, audience, time.Now()), "past its time": siteToken(t, harness.SiteKey(t, p.Home), audience, time.Now().Add(-2*time.Minute)),
		"for another certificate": siteToken(t, harness.SiteKey(t, p.Home), wire.SiteAudience([]byte("x")), time.Now()), "with alg none": unsigned(siteToken(t, key, audience, time.Now()))} {
		q, err := http.NewRequestWithContext(t.Context(), "POST", base+pluginmanager.Root+"/disable", strings.NewReader(`{"row":"extra"}`))
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		if res.Body.Close(); res.StatusCode != http.StatusUnauthorized || read(patch) != before {
			t.Errorf("a token %s = %d; want 401 and nothing written", what, res.StatusCode)
		}
	}
	if code, text := harness.AskAsSite(t, p.Home, "GET /v1/admin/bindings", ""); code != http.StatusForbidden {
		t.Errorf("the site operator reads the bindings: %d %s; want 403", code, text)
	}

	for _, row := range []string{"plugin-manager", "admin-api", "http-server", "identity", "identity-site-operator", "reload"} {
		before := homeTree(t, p.Home)
		if r = ctlRun(t, env, "plugin", "disable", row, "--profile", "dev"); r.code != 1 || !maps.Equal(homeTree(t, p.Home), before) {
			t.Errorf("disable %s: %s; want exit 1 and nothing written", row, say(r))
		}
	}

	off := filepath.Join(t.TempDir(), "no-manager.yml")
	if err := os.WriteFile(off, []byte("- {id: plugin-manager, enabled: false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	q := running(t, files, off)
	env["AIOPS_HOME"] = q.Home
	patch = filepath.Join(q.Home, "profiles", "dev", "aiops.patch.yml")
	r = ctlRun(t, env, "plugin", "enable", "extra", "--profile", "dev", "--connect-wait", "1s")
	if r.code != 1 || (r.out != "" || !strings.Contains(r.errOut, "restart-required: no-answer")) || !strings.Contains(read(patch), "id: extra") {
		t.Errorf("enable extra on a process whose plugin-manager is disabled: %s; want restart-required, exit 1 and the files kept", say(r))
	}
	q.Stop(10 * time.Second)
	if err := os.Remove(filepath.Join(q.RunDir(), "status.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	before = read(patch)
	if r = ctlRun(t, env, "plugin", "disable", "extra", "--profile", "dev"); r.code != 0 || read(patch) == before || r.out != "" || strings.Contains(r.errOut, "result ") {
		t.Errorf("disable extra with no status.json: %s; want exit 0 and the files changed only", say(r))
	}
}

func siteToken(t *testing.T, key []byte, audience string, at time.Time) string {
	t.Helper()
	token, err := wire.SiteToken(key, audience, at)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// unsigned is the token with the algorithm none and no signature.
func unsigned(token string) string {
	parts := strings.Split(token, ".")
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"aiops-site+jwt"}`)) + "." + parts[1] + "."
}
