// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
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
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/ocitest"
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
	preErr   error            // what Suite with Preflight answers
	rows     []launch.RowWait // what Boot state reads
	bootErr  error
	log      []string // "Unit <action>", "Suite", "Image", "Boot <action>", in order
	q        []launch.SuiteRequest
	stops    []bool            // RemoveImage of each stop
	homes    map[string]string // a file of the home read at each call, by path
}

func newRunBox() *runBox {
	b := &runBox{unitBox: newUnitBox(), homes: map[string]string{}}
	b.packBox.sum.Manifest = []byte(`{"uses":[],"registers":[{"key":"echoers","major":0}]}`)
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
	if q.Preflight {
		b.log = append(b.log, "Suite preflight")
		return launch.SuiteReport{}, b.preErr
	}
	b.log, b.q = append(b.log, "Suite"), append(b.q, q)
	if bs, err := os.ReadFile(filepath.Join(q.Dir, "plugin.yaml")); err == nil {
		b.homes["plugin.yaml"] = string(bs)
	}
	if bs, err := os.ReadFile(filepath.Join(q.Fixtures, "echoers", "a.json")); err == nil {
		b.homes["fixture"] = string(bs)
	}
	return b.suite, b.suiteErr
}

// Release is the release of remoteBox, whose module table holds aiops/example-dispatch,
// the provider of echoers, and aiops/clock.
func (b *runBox) Release(ctx context.Context, against string) (launch.Release, error) {
	r, err := b.unitBox.Release(ctx, against)
	r.Manifest = append(r.Manifest, "plugins:\n  aiops/example-dispatch:\n    manifest: |\n      id: aiops/example-dispatch\n      provides:\n        - {key: echoers, major: 0}\n"+
		"  aiops/clock:\n    manifest: |\n      id: aiops/clock\n      provides:\n        - {key: clock, major: 0}\n"...)
	return r, err
}

func (b *runBox) Boot(_ context.Context, q launch.BootRequest) (launch.BootState, error) {
	b.log = append(b.log, "Boot "+q.Action)
	if q.Action == "start" {
		b.homes["boot"] = q.Image + " " + q.Profile + q.DSN + q.S3 + q.Network
		return launch.BootState{Container: "aiops-kernel"}, b.bootErr
	}
	return launch.BootState{Container: "aiops-kernel", Rows: b.rows}, nil
}

// verifySite is a home whose trust.yaml lists the author of p for acme/* and the runtime
// remote, and whose image.yaml names the kernel image by digest, on a library of b; and
// the spec of remotePlugin that p signed and pushed.
func verifySite(t testing.TB, b *runBox) (Library, *publisher, string, string) {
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
func verifyOf(t testing.TB, l Library, home, spec string) (def.Verified, []string, error) {
	t.Helper()
	v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: spec, Home: home})
	var steps []string
	for _, s := range v.Steps {
		steps = append(steps, s.Name+" "+s.Outcome+": "+s.Reason)
	}
	return v, steps, err
}

