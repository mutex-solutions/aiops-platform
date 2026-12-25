// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// agentBox is a run of aiopsctl whose binary ships the agent profile a of one bundle, held
// to the required rows and keys of a server.
func agentBox(t *testing.T, bundle string, extra ...ModuleEntry) *boxFixture {
	b := &boxFixture{extra: fstest.MapFS{}}
	b.fixture = newFixture(t, boxBundle, append(extra, probe(&b.l))...)
	bindLaunch(b.fixture, "t/probe")
	b.dist.RequiredRows, b.dist.RequiredKeys = []string{LoaderRowID, "user"}, []string{"store"}
	b.opt.Command = true
	b.opt.Release = &Release{KeyID: "test-release"} // it trusts what it embeds with no home, as a release does
	b.opt.Files = tree{"h": b.files}
	b.opt.Shipped = fstest.MapFS{
		"profiles/a/profile.yaml": {Data: []byte("kind: agent\nbundles: [s]\n")},
		"profiles/s/profile.yaml": {Data: []byte("bundles: [s]\n")},
		"bundles/s/bundle.yaml":   {Data: []byte(bundle)},
	}
	return b
}

const storeRow = "- insert:\n    - {id: only, plugin: t/store, roles: [api]}\n"

// Run runs the rows of an agent profile beside those of its own process, calls Use once with
// a key that they provide, and stops them before it returns. The required set of a process is
// not asked of them, and nothing is said.
func TestToolboxRunsAnAgentProfile(t *testing.T) {
	b := agentBox(t, storeRow, toy(toySpec{id: "t/broken", apply: func(*kernel.Context, any) error { return errors.New("it breaks") }}))
	tb := b.start(t, nil)
	before := b.errb.String()
	var calls int
	var inner *kernel.Context
	failed := errors.New("the caller fails")
	for _, want := range []error{nil, failed} {
		err := tb.Run(t.Context(), launch.RunRequest{Profile: "a", Needs: []kernel.Dep{kernel.Need(storeKey)}, Use: func(ctx context.Context, c *kernel.Context) error {
			calls, inner = calls+1, c
			if got := storeKey.Of(c); got != "t/store" || ctx.Err() != nil || c.Std().Err() != nil {
				t.Errorf("the store is %q, the contexts %v and %v", got, ctx.Err(), c.Std().Err())
			}
			return want
		}})
		if !errors.Is(err, want) || inner == nil || inner.Std().Err() == nil {
			t.Errorf("Run = %v, want %v and the rows stopped", err, want)
		}
	}
	if said := strings.TrimPrefix(b.errb.String(), before); calls != 2 || said != "" {
		t.Errorf("%d calls; stderr: %q", calls, said)
	}
	// A layer of the home applies, over the shipped files.
	b.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- {id: only, enabled: false}\n")}
	if err := tb.Run(t.Context(), launch.RunRequest{Home: "/h", Profile: "a", Needs: []kernel.Dep{kernel.Need(storeKey)}, Use: used(t)}); err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Errorf("Run with its one row disabled in the home = %v", err)
	}
	// What the site layer inserts is for the processes of the machine and is left out: here a
	// pillar that waits for a store of theirs, and a row whose start fails.
	b.files["aiops.patch.yml"] = &fstest.MapFile{Data: []byte("- insert:\n    - {id: pillar-own, plugin: core:group, inject: [nothing], roles: [api], config: [{id: in, plugin: t/user, roles: [api]}]}\n    - {id: listens, plugin: t/broken, roles: [api]}\n- {id: pillar-own, enabled: true}\n")}
	before = b.errb.String()
	served := false
	if err := tb.Run(t.Context(), launch.RunRequest{Home: "/h", Profile: "a", Needs: []kernel.Dep{kernel.Need(storeKey)}, Use: func(context.Context, *kernel.Context) error { served = true; return nil }}); err != nil || !served {
		t.Errorf("Run with rows that the site layer inserts = %v, Use called: %t", err, served)
	}
	if said := strings.TrimPrefix(b.errb.String(), before); strings.Count(said, "\n") != 2 || !strings.Contains(said, `aiops.patch.yml:2: left-out: the site layer inserts the row "pillar-own"`) || !strings.Contains(said, `"listens"`) {
		t.Errorf("stderr of the run: %q, want a line for each row left out", said)
	}
	if err := tb.Run(t.Context(), launch.RunRequest{Home: "h", Profile: "a", Use: used(t)}); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("Run on a relative home = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := tb.Run(ctx, launch.RunRequest{Profile: "a", Use: func(context.Context, *kernel.Context) error { cancel(); return nil }}); !errors.Is(err, context.Canceled) {
		t.Errorf("Run whose context ends in Use = %v", err)
	}
	if err := tb.Run(ctx, launch.RunRequest{Profile: "a", Use: used(t)}); !errors.Is(err, context.Canceled) {
		t.Errorf("Run after the end of its context = %v", err)
	}
}

