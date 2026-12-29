// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/layers"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The checks of the repository of an index beyond the lint of an entry (07-c4-plugin-sdk.md
// section 9, "Index"; 08-profiles-roadmap-adrs.md section 2.5; ADR-067 decisions 15, 16 and 20):
// what a composition finds in the artifacts that the entries name. They read an artifact and run
// no code of it: of a pack, which has none, they replay the scenario.

// The checks of a finding here, beside the rules of the lint.
const (
	checkArtifact    = "artifact"    // the artifact does not read, or is not the one of its entry
	checkManifest    = "manifest"    // the entry says of the plugin what its plugin.yaml does not
	checkSignature   = "signature"   // no key of the publisher signed the artifact
	checkAttestation = "attestation" // its attestation, or what the entry says of it
	checkGate        = "gate"        // a release denies it
	checkScenario    = "scenario"    // the scenario of a pack fails on its fixtures
	checkReview      = "review"      // what a person reviews, always a warning
)

// toolPlugin is the plugin whose rows offer the tools of an MCP server.
const toolPlugin = "aiops/tool-mcp"

// report takes a finding about one version of an entry.
type report func(check string, warning bool, format string, a ...any)

// examine reads the artifact of each version of d that prev does not list as it is, and holds it to
// its entry (artifact), and gates each new version and the newest one of every plugin against each
// release, which is its compat. A new version that no release admits is refused, and so is one
// whose artifact is not there; for one that prev lists either is a warning, since no release of the
// platform and no registry that is gone, or that answers without end, stops an index. A registry that
// was too slow once is not waited for again.
func (l Library) examine(ctx context.Context, r def.ComposeIndexRequest, d, prev *index.Document, now time.Time) (map[string]index.Found, []launch.Diagnostic, error) {
	out := map[string]index.Found{}
	var ds []launch.Diagnostic
	minors := map[string]bool{}
	for _, a := range r.Against {
		minors[semver.MajorMinor("v"+a.Version)] = true
	}
	if len(minors) < 2 {
		say(r.Caller, "index compose: the gate against the %s is not evaluated: none is named by --against", []string{"current and the previous minor release", "previous minor release"}[len(minors)])
	}
	if prev == nil {
		prev = &index.Document{}
	}
	against := map[string][]byte{} // the signed manifest of each release
	for _, a := range r.Against {
		b, err := readAgainst(a.Manifest)
		if err != nil {
			return nil, nil, err
		}
		against[a.Version] = b
	}
	slow := map[string]bool{} // the registries that did not answer in time
	for _, p := range d.Plugins {
		var before *index.Plugin
		if i := slices.IndexFunc(prev.Plugins, func(q index.Plugin) bool { return q.ID == p.ID }); i >= 0 {
			before = &prev.Plugins[i]
		}
		file := "plugins/" + p.ID + ".yaml"
		asked := false // whether the review of the keys was asked for
		last := newest(p)
		for i := range p.Versions {
			v := &p.Versions[i]
			listed, same := listedBefore(before, p, *v)
			if v.Yanked != "" || listed && same && (v != last || len(r.Against) == 0) {
				continue
			}
			finding := func(check string, warning bool, format string, a ...any) {
				ds = append(ds, launch.Diagnostic{Check: check, File: file, Text: v.Version + ": " + fmt.Sprintf(format, a...), Warning: warning})
			}
			if keys := keysBefore(prev, p); !same && !asked && keys != nil && !slices.Equal(trust.Set(keys), trust.Set(p.Publisher.Keys)) {
				asked = true
				ds = append(ds, launch.Diagnostic{Check: checkReview, File: file, Warning: true,
					Text: fmt.Sprintf("the keys of the publisher %s are not those that the index held before: a reviewer asks the publisher", p.Publisher.ID)})
			}
			gated := len(r.Against) > 0 && (v == last || !listed)
			var got index.Found
			var q launch.GateRequest
			var err error
			registry, _, _ := strings.Cut(strings.TrimPrefix(v.Artifact, "oci://"), "/")
			if slow[registry] {
				err = fmt.Errorf("%s did not answer in time before, and is not asked again", registry)
			} else {
				within, ended := l.bounded(ctx)
				in, o, ierr := inspect(within, def.SpecRequest{Caller: r.Caller, Spec: v.Artifact}, found(d.Name, p, v))
				if err = ierr; err == nil && !same {
					got, err = l.artifact(within, r.Caller, p, *v, v == last, in, o, finding)
				}
				if err == nil && gated {
					q, err = gateRequest(within, o.src, o.d)
				}
				timeout, _ := errors.AsType[net.Error](err)
				slow[registry] = err != nil && (within.Err() != nil || timeout != nil && timeout.Timeout())
				err = ended(err)
			}
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if err != nil {
				finding(checkArtifact, listed && same, "%v", err)
				continue
			}
			var denied []string
			for _, a := range r.Against {
				if !gated {
					break
				}
				q.Against, q.Trust = against[a.Version], r.Trust
				g, err := l.Box.Gate(ctx, q)
				if err != nil {
					return nil, nil, fmt.Errorf("the gate of %s@%s against %s: %w", p.ID, v.Version, a.Version, err)
				}
				c := index.Compat{Release: a.Version, Status: index.GatePassed, Checked: now.UTC().Truncate(time.Second)}
				for _, cl := range g.Clauses {
					switch {
					case cl.Outcome == launch.OutcomeDeny:
						c.Status = index.Incompatible
						denied = append(denied, fmt.Sprintf("the release %s denies it by check %d %s: %s", a.Version, cl.Check, cl.Clause, cl.Reason))
					case cl.Outcome == launch.OutcomeNotEvaluated && !listed: // ADR-060 decision 17
						say(r.Caller, "%s@%s on %s: check %d %s is not evaluated: %s", p.ID, v.Version, a.Version, cl.Check, cl.Clause, cl.Reason)
					}
				}
				got.Compat = append(got.Compat, c)
			}
			admitted := slices.ContainsFunc(got.Compat, func(c index.Compat) bool { return c.Status == index.GatePassed })
			for _, why := range denied {
				finding(checkGate, listed || admitted, "%s", why)
			}
			out[p.ID+"@"+v.Version] = got
		}
	}
	return out, ds, nil
}

