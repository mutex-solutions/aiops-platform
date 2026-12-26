// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"go.yaml.in/yaml/v3"
)

// program runs a script of the lab with the stand-ins of dir before the programs of this machine, and
// returns what it said.
func program(t testing.TB, dir string, env []string, argv ...string) (string, error) {
	t.Helper()
	c := exec.Command("sh", argv...)
	c.Env = append(append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH")), env...)
	b, err := c.CombinedOutput()
	return string(b), err
}

// The programs of the lab are for a machine that no test has, so each has to be a program at least, and what
// it fetches or runs is at the pin that the register has read.
func TestTheProgramsRunWhatTheRegisterHas(t *testing.T) {
	register := read1(t, "../../../tools/upstream-components.yaml")
	var all string
	files, _ := filepath.Glob("../../*/*.sh")
	more, _ := filepath.Glob("*.sh")
	files = append(append(files, more...), "../../estate/bin/kubectl")
	for _, f := range files {
		if b, err := exec.Command("sh", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", f, b)
		}
		if i, err := os.Stat(f); err != nil || i.Mode()&0o111 == 0 {
			t.Errorf("%s is no program: %v", f, err)
		}
		all += read1(t, f)
	}
	if len(files) < 7 {
		t.Fatalf("the programs are %q", files)
	}
	for _, f := range []string{"../../host/user-data.yaml", "../../host/network-config.yaml", "../../estate/cluster.yaml", "../../estate/controller/shop.yaml"} {
		d := yaml.NewDecoder(strings.NewReader(read1(t, f)))
		for {
			if err := d.Decode(&object{}); err == io.EOF {
				break
			} else if err != nil {
				t.Errorf("%s: %v", f, err)
				break
			}
		}
	}
	manifests, _ := filepath.Glob("../../estate/apps/shop/*.yaml")
	for _, f := range manifests {
		all += read1(t, f)
	}
	pins := slices.Compact(slices.Sorted(slices.Values(regexp.MustCompile(`\b[0-9a-f]{64}\b`).FindAllString(all, -1))))
	if len(pins) != 9 { // kind, its node, the release of the controller and three images of it, the host, the database, the model server
		t.Errorf("%d pins: %q", len(pins), pins)
	}
	for _, p := range pins {
		if !strings.Contains(register, p) {
			t.Errorf("the register does not have the pin %s", p)
		}
	}
}

// What the controller applies is whole: every file is in the list, and each selector finds its pods.
func TestTheTreeIsWhole(t *testing.T) {
	var list struct{ Resources []string }
	if err := yaml.Unmarshal([]byte(read1(t, "../../estate/apps/shop/kustomization.yaml")), &list); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("../../estate/apps/shop/*.yaml")
	for _, f := range files {
		if name := filepath.Base(f); name != "kustomization.yaml" && !slices.Contains(list.Resources, name) {
			t.Errorf("nothing applies %s", name)
		}
	}
	if len(list.Resources) != len(files)-1 {
		t.Errorf("the list has %q", list.Resources)
	}
	all := manifests(t, "../../estate/apps")
	at := func(o object, path ...string) object {
		for _, p := range path {
			o, _ = o[p].(object)
		}
		return o
	}
	for name, o := range all {
		kind, app, _ := strings.Cut(name, "/")
		o := o.(object)
		switch kind {
		case "deployment", "statefulset":
			if at(o, "spec", "selector", "matchLabels")["app"] != app || at(o, "spec", "template", "metadata", "labels")["app"] != app {
				t.Errorf("the selector of %s finds no pod of it", name)
			}
		case "service":
			if all["deployment/"+app] == nil && all["statefulset/"+app] == nil || at(o, "spec", "selector")["app"] != app {
				t.Errorf("no pod is behind %s", name)
			}
		}
	}
}

// The model of an arm goes to the end of the patch of the site, in the place of the one before it, and the
// kernel starts again.
func TestTheSiteTakesTheModelOfAnArm(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "bin/docker"), "#!/bin/sh\necho \"docker $*\" >> "+dir+"/calls\n", 0o755)
	healthy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer healthy.Close()
	const own = "# The rows of the site.\n- {id: paging, config: {watchdog: expected}}\n"
	put(t, filepath.Join(dir, "patch/aiops.patch.yml"), own, 0o600)
	for _, model := range []string{"one/a-27b@" + revision, "two/b-31b@" + revision} {
		if said, err := program(t, dir+"/bin", []string{"SITE_HEALTH=" + healthy.URL}, "bind.sh", dir, model, "http://192.0.2.10:8000/v1", "131072", "8192"); err != nil {
			t.Fatalf("%v: %s", err, said)
		}
		text := read1(t, filepath.Join(dir, "patch/aiops.patch.yml"))
		var rows []struct {
			ID      string
			Enabled *bool
			Config  struct {
				BaseURL string `yaml:"baseURL"`
				Models  []struct {
					Alias, Provider, Model string
					ContextTokens          int `yaml:"contextTokens"`
				}
				Budget struct{ Runs int }
			}
		}
		if err := yaml.Unmarshal([]byte(text), &rows); err != nil || !strings.HasPrefix(text, own) || len(rows) != 3 {
			t.Fatalf("the patch is %v\n%s", err, text)
		}
		if g := rows[1]; g.ID != "llm-gateway" || g.Config.Models[0].Model != model || g.Config.Models[0].ContextTokens != 131072 || g.Config.Budget.Runs < 144 {
			t.Errorf("the gateway gets %+v", g)
		}
		if p := rows[2]; p.ID != "llm-provider-openai-compatible" || p.Enabled == nil || !*p.Enabled || p.Config.BaseURL != "http://192.0.2.10:8000/v1" {
			t.Errorf("the provider gets %+v", p)
		}
	}
	if got := read1(t, dir+"/calls"); got != strings.Repeat("docker restart aiops-self-host-full-kernel-1\n", 2) {
		t.Errorf("the runtime is asked %q", got)
	}
	for _, args := range [][]string{{"one/a-27b", "http://x/v1", "1", "1"}, {"one/a@" + revision, "http://x/v1\n- {id: x}", "1", "1"}, {"one/a@" + revision, "http://x/v1", "many", "1"}} {
		if said, err := program(t, dir+"/bin", nil, append([]string{"bind.sh", dir}, args...)...); err == nil || !strings.Contains(said, "is not of the form") {
			t.Errorf("%q: %v, %s", args, err, said)
		}
	}
}

