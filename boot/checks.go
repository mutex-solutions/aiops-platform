// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The checks of S2a (ADR-060 decisions 14 to 17): 1, 2, 4, 5, 6 and 10, the signed and
// fake parts of check 7 and the installed-artifact clause of check 8; and of S2b, the
// clauses of checks 3 and 9 that need no connection (ADR-063 decisions 15 and 16). Each
// reads data only: manifests, served data, the statements, the records of install and
// trust.yaml.

// GateInput is what an entry point of the gate holds (ADR-060 decision 17). A field
// the entry point does not hold is zero, and the clauses that read it are the ones
// notEvaluated names for the entry.
type GateInput struct {
	Entry Entry
	// Mods is the module table, with the Go value of each plugin where the caller
	// links it. At boot and at every live generation it also holds the entry of each
	// locked remote plugin, where the table holds the proxy plugin (bootInput).
	Mods ModuleTable
	// Bindings are the binding maps and the required set: the release's with the
	// site's entries (Distribution.Bindings).
	Bindings DistManifest
	// Dist is the signed distribution manifest: the module table's manifests and
	// statements, its modules, packages, licences and serves. Nil where none is given,
	// and the clauses that read it are then not evaluated (notEvaluated).
	Dist *Distribution
	// Trusted is nil when boot trusts Dist, and otherwise says why not; check 5 then
	// denies every Go module (ADR-020 decision 12). BuiltIn is true when Dist is the
	// built-in record of a release binary (ADR-020 decision 13).
	Trusted error
	BuiltIn bool
	// ReleaseKey is the id of the release key that the binary carries, "" for none
	// (Release; ADR-060 decision 50).
	ReleaseKey string
	// Tie is, by plugin id of Dist, the module that the binary runs for it and the
	// result of the module tie (ADR-020 decision 12). Nil where no binary runs.
	Tie map[string]Tie
	// Trust is trust.yaml; nil where the entry point has none.
	Trust *Trust
	// Artifacts are the installed artifacts by plugin id.
	Artifacts map[string]Artifact
}

// Tie is the module that boot resolved from the build information for a plugin of
// the module table, and why it does not tie to the trusted manifest, nil when it does.
type Tie struct {
	Module GoModule
	Err    error
}

// Artifact is an installed artifact: the digest of its OCI manifest, from plugins.lock
// or for in-process code from the artifact.json that install kept (ADR-047 decision
// 18), the lock's content digest, what install kept and the record of the digest. Err
// says why the kept files or the record cannot be read (RuleKept, RuleRecord).
type Artifact struct {
	ID, Digest, Content string
	Kept                Kept
	Record              Record
	Err                 error
	// Locked is set where plugins.lock names the digest of the id: remote code or a
	// pack, which inserts no row of its own id (installedArtifact).
	Locked bool
}

// subject is what checks 1, 2, 4, 5, 6 and 10 read for a row: the plugin of the
// module table, or the installed artifact that inserted the row or holds its plugin.
type subject struct {
	id     string
	man    Manifest
	err    error  // the manifest is absent or malformed (check 1)
	raw    []byte // the manifest
	att    []byte // the statement, nil when there is none
	digest string // the digest a statement names: of raw, or of the artifact
	art    *Artifact
}

// clauseOf names the clause of a failure as notEvaluated keys it.
func clauseOf(f RowResult) string {
	switch f.Rule {
	case RuleSigner, RuleModule, RuleSignedClass, RuleFake, RuleInstalled, RuleMigrator:
		return strconv.Itoa(f.Check) + map[Rule]string{RuleSigner: " signer", RuleModule: " module",
			RuleSignedClass: " signed", RuleFake: " fake", RuleInstalled: " installed", RuleMigrator: " migrator"}[f.Rule]
	}
	return strconv.Itoa(f.Check)
}

// installedBundle returns the plugin id of the installed artifact whose bundle
// inserted r, or "": such a bundle is named by a plugin id (ADR-047 decision 5).
func installedBundle(r ComposedRow) string {
	o, _ := r.Provenance.Of(FieldID)
	if id, ok := strings.CutPrefix(o.Source, "bundle:"); ok && strings.Contains(id, "/") {
		return id
	}
	return ""
}

// servedDefinitions returns every served major of d, the kernel part first.
func servedDefinitions(d *Distribution) []ServedDefinition {
	if d == nil {
		return nil
	}
	out := []ServedDefinition{d.Serves.Kernel}
	for _, n := range slices.Sorted(maps.Keys(d.Serves.Definitions)) {
		out = append(out, d.Serves.Definitions[n]...)
	}
	return out
}

// signedOf returns the keys and hooks that served data puts in the signed class
// (ADR-060 decision 15).
func signedOf(d *Distribution) map[string]bool {
	out := map[string]bool{}
	for _, sd := range servedDefinitions(d) {
		for k, c := range sd.Classes {
			out[k] = out[k] || c.Consumer == "signed"
		}
		for h, sv := range sd.Hooks {
			out[h] = out[h] || sv.Access == "signed"
		}
	}
	return out
}

// subject returns the plugin id of the module table, or with artifact the installed
// artifact, as a subject, read once.
func (g *gate) subject(id string, artifact bool) *subject {
	key := id
	if artifact {
		key = "artifact " + id
	}
	if s, ok := g.subjects[key]; ok {
		return s
	}
	s := &subject{id: id}
	switch {
	case artifact:
		a, ok := g.in.Artifacts[id]
		if !ok {
			a.Err = fmt.Errorf("no artifact of %s is installed: plugins.lock names none and install kept none", id)
		}
		s.art, s.raw, s.att, s.digest, s.err = &a, a.Kept.Manifest, a.Record.Attestation, a.Digest, a.Err
	case g.in.Dist == nil:
		s.err = errors.New("no signed distribution manifest")
	default:
		p, ok := g.in.Dist.Plugins[id]
		s.raw, s.att, s.digest = p.Manifest, p.Attestation, digestOf(p.Manifest)
		if !ok {
			s.err = fmt.Errorf("plugin %s has no manifest in the signed distribution manifest", id)
		}
	}
	if s.err == nil {
		s.man, s.err = ReadManifest("plugin.yaml of "+id, s.raw, ManifestLenient)
	}
	if s.err == nil && s.man.ID != id { // an entry is the plugin of its key (07-c4-plugin-sdk.md:571)
		s.err = fmt.Errorf("it declares the id %s", s.man.ID)
	}
	g.subjects[key] = s
	return s
}