// listedBefore reports whether before, the entry of p in the document before, lists the version v as
// one to install, and whether nothing changed of what the entry says of the plugin and of v.
func listedBefore(before *index.Plugin, p index.Plugin, v index.Release) (listed, same bool) {
	if before == nil {
		return false, false
	}
	i := slices.IndexFunc(before.Versions, func(b index.Release) bool { return b.Version == v.Version && b.Yanked == "" })
	if i < 0 { // one that was taken down was never read, so it is read once it comes back
		return false, false
	}
	stated := func(p index.Plugin, v index.Release) string {
		p.Versions, v.Compat = nil, nil
		return shown([]any{p, v})
	}
	return true, stated(*before, before.Versions[i]) == stated(p, v)
}

// keysBefore are the keys that prev records of the publisher of p: in the entry of p, and for a new
// entry in another of the publisher, nil for none.
func keysBefore(prev *index.Document, p index.Plugin) []string {
	var keys []string
	for _, q := range prev.Plugins {
		if q.ID == p.ID {
			return q.Publisher.Keys
		}
		if q.Publisher.ID == p.Publisher.ID && keys == nil {
			keys = q.Publisher.Keys
		}
	}
	return keys
}

// shown is v as JSON in one form, the keys of each object sorted.
func shown(v any) string {
	b, err := json.Marshal(v)
	var plain any
	if err == nil {
		err = json.Unmarshal(b, &plain)
	}
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err = cmp.Or(err, enc.Encode(plain)); err != nil {
		return err.Error()
	}
	return strings.TrimSpace(out.String())
}

