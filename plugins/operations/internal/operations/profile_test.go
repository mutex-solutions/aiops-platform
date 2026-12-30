// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/submit"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/managertest"
)

// box is the launcher's toolbox of these tests. Render reads the home as boot would for
// profile.yaml and the two layer files: one that holds "broken" and is not set aside
// stops the composition of the profile. It records each request. Shipped holds the
// profile cli.
type box struct {
	launch.NoTools
	mu   sync.Mutex
	reqs []launch.RenderRequest
}

// Generate answers nothing: a pack's generated half is its requires, which step 2 reads
// from its bundle and writes there (ADR-047 decision 12; ADR-061 decision 51).
func (*box) Generate(context.Context, launch.GenerateRequest) ([]launch.Diagnostic, error) {
	return nil, nil
}

func (b *box) Render(ctx context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	b.mu.Lock()
	b.reqs = append(b.reqs, q)
	b.mu.Unlock()
	for _, f := range []string{"profiles/" + q.Profile + "/profile.yaml", "profiles/" + q.Profile + "/aiops.patch.yml", "aiops.patch.yml"} {
		data, err := os.ReadFile(filepath.Join(q.Home, filepath.FromSlash(f)))
		if q.Home != "" && err == nil && strings.TrimSpace(string(data)) == "broken" && !slices.Contains(q.Aside, f) {
			return launch.Rendered{Diagnostics: []launch.Diagnostic{{Check: "compose", File: f, Line: 1, Text: f + ":1: syntax: broken"}}}, nil
		}
	}
	return launch.Rendered{Departures: []string{"a departure"}}, ctx.Err()
}

func (b *box) requests() []launch.RenderRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.reqs)
}

func (*box) Gate(context.Context, launch.GateRequest) (launch.Verdict, error) {
	return launch.Verdict{}, launch.ErrNotCarried
}

func (*box) ReadManifest(context.Context, launch.ManifestRequest) (launch.ManifestSummary, []launch.Diagnostic, error) {
	return launch.ManifestSummary{}, nil, launch.ErrNotCarried
}

func (*box) Release(context.Context, string) (launch.Release, error) {
	return launch.Release{}, launch.ErrNotCarried
}

const cliProfile = "bundles: [aiops-core, aiops-cli]\n"

func (*box) ParseConfig(context.Context, []byte, bool) (any, error) { return nil, launch.ErrNotCarried }

func (*box) Shipped(ctx context.Context) (map[string][]byte, error) {
	return map[string][]byte{"profiles/cli/profile.yaml": []byte(cliProfile)}, ctx.Err()
}

func profileRequest(home, p string) def.ProfileRequest {
	return def.ProfileRequest{Caller: caller(), Home: home, Profile: p}
}

