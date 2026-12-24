// SPDX-License-Identifier: Apache-2.0

package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// clock is the instant of every composition here.
var clock = time.Date(2026, 12, 23, 9, 30, 0, 0, time.UTC)

// rules is the data that aiopsctl hands to the lint, with a mark of no real product.
var rules = Rules{Marks: []string{"gravatone"}, Tiers: []string{"enterprise", "pro"}}

// repo returns testdata/repo in memory, each edit of old to new made in the file.
func repo(t testing.TB, edits ...[3]string) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS("testdata/repo"), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile("testdata/repo/" + p)
		out[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edits {
		f := out[e[0]]
		if f == nil || !strings.Contains(string(f.Data), e[1]) {
			t.Fatalf("%s holds no %q", e[0], e[1])
		}
		f.Data = []byte(strings.Replace(string(f.Data), e[1], e[2], 1))
	}
	return out
}

func compose(t testing.TB, files fs.FS, prev *Document, found map[string]Found) *Document {
	t.Helper()
	d, fs, err := Compose(files, prev, ComposeRequest{Now: clock, Rules: rules, Found: found})
	if err != nil || d == nil || len(fs) != 0 {
		t.Fatalf("compose: %v, %v, %+v", d, err, fs)
	}
	return d
}

func written(t testing.TB, d *Document) []byte {
	t.Helper()
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A document whose serial is lower than one that the client has seen is refused, so a
// server cannot hand out an old index; the same serial is read (07-c4-plugin-sdk.md, "The
// document").
func TestReadRefusesALowerSerial(t *testing.T) {
	d := compose(t, repo(t), &Document{Name: "project", Serial: 6}, nil)
	b := written(t, d)
	if got, err := Read(b, "project", clock, 7); err != nil || got.Serial != 7 {
		t.Errorf("the serial that was seen: %+v, %v", got, err)
	}
	if got, err := Read(b, "project", clock, 8); !errors.Is(err, ErrSerial) || got != nil {
		t.Errorf("a lower serial: %+v, %v", got, err)
	}
}

// expires bounds how long a client uses a document. A composer reads the document before
// its own with the zero clock, so an index that lapsed keeps its serial.
func TestReadRefusesAnExpiredDocument(t *testing.T) {
	d := compose(t, repo(t), nil, nil)
	b := written(t, d)
	if want := clock.Add(720 * time.Hour); !d.Expires.Equal(want) {
		t.Errorf("expires %s, want %s", d.Expires, want)
	}
	if _, err := Read(b, "project", d.Expires.Add(-time.Second), 0); err != nil {
		t.Errorf("before it expires: %v", err)
	}
	if got, err := Read(b, "project", d.Expires, 0); !errors.Is(err, ErrExpired) || got != nil {
		t.Errorf("once expired: %+v, %v", got, err)
	}
	if _, err := Read(b, "project", time.Time{}, 0); err != nil {
		t.Errorf("read by a composer: %v", err)
	}
}

// The format is frozen-additive: a higher minor adds fields, which this reader ignores at
// every depth; another major is refused, and at the minor that this reader knows a field
// that it does not is no field of the format.
func TestReadRefusesAnUnknownMajorAndIgnoresAHigherMinor(t *testing.T) {
	b := string(written(t, compose(t, repo(t), nil, nil)))
	more := strings.NewReplacer(`"name": "project"`, `"name": "project", "statement": {"a": [1]}`, `"yanked"`, `"advisory": "x", "yanked"`)
	at := func(version string) []byte {
		return []byte(strings.Replace(b, `"indexVersion": "1.0"`, `"indexVersion": "`+version+`"`, 1))
	}
	want, err := Read([]byte(b), "project", clock, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read([]byte(more.Replace(string(at("1.7")))), "project", clock, 0)
	if err != nil {
		t.Fatalf("a higher minor: %v", err)
	}
	if got.IndexVersion = "1.0"; !reflect.DeepEqual(got, want) {
		t.Errorf("a higher minor reads as %+v", got)
	}
	if _, err := Read([]byte(more.Replace(b)), "project", clock, 0); !errors.Is(err, ErrFormat) {
		t.Errorf("an unknown field at 1.0: %v", err)
	}
	for _, v := range []string{"2.0", "0.9", "1", "1.", "1.00", "1.x", "", "1.0.0"} {
		if _, err := Read(at(v), "project", clock, 0); !errors.Is(err, ErrVersion) {
			t.Errorf("indexVersion %q: %v", v, err)
		}
	}
}

// Read refuses a document that breaks the format, and says in which entry.
func TestReadRefusesWhatBreaksTheFormat(t *testing.T) {
	good := written(t, compose(t, repo(t), nil, nil))
	for _, c := range []struct {
		name string
		edit func(d *Document)
		want string
	}{
		{"no serial", func(d *Document) { d.Serial = 0 }, "serial"},
		{"no expires", func(d *Document) { d.Expires = time.Time{} }, "expires"},
		{"no name", func(d *Document) { d.Name = "" }, "name"},
		{"plugins not sorted", func(d *Document) { slices.Reverse(d.Plugins) }, "sorted by id"},
		{"one plugin twice", func(d *Document) { d.Plugins = append(d.Plugins[:1], d.Plugins[0]) }, "each once"},
		{"a tag in place of a digest", func(d *Document) {
			d.Plugins[1].Versions[0].Artifact = "oci://registry.example.com/beta/night-hours:1.1.0"
		}, "beta/night-hours: 1.1.0: artifact"},
		{"versions oldest first", func(d *Document) { slices.Reverse(d.Plugins[0].Versions) }, "newest first"},
		{"a word that is no status", func(d *Document) {
			d.Plugins[0].Versions[0].Compat = []Compat{{Release: "0.1.0", Status: "certified", Checked: clock}}
		}, `status "certified"`},
	} {
		d, err := Read(good, "project", clock, 0)
		if err != nil {
			t.Fatal(err)
		}
		c.edit(d)
		if got, err := Read(written(t, d), "project", clock, 0); !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), c.want) || got != nil {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
	for name, b := range map[string]string{"not JSON": "indexVersion: 1.0", "two values": string(good) + "{}", "nothing": "", "a list": "[]"} {
		if _, err := Read([]byte(b), "project", clock, 0); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// One repository gives one document, byte for byte, the golden one: the keys of every
// object sorted, whatever the order in a file, and a line feed at the end.
func TestComposeIsByteStable(t *testing.T) {
	found := map[string]Found{"beta/quiet-hours@1.2.0": {Compat: []Compat{{Release: "0.1.0", Status: SuitePassed, Suite: map[string]int{"notifiers": 1}, Checked: clock}}}}
	a, b := written(t, compose(t, repo(t), nil, found)), written(t, compose(t, repo(t), nil, found))
	if !bytes.Equal(a, b) {
		t.Fatal("two compositions differ")
	}
	golden, err := os.ReadFile("testdata/document.json")
	if err != nil || !bytes.Equal(a, golden) {
		t.Errorf("not testdata/document.json (%v):\n%s", err, a)
	}
	d, err := Read(golden, "project", clock, 0)
	if err != nil {
		t.Fatalf("the golden document: %v", err)
	}
	if again := written(t, d); !bytes.Equal(again, golden) {
		t.Errorf("read and written again:\n%s", again)
	}
	var ids []string
	for _, p := range d.Plugins {
		ids = append(ids, p.ID)
	}
	if want := []string{"acme/connector-harborlog", "beta/night-hours", "beta/quiet-hours", "contrib/runbooks"}; !slices.Equal(ids, want) {
		t.Errorf("plugins %q", ids)
	}
	if v := d.Plugins[0].Versions; v[0].Version != "0.10.0" || v[1].Version != "0.9.0" || v[2].Version != "0.1.0" {
		t.Errorf("versions are not newest first by semver: %+v", v)
	}
}

// Each composition raises the serial by one over the document before it, keeps the compat
// that it holds of a version, and takes what the release under check found over it.
func TestComposeRaisesTheSerial(t *testing.T) {
	const id = "beta/quiet-hours"
	at := func(release, status string) Compat { return Compat{Release: release, Status: status, Checked: clock} }
	first := compose(t, repo(t), nil, map[string]Found{id + "@1.2.0": {Compat: []Compat{at("0.1.0", GatePassed)}}})
	second := compose(t, repo(t), first, map[string]Found{id + "@1.2.0": {Compat: []Compat{at("0.10.0", Incompatible)}}})
	third := compose(t, repo(t), second, map[string]Found{id + "@1.2.0": {Compat: []Compat{at("0.10.0", SuitePassed)}}})
	if first.Serial != 1 || second.Serial != 2 || third.Serial != 3 {
		t.Errorf("serials %d, %d, %d", first.Serial, second.Serial, third.Serial)
	}
	r, err := third.Resolve(id, "")
	if err != nil || !reflect.DeepEqual(r.Compat, []Compat{at("0.10.0", SuitePassed), at("0.1.0", GatePassed)}) {
		t.Errorf("compat %+v, %v", r.Compat, err)
	}
	if _, _, err := Compose(repo(t), &Document{Name: "another", Serial: 4}, ComposeRequest{Now: clock, Rules: rules}); err == nil {
		t.Error("the document of another index continues this one")
	}
}

// What is wrong between entries, or between an entry and the document before it, gives no
// document and one finding, in the file and with the rule that says it.
func TestComposeRefusesARepository(t *testing.T) {
	const acme, quiet, night = "plugins/acme/connector-harborlog.yaml", "plugins/beta/quiet-hours.yaml", "plugins/beta/night-hours.yaml"
	prev := compose(t, repo(t), nil, nil)
	link := repo(t)
	link[quiet].Mode = fs.ModeSymlink
	other := repo(t)
	other["plugins/acme/quiet-hours.yaml"] = &fstest.MapFile{Data: []byte(strings.NewReplacer("beta/quiet", "acme/quiet", "id: beta", "id: acme").Replace(string(other[quiet].Data)))}
	moved := repo(t)
	moved["plugins/beta/other.yaml"] = moved[quiet]
	delete(moved, quiet)
	for _, c := range []struct {
		name  string
		files fstest.MapFS
		prev  *Document
		file  string
		rule  string
	}{
		{"the file of another id", moved, nil, "plugins/beta/other.yaml", RulePath},
		{"a link", link, nil, quiet, RuleSchema},
		{"an unknown field", repo(t, [3]string{quiet, "title:", "price: 3\ntitle:"}), nil, quiet, RuleSchema},
		{"two documents in a file", repo(t, [3]string{quiet, "title:", "---\ntitle:"}), nil, quiet, RuleSchema},
		{"one group for two entries", other, nil, quiet, RuleGroup},
		{"a rename to nothing", repo(t, [3]string{night, "renamedTo: beta/quiet-hours", "renamedTo: beta/gone"}), nil, night, RuleRename},
		{"a rename to a renamed entry", repo(t, [3]string{quiet, "title:", "renamedTo: contrib/runbooks\ntitle:"}), nil, night, RuleRename},
		{"a published artifact that changed", repo(t, [3]string{acme, "harborlog@sha256:f55f", "harborlog@sha256:0000"}), prev, acme, RuleImmutable},
		{"compat of its own", repo(t, [3]string{quiet, "    attestations", "    compat: [{release: 0.1.0, status: suite-passed, checked: 2026-12-01T00:00:00Z}]\n    attestations"}), nil, quiet, RuleCompat},
	} {
		d, fs, err := Compose(c.files, c.prev, ComposeRequest{Now: clock, Rules: rules})
		if err != nil || d != nil || len(fs) != 1 || fs[0].File != c.file || fs[0].Rule != c.rule || fs[0].Text == "" || fs[0].Warning {
			t.Errorf("%s: %v, %v, %+v; want one finding of %s in %s", c.name, d, err, fs, c.rule, c.file)
		}
	}
	// The artifact of a published version may move to another registry, at its digest.
	compose(t, repo(t, [3]string{acme, "oci://registry.example.com/", "oci://mirror.example.com/"}), prev, nil)
	for name, files := range map[string]fstest.MapFS{
		"no index.yaml":        {quiet: repo(t)[quiet]},
		"no plugins":           {"index.yaml": repo(t)["index.yaml"]},
		"a lifetime of no use": repo(t, [3]string{"index.yaml", "720h", "10s"}),
		"no name":              repo(t, [3]string{"index.yaml", "name: project\n", ""}),
		"an unknown setting":   repo(t, [3]string{"index.yaml", "name:", "serial: 3\nname:"}),
	} {
		if d, fs, err := Compose(files, nil, ComposeRequest{Now: clock, Rules: rules}); err == nil || d != nil || fs != nil {
			t.Errorf("%s: %v, %+v, %v", name, d, fs, err)
		}
	}
}

// A published id or version stays in the repository: once it were gone, the next document
// would know nothing of its digests, and it could come back with other bytes.
func TestComposeRefusesARemoval(t *testing.T) {
	const acme, quiet = "plugins/acme/connector-harborlog.yaml", "plugins/beta/quiet-hours.yaml"
	prev := compose(t, repo(t), nil, nil)
	gone := repo(t)
	delete(gone, acme)
	for name, c := range map[string]struct {
		files      fstest.MapFS
		file, what string
	}{
		"an entry":  {gone, acme, "acme/connector-harborlog"},
		"a version": {repo(t, [3]string{quiet, "version: 1.2.0", "version: 1.2.0+rebuilt"}), quiet, "1.2.0"},
	} {
		d, fs, err := Compose(c.files, prev, ComposeRequest{Now: clock, Rules: rules})
		if err != nil || d != nil || len(fs) != 1 || fs[0].File != c.file || fs[0].Rule != RuleImmutable || !strings.Contains(fs[0].Text, c.what) {
			t.Errorf("%s that is gone: %v, %v, %+v; want one finding of %s in %s", name, d != nil, err, fs, RuleImmutable, c.file)
		}
	}
}

// A published version keeps its plugin.yaml, at the artifact that it had, too.
func TestComposeRefusesAnotherManifestDigest(t *testing.T) {
	const file, was = "plugins/contrib/runbooks.yaml", "e4ab4e3b1493d5a997b4e51cdefbaa10570ef3ea9432bd72e7b6a89654ceb7f6"
	prev := compose(t, repo(t), nil, nil)
	d, fs, err := Compose(repo(t, [3]string{file, "manifestDigest: sha256:" + was, "manifestDigest: sha256:" + strings.Repeat("0", 64)}), prev, ComposeRequest{Now: clock, Rules: rules})
	if err != nil || d != nil || len(fs) != 1 || fs[0].File != file || fs[0].Rule != RuleImmutable {
		t.Errorf("another manifestDigest of a published version: %v, %v, %+v; want one finding of %s", d != nil, err, fs, RuleImmutable)
	}
}

// A document is of the index that the client asked for: one key may sign several, and a server
// that hands out another one would replace this one and, by its serial, freeze it.
func TestReadRefusesTheDocumentOfAnotherIndex(t *testing.T) {
	b := written(t, compose(t, repo(t), nil, nil))
	b = []byte(strings.Replace(string(b), `"name": "project"`, `"name": "beta"`, 1))
	for _, seen := range []uint64{0, 99} { // whatever its serial says
		if d, err := Read(b, "project", clock, seen); !errors.Is(err, ErrOther) || d != nil {
			t.Errorf("the document of beta read for the index project, at the serial %d: %v", seen, err)
		}
	}
	if _, err := Read(b, "beta", clock, 0); err != nil {
		t.Errorf("read for its own index: %v", err)
	}
}

// At 1.0 one content has one form, and the bytes are signed: a document in another form is
// one that a second reader of the same bytes may read otherwise.
func TestReadRefusesAnotherForm(t *testing.T) {
	b := string(written(t, compose(t, repo(t), nil, nil)))
	for name, e := range map[string][2]string{
		"a member twice":             {`"serial": 1`, `"serial": 1, "serial": 99`},
		"the version twice":          {`"indexVersion": "1.0"`, `"indexVersion": "2.0", "indexVersion": "1.0"`},
		"a name in another case":     {`"serial"`, `"SERIAL"`},
		"an unknown field in a part": {`"requires": {`, `"requires": {"later": 1,`},
		"other spaces":               {`"serial": 1`, `"serial":  1`},
	} {
		if !strings.Contains(b, e[0]) {
			t.Fatalf("the document holds no %s", e[0])
		}
		if d, err := Read([]byte(strings.Replace(b, e[0], e[1], 1)), "project", clock, 0); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v, %v; want ErrFormat", name, d != nil, err)
		}
	}
}

// entry returns an entry that every rule of the project index admits.
func entry(t testing.TB) Plugin {
	t.Helper()
	d := compose(t, repo(t), nil, nil)
	b, err := json.Marshal(d.Plugins[0])
	var p Plugin
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		t.Fatal(err)
	}
	p.Versions = p.Versions[:1]
	return p
}

// Each rule of the lint refuses with one finding that names it, in the project index. In
// another index the rules of content warn, and the format, the reserved owners and a
// plugin of the dashboard server stay refusals (08-profiles-roadmap-adrs.md, T7 and L22;
// 07-c4-plugin-sdk.md, "What the project index does not list").
func TestLintRefusals(t *testing.T) {
	if fs := (Rules{Project: true, Marks: rules.Marks, Tiers: rules.Tiers}).Lint(entry(t)); len(fs) != 0 {
		t.Fatalf("the entry of the test: %+v", fs)
	}
	for _, c := range []struct {
		name string
		edit func(p *Plugin, v *Release)
		rule string
		soft bool // a warning in an index that is not the project's
	}{
		{"no source", func(p *Plugin, _ *Release) { p.Source = "" }, RuleSource, true},
		{"no support", func(p *Plugin, _ *Release) { p.Support = nil }, RuleSupport, true},
		{"an empty support", func(p *Plugin, _ *Release) { p.Support = &Support{} }, RuleSchema, false},
		{"a broader credential", func(_ *Plugin, v *Release) { v.Integrates[0].Credential = "broader" }, RuleCredit, true},
		{"a licence that is not open", func(_ *Plugin, v *Release) { v.License = "BUSL-1.1" }, RuleLicence, true},
		{"a licence of its own", func(_ *Plugin, v *Release) { v.License = "Apache-2.0 OR LicenseRef-acme" }, RuleLicence, true},
		{"an open licence and one that is not", func(_ *Plugin, v *Release) { v.License = "MIT AND (Apache-2.0 AND Elastic-2.0)" }, RuleLicence, true},
		{"no expression", func(_ *Plugin, v *Release) { v.License = "Apache-2.0 OR" }, RuleSchema, false},
		{"an expression without end", func(_ *Plugin, v *Release) { v.License = strings.Repeat("(", 2000) + "MIT" + strings.Repeat(")", 2000) }, RuleSchema, false},
		{"a process under commercial terms", func(_ *Plugin, v *Release) { v.Integrates[0].License = "LicenseRef-commercial" }, RuleDriven, true},
		{"a mark in the title", func(p *Plugin, _ *Release) { p.Title = "Gravatone connector for harborlog" }, RuleMark, true},
		{"a mark in a content path", func(_ *Plugin, v *Release) { v.Content = []string{"runbooks/gravatone-host.md"} }, RuleMark, true},
		{"the word certified", func(p *Plugin, _ *Release) { p.Title = "Certified connector for harborlog" }, RuleTier, true},
		{"the word official", func(p *Plugin, _ *Release) { p.Title = "Official connector for harborlog" }, RuleTier, true},
		{"the word compliant", func(p *Plugin, _ *Release) { p.Title = "Compliant connector for harborlog" }, RuleTier, true},
		{"a product tier", func(p *Plugin, _ *Release) { p.Title = "Enterprise connector for harborlog" }, RuleTier, true},
		{"the system before the noun", func(p *Plugin, _ *Release) { p.ID = "acme/harborlog-connector" }, RuleName, true},
		{"a title without for", func(p *Plugin, _ *Release) { p.Title = "Harborlog connector" }, RuleName, true},
		{"a plugin.json", func(_ *Plugin, v *Release) { v.Content = []string{"panels/plugin.json"} }, RuleDashboard, false},
		{"an artifact by tag", func(_ *Plugin, v *Release) { v.Artifact = "oci://registry.example.com/acme/x:0.1.0" }, RuleDigest, false},
		{"another publisher", func(p *Plugin, _ *Release) { p.Publisher.ID = "beta" }, RuleSchema, false},
		{"no key", func(p *Plugin, _ *Release) { p.Publisher.Keys = nil }, RuleSchema, false},
		{"what is no key", func(p *Plugin, _ *Release) { p.Publisher.Keys = []string{"ssh-ed25519 AAAA"} }, RuleSchema, false},
		{"a version of two numbers", func(_ *Plugin, v *Release) { v.Version = "1.2" }, RuleSchema, false},
		{"requires of numbers", func(_ *Plugin, v *Release) { v.Requires = json.RawMessage(`{"definitions": {"tools": [0.1]}}`) }, RuleSchema, false},
		{"a runtime twice", func(_ *Plugin, v *Release) { v.Runtimes = []string{"remote", "remote"} }, RuleSchema, false},
		{"a level of no harness", func(_ *Plugin, v *Release) { v.Attestations[0].Level = "gold" }, RuleSchema, false},
	} {
		for _, project := range []bool{true, false} {
			p := entry(t)
			c.edit(&p, &p.Versions[0])
			fs := Rules{Project: project, Marks: rules.Marks, Tiers: rules.Tiers}.Lint(p)
			if len(fs) != 1 || fs[0].Rule != c.rule || fs[0].Text == "" || fs[0].Warning != (c.soft && !project) {
				t.Errorf("%s, project %v: %+v; want one finding of %s", c.name, project, fs, c.rule)
			}
		}
	}
	// A tier is looked for in the name and the title, not in the name of the publisher.
	pro := entry(t)
	pro.ID, pro.Publisher.ID = "pro-labs/connector-harborlog", "pro-labs"
	if fs := (Rules{Project: true, Marks: rules.Marks, Tiers: rules.Tiers}).Lint(pro); len(fs) != 0 {
		t.Errorf("the publisher pro-labs: %+v", fs)
	}
	for _, owner := range []string{"aiops", "contrib"} {
		p := entry(t)
		p.ID, p.Publisher.ID = owner+"/connector-harborlog", owner
		if fs := (Rules{Project: true}).Lint(p); len(fs) != 0 {
			t.Errorf("%s in the project index: %+v", p.ID, fs)
		}
		if fs := (Rules{}).Lint(p); len(fs) != 1 || fs[0].Rule != RuleReserved || fs[0].Warning {
			t.Errorf("%s in another index: %+v", p.ID, fs)
		}
	}
}

// An id with no version is its newest version that was not taken down, and a version that
// was is refused with the reason, where it is asked for by name.
func TestResolveSkipsAYankedVersion(t *testing.T) {
	d := compose(t, repo(t), nil, nil)
	if r, err := d.Resolve("acme/connector-harborlog", ""); err != nil || r.Version != "0.9.0" || r.ID != "acme/connector-harborlog" || r.RenamedFrom != "" {
		t.Errorf("no version: %+v, %v", r, err)
	}
	if r, err := d.Resolve("acme/connector-harborlog", "0.1.0"); err != nil || r.Version != "0.1.0" {
		t.Errorf("0.1.0: %+v, %v", r, err)
	}
	if _, err := d.Resolve("acme/connector-harborlog", "0.10.0"); !errors.Is(err, ErrYanked) || !strings.Contains(err.Error(), "drops the severity") {
		t.Errorf("a yanked version: %v", err)
	}
	for _, c := range [][2]string{{"acme/connector-harborlog", "3.0.0"}, {"acme/nothing", ""}, {"", ""}} {
		if _, err := d.Resolve(c[0], c[1]); !errors.Is(err, ErrNotListed) {
			t.Errorf("%q: %v", c, err)
		}
	}
	for i := range d.Plugins[0].Versions {
		d.Plugins[0].Versions[i].Yanked = "all of it"
	}
	if _, err := d.Resolve("acme/connector-harborlog", ""); !errors.Is(err, ErrNotListed) {
		t.Errorf("every version taken down: %v", err)
	}
}

// A renamed plugin answers with the id that took its place and says from which it came; a
// version that the old entry still lists is the old artifact, so an installed site keeps
// working. A rename is followed once.
func TestResolveFollowsRenamedTo(t *testing.T) {
	d := compose(t, repo(t), nil, nil)
	for _, v := range []string{"", "1.2.0"} {
		if r, err := d.Resolve("beta/night-hours", v); err != nil || r.ID != "beta/quiet-hours" || r.RenamedFrom != "beta/night-hours" || r.Version != "1.2.0" {
			t.Errorf("version %q: %+v, %v", v, r, err)
		}
	}
	if r, err := d.Resolve("beta/night-hours", "1.1.0"); err != nil || r.ID != "beta/night-hours" || r.RenamedFrom != "" || !strings.Contains(r.Artifact, "/night-hours@") {
		t.Errorf("a version of the old id: %+v, %v", r, err)
	}
	d.Plugins[2].RenamedTo = "contrib/runbooks"
	if _, err := d.Resolve("beta/night-hours", ""); !errors.Is(err, ErrNotListed) {
		t.Errorf("a rename of a rename: %v", err)
	}
}

// No bytes make Read panic, and what it reads at 1.0 it writes again as the same bytes.
func FuzzRead(f *testing.F) {
	golden, err := os.ReadFile("testdata/document.json")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(golden)
	f.Add([]byte(`{"indexVersion": "1.3", "name": "project", "serial": 1, "expires": "2027-01-01T00:00:00Z", "plugins": [], "later": 1}`))
	f.Add([]byte(`{"indexVersion": "1.0", "plugins": null}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		d, err := Read(b, "project", clock, 0)
		if err != nil {
			return
		}
		if w, err := d.Bytes(); d.IndexVersion == Version && (err != nil || !bytes.Equal(w, b)) {
			t.Fatalf("%v\n%s\n%s", err, b, w)
		}
	})
}
