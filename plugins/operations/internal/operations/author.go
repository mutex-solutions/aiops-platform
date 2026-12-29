// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/seed"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The authoring path: plugin new and plugin check (ADR-060 decisions 23 and 24;
// 07-c4-plugin-sdk.md:1549-1574), each through the launcher's toolbox. They write no
// home: plugin new writes the author's directory, and plugin check writes it only with
// --write.

// New is plugin new: the template of the toolbox written into r.Dir, and for a
// connector pack its bundle, one disabled row per instantiable plugin of the release,
// and its requires, the definitions of the registries the rows feed (ADR-047 decision
// 12). An empty runtime is the language's — inproc for go and remote for python, the one
// rule that serves every caller and the fake (ADR-061 decision 50; G4-D49). For the
// runtime remote it is the remote form of the registry, which the template of the
// toolbox refuses for a registry with no remote contribution, a pack reads neither the
// language nor the runtime, and python runs in no process. Every refusal comes before
// the first write.
func (l Library) New(ctx context.Context, r def.NewRequest) (def.Written, error) {
	if err := absolute("the plugin directory", r.Dir); err != nil {
		return def.Written{}, err
	}
	switch {
	case r.Registry == def.Connector:
	case r.Lang != "go" && r.Lang != "python":
		return def.Written{}, refused("no template in %q: plugin new writes go and python", r.Lang)
	case r.Runtime != "" && r.Runtime != "inproc" && r.Runtime != "remote":
		return def.Written{}, refused("%q is not a runtime of plugin new: --runtime is inproc or remote, and the remote forms are those of the registries with a remote contribution", r.Runtime)
	case r.Lang == "python" && r.Runtime == "inproc":
		return def.Written{}, refused("python in process is no form of plugin new: python runs as remote code, its one runtime")
	}
	switch es, err := os.ReadDir(r.Dir); {
	case err == nil && len(es) > 0:
		return def.Written{}, refused("%s holds files: plugin new writes into an empty or new directory", r.Dir)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return def.Written{}, err
	}
	lang, runtime := "", ""
	if r.Registry != def.Connector {
		lang, runtime = r.Lang, cmp.Or(r.Runtime, languageRuntime(r.Lang))
	}
	files, err := l.Box.Template(ctx, launch.TemplateRequest{Registry: r.Registry, ID: r.ID, Lang: lang, Contrib: r.Contrib, Runtime: runtime})
	if err != nil {
		if ctx.Err() != nil {
			return def.Written{}, ctx.Err()
		}
		return def.Written{}, refused("%v", err)
	}
	// The binary of the remote Go form goes at ./<name> of the build context, so a name
	// that a path of the form begins with, as cmd, internal or fixtures, has no place for
	// it (ADR-048 decision 28). The Python form builds no binary at ./<name>, its entrypoint
	// being python -m <package>, and a connector pack reads no runtime (ADR-061 decisions
	// 50 and 51).
	for p := range files {
		if _, name, _ := strings.Cut(r.ID, "/"); lang == "go" && runtime == "remote" && strings.SplitN(p, "/", 2)[0] == name {
			return def.Written{}, refused("the remote form of %s writes %s, and the binary of ./cmd/%s goes at ./%s of the build context of its image (ADR-048 decision 28): name the plugin otherwise", r.ID, p, name, name)
		}
	}
	if r.Registry == def.Connector {
		rel, err := l.Box.Release(ctx, r.Against)
		if err != nil {
			return def.Written{}, err
		}
		bundle, feeds, err := connectorRows(rel, r.Plugins)
		if err != nil {
			return def.Written{}, err
		}
		files["bundle.yaml"] = bundle
		files["plugin.yaml"] = withRequires(files["plugin.yaml"], feeds)
	}
	var out def.Written
	for _, p := range slices.Sorted(maps.Keys(files)) {
		dst := filepath.Join(r.Dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return out, err
		}
		if err := os.WriteFile(dst, files[p], 0o644); err != nil {
			return out, err
		}
		out.Paths = append(out.Paths, dst)
	}
	return out, nil
}