// remote reports whether the artifact installed under id is remote code, by how it is
// installed and not by what its manifest lists (remoteCode).
func (g *gate) remote(id string) bool {
	a, ok := g.in.Artifacts[id]
	_, err := remoteCode(id, a)
	return ok && err == nil
}

// checks returns the failures of one enabled row whose plugin resolved, on each of
// its subjects.
func (g *gate) checks(r ComposedRow) []RowResult {
	var out []RowResult
	f := func(check int, rule Rule, format string, a ...any) {
		out = append(out, g.fail(check, r.Row, rule, false, format, a...))
	}
	// Before the rebuild a row of the artifact's own in-process plugin has the artifact
	// as its one subject, and check 5 finds no module in the table (ADR-060 decision 17).
	art := installedBundle(r)
	if _, ok := g.in.Artifacts[r.Plugin]; art == "" && ok {
		art = r.Plugin // a row of an installed plugin that no artifact bundle inserted (ADR-020 decision 12)
	}
	// A remote artifact is no plugin of the module table and takes no rebuild: it is the
	// subject of its rows (08-profiles-roadmap-adrs.md:393; ADR-063 decision 12), and the
	// code that runs it, the entry of the proxy plugin, is their second subject, for the
	// module clause and the tie of check 5 and for check 10 alone (ADR-020 decision 32): its
	// versions and its stability are no clause of the row, and a manifest of it that does
	// not read leaves its attestation unjudged, which check 10 says.
	var subs, code []*subject
	switch e, built := g.in.Mods[r.Plugin]; {
	case built && e.Runs == "" || art != r.Plugin:
		subs = append(subs, g.subject(r.Plugin, false))
	case e.Runs != "":
		code = append(code, g.subject(e.Runs, false))
	case !g.remote(art):
		f(CheckTrust, RuleModule, "row %q: plugin %s is not in the module table the binary runs: its module takes a rebuild", r.ID, r.Plugin)
	}
	if art != "" {
		subs = append(subs, g.subject(art, true))
	}
	for _, s := range code {
		what := "plugin " + s.id
		out = append(out, g.trust(r, s, what)...)
		if s.err != nil {
			f(CheckAttestation, RuleAttestation, "row %q: %s: its manifest, which its attestation names, does not read: %v", r.ID, what, s.err)
			continue
		}
		out = append(out, g.attested(r, s, what)...)
	}
	for _, s := range subs {
		what := "plugin " + s.id
		if s.art != nil {
			what = "the installed artifact " + s.id
		}
		if s.art != nil && s.art.Err != nil {
			f(CheckTrust, artRule(s.art.Err), "row %q: %s: %v", r.ID, what, s.art.Err)
			continue
		}
		out = append(out, g.trust(r, s, what)...)
		if s.err != nil {
			f(CheckManifest, RuleManifest, "row %q: the manifest of %s: %v", r.ID, what, s.err)
			continue
		}
		out = append(out, g.versions(r, s, what)...)
		out = append(out, g.durableClauses(r, s, what)...)
		out = append(out, g.remoteClauses(r, s, what)...)
		if rank(s.man.Stability) < rank(g.min) {
			f(CheckStability, RuleStability, "row %q: %s is %s, below the profile's minStability %s", r.ID, what, s.man.Stability, g.min)
		}
		if s.art == nil && s.att == nil && art == r.Plugin && s.id == r.Plugin {
			continue // the install record of the plugin's artifact is its attestation (ADR-020 decision 10)
		}
		out = append(out, g.attested(r, s, what)...)
	}
	if subs[0].err == nil {
		out = append(out, g.signedUse(r, subs)...)
		for _, why := range reaches(subs[0].man) {
			f(CheckKeyHookClass, RuleReach, "row %q: plugin %s %s", r.ID, r.Plugin, why)
		}
	}
	// Each remote plugin runs under the entry of the proxy, and the origin of its row, which
	// the loader takes from the group, tells which it is (ADR-064 decision 3).
	if g.remote(r.Plugin) && installedBundle(r) != r.Plugin {
		_, group, _ := strings.Cut(r.Plugin, "/")
		f(CheckLayerRules, RuleInstalled, "row %q: %s is a locked remote plugin, whose one row is the one that its own bundle inserts, under the group %q (ADR-064 decision 3)",
			r.ID, r.Plugin, group)
	}
	for _, b := range g.faults {
		f(b.check, b.rule, "row %q: %s", r.ID, b.why)
	}
	// A denial of a remote row by check 5 or 10 mounts no proxy and stops no process, so
	// where a unit may run, at boot, in a live generation and in profile render, it says
	// so and names the command that stops it, in words of this code alone (ADR-020
	// decisions 32 and 40; ADR-061 decision 52, its note of 2026-12-07).
	if (len(code) > 0 || g.remote(art)) && (g.in.Entry == EntryBoot || g.in.Entry == EntryRender) {
		for i, x := range out {
			if x.Check == CheckTrust || x.Check == CheckAttestation {
				out[i].Reason += `: its unit may still run: run "aiopsctl plugin disable ` + r.ID + `"`
			}
		}
	}
	return out
}

// artRule is the rule of check 5 that an installed artifact which cannot be read
// breaks: its kept files, its record, or else its signer.
func artRule(err error) Rule {
	var e *Error
	if errors.As(err, &e) && (e.Rule == RuleKept || e.Rule == RuleRecord) {
		return e.Rule
	}
	return RuleSigner
}

// rank orders the stabilities, experimental < preview < ga; "" is below all, so a
// profile without minStability sets no minimum (07-c4-plugin-sdk.md:93, :127).
func rank(s string) int { return slices.Index([]string{"", "experimental", "preview", "ga"}, s) }

