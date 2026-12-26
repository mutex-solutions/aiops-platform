// SPDX-License-Identifier: Apache-2.0

package auth_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/auth"
	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	kekfake "github.com/mutex-solutions/aiops-platform/sdk/def/kek/v0/fake"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

func TestConfigIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		raw map[string]any
		ok  bool
	}{
		"none":        {nil, true},
		"both":        {map[string]any{"issuer": "https://a.example.com", "adminIssuer": "https://b.example.com"}, true},
		"one for all": {map[string]any{"issuer": "x", "adminIssuer": "x"}, false},
		"no issuer":   {map[string]any{"issuer": ""}, false},
		"a sign":      {map[string]any{"issuer": "x#y"}, false},
	} {
		if _, err := auth.Plugin.Decode(tc.raw); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func (s *site) must(what string, err error) {
	s.Helper()
	if err != nil {
		s.Fatalf("%s: %v", what, err)
	}
}

func (s *site) publish(p tokens.Purpose) string {
	s.Helper()
	kid, err := s.v.Keys().Next(s.Context(), p)
	s.must("Next", err)
	s.must("Rendered", s.v.Keys().Rendered(s.Context(), kid))
	s.must("Publish", s.v.Keys().Publish(s.Context(), kid, tokens.MinMargin))
	s.advance(tokens.MinMargin)
	return kid
}

func (s *site) enrol(tenant string) (id, secret, bootstrap string) {
	s.Helper()
	_, bootstrap, err := s.v.CreateBootstrap(s.as(tenant), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 5})
	s.must("CreateBootstrap", err)
	g, err := s.v.CheckBootstrap(s.Context(), bootstrap, netip.Addr{})
	s.must("CheckBootstrap", err)
	id = tokens.NewClientID(tenant)
	secret, err = s.v.Issue(s.Context(), g, tokens.Agent{ID: id, Kind: tokens.Host})
	s.must("Issue", err)
	return id, secret, bootstrap
}

// held is each row of the query as one text, under the role of the row and the tenant.
func (s *site) held(tenant, query string) (out []string) {
	s.Helper()
	s.must(query, s.driver.InTx(s.as(tenant), func(tx sql.Tx) error {
		rows, err := s.driver.Pgx(tx).Query(s.Context(), query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	}))
	return out
}

func (s *site) actions(tenant string) (out []string, all string) {
	s.Helper()
	page, err := s.chain.Export(s.as(tenant), 0, audit.MaxPage)
	s.must("Export", err)
	for _, e := range page.Events {
		if e.Action != audit.Sealed {
			out = append(out, e.Action)
		}
		all += fmt.Sprintf("%+v\n", e.Record)
	}
	return out, all
}

// TestNoSecretIsStored: the tables, the chains and the events hold no secret and no token, in no
// form that gives one back, and the private half of a key is sealed. What was done is in the
// chain of the tenant, or of the platform where it is of the cell.
func TestNoSecretIsStored(t *testing.T) {
	s := newSite(t, "worker")
	s.publish(tokens.Edge)
	s.publish(tokens.Admins)
	id, secret, bootstrap := s.enrol("acme")
	next, err := s.v.Reissue(t.Context(), id, secret, 0)
	s.must("Reissue", err)
	token, err := s.v.Token(t.Context(), id, secret, []string{"fleet"})
	s.must("Token", err)
	sv, service, err := s.v.MintService(s.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}, Life: time.Hour})
	s.must("MintService", err)
	admin, err := s.v.MintAdmin(t.Context(), time.Minute)
	s.must("MintAdmin", err)
	s.must("RevokeService", s.v.RevokeService(s.as("acme"), sv.ID))
	s.must("Retire", s.v.Retire(s.as("acme"), id, 1, true))
	s.must("Revoke", s.v.Revoke(s.as("acme"), id))
	g, err := s.v.CheckBootstrap(t.Context(), bootstrap, netip.Addr{})
	s.must("CheckBootstrap", err)
	s.must("RevokeBootstrap", s.v.RevokeBootstrap(s.as("acme"), g.ID))

	var all strings.Builder
	for _, tenant := range []string{"acme", tenants.Platform} {
		for _, table := range []string{"bootstrap_token", "agent_client", "service_token", "jti_denylist", "signing_key"} {
			all.WriteString(strings.Join(s.held(tenant, "SELECT to_jsonb(x)::text FROM "+table+" x"), "\n"))
		}
		_, said := s.actions(tenant)
		all.WriteString(said)
	}
	for _, topic := range []string{tokens.DenylistTopic, tokens.ExpiringTopic, tokens.OverBudgetTopic} {
		all.WriteString(strings.Join(s.raised(topic), "\n"))
	}
	_, raw, _ := tokens.ParseBootstrap(bootstrap)
	for name, text := range map[string]string{"the first secret": secret, "the second secret": next, "the bootstrap token": raw, "the token": token, "the service token": service, "the admin token": admin} {
		for _, form := range []string{text, hex.EncodeToString([]byte(text)), text[strings.LastIndex(text, ".")+1:]} {
			if strings.Contains(all.String(), form) {
				t.Errorf("a store holds %s", name)
			}
		}
	}
	if !strings.Contains(all.String(), sv.ID) || !strings.Contains(all.String(), id) {
		t.Error("the stores that were read do not hold the ids either")
	}
	if got, _ := s.actions("acme"); !slices.Equal(got, []string{"bootstrap_token.created", "agent_client.issued", "agent_client.rotated", "service_token.created", "service_token.revoked", "agent_client.retired", "agent_client.revoked", "bootstrap_token.deleted"}) {
		t.Errorf("the chain of acme holds %q", got)
	}
	if got, _ := s.actions(tenants.Platform); !slices.Equal(got, []string{"signing_key.created", "signing_key.published", "signing_key.created", "signing_key.published", "admin_token.minted"}) {
		t.Errorf("the chain of the platform holds %q", got)
	}
}