// connectorRows returns the bundle of a connector pack, one disabled row per
// instantiable plugin of rel, or of those that only names, and the definitions its rows
// feed. A row's id is the plugin's name, its roles api and worker and never edge, and
// its config the first example of the plugin's configSchema (ADR-047 decision 12).
func connectorRows(rel launch.Release, only []string) ([]byte, map[string][]string, error) {
	var plugins []launch.ReleasePlugin
	for _, p := range rel.Plugins {
		if len(only) == 0 || slices.Contains(only, p.ID) {
			plugins = append(plugins, p)
		}
	}
	for _, id := range only {
		if !slices.ContainsFunc(plugins, func(p launch.ReleasePlugin) bool { return p.ID == id }) {
			return nil, nil, refused("%s is not an instantiable plugin of the release %s", id, rel.Digest)
		}
	}
	if len(plugins) == 0 {
		return nil, nil, refused("the release %s serves no instantiable plugin, and a connector pack holds rows of one (ADR-047 decision 12)", rel.Digest)
	}
	var b bytes.Buffer
	b.WriteString("# The rows of the pack, each disabled, one per instantiable plugin of the release that\n# plugin new ran against; a row's config is the first example of the plugin's\n# configSchema. plugin enable <pack name>:<row> enables a row once the pack is\n# installed.\n- insert:\n")
	feeds := map[string][]string{}
	for _, p := range plugins {
		_, name, _ := strings.Cut(p.ID, "/")
		fmt.Fprintf(&b, "    - {id: %s, plugin: %s, roles: [api, worker], enabled: false", name, p.ID)
		if p.Example != nil {
			cfg, err := json.Marshal(p.Example)
			if err != nil {
				return nil, nil, err
			}
			fmt.Fprintf(&b, ", config: %s", cfg)
		}
		b.WriteString("}\n")
		for d, vs := range p.Feeds {
			feeds[d] = union(feeds[d], vs)
		}
	}
	return b.Bytes(), feeds, nil
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// packMarker heads the generated half of a pack, which plugin check --write writes from
// the rows (ADR-048 decision 13).
const packMarker = "# --- generated by plugin check --write from the rows; plugin check fails on a difference ---"

// withRequires returns the manifest src of a pack with its generated half, requires,
// set to the definitions defs: the lines from the marker on are replaced.
func withRequires(src []byte, defs map[string][]string) []byte {
	if i := bytes.Index(src, []byte(packMarker)); i >= 0 {
		src = src[:i]
	}
	var b bytes.Buffer
	b.Write(bytes.TrimRight(src, "\n"))
	b.WriteString("\n" + packMarker + "\nrequires:\n  definitions:")
	if len(defs) == 0 {
		b.WriteString(" {}")
	}
	b.WriteString("\n")
	for _, d := range slices.Sorted(maps.Keys(defs)) {
		q, _ := json.Marshal(defs[d])
		fmt.Fprintf(&b, "    %s: %s\n", d, strings.ReplaceAll(string(q), ",", ", "))
	}
	return b.Bytes()
}

// The entry point of the gate that step 7 evaluates (ADR-060 decision 17).
const entryCheck = "plugin check"

// The scenarios that a pack attests: the connector scenario of one whose rows feed a registry of a
// connector pack, and for any other the echo scenario of S2a (ADR-060 decision 49; ADR-047 decision 97).
const (
	echoScenario      = "echo"
	connectorScenario = "connector"
)

// scenarioOf is the scenario of a pack that requires defs, the definitions that its rows feed.
func scenarioOf(defs map[string][]string) string {
	for _, d := range []string{"tools", "signals", "notifiers"} {
		if defs[d] != nil {
			return connectorScenario
		}
	}
	return echoScenario
}

// checkRun is one run of plugin check.
type checkRun struct {
	l           Library
	ctx         context.Context
	r           def.CheckRequest
	sum         launch.ManifestSummary
	code        bool                    // the manifest lists a runtime: Go code; otherwise a pack with no code
	gen         []launch.Diagnostic     // what Generate with --write found, before step 1
	defs        map[string]def.Attested // what the attestation says of each definition
	notRun      []string                // the generated tests that did not run
	runtimes    []string                // the runtimes in which step 5 ran, none for a pack
	scene       *def.Scenario           // the scenario a pack ran
	scenery     []launch.Diagnostic     // its failures, step 8
	attestation []byte                  // the statement that step 7 packed, of the artifact's digest
	seed        launch.Seed             // what the runs of remote code give their fakes
	calls       []launch.Call           // the callbacks that the runs of remote code answered
	unit        *launch.SuiteRequest    // for plugin verify of remote code: the image, the runner image, the home and the id
}

func hasError(ds []launch.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d launch.Diagnostic) bool { return !d.Warning })
}

