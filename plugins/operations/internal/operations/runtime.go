// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/repos"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// plugin verify and plugin smoke of remote code (ADR-061 decisions 54, 55, 71, 74 to 76
// and 78 to 85; ADR-020 decisions 34, 38 and 45; G3-D14, G3-D28, G3-D38). Each makes a
// throwaway home with the code of install, reaches the container runtime through Unit,
// Suite and Boot of the toolbox, and removes what it made when it returns.

// smokeBound is how long plugin smoke of remote code waits for the row of the plugin to
// be ACTIVE once the kernel container is attached: the bound that smoke gives a boot at
// S2a (internal/authoring/smoke.go; ADR-061 decision 55, step 6).
const smokeBound = 2 * time.Minute

// throwaway makes the throwaway home dir of plugin verify of the remote artifact a, whose
// image the repository repo holds: what install renders and makes of it, the unit files,
// the pairs with a kernel pair of its own, the pin and the line of the endpoint table,
// with the label of the directory of the instance (ADR-061 decision 76). The allow-list of
// its unit runs from image, that of the kernel of the site, and holds the hosts that the
// manifest itself lists, since no row of the home gives a config: entry; without an image
// the unit has none and never starts.
func (l Library) throwaway(ctx context.Context, dir string, a trusted, repo, image string) (Home, error) {
	h := Home{Dir: dir, LockWait: l.LockWait}
	if image != "" && len(a.Capabilities.Network) > 0 {
		err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(h.path("image.yaml"), []byte("image: "+image+"\n"), 0o600))
		if err == nil {
			a.egress, _, err = l.egressOf(ctx, h, a.ID, a.pluginYAML, rowRef{})
		}
		if err != nil {
			return h, err
		}
	}
	_, err := h.Write(ctx, Write{Command: "plugin verify of " + a.ID,
		Plan: func() ([]Change, error) {
			changes, _, err := l.remoteChanges(h, a, repo)
			return changes, err
		},
		Applied: func(d *Done) error {
			_, err := l.system().label(h.path("remote/instances/" + a.ID))
			return err
		}})
	return h, err
}

// noUnit says what the runtime holds of the unit name of a throwaway home, which the run
// of the command, plugin verify or plugin smoke, leaves untouched, "" for nothing (G3-D38;
// ADR-061 decision 54, its note of 2026-12-07, and decision 55, its note of 2026-12-10).
func noUnit(st launch.UnitReport, id, command string) string {
	var held []string
	if c := st.Container; c != nil {
		held = append(held, "the container "+c.Name)
	}
	if n := st.Network; n != nil {
		held = append(held, "the network "+n.Name)
	}
	if st.Target == "systemd" {
		held = append(held, "a unit of the service manager")
	}
	if len(held) == 0 {
		return ""
	}
	note := map[string]string{"plugin verify": "decision 54, its note of 2026-12-07", "plugin smoke": "decision 55, its note of 2026-12-10"}[command]
	return fmt.Sprintf("the container runtime holds %s of the unit name of %s, which %s leaves untouched: nothing was started (ADR-061 %s)",
		strings.Join(held, " and "), id, command, note)
}