// artifact holds the version v of p, read as in and o, to its entry: what plugin.yaml says, the
// signature by a key of the publisher, the attestation and its subject, the layers, which carry no
// plugin of the dashboard server, and what a person reviews. The first error is one that leaves the
// rest unread.
func (l Library) artifact(ctx context.Context, c def.Caller, p index.Plugin, v index.Release, newest bool, in def.Inspected, o opened, finding report) (index.Found, error) {
	for _, why := range misstated(p, v, newest, o.file) {
		finding(checkManifest, false, "%s", why)
	}
	key, why, err := l.publisherKey(ctx, p, o)
	if err != nil {
		return index.Found{}, err
	}
	if key == nil {
		finding(checkSignature, false, "%s", why)
	} else if err := attests(ctx, v, o, key, finding); err != nil {
		return index.Found{}, err
	}
	files := map[string][]byte{} // by layer and path
	if ld := layer(o.m, layerContent); ld != nil {
		fs, err := contentOf(ctx, o.src, *ld, o.pluginYAML)
		if err != nil {
			return index.Found{}, err
		}
		for name, b := range fs {
			files["content/"+name] = b
		}
	}
	b, err := fetchLayer(ctx, o.src, o.m, layerFixtures)
	if err == nil && b != nil {
		err = layers.Untar(b, func(name string, data []byte) error { files["fixtures/"+name] = data; return nil })
	}
	if err != nil {
		return index.Found{}, err
	}
	got := index.Found{Content: in.Content}
	for name, b := range files {
		if strings.HasPrefix(name, "fixtures/") && path.Base(name) == "plugin.json" { // the lint finds one in the content
			finding(index.RuleDashboard, false, "carries %s, a plugin of the dashboard server, which no artifact carries", name)
		}
		if toolText(b) {
			got.ToolText = append(got.ToolText, name)
			if at := path.Dir(name) + "/LICENSE"; path.Base(name) == "tool-list.json" && strings.TrimSpace(string(files[at])) == "" {
				finding(index.RuleToolText, false, "carries in %s what a server says of its tools, and no %s with the text of the licence of that server", name, at)
			}
		}
	}
	slices.Sort(got.ToolText)
	for _, r := range in.Rows {
		if r.Plugin == toolPlugin {
			finding(checkReview, true, "the row %s of %s offers %q: a reviewer signs off this list (07-c4-plugin-sdk.md section 9)", r.ID, toolPlugin, r.Config["allow"])
		}
	}
	reserved := reservedOwner(p.ID)
	if len(o.Runtimes) == 0 && (key != nil || !reserved) {
		if reserved {
			ctx = l.replayArtifact(ctx, o.src, o.d)
		}
		bundle, err := fetchLayer(ctx, o.src, o.m, layerBundle)
		if err != nil {
			return index.Found{}, err
		}
		files["plugin.yaml"], files["bundle.yaml"] = o.file, bundle
		if err := l.replay(ctx, c, p.ID+"@"+v.Version, files, finding); err != nil {
			return index.Found{}, err
		}
	}
	return got, nil
}

// replay runs the scenario of a pack on the files of its artifact, which hold no code (07-c4-plugin-sdk.md
// section 9, "Index"). An aiopsctl that does not carry it says so and refuses nothing.
func (l Library) replay(ctx context.Context, c def.Caller, what string, files map[string][]byte, finding report) error {
	var m struct {
		Requires struct{ Definitions map[string][]string }
	}
	if err := yaml.Unmarshal(files["plugin.yaml"], &m); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "aiops-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, b := range files {
		f := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o700), os.WriteFile(f, b, 0o600)); err != nil {
			return err
		}
	}
	name := scenarioOf(m.Requires.Definitions)
	rep, err := l.Box.Scenario(ctx, launch.ScenarioRequest{Dir: dir, Name: name})
	switch {
	case errors.Is(err, launch.ErrNotCarried):
		say(c, "%s: the %s scenario is not evaluated: %v", what, name, err)
	case errors.Is(err, def.ErrRefused):
		finding(checkScenario, false, "the %s scenario fails: %v", name, err)
	case err != nil:
		return err
	default:
		for _, f := range rep.Failures {
			finding(checkScenario, false, "the %s scenario fails: %s", name, f)
		}
	}
	return nil
}

// misstated says what the entry p says of its version v that file, the plugin.yaml of the artifact,
// does not, and what no entry may bring. The lint judges the entry, so an entry that says less than the artifact passes nothing.
func misstated(p index.Plugin, v index.Release, newest bool, file []byte) []string {
	var m struct {
		Title, Description, Source, License string
		Support                             *index.Support
		Runtimes                            []string
		Requires                            any
		Integrates                          []index.Integration
		Registers                           []struct{ Key string }
		Capabilities                        struct{ Secrets []string }
	}
	if err := yaml.Unmarshal(file, &m); err != nil {
		return []string{fmt.Sprintf("plugin.yaml: %v", err)}
	}
	type said struct {
		field         string
		entry, plugin any
	}
	fields := []said{{"license", v.License, m.License}, {"runtimes", append([]string{}, v.Runtimes...), append([]string{}, m.Runtimes...)},
		{"requires", v.Requires, m.Requires}, {"integrates", append([]index.Integration{}, v.Integrates...), append([]index.Integration{}, m.Integrates...)}}
	if newest { // the texts of an entry are those of its newest version (ADR-067 decision 13)
		fields = append(fields, said{"title", p.Title, m.Title}, said{"description", p.Description, m.Description}, said{"source", p.Source, m.Source}, said{"support", p.Support, m.Support})
	}
	var out []string
	// The gate, which each artifact passes here, holds the rest of ADR-051 decision 10. This is a lint, as in
	// step 1 of plugin check.
	if len(m.Capabilities.Secrets) > 0 && slices.ContainsFunc(m.Registers, func(k struct{ Key string }) bool { return k.Key == launch.Fenced }) {
		out = append(out, "plugin.yaml registers with "+launch.Fenced+" and declares capabilities.secrets, which no departure from its contract explains")
	}
	for _, f := range fields {
		if a, b := shown(f.entry), shown(f.plugin); a != b {
			out = append(out, fmt.Sprintf("the entry states %s %s, and plugin.yaml of the artifact %s", f.field, a, b))
		}
	}
	return out
}

