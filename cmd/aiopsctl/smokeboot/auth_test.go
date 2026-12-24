// SPDX-License-Identifier: Apache-2.0

package smokeboot

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	keklocalfile "github.com/mutex-solutions/aiops-platform/plugins/kek-local-file"
	tenantdirectory "github.com/mutex-solutions/aiops-platform/plugins/tenant-directory"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	lifecyclefake "github.com/mutex-solutions/aiops-platform/sdk/def/tenantlifecycle/v0/fake"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// authSite is auth beside the real rows of sql, platformSql, kek, tenants, events, audit,
// tenantMint and durable, which makes its schema, on a clock that the test moves.
type authSite struct {
	*testing.T
	*oneTx
	clock *clockfake.Clock
	v     tokens.Tokens
}

func newAuthSite(t *testing.T, role string) *authSite {
	t.Helper()
	needDSN(t)
	clocks, clockPlugin := clockfake.NewAt(time.Now().UTC().Truncate(time.Second))
	keks, decode := keklocalfile.Plugin, keklocalfile.Plugin.Decode
	keks.Decode = func(any) (any, error) { return decode(map[string]any{"key": "the-32-bytes-of-a-key-for-a-test"}) }
	s := &authSite{T: t, clock: clocks, oneTx: newOneTxWith(t, []string{never}, []string{"4"}, clockPlugin, tenantdirectory.Plugin, keks, auth.Plugin)}
	if role != "worker" { // the role of a process is there before its rows
		last := len(s.providers) - 1
		s.unload(s.providers[last])
		s.launcher.Flags = map[string]string{"role": role}
		s.providers[last] = s.mount(auth.Plugin, nil, moduleOf(t, auth.Plugin))
	}
	life, p := lifecyclefake.New()
	kerneltest.Mount(s.root, p, kernel.Define(kernel.Plugin{ID: "aiops-test/tokens", Inject: []kernel.Dep{kernel.Need(tokens.Key)},
		Apply: func(c *kernel.Context, _ any) error { s.v = tokens.Key.Of(c); return nil }}))
	for _, id := range []string{"acme", "globex"} {
		if err := life.Make(s.as(id)); err != nil {
			t.Fatalf("make %s: %v", id, err)
		}
	}
	return s
}

func (s *authSite) as(tenant string) context.Context { return tenantsfake.As(s.T.Context(), tenant) }

func (s *authSite) exec(statement string, args ...any) {
	s.T.Helper()
	if _, err := s.admin.Exec(context.Background(), statement, args...); err != nil {
		s.T.Fatal(err)
	}
}