// versions is check 1 past the reader and check 2 for one subject.
func (g *gate) versions(r ComposedRow, s *subject, what string) []RowResult {
	var out []RowResult
	f := func(check int, rule Rule, format string, a ...any) {
		out = append(out, g.fail(check, r.Row, rule, false, "row %q: %s: "+format, append([]any{r.ID, what}, a...)...))
	}
	serves := Serves{}
	if g.in.Dist != nil {
		serves = g.in.Dist.Serves
	}
	q := s.man.Requires
	if slices.Contains(s.man.Runtimes, "wasm") {
		f(CheckManifest, RuleAuthorAPI, "runtimes lists wasm, a runtime this schema version does not serve (ADR-060 decision 58)")
	}
	if slices.Contains(s.man.Runtimes, "inproc") && slices.Contains(s.man.Runtimes, "remote") {
		f(CheckManifest, RuleAuthorAPI, "runtimes lists inproc and remote together, a pair that no step serves yet (ADR-048 decision 45)")
	}
	if !hasSchemaSettingsAPI(serves.PluginAPI) && schemaHasSettings(s.man.ConfigSchema) {
		f(CheckManifest, RuleAuthorAPI, "%s", schemaSettingsAPIReq)
	} else if q.PluginAPI != "" && !authorAPIServed(q.PluginAPI, serves.PluginAPI) {
		f(CheckManifest, RuleAuthorAPI, "requires.pluginApi %s is not the author API %s that the distribution serves", q.PluginAPI, serves.PluginAPI)
	}
	for _, name := range slices.Sorted(maps.Keys(q.Definitions)) {
		for _, v := range q.Definitions[name] {
			i := slices.IndexFunc(serves.Definitions[name], func(sd ServedDefinition) bool { return minorServed(v, sd.Version, sd.CompatibleFrom) })
			if i < 0 {
				f(CheckDefinitions, RuleUnserved, "requires %s %s, and the distribution serves %s", name, v, servedList(serves.Definitions[name]))
			} else if dep := serves.Definitions[name][i].Deprecated; dep != nil {
				g.warns = append(g.warns, RowResult{Check: CheckDefinitions, Row: r.ID, Status: StatusPass, Rule: RuleDeprecated,
					Reason: fmt.Sprintf("row %q: %s: requires %s %s, of a major deprecated since %s and removed not before %s; its successor is %s",
						r.ID, what, name, v, dep["since"], dep["removeNotBefore"], dep["successor"])})
			}
		}
	}
	return out
}

// remoteClauses are the clauses of checks 3 and 9 that need no connection, on a subject
// whose manifest lists the runtime remote (ADR-063 decisions 16 and 46): the majors of
// requires.remoteProtocol against those that the distribution serves, and the
// clause on a profile of several tenants (ADR-065 decisions 5 and 17), and the
// contribution-set clause by the table of ADR-048 decision 39, which admits a uses entry
// that registers lists too (ADR-048 decision 46), and of durable the three kinds that
// follow the scope of the row (ADR-064 decision 26), each where uses holds its key.
func (g *gate) remoteClauses(r ComposedRow, s *subject, what string) []RowResult {
	m := s.man
	if !slices.Contains(m.Runtimes, "remote") {
		return nil
	}
	var out []RowResult
	f := func(check int, rule Rule, format string, a ...any) {
		out = append(out, g.fail(check, r.Row, rule, false, "row %q: %s: "+format, append([]any{r.ID, what}, a...)...))
	}
	var served []int
	if g.in.Dist != nil {
		served = g.in.Dist.Serves.RemoteProtocol
	}
	if !slices.ContainsFunc(m.Requires.RemoteProtocol, func(n int) bool { return slices.Contains(served, n) }) {
		f(CheckRemoteProto, RuleRemoteMajors, "requires.remoteProtocol %v shares no major with the majors %v that the distribution serves (ADR-063 decision 46)",
			m.Requires.RemoteProtocol, served)
	}
	if g.multi {
		f(CheckRemoteScope, RuleRemoteScope, "it runs as one instance at process scope, whatever scope its manifest lists, and the profile says multiTenant: true: "+
			"one instance per tenant is S4b (ADR-065 decision 5)")
	}
	const c, rule = CheckRemoteScope, RuleContribution
	for _, k := range m.Provides {
		f(c, rule, "provides %s: remote code provides no key (07-c4-plugin-sdk.md:1115)", k.Key)
	}
	for _, k := range m.Registers {
		if sd, _ := g.servedKey(k.Key, k.Major); !sd.Contrib() {
			f(c, rule, "registers %s at major %d, which is no key of a served definition marked contrib (ADR-048 decision 39)", k.Key, k.Major)
		}
	}
	// A hooks entry names no major, so the mark of its hook is read at each served major
	// that holds a version that requires.definitions names, as the handshake reads it at
	// the major of a listener (decided under the owner's delegation of 2026-12-05).
	var required []ServedDefinition
	if g.in.Dist != nil {
		for name, sds := range g.in.Dist.Serves.Definitions {
			required = append(required, slices.DeleteFunc(slices.Clone(sds), func(sd ServedDefinition) bool { return !requiredAt(m, name, sd) })...)
		}
	}
	// What the proxy builds no value for is denied here, or the row would be FAILED once it is admitted:
	// a stage that its hook does not have, and an "as" that no callback of the release has.
	for _, h := range m.Hooks {
		var stages []string
		for _, sd := range required {
			if sv := sd.Hooks[h.Hook]; sv.remote() {
				stages = append(stages, sv.Stages...)
			}
		}
		switch {
		case stages == nil:
			f(c, rule, "listens on %s, which serves does not mark remote at a version that requires.definitions names (ADR-048 decision 39)", h.Hook)
		case !slices.Contains(stages, h.Stage):
			f(c, rule, "listens on %s at stage %s, and its stages are %v", h.Hook, h.Stage, stages)
		}
	}
	for _, u := range m.Uses {
		switch sd, class := g.servedKey(u.Key, u.Major); {
		case strings.HasSuffix(u.Key, ".Bound"):
			f(c, rule, "uses %s, a bound view (ADR-048 decision 39)", u.Key)
		case class.Consumer == "bound" || class.Consumer == "signed":
			f(c, rule, "uses %s, of the consumer class %s, whatever the mark of its definition (ADR-048 decision 39)", u.Key, class.Consumer)
		case slices.Contains(m.Registers, ManifestKey{u.Key, u.Major}): // judged as a registration (ADR-048 decision 46)
		case !sd.Callback():
			f(c, rule, "uses %s at major %d, which is no key of a served definition marked callback (ADR-048 decision 39)", u.Key, u.Major)
		case u.As == "need" && inSet(u.Key, "metrics", "tracer"), u.As == "want" && class.Provider == "bound":
			f(c, rule, "uses %s as %s: metrics and tracer, which the proxy answers, are wanted alone, and a provider-bound key is needed alone (ADR-064 decision 39)", u.Key, u.As)
		}
	}
	schema, entries := durableEntries(m.Durable)
	if schema != nil {
		entries = append(entries, durableEntry{kind: "schema"})
	}
	for _, e := range entries {
		if !scopedKind(e.kind) {
			f(c, rule, "durable holds %s: remote code declares a kv prefix, a blob prefix and a secret scope alone (ADR-064 decision 26)", strings.TrimSpace(e.kind+" "+e.name))
		}
	}
	for _, u := range m.Uses {
		if kind := scopedKindOf(u.Key); kind != "" && !slices.ContainsFunc(entries, func(e durableEntry) bool { return e.kind == kind }) {
			f(c, rule, "uses %s, and durable holds no %s: remote code declares the state that it keeps, or a purge finds none on record (ADR-048, its note of 2026-12-23)", u.Key, kind)
		}
	}
	return out
}

