// SPDX-License-Identifier: Apache-2.0

// Package review shares the read-only checks of artifact review and install.
package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/layers"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/profile"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

func Stop(cause, format string, args ...any) *def.Stop {
	return &def.Stop{Cause: cause, Reason: fmt.Sprintf(format, args...)}
}

// Identity omits the policy pattern until a key trusted for the id verifies.
func Identity(id, version, digest, signer, pattern, claim string) def.Review {
	if signer != "" && signer != "unsigned" {
		claim = signer
	}
	return def.Review{ID: id, Version: version, Digest: digest, Key: claim, Pattern: pattern}
}

// AddStop puts a refusal in the review; operational failures are still errors.
func AddStop(out *def.Review, err error) error {
	var stop *def.Stop
	if errors.As(err, &stop) {
		out.Stops = append(out.Stops, *stop)
		return nil
	}
	return err
}

// Unreachable preserves the connection failure for logs, not as a review stop.
func Unreachable(err error) error {
	if err == nil || errors.Is(err, def.ErrUsage) || errors.Is(err, def.ErrUnreachable) {
		return err
	}
	return fmt.Errorf("%w: %w", def.ErrUnreachable, err)
}

// Reclassify preserves the text and matching of a refusal such as ErrLayer.
func Reclassify(cause string, err error) error {
	return classified{Stop(cause, "%s", strings.TrimPrefix(err.Error(), def.ErrRefused.Error()+": ")), err}
}

// GateError annotates a refusal without changing errors that describe I/O or usage.
func GateError(err error) error {
	var stop *def.Stop
	if errors.Is(err, def.ErrRefused) && !errors.Is(err, def.ErrUnreachable) && !errors.As(err, &stop) {
		return Reclassify(def.StopGate, err)
	}
	return err
}

type classified struct {
	*def.Stop
	err error
}

func (e classified) Error() string   { return e.err.Error() }
func (e classified) Unwrap() []error { return []error{e.Stop, e.err} }

// Rebuild keeps the command's explanation while exposing the stop and its dist.yaml lines.
func Rebuild(id string, mod *launch.Module, ch *def.Change) error {
	mod = cmp.Or(mod, &launch.Module{})
	ch.DistLines = []string{"plugins:", fmt.Sprintf("  - {module: %s, version: %s, sum: %s}", mod.Path, mod.Version, mod.Sum)}
	reason := fmt.Sprintf("%s is in-process code that the distribution of this home does not link: build one with dist.yaml naming its module, dist build, dist sign and dist use it, then install again (08:397)", id)
	return classified{Stop(def.StopRebuild, "%s", reason), fmt.Errorf("%w: %s", def.ErrRebuildRequired, reason)}
}

// HoldDigest checks the digest before the caller can write even an incoming layout.
func HoldDigest(want, got string) error {
	if want != "" && want != got {
		return Stop(def.StopGate, "The artifact is not the digest that was reviewed.")
	}
	return nil
}

// ArtifactFits holds the types of code to their entry-point restrictions.
func ArtifactFits(p string, runtimes []string, content bool, fromRegistry error) error {
	switch {
	case fromRegistry != nil:
		return fromRegistry
	case p == "cli" && slices.Contains(runtimes, "remote"):
		return Stop(def.StopGate, "into the profile cli no remote code installs: aiopsctl dials no instance, and a remote row contributes no command (ADR-061 decision 40)")
	case p == "cli" && len(runtimes) == 0:
		return Stop(def.StopGate, "into the profile cli only in-process code installs, since a pack's rows contribute no command (ADR-061 decision 40)")
	case len(runtimes) > 0 && content:
		return Stop(def.StopGate, "in-process code carries no content layer: content is a pack's, whose lock entry carries its digest (ADR-060 decision 19)")
	}
	return nil
}

// Holders returns the digest of the kept artifact.json of id, "" for none, and each
// profile of the home but p that names id, in its bundle list or its lock, with the
// digest it holds: that of its lock entry or, for in-process code, which has none, the
// kept one (ADR-047 decisions 7 and 16); and a note for each profile whose files do not
// read, which it does not check.
func Holders(home, p, id string, readYAML func(string, any) error) (string, map[string]string, []string) {
	homeFS := os.DirFS(home)
	kept := layers.KeptDigest(homeFS, id)
	held, unread := map[string]string{}, []string(nil)
	files, _ := fs.Glob(homeFS, "profiles/*/profile.yaml")
	for _, f := range files {
		q := path.Base(path.Dir(f))
		if q == p {
			continue
		}
		var list struct{ Bundles []string }
		locked, err := profile.ReadLock(home, q)
		if err == nil {
			err = readYAML(filepath.Join(home, filepath.FromSlash(f)), &list)
		}
		switch i := slices.IndexFunc(locked, func(e def.Locked) bool { return e.ID == id }); {
		case err != nil:
			unread = append(unread, fmt.Sprintf("%v; the profile %s is not checked for another digest of %s (ADR-047 decision 7): profile sanitize %s sets its lock aside", err, q, id, q))
		case i >= 0:
			held[q] = locked[i].Digest
		case slices.Contains(list.Bundles, id):
			held[q] = kept
		}
	}
	return kept, held, unread
}

