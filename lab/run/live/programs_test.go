// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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

	"github.com/mutex-solutions/aiops-platform/lab/eval"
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
	type row struct {
		ID      string
		Enabled *bool
		Config  struct {
			BaseURL string `yaml:"baseURL"`
			Models  []struct {
				Alias, Provider, Model string
				Price                  map[string]string
				ContextTokens          int `yaml:"contextTokens"`
			}
			Budget       struct{ Runs, USD string }
			AnswerFormat string `yaml:"answerFormat"`
			Extra        string
		}
	}
	for _, model := range []string{"one/a-27b@" + revision, "two/b-31b@" + revision} {
		if said, err := program(t, dir+"/bin", []string{"SITE_HEALTH=" + healthy.URL}, "bind.sh", dir, model, "http://192.0.2.10:8000/v1", "131072", "8192"); err != nil {
			t.Fatalf("%v: %s", err, said)
		}
		text := read1(t, filepath.Join(dir, "patch/aiops.patch.yml"))
		var rows []row
		if err := yaml.Unmarshal([]byte(text), &rows); err != nil || !strings.HasPrefix(text, own) || len(rows) != 3 {
			t.Fatalf("the patch is %v\n%s", err, text)
		}
		if g := rows[1]; g.ID != "llm-gateway" || g.Config.Models[0].Model != model || g.Config.Models[0].ContextTokens != 131072 || g.Config.Budget.Runs != "1000" {
			t.Errorf("the gateway gets %+v", g)
		}
		if p := rows[2]; p.ID != "llm-provider-openai-compatible" || p.Enabled == nil || !*p.Enabled || p.Config.BaseURL != "http://192.0.2.10:8000/v1" {
			t.Errorf("the provider gets %+v", p)
		}
		// The rows of a pinned arm are as they were before there was another one.
		if want := own + `# The model of this reading. bind.sh writes all below this line.
- id: llm-gateway
  config:
    models: [{alias: default, provider: openai-compatible, model: "` + model + `", price: {inputPerMillion: "0", cachedInputPerMillion: "0", outputPerMillion: "0"}, contextTokens: 131072, outputTokens: 8192}]
    budget: {runs: 1000}
- {id: llm-provider-openai-compatible, enabled: true, config: {baseURL: "http://192.0.2.10:8000/v1"}}
`; text != want {
			t.Errorf("the patch is\n%swant\n%s", text, want)
		}
	}
	// A model that nobody pinned has a price, a limit and what its server needs, each as it was given.
	const extra = `{"example_field": {"on": false}, "list": [1.5, "a-b_c"]}`
	unpinned := []string{"example/model-a:7b", "https://models.example.com/v1", "32768", "4096", "0.5,0.05,1.5", "7.5", "json_object", extra}
	for n := 6; n <= len(unpinned); n++ {
		if said, err := program(t, dir+"/bin", []string{"SITE_HEALTH=" + healthy.URL}, append([]string{"bind.sh", dir}, unpinned[:n]...)...); err != nil {
			t.Fatalf("%v: %s", err, said)
		}
		text := read1(t, filepath.Join(dir, "patch/aiops.patch.yml"))
		var rows []row
		if err := yaml.Unmarshal([]byte(text), &rows); err != nil || !strings.HasPrefix(text, own) || len(rows) != 3 {
			t.Fatalf("the patch is %v\n%s", err, text)
		}
		g, p := rows[1].Config, rows[2].Config
		if fmt.Sprint(g.Models[0].Price) != "map[cachedInputPerMillion:0.05 inputPerMillion:0.5 outputPerMillion:1.5]" || g.Models[0].Model != unpinned[0] || g.Budget.USD != "7.5" {
			t.Errorf("the gateway gets %+v", g)
		}
		if format, more := n > 6, n > 7; p.AnswerFormat != map[bool]string{true: "json_object"}[format] || p.Extra != map[bool]string{true: extra}[more] || strings.Contains(text, "answerFormat") != format || strings.Contains(text, "extra") != more {
			t.Errorf("with %d of them the provider gets %+v", n, p)
		}
	}
	if got := read1(t, dir+"/calls"); got != strings.Repeat("docker restart aiops-self-host-full-kernel-1\n", 5) {
		t.Errorf("the runtime is asked %q", got)
	}
	was := read1(t, filepath.Join(dir, "patch/aiops.patch.yml"))
	defer func() {
		if read1(t, filepath.Join(dir, "patch/aiops.patch.yml")) != was {
			t.Error("what is refused changes the patch")
		}
	}()
	for _, args := range [][]string{{"one/a-27b", "http://x/v1", "1", "1"}, {"one/a@" + revision, "http://x/v1\n- {id: x}", "1", "1"}, {"one/a@" + revision, "http://x/v1", "many", "1"},
		{`a"b`, "http://x/v1", "1", "1", "0,0,0", "20"}, {"a", "http://x/v1", "1", "1", "0,0", "20"}, {"a", "http://x/v1", "1", "1", "0,0,0", "-1"}, {"a", "http://x/v1", "1", "1", "0,0,0", "20", "text"},
		{"a", "http://x/v1", "1", "1", "0,0,0", "20", "json_object", `{"a": "${file:kek-key}"}`}, {"a", "http://x/v1", "1", "1", "0,0,0", "20", "json_object", `{"a": "'"}`}, {"a", "http://x/v1", "1", "1", "0,0,0", "20", "json_object", "{}\n{}"}} {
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

// shortWay puts the programs that short.sh needs into dir/bin, each a stand-in that writes down what it is asked,
// and a release into dir/release, and returns how short.sh runs with them.
func shortWay(t *testing.T, dir string) func(args ...string) (string, error) {
	t.Helper()
	for name, does := range map[string]string{
		"id":     "echo 1000",
		"git":    "case $* in *rev-parse*) echo " + revision + " ;; *status*) cat " + dir + "/changed ;; esac",
		"docker": "case $* in *State.Running*) echo true ;; *--filter*) cat " + dir + "/project ;; ps*) cat " + dir + "/containers ;; inspect*) echo 192.0.2.7 ;; esac",
		// The grader gives what the test says, and the runner of the cases adds what is in the file after.
		"go":   "case $* in *cmd/grade*) cat " + dir + "/graded ;; *'board share lab') [ -e " + dir + "/fits ] || { echo 'board: run it again' >&2; exit 1; }; echo '{}' ;; esac",
		"sudo": "[ ! -e " + dir + "/breaks ] || exit 1; echo '{\"one\":\"more\"}'",
		// The server of the model says what the test says, and nothing listens on a port of this machine.
		"curl":      "case $* in */chat/completions*) cat > " + dir + "/header; cat " + dir + "/answered ;; *) [ -e " + dir + "/listens ] || exit 7 ;; esac",
		"systemctl": "[ -e " + dir + "/serves ]",
		"helm":      "", "openssl": "",
	} {
		put(t, filepath.Join(dir, "bin", name), "#!/bin/sh\nprintf '%s\\n' \""+name+" $*\" >> "+dir+"/calls\n"+does+"\n", 0o755)
	}
	put(t, filepath.Join(dir, "answered"), "data: {\"choices\":[]}\n200", 0o644)
	for _, name := range []string{"calls", "changed", "project", "containers", "graded", "release/aiopsctl/bootstrap.sql", "release/aiops-agent-0.1.1.tgz"} {
		put(t, filepath.Join(dir, name), strings.Repeat("x", strings.Count(name, "/")), 0o644)
	}
	put(t, filepath.Join(dir, "release/aiopsctl/aiopsctl"), "#!/bin/sh\necho 'no registry' >&2\nexit 1\n", 0o755)
	put(t, filepath.Join(dir, "release/images.txt"), "registry.example.com/aiops@sha256:"+strings.Repeat("b2", 32)+"\nanother\n", 0o644)
	return func(args ...string) (string, error) {
		return program(t, filepath.Join(dir, "bin"), nil, append([]string{"short.sh"}, args...)...)
	}
}

// up writes nothing and starts nothing on a machine that has a site or a cluster of the shop, into a directory that
// holds something, or with an answer that would end it half an hour later. down takes away what up made and
// nothing else.
func TestTheShortWayTouchesNoOtherSite(t *testing.T) {
	good := map[string]string{"--url": "http://192.0.2.10:8000/v1", "--model": "id-at-the-server", "--name": "example/model-a", "--served": "own"}
	for name, c := range map[string]struct {
		change func(dir string, args map[string]string)
		want   string
	}{
		"a site": {func(dir string, _ map[string]string) {
			put(t, dir+"/project", "aiops-self-host-full-kernel-1\n", 0o644)
		}, "has a site of aiops-self-host-full already"},
		"a cluster": {func(dir string, _ map[string]string) {
			put(t, dir+"/containers", "web\nshop-east-control-plane\n", 0o644)
		}, "has a cluster shop-east"},
		"an issuer":                {func(dir string, _ map[string]string) { put(t, dir+"/containers", "shop-people\n", 0o644) }, "or an issuer shop-people already"},
		"a directory with a file":  {func(dir string, _ map[string]string) { put(t, dir+"/new/mine", "mine", 0o644) }, "is there and is not empty"},
		"a checkout with a change": {func(dir string, _ map[string]string) { put(t, dir+"/changed", " M lab/README.md\n", 0o644) }, "has a file that was changed or added"},
		"a port in use":            {func(dir string, _ map[string]string) { put(t, dir+"/listens", "", 0o644) }, "listens on the port 3000"},
		"the tree of another shop": {func(dir string, _ map[string]string) { put(t, dir+"/serves", "", 0o644) }, "runs the service shop-git of another cluster"},
		"a server with no schema": {func(dir string, _ map[string]string) {
			put(t, dir+"/answered", "{\"error\":\"no json_schema here\"}\n400", 0o644)
		}, "It said: {\"error\":\"no json_schema here\"}\n400\nWhere it does not know the answer format, use --answer-format json_object"},
		"a directory in the checkout": {func(_ string, args map[string]string) {
			root, err := filepath.Abs("../../..")
			if err != nil {
				t.Fatal(err)
			}
			args["--dir"] = root + "/new"
		}, "--dir is in the checkout"},
		"two releases": {func(dir string, _ map[string]string) { put(t, dir+"/release/aiops-agent-0.1.0.tgz", "x", 0o644) }, "does not have the one file"},
		"a release with no digest": {func(dir string, _ map[string]string) {
			put(t, dir+"/release/images.txt", "registry.example.com/aiops:latest\n", 0o644)
		}, "the first line of images.txt is not of the form"},
		"no model":                 {func(_ string, args map[string]string) { delete(args, "--model") }, "up needs --dir, --release, --url, --model, --name and --served"},
		"another option":           {func(_ string, args map[string]string) { args["--rounds"] = "1" }, "usage: short.sh up"},
		"a relative directory":     {func(_ string, args map[string]string) { args["--dir"] = "new" }, "--dir is not of the form"},
		"an address for a name":    {func(_ string, args map[string]string) { args["--name"] = "192.0.2.10:8000" }, "--name holds an address"},
		"a machine for a name":     {func(_ string, args map[string]string) { args["--name"] = "gpu01.corp.example/model-a" }, "--name holds a port or the name of a machine"},
		"a port in a name":         {func(_ string, args map[string]string) { args["--name"] = "gpu01:8000" }, "--name holds a port"},
		"a path for a name":        {func(_ string, args map[string]string) { args["--name"] = "/srv/model-a" }, "--name is not of the form"},
		"a server on the loopback": {func(_ string, args map[string]string) { args["--url"] = "http://localhost:8000/v1" }, "do not reach the loopback address"},
		"a price of one number":    {func(_ string, args map[string]string) { args["--price"] = "0.5" }, "--price is not of the form"},
		"a field with a file":      {func(_ string, args map[string]string) { args["--extra"] = `{"a": "${file:kek-key}"}` }, "--extra is not of the form"},
		"a key that is not there":  {func(dir string, args map[string]string) { args["--key"] = dir + "/none" }, "--key names no file with a key"},
	} {
		dir := t.TempDir()
		short, args := shortWay(t, dir), maps.Clone(good)
		args["--dir"], args["--release"] = dir+"/new", dir+"/release"
		c.change(dir, args)
		argv := []string{"up"}
		for _, option := range slices.Sorted(maps.Keys(args)) {
			argv = append(argv, option, args[option])
		}
		if said, err := short(argv...); err == nil || !strings.Contains(said, c.want) {
			t.Errorf("%s: %v, %s; want an error with %q", name, err, said, c.want)
		}
		if left, _ := filepath.Glob(dir + "/new/*"); len(left) > 0 && name != "a directory with a file" || len(left) > 1 {
			t.Errorf("%s: up wrote %q", name, left)
		}
		for call := range strings.Lines(read1(t, dir+"/calls")) {
			if !strings.HasPrefix(call, "id ") && !strings.HasPrefix(call, "git ") && !strings.HasPrefix(call, "docker ps ") && !strings.HasPrefix(call, "curl ") && !strings.HasPrefix(call, "systemctl is-active ") {
				t.Errorf("%s: up ran %s", name, call)
			}
		}
	}

	dir := t.TempDir()
	short := shortWay(t, dir)
	put(t, dir+"/other/mine", "mine", 0o644)
	if said, err := short("down", "--dir", dir+"/other"); err == nil || !strings.Contains(said, "nothing is taken away") || read1(t, dir+"/other/mine") != "mine" {
		t.Errorf("down of another directory: %v, %s", err, said)
	}
	// With nothing in the way up goes on to the image, which this machine does not get, and says how to go back.
	said, err := short("up", "--dir", dir+"/new", "--release", dir+"/release", "--url", good["--url"], "--model", good["--model"], "--name", good["--name"], "--served", "hosted",
		"--key", put1(t, dir, "key", "of-the-server"), "--extra", `{"think": false}`, "--tokens", "6000,4096")
	if err == nil || !strings.Contains(said, "no registry") || !strings.Contains(said, "short.sh down --dir "+dir+"/new") || read1(t, dir+"/new/.short") != "0.1.1\nexample/model-a\n" {
		t.Errorf("up with no registry: %v, %s", err, said)
	}
	// Before that it sent the two requests of an investigation, one with a tool and the last one with the form of the
	// answer, and the key in no argument.
	calls := read1(t, dir+"/calls")
	bodies := regexp.MustCompile(`(?m)^curl .* -d (.*) -w .* http://192\.0\.2\.10:8000/v1/chat/completions$`).FindAllStringSubmatch(calls, -1)
	if strings.Contains(calls, "of-the-server") || read1(t, dir+"/header") != "Authorization: Bearer of-the-server\n" || len(bodies) != 2 {
		t.Fatalf("the server is asked with the header %q by\n%s", read1(t, dir+"/header"), calls)
	}
	for i, field := range []string{"tools", "response_format"} {
		var body map[string]any
		if err := json.Unmarshal([]byte(bodies[i][1]), &body); err != nil || body[field] == nil || len(body) != 7 || body["think"] != false || body["max_tokens"] != 3000.0 || body["model"] != good["--model"] {
			t.Errorf("the request %d is %v, %s", i+1, err, bodies[i][1])
		}
	}
	put(t, dir+"/new/records.jsonl", "{}\n", 0o644)
	if said, err := short("down", "--dir", dir+"/new"); err != nil {
		t.Errorf("down: %v, %s", err, said)
	}
	left, err := os.ReadDir(dir + "/new")
	if err != nil || len(left) != 1 || left[0].Name() != "records.jsonl" {
		t.Errorf("down leaves %v, %v", left, err)
	}
}

// run has the runner make what is missing and nothing else: a void, and a run with no alert, is made again, and a run
// that the board counts is not, as eval.Result.Measured says. The server of the tree is made again where a restart of the
// machine took it away. What there is stays where the runner or the check of the file refuses.
func TestTheShortWayRunsWhatIsMissing(t *testing.T) {
	const a, b, c, d, e, f = "checkout-bad-image", "orders-hold-connections", "report-old-table", "report-shop-closed", "worker-stock-take", "worker-unknown-flag"
	row := func(id string, o eval.Outcome) string {
		r := eval.Result{Run: eval.Run{Reading: "try", Case: id, Run: 1, Arm: "mine"}, Outcome: o, StoppedBy: "done", Usage: eval.Usage{Steps: 3}}
		if o == eval.Void {
			r.Reason = `fault: "outcome":"right"`
		}
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(line) + "\n"
	}
	some := row(a, eval.Right) + row(a, eval.Wrong) + row(b, eval.Unresolved) + row(c, eval.Void) + row(d, eval.NoAlert) + row(e, eval.Unread)
	whole := row(a, eval.Right) + row(b, eval.Right) + row(c, eval.NoAnswer) + row(d, eval.Right) + row(e, eval.Right) + row(f, eval.Right)
	// Some runs say nothing of the model, for which the grader has no outcome of its own.
	var cut string
	var lost []string
	for i, r := range []eval.Result{
		{Outcome: eval.Right, StoppedBy: "budget", Usage: eval.Usage{Steps: 9}}, {Outcome: eval.NoAnswer, StoppedBy: "failed", Others: []string{"running"}},
		{Outcome: eval.NoAnswer, StoppedBy: "failed", Usage: eval.Usage{Steps: 4}}, {Outcome: eval.NoAnswer, StoppedBy: "running"},
		{Outcome: eval.NoAnswer, StoppedBy: "waiting"}, {Outcome: eval.Wrong, StoppedBy: "steps", Others: []string{"budget"}},
	} {
		r.Reading, r.Case = "try", []string{a, b, c, d, e, f}[i]
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if cut += string(line) + "\n"; !r.Measured() {
			lost = append(lost, r.Case)
		}
	}
	if !slices.Equal(lost, []string{a, b, e}) {
		t.Fatalf("not measured are %q", lost)
	}
	for name, x := range map[string]struct {
		graded, rounds string
		runs           []string
		without        string // the file that a stand-in lacks or has
		want           string
	}{
		"the first time":            {"", "1", []string{a, b, c, d, e, f}, "", "Read it before you share it"},
		"two rounds, some are made": {some, "2", []string{c, d, f, b, c, d, e, f}, "", "Read it before you share it"},
		"one case has two already":  {some, "1", []string{c, d, f, b, c, d, e, f}, "", "Read it before you share it"},
		"all are made":              {whole, "1", nil, "", "Read it before you share it"},
		"some say nothing of it":    {cut, "1", lost, "", "Read it before you share it"},
		"after a restart":           {cut, "1", lost, "tree", "Read it before you share it"},
		"the runner ends early":     {"", "1", []string{a, b, c, d, e, f}, "breaks", "the runner ended early, for the reason above. What there is is kept, and the same command goes on"},
		"the file is refused":       {whole, "1", nil, "fits", "board: run it again"},
	} {
		dir := t.TempDir()
		short, at := shortWay(t, dir), dir+"/new"
		put(t, at+"/.short", "0.2.0\nExample/Model_A:7b\n", 0o600)
		put(t, at+"/lab/site.yaml", "version: 1\n", 0o600)
		put(t, at+"/site/db/superuser-password", "word", 0o600)
		put(t, at+"/records.jsonl", "{\"is\":\"kept\"}\n", 0o600)
		put(t, dir+"/graded", x.graded, 0o644)
		if x.without != "fits" {
			put(t, dir+"/fits", "", 0o644)
		}
		if x.without == "breaks" {
			put(t, dir+"/breaks", "", 0o644)
		}
		if x.without == "tree" {
			x.without = ""
		} else {
			put(t, dir+"/serves", "", 0o644)
		}
		said, err := short("run", "--dir", at, "--rounds", x.rounds)
		if (err == nil) != (x.without == "") || !strings.Contains(said, x.want) {
			t.Errorf("%s: %v, %s; want %q", name, err, said, x.want)
		}
		var sudo []string
		for call := range strings.Lines(read1(t, dir+"/calls")) {
			if strings.HasPrefix(call, "sudo ") {
				sudo = append(sudo, strings.TrimSpace(call))
			}
		}
		if name == "after a restart" {
			if len(sudo) == 0 || !strings.HasSuffix(sudo[0], "/lab/estate/up.sh --state "+at+"/estate --ingest-token "+at+"/lab/shop-deploy.token") {
				t.Fatalf("%s: nothing makes the server of the tree: %q", name, sudo)
			}
			sudo = sudo[1:]
		}
		var want []string
		if x.runs != nil {
			want = []string{"sudo " + at + "/bin/live try " + at + "/lab/site.yaml mine " + strings.Join(x.runs, " ")}
		}
		if !slices.Equal(sudo, want) {
			t.Errorf("%s: the runner gets %q, want %q", name, sudo, want)
		}
		records := "{\"is\":\"kept\"}\n"
		if x.runs != nil && x.without == "" {
			records += "{\"one\":\"more\"}\n"
		}
		if got := read1(t, at+"/records.jsonl"); got != records {
			t.Errorf("%s: the records are %s", name, got)
		}
		if got := read1(t, at+"/lab/database"); got != "postgres://postgres:word@192.0.2.7:5432/aiops?sslmode=disable" {
			t.Errorf("%s: the database is at %s", name, got)
		}
		files, _ := filepath.Glob(at + "/share/*")
		if x.without != "" {
			if len(files) != 0 {
				t.Errorf("%s: it wrote %q", name, files)
			}
			continue
		}
		if len(files) != 1 || !regexp.MustCompile(`^example-model-a-7b-\d{4}-\d\d-\d\d-[0-9a-f]{8}\.json$`).MatchString(filepath.Base(files[0])) || read1(t, files[0]) != "{}\n" ||
			!strings.Contains(said, "\nhttps://github.com/mutex-solutions/aiops-platform/new/main?filename=lab/board/results/0.2.0/"+filepath.Base(files[0])+"\n") {
			t.Errorf("%s: it wrote %q and said %s", name, files, said)
		}
	}

	// The cases and the grader are those of the checkout, so it has to be that of the release still.
	dir := t.TempDir()
	short := shortWay(t, dir)
	put(t, dir+"/new/.short", "0.2.0\nmodel-a\n", 0o600)
	put(t, dir+"/new/lab/site.yaml", "version: 1\n", 0o600)
	put(t, dir+"/changed", "?? lab/run/live/more.go\n", 0o644)
	if said, err := short("run", "--dir", dir+"/new"); err == nil || !strings.Contains(said, "has a file that was changed or added, so it is not v0.2.0") || strings.Contains(read1(t, dir+"/calls"), "sudo ") {
		t.Errorf("run in another checkout: %v, %s", err, said)
	}
}