// requiredAt reports whether requires.definitions of m names a version of the definition
// name that its served major sd holds, by the minor rule of check 2.
func requiredAt(m Manifest, name string, sd ServedDefinition) bool {
	return slices.ContainsFunc(m.Requires.Definitions[name], func(v string) bool { return minorServed(v, sd.Version, sd.CompatibleFrom) })
}

// servedKey returns the served major that declares key at major, and the class of key
// there; the zero values for none. The kernel part declares its keys at no major and
// carries no mark: they belong to pluginApi (ADR-044 decision 35).
func (g *gate) servedKey(key string, major int) (ServedDefinition, KeyClass) {
	for _, sd := range servedDefinitions(g.in.Dist) {
		m, _, versioned := majorMinor(sd.Version)
		if c, ok := sd.Classes[key]; ok && (!versioned || m == major) {
			return sd, c
		}
	}
	return ServedDefinition{}, KeyClass{}
}

// authorAPIServed applies the minor rule without the definitions' compatibleFrom.
// The 0.7 config schema annotations are additive to 0.6 (ADR-073 decision 14).
func authorAPIServed(need, served string) bool {
	return minorServed(need, served, "") || need == "0.6" && served == "0.7"
}

// minorServed is the minor rule of check 2 (08-profiles-roadmap-adrs.md:498): the same
// major; on a stable major a served minor at least the one needed; at major 0 the same
// minor, or one from compatibleFrom up to the served minor.
func minorServed(need, served, from string) bool {
	nM, nm, _ := majorMinor(need)
	sM, sm, ok := majorMinor(served)
	fM, fm, hasFrom := majorMinor(from)
	switch {
	case !ok || nM != sM:
		return false
	case nM > 0:
		return sm >= nm
	}
	return nm == sm || hasFrom && fM == 0 && fm <= nm && nm <= sm
}

func servedList(sds []ServedDefinition) string {
	var vs []string
	for _, sd := range sds {
		vs = append(vs, sd.Version)
	}
	return "[" + strings.Join(vs, ", ") + "]"
}

// trust is check 5 for one subject: a plugin of the module table passes through the
// signer of the trusted manifest, and its module must tie to that manifest (ADR-020
// decisions 12 and 13); an installed artifact needs its kept files to match the
// digest and a signer that trust.yaml lists for its id and runtimes, or allowUnsigned,
// which covers no remote code (ADR-020 decisions 6, 8 and 45; ADR-047 decision 18), and
// one with no module whose id is under a reserved owner, which no entry of trust.yaml
// names, needs the release key the binary carries as its signer (ADR-048 decision 14):
// remote code passes with it (ADR-020 decision 38), and so does a data pack under contrib/,
// while the release pipeline signs no pack under aiops/ (ADR-020 decision 49; ADR-067
// decision 20). An artifact that came
// through an index needs that index in trust.yaml, with a pattern that covers its id, and
// every attestation that the index and the entries of its signer require (ADR-067
// decision 19).
func (g *gate) trust(r ComposedRow, s *subject, what string) []RowResult {
	var out []RowResult
	f := func(rule Rule, format string, a ...any) {
		out = append(out, g.fail(CheckTrust, r.Row, rule, false, "row %q: %s: "+format, append([]any{r.ID, what}, a...)...))
	}
	in := g.in
	if s.art == nil {
		switch t := in.Tie[s.id]; {
		case in.Trusted != nil:
			f(RuleModule, "every Go module is absent from a trusted distribution manifest: %v", in.Trusted)
		case !g.inDist(s.id):
			f(RuleModule, "its module is absent from the trusted distribution manifest")
		case t.Err != nil:
			f(RuleModule, "%v", t.Err)
		}
		return out
	}
	a, man := s.art, s.man
	if a.Content != a.Kept.Content {
		f(RuleKept, "the content kept hashes to %q and plugins.lock names %q (ADR-047 decision 18)", a.Kept.Content, a.Content)
	}
	if rec := a.Record; s.err == nil && (rec.ID != man.ID || rec.Version != man.Version || !slices.Equal(rec.Runtimes, man.Runtimes)) {
		f(RuleRecord, "the record of %s vouches for %s@%s %v, and the kept manifest is %s@%s %v", a.Digest, rec.ID, rec.Version, rec.Runtimes, man.ID, man.Version, man.Runtimes)
	}
	owner, _, _ := strings.Cut(s.id, "/")
	reserved := a.Record.Module == nil && (owner == "aiops" || owner == "contrib")
	listed := a.Record.Signer == Unsigned && in.Trust != nil && slices.Contains(in.Trust.AllowUnsigned, s.id)
	remote := slices.Contains(man.Runtimes, "remote") || slices.Contains(a.Record.Runtimes, "remote")
	switch {
	case reserved && (in.ReleaseKey == "" || a.Record.Signer != in.ReleaseKey):
		f(RuleSigner, "it has no module, its id is under the reserved owner %s, and its signer %s is not the release key the binary carries (ADR-048 decision 14)", owner, a.Record.Signer)
	case reserved && (remote || owner == "contrib"): // signed by the release key, which no entry of trust.yaml can name (ADR-020 decisions 38 and 49)
	case reserved:
		f(RuleSigner, "it is a pack and its id is under aiops/, where the release key signs remote code and no pack (ADR-067 decision 20)")
	case listed && remote:
		f(RuleSigner, "no verified signer is recorded beside %s, and allowUnsigned, which lists %s, does not cover remote code (ADR-020 decision 45)", a.Digest, s.id)
	case listed:
	case a.Record.Signer == Unsigned:
		f(RuleSigner, "no verified signer is recorded beside %s, and allowUnsigned does not list %s", a.Digest, s.id)
	case len(g.covering(s.id, a.Record.Signer, man.Runtimes)) == 0:
		f(RuleSigner, "its signer %s is outside trust.yaml for %s and the runtimes %v", a.Record.Signer, s.id, man.Runtimes)
	}
	required := map[string][]string{} // who requires, by predicate type
	require := func(who string, types []string) {
		for _, t := range types {
			required[t] = append(required[t], who)
		}
	}
	for _, e := range g.covering(s.id, a.Record.Signer, man.Runtimes) {
		require("signer "+e.KeyID, e.RequireAttestations)
	}
	if name := a.Record.Index; name != "" {
		var x TrustIndex
		listed := false
		if in.Trust != nil {
			x, listed = in.Trust.index(name)
		}
		switch {
		case !listed:
			f(RuleIndex, "it came through the index %s, which indexes of trust.yaml does not name", name)
		case !matches(x.IDs, s.id):
			f(RuleIndex, "it came through the index %s, which trust.yaml lets list %v and not %s", name, x.IDs, s.id)
		}
		require("the index "+name, x.RequireAttestations)
	}
	for _, t := range slices.Sorted(maps.Keys(required)) {
		if !slices.Contains(a.Record.attested(), t) {
			f(RuleRequired, "its record holds no verified attestation %s, which %s requires in trust.yaml", t, strings.Join(slices.Compact(required[t]), " and "))
		}
	}
	if m := a.Record.Module; m != nil && in.Dist != nil && !slices.ContainsFunc(in.Dist.Modules, func(d DistModule) bool { return d.GoModule == *m && d.Replace == nil }) {
		f(RuleModule, "it pins %s %s, which the trusted distribution manifest does not list", m.Path, m.Version)
	}
	return out
}