// TestAUseIsWrittenOnceAMinute: a poll is no write each time (ADR-001, the consequences).
func TestAUseIsWrittenOnceAMinute(t *testing.T) {
	s := newSite(t, "worker")
	s.publish(tokens.Edge)
	id, secret, _ := s.enrol("acme")
	version := func() string { return s.held("acme", "SELECT xmin::text FROM agent_client")[0] }
	ask := func() string {
		_, err := s.v.Token(t.Context(), id, secret, []string{"fleet"})
		s.must("Token", err)
		return version()
	}
	issued, first := version(), ask()
	s.advance(30 * time.Second)
	second := ask()
	s.advance(31 * time.Second)
	third := ask()
	if issued == first || first != second || second == third {
		t.Errorf("the row was written at %s, %s, %s and %s; want the first use, none in its minute, and the next", issued, first, second, third)
	}
	if err := s.v.CheckClient(t.Context(), id, secret); err != nil || version() != third {
		t.Errorf("CheckClient = %v, and it is a use of the secret", err)
	}
}

// TestATokenIsCheckedWithoutTheDatabase: an agent registers while it is down, with the token that
// it has (04-c3-agent-fleet-gateway.md section 7), and gets no other one. A key that was dropped
// does not come back with the outage.
func TestATokenIsCheckedWithoutTheDatabase(t *testing.T) {
	s := newSite(t, "worker")
	kid := s.publish(tokens.Edge)
	id, secret, _ := s.enrol("acme")
	raw, err := s.v.Token(t.Context(), id, secret, []string{"fleet"})
	s.must("Token", err)
	_, service, err := s.v.MintService(s.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
	s.must("MintService", err)
	if _, err := s.v.Verify(t.Context(), raw, tokens.Audience); err != nil {
		t.Fatal(err)
	}
	s.broken.Store(true)
	for range 2 {
		if c, err := s.v.Verify(t.Context(), raw, tokens.Audience); err != nil || c.Subject != id {
			t.Errorf("Verify during the outage = %+v, %v", c, err)
		}
		s.clock.Advance(time.Minute) // the keys in memory are old
	}
	if _, err := s.v.Token(t.Context(), id, secret, []string{"fleet"}); !errors.Is(err, errBroken) {
		t.Errorf("Token during the outage = %v", err)
	}
	if _, err := s.v.Verify(t.Context(), service, tokens.Audience); !errors.Is(err, errBroken) || errors.Is(err, tokens.ErrRefused) {
		t.Errorf("Verify of a service token during the outage = %v, which nobody can say", err)
	}
	s.broken.Store(false)
	s.must("Drop", s.v.Keys().Drop(t.Context(), kid))
	s.broken.Store(true)
	if _, err := s.v.Verify(t.Context(), raw, tokens.Audience); err == nil {
		t.Error("a token of a dropped key is good during an outage")
	}
}

// TestATokenIsCheckedWithASilentDatabase: a database that says nothing holds up the check of an agent's
// token for a moment, and not for as long as the agent waits, however many ask at once.
func TestATokenIsCheckedWithASilentDatabase(t *testing.T) {
	s := newSite(t, "worker")
	s.publish(tokens.Edge)
	id, secret, _ := s.enrol("acme")
	raw, err := s.v.Token(t.Context(), id, secret, []string{"fleet"})
	s.must("Token", err)
	s.silent.Store(true)
	defer s.silent.Store(false)
	for round := range 3 {
		s.clock.Advance(20 * time.Second) // the keys in memory are old
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		begun := time.Now()
		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				if c, err := s.v.Verify(ctx, raw, tokens.Audience); err != nil || c.Subject != id {
					t.Errorf("round %d: Verify = %+v, %v", round, c, err)
				}
			})
		}
		all.Wait()
		if took := time.Since(begun); took > 2*time.Second { // what fleet then waits for the database
			t.Errorf("round %d: eight checks took %s", round, took)
		}
		begun = time.Now()
		if _, err := s.v.Verify(ctx, raw, tokens.Audience); err != nil || time.Since(begun) > 500*time.Millisecond {
			t.Errorf("round %d: the check behind a failed read = %v after %s", round, err, time.Since(begun))
		}
		cancel()
	}
}