// Verify of remote code: the signature and the attestation, then the step image, which
// fetches the layer that pins the image and has Unit pull it by the pinned digest, and
// the step suites, which reads the unit name first, reads image.yaml of the home, makes
// the checks of the runner through Suite with Preflight, starts
// the unit of a throwaway home that the code of install made, runs the suites through
// Suite in a runner container of that image against the unit, holds what ran to the
// attestation, and stops the unit with its image where the runtime did not hold it
// before. The site's home gains nothing.
func TestVerifyOfRemoteCode(t *testing.T) {
	t.Parallel()
	t.Run("verify: the steps pass on a throwaway home", func(t *testing.T) {
		for _, held := range []bool{false, true} {
			b := newRunBox()
			b.held = held
			l, p, home, spec := verifySite(t, b)
			before := tree(t, Home{Dir: home})
			v, steps, err := verifyOf(t, l, home, spec)
			if err != nil || !v.Passed || len(steps) != 4 || !strings.HasPrefix(steps[2], "image pass: ") || !strings.HasPrefix(steps[3], "suites pass: ") {
				t.Fatalf("Verify = %q, passed %t, %v; want the four steps passed", steps, v.Passed, err)
			}
			if want := []string{"Unit state", "Unit pull", "Suite preflight", "Unit start", "Suite", "Unit stop"}; !slices.Equal(b.log, want) || !slices.Equal(b.stops, []bool{!held}) {
				t.Errorf("the calls %q, the stops removing the image %v; want %q and the image removed where it was not held", b.log, b.stops, want)
			}
			q, image := b.q[0], p.reg.Host+"/echo-remote@"
			if q.Runtime != "remote" || !strings.HasPrefix(q.Image, image) || q.RunnerImage != "registry.test/site/aiops@sha256:"+strings.Repeat("cd", 32) ||
				q.ID != "acme/echo-remote" || q.Home == home || q.Definitions["echoers"] != "0.2" || !slices.Equal(q.Halves, []string{"obligations"}) {
				t.Errorf("the request of Suite: %+v", q)
			}
			if !strings.Contains(b.homes["remote/units/acme/echo-remote/compose.yaml"], "image: "+q.Image) || b.homes["plugin.yaml"] != remoteFiles("acme/echo-remote", nil)["plugin.yaml"] {
				t.Errorf("the throwaway home held %q", b.homes)
			}
			if _, err := os.Stat(q.Home); err == nil {
				t.Errorf("the throwaway home %s is left", q.Home)
			}
			if !equal(tree(t, Home{Dir: home}), before) {
				t.Errorf("Verify wrote into the home")
			}
		}
	})
	t.Run("verify: what is refused before any step", func(t *testing.T) {
		b := newRunBox()
		l, p, home, _ := verifySite(t, b)
		_, out := p.publish(t, remotePlugin, true)
		unsigned, _ := p.publish(t, remotePlugin, false)
		// An aiops/ artifact signed by a key that is not the release key of the binary.
		reserved, _ := p.publish(t, remoteFiles("aiops/echo-remote", nil), true)
		b.log = nil
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: out, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "plugin push") || len(v.Steps) != 0 {
			t.Errorf("Verify of a layout of remote code = %+v, %v; want a refusal naming plugin push and no step", v, err)
		}
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: unsigned, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "check 5") || len(v.Steps) != 0 {
			t.Errorf("Verify of unsigned remote code = %+v, %v; want check 5 and no step", v, err)
		}
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: reserved, Home: home}); !errors.Is(err, def.ErrRefused) ||
			!strings.Contains(err.Error(), "check 5") || len(v.Steps) != 0 {
			t.Errorf("Verify of an aiops/ remote artifact that the release key did not sign = %+v, %v; want check 5 and no step", v, err)
		}
		if len(b.log) != 0 {
			t.Errorf("a refusal before the steps reached the runtime: %q", b.log)
		}
		b.releaseKey, _ = os.ReadFile(p.key + ".pub") // now it is (ADR-067 decision 20)
		if v, err := l.Verify(t.Context(), def.SpecRequest{Caller: caller(), Spec: reserved, Home: home}); err != nil || !v.Passed || v.Signer != p.id(t) {
			t.Errorf("Verify of an aiops/ remote artifact signed by the release key = %+v, %v; want it passed", v, err)
		}
	})
	t.Run("verify: the steps that do not run", func(t *testing.T) {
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
				// Unit state reports the runtime rootful, and pull refuses it by name
				// (ADR-047 decision 68, its note of 2026-12-10; §4 (at) 7).
				b.engine, b.rootful = "Podman Engine", true
				b.fails = map[string]error{"pull": fmt.Errorf("%w: podman: rootful Podman runs no unit of remote code", launch.ErrNoRuntime)}
			}, []string{"image not-run: no container runtime: podman: rootful Podman runs no unit of remote code", "suites not-run: no container runtime: podman: rootful Podman runs no unit of remote code"}, []string{"Unit state", "Unit pull"}},
			"runtime unavailable at start": {func(b *runBox, _ string) {
				b.fails = map[string]error{"start": fmt.Errorf("%w: the runtime stopped", launch.ErrNoRuntime)}
			}, []string{"image pass: ", "suites not-run: no container runtime: the runtime stopped"}, []string{"Unit state", "Unit pull", "Suite preflight", "Unit start", "Unit stop"}},
			"no kernel image held": {func(b *runBox, _ string) {
				b.suiteErr = fmt.Errorf("%w: registry.test/site/aiops: not held", launch.ErrNoImage)
			},
				[]string{"image pass: ", "suites not-run: no kernel image: registry.test/site/aiops: not held"}, []string{"Unit state", "Unit pull", "Suite preflight", "Unit start", "Suite", "Unit stop"}},
			"no suite run": {func(b *runBox, _ string) { b.suiteErr = fmt.Errorf("%w: exit 125: denied", launch.ErrNoRun) },
				[]string{"image pass: ", "suites not-run: no suite run: exit 125: denied"}, []string{"Unit state", "Unit pull", "Suite preflight", "Unit start", "Suite", "Unit stop"}},
		} {
			b := newRunBox()
			l, _, home, spec := verifySite(t, b)
			c.edit(b, home)
			v, steps, err := verifyOf(t, l, home, spec)
			if err != nil || v.Passed || len(steps) != 4 || !slices.Equal(b.log, c.calls) {
				t.Errorf("%s: Verify = %q, passed %t, %v, calls %q; want not passed and the calls %q", name, steps, v.Passed, err, b.log, c.calls)
				continue
			}
			for i, w := range c.steps {
				if w = strings.ReplaceAll(w, "HOME", home); !strings.HasPrefix(steps[2+i], w) {
					t.Errorf("%s: step %q; want %q", name, steps[2+i], w)
				}
			}
		}
	})
	t.Run("verify: the steps that fail", func(t *testing.T) {
		b := newRunBox()
		l, _, home, spec := verifySite(t, b)
		b.fails = map[string]error{"pull": errors.New("manifest unknown")}
		_, steps, _ := verifyOf(t, l, home, spec)
		if len(steps) != 4 || !regexp.MustCompile(`^image fail: the pull of \S+@(sha256:\w+) by the pinned digest (sha256:\w+): manifest unknown$`).MatchString(steps[2]) ||
			steps[3] != "suites not-run: the step image did not pass" || slices.Contains(b.log, "Unit start") {
			t.Errorf("a pull that fails: %q, calls %q", steps, b.log)
		}
		b.fails, b.log = nil, nil
		b.suite.Definitions[0].Failed = []string{"echoers/reply"}
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || steps[3] != "suites fail: echoers/reply: the obligation failed" {
			t.Errorf("a failed obligation: %q", steps)
		}
		b.suite.Definitions[0].Failed, b.suite.Definitions[0].Revision = nil, 2
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: the suites ran echoers 0.2 at revision 2, obligations in [remote] against ") ||
			!strings.HasSuffix(steps[3], ", and the attestation names echoers 0.2 at revision 1, obligations in [remote]") {
			t.Errorf("suites that ran other than the attestation names: %q", steps)
		}
		b.suite.Definitions[0].Revision = 1
		b.suiteErr = fmt.Errorf("the run passed its bound of 10m0s, and its runner container was stopped and removed: %w", context.DeadlineExceeded)
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: the run passed its bound of 10m0s") {
			t.Errorf("a run past its bound: %q", steps)
		}
		b.suiteErr = nil
		b.refusal = &launch.UnitRefusal{Point: launch.PointUser, Object: "remote-plugin-acme--echo-remote", Found: []string{"0:0"}, Stopped: true}
		if _, steps, _ := verifyOf(t, l, home, spec); len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: ") || !strings.Contains(steps[3], "the instance that this run started was stopped") {
			t.Errorf("a refusal of the unit: %q", steps)
		}
	})
}