// Weights come from the repository that the file names, each file at its hash, and nothing is served that the
// file does not name or that holds code.
func TestTheWeightsOfAnArm(t *testing.T) {
	files := map[string]string{"LICENSE": "a licence", "config.json": "{}", "part/model-1.safetensors": "numbers"}
	var other atomic.Bool
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/one/a-27b/tree/"+revision {
			fmt.Fprintf(w, `[{"type":"directory","path":"part"},{"type":"file","path":".gitattributes"},{"type":"file","path":"LICENSE"},{"type":"file","path":"config.json"},{"type":"file","path":"part/model-1.safetensors","lfs":{"oid":"%x"}}]`, sha256.Sum256([]byte("numbers")))
			return
		}
		text, ok := files[strings.TrimPrefix(r.URL.Path, "/one/a-27b/resolve/"+revision+"/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if other.Load() {
			text += " and more"
		}
		_, _ = w.Write([]byte(text))
	}))
	defer hub.Close()
	dir := t.TempDir()
	put(t, filepath.Join(dir, "bin/docker"), "#!/bin/sh\necho \"docker $*\"\n", 0o755)
	do := func(args ...string) (string, error) {
		return program(t, dir+"/bin", []string{"WEIGHTS_HUB=" + hub.URL}, append([]string{"weights.sh"}, args...)...)
	}
	listed, err := do("list", "one/a-27b", revision)
	if err != nil {
		t.Fatalf("%v: %s", err, listed)
	}
	want := "repository: one/a-27b\nrevision: " + revision + "\nlicence: READ IT\nlicence-file: LICENSE\n"
	for _, name := range []string{"LICENSE", "config.json", "part/model-1.safetensors"} {
		want += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(files[name])), name)
	}
	if listed != want {
		t.Fatalf("list says\n%swant\n%s", listed, want)
	}
	if said, err := do("fetch", put1(t, dir, "unread", listed), dir+"/w"); err == nil || !strings.Contains(said, "neither Apache-2.0 nor MIT") {
		t.Errorf("weights whose licence nobody read: %v, %s", err, said)
	}
	good := strings.Replace(listed, "READ IT", "MIT", 1)
	arm := put1(t, dir, "arm", strings.TrimSpace(good))
	for range 2 { // the second time there is nothing to fetch
		if said, err := do("fetch", arm, dir+"/w"); err != nil {
			t.Fatalf("%v: %s", err, said)
		}
	}
	for name, text := range files {
		if got := read1(t, filepath.Join(dir, "w", name)); got != text {
			t.Errorf("%s holds %q", name, got)
		}
	}
	said, err := do("serve", arm, dir+"/w", "8000", "--max-model-len", "131072")
	if err != nil || !strings.Contains(said, " --model /weights --served-model-name one/a-27b@"+revision+" --max-model-len 131072") || strings.Contains(said, "trust") {
		t.Errorf("serve: %v, %s", err, said)
	}
	if said, err := do("serve", arm, dir+"/w", "8000", "--trust-remote-code"); err == nil {
		t.Errorf("code of the repository is loaded: %s", said)
	}
	put(t, filepath.Join(dir, "w/modeling.py"), "import os\n", 0o644)
	if said, err := do("serve", arm, dir+"/w", "8000"); err == nil || !strings.Contains(said, "does not name: modeling.py") {
		t.Errorf("a file that nobody read is served: %v, %s", err, said)
	}
	other.Store(true)
	if said, err := do("fetch", arm, dir+"/x"); err == nil || !strings.Contains(said, "another SHA-256") {
		t.Errorf("another file is taken: %v, %s", err, said)
	}
	for name, text := range map[string]string{
		"code":                 good + strings.Repeat("0", 64) + "  modeling.py\n",
		"no licence file":      strings.Replace(good, "licence-file: LICENSE", "licence-file: COPYING", 1),
		"a revision by a name": strings.Replace(good, revision, "main", 1),
		"a barred family":      strings.Replace(good, "one/a-27b", "x/Llama-4-Scout", 1),
	} {
		if said, err := do("fetch", put1(t, dir, "bad", strings.TrimSpace(text)), dir+"/y"); err == nil {
			t.Errorf("%s: taken: %s", name, said)
		}
	}
}