// TestTwoProcesses: two workers on one database make one next key, raise one event for a token
// that ends, and each signs with the keys of the other. What one of them ends, the other takes
// no more once its keys are read again.
func TestTwoProcesses(t *testing.T) {
	db := sqlfake.For(t, auth.Plugin)
	_, keks := kekfake.New()
	one, two := newSiteOn(t, "worker", db, keks), newSiteOn(t, "worker", db, keks)
	views := []tokens.Tokens{one.v, two.v}
	both := func(d time.Duration) { one.clock.Advance(d); two.clock.Advance(d); one.rest(); two.rest() }
	kids, errs := make([]string, 8), make([]error, 8)
	var wg sync.WaitGroup
	for i := range kids {
		wg.Go(func() { kids[i], errs[i] = views[i%2].Keys().Next(t.Context(), tokens.Edge) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || len(slices.Compact(slices.Sorted(slices.Values(kids)))) != 1 {
		t.Fatalf("eight calls of Next at once made %q, %v; want one key", kids, err)
	}
	one.must("Rendered", one.v.Keys().Rendered(t.Context(), kids[0]))
	one.must("Publish", two.v.Keys().Publish(t.Context(), kids[0], tokens.MinMargin))
	both(tokens.MinMargin + 2*time.Second) // the clocks of the two began in another second at most
	id, secret, _ := one.enrol("acme")
	raw, err := two.v.Token(t.Context(), id, secret, []string{"fleet"})
	two.must("Token of the other process", err)
	if _, err := one.v.Verify(t.Context(), raw, tokens.Audience); err != nil {
		t.Errorf("Verify in the other process = %v", err)
	}
	_, _, err = one.v.MintService(one.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}, Life: 31 * 24 * time.Hour})
	one.must("MintService", err)
	both(48 * time.Hour)
	if a, b := one.outbox(tokens.ExpiringTopic), two.outbox(tokens.ExpiringTopic); a+b != 1 {
		t.Errorf("two workers raised %d and %d events, want one", a, b)
	}
	raw, err = two.v.Token(t.Context(), id, secret, []string{"fleet"})
	two.must("Token", err)
	one.must("Drop", one.v.Keys().Drop(t.Context(), kids[0]))
	both(11 * time.Second)
	if _, err := two.v.Verify(t.Context(), raw, tokens.Audience); !errors.Is(err, tokens.ErrRefused) {
		t.Errorf("Verify in the other process after a drop = %v", err)
	}
}

func (s *site) outbox(topic string) int { s.Helper(); return len(s.raised(topic)) }

// TestADeniedTokenOutlivesItsTenant: the purge of a tenant takes its rows, and a token of 365
// days does not come back with them. What has ended is deleted.
func TestADeniedTokenOutlivesItsTenant(t *testing.T) {
	s := newSite(t, "worker")
	s.publish(tokens.Edge)
	mint := func(life time.Duration) (tokens.Service, string) {
		sv, raw, err := s.v.MintService(s.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}, Life: life})
		s.must("MintService", err)
		return sv, raw
	}
	denied, raw := mint(0)
	_, other := mint(0)
	short, _ := mint(time.Hour)
	s.enrol("acme")
	s.must("RevokeService", s.v.RevokeService(s.as("acme"), denied.ID))
	s.must("RevokeService", s.v.RevokeService(s.as("acme"), short.ID))
	s.advance(2 * time.Hour)
	counts := func() string {
		return strings.Join(slices.Concat(s.held("acme", "SELECT count(*)::text FROM bootstrap_token"), s.held("acme", "SELECT count(*)::text FROM service_token"), s.held(tenants.Platform, "SELECT count(*)::text FROM jti_denylist")), " ")
	}
	if got := counts(); got != "0 2 1" {
		t.Errorf("behind the end of a bootstrap token and of a service token the tables hold %s rows", got)
	}
	s.must("the purge", s.driver.InTx(s.as("acme"), func(tx sql.Tx) error {
		_, err := s.driver.Pgx(tx).Exec(t.Context(), "DELETE FROM service_token")
		return err
	}))
	if got, err := s.v.Denylist(t.Context()); err != nil || !slices.Equal(got, []string{denied.ID}) {
		t.Errorf("Denylist after the purge = %q, %v", got, err)
	}
	for _, r := range []string{raw, other} {
		if _, err := s.v.Verify(t.Context(), r, tokens.Audience); !errors.Is(err, tokens.ErrRevoked) {
			t.Errorf("Verify of a token of a purged tenant = %v", err)
		}
	}
}