// attested returns the predicate types that the record holds as verified with the key of
// its signer. An artifact that allowUnsigned admitted has none, since the statement beside
// its record is signed by nobody (ADR-020 decision 8).
func (r Record) attested() []string {
	if r.Signer == Unsigned || r.Attestation == nil {
		return nil
	}
	return append([]string{AttestationType}, r.Attestations...)
}

// inDist reports whether the module table of the signed manifest lists id.
func (g *gate) inDist(id string) bool {
	if g.in.Dist == nil {
		return false
	}
	_, ok := g.in.Dist.Plugins[id]
	return ok
}

// covering returns the signers of trust.yaml with key id key that cover the plugin id
// and every runtime (ADR-020 decision 6).
func (g *gate) covering(id, key string, runtimes []string) []TrustSigner {
	var out []TrustSigner
	if g.in.Trust == nil {
		return nil
	}
	for _, s := range g.in.Trust.Signers {
		if s.KeyID == key && matches(s.IDs, id) && !slices.ContainsFunc(runtimes, func(rt string) bool { return !slices.Contains(s.Runtimes, rt) }) {
			out = append(out, s)
		}
	}
	return out
}

// signedUse is the signed part of check 7 (ADR-020 decision 7): a row that provides or
// uses a key, or listens on a hook, of the signed class passes when its plugin is
// first-party, or belongs to an installed artifact whose signer has a covering entry
// that names the key, for in-process code only, or the hook. A hook marked raw is of that class
// for a listener of an artifact that lists the runtime remote, and for no other (ADR-020 decision
// 44).
func (g *gate) signedUse(r ComposedRow, subs []*subject) []RowResult {
	m, a := subs[0].man, subs[len(subs)-1] // the row's plugin, and its installed artifact
	var names []string
	for _, k := range m.Provides {
		names = append(names, k.Key)
	}
	for _, u := range m.Uses {
		names = append(names, u.Key)
	}
	key := len(names)
	for _, h := range m.Hooks {
		names = append(names, h.Hook)
	}
	var out []RowResult
	for i, n := range names {
		raw := i >= key && slices.Contains(a.man.Runtimes, "remote") &&
			slices.ContainsFunc(servedDefinitions(g.in.Dist), func(sd ServedDefinition) bool { return sd.Hooks[n].Remote == "raw" })
		if !g.signed[n] && !raw || strings.HasPrefix(r.Plugin, "aiops/") {
			continue
		}
		trusted := false
		if a.art != nil && a.art.Err == nil && a.id == r.Plugin {
			for _, s := range g.covering(r.Plugin, a.art.Record.Signer, a.man.Runtimes) {
				trusted = trusted || slices.Contains(s.Signed, n) && (i >= key || slices.Contains(a.man.Runtimes, "inproc"))
			}
		}
		if !trusted {
			out = append(out, g.fail(CheckKeyHookClass, r.Row, RuleSignedClass, false,
				"row %q uses %s of the signed class, and plugin %s is neither first-party nor of an installed artifact whose signer trust.yaml trusts for it", r.ID, n, r.Plugin))
		}
	}
	return out
}

// reaches says by what a contributor to launch.Fenced would reach the network: the clause of check 7
// on it, which step 1 of plugin check has too. It is a rule of that definition alone.
func reaches(m Manifest) (out []string) {
	if !slices.ContainsFunc(m.Registers, func(k ManifestKey) bool { return k.Key == launch.Fenced }) {
		return nil
	}
	if slices.ContainsFunc(m.Uses, func(u ManifestUse) bool { return u.Key == "dialer" }) {
		out = append(out, "registers with "+launch.Fenced+" and uses dialer: such a plugin reaches the network by a sidecar of its own row alone (ADR-051 decision 10)")
	}
	if slices.Contains(m.Runtimes, "remote") && m.Capabilities != nil && len(m.Capabilities.Network) > 0 {
		out = append(out, "registers with "+launch.Fenced+", runs remote and declares capabilities.network, which such a plugin has none of (ADR-051 decision 10)")
	}
	return out
}

type binaryFault struct {
	check int
	rule  Rule
	why   string
}

