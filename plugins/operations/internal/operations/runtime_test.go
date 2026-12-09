// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// plugin verify and plugin smoke of remote code (ADR-061 decisions 54, 55, 71 and 74 to
// 85; ADR-020 decisions 34, 38 and 45; G3-D14, G3-D28, G3-D38): what each asks of Unit,
// Suite and Boot and in which order, on a throwaway home made with the code of install;
// what each step reports; and what each leaves.

// runBox is unitBox that also answers Suite and Boot as a container runtime with a
// runner container and a kernel container would, and records every call of Unit, Suite,
// Image and Boot in order, with what a call reads of its home.
type runBox struct {
	*unitBox
	held     bool               // the runtime holds the image of the unit before a pull
	suite    launch.SuiteReport // what Suite answers
	suiteErr error
	rows     []launch.RowWait // what Boot state reads
	bootErr  error
	log      []string // "Unit <action>", "Suite", "Image", "Boot <action>", in order
	q        []launch.SuiteRequest
	stops    []bool            // RemoveImage of each stop
	homes    map[string]string // a file of the home read at each call, by path
}

func newRunBox() *runBox {
	b := &runBox{unitBox: newUnitBox(), homes: map[string]string{}}
	b.suite = launch.SuiteReport{Definitions: []launch.SuiteResult{{Name: "echoers", Revision: 1, Halves: []string{"obligations"}}}}
	b.rows = []launch.RowWait{{ID: "clock", State: kernel.Active}, {ID: "echo-remote:echo", State: kernel.Active}}
	return b
}

func (b *runBox) Unit(ctx context.Context, q launch.UnitRequest) (launch.UnitReport, error) {
	b.log = append(b.log, "Unit "+q.Action)
	for _, f := range []string{"remote/units/" + q.ID + "/compose.yaml", "profiles/smoke/profile.yaml", "bundles/smoke-providers/bundle.yaml"} {
		if bs, err := os.ReadFile(filepath.Join(q.Home, filepath.FromSlash(f))); err == nil {
			b.homes[f] = string(bs)
		}
	}
	if q.Action == "stop" {
		b.stops = append(b.stops, q.RemoveImage)
	}
	r, err := b.unitBox.Unit(ctx, q)
	if q.Action == "pull" && err == nil {
		r.Held = b.held
	}
	return r, err
}

func (b *runBox) Image(ctx context.Context, q launch.ImageRequest) (launch.ImageLayout, error) {
	b.log = append(b.log, "Image")
	return b.unitBox.Image(ctx, q)
}

func (b *runBox) Suite(ctx context.Context, q launch.SuiteRequest) (launch.SuiteReport, error) {
	if q.Image == "" { // plugin check, or the pack of smoke
		return b.unitBox.Suite(ctx, q)
	}
	b.log, b.q = append(b.log, "Suite"), append(b.q, q)
	if bs, err := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml")); err == nil {
		b.homes["plugin.yaml"] = string(bs)
	}
	return b.suite, b.suiteErr
}

