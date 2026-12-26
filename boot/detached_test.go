// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// The committed composition tells a row that the admission of the boot detached from one that
// an operator disabled, says what its manifest listens on, and names a row that the profile
// enables of an artifact whose bundle does not read, so that a gate goes on expecting their
// listeners (ADR-066 decision 6; test/recomposition runs the gate on such a composition).
func TestCommittedMarksWhatAdmissionDetached(t *testing.T) {
	var l launched
	const icpt = ", intercept: {composition: x}" // gate check 8 denies the row
	f := newFixture(t, happyBundle+"    - {id: probe, plugin: t/probe, roles: [api]}\n    - {id: ghost, plugin: t/ghost, roles: [api]}\n"+
		"    - {id: freeze, plugin: t/freeze, roles: [api]"+icpt+"}\n    - {id: off, plugin: t/freeze, roles: [api], enabled: false}\n"+
		"    - {id: g, plugin: \"core:group\", roles: [api]"+icpt+", config: [{id: in, plugin: t/freeze, roles: [api]}]}\n",
		probe(&l), ModuleEntry{ID: "t/freeze", Module: "example.test/t/freeze", Version: "v0.1.0", Hooks: []HookDecl{{Hook: "internal/status", StageName: kernel.DefaultStage}},
			Plugin: kernel.Define(kernel.Plugin{ID: "t/freeze", Hooks: []kernel.HookUse{kernel.InternalStatus.Use(kernel.DefaultStage)}, Apply: func(*kernel.Context, any) error { return nil }})})
	bindLaunch(f, "t/probe")
	f.dist.SealedHooks = []HookListeners{{Hook: "internal/status", Plugins: []string{"t/freeze"}}}
	f.files["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b, acme/pack]")}
	f.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: \"pack:freeze\", enabled: true}\n- {id: \"pack:off\", enabled: true}\n- {id: \"pack:off\", enabled: false}\n- {id: \"other:freeze\", enabled: true}\n")}
	done := f.start(t.Context())
	f.waitReady(t, done)
	l.mu.Lock()
	pc := l.profile
	l.mu.Unlock()
	c := pc.Committed()
	status := []string{"internal/status"}
	for _, r := range c.Rows {
		want, ok := map[string]struct {
			denied bool
			hooks  []string
		}{"ghost": {true, nil}, "freeze": {true, status}, "off": {false, status}, "g": {true, []string{}}, "g:in": {false, status}, "store": {false, []string{}}}[r.ID]
		if ok && (r.Denied != want.denied || r.Denied && r.Enabled || !slices.Equal(r.Hooks, want.hooks) || (r.Hooks == nil) != (want.hooks == nil)) {
			t.Errorf("row %s: enabled %v, denied %v, hooks %#v; want %+v", r.ID, r.Enabled, r.Denied, r.Hooks, want)
		}
	}
	if !slices.Equal(c.Lost, []string{"pack:freeze"}) {
		t.Errorf("Lost = %q, want the one row that the profile enables of the artifact", c.Lost)
	}
	// The operator disables the row, by hand or with plugin disable, and reload takes the
	// generation: it has the rows of the one before, and none that is lost.
	f.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: \"pack:freeze\", enabled: false}\n")}
	next, err := pc.Compose(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a, err := pc.Admit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range a.Denied {
		if d.Row == "acme/pack" {
			t.Errorf("a generation in which every row of the artifact is off is refused: %+v", d)
		}
	}
	if err := pc.Commit(next); err != nil {
		t.Fatal(err)
	}
	if c := pc.Committed(); len(next.Lost) != 0 || len(c.Lost) != 0 {
		t.Errorf("Lost = %q, and %q once it is committed; want none", next.Lost, c.Lost)
	}
	if got := pc.Committed().Uncomposed; !slices.Equal(got, []string{"acme/pack"}) {
		t.Errorf("Uncomposed = %q, want the artifact, whose rows are all off", got)
	}
	if code := stopAndWait(t, f, done); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
}

// The composition names each installed artifact none of whose rows it has, whatever the patches say of
// them, and so does what the launcher hands out: a purge asks for them (ADR-042 decision 3).
func TestAnArtifactThatDidNotComposeIsNamed(t *testing.T) {
	for patch, want := range map[string][]string{
		"[]":                                {"acme/clash", "acme/gone"},
		`[{id: "gone:db", enabled: false}]`: {"acme/clash", "acme/gone"},
		`[{id: "gone:db", enabled: true}]`:  {"acme/clash", "acme/gone"},
	} {
		files := fstest.MapFS{"profiles/p/profile.yaml": {Data: []byte("bundles: [b, acme/pack, acme/gone, acme/clash]")},
			"bundles/b/bundle.yaml":          {Data: []byte(rows("id: clash, plugin: o/x, roles: [api]"))},
			"bundles/acme/pack/bundle.yaml":  {Data: []byte(rows("id: e, plugin: acme/pack, roles: [api], enabled: false"))},
			"bundles/acme/clash/bundle.yaml": {Data: []byte(rows("id: e, plugin: acme/clash, roles: [api], enabled: false"))},
			"aiops.patch.yml":                {Data: []byte(patch)}}
		c, _, err := Compose(Sources{Profile: "p", Home: files, Bundles: files}, Options{Server: true})
		if got := launchComposition(c).Uncomposed; err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v; want %q", patch, got, err, want)
		}
	}
}

// A row of an artifact whose bundle does not read is off when a patch disables the row, the
// group of the artifact or a group between them, as it is where the bundle reads.
func TestALostRowIsOffWithItsGroup(t *testing.T) {
	for patch, want := range map[string]string{
		`[{id: "pack:freeze", enabled: true}]`:                                                        "pack:freeze",
		`[{id: "pack:freeze", enabled: true}, {id: pack, enabled: false}]`:                            "",
		`[{id: pack, enabled: true}]`:                                                                 "", // a group listens to nothing
		`[{id: pack, enabled: false}, {id: pack, enabled: true}, {id: "pack:freeze", enabled: true}]`: "pack:freeze",
		`[{id: "pack:g:freeze", enabled: true}, {id: "pack:g", enabled: false}]`:                      "",
		`[{id: "pack:g:freeze", enabled: true}, {id: "pack:gg", enabled: false}]`:                     "pack:g:freeze",
		`[{id: "pack:freeze", enabled: true}, {id: "pack:freeze", enabled: false}]`:                   "",
	} {
		files := fstest.MapFS{"profiles/p/profile.yaml": {Data: []byte("bundles: [acme/pack]")}, "aiops.patch.yml": {Data: []byte(patch)}}
		c, _, err := Compose(Sources{Profile: "p", Home: files, Bundles: files}, Options{Server: true})
		if got := strings.Join(c.Lost, " "); err != nil || got != want {
			t.Errorf("%s: lost %q, %v; want %q", patch, got, err, want)
		}
	}
}