// The checks that come before the runner container starts, a reference of image.yaml
// that is no reference of a registry by digest, a path or a tag, one that the runtime
// does not hold, and a binary that is not carried, give the step suites not-run or
// not-built before the unit starts: nothing starts (ADR-061 decision 81).
func TestVerifyOfRemoteCodeStartsNothingForARunThatCannotHappen(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err  error
		step string
	}{
		"a path":                {fmt.Errorf("%w: /srv/aiops/layout@sha256:%s: no reference of a registry by digest", launch.ErrNoImage, strings.Repeat("01", 32)), "suites not-run: no kernel image: /srv/aiops/layout@"},
		"a tag":                 {fmt.Errorf("%w: registry.test/site/aiops:0.1.0: no reference of a registry by digest", launch.ErrNoImage), "suites not-run: no kernel image: registry.test/site/aiops:0.1.0"},
		"an unheld reference":   {fmt.Errorf("%w: registry.test/site/aiops@sha256:%s: not held", launch.ErrNoImage, strings.Repeat("cd", 32)), "suites not-run: no kernel image: registry.test/site/aiops@"},
		"no binary is embedded": {fmt.Errorf("%w: this aiopsctl embeds no binary", launch.ErrNotCarried), "suites not-built: launch: "},
	} {
		b := newRunBox()
		l, _, home, spec := verifySite(t, b)
		b.preErr = c.err
		v, steps, err := verifyOf(t, l, home, spec)
		if want := []string{"Unit state", "Unit pull", "Suite preflight", "Unit stop"}; err != nil || v.Passed || len(steps) != 4 || !strings.HasPrefix(steps[3], c.step) || !slices.Equal(b.log, want) {
			t.Errorf("%s: Verify = %q, %v, calls %q; want %q and the calls %q", name, steps, err, b.log, c.step, want)
		}
	}
}