// profile init writes through the write of the home (ADR-061 decision 17): it restores
// the snapshot that an interrupted write left before it writes, and says so, so the
// profile it copies outlives the next write; it writes the profile with mode 0600 and
// leaves no snapshot; it creates a missing home but not a missing parent; and it
// answers by run/status.json for the profile it wrote.
func TestInitProfileWritesThroughTheSnapshot(t *testing.T) {
	l := Library{LockWait: time.Second, Box: &box{}}
	h := newHome(t)
	put(t, h, "snapshot/paths.json", `{"Replaced":["trust.yaml"],"Created":["profiles"]}`)
	put(t, h, "snapshot/files/trust.yaml", "trusted\n")
	ch, err := l.InitProfile(t.Context(), profileRequest(h.Dir, "cli"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Notes) < 2 || !strings.Contains(ch.Notes[0], "restored") || !strings.Contains(ch.Notes[len(ch.Notes)-1], "copied the shipped profile cli") {
		t.Errorf("notes %q; want the restore, then the copy", ch.Notes)
	}
	p := filepath.Join(h.Dir, "profiles", "cli", "profile.yaml")
	if !slices.Equal(ch.Written, []string{p}) || ch.Outcome != def.NotRunning {
		t.Errorf("change %+v; want %s written and not-running", ch, p)
	}
	if got := tree(t, h); !equal(got, map[string]string{"trust.yaml": "trusted\n", "profiles/cli/profile.yaml": cliProfile}) {
		t.Errorf("home %v; want trust.yaml restored and the profile copied", got)
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%s: %v, %v; want mode 0600", p, st, err)
	}
	// The next write keeps the profile.
	if _, err := h.Write(t.Context(), Write{Command: "next", Plan: plan([]Change{{Path: "trust.yaml", Data: []byte("x\n")}})}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("the next write removed the profile that init copied: %v", err)
	}
	// A process of the profile runs: the write is not submitted; one of another profile runs: not-running.
	_ = os.Remove(p)
	put(t, h, "run/status.json", `{"phase": "running", "profile": "cli"}`)
	if ch, err := l.InitProfile(t.Context(), profileRequest(h.Dir, "cli")); err != nil || ch.Outcome != def.RestartRequired || ch.Reason != def.ReasonNotSubmitted {
		t.Errorf("with cli running: %+v, %v; want restart-required, not-submitted", ch, err)
	}
	_ = os.Remove(p)
	put(t, h, "run/status.json", `{"phase": "running", "profile": "dev"}`)
	if ch, err := l.InitProfile(t.Context(), profileRequest(h.Dir, "cli")); err != nil || ch.Outcome != def.NotRunning {
		t.Errorf("with dev running: %+v, %v; want not-running", ch, err)
	}
	// A missing parent fails the write and creates nothing.
	missing := filepath.Join(t.TempDir(), "no", "such", "home")
	if _, err := l.InitProfile(t.Context(), profileRequest(missing, "cli")); err == nil {
		t.Error("profile init created a home whose parent is missing")
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(missing))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the missing parent: %v; want it still missing", err)
	}
}

// profile sanitize sets aside each layer file that stops the composition, the profile
// layer and then the site layer, renaming it to <name>.bak-<time> through the write of
// the home, and submits the profile; a profile that composes changes nothing; a
// refused write puts every file back (ADR-061 decisions 17 and 41).
func TestSanitizeProfileSetsAsideWhatStops(t *testing.T) {
	b := &box{}
	l := Library{LockWait: time.Second, Box: b}
	h := newHome(t)
	put(t, h, "profiles/cli/aiops.patch.yml", "broken\n")
	put(t, h, "aiops.patch.yml", "broken\n")
	ch, err := l.SanitizeProfile(t.Context(), profileRequest(h.Dir, ""))
	if err != nil {
		t.Fatal(err)
	}
	got := tree(t, h)
	var aside []string
	for p, data := range got {
		if strings.Contains(p, ".bak-") && data == "broken\n" {
			aside = append(aside, p)
		}
	}
	slices.Sort(aside)
	if len(aside) != 2 || !strings.HasPrefix(aside[0], "aiops.patch.yml.bak-") || !strings.HasPrefix(aside[1], "profiles/cli/aiops.patch.yml.bak-") {
		t.Fatalf("home %v; want both layer files set aside", got)
	}
	if _, ok := got["aiops.patch.yml"]; ok {
		t.Errorf("the site layer is still in place")
	}
	if len(ch.Written) != 4 || len(ch.Notes) != 2 || ch.Outcome != def.NotRunning || !strings.Contains(ch.Notes[0], "set aside as aiops.patch.yml.bak-") {
		t.Errorf("change %+v; want each copy and each removal written, a note per file and not-running", ch)
	}
	for _, q := range b.requests() {
		if q.Home != h.Dir || q.Profile != "cli" {
			t.Errorf("render %+v; want the home and the profile cli", q)
		}
	}
	before := tree(t, h)
	if ch, err := l.SanitizeProfile(t.Context(), profileRequest(h.Dir, "cli")); err != nil || len(ch.Written) != 0 || ch.Outcome != "" ||
		len(ch.Notes) != 1 || !strings.Contains(ch.Notes[0], "no layer file of the home stops the composition of cli") {
		t.Errorf("a second sanitize: %+v, %v; want nothing written or submitted and a note", ch, err)
	}
	if got := tree(t, h); !equal(got, before) {
		t.Errorf("a sanitize with nothing to set aside changed the home: %v", got)
	}
}