// binaryFaults are the denials of every row of the module table that the signed
// manifest decides for the whole binary: a fake or sdk/testkit package in its package
// graph (check 7; ADR-060 decision 58), and a module whose detected licence is outside
// the L7 allow-list and not accepted, or an acceptance in the release (check 6;
// 08-profiles-roadmap-adrs.md:1337, :1346).
func (g *gate) binaryFaults() []binaryFault {
	d := g.in.Dist
	if d == nil {
		return nil
	}
	var out []binaryFault
	for _, p := range d.Packages {
		if seg := strings.Split(p, "/"); slices.Contains(seg, "fake") || strings.Contains(p, "/sdk/testkit") {
			out = append(out, binaryFault{CheckKeyHookClass, RuleFake, "the binary links " + p + ", a fake or sdk/testkit package (ADR-060 decision 58)"})
			break
		}
	}
	for _, m := range d.Modules {
		if !Licensed(m.Licence, d.AcceptLicenses) {
			out = append(out, binaryFault{CheckLicence, RuleLicence, fmt.Sprintf("module %s is under %s, outside the L7 allow-list and not in acceptLicenses", m.Path, m.Licence)})
			break
		}
	}
	if g.in.BuiltIn && len(d.AcceptLicenses) > 0 {
		out = append(out, binaryFault{CheckLicence, RuleLicence, "the release records acceptLicenses " + strings.Join(d.AcceptLicenses, ", ") + ", and the release takes no acceptance (L16)"})
	}
	// Check 7 durable clauses that read the distribution: two modules whose derived names
	// are equal, and a schema entry with a migrator for a plugin outside the allowed set
	// of jobs (ADR-064 decisions 26 and 27).
	ids := slices.Sorted(maps.Keys(d.Plugins))
	out = append(out, durableNameFaults(ids, DurableName)...)
	for _, id := range ids {
		// The subject is read once for the gate, and a manifest that does not read declares none.
		if schema, _ := durableEntries(g.subject(id, false).man.Durable); schema != nil && schema.migrator && !inSet(id, g.provider["jobs"]...) {
			out = append(out, binaryFault{CheckKeyHookClass, RuleMigrator,
				fmt.Sprintf("plugin %q has a schema entry with a migrator and is not in the allowed set of jobs [%s]", id, quoted(g.provider["jobs"]))})
		}
	}
	return out
}

// durableNameFaults refuses two modules of a distribution whose derived durable names
// are equal (ADR-064 decision 26). derive is DurableName in production.
func durableNameFaults(ids []string, derive func(string) (string, error)) []binaryFault {
	var out []binaryFault
	byName := map[string]string{}
	for _, id := range ids {
		name, err := derive(id)
		if err != nil {
			continue
		}
		if prev, ok := byName[name]; ok && prev != id {
			out = append(out, binaryFault{CheckKeyHookClass, RuleDurableName,
				fmt.Sprintf("plugins %q and %q of the distribution derive the same durable name %q", prev, id, name)})
		} else {
			byName[name] = id
		}
	}
	return out
}

// scopedKind reports whether a namespace of the durable kind belongs to the scope of the
// row, and not to its plugin: the kinds that an instantiable plugin and remote code may
// declare (ADR-064 decision 26).
func scopedKind(kind string) bool { return kind == "kv" || kind == "blob" || kind == "secretScope" }

// scopedKindOf is that kind for the key through which a plugin keeps such state, "" for any
// other key.
func scopedKindOf(key string) string {
	switch key {
	case "kv", "blob":
		return key
	case "secrets":
		return "secretScope"
	}
	return ""
}

// durableClauses are the clauses of gate check 1 that read the durable entries of one
// in-process manifest, and that of check 7 on a migrator (ADR-064 decisions 26 and 27;
// ADR-048 addition of 2026-12-19). Those of a manifest of remote code alone are check 9's
// (remoteClauses).
func (g *gate) durableClauses(r ComposedRow, s *subject, what string) []RowResult {
	if slices.Equal(s.man.Runtimes, []string{"remote"}) {
		return nil
	}
	var out []RowResult
	f := func(rule Rule, format string, a ...any) {
		out = append(out, g.fail(CheckManifest, r.Row, rule, false, "row %q: %s: "+format, append([]any{r.ID, what}, a...)...))
	}
	name, err := DurableName(s.man.ID)
	if err != nil {
		f(RuleDurable, "derived schema name: %v", err)
		return out
	}
	schema, entries := durableEntries(s.man.Durable)
	if schema != nil {
		for _, key := range []string{"events", "audit"} {
			if fixed, _ := DefinitionOwnedNamespace(key); name == fixed {
				f(RuleDurable, "derived schema name %q equals the name of the definition-owned namespace of %s", name, key)
			}
		}
		for i, m := range schema.migrations {
			if m.version != int64(i+1) {
				f(RuleDurable, "schema migration versions are not contiguous from 1 (entry %d has version %d)", i+1, m.version)
				break
			}
			if m.kind != "expand" && m.kind != "contract" {
				f(RuleDurable, "schema migration %d has no expand or contract mark", m.version)
				break
			}
			if m.kind == "contract" {
				f(RuleDurable, "contract migration %d is refused at S3", m.version)
				break
			}
		}
		if !hexRE.MatchString(schema.catalog) {
			f(RuleDurable, "schema catalog %q is not a 64-digit lowercase hex digest", schema.catalog)
		}
		if e, ok := g.in.Mods[s.id]; ok {
			d, present, err := durableCatalogDigest(e.Durable.Catalog)
			switch {
			case err != nil:
				f(RuleDurable, "the catalog declared by the code does not digest: %v", err)
			case present && d != schema.catalog:
				f(RuleDurable, "schema catalog digest %s differs from the code's catalog digest %s", schema.catalog, d)
			}
		}
		if len(schema.platformTables) > 0 && !durableHasUse(s.man, "platformSql") {
			f(RuleDurable, "schema names platform tables %v and the plugin's uses holds no platformSql", schema.platformTables)
		}
	}
	for _, e := range entries {
		switch e.kind {
		case "sidecar": // an external step is the plugin's own to perform (ADR-042 decision 11)
			f(RuleDurable, "a sidecar entry %q is refused until the step that reconciles it", e.name)
		case "definitionOwned":
			if !durableHasProvide(s.man, e.key) {
				f(RuleDurable, "definitionOwned namespace of %q is admitted only from a plugin whose provides holds that key", e.key)
			}
			if fixed, ok := DefinitionOwnedNamespace(e.key); !ok {
				f(RuleDurable, "the definition of %q owns no namespace", e.key)
			} else if e.name != fixed {
				f(RuleDurable, "the definition of %q fixes %q as the name of its namespace, not %q", e.key, fixed, e.name)
			}
			if code := g.in.Mods[s.id].Durable.Entries; code != nil {
				if _, own := durableEntries(code); !slices.Contains(own, e) {
					f(RuleDurable, "the definitionOwned entry of %q, version %d, digest %s, differs from the one that the code declares", e.key, e.version, e.digest)
				}
			}
		}
	}
	if s.man.Instantiable {
		if schema != nil {
			f(RuleDurable, "instantiable: true admits only kv, blob and secretScope durable entries, not a schema")
		}
		for _, e := range entries {
			if !scopedKind(e.kind) {
				f(RuleDurable, "instantiable: true admits only kv, blob and secretScope durable entries, not %s", e.kind)
			}
		}
	}
	// Check 7: no plugin beside those of the distribution derives the durable name of one.
	if g.in.Dist != nil && !g.distHasPlugin(s.id) {
		for _, other := range slices.Sorted(maps.Keys(g.in.Dist.Plugins)) {
			if n, err := DurableName(other); err == nil && n == name {
				out = append(out, g.fail(CheckKeyHookClass, r.Row, RuleDurableName, false, "row %q: %s: the plugins %q and %q derive the same durable name %q", r.ID, what, s.id, other, name))
			}
		}
	}
	// Check 7: a schema entry with a migrator is admitted only for a plugin that the
	// allowed set of jobs lists. A distribution plugin is judged once in binaryFaults.
	if schema != nil && schema.migrator && (g.in.Dist == nil || !g.distHasPlugin(s.id)) {
		if !inSet(s.id, g.provider["jobs"]...) {
			out = append(out, g.fail(CheckKeyHookClass, r.Row, RuleMigrator, false, "row %q: %s: schema entry carries a migrator and plugin %q is not in the allowed set of jobs [%s]",
				r.ID, what, s.id, quoted(g.provider["jobs"])))
		}
	}
	return out
}

