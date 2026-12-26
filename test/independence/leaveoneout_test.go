// SPDX-License-Identifier: Apache-2.0

package independence

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
)

var update = flag.Bool("update", false, "write the golden files of the leave-one-out render")

// own are the bundles of the edition itself: the core, the infrastructure and the pillars, what a self-host
// and a developer's machine add, and the commands. Any other bundle that a profile lists carries an upstream,
// as the default stack, its agent, its dashboards and its connector pack do, until a decision puts it here
// (ADR-054, the addition of 2026-12-25).
var own = []string{"aiops-core", "aiops-base", "aiops-pillars-mvp", "aiops-selfhost", "aiops-dev", "aiops-cli"}

// without is what a profile is without one upstream bundle: the keys that nobody provides any more, and the
// rows that would stay PENDING, each with the keys that it waits for. A golden file has one for each such
// bundle of its profile.
type without struct {
	Lost    []string            `yaml:"lost,flow"`
	Pending map[string][]string `yaml:"pending"`
}

// release is the module table of the release with its bindings and the files that it ships.
type release struct {
	mods  boot.ModuleTable
	man   boot.DistManifest
	files fs.FS
}

func load(t *testing.T) release {
	t.Helper()
	reg, signed, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := boot.ReadDistribution("distribution.yaml", signed)
	if err != nil {
		t.Fatal(err)
	}
	return release{reg.Modules, d.Bindings(), dist.Shipped()}
}

// profile is a profile.yaml.
type profile struct {
	Kind    string   `yaml:"kind,omitempty"`
	Bundles []string `yaml:"bundles,flow"`
}

func (r release) profile(t *testing.T, name string) (p profile) {
	t.Helper()
	b, err := fs.ReadFile(r.files, "profiles/"+name+"/profile.yaml")
	if err == nil {
		err = yaml.Unmarshal(b, &p)
	}
	if err != nil || len(p.Bundles) == 0 {
		t.Fatalf("the profile %s: %+v, %v", name, p, err)
	}
	return p
}

// render admits the profile name with the content of p, as aiopsctl profile render does.
func (r release) render(name string, p profile) (boot.Admission, []boot.Warning, error) {
	b, err := yaml.Marshal(p)
	if err != nil {
		return boot.Admission{}, nil, err
	}
	home := fstest.MapFS{"profiles/" + name + "/profile.yaml": {Data: b}}
	c, warnings, err := boot.Compose(boot.Sources{Profile: name, Home: home, Bundles: r.files}, boot.Options{Server: p.Kind == "" && !slices.Contains(p.Bundles, "aiops-cli"), Modules: r.mods})
	if err != nil {
		return boot.Admission{}, warnings, err
	}
	return boot.AdmitWith(boot.WithLoader(c), boot.GateInput{Entry: boot.EntryBoot, Mods: r.mods, Bindings: r.man}, nil), warnings, nil
}

// keys are those that an active row provides in the root realm.
func keys(a boot.Admission) map[string]bool {
	out := map[string]bool{}
	for _, p := range a.Graph.Providers {
		out[p.Key] = out[p.Key] || p.Realm == ""
	}
	return out
}

// pending are the rows that would not become ACTIVE, with what each waits for: a key that no row provides, or
// one whose provider is itself PENDING. The render warns of the first kind alone.
func pending(a boot.Admission) map[string][]string {
	out := map[string][]string{}
	provided := keys(a)
	for _, w := range a.Warnings {
		if w.Rule != boot.RuleNoProvider {
			continue
		}
		for _, row := range w.Rows {
			out[row] = []string{}
		}
	}
	add := func(row, key string) bool {
		if key == "" || slices.Contains(out[row], key) {
			return false
		}
		out[row] = append(out[row], key)
		return true
	}
	for row := range out {
		for _, k := range a.Graph.NeedsOf(row) {
			if !provided[k] {
				add(row, k)
			}
		}
	}
	for more := true; more; {
		more = false
		for _, e := range a.Graph.Edges {
			if _, waits := out[e.To]; !waits {
				continue
			}
			if _, waits := out[e.From]; !waits {
				out[e.From], more = []string{}, true
			}
			more = add(e.From, e.Key) || more
		}
	}
	for _, ks := range out {
		slices.Sort(ks)
	}
	return out
}