// profile sanitize gives no all-clear on a profile that does not compose for a file it
// does not set aside, its profile.yaml or a profile that exists nowhere: it exits 1,
// naming the file and what to do, as the server's refusal would (ADR-061 decision 41).
func TestSanitizeProfileRefusesWhatItCannotSetAside(t *testing.T) {
	l := Library{LockWait: time.Second, Box: &box{}}
	h := newHome(t)
	put(t, h, "profiles/dev/profile.yaml", "broken\n")
	put(t, h, "profiles/dev/aiops.patch.yml", "broken\n")
	ch, err := l.SanitizeProfile(t.Context(), profileRequest(h.Dir, "dev"))
	if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "profiles/dev/profile.yaml") || slices.ContainsFunc(ch.Notes, func(n string) bool { return strings.Contains(n, "no layer file") }) {
		t.Errorf("sanitize of a profile whose profile.yaml stops it: %+v, %v; want ErrRefused naming profiles/dev/profile.yaml and no all-clear", ch, err)
	}
}

// Render and VerifyProfile hand the request to the toolbox and write nothing; a home
// that is not absolute and a profile name that is a path are usage errors.
func TestRenderHandsTheRequestOn(t *testing.T) {
	b := &box{}
	l := Library{LockWait: time.Second, Box: b}
	h := newHome(t)
	before := tree(t, h)
	q := launch.RenderRequest{Home: h.Dir, Profile: "p", Patches: []string{"/p.yml"}, Dumps: []string{"--dump"}}
	if r, err := l.Render(t.Context(), def.RenderRequest{Caller: caller(), RenderRequest: q}); err != nil || len(r.Departures) != 1 {
		t.Fatalf("Render = %+v, %v", r, err)
	}
	if v, err := l.VerifyProfile(t.Context(), def.RenderRequest{Caller: caller(), RenderRequest: launch.RenderRequest{Home: h.Dir, Dumps: []string{"--dump"}}}); err != nil || len(v.Departures) != 1 {
		t.Fatalf("VerifyProfile = %+v, %v", v, err)
	}
	reqs := b.requests()
	if len(reqs) != 3 || !slices.Equal(reqs[0].Patches, q.Patches) || reqs[1].Patches != nil || reqs[2].Profile != "cli" || reqs[2].Dumps != nil {
		t.Errorf("requests %+v; want the first as given, then the home without the patch, to compare with, and the last for cli with no dump", reqs)
	}
	if got := tree(t, h); !equal(got, before) {
		t.Errorf("a render changed the home: %v", got)
	}
	for _, r := range []def.RenderRequest{{RenderRequest: launch.RenderRequest{Home: "home", Profile: "p"}}, {RenderRequest: launch.RenderRequest{Profile: "../p"}}} {
		if _, err := l.Render(t.Context(), r); !errors.Is(err, def.ErrUsage) {
			t.Errorf("Render %+v: %v, want ErrUsage", r.RenderRequest, err)
		}
	}
	for _, p := range []string{"", "..", "a/b"} {
		if _, err := l.InitProfile(t.Context(), profileRequest(h.Dir, p)); !errors.Is(err, def.ErrUsage) {
			t.Errorf("profile init %q: %v, want ErrUsage", p, err)
		}
	}
}

// swapBox renders what of says for a request, and records the requests.
type swapBox struct {
	box
	of func(launch.RenderRequest) launch.Rendered
}

func (b *swapBox) Render(ctx context.Context, q launch.RenderRequest) (launch.Rendered, error) {
	b.mu.Lock()
	b.reqs = append(b.reqs, q)
	b.mu.Unlock()
	return b.of(q), ctx.Err()
}