func (g *gate) distHasPlugin(id string) bool {
	_, ok := g.in.Dist.Plugins[id]
	return ok
}

// Licensed reports whether the SPDX expression e passes L7 with the accepted ids: A OR
// B when one side does, A AND B when both do, an id on the allow-list or accepted, and
// an id WITH an exception as the id. The licences L7 allows with a recorded condition
// are allowed here, since the register records the condition. The SPDX id PostgreSQL
// stands here by the register's exception item of 2026-11-26 (ADR-054 decision 9).
func Licensed(e string, accepted []string) bool {
	toks := strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(e))
	i := 0
	var or func() bool
	term := func() bool {
		t := toks[i]
		i++
		if t == "(" {
			v := or()
			i++ // ")"
			return v
		}
		if i < len(toks) && toks[i] == "WITH" {
			i += 2
		}
		return slices.Contains(accepted, t) || slices.Contains([]string{"Apache-2.0", "MIT", "BSD-2-Clause", "BSD-3-Clause", "ISC", "0BSD",
			"Zlib", "PostgreSQL", "Unicode-DFS-2016", "Unicode-3.0", "BlueOak-1.0.0", "MPL-2.0", "CC0-1.0"}, t)
	}
	and := func() bool {
		v := term()
		for i < len(toks) && toks[i] == "AND" {
			i++
			v = term() && v
		}
		return v
	}
	or = func() bool {
		v := and()
		for i < len(toks) && toks[i] == "OR" {
			i++
			v = and() || v
		}
		return v
	}
	return e != "" && okSPDX(e) && or()
}

// attested is check 10 for one subject (08-profiles-roadmap-adrs.md:510; ADR-060
// decisions 55 and 56; ADR-020 decisions 9, 12 and 42).
func (g *gate) attested(r ComposedRow, s *subject, what string) []RowResult {
	var out []RowResult
	f := func(format string, a ...any) {
		out = append(out, g.fail(CheckAttestation, r.Row, RuleAttestation, false, "row %q: %s: "+format, append([]any{r.ID, what}, a...)...))
	}
	m := s.man
	if s.att == nil {
		f("the conformance attestation is missing")
		return out
	}
	at, err := ReadAttestation("the attestation of "+s.id, s.att)
	switch {
	case err != nil:
		f("%v", err)
		return out
	case at.Name != m.ID+"@"+m.Version || at.Digest != s.digest:
		f("the attestation names another subject, %s at %s, and the subject is %s@%s at %s", at.Name, at.Digest, m.ID, m.Version, s.digest)
		return out
	}
	if slices.ContainsFunc(m.Runtimes, func(rt string) bool { return !slices.Contains(at.Runtimes, rt) }) {
		f("the attestation names the runtimes %v in which its suites ran, which lack one of the runtimes %v that the manifest lists (ADR-020 decision 42)", at.Runtimes, m.Runtimes)
	}
	for _, name := range slices.Sorted(maps.Keys(m.Requires.Definitions)) {
		if v := at.Definitions[name].Version; !slices.Contains(m.Requires.Definitions[name], v) {
			f("the attestation names %s at %q, and requires names %v", name, v, m.Requires.Definitions[name])
		}
	}
	suites := g.suites(s)
	for _, name := range slices.Sorted(maps.Keys(suites)) {
		switch n := at.Definitions[name].Suite; {
		case n == nil:
			f("the attestation lacks the suite revision of %s, which the plugin provides, contributes to or feeds", name)
		case *n != suites[name]:
			f("the attestation names suite revision %d of %s, and the distribution serves revision %d (ADR-060 decision 55)", *n, name, suites[name])
		}
	}
	if len(m.Runtimes) == 0 && at.Scenario == nil {
		f("the attestation of a pack names no scenario version")
	}
	if t, ok := g.in.Tie[r.Plugin]; s.art != nil && s.art.Record.Module != nil && ok && *s.art.Record.Module != t.Module {
		f("the artifact pins %s and the binary runs %s, so its attestation names another subject (ADR-020 decision 12)",
			showModule(DistModule{GoModule: *s.art.Record.Module}), showModule(DistModule{GoModule: t.Module}))
	}
	return out
}