// outcome is pass for ds with no error and fail for any.
func outcome(ds []launch.Diagnostic) string {
	if hasError(ds) {
		return def.StepFail
	}
	return def.StepPass
}

// Check is plugin check: the eight steps of 07-c4-plugin-sdk.md:1565-1574, each
// through the toolbox, as ADR-060 decision 23 has them. With r.Write the generated
// half and the generated tests are written first. The check stops at the first failed
// step and reports the steps after it as skipped; the attestation it would sign is in
// the report when no step failed and every step ran; and the report carries the manifest
// as read at step 1 (ADR-048 decision 41; ADR-061 decision 30, its note of 2026-12-11).
// Step 7 of remote code on a host with no container runtime is not run, and NotRun names
// it (ADR-061 decision 53). The report lists the callbacks that steps 4 and 5 answered, and
// holds no value of a secret of r.Seed.
func (l Library) Check(ctx context.Context, r def.CheckRequest) (_ def.CheckReport, err error) {
	if err := absolute("the plugin directory", r.Dir); err != nil {
		return def.CheckReport{}, err
	}
	if r.Against != "" {
		if err := absolute("the release of --against", r.Against); err != nil {
			return def.CheckReport{}, err
		}
	}
	secrets, err := seed.Read(r.Seed)
	if err != nil {
		return def.CheckReport{}, err
	}
	defer func() { err = seed.HideInError(err, secrets) }()
	c := &checkRun{l: l, ctx: ctx, r: r, seed: secrets}
	// With --write the generated half is written before step 1 reads it, since a fresh
	// plugin has none, and a Python plugin's manifest is that half (ADR-048 decision 15;
	// ADR-061 decision 51).
	if r.Write {
		gen, err := l.Box.Generate(ctx, launch.GenerateRequest{Dir: r.Dir, Write: true})
		if err != nil {
			return def.CheckReport{}, err
		}
		c.gen = gen
	}
	steps := [8]func() (string, []launch.Diagnostic, error){c.manifest, c.parity, c.static, c.alone, c.conformance,
		c.effects, c.packAndVerify, c.scenario}
	var rep def.CheckReport
	failed := false
	for i, run := range steps {
		st := def.Step{N: i + 1, Name: def.Steps[i], Outcome: def.StepSkipped}
		if i == 6 && !failed && !c.code { // step 8 first: the attestation of a pack names its scenario
			if c.scenery, err = c.runScenario(); err != nil {
				return def.CheckReport{}, err
			}
			if hasError(c.scenery) { // step 7 has nothing to sign, and step 8 says why
				rep.Steps = append(rep.Steps, st)
				continue
			}
		}
		if !failed {
			if st.Outcome, st.Diagnostics, err = run(); err != nil {
				return def.CheckReport{}, err
			}
			failed = st.Outcome == def.StepFail
		}
		if st.Outcome == def.StepNotRun {
			rep.NotRun = append(rep.NotRun, st.N)
		}
		rep.Steps = append(rep.Steps, st)
	}
	if !failed && len(rep.NotRun) == 0 {
		rep.Attestation = c.attestation
	}
	// The manifest as boot's strict reader read it at step 1, in the form of G4-D43, so
	// that a test reads the fields as read (ADR-048 decision 41; ADR-061 decision 30).
	rep.Manifest = c.sum.Manifest
	rep.Calls = c.calls
	seed.HideSecrets(&rep, secrets)
	return rep, nil
}