// rows is a render whose enabled rows, each "<row> <plugin>", provide the durable-class
// key kv, beside a row that provides a key of no such class.
func rows(kv ...string) launch.Rendered {
	r := launch.Rendered{Composition: launch.Composition{Rows: []launch.Row{{ID: "clock", Plugin: "aiops/clock", Enabled: true}}},
		Keys: []launch.KeyProviders{{Name: "clock", Rows: []string{"clock"}}}}
	k := launch.KeyProviders{Name: "kv", Durable: true}
	for _, s := range kv {
		id, plugin, _ := strings.Cut(s, " ")
		k.Rows = append(k.Rows, id)
		r.Composition.Rows = append(r.Composition.Rows, launch.Row{ID: id, Plugin: plugin, Enabled: true})
	}
	if len(kv) > 0 {
		r.Keys = append(r.Keys, k)
	}
	return r
}

// keyed makes the key pair of the site operator of h, as the first command that changes a profile does.
func keyed(t *testing.T, h Home) Home {
	t.Helper()
	if _, err := h.siteKey(); err != nil {
		t.Fatal(err)
	}
	return h
}

// says fails the test unless the diagnostics of r are want, each "warning: <text>" or
// "error: <text>", of which the text of the diagnostic holds each part between " ... ".
func says(t *testing.T, name string, r launch.Rendered, want ...string) {
	t.Helper()
	ok := len(r.Diagnostics) == len(want)
	for i := 0; ok && i < len(want); i++ {
		kind, text, _ := strings.Cut(want[i], ": ")
		ok = r.Diagnostics[i].Warning == (kind == "warning")
		for _, part := range strings.Split(text, " ... ") {
			ok = ok && strings.Contains(r.Diagnostics[i].Text, part)
		}
	}
	if !ok {
		t.Errorf("%s: diagnostics %+v; want %q", name, r.Diagnostics, want)
	}
}

const (
	oldKV    = "kv-postgres aiops/kv-postgres"
	newKV    = "kv-test aiops-test/kv-test"
	swapOfKV = "durable swap of kv: kv-postgres (aiops/kv-postgres) -> kv-test (aiops-test/kv-test)"
)

// member is one member of the answer to drained for the row "kv-postgres".
func member(registered, drained bool, failed string) pluginmanager.Answer {
	return pluginmanager.Answer{Drained: []wire.Drained{{Key: "kv", Row: "kv-postgres", Plugin: "aiops/kv-postgres", Registered: registered, Drained: drained, Error: failed}}}
}

