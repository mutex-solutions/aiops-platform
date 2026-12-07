// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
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
	id, other := EchoRemote.ID, "acme/other-remote"
	installed := func(r Remote) map[string]Remote { return map[string]Remote{id: r} }
	dev, both := []string{"dev"}, []string{"dev", "ops"}
	// ops renders the row of the remote plugin enabled, for a case whose ops enables it.
	opsEnabled := map[string]launch.Rendered{"ops": {Composition: launch.Composition{Rows: []launch.Row{{ID: RemoteRow, Plugin: id, Origin: id, Enabled: true}}}}}

	t.Run("operations.O28 Home reads what the home holds of each remote plugin and the fingerprint of the kernel", func(t *testing.T) {
		u := use(t, mount, Setup{Remote: map[string]Remote{id: {Profiles: dev, Enabled: dev}, other: {Profiles: []string{"ops"}, NoEndpoint: true, NoPin: true}}})
		r := u.home().Remote
		a, b := r.IDs[id], r.IDs[other]
		if r.Kernel == "" || len(r.IDs) != 2 || !a.Unit || a.Endpoint == "" || a.Pin == "" || a.Pin == r.Kernel || !b.Unit || b.Endpoint != "" || b.Pin != "" {
			t.Errorf("Home.Remote = %+v; want the kernel's fingerprint, the unit, the endpoint and the pin of %s, and the unit alone of %s", r, id, other)
		}
		if h := u.homeOf("dev"); !slices.Contains(h.Bundles, id) || !h.Enabled[RemoteRow] {
			t.Errorf("dev = %+v; want %s installed and %s enabled", h, id, RemoteRow)
		}
		if r := use(t, mount, Setup{}).home().Remote; r.Kernel != "" || len(r.IDs) != 0 {
			t.Errorf("Home.Remote of a home with no remote code = %+v, want nothing", r)
		}
	})

	t.Run("operations.O29 plugin start refuses an id with no unit, a unit that install does not render, no runtime and no home, and writes and starts nothing", func(t *testing.T) {
		for why, c := range map[string]struct {
			r    Remote
			rt   Runtime
			want error
		}{
			"no unit":                             {Remote{Profiles: dev, NoUnit: true, NoPin: true}, Runtime{Kernel: "kernel"}, operations.ErrRefused},
			"a unit that install does not render": {Remote{Profiles: dev, Tampered: true, NoPin: true}, Runtime{Kernel: "kernel"}, operations.ErrRefused},
			"no container runtime":                {Remote{Profiles: dev, NoPin: true}, Runtime{None: true}, launch.ErrNoRuntime},
		} {
			u := use(t, mount, Setup{Remote: installed(c.r)})
			u.s.Runtime(c.rt)
			before := u.home()
			if _, err := u.start(id); !errors.Is(err, c.want) || !reflect.DeepEqual(u.home(), before) || slices.Contains(u.s.Units(), "start "+id) {
				t.Errorf("%s: %v, the runtime called %q; want %v, nothing written and nothing started", why, err, u.s.Units(), c.want)
			}
		}
		u := use(t, mount, Setup{})
		u.s.Runtime(Runtime{})
		if _, err := u.start("acme/none"); !errors.Is(err, operations.ErrRefused) {
			t.Errorf("start of an id that the home does not hold: %v, want ErrRefused", err)
		}
		if _, err := u.ops.Start(t.Context(), operations.StartRequest{Caller: u.caller(), ID: id}); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("start with no home: %v, want ErrUsage", err)
		}
	})

	t.Run("operations.O30 plugin start runs the unit and attaches the kernel container once, and a second start starts nothing", func(t *testing.T) {
		u := use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
		u.s.Runtime(Runtime{Kernel: "kernel"})
		s, err := u.start(id)
		if err != nil || s.ID != id || s.Outcome != "started" || !strings.Contains(s.Image, "@sha256:") || s.Target != "compose" ||
			s.Kernel != "attached" || s.KernelContainer != "kernel" || len(s.Change.Written) != 0 {
			t.Errorf("Start = %+v, %v; want started by digest on compose, the kernel container attached, and nothing written", s, err)
		}
		if s, err := u.start(id); err != nil || s.Outcome != "running" || s.Kernel != "already-attached" {
			t.Errorf("a second Start = %+v, %v; want running and already-attached", s, err)
		}
		u = use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
		u.s.Runtime(Runtime{})
		if s, err := u.start(id); err != nil || s.Outcome != "started" || s.Kernel != "none" {
			t.Errorf("Start with no kernel container = %+v, %v; want started and none", s, err)
		}
		// A kernel container that started after the instance is attached by the same
		// command, and the target is the one found on the host (ADR-061 decision 48).
		u = use(t, mount, Setup{Remote: installed(Remote{Profiles: dev})})
		u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}, Systemd: []string{id}})
		if s, err := u.start(id); err != nil || s.Outcome != "running" || s.Kernel != "attached" || s.Target != "systemd" {
			t.Errorf("Start of a running unit of the systemd target = %+v, %v; want running, attached and systemd", s, err)
		}
	})

	t.Run("operations.O31 plugin start writes a pin and an endpoint that the home lacks under the lock, and restarts an instance that ran", func(t *testing.T) {
		lacks := installed(Remote{Profiles: dev, Enabled: dev, NoPin: true, NoEndpoint: true})
		u := use(t, mount, Setup{Remote: lacks})
		u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
		s, err := u.start(id)
		if r := u.home().Remote.IDs[id]; err != nil || s.Outcome != "restarted" || len(s.Change.Written) == 0 || r.Pin == "" || r.Endpoint == "" {
			t.Errorf("Start = %+v, %v, the home %+v; want restarted, with a pin and an endpoint written", s, err, r)
		}
		u = use(t, mount, Setup{Remote: lacks, Held: "aiopsctl plugin enable", LockWait: 50 * time.Millisecond})
		u.s.Runtime(Runtime{Kernel: "kernel"})
		before := u.home()
		if _, err := u.start(id); !errors.Is(err, operations.ErrLocked) || !reflect.DeepEqual(u.home(), before) || slices.Contains(u.s.Units(), "start "+id) {
			t.Errorf("Start while another writer holds the lock: %v; want ErrLocked, nothing written and nothing started", err)
		}
	})

	t.Run("operations.O32 plugin enable of a remote row whose endpoint or pin the home lacks is refused, and writes and submits nothing", func(t *testing.T) {
		for why, r := range map[string]Remote{"no endpoint": {Profiles: dev, NoEndpoint: true}, "no pin": {Profiles: dev, NoPin: true}} {
			u := use(t, mount, Setup{Result: Passed, Remote: installed(r)})
			before := u.homeOf("dev")
			if ch, err := u.ops.Enable(t.Context(), u.row(RemoteRow)); !errors.Is(err, operations.ErrRefused) || ch.Result != nil || !reflect.DeepEqual(u.homeOf("dev"), before) {
				t.Errorf("enable with %s: %+v, %v; want ErrRefused, no submission and nothing written", why, ch, err)
			}
		}
	})

	t.Run("operations.O33 plugin disable of the last enabled row of a remote plugin deletes its pin, submits, and then stops its unit", func(t *testing.T) {
		running := Runtime{Kernel: "kernel", Running: []string{id}}
		u := use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
		u.s.Runtime(running)
		ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow))
		if units := u.s.Units(); err != nil || ch.Unit.Outcome != operations.UnitStopped || u.home().Remote.IDs[id].Pin != "" ||
			len(units) == 0 || units[len(units)-1] != "stop "+id {
			t.Errorf("Disable = %+v, %v, the runtime called %q; want the pin deleted and the unit stopped last", ch.Unit, err, units)
		}
		// A submission that is rolled back restores the pin and stops nothing.
		u = use(t, mount, Setup{Result: &reload.WireResult{ID: 8, Status: reload.RolledBack, Generation: 3}, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
		u.s.Runtime(running)
		before := u.home().Remote
		if _, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); !errors.Is(err, operations.ErrSubmission) || !reflect.DeepEqual(u.home().Remote, before) ||
			slices.Contains(u.s.Units(), "stop "+id) {
			t.Errorf("Disable rolled back: %v, the runtime called %q; want ErrSubmission, the pin back and no stop", err, u.s.Units())
		}
		// A stop that fails, or no runtime, keeps the change with the pin deleted.
		for why, rt := range map[string]Runtime{"a stop that fails": {Running: running.Running, StopFails: true}, "no container runtime": {None: true}} {
			u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
			u.s.Runtime(rt)
			ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow))
			if _, on := u.homeOf("dev").Enabled[RemoteRow]; !errors.Is(err, operations.ErrNotStopped) || ch.Unit.Outcome != operations.UnitNotStopped ||
				ch.Unit.Reason == "" || ch.Unit.Command == "" || on || u.home().Remote.IDs[id].Pin != "" {
				t.Errorf("%s: %+v, %v; want ErrNotStopped with a reason and a command, the change kept and the pin deleted", why, ch.Unit, err)
			}
		}
		u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
		u.s.Runtime(Runtime{})
		if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); err != nil || ch.Unit.Outcome != operations.UnitNotRunning {
			t.Errorf("Disable of a unit that does not run = %+v, %v; want not-running", ch.Unit, err)
		}
		// An enabled row of another profile keeps the pin and the unit.
		u = use(t, mount, Setup{Result: Passed, Rendered: opsEnabled, Remote: installed(Remote{Profiles: both, Enabled: both})})
		u.s.Runtime(running)
		pin := u.home().Remote.IDs[id].Pin
		if ch, err := u.ops.Disable(t.Context(), u.row(RemoteRow)); err != nil || ch.Unit.Outcome != operations.UnitLeft ||
			u.home().Remote.IDs[id].Pin != pin || slices.Contains(u.s.Units(), "stop "+id) {
			t.Errorf("Disable while ops enables the row = %+v, %v; want left, the pin kept and no stop", ch.Unit, err)
		}
	})

	t.Run("operations.O34 plugin remove of a remote plugin stops its unit before it deletes its files, and leaves a unit that another profile enables", func(t *testing.T) {
		remove := func(u *user) (operations.Change, error) {
			return u.ops.Remove(t.Context(), operations.RemoveRequest{Caller: u.caller(), Home: u.s.Home, Profile: "dev", ID: id})
		}
		running := Runtime{Kernel: "kernel", Running: []string{id}}
		u := use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
		u.s.Runtime(running)
		ch, err := remove(u)
		if r := u.home().Remote; err != nil || ch.Unit.Outcome != operations.UnitStopped || len(r.IDs) != 0 || r.Kernel != "" || !slices.Contains(u.s.Units(), "stop "+id) {
			t.Errorf("Remove = %+v, %v, the home %+v; want the unit stopped, and its files and the kernel's pair, of the last remote plugin, deleted", ch.Unit, err, r)
		}
		u = use(t, mount, Setup{Result: Passed, Remote: installed(Remote{Profiles: dev, Enabled: dev})})
		u.s.Runtime(Runtime{Running: running.Running, StopFails: true})
		if ch, err := remove(u); !errors.Is(err, operations.ErrNotStopped) || ch.Unit.Outcome != operations.UnitNotStopped || slices.Contains(u.homeOf("dev").Bundles, id) {
			t.Errorf("Remove with a stop that fails = %+v, %v; want ErrNotStopped with the change kept", ch.Unit, err)
		}
		u = use(t, mount, Setup{Result: Passed, Rendered: opsEnabled, Remote: installed(Remote{Profiles: both, Enabled: both})})
		u.s.Runtime(running)
		before := u.home().Remote.IDs[id]
		if ch, err := remove(u); err != nil || ch.Unit.Outcome != operations.UnitLeft || u.home().Remote.IDs[id] != before || slices.Contains(u.s.Units(), "stop "+id) {
			t.Errorf("Remove while ops enables the row = %+v, %v; want left, with the unit, the endpoint and the pin kept and no stop", ch.Unit, err)
		}
	})

	t.Run("operations.O35 plugin renew-kernel makes a new kernel pair, restarts each unit that runs and changes no pin", func(t *testing.T) {
		two := map[string]Remote{id: {Profiles: dev}, other: {Profiles: []string{"ops"}}}
		renew := func(u *user) (operations.Renewed, error) {
			return u.ops.RenewKernel(t.Context(), operations.RenewKernelRequest{Caller: u.caller(), Home: u.s.Home})
		}
		u := use(t, mount, Setup{Remote: two})
		u.s.Runtime(Runtime{Kernel: "kernel", Running: []string{id}})
		before := u.home().Remote
		r, err := renew(u)
		after := u.home().Remote
		var got []string
		for _, x := range r.Units {
			got = append(got, x.ID+" "+x.Outcome)
		}
		if want := []string{id + " restarted", other + " not-running"}; err != nil || r.Fingerprint == "" || r.Fingerprint == before.Kernel ||
			after.Kernel != r.Fingerprint || len(r.Change.Written) == 0 || !slices.Equal(got, want) || !reflect.DeepEqual(after.IDs, before.IDs) {
			t.Errorf("RenewKernel = %+v, %v, the home %+v, was %+v; want a new fingerprint, %q, and every pin as it was", r, err, after, before, want)
		}
		if slices.Contains(u.s.Units(), "start "+other) {
			t.Errorf("RenewKernel started %s, which did not run: %q", other, u.s.Units())
		}
		u = use(t, mount, Setup{Remote: two})
		u.s.Runtime(Runtime{Running: []string{id}, RestartFails: true})
		before = u.home().Remote
		r, err = renew(u)
		if !errors.Is(err, operations.ErrNotRestarted) || len(r.Units) == 0 || r.Units[0].Outcome != operations.UnitNotRestarted ||
			r.Units[0].Reason == "" || r.Units[0].Command == "" || u.home().Remote.Kernel == before.Kernel {
			t.Errorf("RenewKernel with a restart that fails = %+v, %v; want ErrNotRestarted, the unit not-restarted with a reason and a command, and the new pair kept", r, err)
		}
		for why, c := range map[string]struct {
			s    Setup
			rt   Runtime
			want error
		}{
			"no remote artifact":   {Setup{}, Runtime{}, operations.ErrRefused},
			"no container runtime": {Setup{Remote: two}, Runtime{None: true}, launch.ErrNoRuntime},
		} {
			u := use(t, mount, c.s)
			u.s.Runtime(c.rt)
			before := u.home()
			if _, err := renew(u); !errors.Is(err, c.want) || !reflect.DeepEqual(u.home(), before) {
				t.Errorf("%s: %v; want %v and nothing written", why, err, c.want)
			}
		}
		if _, err := u.ops.RenewKernel(t.Context(), operations.RenewKernelRequest{Caller: u.caller()}); !errors.Is(err, operations.ErrUsage) {
			t.Errorf("RenewKernel with no home: %v, want ErrUsage", err)
		}
	})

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

	t.Run("operations.O39 plugin inspect of remote code answers the image reference by digest", func(t *testing.T) {
		u := use(t, mount, Setup{Plugin: Plugin{Summary: EchoRemote}})
		u.s.Runtime(Runtime{})
		spec := u.remote(true)
		in, err := u.ops.Inspect(t.Context(), operations.SpecRequest{Caller: u.caller(), Spec: spec})
		if repo := u.s.Registry + "/echo-remote"; err != nil || in.ID != id || !slices.Equal(in.Runtimes, []string{"remote"}) || !strings.HasPrefix(in.Image, repo+"@sha256:") {
			t.Errorf("inspect %s = %+v, %v; want the image %s@sha256:<digest>", spec, in, err, repo)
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