// advance moves the clock, and waits until the row has seen to what ends where an hour went by.
func (s *authSite) advance(d time.Duration) {
	s.T.Helper()
	s.clock.Advance(d)
	if d < time.Hour {
		return
	}
	for tries := 0; ; tries++ {
		if s.count(fmt.Sprintf("auth.service_token WHERE status = 'active' AND NOT warned AND expires_at <= '%s'", s.clock.Now().Add(tokens.Warn).Format(time.RFC3339))) == 0 {
			return
		}
		if tries > 2000 {
			s.T.Fatal("the row does not see to what ends")
		}
		if tries%200 == 199 { // it had not begun to wait for the hour
			s.clock.Advance(time.Hour)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *authSite) raised(topic string) []string {
	s.T.Helper()
	rows, err := s.admin.Query(s.T.Context(), `SELECT CASE tenant_id WHEN 'platform' THEN '' ELSE tenant_id END || ' ' || convert_from(payload, 'UTF8')
		FROM events_outbox.outbox WHERE topic = $1 ORDER BY tenant_id, seq`, topic)
	if err != nil {
		s.T.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		s.T.Fatal(err)
	}
	return out
}

// TestAuthOnDSN is the suite of tokens on the row. Its tables are read and written under the
// roles that durable made, the signing keys through platformSql and under the real kek.
func TestAuthOnDSN(t *testing.T) {
	if inOwnProcess(t) {
		return
	}
	conformance.Run(t, func(t *testing.T, role string) *conformance.Site {
		s := newAuthSite(t, role)
		return &conformance.Site{Root: s.root, Provider: s.providers[len(s.providers)-1], Advance: s.advance, Raised: s.raised, Suspend: func(tenant string) {
			s.exec("UPDATE tenant_directory.tenant SET status = 'suspended' WHERE tenant_id = $1", tenant)
			s.exec("UPDATE tenant_directory.tenant_index SET status = 'suspended' WHERE id = $1", tenant)
		}}
	})
}

// TestASecretItsUseAndItsRecordCommitTogether: where the audit chain refuses the record of an
// enrolment, no secret is stored and no use is counted, and so for a denied token and its event.
func TestASecretItsUseAndItsRecordCommitTogether(t *testing.T) {
	s := newAuthSite(t, "worker")
	keys := s.v.Keys()
	kid, err := keys.Next(t.Context(), tokens.Edge)
	if err = errors.Join(err, keys.Rendered(t.Context(), kid), keys.Publish(t.Context(), kid, tokens.MinMargin)); err != nil {
		t.Fatal(err)
	}
	s.advance(tokens.MinMargin)
	b, raw, err := s.v.CreateBootstrap(s.as("acme"), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(table, column, value string) (back func()) {
		s.exec(fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT refused CHECK (%s <> '%s') NOT VALID", table, column, value))
		return func() { s.exec("ALTER TABLE " + table + " DROP CONSTRAINT refused") }
	}
	refused := func(what string, err error) {
		t.Helper()
		if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "23514" { // check_violation
			t.Errorf("%s with a refused write = %v", what, err)
		}
	}
	agent := tokens.Agent{ID: tokens.NewClientID("acme"), Kind: tokens.Host}
	back := refuse("audit_chain.audit_event", "action", "agent_client.issued")
	_, err = s.v.Issue(t.Context(), tokens.Grant{Tenant: "acme", ID: b.ID}, agent)
	refused("Issue", err)
	back()
	if n, used := s.count("auth.agent_client"), s.count("auth.bootstrap_token WHERE uses > 0"); n != 0 || used != 0 {
		t.Errorf("a refused enrolment left %d secrets and %d uses", n, used)
	}
	g, err := s.v.CheckBootstrap(t.Context(), raw, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.v.Issue(t.Context(), g, agent); err != nil {
		t.Errorf("the rerun = %v", err)
	}

	sv, service, err := s.v.MintService(s.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	if err != nil {
		t.Fatal(err)
	}
	back = refuse("events_outbox.outbox", "topic", tokens.DenylistTopic)
	refused("RevokeService", s.v.RevokeService(s.as("acme"), sv.ID))
	back()
	if n := s.count("auth.jti_denylist"); n != 0 {
		t.Errorf("a denied token with no event is %d rows, and the gateway would never hear of it", n)
	}
	back = refuse("audit_chain.audit_event", "action", "service_token.revoked") // the call ends behind the denylist
	refused("RevokeService", s.v.RevokeService(s.as("acme"), sv.ID))
	if denied, err := s.v.Denylist(t.Context()); err != nil || !slices.Contains(denied, sv.ID) {
		t.Errorf("Denylist = %q, %v", denied, err)
	}
	if c, err := s.v.Verify(t.Context(), service, tokens.Audience); !errors.Is(err, tokens.ErrRevoked) {
		t.Errorf("Verify of a token on the denylist whose revocation was cut off = %+v, %v", c, err)
	}
	back()
	if err := s.v.RevokeService(s.as("acme"), sv.ID); err != nil || s.count("auth.jti_denylist WHERE tenant_id = 'platform'") != 1 || len(s.raised(tokens.DenylistTopic)) != 1 {
		t.Errorf("RevokeService again = %v", err)
	}
}