// TestNoRowOfATenantIsSeenByAnother: the hashes stand under row-level security, and no table but
// that of the signing keys is without it.
func TestNoRowOfATenantIsSeenByAnother(t *testing.T) {
	s := newSite(t, "worker")
	s.enrol("acme")
	s.enrol("globex")
	for _, table := range []string{"bootstrap_token", "agent_client"} {
		for _, tenant := range []string{"acme", "globex"} {
			if got := s.held(tenant, "SELECT tenant_id FROM "+table); !slices.Equal(got, []string{tenant}) {
				t.Errorf("%s sees the rows of %q in %s", tenant, got, table)
			}
		}
	}
	got := s.held("acme", "SELECT relname::text FROM pg_class WHERE relnamespace = current_schema()::regnamespace AND relkind = 'r' AND NOT relrowsecurity AND relname NOT LIKE '\\_%'")
	if !slices.Equal(got, []string{"signing_key"}) {
		t.Errorf("the tables with no row-level security are %q", got)
	}
}

// TestAnEndedCallLeavesNothing: a context that is done writes no secret and counts no use.
func TestAnEndedCallLeavesNothing(t *testing.T) {
	s := newSite(t, "worker")
	b, _, err := s.v.CreateBootstrap(s.as("acme"), tokens.BootstrapSpec{TTL: time.Hour, MaxUses: 1})
	s.must("CreateBootstrap", err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	id := tokens.NewClientID("acme")
	if _, err := s.v.Issue(ctx, tokens.Grant{Tenant: "acme", ID: b.ID}, tokens.Agent{ID: id, Kind: tokens.Host}); err == nil {
		t.Error("Issue on an ended context gave a secret")
	}
	if got := s.held("acme", "SELECT uses::text FROM bootstrap_token UNION ALL SELECT client_id FROM agent_client"); !slices.Equal(got, []string{"0"}) {
		t.Errorf("an ended call left %q", got)
	}
}

// TestARevocationEndsALineThatOpensMeanwhile: a call that waits for the lines of an agent sees
// one that another transaction opened before it let go.
func TestARevocationEndsALineThatOpensMeanwhile(t *testing.T) {
	s := newSite(t, "worker")
	id, _, _ := s.enrol("acme")
	revoked := make(chan error, 1)
	s.must("the other enrolment", s.driver.InTx(s.as("acme"), func(tx sql.Tx) error {
		q := s.driver.Pgx(tx)
		if _, err := q.Exec(t.Context(), "SELECT FROM agent_client WHERE client_id = $1 FOR UPDATE", id); err != nil {
			return err
		}
		go func() { revoked <- s.v.Revoke(s.as("acme"), id) }()
		for end, waits := time.Now().Add(10*time.Second), false; !waits; time.Sleep(5 * time.Millisecond) {
			if err := q.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND transactionid = pg_current_xact_id()::xid)").Scan(&waits); err != nil {
				return err
			}
			if time.Now().After(end) {
				return errors.New("the revocation does not wait for the lines of the agent")
			}
		}
		_, err := q.Exec(t.Context(), `INSERT INTO agent_client (tenant_id, client_id, line, beside, status, kind, pods, secret_hash, issued_at, updated_at)
			SELECT tenant_id, client_id, 2, true, status, kind, pods, sha256('second'), issued_at, updated_at FROM agent_client WHERE client_id = $1`, id)
		return err
	}))
	s.must("Revoke", <-revoked)
	if got := s.held("acme", "SELECT line || ' ' || status FROM agent_client ORDER BY 1"); !slices.Equal(got, []string{"1 revoked", "2 revoked"}) {
		t.Errorf("after the revocation the lines are %q", got)
	}
}

