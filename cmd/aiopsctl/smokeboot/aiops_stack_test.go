// SPDX-License-Identifier: Apache-2.0

package smokeboot_test

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

// TestAiopsStackOnTheBinary: on the built binary and PostgreSQL, the bundle aiops-stack beside
// agent-base and aiops-base has every row ACTIVE, also with no gateway to reach. The verifier of service tokens asks auth, which the
// bindings of the signed manifest admit it to: a token that nobody signed is no caller, where
// one that cannot be checked would be answered 503.
func TestAiopsStackOnTheBinary(t *testing.T) {
	s := newLifecycleSite(t)
	s.bundles = "aiops-stack, agent-base, "
	p := s.boot("[default]", "{}", "{}", fmt.Sprintf("- {id: gateway-renderer, config: {dir: %q}}\n", t.TempDir()))
	rows := []string{"auth", "auth-endpoints", "auth-keys", "gateway-renderer", "fleet", "fleet-agentapi", "fleet-sweeper", "stack-provisioning", "fleet-composer", "identity-service-token"}
	if got, ok := p.Until(time.Minute, func(got harness.Snapshot) bool {
		for _, id := range rows {
			if got.RowState(id) != "ACTIVE" {
				return false
			}
		}
		return got.State.Ready
	}); !ok {
		t.Fatalf("the rows are not ACTIVE: %+v", got.State.Rows)
	}
	// The first tenant waits for the first signing key, and that uses none of its attempts.
	s.until("the saga of the tenant default", time.Minute, s.saga, `default create tenant/create creating 0 row "stack-provisioning": `+
		"tenantlifecycle: what the step rests on is not there yet: a token for the internal listener of the gateway: tokens: no signing key is published")
	public := regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`).FindStringSubmatch(p.Output())
	if public == nil {
		t.Fatal("the process has not opened its public listener")
	}
	b64 := base64.RawURLEncoding.EncodeToString
	token := b64([]byte(`{"alg":"ES256","typ":"aiops-service+jwt","kid":"k1"}`)) + "." + b64([]byte(`{}`)) + "." + b64([]byte("signature"))
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+public[1]+"/aiops.fleet.v1.FleetService/ListAgents", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a service token that nobody signed = %d %s, want 401", res.StatusCode, body)
	}
	s.stop(p)
}