// profile render names each durable swap of its candidate with what the running process
// says of the provider that goes: a true answer is a warning line, and one that is not
// true refuses the render. It asks the plugin manager once, for a candidate that it renders
// for the role of the process, and a candidate that keeps the provider has no swap (ADR-062
// decision 28; ADR-064 decision 30).
func TestRenderReportsADurableSwap(t *testing.T) {
	held := member(true, false, "")
	for _, c := range []struct {
		name      string
		reply     pluginmanager.Answer
		candidate launch.Rendered
		want      []string
	}{
		{"drained", member(true, true, ""), rows(newKV), []string{"warning: " + swapOfKV + " ... Drained() is true in the running process"}},
		{"held", held, rows(newKV), []string{"error: " + swapOfKV + " ... Drained() is false in the running process"}},
		{"no registration", member(false, false, ""), rows(newKV), []string{"error: " + swapOfKV + " ... registered no Drained()"}},
		{"failed", member(true, false, "the store is down"), rows(newKV), []string{"error: " + swapOfKV + " ... Drained() failed in the running process: the store is down"}},
		{"no successor", held, rows(), []string{"error: durable swap of kv: kv-postgres (aiops/kv-postgres) -> no row ... is false"}},
		{"another plugin in the row", held, rows("kv-postgres aiops-test/kv-test"), []string{"error: durable swap of kv: kv-postgres (aiops/kv-postgres) -> kv-postgres (aiops-test/kv-test) ... is false"}},
		{"a second row beside the first", held, rows(oldKV, newKV), nil},
		{"kept", held, rows(oldKV), nil},
		{"a key that nothing provided", pluginmanager.Answer{Drained: []wire.Drained{}}, rows(newKV), nil},
	} {
		b := &swapBox{of: func(launch.RenderRequest) launch.Rendered { return c.candidate }}
		h := keyed(t, newHome(t))
		p := managertest.Serve(t, h.Dir, managertest.Says(c.reply))
		r, err := Library{Box: b}.Render(t.Context(), def.RenderRequest{RenderRequest: launch.RenderRequest{Home: h.Dir, Profile: "dev"}})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		says(t, c.name, r, c.want...)
		if got := p.Routes(); !slices.Equal(got, []string{"GET /drained"}) || len(b.requests()) != 1 {
			t.Errorf("%s: the process was asked for %q, after %d renders; want one drained and one render", c.name, got, len(b.requests()))
		}
	}
	// --accept-loss names a definition, which the process says of each key; that of another one
	// changes nothing (ADR-066 decision 17).
	gone := member(true, false, "")
	gone.Drained[0].Definition = "store"
	for _, c := range []struct {
		name         string
		reply        pluginmanager.Answer
		accept, want string
	}{
		{"accepted", held, "kv", "warning: " + swapOfKV + " ... is false in the running process ... what it holds is lost"},
		{"accepted by its definition", gone, "store", "warning: " + swapOfKV + " ... what it holds is lost"},
		{"another definition", gone, "kv", "error: " + swapOfKV + " ... is false in the running process"},
	} {
		h := keyed(t, newHome(t))
		managertest.Serve(t, h.Dir, managertest.Says(c.reply))
		r, err := Library{Box: &swapBox{of: func(launch.RenderRequest) launch.Rendered { return rows(newKV) }}}.Render(t.Context(),
			def.RenderRequest{Caller: def.Caller{AcceptLoss: []string{c.accept}}, RenderRequest: launch.RenderRequest{Home: h.Dir, Profile: "dev"}})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		says(t, c.name, r, c.want)
	}
	// A process of the role api mounts the rows of that role alone, so a render for every
	// role compares what the process would mount.
	b := &swapBox{of: func(q launch.RenderRequest) launch.Rendered {
		if slices.Equal(q.Roles, []string{"api"}) && len(q.Dumps) == 0 {
			return rows(newKV)
		}
		return rows(oldKV, newKV)
	}}
	h := keyed(t, newHome(t))
	managertest.Serve(t, h.Dir, managertest.Says(held))
	put(t, h, "run/status.json", `{"phase": "running", "profile": "dev", "role": "api"}`)
	r, err := Library{Box: b}.Render(t.Context(), def.RenderRequest{RenderRequest: launch.RenderRequest{Home: h.Dir, Profile: "dev", Dumps: []string{"--dump"}}})
	if err != nil {
		t.Fatal(err)
	}
	says(t, "a process of one role", r, "error: "+swapOfKV)
	if len(r.Composition.Rows) != 3 {
		t.Errorf("the render returned %+v; want the candidate of its own roles", r.Composition)
	}
}

// With no process of the profile the swap is a warning, not evaluated. The render then
// knows the provider that goes only where the request brings the new one, in a patch, a
// directory of bundles or a distribution; for any other durable-class key it says that it
// does not know of a swap, never nothing (ADR-064 decision 30).
func TestRenderNotEvaluatedWithoutAProcess(t *testing.T) {
	const none = "not evaluated: no running process"
	h := newHome(t)
	b := &swapBox{of: func(q launch.RenderRequest) launch.Rendered {
		if len(q.Patches) == 0 && q.Bundles == "" && q.Against == "" {
			return rows(oldKV)
		}
		return rows(newKV)
	}}
	l := Library{Box: b}
	render := func(name string, q launch.RenderRequest, want ...string) {
		t.Helper()
		q.Profile = "dev"
		r, err := l.Render(t.Context(), def.RenderRequest{RenderRequest: q})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		says(t, name, r, want...)
	}
	swapped := "warning: " + swapOfKV + " ... " + none
	render("no status", launch.RenderRequest{Home: h.Dir, Patches: []string{"/p.yml"}}, swapped)
	for _, status := range []string{`{"phase": "stopped", "profile": "dev"}`, `{"phase": "running", "profile": "other"}`} {
		put(t, h, "run/status.json", status)
		render(status, launch.RenderRequest{Home: h.Dir, Patches: []string{"/p.yml"}}, swapped)
	}
	render("bundles", launch.RenderRequest{Home: h.Dir, Bundles: "/b"}, swapped)
	render("dist", launch.RenderRequest{Home: h.Dir, Against: "/d/distribution.yaml"}, swapped)
	render("the files of the home", launch.RenderRequest{Home: h.Dir}, "warning: a durable swap of kv would not show here ... "+none)
	render("no home", launch.RenderRequest{Patches: []string{"/p.yml"}})
	b.of = func(launch.RenderRequest) launch.Rendered { return rows() }
	render("no durable key", launch.RenderRequest{Home: h.Dir, Patches: []string{"/p.yml"}})
	b.of = func(launch.RenderRequest) launch.Rendered {
		return launch.Rendered{Diagnostics: []launch.Diagnostic{{Check: "compose", Text: "stopped"}}}
	}
	render("a composition that stopped", launch.RenderRequest{Home: h.Dir}, "error: stopped")
}