// verifyRemote runs the steps image and suites of plugin verify of the remote artifact a
// at d of the spec r.Spec, whose signature and attestation verified (ADR-061 decisions
// 54 and 76; ADR-020 decision 34). The step image fetches the layer that pins the image,
// checked against its descriptor, and has Unit pull the image by the pinned digest. The
// step suites reads image.yaml of the home, starts the unit of the throwaway home, runs
// the suites through Suite in a runner container of that image, holds what ran to the
// attestation and stops the unit, removing the image where the runtime did not hold it
// before. A step that cannot run is not-run, with the text of the error of the part.
func (l Library) verifyRemote(ctx context.Context, r def.SpecRequest, h Home, src source, a trusted, seed launch.Seed, v *def.Verified) error {
	image, suites := def.VerifyStep{Name: "image", Outcome: "not-run"}, def.VerifyStep{Name: "suites", Outcome: "not-run"}
	defer func() {
		v.Steps = append(v.Steps, image, suites)
		v.Passed = image.Outcome == "pass" && suites.Outcome == "pass"
	}()
	both := func(reason string) { image.Reason, suites.Reason = reason, reason }
	var err error
	if l := layer(a.m, layerImage); l != nil {
		if _, err := fetch(ctx, src, *l); err != nil {
			image.Outcome, image.Reason = "fail", "the layer that pins the image: "+err.Error()
			suites.Reason = "the step image did not pass"
			return nil
		}
	}
	if a.image, err = imageOf(ctx, src, a); err != nil {
		image.Outcome, image.Reason = "fail", err.Error()
		suites.Reason = "the step image did not pass"
		return nil
	}
	repo, err := repos.Parse(r.Spec)
	if err != nil {
		return err
	}
	name := repo.Reference.Registry + "/" + repo.Reference.Repository
	if err := imageRepo(name); err != nil {
		return err
	}
	ref := name + "@" + a.image
	tmp, err := os.MkdirTemp("", "aiops-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	kernel, noImage := kernelImage(h)
	th, err := l.throwaway(ctx, filepath.Join(tmp, "home"), a, name, kernel)
	if err != nil {
		return err
	}
	unit := func(action string, remove bool) (launch.UnitReport, error) {
		return l.Box.Unit(ctx, launch.UnitRequest{Home: th.Dir, ID: a.ID, Action: action, RemoveImage: remove})
	}
	st, err := unit("state", false)
	switch {
	case errors.Is(err, launch.ErrNoRuntime):
		both(err.Error())
		return nil
	case err != nil:
		return err
	}
	if why := noUnit(st, a.ID, "plugin verify"); why != "" {
		both(why)
		return nil
	}
	pulled, err := unit("pull", false)
	switch {
	case errors.Is(err, launch.ErrNoRuntime):
		both(err.Error())
		return nil
	case err != nil:
		image.Outcome, image.Reason = "fail", fmt.Sprintf("the pull of %s by the pinned digest %s: %v", ref, a.image, err)
		suites.Reason = "the step image did not pass"
		return nil
	}
	image.Outcome, image.Reason = "pass", fmt.Sprintf("the container runtime holds %s under the pinned digest %s", ref, a.image)
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = l.Box.Unit(cctx, launch.UnitRequest{Home: th.Dir, ID: a.ID, Action: "stop", RemoveImage: !pulled.Held})
	}()
	if noImage != nil {
		suites.Reason = noImage.Error()
		return nil
	}
	suites.Outcome, suites.Reason, err = l.remoteSuites(ctx, kernel, src, a, th, ref, seed)
	return err
}

// remoteSuites is the step suites of verifyRemote, on the throwaway home th, its
// outcome and its reason: image, the kernel image that image.yaml of the home names, the
// unit started, and the suites of the definitions that the plugin feeds run in a runner
// container of that image against the unit of the image ref, as step 5 of plugin check
// runs them against a local process, or where it feeds none the binary run once with no
// definition; what ran held to the attestation. The checks of the runner come before the
// unit starts.
func (l Library) remoteSuites(ctx context.Context, image string, src source, a trusted, th Home, ref string, seed launch.Seed) (string, string, error) {
	dir := filepath.Join(filepath.Dir(th.Dir), "plugin")
	bundle, err := fetchLayer(ctx, src, a.m, layerBundle)
	var fixtures []byte
	if err == nil {
		fixtures, err = fetchLayer(ctx, src, a.m, layerFixtures)
	}
	if err == nil {
		err = errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "plugin.yaml"), a.file, 0o600), os.WriteFile(filepath.Join(dir, "bundle.yaml"), bundle, 0o600), unpack(dir, "fixtures", fixtures))
	}
	if err != nil {
		return "fail", fmt.Sprintf("the bundle and the fixtures of %s@%s: %v", a.ID, a.Version, err), nil
	}
	sum, ds, err := l.unpacked(ctx, dir, a.ID)
	switch {
	case err != nil:
		return "", "", refused("plugin.yaml of the artifact: %v", err)
	case hasError(ds):
		return "fail", texts(ds), nil
	}
	c := &checkRun{l: l, ctx: ctx, r: def.CheckRequest{Dir: dir}, sum: sum, code: true, seed: seed,
		unit: &launch.SuiteRequest{Image: ref, RunnerImage: image, Home: th.Dir, ID: a.ID}}
	// The checks that come before the runner container starts, so that no unit starts for
	// a run that cannot happen (ADR-061 decision 81).
	pre := c.suiteRequest(nil)
	pre.Preflight = true
	if _, err := l.Box.Suite(ctx, pre); err != nil {
		return notRun(ctx, err)
	}
	_, err = l.Box.Unit(ctx, launch.UnitRequest{Home: th.Dir, ID: a.ID, Action: "start"})
	var refusal *launch.UnitRefusal
	switch {
	case errors.Is(err, launch.ErrNoRuntime):
		return "not-run", err.Error(), nil
	case errors.As(err, &refusal):
		return "fail", worded(refusal, a.ID, th.Dir, ref).Error(), nil
	case err != nil:
		return "fail", fmt.Sprintf("the start of the unit of %s: %v", a.ID, err), nil
	}
	step, ds, err := c.conformance()
	if err == nil && step == def.StepNotApplicable {
		// No definition is suited: the binary still runs once in the runner container, the
		// handshake with checks 3 and 9 and no definition, as step 4 runs it, so that the
		// step passes only on a run that reached the unit (ADR-061 decision 54).
		var rep launch.SuiteReport
		rep, err = l.Box.Suite(ctx, c.suiteRequest(nil))
		for _, res := range rep.Definitions {
			for _, t := range res.Failed {
				ds = append(ds, launch.Diagnostic{Check: "5", Text: t + " failed in the runner container"})
			}
		}
		step = outcome(ds)
	}
	if err != nil {
		return notRun(ctx, err)
	}
	if step == def.StepFail {
		return "fail", texts(ds), nil
	}
	return ranRemote(c, a.statement, ref)
}