// languageRuntime is the runtime that plugin new takes when --runtime is empty: inproc
// for go and remote for python (ADR-061 decision 50; G4-D49).
func languageRuntime(lang string) string {
	if lang == "python" {
		return "remote"
	}
	return "inproc"
}

// manifest is step 1: boot's strict reader with the lints of step 1, through the
// toolbox (ADR-060 decision 23); the denial of runtimes that list inproc and remote
// together, in the words of check 1, before any suite runs, so that nothing packs or
// installs such a manifest (ADR-048 decision 45).
func (c *checkRun) manifest() (string, []launch.Diagnostic, error) {
	sum, ds, err := c.l.Box.ReadManifest(c.ctx, launch.ManifestRequest{Dir: c.r.Dir, Against: c.r.Against})
	if err != nil {
		return "", nil, err
	}
	c.sum, c.code = sum, len(sum.Runtimes) > 0
	if c.r.Seed != "" && !c.remote() && !hasError(ds) {
		return "", nil, seed.OtherCode()
	}
	if hasError(ds) && hasError(c.gen) { // the manifest lacks what --write failed to write: say why
		ds = append(ds, c.gen...)
	}
	if c.remote() && slices.Contains(sum.Runtimes, "inproc") {
		ds = append(ds, launch.Diagnostic{Check: "1", File: "plugin.yaml", Text: "runtimes lists inproc and remote together, a pair that no step serves yet (ADR-048 decision 45)"})
	}
	return outcome(ds), ds, nil
}

// remote reports whether the manifest of the check lists the runtime remote: its suites
// run in that runtime, against the release of --against (ADR-020 decision 42).
func (c *checkRun) remote() bool { return slices.Contains(c.sum.Runtimes, "remote") }

// suiteRequest is the request of Suite of step 4 or step 5 for the definitions defs.
func (c *checkRun) suiteRequest(defs map[string]string) launch.SuiteRequest {
	q := launch.SuiteRequest{Dir: c.r.Dir, Definitions: defs}
	if c.remote() {
		q.Runtime, q.Against, q.Seed = "remote", c.r.Against, c.seed
	}
	if u := c.unit; u != nil {
		q.Image, q.RunnerImage, q.Home, q.ID = u.Image, u.RunnerImage, u.Home, u.ID
	}
	return q
}

// parity is step 2: the generated half against what plugingen writes now, through the
// toolbox, or for a pack the requires that its rows feed.
func (c *checkRun) parity() (string, []launch.Diagnostic, error) {
	if !c.code {
		return c.packParity()
	}
	if c.r.Write {
		ds, err := c.l.Box.Generate(c.ctx, launch.GenerateRequest{Dir: c.r.Dir, Write: true})
		return outcome(ds), ds, err
	}
	ds, err := c.l.Box.Generate(c.ctx, launch.GenerateRequest{Dir: c.r.Dir})
	return outcome(ds), ds, err
}

// packParity derives requires.definitions of a pack from the registries its rows feed,
// read from the release, and compares it with the manifest's; with --write it writes it.
func (c *checkRun) packParity() (string, []launch.Diagnostic, error) {
	rel, err := c.l.Box.Release(c.ctx, c.r.Against)
	if err != nil {
		return "", nil, err
	}
	src, err := os.ReadFile(filepath.Join(c.r.Dir, "bundle.yaml"))
	if err != nil {
		return "", nil, err
	}
	var items []struct {
		Insert []struct{ Plugin string }
	}
	if err := yaml.Unmarshal(src, &items); err != nil {
		return def.StepFail, []launch.Diagnostic{{Check: "2", File: "bundle.yaml", Text: err.Error()}}, nil
	}
	want, served := map[string][]string{}, map[string]launch.ReleasePlugin{}
	for _, p := range rel.Plugins {
		served[p.ID] = p
	}
	var ds []launch.Diagnostic
	for _, it := range items {
		for _, row := range it.Insert {
			p, ok := served[row.Plugin]
			if !ok {
				ds = append(ds, launch.Diagnostic{Check: "2", File: "bundle.yaml", Text: fmt.Sprintf("a row of %s, which is not an instantiable plugin of the release %s", row.Plugin, rel.Digest)})
			}
			for d, vs := range p.Feeds {
				want[d] = union(want[d], vs)
			}
		}
	}
	if len(ds) == 0 && !reflect.DeepEqual(want, c.sum.Definitions) && !(len(want) == 0 && len(c.sum.Definitions) == 0) {
		if !c.r.Write {
			ds = append(ds, launch.Diagnostic{Check: "2", File: "plugin.yaml", Text: fmt.Sprintf("requires.definitions is %v, and the rows feed %v; plugin check --write writes it", c.sum.Definitions, want)})
		} else {
			file := filepath.Join(c.r.Dir, "plugin.yaml")
			m, err := os.ReadFile(file)
			if err == nil {
				err = os.WriteFile(file, withRequires(m, want), 0o644)
			}
			if err != nil {
				return "", nil, err
			}
			c.sum.Definitions = want
		}
	}
	return outcome(ds), ds, nil
}