// TestAFullDenylistSaysSo: the gateway takes a bounded denylist in one file with its keys. A revocation
// past the bound is refused, and says what is left, in place of an answer that no gateway follows: the
// file would not render any more, and no later key would reach the gateway either.
func TestAFullDenylistSaysSo(t *testing.T) {
	s := newSite(t, "worker")
	s.publish(tokens.Edge)
	mint := func() string {
		sv, _, err := s.v.MintService(s.as("acme"), tokens.ServiceSpec{Name: "ci", Scopes: []string{"logs:read"}})
		s.must("MintService", err)
		return sv.ID
	}
	last, over := mint(), mint()
	s.must("the tokens of before", s.driver.InTx(s.as(tenants.Platform), func(tx sql.Tx) error {
		_, err := s.driver.Pgx(tx).Exec(t.Context(), "INSERT INTO jti_denylist SELECT 'platform', 'old-' || n, now() + interval '100 days' FROM generate_series(1, $1) n", tokens.MaxDenied-1)
		return err
	}))
	s.must("the last one that fits", s.v.RevokeService(s.as("acme"), last))
	s.must("the same again", s.v.RevokeService(s.as("acme"), last))
	if err := s.v.RevokeService(s.as("acme"), over); !errors.Is(err, tokens.ErrDenylistFull) {
		t.Errorf("a revocation past the bound = %v", err)
	}
	if got, err := s.v.Denylist(t.Context()); err != nil || len(got) != tokens.MaxDenied || slices.Contains(got, over) {
		t.Errorf("the denylist has %d tokens, %v", len(got), err)
	}
	if held := s.held("acme", "SELECT status FROM service_token WHERE jti = '"+over+"'"); !slices.Equal(held, []string{"active"}) {
		t.Errorf("the token that was not revoked is %q", held)
	}
}