// notRun is the outcome and the reason of the step suites for the error err of Suite:
// not-run for a run that could not happen, not-built for a binary that is not carried,
// and fail otherwise; an interrupt is the error of the method.
func notRun(ctx context.Context, err error) (string, string, error) {
	switch {
	case errors.Is(err, launch.ErrNoRuntime), errors.Is(err, launch.ErrNoImage), errors.Is(err, launch.ErrNoRun):
		return "not-run", err.Error(), nil
	case errors.Is(err, launch.ErrNotCarried):
		return "not-built", err.Error(), nil
	case ctx.Err() != nil:
		return "", "", ctx.Err()
	}
	return "fail", err.Error(), nil
}

// ranRemote holds what the suites of plugin verify ran, the definitions with their
// versions, suite revisions and halves, and the runtimes, to what the attestation names
// (ADR-020 decision 34, "It passes"), and names both where they differ.
func ranRemote(c *checkRun, attestation []byte, ref string) (string, string, error) {
	var named struct {
		Predicate struct {
			Definitions map[string]def.Attested
			Runtimes    []string
		}
	}
	_ = yaml.Unmarshal(attestation, &named)
	same := maps.EqualFunc(c.defs, named.Predicate.Definitions, func(a, b def.Attested) bool { return reflect.DeepEqual(a, b) }) &&
		slices.Equal(c.runtimes, named.Predicate.Runtimes)
	got := fmt.Sprintf("%s in %v", attestedText(c.defs), c.runtimes)
	if !same {
		return "fail", fmt.Sprintf("the suites ran %s against %s, and the attestation names %s in %v", got, ref,
			attestedText(named.Predicate.Definitions), named.Predicate.Runtimes), nil
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(c.defs)), func(a def.Attested) bool { return a.Suite != nil }) {
		return "pass", fmt.Sprintf("the handshake against %s in a runner container, with no suite of a definition, as the attestation names: %s", ref, got), nil
	}
	return "pass", fmt.Sprintf("the handshake and the obligations against %s in a runner container; the suites that ran, as the attestation names them: %s", ref, got), nil
}

// attestedText names each definition of defs with its version, and its suite revision
// and halves where a suite ran.
func attestedText(defs map[string]def.Attested) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		a := defs[name]
		s := name + " " + a.Version
		if a.Suite != nil {
			s += fmt.Sprintf(" at revision %d, %s", *a.Suite, strings.Join(a.Halves, " and "))
		}
		out = append(out, s)
	}
	return cmp.Or(strings.Join(out, "; "), "none")
}