// static is step 3, T0: the import analyzer and plugin vet through the toolbox, which
// also refuses a dashboard-server plugin.json.
func (c *checkRun) static() (string, []launch.Diagnostic, error) {
	ds, err := c.l.Box.Vet(c.ctx, c.r.Dir)
	if err == nil && !c.code {
		var texts []launch.Diagnostic
		texts, err = c.recordedTexts()
		ds = append(ds, texts...)
	}
	return outcome(ds), ds, err
}

// recordedTexts refuses the texts of a tool list in the fixtures of a pack whose manifest does not say that
// the server is under an open licence (07-c4-plugin-sdk.md section 8.3), as the lint of an index does.
func (c *checkRun) recordedTexts() (ds []launch.Diagnostic, err error) {
	var m struct{ Integrates []index.Integration }
	src, err := os.ReadFile(filepath.Join(c.r.Dir, "plugin.yaml"))
	if err == nil {
		err = yaml.Unmarshal(src, &m)
	}
	if err != nil || index.Driven(m.Integrates) {
		return nil, err
	}
	fixtures := os.DirFS(c.r.Dir)
	err = fs.WalkDir(fixtures, "fixtures", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			if errors.Is(err, fs.ErrNotExist) { // a pack may have none
				return nil
			}
			return err
		}
		b, err := fs.ReadFile(fixtures, p)
		if err == nil && toolText(b) {
			ds = append(ds, launch.Diagnostic{Check: "3", File: p, Text: "it records what a server says of its tools, and integrates does not state an open licence for that server: state it, or keep the names alone and describe the tools in your own words (ADR-047 decision 76)"})
		}
		return err
	})
	return ds, err
}

// alone is step 4, T1: the plugin's own tests under -race, the generated ones among
// them. A test that skips is printed, never counts as a pass, and is named in the
// attestation (ADR-060 decision 43). A pack has no T1 of its own.
func (c *checkRun) alone() (string, []launch.Diagnostic, error) {
	if !c.code {
		return def.StepNotApplicable, nil, nil
	}
	rep, err := c.l.Box.Suite(c.ctx, c.suiteRequest(nil))
	if err != nil {
		return "", nil, err
	}
	c.calls = append(c.calls, rep.Calls...)
	var ds []launch.Diagnostic
	for _, res := range rep.Definitions {
		for _, t := range res.Failed {
			ds = append(ds, launch.Diagnostic{Check: "4", Text: t + " failed"})
		}
		for _, t := range res.OwnFailed {
			ds = append(ds, launch.Diagnostic{Check: "4", Text: t + " failed under -race"})
		}
		for _, t := range res.Skipped {
			c.notRun = append(c.notRun, t)
			ds = append(ds, launch.Diagnostic{Check: "4", Text: t + " skipped and did not run", Warning: true})
		}
	}
	return outcome(ds), ds, nil
}