// publisherKey returns the key of publisher.keys that signed the artifact, or why there is none.
// Under a reserved owner it is the release key that this binary carries, as for install
// (ADR-067 decision 20).
func (l Library) publisherKey(ctx context.Context, p index.Plugin, o opened) (*ecdsa.PublicKey, string, error) {
	release := l.releaseKey(ctx)
	reserved := reservedOwner(p.ID)
	sigs, err := bundles(ctx, o.src, o.d, signURI)
	if err != nil {
		return nil, "", err
	}
	id := o.ID + "@" + o.Version
	for _, k := range p.Publisher.Keys {
		pub, _, err := signing.LoadPublicKey([]byte(k))
		if err != nil || reserved && (len(release) == 0 || !release[0].Pub.Equal(pub)) {
			continue
		}
		for _, b := range sigs {
			st, err := signing.VerifyStatement(pub, b, mustDecode(o.d.Digest.Encoded()))
			if name, pt := statementOf(st); err == nil && pt == signURI && (name == id || name == "") {
				return pub, "", nil
			}
		}
	}
	if reserved {
		owner, _, _ := strings.Cut(p.ID, "/")
		return nil, fmt.Sprintf("the owner %s is reserved: only the release key signs its artifacts, publisher.keys states it, and aiopsctl of a release carries it", owner), nil
	}
	return nil, fmt.Sprintf("no signature of %s verifies with a key of publisher.keys", o.d.Digest), nil
}

// attests holds the attestation of o to its subject, the artifact, and the attestations of the entry
// v to what the artifact carries and key verifies: each with the digest of its bundle and the level
// of its statement, the conformance attestation among them.
func attests(ctx context.Context, v index.Release, o opened, key *ecdsa.PublicKey, finding report) error {
	if _, _, err := attestation(ctx, o.src, o.d, key, o.ID+"@"+o.Version); err != nil {
		if ctx.Err() == nil {
			finding(checkAttestation, false, "%v", err)
		}
		return ctx.Err()
	}
	ms, err := referrers(ctx, o.src, o.d, signing.BundleType)
	if err != nil {
		return err
	}
	var carried []index.Attestation
	for _, m := range ms {
		l := layer(m.Manifest, signing.BundleType)
		if l == nil {
			continue
		}
		b, err := fetch(ctx, o.src, *l)
		if err != nil {
			return err
		}
		st, verr := signing.VerifyStatement(key, b, mustDecode(o.d.Digest.Encoded()))
		var s struct{ Predicate struct{ Level string } }
		if _, pt := statementOf(st); verr == nil && pt != signURI && json.Unmarshal(st, &s) == nil {
			carried = append(carried, index.Attestation{Type: pt, Digest: l.Digest.String(), Level: s.Predicate.Level})
		}
	}
	for _, a := range v.Attestations {
		if !slices.Contains(carried, a) {
			finding(checkAttestation, false, "the entry states the attestation %s, and what the artifact carries and the publisher signed is %s", shown(a), shown(carried))
		}
	}
	if !slices.ContainsFunc(v.Attestations, func(a index.Attestation) bool { return a.Type == attestationURI }) {
		finding(checkAttestation, false, "the entry does not state the conformance attestation of the artifact, which carries %s", shown(carried))
	}
	return nil
}

// toolText reports whether a file records what an MCP server says of its tools: the member
// inputSchema, an object, that the protocol gives every tool, in JSON, in YAML and, escaped, in the
// body of a recorded answer.
func toolText(b []byte) bool {
	return regexp.MustCompile(`(?m)inputSchema\\*["']?\s*:\s*?(\{|$)`).Match(b)
}
