// SPDX-License-Identifier: Apache-2.0

package deploy_test

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/test/internal/charts"
)

// answers is a directory with what an operator gives prepare.sh for a site, and the arguments that name it.
func answers(t *testing.T) (dir, home, state string, all []string) {
	t.Helper()
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl is not installed")
	}
	dir = t.TempDir()
	home, state = dir+"/home", dir+"/state"
	authority := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("no certificate, which nobody reads here")}))
	for name, text := range map[string]string{home + "/image.yaml": "image: registry.example.com/aiops@sha256:" + strings.Repeat("2", 64) + "\n", dir + "/bootstrap.sql": "SELECT 1;\n",
		dir + "/authorities.pem": authority, dir + "/model.key": "key-of-the-model\n", dir + "/notices": "https://hooks.example.org/aiops?token=of-the-hook\n",
		dir + "/prod/server": "https://prod.example.com:6443\n", dir + "/prod/ca.crt": authority, dir + "/prod/read-token": "reads.prod\n", dir + "/prod/issuer-token": "issues.prod\n",
		dir + "/lab/server": "https://lab.example.com:6443", dir + "/lab/ca.crt": authority, dir + "/lab/read-token": "reads.lab"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return dir, home, state, []string{"--bootstrap", dir + "/bootstrap.sql", "--platform-health", "none", "--authorities", dir + "/authorities.pem",
		"--issuer", "https://login.example.org/realms/it", "--admin", "ann", "--admin", "auth0|7", "--approver", "bob", "--viewer", "vic", "--viewer", "auth0|8", "--platform-admin", "ann", "--platform-admin", "release",
		"--model-url", "https://models.example.com/v1", "--model", "org/model-1", "--model-price", "0.5,0.05,1.5", "--model-key", dir + "/model.key", "--model-tokens", "65536,8192",
		"--cluster", "prod=" + dir + "/prod", "--cluster", "lab=" + dir + "/lab", "--notices", dir + "/notices", "--notices-preset", "discord"}
}

// configs composes the profile self-host-full with a patch, has each row that the patch changes read its
// config, with what the references name in refs, and returns these configs as text by row.
func configs(t *testing.T, patch string, refs func(name string) string) map[string]string {
	t.Helper()
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	c, warnings, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped(),
		Patches: []boot.File{{FS: os.DirFS(filepath.Dir(patch)), Path: filepath.Base(patch)}}}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil || len(warnings) > 0 {
		t.Fatalf("the profile takes %s with %v %v", patch, err, warnings)
	}
	on := map[string]bool{}
	for _, r := range c.Rows {
		on[r.ID] = r.Enabled
	}
	var rows []map[string]any
	if err := yaml.Unmarshal([]byte(read(t, patch)), &rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		id := fmt.Sprint(r["id"])
		text, _ := json.Marshal(r["config"])
		out[id] = fmt.Sprintf("enabled %t %s", on[id], text)
		if !slices.Contains([]string{"identity-oidc", "tenant-directory", "llm-provider-openai-compatible", "llm-gateway", "notifier-webhook",
			"pillar-incident:tool-kubernetes-read", "pillar-incident:remediation-executor-kubernetes", "pillar-incident:lease-kubernetes"}, id) {
			continue // the others are of the deployment, and have tests of their own
		}
		text = regexp.MustCompile(`\$\{file:([a-z-]+)\}`).ReplaceAllFunc(text, func(b []byte) []byte { return []byte(refs(string(b[len("${file:") : len(b)-1]))) })
		cfg, err := boot.ParseConfig(id, text)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reg.Modules["aiops/"+id[strings.Index(id, ":")+1:]].Plugin.(kernel.Plugin).Decode(cfg); err != nil {
			t.Errorf("the row %s refuses %s: %v", id, text, err)
		}
	}
	return out
}

// The rows of each optional bundle enter a site of the chart through kernel.patch, not plugin install.
func TestTheOptionalBundlesEnterThroughKernelPatch(t *testing.T) {
	notes := read(t, root+"/docs/release-notes-0.1.0.md")
	readme := read(t, root+"/plugins/on-call-provider-external/README.md")
	if !strings.Contains(notes, "kernel.patch") || !strings.Contains(readme, "kernel.patch") {
		t.Error("the notes or the plugin README does not name kernel.patch")
	}
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	for bundle, rows := range map[string][]string{
		"aiops-oncall-external": {"on-call-provider-external"},
		"aiops-chatops-slack":   {"approval-surface-slack", "chat-commands-slack", "chat-surface-slack", "identity-link-slack", "notifier-slack"},
	} {
		t.Run(bundle, func(t *testing.T) {
			text, err := fs.ReadFile(dist.Shipped(), "bundles/"+bundle+"/bundle.yaml")
			if err != nil {
				t.Fatal(err)
			}
			patch := filepath.Join(t.TempDir(), bundle+".yml")
			if err := os.WriteFile(patch, text, 0o600); err != nil {
				t.Fatal(err)
			}
			c, warnings, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped(),
				Patches: []boot.File{{FS: os.DirFS(filepath.Dir(patch)), Path: filepath.Base(patch)}}}, boot.Options{Server: true, Modules: reg.Modules})
			if err != nil || len(warnings) > 0 {
				t.Fatalf("the profile takes the rows of %s with %v %v", bundle, err, warnings)
			}
			got := map[string]bool{}
			for _, r := range c.Rows {
				got[r.ID] = true
			}
			for _, id := range rows {
				if !got[id] {
					t.Errorf("the patch of %s inserts no row %s", bundle, id)
				}
			}
		})
	}
}

