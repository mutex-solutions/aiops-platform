// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// RunRemote runs the cases of remote code of operations 0.5, the rules of ADR-061
// decisions 46, 70 and 71, each as a subtest of t on a provider of its own. They are
// cases of the suite that Run does not run yet: a case joins Run, and the suite revision
// rises with it (ADR-060 decision 10), in the commit whose code makes the operations row
// pass it, since Run is what the statement of the row attests and a case of Run that the
// row fails takes the suite out of that statement (ADR-060 decision 50). The fake runs
// them from 0.5; the row runs them, each marked expected to fail until its code lands
// (ADR-063 decision 29). Nothing records them (deftest.Ran).
func RunRemote(t *testing.T, mount Mount) {
	t.Run("operations.O36 plugin new refuses a remote form of a registry with no remote contribution, a runtime outside its flag and Python in process, and writes nothing", func(t *testing.T) {
		u := use(t, mount, Setup{})
		for why, r := range map[string]operations.NewRequest{
			"a remote form of commands": {Registry: "commands", ID: "acme/c", Lang: "go", Runtime: "remote"},
			"the runtime wasm":          {Registry: "echoers", ID: "acme/w", Lang: "go", Runtime: "wasm"},
			"Python in process":         {Registry: "echoers", ID: "acme/p", Lang: "python", Runtime: "inproc"},
		} {
			r.Caller, r.Dir = u.caller(), filepath.Join(u.s.Dir, r.Registry+"-"+r.Lang+"-"+r.Runtime)
			if w, err := u.ops.New(t.Context(), r); !errors.Is(err, operations.ErrRefused) || len(w.Paths) != 0 {
				t.Errorf("%s: %v, %v; want ErrRefused and nothing written", why, w, err)
			}
			if _, err := os.Stat(r.Dir); err == nil {
				t.Errorf("%s wrote %s", why, r.Dir)
			}
		}
	})

	t.Run("operations.O37 plugin check of remote code with no container runtime reports step 7 not run and names it, with no attestation, and a check 9 denial fails it", func(t *testing.T) {
		u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
		u.s.Runtime(Runtime{None: true})
		r := u.check()
		want := []string{operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass,
			operations.StepNotApplicable, operations.StepNotRun, operations.StepNotApplicable}
		if got := outcomes(r); !slices.Equal(got, want) || !slices.Equal(r.NotRun, []int{7}) || r.Attestation != nil || !r.Passed() {
			t.Errorf("plugin check = %q, NotRun %v, attestation %s; want %q, step 7 named, no attestation, and no step failed", got, r.NotRun, r.Attestation, want)
		}
		// A remote manifest that provides a key is denied with check 9 on the manifest
		// alone (ADR-061 decision 53).
		provides := EchoRemote
		provides.Provides = []string{"echoers"}
		u = use(t, mount, Setup{Plugin: Plugin{Summary: provides}})
		u.s.Runtime(Runtime{None: true})
		r = u.check()
		if s := r.Steps[6]; s.Outcome != operations.StepFail || len(r.NotRun) != 0 || r.Passed() ||
			!slices.ContainsFunc(s.Diagnostics, func(d launch.Diagnostic) bool { return d.Check == "9" && !d.Warning }) {
			t.Errorf("plugin check of a remote manifest that provides a key: step 7 %+v, NotRun %v; want it failed with check 9", s, r.NotRun)
		}
	})

	t.Run("operations.O38 plugin verify of remote code with no container runtime runs neither the step image nor suites, and does not pass", func(t *testing.T) {
		u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
		u.s.Runtime(Runtime{})
		spec := u.remote(true)
		u.s.Runtime(Runtime{None: true})
		v, err := u.verify(spec)
		var got []string
		for _, s := range v.Steps {
			got = append(got, s.Name+" "+s.Outcome)
		}
		if want := []string{"signature pass", "attestation pass", "image not-run", "suites not-run"}; err != nil || v.Passed || !slices.Equal(got, want) {
			t.Errorf("verify = %q, passed %v, %v; want %q and no pass", got, v.Passed, err, want)
		}
		// An artifact with no verified signature runs neither step (ADR-020 decision 45).
		u = use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
		u.s.Runtime(Runtime{})
		if v, err := u.verify(u.remote(false)); !errors.Is(err, operations.ErrRefused) || len(v.Steps) != 0 {
			t.Errorf("verify of an unsigned remote artifact = %+v, %v; want ErrRefused and no step", v, err)
		}
	})

	t.Run("operations.O40 plugin smoke of remote code with no repository, or one with a tag, is a usage error that calls no part of the toolbox", func(t *testing.T) {
		u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
		u.s.Runtime(Runtime{Kernel: "kernel"})
		q := operations.BuildRequest{Caller: u.caller(), BuildRequest: launch.BuildRequest{Plugin: u.remotePlugin(),
			Against: "oci://registry.test/aiops/release@sha256:" + strings.Repeat("ab", 32), ModCache: filepath.Join(u.s.Dir, "modcache")}}
		if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) || !strings.Contains(err.Error(), "--repository") {
			t.Errorf("smoke with no repository: %v; want ErrUsage naming --repository", err)
		}
		q.Repository = u.s.Registry + "/echo-remote:0.1.0"
		if _, err := u.ops.Smoke(t.Context(), q); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("smoke with a repository that holds a tag: %v; want ErrUsage", err)
		}
		if units := u.s.Units(); len(units) != 0 {
			t.Errorf("smoke with a usage error called the runtime: %q", units)
		}
	})
}

// start is plugin start of the plugin id.
func (u *user) start(id string) (operations.Started, error) {
	return u.ops.Start(u.t.Context(), operations.StartRequest{Caller: u.caller(), Home: u.s.Home, ID: id})
}

// remotePlugin writes the files of RemotePlugin under Dir/remote and returns that
// directory.
func (u *user) remotePlugin() string {
	u.t.Helper()
	dir := filepath.Join(u.s.Dir, "remote")
	for name, data := range RemotePlugin {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			u.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			u.t.Fatal(err)
		}
	}
	return dir
}

// remote packs RemotePlugin, signed with the key of an author whom trust.yaml lists for
// acme/* and the runtime remote where sign is true, pushes it to the registry and returns
// the spec that the push answered.
func (u *user) remote(sign bool) string {
	u.t.Helper()
	dir, out := u.remotePlugin(), filepath.Join(u.s.Dir, "remote-artifact")
	pub := u.key("remote-author")
	u.trust(operations.TrustRequest{KeyFile: pub, IDs: []string{"acme/*"}, Runtimes: []string{"remote"}})
	if _, err := u.ops.Pack(u.t.Context(), operations.PackRequest{Caller: u.caller(), Dir: dir, Out: out}); err != nil {
		u.t.Fatal(err)
	}
	if sign {
		if _, err := u.ops.Sign(u.t.Context(), operations.SignRequest{Caller: u.caller(), Out: out, Key: private(pub)}); err != nil {
			u.t.Fatal(err)
		}
	}
	p, err := u.ops.Push(u.t.Context(), operations.PushRequest{Caller: u.caller(), Out: out, Registry: u.s.Registry + "/echo-remote"})
	if err != nil {
		u.t.Fatal(err)
	}
	return p.Spec
}