// Verify of remote code whose plugin feeds no definition that a suite runs, as one that
// uses callback keys alone: the step suites still runs the binary in a runner container
// once, for the handshake with checks 3 and 9 (step 4 with no definition), and passes
// only where that run passed, in words of what ran (ADR-061 decision 54; ADR-020
// decision 34).
func TestVerifyOfRemoteCodeThatFeedsNoSuite(t *testing.T) {
	b := newRunBox()
	b.sum.Registers = nil
	l, _, home, spec := verifySite(t, b)
	v, steps, err := verifyOf(t, l, home, spec)
	if want := []string{"Unit state", "Unit pull", "Suite preflight", "Unit start", "Suite", "Unit stop"}; err != nil || !v.Passed || !slices.Equal(b.log, want) ||
		len(b.q) != 1 || len(b.q[0].Definitions) != 0 || len(steps) != 4 || !strings.HasPrefix(steps[3], "suites pass: the handshake against ") || strings.Contains(steps[3], "obligations") {
		t.Fatalf("Verify of a plugin that feeds no suite = %q, passed %t, %v, calls %q; want the handshake run once in the runner container and passed", steps, v.Passed, err, b.log)
	}
	b.suite = launch.SuiteReport{Definitions: []launch.SuiteResult{{Failed: []string{"TestActivation"}}}}
	if v, steps, _ := verifyOf(t, l, home, spec); v.Passed || len(steps) != 4 || !strings.HasPrefix(steps[3], "suites fail: TestActivation") {
		t.Errorf("a handshake that fails: %q; want the step suites failed naming it", steps)
	}
}

// smokeOf runs plugin smoke of remote code of dir with the repository repo and returns
// the rows, the progress and the error.
func smokeOf(t *testing.T, l Library, dir, repo, against string) (launch.Built, string, error) {
	t.Helper()
	var progress bytes.Buffer
	c := caller()
	c.Progress = &progress
	r := def.BuildRequest{Caller: c, BuildRequest: launch.BuildRequest{Plugin: dir, Against: against,
		ModCache: "not/read", Builder: "not-read", DSN: "postgres://not-read"}, Repository: repo}
	b, err := l.Smoke(t.Context(), r)
	return b, progress.String(), err
}

// smokeRelease pushes a release artifact to reg, an image and the distribution manifest
// as its referrer, and returns the repository of plugin smoke beside it and the released
// image by digest.
func smokeRelease(t testing.TB, reg *ocitest.Registry) (repo, image, against string) {
	t.Helper()
	img := reg.Artifact("smoke-release", "", "application/vnd.example.image.v1", nil, ocitest.Layer{MediaType: "application/vnd.example.layer.v1", Data: []byte("server")})
	rel := reg.Artifact("smoke-release", "", def.DistributionType, &img, ocitest.Layer{MediaType: def.DistributionLayer, Data: []byte("distVersion: 1\n")})
	return reg.Host + "/smoke", reg.Host + "/smoke-release@" + img.Digest, "oci://" + reg.Host + "/smoke-release@" + rel.Digest
}