// judge says what check U4 has against the profile name without the bundle out, and what the profile is then.
// whole is the profile as it is shipped.
func (r release) judge(name string, p profile, whole boot.Admission, out string) (without, []string) {
	less := p
	less.Bundles = slices.DeleteFunc(slices.Clone(p.Bundles), func(b string) bool { return b == out })
	a, warnings, err := r.render(name, less)
	if err != nil {
		return without{}, []string{fmt.Sprintf("it does not render: %v", err)}
	}
	var bad []string
	for _, w := range warnings {
		bad = append(bad, fmt.Sprintf("a layer speaks of what is gone: %v", w))
	}
	if a.Refused() || len(a.Gate.Detached) > 0 {
		bad = append(bad, fmt.Sprintf("it does not boot, and the gate detaches %q:\n%s", a.Gate.Detached, strings.Join(a.Diagnostics(), "\n")))
	}
	is, has, left := without{Lost: []string{}, Pending: pending(a)}, keys(a), a.Required
	for k := range keys(whole) {
		if !has[k] {
			is.Lost = append(is.Lost, k)
			if slices.Contains(whole.Required.Keys, k) {
				bad = append(bad, fmt.Sprintf("the required key %q has no provider", k))
			}
		}
	}
	slices.Sort(is.Lost)
	for _, k := range whole.Required.Keys { // so that no bundle takes a requirement away with it
		if !slices.Contains(left.Keys, k) {
			bad = append(bad, fmt.Sprintf("the key %q is required no more", k))
		}
	}
	for row, ks := range is.Pending {
		if slices.Contains(whole.Required.Rows, row) {
			bad = append(bad, fmt.Sprintf("the required row %q waits for %q", row, ks))
		}
		for _, pr := range a.Graph.Providers {
			if slices.Contains(pr.Rows, row) && slices.Contains(whole.Required.Keys, pr.Key) {
				bad = append(bad, fmt.Sprintf("the row %q, which provides the required key %q, waits for %q", row, pr.Key, ks))
			}
		}
	}
	slices.Sort(bad)
	return is, bad
}

// TestEachProfileWithoutEachUpstreamBundle is check U4 (ADR-054 decision 11; 00-decisions.md section 6.3):
// each shipped profile, without one upstream bundle that it lists, renders and is admitted, keeps each required
// key and row, and leaves no row PENDING that its golden file testdata/<profile>.yaml does not list. The file
// also says which keys are lost, which is the capability that went with the bundle.
func TestEachProfileWithoutEachUpstreamBundle(t *testing.T) {
	r := load(t)
	profiles, err := fs.Glob(r.files, "profiles/*/profile.yaml")
	if err != nil || len(profiles) < 6 {
		t.Fatalf("the release ships the profiles %q, %v", profiles, err)
	}
	var golden []string
	for _, file := range profiles {
		name := path.Base(path.Dir(file))
		golden = append(golden, filepath.Join("testdata", name+".yaml"))
		t.Run(name, func(t *testing.T) {
			p := r.profile(t, name)
			whole, warnings, err := r.render(name, p)
			if err != nil || len(warnings) > 0 || whole.Refused() || len(pending(whole)) > 0 {
				t.Fatalf("the profile as it is shipped: %v, %v, and these rows wait: %v\n%s", err, warnings, pending(whole), strings.Join(whole.Diagnostics(), "\n"))
			}
			got := map[string]without{}
			for _, b := range p.Bundles {
				if slices.Contains(own, b) {
					continue
				}
				is, bad := r.judge(name, p, whole, b)
				if len(bad) > 0 {
					t.Errorf("%s without %s:\n%s", name, b, strings.Join(bad, "\n"))
				}
				got[b] = is
			}
			compare(t, golden[len(golden)-1], got)
		})
	}
	files, err := filepath.Glob("testdata/*.yaml")
	if err != nil || !slices.Equal(files, golden) {
		t.Errorf("the golden files are %q, %v; want one for each profile, %q", files, err, golden)
	}
}

func compare(t *testing.T, file string, got map[string]without) {
	t.Helper()
	b := bytes.NewBufferString("# What the profile is without each upstream bundle that it lists: the keys that nobody provides then, and the\n" +
		"# rows that wait, with what for (check U4). go test ./test/independence -run TestEachProfile -update writes it.\n")
	enc := yaml.NewEncoder(b)
	enc.SetIndent(2)
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != b.String() {
		t.Errorf("%s says\n%s\nand the profile is\n%s", file, want, b)
	}
}