// suited returns the definitions whose suite step 5 runs, each at the version that
// requires names: for code, those whose classes in the serves of the release it runs
// against hold a key it provides or registers with; for a pack, those its rows feed
// (ADR-060 decisions 9 and 56).
func (c *checkRun) suited() (map[string]string, error) {
	owner := map[string]string{} // the definition of each served key
	if c.code {
		rel, err := c.l.Box.Release(c.ctx, c.r.Against)
		if err != nil {
			return nil, err
		}
		var m struct {
			Serves struct {
				Definitions map[string][]struct{ Classes map[string]any }
			}
		}
		if err := yaml.Unmarshal(rel.Manifest, &m); err != nil {
			return nil, fmt.Errorf("the serves of the release %s: %w", rel.Digest, err)
		}
		for name, vs := range m.Serves.Definitions {
			for _, v := range vs {
				for k := range v.Classes {
					owner[k] = name
				}
			}
		}
	}
	keys := slices.Concat(c.sum.Provides, c.sum.Registers)
	out := map[string]string{}
	for name, vs := range c.sum.Definitions {
		if !c.code || slices.ContainsFunc(keys, func(k string) bool { return owner[k] == name }) {
			out[name] = vs[len(vs)-1]
		}
	}
	return out, nil
}

// conformance is step 5, T2: the suite of each definition the plugin provides or
// contributes to, or that a pack's rows feed, run by aiopsctl and not by the author's
// tests, so the attestation names what ran (07-c4-plugin-sdk.md:1512, :1571). Each
// failed obligation is one line with its id. For code it runs in process, the runtime
// that the attestation then names (ADR-020 decision 42).
func (c *checkRun) conformance() (string, []launch.Diagnostic, error) {
	c.defs = map[string]def.Attested{}
	for name, vs := range c.sum.Definitions {
		c.defs[name] = def.Attested{Version: vs[len(vs)-1]}
	}
	suited, err := c.suited()
	if err != nil {
		return "", nil, err
	}
	// Remote code runs its suites in the runtime remote, the one that the statement then
	// names (ADR-020 decision 42).
	q := c.suiteRequest(suited)
	q.Halves, q.Fixtures = []string{"obligations"}, filepath.Join(c.r.Dir, "fixtures")
	ran := func() {
		if c.code {
			c.runtimes = []string{cmp.Or(q.Runtime, "inproc")}
		}
	}
	if len(suited) == 0 {
		ran()
		return def.StepNotApplicable, nil, nil
	}
	rep, err := c.l.Box.Suite(c.ctx, q)
	if err != nil {
		return "", nil, err
	}
	ran()
	c.calls = append(c.calls, rep.Calls...)
	var ds []launch.Diagnostic
	for _, res := range rep.Definitions {
		d := c.defs[res.Name]
		n := res.Revision
		d.Suite, d.Halves = &n, res.Halves
		c.defs[res.Name] = d
		for _, id := range res.Failed {
			if strings.Contains(id, " ") { // a reason of the run, as why the proxy failed, and no id
				ds = append(ds, launch.Diagnostic{Check: "5", Text: id})
				continue
			}
			ds = append(ds, launch.Diagnostic{Check: id, Text: id + ": the obligation failed"})
		}
		for _, id := range res.Skipped { // the suite records no half (ADR-060 decision 50)
			ds = append(ds, launch.Diagnostic{Check: id, Text: id + ": the case skipped and did not run"})
		}
	}
	for name := range suited {
		if c.defs[name].Suite == nil {
			ds = append(ds, launch.Diagnostic{Check: "5", Text: "the suite of " + name + " did not run"})
		}
	}
	return outcome(ds), ds, nil
}

// effects is step 6: it runs for tools and executors contributions, and none exists
// before S5 (ADR-060 decision 23).
func (c *checkRun) effects() (string, []launch.Diagnostic, error) {
	return def.StepNotApplicable, nil, nil
}

func (c *checkRun) statement(digest string) []byte {
	return def.Statement(c.sum.ID, c.sum.Version, digest, c.defs, c.scene, c.notRun, c.runtimes...)
}