// used is a Use that may not be called.
func used(t *testing.T) func(context.Context, *kernel.Context) error {
	return func(context.Context, *kernel.Context) error {
		t.Error("Use is called")
		return nil
	}
}

// Run refuses a profile that is none of an agent, a key that only the plugins of the
// manifest may resolve, a profile with a row that is not ACTIVE or that the gate denies, and
// every request outside aiopsctl.
func TestToolboxRunRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		bundle, profile string
		needs           []kernel.Dep
		server          bool
		err, stderr     string
	}{
		"a profile of a process":   {bundle: storeRow, profile: "s", err: "code 1", stderr: "the profile is no agent profile"},
		"a bound key":              {bundle: storeRow, profile: "a", needs: []kernel.Dep{kernel.Need(launch.ProfileContextKey)}, err: "profileContext"},
		"a row that waits":         {bundle: "- insert:\n    - {id: waits, plugin: t/user, roles: [api]}\n", profile: "a", err: "code 3", stderr: `"waits"`},
		"a row that fails":         {bundle: "- insert:\n    - {id: broken, plugin: t/broken, roles: [api]}\n", profile: "a", err: "code 3", stderr: `"broken" is FAILED`},
		"a row the gate denies":    {bundle: storeRow + "    - {id: denied, plugin: t/unknown, roles: [api]}\n", profile: "a", err: "code 1", stderr: `"denied"`},
		"a profile not there":      {bundle: storeRow, profile: "nope", err: "code 1", stderr: "profiles/nope/profile.yaml"},
		"a process not aiopsctl's": {bundle: storeRow, profile: "a", server: true, err: launch.ErrNotCarried.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			b := agentBox(t, c.bundle, toy(toySpec{id: "t/broken", apply: func(*kernel.Context, any) error { return errors.New("it breaks") }}))
			b.opt.Command = !c.server
			tb := b.start(t, nil)
			err := tb.Run(t.Context(), launch.RunRequest{Profile: c.profile, Needs: c.needs, Use: used(t)})
			if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(b.errb.String(), c.stderr) {
				t.Errorf("Run = %v, want %q; stderr, want %q:\n%s", err, c.err, c.stderr, b.errb.String())
			}
		})
	}
}

// No process boots an agent profile, and none takes its own profile for one while it runs: the
// required set of the manifest would go with it.
func TestNoProcessRunsAnAgentProfile(t *testing.T) {
	for _, command := range []bool{true, false} {
		b := agentBox(t, storeRow)
		b.opt.Command = command
		b.files["profiles/p/profile.yaml"].Data = []byte("bundles: [b]\nkind: agent\n")
		if code := b.run(t.Context()); code != ExitRefused || !strings.Contains(b.errb.String(), "which no process runs") {
			t.Errorf("exit %d; stderr:\n%s", code, b.errb.String())
		}
	}
	b := agentBox(t, storeRow)
	b.start(t, nil)
	b.files["profiles/p/profile.yaml"] = &fstest.MapFile{Data: []byte("bundles: [b]\nkind: agent\n")}
	b.l.mu.Lock()
	defer b.l.mu.Unlock()
	if _, err := b.l.profile.Compose(t.Context()); err == nil || !strings.Contains(err.Error(), "which no process runs") {
		t.Errorf("Compose = %v", err)
	}
}

// profile render takes an agent profile as it is, with and without the server rule.
func TestRenderOfAnAgentProfileAsksForNoRequiredSet(t *testing.T) {
	tb := agentBox(t, storeRow).start(t, nil)
	for _, server := range []bool{true, false} {
		r, err := tb.Render(t.Context(), launch.RenderRequest{Profile: "a", Server: server})
		if err != nil || len(errorTexts(r.Diagnostics)) > 0 || len(r.Required.Rows)+len(r.Required.Keys) != 0 {
			t.Errorf("server %t: %v, %v, required %+v", server, err, r.Diagnostics, r.Required)
		}
		if r, err = tb.Render(t.Context(), launch.RenderRequest{Profile: "s", Server: server}); err != nil || !slices.ContainsFunc(errorTexts(r.Diagnostics), func(s string) bool { return strings.Contains(s, `"user"`) }) {
			t.Errorf("server %t: the same rows in the profile of a process: %v, %v", server, err, r.Diagnostics)
		}
	}
}

func TestKindOfAProfile(t *testing.T) {
	for data, want := range map[string]string{"bundles: [b]\nkind: agent\n": "", "bundles: [b]\nkind: server\n": `kind "server" is not agent`, "bundles: [b]\nkind: [agent]\n": "kind", "kind: agent\n": "states bundles"} {
		_, prof, err := parseProfile("profile.yaml", []byte(data))
		if want == "" && (err != nil || !prof.agent) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: agent %t, %v; want %q", data, prof.agent, err, want)
		}
	}
}
