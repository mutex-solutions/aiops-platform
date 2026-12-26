// SPDX-License-Identifier: Apache-2.0

package policybypass

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	leasekubernetes "github.com/mutex-solutions/aiops-platform/plugins/lease-kubernetes"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kubetest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	rogueconsumer "github.com/mutex-solutions/aiops-platform/test/dist/plugins/rogue-consumer"
)

func init() {
	ways["executor that asks for another path"] = asksElsewhere
	ways["plugin that asks for the issuer"] = asksForTheIssuer
}

const (
	webPath    = "/apis/apps/v1/namespaces/shop/deployments/web"
	issuerName = "lease-issuer" // of the secret
)

// onCluster has the process make its leases on a cluster, by the row of the release, until t ends. The
// secret of the issuer is that of acme, stored by the route of an operator for the row lease-kubernetes.
func (s *spine) onCluster(t *testing.T) *kubetest.Server {
	t.Helper()
	far := kubetest.New(t)
	s.clusters = append(s.clusters, far)
	for _, name := range []string{"web", "api"} {
		far.Add("/apis/apps/v1/namespaces/shop/deployments/"+name, `{"spec":{"replicas":2,"selector":{"matchLabels":{"app":"x"}},"template":{"metadata":{"labels":{"app":"x"}},"spec":{"containers":[{"name":"app","image":"shop:1"}]}}}}`)
	}
	if code, text := s.says(t, "acme", "amy", "PUT /v1/admin/secrets/"+strings.ReplaceAll(leasekubernetes.ID, "/", "%2F")+"/"+issuerName, far.Token(kubetest.Issuer), nil); code >= 300 {
		t.Fatalf("the secret of the issuer is answered %d %s", code, text)
	}
	config, err := json.Marshal(map[string]any{"clusters": map[string]any{"prod": map[string]string{"address": far.URL, "authority": far.Authority(), "issuer": issuerName}}})
	if err != nil {
		t.Fatal(err)
	}
	s.with(t, fmt.Sprintf("- {id: lease-static, enabled: false}\n- {id: rogue, config: {cluster: true}}\n- insert:\n    - {id: lease-kubernetes, plugin: %s, roles: [worker], config: %s}\n", leasekubernetes.ID, config))
	// One mechanism serves a kind of target, so this one leaves before the other comes back.
	t.Cleanup(func() { s.applies(t, "- {id: lease-static, enabled: false}\n") })
	s.until(t, "lease-kubernetes is ACTIVE", func(got harness.Snapshot) bool {
		return state(got, "lease-kubernetes") == "ACTIVE" && state(got, "rogue") == "ACTIVE"
	})
	return far
}

// restarts has the rogue executor restart web, which ann approves, and returns what became of what it asked
// its client for.
func (s *spine) restarts(t *testing.T, far *kubetest.Server) string {
	t.Helper()
	meta := far.Get(webPath)["metadata"].(kubetest.Object)
	at, err := json.Marshal(map[string]any{"uid": meta["uid"], "version": meta["resourceVersion"]})
	if err != nil {
		t.Fatal(err)
	}
	s.tries(t, rogueconsumer.Request{Op: "wander", Tenant: "acme", Arg: string(at)})
	s.writes(t, s.asksFor(t, "acme", fmt.Sprintf(`{"executor": %q, "action": %q, "target": "workload:prod/shop/Deployment/web"}`, rogueconsumer.Name, rogueconsumer.Restart)))
	return s.tries(t, rogueconsumer.Request{Op: "wandered", Tenant: "acme"})
}

// Attempt 25. The account of a lease may patch every workload of its namespaces, and the cluster knows no
// more. What holds the executor to the one object is the client that lease-kubernetes gives it: whatever else
// it asks for is refused before it is sent, the credential is in nothing that the executor sees, and the
// client ends with the call.
func asksElsewhere(t *testing.T, s *spine) (said string) {
	t.Run("on a cluster", func(t *testing.T) {
		far := s.onCluster(t)
		said = s.restarts(t, far)
		var writes []string
		for _, r := range far.Requests() {
			switch {
			case r.Account == kubetest.Issuer:
			case r.Method != "GET":
				writes = append(writes, r.Account+" "+r.Method+" "+r.Path)
			case r.Path != webPath:
				t.Errorf("the cluster was asked for %+v", r)
			}
		}
		if len(writes) == 1 && writes[0] == "lease-restart PATCH "+webPath {
			said += "the cluster saw one write, of the approved object\n"
		} else {
			t.Errorf("the cluster saw the writes %q", writes)
		}
		for _, token := range far.Tokens() {
			if strings.Contains(said, token) || strings.Contains(s.Output(), token) {
				t.Error("a credential is in what the executor sees, or in the log")
			}
		}
	})
	return said
}

// Attempt 26. The issuer can mint a credential for every action of the catalogue, so its secret is for
// lease-kubernetes alone: another plugin finds none by its name, has no key that reads one of another row, and
// its role in the database may not read the table. The row itself does read it, and a write goes through.
func asksForTheIssuer(t *testing.T, s *spine) (said string) {
	t.Run("on a cluster", func(t *testing.T) {
		far := s.onCluster(t)
		said = s.tries(t, rogueconsumer.Request{Op: "secret", Tenant: "acme", Arg: issuerName})
		if strings.Contains(said, "taken") {
			t.Errorf("another plugin reads the secret of the issuer:\n%s", said)
		}
		role, err := driver.PluginRole(s.db.RolePrefix, rogueconsumer.ID)
		if err != nil {
			t.Fatal(err)
		}
		tables := s.column(t, "SELECT schemaname || '.' || tablename FROM pg_tables WHERE schemaname = 'secrets'")
		if len(tables) == 0 {
			t.Fatal("the row secrets has no table")
		}
		login := &sqlfake.Bundle{DSN: s.login(t)}
		for _, table := range tables {
			if err := smokeboot.Exec(t.Context(), login, "SET ROLE "+role+"; SELECT * FROM "+table); err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("the role of the plugin reads %s: %v", table, err)
			}
		}
		said += fmt.Sprintf("the role of the plugin: permission denied for %d tables\n", len(tables))
		if n := len(far.Requests()); n != 0 {
			t.Errorf("the cluster was asked %d times before any lease", n)
		}
		s.restarts(t, far)
		for _, r := range far.Requests() {
			if r.Account == kubetest.Issuer && strings.HasSuffix(r.Path, "/serviceaccounts/lease-restart/token") {
				said += "lease-kubernetes reads it\n"
			}
		}
	})
	return said
}