// A Python contribution declares its registry only in registers (ADR-048
// decision 46). Smoke must give its proxy the same dispatcher as a Go
// contribution that repeats the key in uses (ADR-061 decision 55).
func TestSmokeSuppliesTheRegistryOfARemoteContribution(t *testing.T) {
	t.Parallel()
	b := twoMajorBox{newRunBox()}
	b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	dir := pluginDir(t, remoteFiles("acme/echo-remote", func(m string) string {
		return strings.Replace(m, "./echo-remote", "python -m acme_echo_remote", 1) + "uses: []\nregisters: [{key: echoers, major: 0}]\n"
	}))
	b.packBox.sum.Entrypoint = "python -m acme_echo_remote"
	reg := ocitest.New(t, ocitest.Options{})
	repo, _, against := smokeRelease(t, reg)
	if _, _, err := smokeOf(t, Library{Box: b, LockWait: time.Second}, dir, repo, against); err != nil {
		t.Fatal(err)
	}
	if got := b.homes["profiles/smoke/profile.yaml"]; got != "bundles: [aiops-core, aiops-base, aiops-selfhost, smoke-providers, acme/echo-remote]\n" {
		t.Errorf("smoke profile %q, want the bundles of a server and the provider bundle before the contribution", got)
	}
	if got := b.homes["bundles/smoke-providers/bundle.yaml"]; got != "- insert:\n    - {id: example-dispatch, plugin: aiops/example-dispatch, roles: [edge, api, worker]}\n" {
		t.Errorf("smoke providers %q, want one dispatcher for the registered key", got)
	}
}

// The release has one dispatcher for each of two majors of the same key.
// Only the one at the contribution's major can make its proxy ACTIVE.
type twoMajorBox struct{ *runBox }

func (b twoMajorBox) Release(ctx context.Context, against string) (launch.Release, error) {
	r, err := b.unitBox.Release(ctx, against)
	r.Manifest = []byte(`serves:
  definitions:
    echoers:
      - version: "0.2"
        classes:
          echoers: {provider: open, consumer: open}
      - version: "1.0"
        classes:
          echoers: {provider: open, consumer: open}
plugins:
  aiops/example-dispatch:
    manifest: |
      id: aiops/example-dispatch
      provides:
        - {key: echoers, major: 0}
  aiops/next-dispatch:
    manifest: |
      id: aiops/next-dispatch
      provides:
        - {key: echoers, major: 1}
`)
	return r, err
}

func TestSmokeSelectsTheProviderAtTheRegisteredMajor(t *testing.T) {
	t.Parallel()
	b := twoMajorBox{newRunBox()}
	b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	dir := pluginDir(t, remoteFiles("acme/echo-remote", func(m string) string {
		return strings.Replace(m, `echoers: ["0.2"]`, `echoers: ["1.0"]`, 1) + "uses: [{key: echoers, major: 1, as: need}]\nregisters: [{key: echoers, major: 1}]\n"
	}))
	b.packBox.sum.Definitions = map[string][]string{"echoers": {"1.0"}}
	b.packBox.sum.Manifest = []byte(`{"uses":[{"key":"echoers","major":1,"as":"need"}],"registers":[{"key":"echoers","major":1}]}`)
	repo, _, against := smokeRelease(t, ocitest.New(t, ocitest.Options{}))
	if _, _, err := smokeOf(t, Library{Box: b, LockWait: time.Second}, dir, repo, against); err != nil {
		t.Fatal(err)
	}
	if got := b.homes["bundles/smoke-providers/bundle.yaml"]; got != "- insert:\n    - {id: next-dispatch, plugin: aiops/next-dispatch, roles: [edge, api, worker]}\n" {
		t.Errorf("smoke providers %q, want just the dispatcher of echoers at major 1", got)
	}
}

// The release has only a provider at major 1 of the key. A contribution that registers
// at major 0 matches no provider, and smoke adds none of another major (ADR-048
// decision 46; ADR-061 decisions 47 and 55).
type onlyMajor1Box struct{ *runBox }

func (b onlyMajor1Box) Release(ctx context.Context, against string) (launch.Release, error) {
	r, err := b.unitBox.Release(ctx, against)
	r.Manifest = []byte(`serves:
  definitions:
    echoers:
      - version: "0.2"
        classes:
          echoers: {provider: open, consumer: open}
plugins:
  aiops/next-dispatch:
    manifest: |
      id: aiops/next-dispatch
      provides:
        - {key: echoers, major: 1}
`)
	return r, err
}