// TestTheRenderSeesWhatIsMissing holds the check to a profile that would fail it: without the bundle of the
// infrastructure nothing provides the database, without the core no required row is there, and without the
// templates of the agent the fleet waits, and with it whoever needs the fleet.
func TestTheRenderSeesWhatIsMissing(t *testing.T) {
	r := load(t)
	const name = "self-host-full"
	p := r.profile(t, name)
	whole, _, err := r.render(name, p)
	if err != nil {
		t.Fatal(err)
	}
	for out, want := range map[string]string{"aiops-base": `the required key "sql" has no provider`, "aiops-core": `required row "reload" is absent`} {
		if _, bad := r.judge(name, p, whole, out); !strings.Contains(strings.Join(bad, "\n"), want) {
			t.Errorf("without %s the check has nothing on %q: %q", out, want, bad)
		}
	}
	is, bad := r.judge(name, p, whole, "agent-base")
	if len(bad) > 0 || !slices.Contains(is.Lost, "fleetTemplates") || !slices.Equal(is.Pending["fleet"], []string{"fleetTemplates"}) || !slices.Equal(is.Pending["fleet-agentapi"], []string{"fleet"}) {
		t.Errorf("without agent-base: %+v, %q", is, bad)
	}
	required := whole
	required.Required.Rows = append(slices.Clone(whole.Required.Rows), "fleet-agentapi")
	if _, bad := r.judge(name, p, required, "agent-base"); !strings.Contains(strings.Join(bad, "\n"), `the required row "fleet-agentapi" waits for ["fleet"]`) {
		t.Errorf("a required row that waits for a provider that waits: %q", bad)
	}
	if got := slices.Sorted(maps.Keys(is.Pending)); len(got) < 2 {
		t.Errorf("the rows %q wait", got)
	}
}

// TestNoProfileListsAnOptionalBundle: the bundles whose rows wrap one upstream that the core never needs are
// listed by no shipped profile (00-decisions.md section 6.3), and each is there for an operator to enable, but
// for those that the release holds back.
func TestNoProfileListsAnOptionalBundle(t *testing.T) {
	r := load(t)
	optional := []string{"aiops-chatops-slack", "aiops-chatops-slack-cli", "aiops-oncall-external"}
	for _, b := range optional {
		if _, err := fs.Stat(r.files, "bundles/"+b+"/bundle.yaml"); err != nil {
			t.Errorf("the release has no bundle %s: %v", b, err)
		}
	}
	if err := fs.WalkDir(dist.Withheld(), "bundles", func(p string, e fs.DirEntry, err error) error {
		if err == nil && path.Base(p) == "bundle.yaml" {
			optional = append(optional, path.Base(path.Dir(p)))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(optional, "aiops-harness-external") {
		t.Errorf("the optional bundles are %q", optional)
	}
	profiles, _ := fs.Glob(r.files, "profiles/*/profile.yaml")
	for _, file := range profiles {
		name := path.Base(path.Dir(file))
		for _, b := range r.profile(t, name).Bundles {
			if slices.Contains(optional, b) {
				t.Errorf("the profile %s lists the optional bundle %s", name, b)
			}
		}
	}
}

// TestEachRowIsInTheBundleOfItsUpstream holds the moves of the harness record, section 7.6: the dispatchers and
// the neutral tools are in aiops-base, what works with one dashboard server or one store dialect is in a bundle
// apart from the stack, and what wraps an optional upstream is in the bundle of that upstream alone.
func TestEachRowIsInTheBundleOfItsUpstream(t *testing.T) {
	want := map[string]string{"chat": "aiops-base", "tool-oncall-who": "aiops-base", "paging": "aiops-base", "annotator": "aiops-dashboards",
		"signal-ingest-alert-webhook": "aiops-datasources", "chat-surface-slack": "aiops-chatops-slack", "chat-commands-slack": "aiops-chatops-slack",
		"notifier-slack": "aiops-chatops-slack", "approval-surface-slack": "aiops-chatops-slack", "identity-link-slack": "aiops-chatops-slack",
		"command-slack": "aiops-chatops-slack-cli", "on-call-provider-external": "aiops-oncall-external", "harness-external": "aiops-harness-external",
		"tools-mcp-facade": "aiops-harness-external", "command-harness": "aiops-harness-external-cli"}
	got := map[string][]string{}
	for _, files := range []fs.FS{dist.Shipped(), dist.Withheld()} {
		bundles, err := fs.Glob(files, "bundles/*/bundle.yaml")
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range bundles {
			b, err := fs.ReadFile(files, file)
			if err != nil {
				t.Fatal(err)
			}
			for row := range want {
				if strings.Contains(string(b), "id: "+row+",") || strings.Contains(string(b), "id: "+row+"\n") {
					got[row] = append(got[row], path.Base(path.Dir(file)))
				}
			}
		}
	}
	for row, bundle := range want {
		if !slices.Equal(got[row], []string{bundle}) {
			t.Errorf("the row %s is in %q, want %s alone", row, got[row], bundle)
		}
	}
}