// releasedImage is the image of the release artifact that the spec against names by
// digest: its subject, in the same repository (ADR-061 decision 55, the released image).
func releasedImage(ctx context.Context, c def.Caller, against string) (string, error) {
	repo, err := repos.Open(c, against)
	if err != nil {
		return "", err
	}
	src, d, err := open(ctx, c, "oci://"+strings.TrimPrefix(against, "oci://"))
	var m ocispec.Manifest
	if err == nil {
		m, err = manifest(ctx, src, d)
	}
	if err == nil && m.Subject == nil {
		err = errors.New("it has no subject")
	}
	if err != nil {
		return "", refused("the release artifact %s names no released image: %v", against, err)
	}
	name := repo.Reference.Registry + "/" + repo.Reference.Repository
	return name + "@" + m.Subject.Digest.String(), imageRepo(name)
}

// smokeRemote is plugin smoke of remote code (ADR-061 decisions 55, 71, 74 and 75): on a
// throwaway home, pack with a signature of a throwaway key, the push to r.Repository and
// the line that says what stays there, install by the spec that the push answered into
// the test-only profile, the state of the unit of the throwaway home, which refuses a
// unit name that the host holds as plugin verify does (G3-D38), and enable of the row, Start with no kernel container, Boot of
// the released image, Start again, which attaches it, Boot start again, which restarts it
// on its networks, and the row states until the row of the plugin is ACTIVE within the
// bound of step 6. It removes the unit, the kernel container, the images that the runtime
// did not hold and the home when it returns.
func (l Library) smokeRemote(ctx context.Context, r def.BuildRequest, sum launch.ManifestSummary) (launch.Built, error) {
	if r.Repository == "" {
		return launch.Built{}, usage("plugin smoke of remote code takes --repository <repository>: remote code runs from a registry only")
	}
	repo, err := repos.Open(r.Caller, r.Repository)
	if err != nil {
		return launch.Built{}, err
	}
	if repo.Reference.Reference != "" {
		return launch.Built{}, usage("plugin push takes a repository, %s, with no tag or digest", r.Repository)
	}
	if ar, err := repos.Open(r.Caller, r.Against); err != nil || ar.Reference.ValidateReferenceAsDigest() != nil || !filepath.IsAbs(r.Plugin) {
		return launch.Built{}, usage("plugin smoke takes the plugin directory %q, an absolute path, and the release artifact of --against by digest, not %q (08:401)", r.Plugin, r.Against)
	}
	row, err := bundleRow(r.Plugin, sum.ID)
	if err != nil {
		return launch.Built{}, err
	}
	tmp, err := os.MkdirTemp("", "aiops-smoke-")
	if err != nil {
		return launch.Built{}, err
	}
	defer os.RemoveAll(tmp)
	// The throwaway key has an empty password; every other variable is the caller's,
	// the credentials of a registry among them (ADR-061 decision 71).
	c := def.Caller{Progress: r.Caller.Progress, Env: func(n string) (string, bool) {
		if n == def.KeyPasswordVar {
			return "", true
		}
		if r.Caller.Env == nil {
			return "", false
		}
		return r.Caller.Env(n)
	}}
	if r.DSN != "" || r.S3 != "" || r.Network != "" {
		say(c, "remote code: the released image boots on test stores that this run starts, not on those of --dsn, --s3 and --network")
	}
	out, key, home := filepath.Join(tmp, "artifact"), filepath.Join(tmp, "smoke"), filepath.Join(tmp, "home")
	if _, err := l.Pack(ctx, def.PackRequest{Caller: c, Dir: r.Plugin, Out: out, Seed: r.Seed}); err != nil {
		return launch.Built{}, err
	}
	if _, err := l.GenerateKey(ctx, def.KeyRequest{Caller: c, Prefix: key}); err != nil {
		return launch.Built{}, err
	}
	if _, err := l.Sign(ctx, def.SignRequest{Caller: c, Out: out, Key: key + ".key"}); err != nil {
		return launch.Built{}, err
	}
	pushed, err := l.Push(ctx, def.PushRequest{Caller: c, Out: out, Registry: r.Repository})
	if err != nil {
		return launch.Built{}, refused("the push to %s: %v: nothing was installed and nothing was started", r.Repository, err)
	}
	say(c, "the artifact of this run stays in %s: %s", r.Repository, pushed.Spec)
	image, err := releasedImage(ctx, c, r.Against)
	if err != nil {
		return launch.Built{}, err
	}
	if err := l.smokeHome(ctx, c, home, key+".pub", image, sum); err != nil {
		return launch.Built{}, err
	}
	if _, err := l.Install(ctx, def.InstallRequest{Caller: c, Home: home, Profile: "smoke", Spec: pushed.Spec}); err != nil {
		return launch.Built{}, err
	}
	// The unit name is a function of the id alone, and where the host holds it, the start
	// of this home would run a site's unit through the service manager or meet a site's
	// container or network: smoke reads it first and starts nothing (G3-D38).
	held, err := l.Box.Unit(ctx, launch.UnitRequest{Home: home, ID: sum.ID, Action: "state"})
	if err != nil {
		return launch.Built{}, err
	}
	if why := noUnit(held, sum.ID, "plugin smoke"); why != "" {
		return launch.Built{}, refused("%s", why)
	}
	if _, err := l.Enable(ctx, def.RowRequest{Caller: c, Home: home, Profile: "smoke", Row: row}); err != nil {
		return launch.Built{}, err
	}
	pulled, err := l.Box.Unit(ctx, launch.UnitRequest{Home: home, ID: sum.ID, Action: "pull"})
	if err != nil {
		return launch.Built{}, err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = l.Box.Unit(cctx, launch.UnitRequest{Home: home, ID: sum.ID, Action: "stop", RemoveImage: !pulled.Held})
	}()
	start := func() error {
		_, err := l.Start(ctx, def.StartRequest{Caller: c, Home: home, ID: sum.ID})
		return err
	}
	if err := start(); err != nil {
		return launch.Built{}, err
	}
	boot := func(action string) (launch.BootState, error) {
		return l.Box.Boot(ctx, launch.BootRequest{Action: action, Image: image, Home: home, Profile: "smoke",
			Bound: cmp.Or(l.smoke, smokeBound)})
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = l.Box.Boot(cctx, launch.BootRequest{Action: "stop", Image: image, Home: home, Profile: "smoke"})
	}()
	if _, err := boot("start"); err != nil {
		return launch.Built{}, err
	}
	if err := start(); err != nil {
		return launch.Built{}, err
	}
	// run/status.json holds the rows at settle and at each committed generation (ADR-061
	// decision 21), and the row of the plugin, which reported its instance unreachable
	// before the attach, turns ACTIVE after settle by the proxy's own return. Boot start
	// again restarts the kernel container on the networks that it is attached to, so that
	// the rows that step 6 reads are those of a boot that reaches the instance.
	if _, err := boot("start"); err != nil {
		return launch.Built{}, err
	}
	var st launch.BootState
	bound := cmp.Or(l.smoke, smokeBound)
	for end := time.Now().Add(bound); ; {
		st, err = boot("state")
		i := slices.IndexFunc(st.Rows, func(w launch.RowWait) bool { return w.ID == row })
		switch {
		case err != nil:
			return launch.Built{Rows: st.Rows}, err
		case i >= 0 && st.Rows[i].State == kernel.Active:
			return launch.Built{Rows: st.Rows}, def.Smoked(st.Rows)
		case time.Now().After(end):
			why := ""
			if r.Seed != "" {
				why = "; --seed serves the suites of the pack alone, and the site of this run holds none of its secrets"
			}
			return launch.Built{Rows: st.Rows}, refused("plugin smoke: the row %s of remote code is not ACTIVE within %s of the attach of the kernel container (ADR-061 decision 55, step 6)%s", row, bound, why)
		}
		select {
		case <-ctx.Done():
			return launch.Built{Rows: st.Rows}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// bundleRow is the row id of the one row of the bundle of remote code in dir, under the
// group of the plugin id: <name>:<row> (ADR-047 decision 27).
func bundleRow(dir, id string) (string, error) {
	var b []struct {
		Insert []struct{ ID string }
	}
	if err := readYAML(filepath.Join(dir, "bundle.yaml"), &b); err != nil || len(b) != 1 || len(b[0].Insert) != 1 {
		return "", refused("bundle.yaml of %s is not one row of its own plugin, which a bundle of remote code is (ADR-047 decision 27): %v", dir, err)
	}
	return def.Group(id) + ":" + b[0].Insert[0].ID, nil
}

// smokeHome trusts the throwaway key for this remote plugin only, and names the released
// image, from which the allow-list of its unit runs too. The test profile lists any
// missing providers after the shipped bundles of a server and before Install appends the
// contribution (ADR-061 decision 55).
func (l Library) smokeHome(ctx context.Context, c def.Caller, home, pub, image string, sum launch.ManifestSummary) error {
	if _, err := l.AddTrust(ctx, def.TrustRequest{Caller: c, Home: home, KeyFile: pub, IDs: []string{sum.ID}, Runtimes: []string{"remote"}}); err != nil {
		return err
	}
	bundles := []string{"aiops-core", "aiops-base", "aiops-selfhost"} // aiops-base has the keys that the signed manifest requires (ADR-064 decision 35)
	rows, err := l.providers(ctx, sum.Manifest, bundles)
	if err != nil {
		return err
	}
	changes := []Change{{Path: "image.yaml", Data: []byte("image: " + image + "\n")}}
	if len(rows) > 0 {
		bundles = append(bundles, "smoke-providers")
		changes = append(changes, Change{Path: "bundles/smoke-providers/bundle.yaml", Data: []byte("- insert:\n" + strings.Join(rows, ""))})
	}
	h := Home{Dir: home, LockWait: l.LockWait}
	changes = append(changes, Change{Path: "profiles/smoke/profile.yaml", Data: []byte("bundles: [" + strings.Join(bundles, ", ") + "]\n")})
	_, err = h.Write(ctx, Write{Command: "plugin smoke of " + sum.ID, Plan: func() ([]Change, error) { return changes, nil }})
	return err
}

// providers adds a row only for a unique provider of the required key and
// major. The plugin's own bundle has only its contribution (ADR-047 decision
// 27); without the registry it cannot become ACTIVE at step 6 of ADR-061
// decision 55. Use boot's reading: the summary's name lists omit majors.
func (l Library) providers(ctx context.Context, manifest json.RawMessage, bundles []string) ([]string, error) {
	var pm struct {
		Uses      []plugin.Use
		Registers []plugin.KeyRef
	}
	if err := json.Unmarshal(manifest, &pm); err != nil {
		return nil, fmt.Errorf("the remote manifest for smoke: %w", err)
	}
	rel, err := l.Box.Release(ctx, "")
	if err != nil {
		return nil, err
	}
	var d struct {
		Plugins map[string]struct{ Manifest string }
	}
	if err := yaml.Unmarshal(rel.Manifest, &d); err != nil {
		return nil, fmt.Errorf("the module table of the release %s: %w", rel.Digest, err)
	}
	provides := map[plugin.KeyRef][]string{}
	for _, id := range slices.Sorted(maps.Keys(d.Plugins)) {
		var m struct{ Provides []plugin.KeyRef }
		_ = yaml.Unmarshal([]byte(d.Plugins[id].Manifest), &m)
		for _, k := range m.Provides {
			provides[k] = append(provides[k], id)
		}
	}
	shipped, err := l.Box.Shipped(ctx)
	if err != nil {
		return nil, err
	}
	bundled := map[string]bool{}
	for _, b := range bundles {
		var layers []struct{ Insert []struct{ Plugin string } }
		_ = yaml.Unmarshal(shipped["bundles/"+b+"/bundle.yaml"], &layers)
		for _, layer := range layers {
			for _, row := range layer.Insert {
				bundled[row.Plugin] = true
			}
		}
	}
	// The proxy needs every registry even when uses omits it (Python)
	// or repeats it (Go). Add each provider only once (ADR-048 decision 46).
	var needs []plugin.KeyRef
	for _, u := range pm.Uses {
		if u.As == "need" {
			needs = append(needs, plugin.KeyRef{Key: u.Key, Major: u.Major})
		}
	}
	var rows []string
	for _, key := range append(needs, pm.Registers...) {
		ps := provides[key]
		if len(ps) != 1 || bundled[ps[0]] {
			continue
		}
		bundled[ps[0]] = true
		rows = append(rows, fmt.Sprintf("    - {id: %s, plugin: %s, roles: [edge, api, worker]}\n", def.Group(ps[0]), ps[0]))
	}
	return rows, nil
}