// What nobody can guess of a site is an option of prepare.sh: the people, the model, the clusters and where
// the notices go. The rows take what it writes, no secret is in the patch or in what it says, and a later
// run keeps each answer until it is given again or taken back. What is not set is named with what stands
// still without it.
func TestPrepareAsksForWhatNobodyCanGuess(t *testing.T) {
	_, home, state, all := answers(t)
	out, err := prepared(t, home, state, all...)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	patch := state + "/patch/aiops.patch.yml"
	ref := func(name string) string { return strings.TrimSpace(read(t, state+"/refs/"+name)) }
	got := configs(t, patch, ref)
	for id, want := range map[string][]string{
		"identity-oidc": {"enabled true", `"issuer":"https://login.example.org/realms/it"`, `"audience":"aiops"`, `"tenant":"default"`},
		"tenant-directory": {`{"role":"tenant-admin","subject":"https://login.example.org/realms/it#ann"}`, `{"role":"operator","subject":"https://login.example.org/realms/it#ann"}`,
			`{"role":"tenant-admin","subject":"https://login.example.org/realms/it#auth0|7"}`, `{"role":"approver","subject":"https://login.example.org/realms/it#bob"}`,
			`{"role":"viewer","subject":"https://login.example.org/realms/it#vic"}`, `{"role":"viewer","subject":"https://login.example.org/realms/it#auth0|8"}`,
			`{"role":"platform-admin","subject":"https://login.example.org/realms/it#ann"}`, `{"role":"platform-admin","subject":"https://login.example.org/realms/it#release"}`},
		"llm-provider-openai-compatible":                  {"enabled true", `"baseURL":"https://models.example.com/v1"`},
		"llm-gateway":                                     {`"provider":"openai-compatible"`, `"model":"org/model-1"`, `"cachedInputPerMillion":"0.05"`, `"inputPerMillion":"0.5"`, `"outputPerMillion":"1.5"`, `"contextTokens":65536`, `"outputTokens":8192`},
		"notifier-webhook":                                {`"url":"${file:notices-url}"`, `"preset":"discord"`, `"receives":["incidents","approvals","digests","pages"]`},
		"pillar-incident:tool-kubernetes-read":            {`{"kubeconfig":"cluster"}`},
		"pillar-incident:remediation-executor-kubernetes": {`{"clusters":{"prod":{"account":"` + state + `/refs/clusters/prod/read","address":"https://prod.example.com:6443"}}}`},
		"pillar-incident:lease-kubernetes":                {`{"clusters":{"prod":{"account":"` + state + `/refs/clusters/prod/issuer","address":"https://prod.example.com:6443"}}}`},
	} {
		for _, w := range want {
			if !strings.Contains(got[id], w) {
				t.Errorf("the row %s has %s, want %s", id, got[id], w)
			}
		}
	}
	if n := strings.Count(got["tenant-directory"], `"role":"platform-admin"`); n != 2 {
		t.Errorf("the directory names %d platform admins, want 2", n)
	}
	files := map[string]string{"refs/notices-url": "https://hooks.example.org/aiops?token=of-the-hook", "refs/clusters/prod/read/token": "reads.prod", "refs/clusters/prod/issuer/token": "issues.prod",
		"refs/clusters/lab/read/token": "reads.lab", "secrets/llm-provider-openai-compatible/api-key": "key-of-the-model"}
	for name, want := range files {
		if text := read(t, state+"/"+name); text != want {
			t.Errorf("%s holds %q, want %q", name, text, want)
		}
	}
	if ca := read(t, state+"/refs/clusters/prod/issuer/ca.crt"); !strings.Contains(ca, "BEGIN CERTIFICATE") || read(t, state+"/authorities.pem") != ca {
		t.Error("the certificate of a cluster or the authorities of the host are not there")
	}
	var kube struct {
		Clusters []struct{ Cluster map[string]string }
		Users    []struct{ User map[string]string }
	}
	if err := yaml.Unmarshal([]byte(read(t, state+"/secrets/tool-kubernetes-read/cluster")), &kube); err != nil || kube.Clusters[0].Cluster["server"] != "https://prod.example.com:6443" || kube.Users[0].User["token"] != "reads.prod" {
		t.Errorf("the kubeconfig of the read tool is %+v, %v", kube, err)
	}
	for _, secret := range []string{"key-of-the-model", "of-the-hook", "reads.prod", "issues.prod"} {
		if strings.Contains(read(t, patch)+out, secret) {
			t.Errorf("the patch or the output holds the secret %s", secret)
		}
	}
	if strings.Contains(out, "NOT SET YET") || !strings.Contains(out, "connect.sh --state "+state) {
		t.Errorf("with every answer it says\n%s", out)
	}
	err = filepath.WalkDir(state, func(at string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			var i fs.FileInfo
			if i, err = e.Info(); err == nil && i.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s is open to others: %v", at, i.Mode())
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	before := read(t, patch)
	if out, err := prepared(t, home, state); err != nil || read(t, patch) != before || strings.Contains(out, "force-recreate kernel\n") {
		t.Errorf("a later run with no option: %v, another patch: %t\n%s", err, read(t, patch) != before, out)
	}
	out, err = prepared(t, home, state, "--model-url", "none", "--notices", "none", "--cluster", "none", "--issuer", "none")
	if err != nil || !strings.Contains(out, "force-recreate kernel\n") {
		t.Errorf("a run that takes all back: %v\n%s", err, out)
	}
	for _, option := range []string{"--issuer, --admin", "--model-url, --model, --model-price", "--cluster ", "--notices "} {
		if _, lacks, _ := strings.Cut(out, "NOT SET YET"); !strings.Contains(lacks, "\n  "+option) {
			t.Errorf("without %s it says\n%s", option, out)
		}
	}
	got = configs(t, patch, ref)
	for _, id := range []string{"identity-oidc", "tenant-directory", "llm-gateway", "notifier-webhook", "pillar-incident:lease-kubernetes"} {
		if got[id] != "" {
			t.Errorf("the row %s keeps %s", id, got[id])
		}
	}
	for name := range files {
		if _, err := os.Stat(state + "/" + name); err == nil {
			t.Errorf("%s is there still", name)
		}
	}
}

func TestPrepareDoesNotPromoteATenantAdminOnUpgrade(t *testing.T) {
	dir, home, state, _ := answers(t)
	people := []string{"--issuer", "https://login.example.org", "--admin", "ann", "--approver", "bob"}
	if out, err := prepared(t, home, state, append([]string{"--bootstrap", dir + "/bootstrap.sql", "--platform-health", "none"}, people...)...); err != nil {
		t.Fatalf("the first run: %v\n%s", err, out)
	}
	patch := state + "/patch/aiops.patch.yml"
	before := read(t, patch)
	out, err := prepared(t, home, state)
	const on = "\nAIOPS_ADMINISTRATION=on\n"
	if err != nil || read(t, patch) != before || strings.Contains(before, "role: platform-admin") || strings.Contains(read(t, state+"/.env"), on) ||
		!strings.Contains(out, "An upgrade does not turn a tenant-admin into a platform-admin") || !strings.Contains(out, "no platform-admin is named to manage plugins") {
		t.Fatalf("the upgrade without a name: %v\n%s", err, out)
	}
	out, err = prepared(t, home, state, append(people, "--platform-admin", "ann")...)
	if err != nil || !strings.Contains(out, "--force-recreate kernel") || !strings.Contains(read(t, patch), `{subject: "https://login.example.org#ann", role: platform-admin}`) || strings.Count(read(t, state+"/.env"), on) != 1 {
		t.Fatalf("the upgrade with a name: %v\n%s", err, out)
	}
}

// An answer that is half of one, or that could write a line of the patch, is refused before anything is written.
func TestPrepareRefusesHalfAnAnswer(t *testing.T) {
	dir, home, state, all := answers(t)
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"an issuer with nobody":          {[]string{"--issuer", "https://login.example.org"}, "--admin"},
		"a person with no issuer":        {[]string{"--admin", "ann"}, "--issuer"},
		"a viewer with no administrator": {[]string{"--issuer", "https://login.example.org", "--viewer", "vic"}, "--admin"},
		"a viewer with no issuer":        {[]string{"--viewer", "vic"}, "--issuer"},
		"a viewer that is YAML":          {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--viewer", `a", role: x`}, "--viewer"},
		"an issuer in clear":             {[]string{"--issuer", "http://login.example.org", "--admin", "ann"}, "https"},
		"a person that is YAML":          {[]string{"--issuer", "https://login.example.org", "--admin", `a", role: x`}, "--admin"},
		"no group of administrators":     {[]string{"--issuer", "https://login.example.org", "--group", "approver=/approvers"}, "--group admin="},
		"a group with no issuer":         {[]string{"--group", "admin=/platform-admins"}, "--issuer"},
		"a client with no issuer":        {[]string{"--client-id", "aiops"}, "--issuer"},
		"a group with a quote":           {[]string{"--issuer", "https://login.example.org", "--group", `admin=a", role: x`}, "--group"},
		"a group with a backslash":       {[]string{"--issuer", "https://login.example.org", "--group", `admin=a\b`}, "--group"},
		"a group that is a reference":    {[]string{"--issuer", "https://login.example.org", "--group", "admin=${file:kek-key}"}, "--group"},
		"a group on two lines":           {[]string{"--issuer", "https://login.example.org", "--group", "admin=a\nadmin=b"}, "--group"},
		"a group of a strange kind":      {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--group", "owner=a"}, "--group"},
		"scopes with no client":          {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--scopes", "openid"}, "--client-id"},
		"a sign-in with no ID token":     {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--client-id", "aiops", "--scopes", "offline_access"}, "openid"},
		"platform admin with no issuer":  {[]string{"--platform-admin", "ann"}, "--issuer"},
		"platform admin with no admin":   {[]string{"--issuer", "https://login.example.org", "--platform-admin", "ann"}, "--admin"},
		"platform admin with none":       {[]string{"--issuer", "none", "--admin", "ann", "--platform-admin", "ann"}, "--issuer"},
		"a fragment in the issuer":       {[]string{"--issuer", "https://login.example.org#other", "--admin", "ann", "--platform-admin", "ann"}, "--issuer"},
		"a two-line platform admin":      {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--platform-admin", "ann\nbob"}, "claim sub"},
		"the same viewer twice":          {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--viewer", "vic", "--viewer", "vic"}, "twice"},
		"the same platform admin twice":  {[]string{"--issuer", "https://login.example.org", "--admin", "ann", "--platform-admin", "ann", "--platform-admin", "ann"}, "twice"},
		"a model with no price":          {[]string{"--model-url", "https://models.example.com/v1", "--model", "m"}, "--model-price"},
		"a price of two numbers":         {[]string{"--model-url", "https://models.example.com/v1", "--model", "m", "--model-price", "1,2"}, "--model-price"},
		"a model that is a reference":    {[]string{"--model-url", "https://models.example.com/v1", "--model", "${file:kek-key}", "--model-price", "0,0,0"}, "--model"},
		"an address with a line end":     {[]string{"--model-url", "https://models.example.com/v1\n- x", "--model", "m", "--model-price", "0,0,0"}, "--model-url"},
		"a key that is not there":        {[]string{"--model-url", "https://models.example.com/v1", "--model", "m", "--model-price", "0,0,0", "--model-key", dir + "/none"}, "key"},
		"a cluster with no directory":    {[]string{"--cluster", "prod"}, "--cluster"},
		"a cluster twice":                {[]string{"--cluster", "prod=" + dir + "/prod", "--cluster", "prod=" + dir + "/lab"}, "twice"},
		"a cluster with no token":        {[]string{"--cluster", "prod=" + home}, "server"},
		"a cluster of a strange name":    {[]string{"--cluster", "../prod=" + dir + "/prod"}, "--cluster"},
		"notices to a file that is none": {[]string{"--notices", dir + "/none"}, "--notices"},
		"a preset with no address":       {[]string{"--notices-preset", "teams"}, "--notices"},
		"a preset that there is not":     {[]string{"--notices", "https://hooks.example.org/x", "--notices-preset", "pager"}, "--notices-preset"},
		"authorities that are none":      {[]string{"--authorities", dir + "/notices"}, "--authorities"},
	} {
		out, err := prepared(t, home, state, append([]string{"--bootstrap", dir + "/bootstrap.sql", "--platform-health", "none"}, c.args...)...)
		if err == nil || !strings.Contains(out, "prepare.sh: ") || !strings.Contains(out, c.says) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if _, err := os.Stat(state); err == nil {
			t.Fatalf("%s left a state", name)
		}
	}
	if out, err := prepared(t, home, state, all...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The groups of the issuer, their claim and the client for people are answers too. Without them the rows are
// those of a site that has none, byte for byte.
func TestPrepareTakesGroupsAndASignIn(t *testing.T) {
	_, home, state, all := answers(t)
	if out, err := prepared(t, home, state, all...); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	const id = "https://login.example.org/realms/it"
	if got, want := read(t, state+"/site/people.yml"), `# The people of the site and the first of them (--issuer, --admin).
- {id: identity-oidc, enabled: true, config: {issuer: "`+id+`", audience: "aiops", tenant: default}}
- id: tenant-directory
  config:
    admins:
      - {subject: "`+id+`#ann", role: tenant-admin}
      - {subject: "`+id+`#ann", role: operator}
      - {subject: "`+id+`#auth0|7", role: tenant-admin}
      - {subject: "`+id+`#auth0|7", role: operator}
      - {subject: "`+id+`#bob", role: approver}
      - {subject: "`+id+`#vic", role: viewer}
      - {subject: "`+id+`#auth0|8", role: viewer}
      - {subject: "`+id+`#ann", role: platform-admin}
      - {subject: "`+id+`#release", role: platform-admin}
`; got != want {
		t.Errorf("without a group the people are\n%s\nwant\n%s", got, want)
	}
	out, err := prepared(t, home, state, "--issuer", id, "--group", "admin=/platform admins", "--group", "operator=/platform admins", "--group", "operator=/on-call", "--group", "operator=/on-call",
		"--group", "approver=/a,b#c", "--group", "viewer=/everybody", "--groups-claim", "roles", "--client-id", "aiops", "--scopes", "openid offline_access")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := configs(t, state+"/patch/aiops.patch.yml", func(name string) string { return strings.TrimSpace(read(t, state+"/refs/"+name)) })
	if want := `enabled true {"audience":"aiops","groupsClaim":"roles","issuer":"` + id + `","login":{"clientID":"aiops","scopes":["openid","offline_access"]},"tenant":"default"}`; got["identity-oidc"] != want {
		t.Errorf("the issuer is %s, want %s", got["identity-oidc"], want)
	}
	if want := groupRows(id, "/platform admins", "tenant-admin", "/platform admins", "operator", "/on-call", "operator", "/a,b#c", "approver", "/everybody", "viewer"); got["tenant-directory"] != want {
		t.Errorf("the groups are %s, want %s", got["tenant-directory"], want)
	}
	if strings.Contains(out, "--approver") || !strings.Contains(out, "aiopsctl login") {
		t.Errorf("with a group of approvers and a client it says\n%s", out)
	}
	// A group administers, and beside it one person manages plugins, whom no group can name.
	if out, err := prepared(t, home, state, "--issuer", id, "--group", "admin=/admins", "--platform-admin", "root"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got = configs(t, state+"/patch/aiops.patch.yml", func(name string) string { return strings.TrimSpace(read(t, state+"/refs/"+name)) })
	if want := besideRoot(id); got["tenant-directory"] != want {
		t.Errorf("a group and a platform-admin are %s, want %s", got["tenant-directory"], want)
	}
}

// besideRoot is the row tenant-directory of a site that the group /admins administers and whose plugins root manages.
func besideRoot(issuer string) string {
	return strings.Replace(groupRows(issuer, "/admins", "tenant-admin", "/admins", "operator"), "{", `{"admins":[{"role":"platform-admin","subject":"`+issuer+`#root"}],`, 1)
}

// groupRows is the row tenant-directory with a role for each group, as configs shows it.
func groupRows(issuer string, of ...string) string {
	var list []string
	for i := 0; i < len(of); i += 2 {
		list = append(list, fmt.Sprintf(`{"group":"%s#%s","role":"%s"}`, issuer, of[i], of[i+1]))
	}
	return `enabled true {"groups":[` + strings.Join(list, ",") + `]}`
}

// The account that reads a cluster beside a compose site is the one of the chart.
func TestTheReaderOfAClusterIsThatOfTheChart(t *testing.T) {
	rules := func(text string) (out []string) {
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "  - {apiGroups:") {
				out = append(out, l)
			}
		}
		return out
	}
	if got, want := rules(read(t, selfHost+"/cluster-reader.yaml")), rules(read(t, serverChart+"/templates/kernel.yaml")); len(want) != 8 || !slices.Equal(got, want) {
		t.Errorf("cluster-reader.yaml has the rules\n%s\nand the chart\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// aSite answers as the two listeners of a running site do, as far as connect.sh asks them.
type aSite struct {
	*testing.T
	api, admin *httptest.Server
	mu         sync.Mutex
	secrets    map[string]string // by plugin and name
	scopes     map[string]string // of each token, by its text
	made       int
	early      []int           // answers of a site that is just starting
	signed     map[string]bool // where set, each request has a token of its own, and these were used
}

func newSite(t *testing.T) *aSite {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl is not installed")
	}
	s := &aSite{T: t, secrets: map[string]string{}, scopes: map[string]string{}, early: []int{http.StatusForbidden}}
	s.api, s.admin = httptest.NewServer(http.HandlerFunc(s.answer)), httptest.NewTLSServer(http.HandlerFunc(s.answer))
	t.Cleanup(func() { s.api.Close(); s.admin.Close() })
	return s
}

func (s *aSite) answer(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	who := r.Header.Get("Authorization")
	if ok := who == "Bearer of.a.person"; s.signed == nil && !ok || s.signed != nil && (s.signed[who] || !strings.HasPrefix(who, "Bearer of.a.person.")) {
		s.Errorf("%s has the authorization %q", r.URL, who)
	}
	if s.signed != nil {
		s.signed[who] = true
	}
	body, _ := io.ReadAll(r.Body)
	scope, name, one := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/admin/secrets/"), "/")
	scope = strings.TrimPrefix(strings.Replace(scope, "%2F", "/", 1), "aiops/")
	switch {
	case len(s.early) > 0:
		http.Error(w, strings.ToLower(http.StatusText(s.early[0])), s.early[0])
		s.early = s.early[1:]
	case r.URL.Path == "/aiops.fleet.v1.FleetService/CreateServiceToken" && r.TLS == nil:
		var q struct {
			Name   string
			Scopes []string
		}
		if err := json.Unmarshal(body, &q); err != nil || r.Header.Get("Content-Type") != "application/json" {
			s.Errorf("a token is asked for with %s, %v", body, err)
		}
		if s.made++; s.made == 1 { // no key signs yet
			http.Error(w, `{"code":"unavailable","message":"no signing key"}`, http.StatusServiceUnavailable)
			return
		}
		text := fmt.Sprintf("token.%d-_x", s.made)
		s.scopes[text] = q.Name + " " + strings.Join(q.Scopes, " ")
		fmt.Fprintf(w, `{"id":"id-%d","token":"%s","expiresAt":"2027-12-25T00:00:00Z"}`, s.made, text)
	case r.TLS != nil && r.Method == http.MethodPut && one:
		name, _ = url.PathUnescape(name)
		s.secrets[scope+"/"+name] = string(body)
		w.WriteHeader(http.StatusNoContent)
	case r.TLS != nil && r.Method == http.MethodGet && !one:
		names := []string{}
		for _, k := range slices.Sorted(maps.Keys(s.secrets)) {
			if in, name, _ := strings.Cut(k, "/"); in == scope {
				names = append(names, name)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"names": names})
	default:
		s.Errorf("the site is asked %s %s, over TLS: %t", r.Method, r.URL, r.TLS != nil)
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func (s *aSite) certificate() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.admin.Certificate().Raw}))
}

func port(t *testing.T, server *httptest.Server) string {
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func (s *aSite) connect(env []string, args ...string) string {
	s.Helper()
	cmd := exec.CommandContext(s.Context(), "sh", append([]string{serverChart + "/connect.sh"}, args...)...)
	cmd.Env = append(append(os.Environ(), "AIOPS_API_TOKEN=of.a.person"), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		s.Fatalf("connect.sh %v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

// has returns a copy of what the site has: its secrets, the scopes of each token, and how many it was asked for.
func (s *aSite) has() (secrets, scopes map[string]string, made int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.secrets), maps.Clone(s.scopes), s.made
}

// tokens returns what each secret that is a service token may do, and checks that no two are one.
func (s *aSite) tokens() map[string]string {
	secrets, scopes, _ := s.has()
	out := map[string]string{}
	for k, v := range secrets {
		if strings.HasSuffix(k, "/service-token") {
			out[k] = scopes[v]
		}
	}
	return out
}

var queryRows = map[string]string{"metrics-query-http/service-token": "metrics-query-http metrics:read", "logs-query-http/service-token": "logs-query-http logs:read", "tool-traces-query/service-token": "tool-traces-query traces:read"}

// connect.sh makes the service-token secret of each query row, each with the read scope of its signal, the
// token of the dashboards and that of the kernel, and hands over the secrets that prepare.sh put aside. It
// waits for a site that is just starting, and a second run makes nothing that is there.
func TestConnectMakesTheTokensOfASite(t *testing.T) {
	_, home, state, all := answers(t)
	if out, err := prepared(t, home, state, all...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s := newSite(t)
	at, err := json.Marshal(map[string]any{"port": json.Number(port(t, s.admin)), "certificate": s.certificate()})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.MkdirAll(home+"/run", 0o700), os.WriteFile(home+"/run/admin.json", append(at, '\n'), 0o600)); err != nil {
		t.Fatal(err)
	}
	env := []string{"AIOPS_API_PORT=" + port(t, s.api)}
	out := s.connect(env, "--state", state)
	if got := s.tokens(); !maps.Equal(got, queryRows) {
		t.Errorf("the query rows have the tokens %v, want %v", got, queryRows)
	}
	secrets, scopes, made := s.has()
	if secrets["llm-provider-openai-compatible/api-key"] != "key-of-the-model" || !strings.Contains(secrets["tool-kubernetes-read/cluster"], "reads.prod") {
		t.Errorf("the secrets of the site are %v", slices.Collect(maps.Keys(secrets)))
	}
	if left, _ := filepath.Glob(state + "/secrets/*/*"); len(left) > 0 {
		t.Errorf("the secrets %v are handed over and lie on the disk still", left)
	}
	if got := scopes[read(t, state+"/dashboard-ui/service-token")]; got != "dashboards metrics:read logs:read traces:read profiles:read" {
		t.Errorf("the token of the dashboards is %q", got)
	}
	if got := scopes[strings.TrimPrefix(read(t, state+"/refs/telemetry-authorization"), "Bearer ")]; got != "kernel-telemetry metrics:write" || !strings.Contains(read(t, state+"/patch/aiops.patch.yml"), "telemetry-otlp") {
		t.Errorf("the token of the kernel is %q", got)
	}
	if !strings.Contains(out, "waiting for") || !strings.Contains(out, "--force-recreate dashboard-ui kernel alert-rules") {
		t.Errorf("it says\n%s", out)
	}
	for text := range scopes {
		if strings.Contains(out, text) {
			t.Errorf("it prints a token:\n%s", out)
		}
	}
	out = s.connect(env, "--state", state)
	if _, _, now := s.has(); now != made || out != "" {
		t.Errorf("a second run makes %d tokens and says %q", now-made, out)
	}
	s.connect(env, "--state", state, "--renew")
	if _, _, now := s.has(); now != made+5 {
		t.Errorf("--renew makes %d tokens, want 5", now-made)
	}
}

// The tokens and the two certificates of a site are as old, so whoever renews the tokens in time renews the
// certificates in the same run: that says so, and names the gateway too, which refuses the kernel until it has
// read the new one.
func TestConnectTellsOfANewCertificate(t *testing.T) {
	_, home, state, all := answers(t)
	if out, err := prepared(t, home, state, all...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s := newSite(t)
	at, err := json.Marshal(map[string]any{"port": json.Number(port(t, s.admin)), "certificate": s.certificate()})
	if err == nil {
		err = errors.Join(os.MkdirAll(home+"/run", 0o700), os.WriteFile(home+"/run/admin.json", append(at, '\n'), 0o600))
	}
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"AIOPS_API_PORT=" + port(t, s.api)}
	if out := s.connect(env, "--state", state); strings.Contains(out, "gateway") {
		t.Errorf("with no new certificate it says\n%s", out)
	}
	selfSigned(t, state+"/refs/edge-key", state+"/refs/edge-cert", "10", "DNS:kernel")
	out := s.connect(env, "--state", state, "--renew")
	if !strings.Contains(out, "The certificate of the kernel is a new one") || !strings.Contains(out, "--force-recreate dashboard-ui kernel alert-rules gateway\n") {
		t.Errorf("with a certificate near its end it says\n%s", out)
	}
}

func TestConnectNeedsATokenOfAPerson(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(bin+"/aiopsctl", []byte("#!/bin/sh\necho 'nobody is signed in: aiopsctl login <address>' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for token, says := range map[string]string{"": "connect.sh: nobody is signed in: aiopsctl login <address>\n", "a\nHost: elsewhere": "AIOPS_API_TOKEN is no token"} {
		cmd := exec.CommandContext(t.Context(), "sh", serverChart+"/connect.sh", "--state", t.TempDir())
		cmd.Env = append(os.Environ(), "AIOPS_API_TOKEN="+token, "PATH="+bin+":"+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), says) {
			t.Errorf("%q: %v\n%s", token, err, out)
		}
	}
}

// Without the variable, or with an empty one, each call has the token that aiopsctl gives then: one of a few
// minutes no longer ends a run that waits for a site. A renewal that fails is waited for. No token is in an argument.
func TestConnectRenewsTheToken(t *testing.T) {
	s := newSite(t)
	s.signed = map[string]bool{}
	env, dir := s.cluster()
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"aiopsctl": `[ "$*" = token ] && [ -z "${AIOPS_API_TOKEN+set}" ] && [ "$AIOPS_API_URL" = https://aiops.example.com ] || exit 9
n=$(($(cat "$KUBE/n" 2> /dev/null || echo 0) + 1))
echo "$n" > "$KUBE/n"
[ "$n" != 3 ] || { echo "the issuer cannot be reached" >&2; exit 1; }
echo "of.a.person.$n"
`,
		"curl": `echo "$*" >> "$KUBE/args"
exec ` + curl + ` "$@"
`,
	} {
		if err := os.WriteFile(dir+"/bin/"+name, []byte("#!/bin/sh\n"+text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out := s.connect(append(env, "AIOPS_API_TOKEN=", "AIOPS_API_URL=https://aiops.example.com"), "--chart", "control", "--secrets", dir+"/secrets")
	if got := s.tokens(); !maps.Equal(got, queryRows) {
		t.Errorf("the query rows have the tokens %v, want %v", got, queryRows)
	}
	if !strings.Contains(out, "000 the issuer cannot be reached") {
		t.Errorf("of a renewal that fails it says\n%s", out)
	}
	if args := read(t, dir+"/kube/args"); args == "" || strings.Contains(args+out, "of.a.person") {
		t.Errorf("a token is in an argument or in what it says:\n%s\n%s", args, out)
	}
}

// Of several sign-ins the one of this site is asked for a token: at the address that --state has, or that the operator
// names. For --chart nobody else knows it, so without it no token is asked for.
func TestConnectAsksTheSignInOfThisSite(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(bin+"/aiopsctl", []byte("#!/bin/sh\necho \"asked for $AIOPS_API_URL.\" >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env, args []string
		says      string
	}{
		"a state":               {nil, []string{"--state", t.TempDir()}, "asked for http://127.0.0.1:8080."},
		"a state, another port": {[]string{"AIOPS_API_PORT=9"}, []string{"--state", t.TempDir()}, "asked for http://127.0.0.1:9."},
		"a state by its name":   {[]string{"AIOPS_API_URL=https://a.example"}, []string{"--state", t.TempDir()}, "asked for https://a.example."},
		"a chart":               {nil, []string{"--chart", "control"}, "set AIOPS_API_URL"},
		"a chart by its name":   {[]string{"AIOPS_API_URL=https://a.example"}, []string{"--chart", "control"}, "asked for https://a.example."},
	} {
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{serverChart + "/connect.sh"}, c.args...)...)
		cmd.Env = append(append(os.Environ(), "AIOPS_API_TOKEN=", "AIOPS_API_URL=", "AIOPS_API_PORT=", "PATH="+bin+":"+os.Getenv("PATH")), c.env...)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), c.says) {
			t.Errorf("%s: %v\n%s; want %q", name, err, out, c.says)
		}
	}
}

// A secret of a plugin that is not of aiops lies under its owner.
func TestConnectHandsOverTheSecretOfAnyOwner(t *testing.T) {
	s, dir := newSite(t), t.TempDir()
	env, _ := s.cluster()
	for name, value := range map[string]string{"tool-mcp/token": "ours", "acme/tool-mcp/token": "theirs"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(dir+"/"+name), 0o700), os.WriteFile(dir+"/"+name, []byte(value), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	out := s.connect(env, "--chart", "control", "--secrets-only", "--secrets", dir)
	secrets, _, _ := s.has()
	if want := map[string]string{"tool-mcp/token": "ours", "acme/tool-mcp/token": "theirs"}; !maps.Equal(secrets, want) {
		t.Errorf("the site has the secrets %v, want %v", secrets, want)
	}
	if !strings.Contains(out, "the secret token of acme/tool-mcp") || strings.Contains(out, "theirs") {
		t.Errorf("it says\n%s", out)
	}
}

// A token that ended does not come back: after two minutes of 401 alone the script says so.
func TestConnectAsksForANewToken(t *testing.T) {
	s := newSite(t)
	s.mu.Lock()
	s.early = append([]int{401, 403}, slices.Repeat([]int{401}, 24)...)
	s.mu.Unlock()
	env, dir := s.cluster()
	// Skip the wait between calls, not the sleep of the port-forward.
	if err := os.WriteFile(dir+"/bin/sleep", []byte("#!/bin/sh\n[ \"$1\" = 5 ] && exit 0\nPATH=${PATH#*:}\nexec sleep \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", serverChart+"/connect.sh", "--chart", "control", "--secrets-only", "--wait", "1")
	cmd.Env = append(append(os.Environ(), "AIOPS_API_TOKEN=of.a.person"), env...)
	out, err := cmd.CombinedOutput()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil || len(s.early) != 0 || !strings.Contains(string(out), "AIOPS_API_TOKEN (401)") || !strings.Contains(string(out), "take a new one and run this again") {
		t.Errorf("%d answers left: %v\n%s", len(s.early), err, out)
	}
}

// cluster is a kubectl that answers for the site, with the environment for connect.sh and its directory.
func (s *aSite) cluster() (env []string, dir string) {
	s.Helper()
	dir = s.TempDir()
	const kubectl = `#!/bin/sh
[ "$1 $2" = "-n control" ] || exit 9
shift 2
echo "$*" >> "$KUBE/calls"
case "$*" in
"get secret aiops-kernel -o jsonpath={.data.gateway-ca}") base64 < "$KUBE/ca.pem" ;;
"port-forward --address 127.0.0.1 deployment/kernel :8080 :8081")
  echo "Forwarding from 127.0.0.1:$API -> 8080"
  echo "Forwarding from 127.0.0.1:$ADMIN -> 8081"
  exec sleep 60 ;;
"get secret "*) cat "$KUBE/$3" 2> /dev/null || : ;;
"patch secret "*) cat "$7" > "$KUBE/$3" ;;
"rollout restart deployment "*) ;;
*) exit 9 ;;
esac
`
	for name, text := range map[string]string{"bin/kubectl": kubectl, "kube/ca.pem": s.certificate(), "secrets/llm-provider-openai-compatible/api-key": "key-of-the-model"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(dir+"/"+name), 0o700), os.WriteFile(dir+"/"+name, []byte(text), 0o700)); err != nil {
			s.Fatal(err)
		}
	}
	return []string{"PATH=" + dir + "/bin:" + os.Getenv("PATH"), "KUBE=" + dir + "/kube", "API=" + port(s.T, s.api), "ADMIN=" + port(s.T, s.admin)}, dir
}

// On a cluster the same script reaches the site by a port-forward of kubectl, and writes the tokens of the
// dashboards and of the kernel into their Secrets.
func TestConnectOnACluster(t *testing.T) {
	s := newSite(t)
	env, dir := s.cluster()
	out := s.connect(env, "--chart", "control", "--secrets", dir+"/secrets")
	secrets, scopes, made := s.has()
	if got := s.tokens(); !maps.Equal(got, queryRows) || secrets["llm-provider-openai-compatible/api-key"] != "key-of-the-model" {
		t.Errorf("the query rows have the tokens %v, and the site the secrets %v", got, slices.Collect(maps.Keys(secrets)))
	}
	for secret, want := range map[string]string{"aiops-dashboard-ui": "service-token dashboards metrics:read logs:read traces:read profiles:read", "aiops-kernel": "telemetry-authorization kernel-telemetry metrics:write"} {
		var patch struct{ Data map[string][]byte }
		if err := json.Unmarshal([]byte(read(t, dir+"/kube/"+secret)), &patch); err != nil {
			t.Fatal(err)
		}
		for key, v := range patch.Data {
			if got := key + " " + scopes[strings.TrimPrefix(string(v), "Bearer ")]; got != want || (secret == "aiops-kernel") != strings.HasPrefix(string(v), "Bearer ") {
				t.Errorf("the Secret %s has %s, want %s", secret, got, want)
			}
		}
	}
	if !strings.Contains(read(t, dir+"/kube/calls"), "rollout restart deployment dashboard-ui") || !strings.Contains(out, "kernel.telemetryToken=true") {
		t.Errorf("it says\n%s", out)
	}
	s.connect(env, "--chart", "control")
	if _, _, now := s.has(); now != made {
		t.Errorf("a second run makes %d tokens", now-made)
	}
}

// Where a store of the site writes the two Secrets, each key has a text from the start. The script then makes the tokens of the
// kernel's own rows alone, and touches neither a Secret nor a workload.
func TestConnectLeavesTheSecretsOfAStore(t *testing.T) {
	s := newSite(t)
	env, dir := s.cluster()
	for _, name := range []string{"aiops-dashboard-ui", "aiops-kernel"} {
		if err := os.WriteFile(dir+"/kube/"+name, []byte("bm9uZQ=="), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.connect(env, "--chart", "control")
	if _, scopes, _ := s.has(); len(scopes) != len(queryRows) || !maps.Equal(s.tokens(), queryRows) {
		t.Errorf("it makes %d tokens, and the query rows have %v", len(scopes), s.tokens())
	}
	if calls := read(t, dir+"/kube/calls"); strings.Contains(calls, "patch") || strings.Contains(calls, "rollout") {
		t.Errorf("it asks\n%s", calls)
	}
}

// A new token of the kernel is of no use before the kernel starts again, which an upgrade with the values that
// the release has already does not do.
func TestARenewalOnAClusterStartsTheKernel(t *testing.T) {
	s := newSite(t)
	env, dir := s.cluster()
	if out := s.connect(env, "--chart", "control"); !strings.Contains(out, "kernel.telemetryToken=true") || strings.Contains(read(t, dir+"/kube/calls"), "deployment kernel") {
		t.Errorf("the first run says\n%s", out)
	}
	if out := s.connect(env, "--chart", "control", "--renew"); strings.Contains(out, "telemetryToken") || !strings.Contains(read(t, dir+"/kube/calls"), "rollout restart deployment kernel\n") {
		t.Errorf("--renew says\n%s\nand asks\n%s", out, read(t, dir+"/kube/calls"))
	}
}

// The chart has the same answers as values, and its notes name each that is not set.
func TestTheChartAsksForWhatNobodyCanGuess(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const site = webhook + `kernel:
  people: {issuer: "https://login.example.org", admins: [ann], approvers: [bob], viewers: [vic, "auth0|8"], platformAdmins: [ann, release]}
  model: {url: "https://models.example.com/v1", id: "org/model-1", price: {input: "0", cachedInput: "0", output: "0"}}
  notices: true
  clusterName: prod
  leases: {enabled: true, namespaces: [shop], refuseManaged: true}
`
	file := t.TempDir() + "/chart.patch.yml"
	text, _ := charts.At(charts.Named(render(t, h, site), "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	got := configs(t, file, func(string) string { return "https://hooks.example.org/x" })
	for id, want := range map[string]string{
		"identity-oidc":                                   `enabled true {"audience":"aiops","issuer":"https://login.example.org","tenant":"default"}`,
		"tenant-directory":                                `enabled true {"admins":[{"role":"tenant-admin","subject":"https://login.example.org#ann"},{"role":"operator","subject":"https://login.example.org#ann"},{"role":"approver","subject":"https://login.example.org#bob"},{"role":"viewer","subject":"https://login.example.org#vic"},{"role":"viewer","subject":"https://login.example.org#auth0|8"},{"role":"platform-admin","subject":"https://login.example.org#ann"},{"role":"platform-admin","subject":"https://login.example.org#release"}]}`,
		"llm-provider-openai-compatible":                  `enabled true {"baseURL":"https://models.example.com/v1"}`,
		"notifier-webhook":                                `enabled true {"receives":["incidents","approvals","digests","pages"],"url":"${file:notices-url}"}`,
		"pillar-incident:remediation-executor-kubernetes": `enabled true {"actions":["rollout-restart","scale","rollback-replicaset","delete-pod"],"clusters":{"prod":{"account":"/var/run/secrets/kubernetes.io/serviceaccount"}},"refuseManaged":true}`,
		"pillar-incident:lease-kubernetes":                `enabled true {"clusters":{"prod":{"account":"/etc/aiops/lease-issuer"}}}`,
	} {
		if got[id] != want {
			t.Errorf("the row %s has %s, want %s", id, got[id], want)
		}
	}
	// The form of a notice goes into the row as it is given.
	for field, want := range map[string]string{"preset": "discord", "template": `{"text": "<b>{{title}}\n{{body}}"}`} {
		quoted, _ := json.Marshal(want)
		text, _ := charts.At(charts.Named(render(t, h, strings.Replace(site, "notices: true", "notices: {"+field+": "+string(quoted)+"}", 1)), "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, raw, _ := strings.Cut(configs(t, file, func(string) string { return "https://hooks.example.org/x" })["notifier-webhook"], "enabled true ")
		var row map[string]any
		if err := json.Unmarshal([]byte(raw), &row); err != nil || len(row) != 3 || row[field] != want || row["url"] != "${file:notices-url}" {
			t.Errorf("with the %s of the values the row has %s, %v", field, raw, err)
		}
	}
	if !strings.Contains(got["llm-gateway"], `"model":"org/model-1"`) || !strings.Contains(got["llm-gateway"], `"contextTokens":32768`) {
		t.Errorf("the model is %s", got["llm-gateway"])
	}
	notes := func(values string, more ...string) string {
		t.Helper()
		in := t.TempDir() + "/values.yaml"
		if err := os.WriteFile(in, []byte(values), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := h.Run(t, append([]string{"install", "aiops", h.Chart, "-n", "aiops-backends", "--dry-run=client", "-f", in, "--set", "kernel.image=" + serverImage}, more...)...)
		if err != nil {
			t.Fatal(err, out)
		}
		_, out, _ = strings.Cut(out, "\nNOTES:")
		return out
	}
	if out := notes(site); strings.Contains(out, "NOT SET YET") || !strings.Contains(out, "sh connect.sh --chart aiops --secrets secrets") {
		t.Errorf("with every answer the notes are\n%s", out)
	}
	old := strings.Replace(site, ", platformAdmins: [ann, release]", "", 1)
	if out := notes(old); !strings.Contains(out, "no platform-admin is named to manage plugins") ||
		!strings.Contains(out, "An upgrade does not turn a tenant-admin into a platform-admin") {
		t.Errorf("without platform admins the notes are\n%s", out)
	}
	patch := func(values string) string {
		r := charts.Named(render(t, h, values, "--is-upgrade"), "ConfigMap", "kernel-patch")
		text, _ := charts.At(r, "data", "chart.patch.yml").(string)
		return text
	}
	if out := patch(old); strings.Contains(out, "role: platform-admin") || !strings.Contains(out, "role: tenant-admin") {
		t.Errorf("an upgrade without platform admins writes\n%s", out)
	}
	const variable = "AIOPS_REF_ADMINISTRATION"
	if said := fmt.Sprint(render(t, h, old, "--is-upgrade")); strings.Contains(said, variable) || !strings.Contains(fmt.Sprint(render(t, h, site)), variable) {
		t.Errorf("the administration follows the platform admins: %v", strings.Contains(said, variable))
	}
	if out := patch(site); strings.Count(out, "role: platform-admin") != 2 {
		t.Errorf("an upgrade with platform admins writes\n%s", out)
	}
	out := notes(webhook)
	for _, v := range []string{"kernel.people ", "kernel.model ", "kernel.notices ", "kernel.leases "} {
		if !strings.Contains(out, "\n  "+v) {
			t.Errorf("without %s the notes are\n%s", v, out)
		}
	}
	for name, set := range map[string]string{"an issuer with nobody": "kernel.people.issuer=https://login.example.org", "an issuer in clear": "kernel.people.issuer=http://x,kernel.people.admins={ann}",
		"an address for the notices": "kernel.notices=https://hooks.example.org/x", "a preset that there is not": "kernel.notices.preset=pager", "two forms of a notice": "kernel.notices.preset=teams,kernel.notices.template=x",
		"a template that is no text": "kernel.notices.template.text=x",
		"a model with no price":      "kernel.model.url=https://models.example.com/v1,kernel.model.id=m", "a platform admin with no issuer": "kernel.people.platformAdmins={ann}",
		"a fragment in the issuer": "kernel.people.issuer=https://login.example.org#other,kernel.people.admins={ann},kernel.people.platformAdmins={ann}"} {
		if _, err := h.Render(t, "aiops", "aiops-backends", webhook, "--set", "kernel.image="+serverImage, "--set", set); err == nil {
			t.Errorf("the chart renders with %s", name)
		}
	}
	for _, list := range []string{`ann`, `[true]`, `[""]`, `[ann, ann]`} {
		values := strings.Replace(site, "[ann, release]", list, 1)
		if _, err := h.Render(t, "aiops", "aiops-backends", values, "--set", "kernel.image="+serverImage); err == nil || !strings.Contains(err.Error(), "kernel.people.platformAdmins") {
			t.Errorf("platformAdmins %s: %v", list, err)
		}
	}
}

// The groups of the issuer, their claim and the client for people are values too. A release that an upgrade
// gives the values of before has none of them, and the rows that it had.
func TestTheChartTakesGroupsAndASignIn(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const id = "https://login.example.org"
	rows := func(people string) map[string]string {
		t.Helper()
		file := t.TempDir() + "/chart.patch.yml"
		text, _ := charts.At(charts.Named(render(t, h, webhook+"kernel:\n  people: {issuer: \""+id+"\", "+people+"}\n"), "ConfigMap", "kernel-patch"), "data", "chart.patch.yml").(string)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return configs(t, file, func(string) string { return "" })
	}
	// A group that is there twice, as after a merge of two files, is there once: the row refuses the repetition.
	got := rows(`groupsClaim: roles, login: {clientID: aiops, scopes: [openid, offline_access]}, groups: {admins: ["/platform admins", "/platform admins"], operators: ["/platform admins", /on-call, /on-call], approvers: ["/a,b#c", "/a,b#c"], viewers: [/everybody, /everybody]}`)
	if want := `enabled true {"audience":"aiops","groupsClaim":"roles","issuer":"` + id + `","login":{"clientID":"aiops","scopes":["openid","offline_access"]},"tenant":"default"}`; got["identity-oidc"] != want {
		t.Errorf("the issuer is %s, want %s", got["identity-oidc"], want)
	}
	if want := groupRows(id, "/platform admins", "tenant-admin", "/platform admins", "operator", "/on-call", "operator", "/a,b#c", "approver", "/everybody", "viewer"); got["tenant-directory"] != want {
		t.Errorf("the groups are %s, want %s", got["tenant-directory"], want)
	}
	got = rows("admins: [ann], groups: null, groupsClaim: null, login: null")
	if want := `enabled true {"audience":"aiops","issuer":"` + id + `","tenant":"default"}`; got["identity-oidc"] != want || strings.Contains(got["tenant-directory"], "groups") {
		t.Errorf("with the values of before the rows are %s and %s", got["identity-oidc"], got["tenant-directory"])
	}
	if got := rows("platformAdmins: [root], groups: {admins: [/admins]}"); got["tenant-directory"] != besideRoot(id) {
		t.Errorf("a group and a platform-admin are %s, want %s", got["tenant-directory"], besideRoot(id))
	}
	const issuer = "kernel.people.issuer=" + id
	for name, set := range map[string]string{"no group of administrators": issuer + ",kernel.people.groups.approvers={a}", "a group with no issuer": "kernel.people.groups.viewers={a}",
		"the same viewer twice": issuer + ",kernel.people.admins={ann},kernel.people.viewers={vic,vic}", "a viewer that is YAML": issuer + `,kernel.people.admins={ann},kernel.people.viewers={a"b}`,
		"a viewer with no administrator": issuer + ",kernel.people.viewers={vic}", "a viewer with no issuer": "kernel.people.viewers={vic}",
		"a client with no issuer": "kernel.people.login.clientID=aiops", "a group with a quote": issuer + `,kernel.people.groups.admins={a"b}`,
		"a sign-in with no ID token": issuer + ",kernel.people.admins={ann},kernel.people.login.clientID=aiops,kernel.people.login.scopes={offline_access}"} {
		if _, err := h.Render(t, "aiops", "aiops-backends", webhook, "--set", "kernel.image="+serverImage, "--set", set); err == nil || !strings.Contains(err.Error(), "kernel.people") {
			t.Errorf("the chart takes %s: %v", name, err)
		}
	}
}

// The three lines of the install page change one limit of a row whose other fields the chart wrote: a site that sets
// it keeps its administrators (ADR-059, the addition of 2026-12-30).
func TestASiteSetsOneLimitAndKeepsItsPeople(t *testing.T) {
	const lines = `- id: tenant-directory
  set:
    limits: {runBudgets: {incident/investigate: {steps: 60}}}
`
	inValues := "  patch: |\n    " + strings.ReplaceAll(strings.TrimSpace(lines), "\n", "\n    ") + "\n"
	if !strings.Contains(read(t, root+"/docs/install/self-host-full.md"), "kernel:\n"+inValues) {
		t.Error("the install page has other lines")
	}
	all := render(t, charts.New(t, serverChart, packaged...), webhook+"kernel:\n  people: {issuer: \"https://login.example.org\", admins: [ann], approvers: [bob]}\n"+inValues)
	reg, _, _, err := dist.Load()
	if err != nil {
		t.Fatal(err)
	}
	files, patches := fstest.MapFS{}, []boot.File{}
	for _, name := range []string{"chart.patch.yml", "site.patch.yml"} { // in the order of the arguments of the kernel
		text, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-patch"), "data", name).(string)
		files[name] = &fstest.MapFile{Data: []byte(text)}
		patches = append(patches, boot.File{FS: files, Path: name})
	}
	c, warnings, err := boot.Compose(boot.Sources{Profile: "self-host-full", Home: dist.Shipped(), Bundles: dist.Shipped(), Patches: patches}, boot.Options{Server: true, Modules: reg.Modules})
	if err != nil || len(warnings) > 0 {
		t.Fatal(err, warnings)
	}
	const person = `{role: "%s", subject: "https://login.example.org#%s"}`
	want := "{admins: [" + fmt.Sprintf(person, "tenant-admin", "ann") + ", " + fmt.Sprintf(person, "operator", "ann") + ", " + fmt.Sprintf(person, "approver", "bob") +
		"], limits: {runBudgets: {incident/investigate: {steps: int(60)}}}}"
	i := slices.IndexFunc(c.Rows, func(r boot.ComposedRow) bool { return r.ID == "tenant-directory" })
	if got := boot.ShowValue(c.Rows[i].Config); got != want {
		t.Errorf("the row has %s, want %s", got, want)
	}
	cfg, err := boot.ParseConfig("limits", []byte("limits: {runBudgets: {incident/investigate: {steps: 60}}}"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Modules["aiops/tenant-directory"].Plugin.(kernel.Plugin).Decode(cfg); err != nil {
		t.Error("the row refuses the limit:", err)
	}
}

func TestTheChartWritesTheTrustOfASite(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	const trustPath = "/etc/aiops/patch/trust.yaml"
	const issuer = "https://login.example.org"
	const people = "kernel:\n  people: {issuer: " + issuer + ", admins: [ann], approvers: [zoe, bob, bob], platformAdmins: [zoe, ann]}\n"
	patchData := func(all []charts.Resource) map[string]any {
		data, _ := charts.At(charts.Named(all, "ConfigMap", "kernel-patch"), "data").(map[string]any)
		return data
	}
	pod := func(all []charts.Resource) any { return charts.At(workloads(all)["aiops/kernel"], "spec", "template") }
	readTrust := func(text string) (boot.Trust, error) {
		return boot.ReadTrust(fstest.MapFS{"trust.yaml": {Data: []byte(text)}})
	}
	trustText := func(all []charts.Resource) string {
		t.Helper()
		text, _ := patchData(all)["trust.yaml"].(string)
		if text == "" {
			t.Fatal("kernel-patch has no trust.yaml")
		}
		return text
	}
	args := func(all []charts.Resource) []any {
		containers := charts.At(pod(all), "spec", "containers").([]any)
		return charts.At(containers[0], "args").([]any)
	}
	checksum := func(all []charts.Resource) any { return charts.At(pod(all), "metadata", "annotations", "aiops/trust") }
	for _, values := range []string{webhook, webhook + "kernel: {trust: {}}\n", webhook + strings.Replace(people, ", platformAdmins: [zoe, ann]", "", 1)} {
		old := render(t, h, values, "--is-upgrade")
		data := patchData(old)
		if _, present := data["trust.yaml"]; present || len(data) != 2 || data["chart.patch.yml"] == nil || data["site.patch.yml"] == nil {
			t.Error("without trust or platformAdmins kernel-patch must have only the two row patches")
		}
		want := []any{"--profile", "self-host-full", "--home", "/var/lib/aiops/home", "--refs-dir", "/etc/aiops/refs",
			"--patch", "/etc/aiops/patch/chart.patch.yml", "--patch", "/etc/aiops/patch/site.patch.yml"}
		if got := args(old); !slices.Equal(got, want) || checksum(old) != nil {
			t.Errorf("without trust or platformAdmins the kernel has args %v and trust checksum %v", got, checksum(old))
		}
	}

	derived := render(t, h, webhook+strings.Replace(people, "approvers: [zoe, bob, bob], ", "", 1))
	if got := args(derived); len(got) < 2 || !slices.Equal(got[len(got)-2:], []any{"--trust", trustPath}) {
		t.Errorf("the kernel has args %v, want --trust %s", got, trustPath)
	}
	if got, err := readTrust(trustText(derived)); err != nil || !slices.Equal(got.Confirmers, []string{issuer + "#ann", issuer + "#zoe"}) {
		t.Errorf("boot reads the trust inferred from platform admins as %+v, %v", got, err)
	}
	b, _ := json.Marshal(charts.At(pod(derived), "spec"))
	for _, want := range []string{`{"mountPath":"/etc/aiops/patch","name":"patch","readOnly":true}`, `{"configMap":{"name":"kernel-patch"},"name":"patch"}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the kernel has no %s", want)
		}
	}
	text := trustText(render(t, h, webhook+people))
	want := []string{issuer + "#ann", issuer + "#bob", issuer + "#zoe"}
	if got, err := readTrust(text); err != nil || !slices.Equal(got.Confirmers, want) || got.Additions != "two-people" || strings.Contains(text, "additions:") {
		t.Errorf("the inferred trust is %+v, %v; want confirmers %v and no additions field", got, err, want)
	}

	const key = `-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEDPUA/g3IPqH6QTcfQ0jRwcMFM0tN
7yQPBey7pje6bz/JcApeDVyUU/8pRp2KZLPoQlYINAMey7QYvuqN7/5CSg==
-----END PUBLIC KEY-----

`
	const keyID = "pgDZjw/2WEDWgSL8kX/2FuBZeWTq7P62DET/4n/nGbE="
	policy := `  trust:
    additions: one-person
    confirmers: [https://other.example.org#cara]
    signers:
      - ids: [acme/*, beta/echoer]
        key: |+
          ` + strings.ReplaceAll(strings.TrimRight(key, "\n"), "\n", "\n          ") + "\n\n"
	explicit := render(t, h, webhook+"kernel:\n"+policy)
	text = trustText(explicit)
	var raw struct {
		Signers []struct{ Key string }
	}
	if err := yaml.Unmarshal([]byte(text), &raw); err != nil || len(raw.Signers) != 1 || raw.Signers[0].Key != key {
		t.Errorf("the signer's public key did not survive rendering byte for byte: %v", err)
	}
	if got, err := readTrust(text); err != nil || len(got.Signers) != 1 || got.Signers[0].KeyID != keyID || got.Additions != "one-person" || !slices.Equal(got.Confirmers, []string{"https://other.example.org#cara"}) {
		t.Errorf("boot reads the explicit trust as %+v, %v", got, err)
	}
	if got := args(explicit); !slices.Contains(got, "--trust") {
		t.Errorf("the trust map alone did not add --trust to %v", got)
	}
	withPeople := render(t, h, webhook+people+policy)
	if got := trustText(withPeople); got != text {
		t.Error("explicit confirmers are not replaced by the people of the site")
	}
	empty := render(t, h, webhook+people+"  trust: {additions: 'off', confirmers: []}\n")
	if text := trustText(empty); !strings.Contains(text, "confirmers: []") {
		t.Errorf("explicitly empty confirmers are not preserved: %s", text)
	} else if got, err := readTrust(text); err != nil || got.Additions != "off" || len(got.Confirmers) != 0 {
		t.Errorf("boot reads the policy with no confirmers as %+v, %v", got, err)
	}
	if checksum(empty) == nil || checksum(withPeople) == nil || checksum(empty) == checksum(withPeople) {
		t.Error("editing trust without editing the people does not start the kernel again")
	}
	withoutPeople := trustText(render(t, h, webhook+"kernel: {trust: {additions: two-people}}\n"))
	if strings.Contains(withoutPeople, "confirmers:") {
		t.Errorf("the chart wrote confirmers without any people: %s", withoutPeople)
	}
	withApprovers := trustText(render(t, h, webhook+strings.Replace(people, ", platformAdmins: [zoe, ann]", "", 1)+"  trust: {additions: two-people}\n"))
	if got, err := readTrust(withApprovers); err != nil || !slices.Equal(got.Confirmers, []string{issuer + "#bob", issuer + "#zoe"}) {
		t.Errorf("boot reads the policy with only approvers as %+v, %v", got, err)
	}
	unsorted := trustText(render(t, h, webhook+"kernel: {trust: {allowUnsigned: [beta/b, acme/a]}}\n"))
	if _, err := readTrust(unsorted); err == nil || !strings.Contains(err.Error(), "allowUnsigned is a set: each entry once, sorted") {
		t.Errorf("operator-authored lists must still reach the reader unsorted: %v", err)
	}
}

func TestTheChartRefusesBadTrustValues(t *testing.T) {
	h := charts.New(t, serverChart, packaged...)
	for value, says := range map[string]string{
		`"not a map"`:           "kernel.trust is a map",
		`false`:                 "kernel.trust is a map",
		`[]`:                    "kernel.trust is a map",
		`{addition: off}`:       "kernel.trust.addition is not a field",
		`{additions: everyone}`: "kernel.trust.additions is one of",
		`{additions: []}`:       "kernel.trust.additions is one of",
	} {
		if _, err := h.Render(t, "aiops", "aiops-backends", webhook+"kernel: {trust: "+value+"}\n", "--set", "kernel.image="+serverImage); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("kernel.trust %s: %v; want %q", value, err, says)
		}
	}
}

// The page that an operator follows names files, options and commands that there are.
func TestTheInstallPageNamesWhatThereIs(t *testing.T) {
	page := read(t, root+"/docs/install/self-host-full.md")
	help := func(script string) string {
		out, err := exec.CommandContext(t.Context(), "sh", root+"/"+script, "--help").CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return string(out)
	}
	texts := map[string]string{"prepare.sh": help("deploy/compose/self-host-full/prepare.sh"), "connect.sh": help("deploy/helm/aiops/connect.sh"), "secrets.sh": help("deploy/helm/aiops/secrets.sh"),
		"install.sh": help("agent/install/install.sh")}
	seen := map[string]bool{}
	// A command goes on behind a backslash.
	for _, line := range strings.Split(strings.ReplaceAll(page, "\\\n", " "), "\n") {
		for script, text := range texts {
			_, args, ok := strings.Cut(line, script)
			if !ok || strings.HasPrefix(line, "**") {
				continue
			}
			seen[script] = true
			for _, option := range regexp.MustCompile(`--[a-z-]+[a-z]`).FindAllString(strings.Split(strings.Split(args, "`")[0], " > ")[0], -1) {
				if !strings.Contains(text, option+" ") && !strings.Contains(text, option+"]") {
					t.Errorf("%s has no option %s: %s", script, option, line)
				}
			}
		}
	}
	if len(seen) != len(texts) {
		t.Errorf("the page runs the scripts %v", slices.Collect(maps.Keys(seen)))
	}
	for _, m := range regexp.MustCompile("(?m)(?:^|`| )aiopsctl ((?:[a-z]+-?[a-z]*)(?: [a-z]+(?:-[a-z]+)*)*)").FindAllStringSubmatch(page, -1) {
		words := strings.Fields(m[1])
		found := false
		for n := len(words); n > 0 && !found; n-- {
			files, _ := filepath.Glob(root + "/plugins/command-*/testdata/help/" + strings.Join(words[:n], "-") + ".golden")
			found = len(files) == 1
		}
		if !found && strings.Contains(page, "`aiopsctl "+m[1]) || !found && strings.Contains(page, "\naiopsctl "+m[1]) {
			t.Errorf("there is no command aiopsctl %s", m[1])
		}
	}
	for _, file := range []string{"deploy/compose/self-host-full/cluster-reader.yaml", "deploy/compose/self-host-full/prepare.sh", "deploy/compose/self-host-full.yaml", "deploy/helm/aiops/connect.sh", "agent/install/install.sh"} {
		if _, err := os.Stat(root + "/" + file); err != nil || !strings.Contains(page, file) {
			t.Errorf("the page does not name %s, or it is gone: %v", file, err)
		}
	}
	if !strings.Contains(page, "aiops-agent") {
		t.Error("the page does not name the chart aiops-agent")
	}
	for chart, commands := range map[string][]string{serverChart: {"install", "upgrade"}, agentChart: {"install"}} {
		var metadata struct{ Name, Version string }
		if err := yaml.Unmarshal([]byte(read(t, chart+"/Chart.yaml")), &metadata); err != nil {
			t.Fatal(err)
		}
		for _, command := range commands {
			prefix := "\nhelm " + command + " " + metadata.Name + " "
			registry := strings.Index(page, prefix+"oci://ghcr.io/mutex-solutions/charts/"+metadata.Name+" --version "+metadata.Version+" ")
			archive := strings.Index(page, prefix+metadata.Name+"-"+metadata.Version+".tgz ")
			if registry < 0 || archive < registry {
				t.Errorf("the page must show the registry and then the archive for helm %s %s %s", command, metadata.Name, metadata.Version)
			}
		}
	}
	// The values of part B and those for a site with stores of its own render.
	h := charts.New(t, serverChart, packaged...)
	for _, part := range []string{"platformHealth: {receiver: {secret", "  patch: |"} {
		for _, block := range regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(page, -1) {
			if !strings.Contains(block[1], part) {
				continue
			}
			values := strings.NewReplacer("<nodes>, <pods>, <services>", "192.0.2.0/24", "<sub of the first administrator>", "ann", "<sub of another person>", "bob", "<id>", "m").Replace(block[1])
			var more []string
			if strings.Contains(block[1], "patch: |") {
				more = []string{"-f", serverChart + "/values-aiops-only.yaml"}
			}
			render(t, h, values, more...)
		}
	}
}

// says is what secrets.sh tells an operator who gives it no name.
func says(t *testing.T) string {
	t.Helper()
	var told strings.Builder
	cmd := exec.CommandContext(t.Context(), "sh", serverChart+"/secrets.sh", "--database", "db.example.com:5432", "--passwords", t.TempDir()+"/passwords.sql")
	cmd.Stderr = &told
	if err := cmd.Run(); err != nil {
		t.Fatal(err, told.String())
	}
	return told.String()
}

// What a new machine and a new database need before the first command of each part works.
func TestTheInstallPageCanBeFollowed(t *testing.T) {
	page := read(t, root+"/docs/install/self-host-full.md")
	// Without the prefix bootstrap.sql stops, and psql then ends well with nothing made.
	for name, text := range map[string]string{"the page": page, "secrets.sh": says(t)} {
		if !strings.Contains(text, "aiops.bootstrap_role_prefix=aiops_") || !strings.Contains(text, "ON_ERROR_STOP=1") {
			t.Errorf("%s does not say how bootstrap.sql is run", name)
		}
	}
	if !strings.Contains(page, "sudo install -d") {
		t.Error("the user of the site makes a directory below one of root")
	}
	// stack-provisioning revokes each token of the name alert-router that it did not make.
	if regexp.MustCompile(`--name alert-router\s`).MatchString(page) {
		t.Error("the page makes a token of a name that self-host-full revokes")
	}
	for _, name := range []string{"kernel.authorities", "--metrics ", "aiopsctl-<version>-linux-amd64.tar.gz", "global.database.majorVersion"} {
		if !strings.Contains(page, name) {
			t.Errorf("the page does not name %s", name)
		}
	}
	for _, text := range []string{"final releases from `0.2.0` on", "cosign verify --key release.pub --insecure-ignore-tlog=true", "docs/release.pub",
		"\nhelm show chart oci://ghcr.io/mutex-solutions/charts/aiops\n", "--version '~0.2.0'", "`helm repo add` and `helm search repo`"} {
		if !strings.Contains(page, text) {
			t.Errorf("the page does not say %q", text)
		}
	}
}