// packAndVerify is step 7: plugin pack into a directory of its own, which it removes,
// and the gate on the artifact against the release this binary embeds or --against, so
// that signature, attestation and manifest digest agree (07-c4-plugin-sdk.md:1573;
// ADR-047 decision 1). For remote code on a host with no container runtime it is
// unpacked.
func (c *checkRun) packAndVerify() (string, []launch.Diagnostic, error) {
	tmp, err := os.MkdirTemp("", "aiops-check-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	v, err := c.seal(filepath.Join(tmp, "artifact"))
	var ie imageError
	switch {
	case errors.As(err, &ie) && errors.Is(ie.err, launch.ErrNoRuntime):
		return c.unpacked(ie.err)
	case errors.Is(err, def.ErrRefused):
		return def.StepFail, []launch.Diagnostic{{Check: "7", Text: err.Error()}}, nil
	case err != nil:
		return "", nil, err
	}
	ds := clauses(v)
	return outcome(ds), ds, nil
}

// unpacked is step 7 of remote code where Image answers why, launch.ErrNoRuntime: the
// gate at plugin check still reads the manifest and the bundle, with no artifact, and
// each clause that reads the signature, the digest or the attestation, those of checks
// 5 and 10, is not evaluated, since no artifact was packed. A clause that denies fails
// the step; otherwise it is not run, and says what the host lacks (ADR-061 decision 53).
func (c *checkRun) unpacked(why error) (string, []launch.Diagnostic, error) {
	q := launch.GateRequest{Entry: entryCheck, Trust: c.r.Trust}
	var err error
	if q.Manifest, err = os.ReadFile(filepath.Join(c.r.Dir, "plugin.yaml")); err == nil {
		q.Bundle, err = os.ReadFile(filepath.Join(c.r.Dir, "bundle.yaml"))
	}
	if err != nil {
		return def.StepFail, []launch.Diagnostic{{Check: "7", Text: fmt.Sprintf("every artifact carries plugin.yaml and a bundle of its rows (ADR-060 decision 19): %v", err)}}, nil
	}
	if c.r.Against != "" {
		if q.Against, err = os.ReadFile(c.r.Against); err != nil {
			return "", nil, err
		}
	}
	v, err := c.l.Box.Gate(c.ctx, q)
	if err != nil {
		return "", nil, err
	}
	for i, cl := range v.Clauses {
		if cl.Check == 5 || cl.Check == 10 {
			v.Clauses[i] = launch.Clause{Check: cl.Check, Clause: cl.Clause, Outcome: launch.OutcomeNotEvaluated, Reason: "no artifact was packed"}
		}
	}
	ds := clauses(v)
	if hasError(ds) {
		return def.StepFail, ds, nil
	}
	return def.StepNotRun, append([]launch.Diagnostic{{Check: "7", Text: why.Error() + ": the gate read the manifest; pack, sign and verify did not run"}}, ds...), nil
}

// clauses returns a diagnostic of step 7 for each clause of v that denies, is not
// evaluated, or passes with a warning.
func clauses(v launch.Verdict) []launch.Diagnostic {
	var ds []launch.Diagnostic
	for _, cl := range v.Clauses {
		switch cl.Outcome {
		case launch.OutcomeDeny:
			ds = append(ds, launch.Diagnostic{Check: strconv.Itoa(cl.Check), Text: fmt.Sprintf("check %d denies: %s", cl.Check, cl.Reason)})
		case launch.OutcomeNotEvaluated:
			ds = append(ds, launch.Diagnostic{Check: strconv.Itoa(cl.Check), Text: strings.Replace(fmt.Sprintf("check %d %s is not evaluated: %s", cl.Check, cl.Clause, cl.Reason), "  ", " ", 1), Warning: true})
		case launch.OutcomePass:
			if cl.Reason != "" { // a deprecated major warns and never denies (08:510)
				ds = append(ds, launch.Diagnostic{Check: strconv.Itoa(cl.Check), Text: fmt.Sprintf("check %d passes: %s", cl.Check, cl.Reason), Warning: true})
			}
		}
	}
	return ds
}

// runScenario runs the scenario of a pack, replayed from its fixtures (scenarioOf), and sets
// the one that the attestation names when it passed.
func (c *checkRun) runScenario() ([]launch.Diagnostic, error) {
	rep, err := c.l.Box.Scenario(c.ctx, launch.ScenarioRequest{Dir: c.r.Dir, Name: scenarioOf(c.sum.Definitions)})
	if err != nil {
		return nil, err
	}
	var ds []launch.Diagnostic
	for _, f := range rep.Failures {
		ds = append(ds, launch.Diagnostic{Check: "8", Text: f})
	}
	v, err := strconv.Atoi(rep.Version)
	switch {
	case len(ds) > 0:
	case err != nil:
		ds = append(ds, launch.Diagnostic{Check: "8", Text: fmt.Sprintf("the scenario %s reports the version %q, which is no integer", rep.Name, rep.Version)})
	default:
		c.scene = &def.Scenario{Name: rep.Name, Version: v, Halves: rep.Halves}
	}
	return ds, nil
}

// notCarried says why a suite did not run.
const notCarried = "the suite binaries are not built into this aiopsctl; the release build compiles them into the release aiopsctl (ADR-060 decision 46)"

// attested runs what the attestation records, as plugin check runs them, for plugin
// pack and plugin verify: for code step 4, whose tests that did not run it names, then
// step 5, and for a pack the scenario of step 8. A suite that the toolbox does not
// carry fails nothing: ran is false.
func (c *checkRun) attested() (ran bool, ds []launch.Diagnostic, err error) {
	if c.code {
		_, ds, err = c.alone()
	}
	if err == nil && !hasError(ds) {
		_, ds, err = c.conformance()
	}
	if err == nil && !c.code && !hasError(ds) {
		ds, err = c.runScenario()
	}
	if errors.Is(err, launch.ErrNotCarried) {
		return false, nil, nil
	}
	return err == nil, ds, err
}

// texts joins the text of each error of ds.
func texts(ds []launch.Diagnostic) string {
	var out []string
	for _, d := range ds {
		if !d.Warning {
			out = append(out, d.Text)
		}
	}
	return strings.Join(out, "; ")
}

// scenario is step 8: for a pack its scenario, which ran before step 7.
func (c *checkRun) scenario() (string, []launch.Diagnostic, error) {
	if c.code {
		return def.StepNotApplicable, nil, nil
	}
	return outcome(c.scenery), c.scenery, nil
}

// Build is dist build: the request handed to the builder of the toolbox, whose result
// it answers (ADR-061 decision 16; ADR-044). It writes no home.
func (l Library) Build(ctx context.Context, r def.BuildRequest) (launch.Built, error) {
	if err := absolute("dist.yaml", r.DistYAML); err != nil {
		return launch.Built{}, err
	}
	if r.ModCache != "" {
		if err := absolute("the module cache", r.ModCache); err != nil {
			return launch.Built{}, err
		}
	}
	return l.Box.Build(ctx, r.BuildRequest)
}

// Smoke is plugin smoke (ADR-060 decision 58, reading 1; ADR-044 decision 1): the
// throwaway distribution of the release artifact and the plugin directory that the
// builder of the toolbox builds and boots, and the rows it booted. It writes no home.
// Remote code takes the path of smokeRemote, which reads neither the module source nor
// the builder (ADR-061 decision 55, reading 3).
func (l Library) Smoke(ctx context.Context, r def.BuildRequest) (launch.Built, error) {
	if filepath.IsAbs(r.Plugin) {
		sum, diags, err := l.Box.ReadManifest(ctx, launch.ManifestRequest{Dir: r.Plugin})
		if err == nil {
			for _, d := range diags {
				if !d.Warning {
					return launch.Built{}, refused("plugin.yaml: %s", d.Text)
				}
			}
			if slices.Contains(sum.Runtimes, "remote") {
				return l.smokeRemote(ctx, r, sum)
			}
		}
	}
	if err := def.SmokeForm(r); err != nil {
		return launch.Built{}, err
	}
	if r.Seed != "" {
		return launch.Built{}, seed.OtherCode()
	}
	q := r.BuildRequest
	q.DistYAML, q.Module = "", ""
	b, err := l.Box.Build(ctx, q)
	if err != nil {
		return b, err
	}
	return b, def.Smoked(b.Rows)
}
