// SPDX-License-Identifier: Apache-2.0

package testdist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/aiopsctl"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	kek "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
	"github.com/mutex-solutions/aiops-platform/test/trusted"
)

// holder is a provider of kv for the swap: it holds a number of rows and says that it is
// drained while that is zero. write, when set, is how many rows land once Drained() was
// asked twice, at admit and before the batch.
type holder struct {
	mu          sync.Mutex
	rows, write int
	asked       int
}

func (h *holder) set(rows, write int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rows, h.write, h.asked = rows, write, 0
}

func (h *holder) drained(context.Context) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked++
	empty := h.rows == 0
	if h.asked == 2 {
		h.rows += h.write
	}
	return empty, nil
}

func (h *holder) plugin(id string) kernel.Plugin {
	return kernel.Define(kernel.Plugin{ID: id, Inject: []kernel.Dep{kernel.Need(launch.DrainedKey)}, Provides: []kernel.AnyKey{kv.Key},
		Apply: func(c *kernel.Context, _ any) error {
			if err := launch.DrainedKey.Of(c).Register(c, kv.Key, h.drained); err != nil {
				return err
			}
			return kv.Key.Provide(c, struct{ kv.KV }{})
		}})
}

// manifestOf writes the manifest of an in-process test plugin, its generated half as
// plugingen writes it from the definitions that the plugin uses.
func manifestOf(t *testing.T, p kernel.Plugin, definitions ...string) []byte {
	t.Helper()
	g, err := plugin.Generate(p)
	if err != nil {
		t.Fatal(err)
	}
	var defs []plugingen.Definition
	for _, name := range definitions {
		src, err := os.ReadFile(filepath.Join("..", "..", "sdk", "def", name, "v0", "definition.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		d, err := plugingen.ParseDefinition(dist.ModulePath+"/sdk/def/"+name+"/v0", src)
		if err != nil {
			t.Fatal(err)
		}
		defs = append(defs, d)
	}
	if err := plugingen.Requires(&g, defs); err != nil {
		t.Fatal(err)
	}
	m, err := plugingen.Rewrite([]byte(strings.Replace(flipHand, "aiops-test/flip", p.ID, 1)), g)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// render runs aiopsctl profile render of the distribution on the home of p with the patch,
// and returns its exit code and what it says on stderr.
func (p *proc) render(d serve.Distribution, patch string) (int, string) {
	p.t.Helper()
	var out, errb buf
	code := aiopsctl.Run(p.t.Context(), []string{"profile", "render", "--profile", "smoke", "--home", p.home, "--patch", patch, "--server"},
		aiopsctl.Process{In: strings.NewReader(""), Out: &out, Err: &errb, Environ: []string{"AIOPS_HOME=" + p.home}, Dir: "/", Files: os.DirFS("/")},
		aiopsctl.Distribution{Registry: d.Registry, Signed: d.Signed, Release: d.Release, Limits: boot.DefaultLimits(), Shipped: d.Shipped})
	return code, errb.String()
}

// extra is a plugin that a case adds to the test distribution, with the definitions that its
// manifest names and what its attestation says of them.
type extra struct {
	plugin kernel.Plugin
	defs   []string
	ran    string
}

// distributionWith is the test distribution with the plugins of a case.
func distributionWith(t *testing.T, extras ...extra) serve.Distribution {
	t.Helper()
	d, err := Distribution()
	if err != nil {
		t.Fatal(err)
	}
	keys, mods := d.Registry.Keys, Modules()
	for _, e := range extras {
		man := manifestOf(t, e.plugin, e.defs...)
		mods = append(mods, dist.Module{Plugin: e.plugin, Manifest: man})
		if d.Signed, err = trusted.With(d.Signed, dist.ModulePath+"/test/dist", man, e.ran); err != nil {
			t.Fatal(err)
		}
	}
	if d.Registry, err = dist.Table(dist.Remote(), mods...); err != nil {
		t.Fatal(err)
	}
	d.Registry.Keys = keys
	return d
}

// swapDistribution is the test distribution with two providers of kv, aiops-test/swap-one
// and aiops-test/swap-two, and a consumer, aiops-test/swap-user.
func swapDistribution(t *testing.T, one, two *holder) serve.Distribution {
	t.Helper()
	users := kernel.Define(kernel.Plugin{ID: "aiops-test/swap-user", Inject: []kernel.Dep{kernel.Need(kv.Key)},
		Apply: func(c *kernel.Context, _ any) error { _ = kv.Key.Of(c); return nil }})
	const ran = `{"kv": {"version": "0.2", "suite": 1}, "launch": {"version": "0.10"}}`
	d := distributionWith(t, extra{one.plugin("aiops-test/swap-one"), []string{"kv", "launch"}, ran},
		extra{two.plugin("aiops-test/swap-two"), []string{"kv", "launch"}, ran}, extra{users, []string{"kv"}, `{"kv": {"version": "0.2"}}`})
	for _, id := range []string{"aiops-test/swap-one", "aiops-test/swap-two"} {
		d.Signed = bind(t, d.Signed, "drained", id)
	}
	return d
}

var slots = make(chan struct{}, 6)

// beside runs t beside other cases, in this process: for a case whose kernels are all in processes
// that it starts. Its home and its database are its own. What bounds how many run at once is the
// connections of the one database server.
func beside(t *testing.T) {
	t.Helper()
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

// apart is beside for a case with a kernel in the process of the test, which gets one of its own, and
// is false in there, where the case goes on.
func apart(t *testing.T) bool {
	t.Helper()
	if harness.OwnProcess() {
		return false
	}
	beside(t)
	harness.RunAlone(t)
	return true
}

// besideOthers is apart for a case that needs the PostgreSQL test store.
func besideOthers(t *testing.T) bool {
	t.Helper()
	if os.Getenv("AIOPS_TEST_DSN") == "" {
		t.Skip("requires the PostgreSQL test store")
	}
	return apart(t)
}

// The swap of a provider of kv in a running process, through the launcher, the loader and
// reload (ADR-064 decisions 30 and 31): refused at admit while the old provider holds
// rows, restored when a row lands between the check and the quiesce, also where no row
// takes the key over, and admitted once the provider is drained.
func TestDurableSwapInARunningProcess(t *testing.T) {
	if besideOthers(t) {
		return
	}
	one, two := &holder{}, &holder{}
	d := swapDistribution(t, one, two)
	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(provider, more string) {
		body := fmt.Sprintf("- insert:\n    - {id: swapped, plugin: %s, roles: [api]%s}\n    - {id: swap-user, plugin: aiops-test/swap-user, roles: [api]}\n", provider, more)
		if err := os.WriteFile(live, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("aiops-test/swap-one", "")
	p := startDist(t, d, nil, "smoke", live)
	p.ready()
	runs := func(s teststate.State, plugin string) bool {
		active := func(id, plugin string) bool {
			return slices.ContainsFunc(s.Rows, func(r teststate.Row) bool { return r.ID == id && r.Plugin == plugin && r.State == "ACTIVE" })
		}
		return s.Ready && active("swapped", plugin) && active("swap-user", "aiops-test/swap-user")
	}
	waitState(t, p, func(s teststate.State) bool { return runs(s, "aiops-test/swap-one") })
	for i, step := range []struct {
		name          string
		rows, lands   int
		plugin, more  string
		status, stage string
		says          string
		runs          string
	}{
		{"rows are held", 1, 0, "aiops-test/swap-two", "", "rejected", "admit", "--accept-loss kv, which is audited", "aiops-test/swap-one"},
		{"rows are held by a provider without successor", 1, 0, "aiops-test/swap-one", ", enabled: false", "rejected", "admit", "--accept-loss kv, which is audited", "aiops-test/swap-one"},
		{"a row lands before the quiesce", 0, 1, "aiops-test/swap-two", "", "rolled back", "publish", `Drained() of "kv" is false after the quiesce`, "aiops-test/swap-one"},
		{"a row lands and no row takes the key over", 0, 1, "aiops-test/swap-one", ", enabled: false", "rolled back", "publish", `Drained() of "kv" is false after the quiesce`, "aiops-test/swap-one"},
		{"drained", 0, 0, "aiops-test/swap-two", "", "passed", "publish", "", "aiops-test/swap-two"},
	} {
		one.set(step.rows, step.lands)
		write(step.plugin, step.more)
		control := filepath.Join(p.home, "run", "submit.json")
		if err := os.WriteFile(control+".tmp", []byte(fmt.Sprint(i+1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(control+".tmp", control); err != nil {
			t.Fatal(err)
		}
		s := waitState(t, p, func(s teststate.State) bool {
			return s.Reload != nil && s.Reload.ID == uint64(i+1) && s.Reload.Status != "queued" && s.Reload.Status != "running"
		})
		if s.Reload.Status != step.status || s.Reload.Stage != step.stage || !strings.Contains(s.Reload.Error, step.says) || step.says == "" && s.Reload.Error != "" {
			t.Fatalf("%s: %+v (rollback %+v)", step.name, s.Reload, s.Reload.Rollback)
		}
		waitState(t, p, func(s teststate.State) bool { return runs(s, step.runs) })
	}
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}

// No swap takes a site away from kek-local-file: a data key that it wrapped, also before it
// restarted in place, is lost without its key, so Drained() is false for good (ADR-064
// decisions 14, 29 and 43). The user keeps the key that it had wrapped at its first start.
func TestNoSwapTakesTheLocalKeyAway(t *testing.T) {
	if apart(t) {
		return
	}
	ctx, wrapped := tenantsfake.As(t.Context(), "acme"), []byte(nil)
	user := kernel.Define(kernel.Plugin{ID: "aiops-test/kek-user", Inject: []kernel.Dep{kernel.Need(kek.Key)},
		Apply: func(c *kernel.Context, _ any) (err error) {
			if wrapped != nil {
				_, err = kek.Key.Of(c).KeyID(wrapped)
				return err
			}
			wrapped, err = kek.Key.Of(c).Wrap(ctx, []byte("the data key of a tenant"))
			return err
		}})
	two := kernel.Define(kernel.Plugin{ID: "aiops-test/kek-two", Inject: []kernel.Dep{kernel.Need(launch.DrainedKey)}, Provides: []kernel.AnyKey{kek.Key},
		Apply: func(c *kernel.Context, _ any) error {
			return errors.Join(launch.DrainedKey.Of(c).Register(c, kek.Key, func(context.Context) (bool, error) { return true, nil }),
				kek.Key.Provide(c, struct{ kek.KEK }{}))
		}})
	d := distributionWith(t, extra{user, []string{"kek"}, `{"kek": {"version": "0.1"}}`},
		extra{two, []string{"kek", "launch"}, `{"kek": {"version": "0.1", "suite": 1}, "launch": {"version": "0.10"}}`})
	d.Signed = bind(t, bind(t, d.Signed, "kek", user.ID), "drained", two.ID)
	const provider = "\n    kek:\n      - "
	d.Signed = bytes.Replace(d.Signed, []byte(provider+"aiops/kek-local-file\n"), []byte(provider+two.ID+"\n      - aiops/kek-local-file\n"), 1)

	live := filepath.Join(t.TempDir(), "live.yml")
	write := func(provider, config string) {
		body := fmt.Sprintf("- insert:\n    - {id: key, plugin: %s, roles: [api]%s}\n    - {id: key-user, plugin: %s, roles: [api]}\n", provider, config, user.ID)
		if err := os.WriteFile(live, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := func(b string) string { return ", config: {key: " + strings.Repeat(b, 32) + "}" }
	write("aiops/kek-local-file", key("a"))
	p := startDist(t, d, nil, "smoke", live)
	p.ready()
	runs := func(s teststate.State) bool {
		return s.Ready && slices.ContainsFunc(s.Rows, func(r teststate.Row) bool {
			return r.ID == "key" && r.Plugin == "aiops/kek-local-file" && r.State == "ACTIVE"
		})
	}
	waitState(t, p, runs)
	for i, step := range []struct{ name, plugin, config, status, stage, says string }{
		{"restarted in place", "aiops/kek-local-file", key("b"), "passed", "publish", ""},
		{"swapped", two.ID, "", "rejected", "admit", `Drained() of "kek"`},
		{"left without a successor", "aiops/kek-local-file", key("b") + ", enabled: false", "rejected", "", ""},
	} {
		write(step.plugin, step.config)
		control := filepath.Join(p.home, "run", "submit.json")
		if err := errors.Join(os.WriteFile(control+".tmp", []byte(fmt.Sprint(i+1)), 0o600), os.Rename(control+".tmp", control)); err != nil {
			t.Fatal(err)
		}
		s := waitState(t, p, func(s teststate.State) bool {
			return s.Reload != nil && s.Reload.ID == uint64(i+1) && s.Reload.Status != "queued" && s.Reload.Status != "running"
		})
		if s.Reload.Status != step.status || step.stage != "" && s.Reload.Stage != step.stage || !strings.Contains(s.Reload.Error, step.says) {
			t.Fatalf("%s: %+v (rollback %+v)", step.name, s.Reload, s.Reload.Rollback)
		}
		waitState(t, p, runs)
	}
	if wrapped == nil {
		t.Error("the user wrapped no key")
	}
	if code := p.stop(); code != boot.ExitOK {
		t.Fatalf("exit %d; stderr:\n%s", code, p.errb.String())
	}
}

// aiopsctl profile render asks the plugin manager of the running process for the Drained() of the
// provider that its candidate takes away: a render of the swap is refused while entries are held and
// passes once they are gone, and a render of what runs names no swap (ADR-064 decision 30). A
// stopped process is the case of TestKVSwapOfAStoppedSiteOnDSN.
func TestRenderAsksTheRunningProcess(t *testing.T) {
	if besideOthers(t) {
		return
	}
	s := newSwapSite(t, kvRows(oldKV, ""))
	s.runs("kv aiops/kv-postgres", "plugin-manager aiops/plugin-manager")
	const swap = "durable swap of kv: kv (aiops/kv-postgres) -> kv (aiops-test/kv-test); Drained() is "
	hold := func(held bool) {
		t.Helper()
		if err := smokeboot.HoldKVEntry(t.Context(), s.db, held); err != nil {
			t.Fatal(err)
		}
	}
	hold(true)
	s.renders("entries are held", kvRows(nextKV, ""), 1, "error: "+swap+"false in the running process")
	hold(false)
	s.renders("drained", kvRows(nextKV, ""), 0, "warning: "+swap+"true in the running process")
	if code, says := s.render(s.d, s.live); code != 0 || strings.Contains(says, "Drained()") {
		t.Errorf("a render of what runs exits with %d and says:\n%s", code, says)
	}
}