// A process that runs the profile and gives no answer leaves the swap not evaluated, with
// the reason, and the render waits for no window. A render writes nothing, so it makes no key pair
// either, and says who does (ADR-062 decision 28).
func TestRenderNamesWhyAProcessGaveNoAnswer(t *testing.T) {
	refuses := func(text, cause string) http.HandlerFunc {
		return managertest.Says(pluginmanager.Answer{Error: wire.NewError(text, cause)})
	}
	for name, c := range map[string]struct {
		answer http.HandlerFunc
		why    string
	}{
		"a busy process":      {refuses("8 requests are open", wire.CauseBusy), "the running process refused the request ... 8 requests"},
		"no plugin manager":   {refuses("no plugin manager serves this process", wire.CauseClosed), "the running process did not answer ... no plugin manager"},
		"an end with no line": {managertest.Cut(), "the running process did not answer"},
		"another form":        {managertest.Says(pluginmanager.Answer{}), "the running process answered in another form"},
		"a result":            {managertest.Says(pluginmanager.Answer{Result: &wire.Result{ID: 1, Status: reload.Passed}}), "the running process answered in another form"},
		"no route":            {managertest.Refuses(http.StatusNotFound, "404 page not found"), "the running process did not answer"},
		"no listener":         {nil, "the running process did not answer"},
		"no key pair":         {nil, "the home has no key pair of the site operator yet"},
	} {
		b := &swapBox{of: func(q launch.RenderRequest) launch.Rendered {
			if len(q.Patches) == 0 {
				return rows(oldKV)
			}
			return rows(newKV)
		}}
		h := newHome(t)
		if name != "no key pair" {
			keyed(t, h)
		}
		managertest.Status(t, h.Dir, "running", "dev")
		if c.answer != nil {
			managertest.Serve(t, h.Dir, c.answer)
		}
		before, start := tree(t, h), time.Now()
		r, err := Library{Box: b}.Render(t.Context(), def.RenderRequest{RenderRequest: launch.RenderRequest{Home: h.Dir, Profile: "dev", Patches: []string{"/p.yml"}}})
		if took := time.Since(start); err != nil || took > 4*time.Second || !equal(tree(t, h), before) {
			t.Fatalf("%s: %v after %s, and the home was %v before it and is %v", name, err, took, before, tree(t, h))
		}
		says(t, name, r, "warning: "+swapOfKV+" ... not evaluated: ... "+c.why)
	}
}

// A process that takes the request and never answers is left after the wait, and the end of
// the caller's context ends the ask at once.
func TestAskDrainedIsBounded(t *testing.T) {
	h := newHome(t)
	key, err := h.siteKey()
	if err != nil {
		t.Fatal(err)
	}
	managertest.Serve(t, h.Dir, managertest.Holds(func() {}))
	a := submit.Ask{Home: h.Dir, Profile: "dev", Key: key, Wait: 200 * time.Millisecond}
	if as, why, err := submit.Drained(t.Context(), a); as != nil || !strings.Contains(why, "did not answer") || err != nil {
		t.Errorf("a silent process: %v, %q, %v", as, why, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	a.Wait = time.Hour
	if as, why, err := submit.Drained(ctx, a); as != nil || why != "" || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Errorf("a caller that gives up: %v, %q, %v after %s", as, why, err, time.Since(start))
	}
}
