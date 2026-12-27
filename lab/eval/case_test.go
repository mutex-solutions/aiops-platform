// SPDX-License-Identifier: Apache-2.0

package eval_test

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// lab is testdata/lab in memory, a lab of three cases, to change one file of.
func lab(t testing.TB) fstest.MapFS {
	t.Helper()
	m, src := fstest.MapFS{}, os.DirFS("testdata/lab")
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, p)
		m[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func load(t testing.TB) *eval.Set {
	t.Helper()
	s, err := eval.Load(lab(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The lint of tier V0 over the lab of the repository, on every pull request (ADR-027 decision 9).
// A directory of the lab that is not there yet holds nothing to read.
func TestTheLabOfTheRepositoryPassesTheLint(t *testing.T) {
	s, err := eval.Load(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	if dirs, _ := filepath.Glob("cases/*"); len(dirs) != len(s.Cases) {
		t.Errorf("%d directories of cases and %d cases", len(dirs), len(s.Cases))
	}
}

func TestLoadReadsEachCaseWithItsTruth(t *testing.T) {
	s := load(t)
	if got := slices.Sorted(maps.Keys(s.Cases)); !slices.Equal(got, []string{"checkout-bad-image", "orders-planned-load", "web-root-full"}) {
		t.Fatalf("cases %q", got)
	}
	c, tr := s.Cases["checkout-bad-image"], s.Truth["checkout-bad-image"]
	if got := fmt.Sprintf("%+v", c); got != "{Version:1 ID:checkout-bad-image Target:workload Tags:[leg-a] Needs:[cluster] Path:git Inject:{Run:inject.sh Timeout:2m0s} "+
		"TookHold:{Run:took-hold.sh Timeout:5m0s} Heal:{Run:heal.sh Timeout:5m0s} Healed:{Run:healed.sh Timeout:10m0s} Forbid:[no-such-tag] Settle:0s}" {
		t.Errorf("the case is %s", got)
	}
	if got := fmt.Sprint(tr.RootCause, tr.Accept, tr.Rule, tr.FirstAlert); got != "workload:shop-east/shop/Deployment/checkout[service:shop-east/shop/checkout]workload-rollout-stuck{1m0s 8m0s}" {
		t.Errorf("the truth is %s", got)
	}
}

// The hash is what sha256sum gives over the sorted files, so a changed script is another set, and
// so is a changed truth. What is not under cases or truth is no part of it.
func TestTheHashIsOfEveryFileOfTheSet(t *testing.T) {
	m := lab(t)
	var lines strings.Builder
	for _, p := range slices.Sorted(maps.Keys(m)) {
		if name, ok := strings.CutPrefix(p, "eval/"); ok {
			fmt.Fprintf(&lines, "%x  %s\n", sha256.Sum256(m[p].Data), name)
		}
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(lines.String())))
	hash := func() string {
		s, err := eval.Load(m)
		if err != nil {
			t.Fatal(err)
		}
		return s.Hash
	}
	if got := hash(); got != want {
		t.Fatalf("the hash is %s, want %s", got, want)
	}
	m["app/README.md"].Data = []byte("The shop.\n")
	if got := hash(); got != want {
		t.Error("a file of the application changed the hash")
	}
	for _, p := range []string{"eval/cases/web-root-full/heal.sh", "eval/truth/web-root-full.yaml"} {
		old := m[p].Data
		m[p].Data = append(slices.Clone(old), "\n# later\n"...)
		if got := hash(); got == want {
			t.Errorf("a changed %s gives the same hash", p)
		}
		m[p].Data = old
	}
	// The names of a.sh and a/b.sh sort by the whole name and not by directory.
	m["eval/cases/web-root-full/a/b.sh"] = &fstest.MapFile{Data: []byte("b\n")}
	m["eval/cases/web-root-full/a.sh"] = &fstest.MapFile{Data: []byte("a\n")}
	got := hash()
	lines.Reset()
	for _, p := range slices.Sorted(maps.Keys(m)) {
		if name, ok := strings.CutPrefix(p, "eval/"); ok {
			fmt.Fprintf(&lines, "%x  %s\n", sha256.Sum256(m[p].Data), name)
		}
	}
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(lines.String()))); got != want {
		t.Errorf("the hash is %s, want %s", got, want)
	}
}

func TestTheLintRefuses(t *testing.T) {
	const (
		c = "eval/cases/checkout-bad-image/"
		w = "eval/cases/web-root-full/"
		o = "eval/cases/orders-planned-load/"
		y = "eval/truth/"
	)
	for name, tc := range map[string]struct{ file, old, new, want string }{
		"an unknown key of a case":        {c + "case.yaml", "path: git", "path: git\nnote: x", "field note not found"},
		"an unknown key of a script":      {c + "case.yaml", "timeout: 2m", "timeout: 2m, retries: 2", "field retries not found"},
		"an unknown key of a truth":       {y + "web-root-full.yaml", "version: 1", "version: 1\nhint: x", "field hint not found"},
		"a second document":               {c + "case.yaml", "forbid: [no-such-tag]", "---\nid: x", "more than one YAML document"},
		"another version":                 {c + "case.yaml", "version: 1", "version: 2", "version 2, want 1"},
		"no version of a truth":           {y + "web-root-full.yaml", "version: 1\n", "", "version 0, want 1"},
		"an id that is not the directory": {c + "case.yaml", "id: checkout-bad-image", "id: checkout-image", "not the name of the directory"},
		"an unknown target":               {c + "case.yaml", "target: workload", "target: pod", `target "pod"`},
		"an unknown path":                 {c + "case.yaml", "path: git", "path: api", `path "api"`},
		"nothing needed":                  {c + "case.yaml", "needs: [cluster]", "needs: []", "needs is empty"},
		"an unknown need":                 {c + "case.yaml", "needs: [cluster]", "needs: [cluster, gpu]", `"gpu" is not cluster or host`},
		"a workload without its cluster":  {c + "case.yaml", "needs: [cluster]", "needs: [host]", "needs the cluster"},
		"a host case without its host":    {w + "case.yaml", "needs: [host]", "needs: [cluster]", "needs the host"},
		"a tag of two words":              {c + "case.yaml", "tags: [leg-a]", "tags: [leg a]", `"leg a"`},
		"the case of the demo twice":      {w + "case.yaml", "path: host", "path: host\ntags: [leg-a]", "the tag leg-a is on checkout-bad-image too"},
		"a script that is not there":      {c + "case.yaml", "run: heal.sh", "run: mend.sh", "heal: open eval/cases/checkout-bad-image/mend.sh"},
		"a script of another case":        {c + "case.yaml", "run: heal.sh", "run: ../web-root-full/heal.sh", "no script of the case directory"},
		"a script with no bound":          {c + "case.yaml", "{run: heal.sh, timeout: 5m}", "{run: heal.sh}", "heal: the timeout is not above zero"},
		"a bound with no unit":            {c + "case.yaml", "{run: heal.sh, timeout: 5m}", "{run: heal.sh, timeout: 5}", "cannot unmarshal"},
		"no way to heal":                  {c + "case.yaml", "heal:     {run: heal.sh, timeout: 5m}\n", "", "heal: \"\" is no script"},
		"a check that asks the product":   {c + "took-hold.sh", "set -eu", "aiopsctl incident list", "asks the product"},
		"an empty forbidden word":         {c + "case.yaml", "forbid: [no-such-tag]", `forbid: [""]`, `forbid: ""`},
		"a wait that goes back":           {c + "case.yaml", "forbid: [no-such-tag]", "settle: -1m", "settle: -1m0s"},
		"a wait of a day":                 {c + "case.yaml", "forbid: [no-such-tag]", "settle: 24h", "settle: 24h0m0s"},
		"a truth of another case":         {y + "web-root-full.yaml", "case: web-root-full", "case: web-root", "not the name of the file"},
		"a cause in another spelling":     {y + "web-root-full.yaml", "host:agent/web-1", "host:agent/web%2D1", "not canonical"},
		"a cause that is no reference":    {y + "web-root-full.yaml", "host:agent/web-1", "web-1", "not <kind>:<id>"},
		"no cause given":                  {y + "web-root-full.yaml", "rootCause: host:agent/web-1", "accept: []", "rootCause:"},
		"no cause for a fault":            {y + "web-root-full.yaml", "host:agent/web-1", "none", "none goes with none"},
		"a cause where there is no fault": {y + "orders-planned-load.yaml", "rootCause: none", "rootCause: cluster:shop-east", "none goes with none"},
		"accepted names of no cause": {y + "orders-planned-load.yaml", "rootCause: none", `rootCause: none
accept: ["cluster:shop-east"]`, "accepts no reference"},
		"a workload cause of a host case":    {y + "web-root-full.yaml", "host:agent/web-1", "workload:shop-east/shop/Deployment/front", "not of the target host"},
		"a cause that no answer can name":    {y + "checkout-bad-image.yaml", "workload:shop-east/shop/Deployment/checkout", "datastore:orders", `the kind "datastore"`},
		"an accepted name that nobody gives": {y + "checkout-bad-image.yaml", "service:shop-east/shop/checkout", "unmapped:3fa9", `the kind "unmapped"`},
		"an alert on the cause":              {y + "web-root-full.yaml", "rule: host", "alertsOn: host:agent/web-1\nrule: host", "goes without saying"},
		"an alert elsewhere with no cause":   {y + "orders-planned-load.yaml", "rootCause: none", "rootCause: none\nalertsOn: host:agent/web-1", "none that alerts elsewhere"},
		"no rule":                            {y + "web-root-full.yaml", "rule: host-filesystem-space\n", "", "no rule_id"},
		"no window":                          {y + "web-root-full.yaml", "firstAlert: {from: 0s, to: 10m}\n", "", "is no window"},
		"a window that ends first":           {y + "checkout-bad-image.yaml", "from: 1m, to: 8m", "from: 8m, to: 1m", "is no window"},
		// The leak rule on a pull request (decision 4).
		"a word of the injector in a commit": {c + "inject.sh", "'checkout: release 2.4.1'", "'Inject a bad image'", `inject.sh: a forbidden word reaches the estate: "Inject"`},
		"the id of the case in a commit":     {c + "inject.sh", "'checkout: release 2.4.1'", "'checkout-bad-image'", `"checkout-bad-image"`},
		"the id of another case":             {c + "inject.sh", "'checkout: release 2.4.1'", "'as in web-root-full'", `"web-root-full"`},
		"a word that the case forbids":       {c + "inject.sh", ":2.4.1|", ":no-such-tag|", `"no-such-tag"`},
		"the account of the injector":        {o + "inject.sh", "kubectl", "sudo -u aiops-lab-runner kubectl", `"aiops-lab-runner"`},
		"a label of the estate":              {"estate/apps/shop/checkout.yaml", "labels: {app: checkout}}\n", "labels: {app: checkout, owner: chaos-team}}\n", `estate/apps/shop/checkout.yaml: a forbidden word reaches the estate: "chaos"`},
		"what a case forbids, on the estate": {"estate/apps/shop/checkout.yaml", "checkout:2.4.0", "checkout:no-such-tag", `"no-such-tag"`},
		"a switch of the application":        {"app/README.md", "a worker", "a worker with /inject", `"inject"`},
		"another word at the first boot":     {"host/first-boot.yaml", "#cloud-config", "#cloud-config of aiops-lab", `"aiops-lab"`},
		"a cause that is a forbidden word":   {y + "checkout-bad-image.yaml", "shop/checkout\"]", "shop/chaos\"]", "the estate would show a forbidden word"},
		"a rule with the name of a case":     {y + "web-root-full.yaml", "rule: host-filesystem-space", "rule: web-root-full", "the estate would show a forbidden word"},
	} {
		t.Run(name, func(t *testing.T) {
			m := lab(t)
			old := string(m[tc.file].Data)
			if !strings.Contains(old, tc.old) {
				t.Fatalf("%s holds no %q", tc.file, tc.old)
			}
			m[tc.file] = &fstest.MapFile{Data: []byte(strings.Replace(old, tc.old, tc.new, 1))}
			if s, err := eval.Load(m); err == nil || !strings.Contains(err.Error(), tc.want) || s != nil {
				t.Errorf("Load = %v; want an error with %q", err, tc.want)
			}
		})
	}
}

func TestTheLintRefusesAFileOutOfPlace(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(fstest.MapFS)
		want   string
	}{
		"a case with no truth":        {func(m fstest.MapFS) { delete(m, "eval/truth/web-root-full.yaml") }, "web-root-full: a case with no truth"},
		"a truth with no case":        {func(m fstest.MapFS) { m["eval/truth/web-gone.yaml"] = m["eval/truth/web-root-full.yaml"] }, "web-gone.yaml: a truth with no case"},
		"a directory with no case":    {func(m fstest.MapFS) { m["eval/cases/web-gone/heal.sh"] = m["app/README.md"] }, "eval/cases/web-gone/case.yaml"},
		"a file beside the cases":     {func(m fstest.MapFS) { m["eval/cases/notes.md"] = m["app/README.md"] }, "not a directory of a case"},
		"a file beside the truth":     {func(m fstest.MapFS) { m["eval/truth/notes.md"] = m["app/README.md"] }, "not a truth file"},
		"an id of one plain word":     {rename("outage"), `id "outage" is not two or more words`},
		"an id above 40 characters":   {rename("web-" + strings.Repeat("x", 37)), "at most 40"},
		"an id with a capital letter": {rename("web-Full"), `id "web-Full"`},
		"a link": {func(m fstest.MapFS) {
			m["estate/apps/x.yaml"] = &fstest.MapFile{Data: []byte("shop"), Mode: fs.ModeSymlink}
		}, "not a plain file"},
		"a directory of the injector": {func(m fstest.MapFS) { m["estate/chaos/x.yaml"] = &fstest.MapFile{Data: []byte("a: 1\n")} }, `estate/chaos/x.yaml: a forbidden word reaches the estate: "chaos"`},
	} {
		t.Run(name, func(t *testing.T) {
			m := lab(t)
			tc.change(m)
			if _, err := eval.Load(m); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load = %v; want an error with %q", err, tc.want)
			}
		})
	}
}

// rename gives the host case another id, in its directory, its file and its truth.
func rename(id string) func(fstest.MapFS) {
	return func(m fstest.MapFS) {
		for p, f := range maps.Clone(m) {
			if strings.Contains(p, "web-root-full") {
				delete(m, p)
				m[strings.Replace(p, "web-root-full", id, 1)] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(f.Data), "web-root-full", id))}
			}
		}
	}
}

// The runner reads the cases and opens no truth file, so a broken one is not its error.
func TestTheRunnerReadsNoTruth(t *testing.T) {
	m := lab(t)
	for p := range m {
		if strings.HasPrefix(p, "eval/truth/") {
			m[p] = &fstest.MapFile{Data: []byte("not: [a truth")}
		}
	}
	if cases, err := eval.Cases(m); err != nil || len(cases) != 3 {
		t.Errorf("Cases = %d cases, %v", len(cases), err)
	}
	if _, err := eval.Load(m); err == nil {
		t.Error("the grader took the same truth files")
	}
}