// verifySite is a home whose trust.yaml lists the author of p for acme/* and the runtime
// remote, and whose image.yaml names the kernel image by digest, on a library of b; and
// the spec of remotePlugin that p signed and pushed.
func verifySite(t *testing.T, b *runBox) (Library, *publisher, string, string) {
	t.Helper()
	l := Library{Box: b, LockWait: time.Second}
	p := newPublisher(t, l, "remote")
	home := filepath.Join(t.TempDir(), "home")
	p.trusts(t, home)
	if err := os.WriteFile(filepath.Join(home, "image.yaml"), []byte("image: registry.test/site/aiops@sha256:"+strings.Repeat("cd", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, _ := p.publish(t, remotePlugin, true)
	b.log, b.homes = nil, map[string]string{}
	return l, p, home, spec
}

// verifyOf runs plugin verify of spec on home and returns the steps, each "<name>
// <outcome>: <reason>".
func verifyOf(t *testing.T, l Library, home, spec string) (def.Verified, []string, error) {
	t.Helper()
	v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: spec, Home: home})
	var steps []string
	for _, s := range v.Steps {
		steps = append(steps, s.Name+" "+s.Outcome+": "+s.Reason)
	}
	return v, steps, err
}

// remoteFails marks the cases of this file that fail until Verify and Smoke of remote code
// are built.
var remoteFails = expectfail.Set{
	"verify: the steps pass on a throwaway home": "lane V3: Verify of remote code is not built",
	"verify: what is refused before any step":    "lane V3: Verify of remote code is not built",
	"verify: the steps that do not run":          "lane V3: Verify of remote code is not built",
	"verify: the steps that fail":                "lane V3: Verify of remote code is not built",
}

// Verify of remote code: the signature and the attestation, then the step image, which
// fetches the layer that pins the image and has Unit pull it by the pinned digest, and
// the step suites, which reads the unit name first, reads image.yaml of the home, starts
// the unit of a throwaway home that the code of install made, runs the suites through
// Suite in a runner container of that image against the unit, holds what ran to the
// attestation, and stops the unit with its image where the runtime did not hold it
// before. The site's home gains nothing.
func TestVerifyOfRemoteCode(t *testing.T) {
	remoteFails.Run(t, "verify: the steps pass on a throwaway home", func(tb testing.TB) {
		for _, held := range []bool{false, true} {
			b := newRunBox()
			b.held = held
			l, p, home, spec := verifySite(t, b)
			before := tree(t, Home{Dir: home})
			v, steps, err := verifyOf(t, l, home, spec)
			if err != nil || !v.Passed || len(steps) != 4 || !strings.HasPrefix(steps[2], "image pass: ") || !strings.HasPrefix(steps[3], "suites pass: ") {
				tb.Fatalf("Verify = %q, passed %t, %v; want the four steps passed", steps, v.Passed, err)
			}
			if want := []string{"Unit state", "Unit pull", "Unit start", "Suite", "Unit stop"}; !slices.Equal(b.log, want) || !slices.Equal(b.stops, []bool{!held}) {
				tb.Errorf("the calls %q, the stops removing the image %v; want %q and the image removed where it was not held", b.log, b.stops, want)
			}
			q, image := b.q[0], p.reg.Host+"/echo-remote@"
			if q.Runtime != "remote" || !strings.HasPrefix(q.Image, image) || q.RunnerImage != "registry.test/site/aiops@sha256:"+strings.Repeat("cd", 32) ||
				q.ID != "acme/echo-remote" || q.Home == home || q.Definitions["echoers"] != "0.2" || !slices.Equal(q.Halves, []string{"obligations"}) {
				tb.Errorf("the request of Suite: %+v", q)
			}
			if !strings.Contains(b.homes["remote/units/acme/echo-remote/compose.yaml"], "image: "+q.Image) || b.homes["plugin.yaml"] != remoteFiles("acme/echo-remote", nil)["plugin.yaml"] {
				tb.Errorf("the throwaway home held %q", b.homes)
			}
			if _, err := os.Stat(q.Home); err == nil {
				tb.Errorf("the throwaway home %s is left", q.Home)
			}
			if !equal(tree(t, Home{Dir: home}), before) {
				tb.Errorf("Verify wrote into the home")
			}
		}
	})
	remoteFails.Run(t, "verify: what is refused before any step", func(tb testing.TB) {
		b := newRunBox()
		l, p, home, _ := verifySite(t, b)
		_, out := p.publish(t, remotePlugin, true)
		unsigned, _ := p.publish(t, remotePlugin, false)
		// An aiops/ artifact signed by the release key of the binary (ADR-020 decision 38).
		b.releaseKey, _ = os.ReadFile(p.key + ".pub")
		reserved, _ := p.publish(t, remoteFiles("aiops/echo-remote", nil), true)
		b.log = nil
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: out, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "plugin push") || len(v.Steps) != 0 {
			tb.Errorf("Verify of a layout of remote code = %+v, %v; want a refusal naming plugin push and no step", v, err)
		}
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: unsigned, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "check 5") || len(v.Steps) != 0 {
			tb.Errorf("Verify of unsigned remote code = %+v, %v; want check 5 and no step", v, err)
		}
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: reserved, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "check 5") || len(v.Steps) != 0 {
			tb.Errorf("Verify of an aiops/ remote artifact signed by the release key = %+v, %v; want check 5 and no step", v, err)
		}
		if len(b.log) != 0 {
			tb.Errorf("a refusal before the steps reached the runtime: %q", b.log)
		}
	})
	remoteFails.Run(t, "verify: the steps that do not run", func(tb testing.TB) {
		for name, c := range map[string]struct {
			edit  func(b *runBox, home string)
			steps []string
			calls []string
		}{
			"no container runtime": {func(b *runBox, _ string) { b.none = true },
				[]string{"image not-run: no container runtime: docker: ", "suites not-run: no container runtime: docker: "}, []string{"Unit state"}},
			"the unit name held": {func(b *runBox, _ string) { b.running = true },
				[]string{"image not-run: the container runtime holds the container ", "suites not-run: the container runtime holds the container "}, []string{"Unit state"}},
			"no image.yaml": {func(_ *runBox, home string) { _ = os.Remove(filepath.Join(home, "image.yaml")) },
				[]string{"image pass: ", "suites not-run: no kernel image: " + "HOME/image.yaml: open "}, []string{"Unit state", "Unit pull", "Unit stop"}},
			"an empty image.yaml": {func(_ *runBox, home string) {
				_ = os.WriteFile(filepath.Join(home, "image.yaml"), []byte("image: \"\"\n"), 0o600)
			},
				[]string{"image pass: ", "suites not-run: no kernel image: HOME/image.yaml: the field image is empty"}, []string{"Unit state", "Unit pull", "Unit stop"}},
			"rootful Podman": {func(b *runBox, _ string) {
				b.fails = map[string]error{"start": fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)}
			}, []string{"image pass: ", "suites not-run: no container runtime: podman: rootful Podman runs no unit of remote code"}, []string{"Unit state", "Unit pull", "Unit start", "Unit stop"}},
			"no kernel image held": {func(b *runBox, _ string) {
				b.suiteErr = fmt.Errorf("%w: registry.test/site/aiops: not held", launch.ErrNoImage)
			},
				[]string{"image pass: ", "suites not-run: no kernel image: registry.test/site/aiops: not held"}, []string{"Unit state", "Unit pull", "Unit start", "Suite", "Unit stop"}},
			"no suite run": {func(b *runBox, _ string) { b.suiteErr = fmt.Errorf("%w: exit 125: denied", launch.ErrNoRun) },
				[]string{"image pass: ", "suites not-run: no suite run: exit 125: denied"}, []string{"Unit state", "Unit pull", "Unit start", "Suite", "Unit stop"}},
		} {
			b := newRunBox()
			l, _, home, spec := verifySite(t, b)
			c.edit(b, home)
			v, steps, err := verifyOf(t, l, home, spec)
			if err != nil || v.Passed || len(steps) != 4 || !slices.Equal(b.log, c.calls) {
				tb.Errorf("%s: Verify = %q, passed %t, %v, calls %q; want not passed and the calls %q", name, steps, v.Passed, err, b.log, c.calls)
				continue
			}
			for i, w := range c.steps {
				if w = strings.ReplaceAll(w, "HOME", home); !strings.HasPrefix(steps[2+i], w) {
					tb.Errorf("%s: step %q; want %q", name, steps[2+i], w)
				}
			}
		}
	})
	remoteFails.Run(t, "verify: the steps that fail", func(tb testing.TB) {
		b := newRunBox()
		l, _, home, spec := verifySite(t, b)
		b.fails = map[string]error{"pull": errors.New("manifest unknown")}
		_, steps, _ := verifyOf(t, l, home, spec)
		if len(steps) != 4 || !regexp.MustCompile(`^image fail: the pull of \S+@(sha256:\w+) by the pinned digest (sha256:\w+): manifest unknown$`).MatchString(steps[2]) ||
			steps[3] != "suites not-run: the step image did not pass" || slices.Contains(b.log, "Unit start") {
			tb.Errorf("a pull that fails: %q, calls %q", steps, b.log)
		}
		b.fails, b.log = nil, nil
		b.suite.Definitions[0].Failed = []string{"echoers/reply"}
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || steps[3] != "suites fail: echoers/reply: the obligation failed" {
			tb.Errorf("a failed obligation: %q", steps)
		}
		b.suite.Definitions[0].Failed, b.suite.Definitions[0].Revision = nil, 2
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: the suites ran echoers 0.2 at revision 2, obligations in [remote] against ") ||
			!strings.HasSuffix(steps[3], ", and the attestation names echoers 0.2 at revision 1, obligations in [remote]") {
			tb.Errorf("suites that ran other than the attestation names: %q", steps)
		}
		b.suite.Definitions[0].Revision = 1
		b.suiteErr = fmt.Errorf("the run passed its bound of 10m0s, and its runner container was stopped and removed: %w", context.DeadlineExceeded)
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: the run passed its bound of 10m0s") {
			tb.Errorf("a run past its bound: %q", steps)
		}
		b.suiteErr = nil
		b.refusal = &launch.UnitRefusal{Point: launch.PointUser, Object: "remote-plugin-acme--echo-remote", Found: []string{"0:0"}, Stopped: true}
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: ") || !strings.Contains(steps[3], "the instance that this run started was stopped") {
			tb.Errorf("a refusal of the unit: %q", steps)
		}
	})
}