// suites returns, by name, the served suite revision of each definition whose revision
// the statement of s must name: those of the keys it provides or registers, and for a
// pack those of the keys that the plugins of its rows register (ADR-060 decision 56).
func (g *gate) suites(s *subject) map[string]int {
	keys := slices.Concat(s.man.Provides, s.man.Registers)
	if len(s.man.Runtimes) == 0 {
		for _, id := range g.feeds[s.id] {
			keys = append(keys, g.subject(id, false).man.Registers...)
		}
	}
	out := map[string]int{}
	if g.in.Dist != nil {
		for name, sds := range g.in.Dist.Serves.Definitions {
			for _, sd := range sds {
				major, _, _ := majorMinor(sd.Version)
				if slices.ContainsFunc(keys, func(k ManifestKey) bool { _, ok := sd.Classes[k.Key]; return ok && k.Major == major }) {
					out[name] = sd.Suite
				}
			}
		}
	}
	return out
}

// installed is the installed-artifact clause of check 8 (ADR-047 decisions 6, 11 and
// 19; ADR-060 decision 57), on the bundle that install kept: it holds insert items only;
// each row is of the artifact's own plugin or of a first-party plugin whose manifest
// says instantiable, sets only id, plugin, roles, enabled: false and config, and holds
// no ${env:} or ${file:} reference; and the bundle of remote code holds exactly one row,
// of its own plugin (ADR-047 decision 27). A breach denies every row the bundle inserted,
// under the group that Compose adds, or the group, by its plugin id, where the bundle
// inserted no row. An artifact whose group id was taken (Composition.Clashes) or whose kept
// bundle does not read (Composition.Unread) is denied by its plugin id, since none of its
// rows was inserted.
func (g *gate) installed(c Composition) []RowResult {
	var out []RowResult
	for _, id := range slices.Sorted(maps.Keys(g.feeds)) {
		owner, name, _ := strings.Cut(id, "/")
		// An artifact of the release's own module, its manifest byte for byte the one of the
		// module table, stands in for nothing: plugin check packs each first-party plugin so.
		// An id that the release signed no manifest for has none to equal.
		own := owner == "aiops" && g.in.Dist != nil && len(g.in.Dist.Plugins[id].Manifest) > 0 &&
			bytes.Equal(g.in.Dist.Plugins[id].Manifest, g.in.Artifacts[id].Kept.Manifest)
		if slices.Contains(g.in.Bindings.RequiredRows, name) && !own {
			out = append(out, g.fail(CheckLayerRules, Row{ID: name}, RuleGroupClash, false,
				"the group %q of the installed artifact %s takes the id of a required row, which no artifact stands in for (ADR-047 decision 6)", name, id))
		}
		a, ok := g.in.Artifacts[id]
		if !ok || a.Err != nil {
			continue
		}
		why, inserted := g.bundleRule(id, a.Kept.Bundle), false
		for _, r := range c.Rows {
			if installedBundle(r) == id && r.ID != name {
				inserted = true
				if why != "" {
					out = append(out, g.fail(CheckLayerRules, r.Row, RuleInstalled, false, "row %q: the bundle of the installed artifact %s %s", r.ID, id, why))
				}
			}
		}
		if why != "" && !inserted {
			out = append(out, g.fail(CheckLayerRules, Row{ID: id}, RuleInstalled, false, "the bundle of the installed artifact %s %s", id, why))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(c.Unread)) {
		if s := g.subject(id, true); s.art.Err != nil {
			out = append(out, g.fail(CheckTrust, Row{ID: id}, artRule(s.art.Err), false, "the installed artifact %s: %v", id, s.art.Err))
		} else {
			out = append(out, g.fail(CheckLayerRules, Row{ID: id}, RuleInstalled, false,
				"the bundle of the installed artifact %s does not compose, so none of its rows is inserted: %s", id, c.Unread[id]))
		}
	}
	for _, id := range c.Clashes {
		_, name, _ := strings.Cut(id, "/")
		out = append(out, g.fail(CheckLayerRules, Row{ID: id}, RuleGroupClash, false,
			"the group %q of the installed artifact %s takes the id of a row composed before it or of the loader's row, so none of its rows is inserted (ADR-047 decision 6)", name, id))
	}
	return out
}

func (g *gate) bundleRule(id string, data []byte) string {
	file := "bundles/" + id + "/bundle.yaml"
	root, err := parseDocument(file, data)
	var items []Item
	if err == nil {
		items, err = (&parser{file: file, installed: true}).layerItems(root)
	}
	if err != nil {
		return err.Error()
	}
	remote := g.remote(id)
	const one = "and the bundle of remote code holds exactly one row, of its own plugin (ADR-047 decision 27)"
	var rows []string
	for _, it := range items {
		if it.Patch != nil {
			return fmt.Sprintf("holds a patch of %q: it holds insert items only", it.Patch.ID)
		}
		for _, r := range it.Insert {
			own := r.Plugin == id
			rows = append(rows, strconv.Quote(r.ID))
			if remote && !own {
				return fmt.Sprintf("inserts row %q of plugin %s, %s", r.ID, r.Plugin, one)
			}
			if s := g.subject(r.Plugin, false); !own && (s.err != nil || !s.man.Instantiable || !strings.HasPrefix(r.Plugin, "aiops/")) {
				return fmt.Sprintf("inserts row %q of plugin %s, which is neither its own nor a first-party plugin marked instantiable", r.ID, r.Plugin)
			}
			if r.Enabled {
				return fmt.Sprintf("inserts row %q enabled: it inserts each row with enabled: false", r.ID)
			}
			for _, u := range collectRefs(r.Config, "config", nil) {
				if u.Ref.Scheme == RefEnv || u.Ref.Scheme == RefFile {
					return fmt.Sprintf("holds the reference ${%s:%s} at %s of row %q, and an installed artifact holds no ${env:} or ${file:} reference (ADR-060 decision 57)",
						u.Ref.Scheme, u.Ref.Name, u.Path, r.ID)
				}
			}
		}
	}
	switch {
	case remote && len(rows) == 0:
		return "holds no row, " + one
	case remote && len(rows) > 1:
		return "holds the rows " + strings.Join(rows, ", ") + ", " + one
	}
	return ""
}