// Append checks holders and name clashes before the gate, whose group clash does not
// name both artifacts (ADR-047 decision 17).
func Append(file []byte, p, id, digest, kept string, held map[string]string, locked []def.Locked) ([]byte, error) {
	var other []string
	for _, q := range slices.Sorted(maps.Keys(held)) {
		if held[q] != digest {
			other = append(other, fmt.Sprintf("%s (%s)", q, cmp.Or(held[q], "no kept files")))
		}
	}
	if len(other) > 0 {
		return nil, Stop(def.StopGate, "the profiles %s name %s at another digest, and a site holds one digest of a plugin id (ADR-047 decision 7): plugin remove it from them before an install of %s", strings.Join(other, ", "), id, digest)
	}
	if i := slices.IndexFunc(locked, func(e def.Locked) bool { return e.ID == id }); i >= 0 {
		kept = locked[i].Digest
		return nil, installedStop(p, id, digest, kept)
	}
	return profile.Bundles(file, func(list []string) ([]string, error) {
		for _, b := range list {
			switch {
			case b == id:
				return nil, installedStop(p, id, digest, kept)
			case def.Group(b) == def.Group(id):
				return nil, Stop(def.StopGate, "%s holds %s, and %s and %s, two artifacts of the name %s, never compose together (ADR-047 decision 17); plugin remove %s first", p, b, b, id, def.Group(id), b)
			}
		}
		return append(list, id), nil
	})
}

func installedStop(p, id, digest, kept string) *def.Stop {
	if kept == digest {
		return Stop(def.StopInstalled, "%s already installs %s at %s", p, id, digest)
	}
	return Stop(def.StopInstalled, "%s installs %s at another digest, %s: plugin remove %s first, then install %s (ADR-047 decision 7)", p, id, cmp.Or(kept, "with no kept files"), id, digest)
}

// Installed reports what this profile holds of id and its owner, by lock or kept digest.
func Installed(home fs.FS, file []byte, locked []def.Locked, id string) (string, []string) {
	var list struct{ Bundles []string }
	_ = yaml.Unmarshal(file, &list) // Append judges this same file.
	byID := map[string]string{}
	for _, e := range locked {
		byID[e.ID] = e.Digest
	}
	for _, b := range list.Bundles {
		if _, ok := byID[b]; !ok && trust.OKID(b) {
			if d := layers.KeptDigest(home, b); d != "" {
				byID[b] = d
			}
		}
	}
	owner, _, _ := strings.Cut(id, "/")
	var others []string
	for _, b := range slices.Sorted(maps.Keys(byID)) {
		if b != id && strings.HasPrefix(b, owner+"/") {
			others = append(others, b)
		}
	}
	return byID[id], others
}

// HoldKey checks records left by earlier installs, even after removal from all profiles.
func HoldKey(home fs.FS, id, signer string) error {
	es, err := fs.ReadDir(home, "verified")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), "sha256-") {
			continue
		}
		file := path.Join("verified", e.Name(), "record.yaml")
		var rec struct{ Kind, ID, Signer string }
		b, err := fs.ReadFile(home, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if yaml.Unmarshal(b, &rec) != nil {
			return Stop(def.StopGate, "cannot read %s", file)
		}
		if rec.Kind == "artifact" && rec.ID == id && rec.Signer != "" && rec.Signer != "unsigned" && rec.Signer != signer {
			return Stop(def.StopKey, "%s was installed by another key (ADR-073 decision 18)", id)
		}
	}
	return nil
}

// Admit uses the same composed profile and gate for review and install.
func Admit(ctx context.Context, box launch.Toolbox, r launch.RenderRequest, q launch.GateRequest, id string, ch *def.Change) error {
	rd, err := box.Render(ctx, r)
	if err != nil {
		return err
	}
	for _, x := range rd.Composition.Rows {
		if x.Origin == id && x.Enabled && x.EnabledBy.Number == 4 { // it would run at once
			return Reclassify(def.StopGate, Decided(r.Home, x))
		}
	}
	var diagnostics []string
	for _, d := range rd.Diagnostics {
		if !d.Warning {
			diagnostics = append(diagnostics, d.Text)
		}
	}
	if e := strings.Join(diagnostics, "; "); e != "" {
		return Stop(def.StopGate, "%s does not compose with the bundle of %s: %s", r.Profile, id, e)
	}
	ch.Verdict, err = box.Gate(ctx, q)
	if err != nil {
		return err
	}
	var denied []string
	for _, c := range ch.Verdict.Clauses {
		if c.Outcome == launch.OutcomeDeny {
			denied = append(denied, fmt.Sprintf("check %d %s: %s", c.Check, c.Clause, c.Reason))
		}
	}
	switch {
	case len(denied) > 0:
		return Stop(def.StopGate, "the gate at plugin install denies %s: %s", id, strings.Join(denied, "; "))
	case ch.Verdict.RebuildRequired:
		return Rebuild(id, q.Module, ch)
	}
	return nil
}
