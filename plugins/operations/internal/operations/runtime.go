// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// plugin verify of remote code (ADR-061 decisions 54, 76 and 78 to 85; ADR-020 decisions
// 34, 38 and 45; G3-D14, G3-D28, G3-D38): a throwaway home made with the code of
// install, the container runtime reached through Unit and Suite of the toolbox, and what
// the run made removed when it returns.

// smokeBound is how long plugin smoke of remote code waits for the row of the plugin to
// be ACTIVE once the kernel container is attached: the bound that smoke gives a boot at
// S2a (internal/authoring/smoke.go; ADR-061 decision 55, step 6).
const smokeBound = 2 * time.Minute

// throwaway makes the throwaway home dir of plugin verify of the remote artifact a, whose
// image the repository repo holds: what install renders and makes of it, the unit files,
// the pairs with a kernel pair of its own, the pin and the line of the endpoint table,
// with the label of the directory of the instance (ADR-061 decision 76).
func (l Library) throwaway(ctx context.Context, dir string, a trusted, repo string) (Home, error) {
	h := Home{Dir: dir, LockWait: l.LockWait}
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

// noUnit says what the runtime holds of the unit name of a throwaway home, which a run
// leaves untouched, "" for nothing (G3-D38).
func noUnit(st launch.UnitReport, id string) string {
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
	return fmt.Sprintf("the container runtime holds %s of the unit name of %s, which plugin verify leaves untouched: nothing was started (ADR-061 decision 54, its note of 2026-12-07)",
		strings.Join(held, " and "), id)
}

// verifyRemote runs the steps image and suites of plugin verify of the remote artifact a
// at d of the spec r.Spec, whose signature and attestation verified (ADR-061 decisions
// 54 and 76; ADR-020 decision 34). The step image fetches the layer that pins the image,
// checked against its descriptor, and has Unit pull the image by the pinned digest. The
// step suites reads image.yaml of the home, starts the unit of the throwaway home, runs
// the suites through Suite in a runner container of that image, holds what ran to the
// attestation and stops the unit, removing the image where the runtime did not hold it
// before. A step that cannot run is not-run, with the text of the error of the part.
func (l Library) verifyRemote(ctx context.Context, r def.SpecRequest, h Home, src source, a trusted, v *def.Verified) error {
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
	repo, err := remoteRepo(r.Caller, r.Spec)
	if err != nil {
		return err
	}
	name := repo.Reference.Registry + "/" + repo.Reference.Repository
	ref := name + "@" + a.image
	tmp, err := os.MkdirTemp("", "aiops-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	th, err := l.throwaway(ctx, filepath.Join(tmp, "home"), a, name)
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
	if why := noUnit(st, a.ID); why != "" {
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
	suites.Outcome, suites.Reason, err = l.remoteSuites(ctx, h, src, a, th, ref)
	return err
}

// remoteSuites is the step suites of verifyRemote, on the throwaway home th, its
// outcome and its reason: the kernel image that image.yaml of the home h names, the
// unit started, and the suites of the definitions that the plugin feeds run in a runner
// container of that image against the unit of the image ref, as step 5 of plugin check
// runs them against a local process; what ran held to the attestation.
func (l Library) remoteSuites(ctx context.Context, h Home, src source, a trusted, th Home, ref string) (string, string, error) {
	var img struct{ Image string }
	raw, err := os.ReadFile(h.path("image.yaml"))
	if err == nil {
		err = yaml.Unmarshal(raw, &img)
	}
	if err == nil && img.Image == "" {
		err = errors.New("the field image is empty")
	}
	if err != nil {
		return "not-run", fmt.Sprintf("%v: %s: %v", launch.ErrNoImage, h.path("image.yaml"), err), nil
	}
	dir := filepath.Join(filepath.Dir(th.Dir), "plugin")
	bundle, err := fetchLayer(ctx, src, a.m, layerBundle)
	if err == nil {
		err = errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "plugin.yaml"), a.file, 0o600), os.WriteFile(filepath.Join(dir, "bundle.yaml"), bundle, 0o600))
	}
	if err != nil {
		return "fail", fmt.Sprintf("the bundle of %s@%s: %v", a.ID, a.Version, err), nil
	}
	sum, ds, err := l.Box.ReadManifest(ctx, launch.ManifestRequest{Dir: dir})
	switch {
	case err != nil:
		return "", "", refused("plugin.yaml of the artifact: %v", err)
	case hasError(ds):
		return "fail", texts(ds), nil
	}
	_, err = l.Box.Unit(ctx, launch.UnitRequest{Home: th.Dir, ID: a.ID, Action: "start"})
	var refusal *launch.UnitRefusal
	switch {
	case errors.Is(err, launch.ErrNoRuntime):
		return "not-run", err.Error(), nil
	case errors.As(err, &refusal):
		return "fail", worded(refusal, a.ID, th.Dir).Error(), nil
	case err != nil:
		return "fail", fmt.Sprintf("the start of the unit of %s: %v", a.ID, err), nil
	}
	c := &checkRun{l: l, ctx: ctx, r: def.CheckRequest{Dir: dir}, sum: sum, code: true,
		unit: &launch.SuiteRequest{Image: ref, RunnerImage: img.Image, Home: th.Dir, ID: a.ID}}
	outcome, ds, err := c.conformance()
	switch {
	case errors.Is(err, launch.ErrNoRuntime), errors.Is(err, launch.ErrNoImage), errors.Is(err, launch.ErrNoRun):
		return "not-run", err.Error(), nil
	case errors.Is(err, launch.ErrNotCarried):
		return "not-built", err.Error(), nil
	case ctx.Err() != nil:
		return "", "", ctx.Err()
	case err != nil:
		return "fail", err.Error(), nil
	case outcome == def.StepFail:
		return "fail", texts(ds), nil
	}
	return ranRemote(c, a.statement, ref)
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