// The way out is closed for each network of the site but not to private addresses, and the probe says so only
// where this machine itself gets out.
func TestTheWayOutOfTheSite(t *testing.T) {
	dir := t.TempDir()
	put(t, filepath.Join(dir, "docker"), "#!/bin/sh\ncase \"$*\" in *'network ls'*) echo 0a1b2c; echo 3d4e5f ;; *inspect*) echo 1 ;; esac\n", 0o755)
	put(t, filepath.Join(dir, "iptables"), "#!/bin/sh\n[ \"$1\" != -C ] || { [ -e "+dir+"/on ]; exit; }\n[ \"$1\" != -N ] || exit 0\necho \"$*\"\n", 0o755)
	// timeout stands for the attempt: it gets out unless a file says no, and through nsenter by another one.
	put(t, filepath.Join(dir, "timeout"), "#!/bin/sh\n[ ! -e "+dir+"/${SIDE:-here}-shut ]\n", 0o755)
	put(t, filepath.Join(dir, "nsenter"), "#!/bin/sh\nshift\nSIDE=site exec \"$@\"\n", 0o755)
	do := func(what string) (string, error) { return program(t, dir, nil, "../../estate/egress.sh", what) }
	rules, err := do("deny")
	lines := strings.Split(strings.TrimSpace(rules), "\n")
	if err != nil || len(lines) != 9 || lines[6] != "-A SITE-OUT -j DROP" || lines[7] != "-I DOCKER-USER -i br-0a1b2c -j SITE-OUT" || lines[8] != "-I DOCKER-USER -i br-3d4e5f -j SITE-OUT" {
		t.Fatalf("deny: %v\n%s", err, rules)
	}
	for _, r := range lines[:6] {
		if !regexp.MustCompile(`^-A SITE-OUT -d [0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+ -j RETURN$`).MatchString(r) {
			t.Errorf("the rule %q", r)
		}
	}
	put(t, filepath.Join(dir, "on"), "", 0o644)
	if rules, err := do("allow"); err != nil || strings.Count(rules, "-D DOCKER-USER -i br-") != 2 {
		t.Errorf("allow: %v\n%s", err, rules)
	}
	if said, err := do("probe"); err == nil || !strings.Contains(said, "the site reaches") {
		t.Errorf("a site that gets out: %v, %s", err, said)
	}
	put(t, filepath.Join(dir, "site-shut"), "", 0o644)
	if said, err := do("probe"); err != nil {
		t.Errorf("a site that is shut off: %v, %s", err, said)
	}
	put(t, filepath.Join(dir, "here-shut"), "", 0o644)
	if said, err := do("probe"); err == nil || !strings.Contains(said, "shows nothing") {
		t.Errorf("a machine that gets nowhere: %v, %s", err, said)
	}
}