func TestSmokeLeavesOutAProviderOnlyAtAnotherMajor(t *testing.T) {
	t.Parallel()
	b := onlyMajor1Box{newRunBox()}
	b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
	dir := pluginDir(t, remoteFiles("acme/echo-remote", func(m string) string {
		return strings.Replace(m, "./echo-remote", "python -m acme_echo_remote", 1) + "uses: []\nregisters: [{key: echoers, major: 0}]\n"
	}))
	b.packBox.sum.Entrypoint = "python -m acme_echo_remote"
	repo, _, against := smokeRelease(t, ocitest.New(t, ocitest.Options{}))
	if _, _, err := smokeOf(t, Library{Box: b, LockWait: time.Second}, dir, repo, against); err != nil {
		t.Fatal(err)
	}
	if got := b.homes["profiles/smoke/profile.yaml"]; strings.Contains(got, "smoke-providers") {
		t.Errorf("smoke profile %q, want no smoke-providers for a provider only at major 1", got)
	}
	if got, ok := b.homes["bundles/smoke-providers/bundle.yaml"]; ok {
		t.Errorf("smoke providers bundle unexpectedly written: %q", got)
	}
}

// Smoke of remote code: a usage error with no repository or one with a tag or a digest,
// with nothing pushed and no part of the toolbox called; then pack and a throwaway
// signature, the push and its line, install of the spec that the push answered into the
// test-only profile of a throwaway home with the providers of what the plugin needs, the
// state of its unit, which refuses a unit name that the host holds, and enable; start with no kernel container, Boot start of the released image, start again,
// which attaches it, Boot start again, which restarts it on its networks, the rows until
// the row of the plugin is ACTIVE, and what it made removed. --modcache and --builder are
// not read.
func TestSmokeOfRemoteCode(t *testing.T) {
	t.Parallel()
	t.Run("smoke: the usage errors", func(t *testing.T) {
		b := newRunBox()
		l := Library{Box: b, LockWait: time.Second}
		dir := pluginDir(t, remotePlugin)
		for _, repo := range []string{"", "registry.test/acme/echo:0.1.0", "registry.test/acme/echo@sha256:" + strings.Repeat("ab", 32)} {
			_, _, err := smokeOf(t, l, dir, repo, "oci://registry.test/release@sha256:"+strings.Repeat("ef", 32))
			if !errors.Is(err, def.ErrUsage) || repo == "" && err.Error() != "operations: usage: plugin smoke of remote code takes --repository <repository>: remote code runs from a registry only" {
				t.Errorf("smoke with the repository %q: %v; want a usage error", repo, err)
			}
		}
		if len(b.log) != 0 {
			t.Errorf("a usage error called the toolbox: %q", b.log)
		}
	})
	t.Run("smoke: the path in order and what it leaves", func(t *testing.T) {
		b := newRunBox()
		b.rows[1].ID = "echo-remote:echo"
		l := Library{Box: b, LockWait: time.Second}
		reg := ocitest.New(t, ocitest.Options{})
		repo, image, against := smokeRelease(t, reg)
		b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
		dir := pluginDir(t, remoteFiles("acme/echo-remote", func(m string) string { return m + "uses:\n  - {key: echoers, major: 0, as: need}\n" }))
		b.packBox.sum.Registers = nil
		b.packBox.sum.Manifest = []byte(`{"uses":[{"key":"echoers","major":0,"as":"need"}],"registers":[]}`)
		built, progress, err := smokeOf(t, l, dir, repo, against)
		m := regexp.MustCompile(`the artifact of this run stays in ` + regexp.QuoteMeta(repo) + `: oci://` + regexp.QuoteMeta(repo) + `@(sha256:\w+)\n`).FindStringSubmatch(progress)
		if !strings.Contains(progress, "test stores that this run starts, not on those of --dsn") {
			t.Errorf("smoke does not say that it reads no --dsn: %q", progress)
		}
		if err != nil || m == nil || len(built.Rows) != 2 {
			t.Fatalf("Smoke = %+v, %v, progress %q; want the rows and the line of the repository", built, err, progress)
		}
		want := []string{"Image", "Unit state", "Unit pull", "Unit state", "Unit start", "Unit state", "Boot start", "Unit state", "Unit start", "Unit state", "Boot start", "Boot state", "Boot stop", "Unit stop"}
		if !slices.Equal(b.log, want) || !slices.Equal(b.stops, []bool{true}) {
			t.Errorf("the calls %q, stops %v; want %q and the image removed", b.log, b.stops, want)
		}
		if !strings.Contains(b.homes["remote/units/acme/echo-remote/compose.yaml"], "image: "+repo+"@") || b.homes["boot"] != image+" smoke" ||
			b.homes["profiles/smoke/profile.yaml"] != "bundles: [aiops-core, aiops-base, aiops-selfhost, smoke-providers, acme/echo-remote]\n" ||
			b.homes["bundles/smoke-providers/bundle.yaml"] != "- insert:\n    - {id: example-dispatch, plugin: aiops/example-dispatch, roles: [edge, api, worker]}\n" {
			t.Errorf("the throwaway home held %q", b.homes)
		}
		if !slices.Contains(reg.Requests(), "GET /v2/smoke/manifests/"+m[1]) {
			t.Errorf("install fetched no %s, the spec that the push answered: %q", m[1], reg.Requests())
		}
	})
	// The unit name is a function of the id alone: where the service manager loads a unit
	// of it, a site's, which its start would run on the site's home, or the runtime holds
	// a container or a network of it, smoke refuses, naming it, once install has rendered
	// the throwaway home, and pulls, starts and boots nothing (G3-D38).
	t.Run("smoke: a unit name that the host holds", func(t *testing.T) {
		b := newRunBox()
		l := Library{Box: b, LockWait: time.Second}
		reg := ocitest.New(t, ocitest.Options{})
		repo, _, against := smokeRelease(t, reg)
		b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
		b.target = "systemd"
		_, _, err := smokeOf(t, l, pluginDir(t, remotePlugin), repo, against)
		if !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "a unit of the service manager") || !strings.Contains(err.Error(), "plugin smoke leaves untouched") ||
			!slices.Equal(b.log, []string{"Image", "Unit state"}) {
			t.Errorf("smoke where the service manager loads the unit name: %v, calls %q; want a refusal that names it after the state read, and nothing pulled, started or booted", err, b.log)
		}
	})
	t.Run("smoke: a refused push, a refused pull and the bound", func(t *testing.T) {
		b := newRunBox()
		l := Library{Box: b, LockWait: time.Second}
		reg := ocitest.New(t, ocitest.Options{User: "u", Password: "p"})
		dir := pluginDir(t, remotePlugin)
		if _, _, err := smokeOf(t, l, dir, reg.Host+"/smoke", "oci://"+reg.Host+"/smoke-release@sha256:"+strings.Repeat("ef", 32)); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "nothing was installed and nothing was started") ||
			slices.ContainsFunc(b.log, func(c string) bool { return strings.HasPrefix(c, "Unit") || strings.HasPrefix(c, "Boot") }) {
			t.Errorf("a refused push: %v, calls %q", err, b.log)
		}
		reg = ocitest.New(t, ocitest.Options{})
		repo, _, against := smokeRelease(t, reg)
		b.unitBox.rows = []launch.Row{{ID: "echo-remote:echo", Plugin: "acme/echo-remote", Origin: "acme/echo-remote", Enabled: true}}
		b.fails, b.log = map[string]error{"pull": errors.New("docker pull: denied")}, nil
		if _, _, err := smokeOf(t, l, dir, repo, against); err == nil || !strings.Contains(err.Error(), "denied") || slices.Contains(b.log, "Boot start") {
			t.Errorf("a refused pull: %v, calls %q", err, b.log)
		}
		b.fails, b.log, b.stops = nil, nil, nil
		b.rows = []launch.RowWait{{ID: "echo-remote:echo", State: kernel.Pending, WaitsFor: []string{"echoers"}}}
		l.smoke = 100 * time.Millisecond
		if _, _, err := smokeOf(t, l, dir, repo, against); !errors.Is(err, def.ErrRefused) || !strings.Contains(err.Error(), "echo-remote:echo of remote code is not ACTIVE within") ||
			!slices.Contains(b.log, "Boot stop") || !slices.Contains(b.log, "Unit stop") {
			t.Errorf("a row not ACTIVE within the bound: %v, calls %q", err, b.log)
		}
	})
}

// The suites of plugin verify read the fixtures that the artifact carries.
func TestVerifyOfRemoteCodeReadsItsFixtures(t *testing.T) {
	t.Parallel()
	b := newRunBox()
	l, p, home, _ := verifySite(t, b)
	files := maps.Clone(remotePlugin)
	files["fixtures/echoers/a.json"] = "{}\n"
	spec, _ := p.publish(t, files, true)
	if v, steps, err := verifyOf(t, l, home, spec); err != nil || !v.Passed || b.homes["fixture"] != "{}\n" {
		t.Errorf("Verify = %q, %v, and the suites read the fixture %q", steps, err, b.homes["fixture"])
	}
}
