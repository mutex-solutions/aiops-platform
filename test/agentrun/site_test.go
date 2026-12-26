// SPDX-License-Identifier: Apache-2.0

package agentrun

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	harnesses "github.com/mutex-solutions/aiops-platform/sdk/def/harnesses/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/test/agentrun/agentsite"
)

// TestASiteOfTheInstallGuide: a site that is set up by docs/install/self-host-full.md alone works. Its
// people, its model, its cluster and the address of its notices are options of prepare.sh, connect.sh makes the
// service token of each query row and hands over the secrets, and nobody writes a row of the profile. Then an
// alert becomes an incident, the model of the site reads the metrics, the logs and the cluster, each with the
// credential that the set-up made, the notice goes out, and a restart of the workload waits for an approval.
//
// The rows that the deployment points at its own containers are those of ship, and the issuer has the
// address of this host in place of an https one. No gateway publishes the first signing key here, so the
// test says that one did; test/telemetry has the site with the gateway.
func TestASiteOfTheInstallGuide(t *testing.T) {
	st, cluster, mail, model := newStores(t), kubetest.New(t), newMailbox(t), agentsite.NewModel(t)
	model.Answer(investigator)
	cluster.Add(web, `{"kind":"Deployment","apiVersion":"apps/v1","spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"app","image":"shop:1"}]}}}}`)
	dir, err := os.MkdirTemp("", "aiops-site-") // t.TempDir may hold a sign that prepare.sh refuses
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	state := filepath.Join(dir, "state")
	for name, text := range map[string]string{"home/image.yaml": "image: registry.invalid/aiops@sha256:" + strings.Repeat("0", 64) + "\n", "bootstrap.sql": "", "model.key": "key-of-the-model\n",
		"prod/server": cluster.URL + "\n", "prod/ca.crt": cluster.Authority(), "prod/read-token": cluster.Token(kubetest.Reader) + "\n", "prod/issuer-token": cluster.Token(kubetest.Issuer) + "\n"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700), os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	deploy := filepath.Join(agentsite.Repo(), "deploy")
	const issuer = "https://login.example.org/default"
	if out, err := exec.CommandContext(t.Context(), "sh", filepath.Join(deploy, "compose/self-host-full/prepare.sh"), "--home", filepath.Join(dir, "home"), "--state", state, "--bootstrap", filepath.Join(dir, "bootstrap.sql"),
		"--platform-health", "none", "--issuer", issuer, "--admin", "ann", "--model-url", model.URL, "--model", "scripted", "--model-price", "0,0,0", "--model-key", filepath.Join(dir, "model.key"),
		"--cluster", "prod="+filepath.Join(dir, "prod"), "--notices", mail.URL).CombinedOutput(); err != nil {
		t.Fatalf("prepare.sh: %v\n%s", err, out)
	}

	refs := st.refs()
	refs["notices-url"] = file(t, filepath.Join(state, "refs", "notices-url"))
	s := ship(t, "self-host-full", []string{"default"}, refs, func(s *shipped) string {
		layer := "- {id: fleet-sweeper, enabled: false}\n" // the corpus of the metrics store does not hold its query
		for _, part := range []string{"people", "model", "clusters", "notices"} {
			layer += file(t, filepath.Join(state, "site", part+".yml"))
		}
		return strings.ReplaceAll(layer, issuer, strings.TrimSuffix(s.people.Subject("default", ""), "#"))
	})
	s.whole()
	s.holds("the tenant", "SELECT tenant_id FROM tenant_directory.tenant WHERE status = 'active'", "default")
	s.holds("the key that signs service tokens", "SELECT count(*)::text FROM auth.signing_key WHERE purpose = 'edge'", "1")
	if err := smokeboot.Exec(t.Context(), s.db, "UPDATE auth.signing_key SET rendered_at = now() - interval '1 hour', published_at = now() - interval '1 hour', not_before = now() - interval '30 minutes'"); err != nil {
		t.Fatal(err)
	}

	env := strings.Replace(file(t, filepath.Join(state, ".env")), "AIOPS_HOME="+filepath.Join(dir, "home"), "AIOPS_HOME="+s.Home, 1)
	if err := os.WriteFile(filepath.Join(state, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	ann := person{s, s.people.At(s.Proc, "default", "ann")}
	site, _ := ann.Site()
	at, err := url.Parse(site)
	if err != nil {
		t.Fatal(err)
	}
	connect := exec.CommandContext(t.Context(), "sh", filepath.Join(deploy, "helm/aiops/connect.sh"), "--state", state, "--wait", "2")
	connect.Env = append(os.Environ(), "AIOPS_API_TOKEN="+s.people.Token("default", "ann"), "AIOPS_API_PORT="+at.Port())
	said, err := connect.CombinedOutput()
	if err != nil {
		t.Fatalf("connect.sh: %v\n%s", err, said)
	}
	t.Logf("connect.sh says\n%s", said)

	send := ann.sender(ann)
	send(alert("default", "firing"))
	ann.await("the end of the investigation", func() bool { r := ann.incident(); return len(r.Runs) == 1 && r.Runs[0].Over() })
	one := ann.incident()
	if run := one.Runs[0]; one.Key.String() != workload || run.State != incidents.RunComplete || run.Contract != incidents.RCAv1 || run.StoppedBy != string(harnesses.Done) {
		t.Fatalf("the incident is %+v", one)
	}
	var rca incidents.RCA
	if err := json.Unmarshal(one.Runs[0].RCA, &rca); err != nil {
		t.Fatal(err)
	}
	var read []string
	for _, e := range rca.Evidence {
		if !e.Found {
			t.Errorf("the run has no result for the evidence %+v", e)
		}
		read = append(read, e.Tool)
	}
	if want := []string{"tool-metrics-query", "tool-logs-query", "tool-kubernetes-read"}; !slices.Equal(read, want) {
		t.Errorf("the evidence is of the tools %q, want %q", read, want)
	}
	if st.m != nil {
		scopes := func(authorization string) string { // of a service token
			parts := strings.Split(authorization, ".")
			if len(parts) != 3 {
				return "no token"
			}
			b, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims struct{ Sub, Scope string }
			_ = json.Unmarshal(b, &claims)
			return claims.Scope
		}
		for _, a := range st.m.Calls() {
			if got := scopes(a.Authorization); got != "metrics:read" {
				t.Errorf("the metrics store is asked with a token of the scope %q", got)
			}
		}
		for _, a := range st.l.Calls() {
			if got := scopes(a.Authorization); got != "logs:read" {
				t.Errorf("the logs store is asked with a token of the scope %q", got)
			}
		}
	}
	ann.await("the notice of the incident", func() bool { return mail.has(workload) })
	var c change
	ann.asks("POST /v1/changes", `{"executor":"kubernetes","action":"rollout-restart","target":"`+workload+`"}`, http.StatusCreated, &c)
	if _, writes := cluster.Traffic(); c.State != "pending_approval" || writes != 0 {
		t.Errorf("the change is %+v, and %d writes reached the cluster", c, writes)
	}
	if code := s.Stop(30 * time.Second); code != 0 {
		t.Errorf("the process ends with %d", code)
	}
}

func file(t *testing.T, at string) string {
	t.Helper()
	b, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
