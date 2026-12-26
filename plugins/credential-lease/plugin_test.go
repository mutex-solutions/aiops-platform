// SPDX-License-Identifier: Apache-2.0

package credentiallease_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	credentiallease "github.com/mutex-solutions/aiops-platform/plugins/credential-lease"
	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	identitiesfake "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	treesfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenanttrees/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

func TestConfigIsChecked(t *testing.T) {
	for name, guard := range map[string]map[string]any{"no deadline": {"deadline": "0s"}, "no calls": {"inFlight": int64(0)}, "no failures": {"breakAfter": int64(0)}, "no rest": {"rest": "0s"}} {
		if _, err := credentiallease.Plugin.Decode(map[string]any{"guard": guard}); err == nil || !strings.Contains(err.Error(), "guard") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := credentiallease.Plugin.Decode(nil); err != nil {
		t.Errorf("the defaults: %v", err)
	}
}

func plan(t *testing.T) changes.Plan {
	t.Helper()
	target, err := entity.Parse("workload:prod/shop/Deployment/web")
	if err != nil {
		t.Fatal(err)
	}
	return changes.Plan{Executor: "world", Action: "scale", Target: target, Params: json.RawMessage(`{"replicas":3}`), Tier: 1, Rollback: changes.Noop}
}

// token returns the id of a new change of the tenant and the token of its call.
func (s *site) token(tenant string) (string, changes.ChangeToken) {
	s.Helper()
	c, err := s.ledger.Propose(s.as(tenant), identitiesfake.Caller(tenant, "alice", true), plan(s.T))
	if err == nil {
		err = s.changes.Approve(tenant, c.ID)
	}
	if err != nil {
		s.Fatal(err)
	}
	t, err := s.ledger.Dispatch(s.as(tenant), c.ID, plan(s.T))
	if err != nil {
		s.Fatal(err)
	}
	return c.ID, t
}

// serves mounts m as the mechanism for workloads.
func (s *site) serves(m credentials.Mechanism) {
	s.Helper()
	if err := s.root.Plugin(kernel.Define(kernel.Plugin{ID: "test/mechanism", Inject: []kernel.Dep{kernel.Need(credentials.MechanismKey)},
		Apply: func(c *kernel.Context, _ any) error {
			return credentials.MechanismKey.Of(c).Register(c, "workload", m)
		}}), nil).Await(s.Context()); err != nil {
		s.Fatal(err)
	}
}

const prefix = "secret-of-the-test-"

// issuer is a mechanism that makes a credential for a change, and its far end.
type issuer struct {
	mu   sync.Mutex
	live map[string]string // the credential, by change
}

func (i *issuer) Write(_ context.Context, c changes.Claims) (credentials.Lease, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.live[c.ChangeID] = prefix + rand.Text()
	return credentials.Bare([]byte(i.live[c.ChangeID]), time.Now().Add(time.Hour)), nil
}

func (i *issuer) End(_ context.Context, c changes.Claims) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.live, c.ChangeID)
	return nil
}

func (i *issuer) holds(l credentials.Lease) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Contains(slices.Collect(maps.Values(i.live)), string(l.Value()))
}

func (s *site) actions(tenant string) (out []string) {
	s.Helper()
	for _, r := range s.records(tenant) {
		out = append(out, r.Action+" "+r.Object+" "+r.Detail["action"]+" "+r.Detail["call"])
	}
	return out
}

// A lease ends with its call. What is left of it is two records, which name the change and hold no
// credential, no token and no target, and once the token has ended not even a row.
func TestALeaseLeavesNoCredentialBehind(t *testing.T) {
	s := newSite(t)
	issuer := &issuer{live: map[string]string{}}
	s.serves(issuer)
	id, token := s.token("acme")
	claims, err := s.ledger.Check(s.as("acme"), token)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.leases.Write(s.as("acme"), token)
	if err != nil || !issuer.holds(l) || !l.Expires.Equal(claims.Expires) {
		t.Fatalf("Write = %v, %v, with the end %s; want one that holds until %s", l, err, l.Expires, claims.Expires)
	}
	if err := s.leases.End(s.as("acme"), token); err != nil || issuer.holds(l) {
		t.Fatalf("after End = %v the credential holds", err)
	}
	if got, want := s.actions("acme"), []string{"credential.requested " + id + " scale apply", "credential.ended " + id + " scale apply"}; !slices.Equal(got, want) {
		t.Errorf("the chain holds %q, want %q", got, want)
	}
	if len(s.records("globex")) != 0 || s.rows("globex") != "" {
		t.Error("another tenant sees something of the lease")
	}
	said := s.said() + fmt.Sprint(err, l)
	for what, x := range map[string]string{"a credential": prefix, "a token": string(token)} {
		if strings.Contains(said, x) {
			t.Errorf("what the row wrote holds %s:\n%s", what, said)
		}
	}
	if raw, _ := json.Marshal(s.records("acme")); strings.Contains(string(raw), "prod/shop") {
		t.Errorf("a record names the target: %s", raw)
	}
	s.clock.skip(10 * time.Minute)
	s.runDue()
	if rows := s.rows("acme"); rows != "" || len(s.actions("acme")) != 2 {
		t.Errorf("after the end of the token the table holds %q and the chain %q", rows, s.actions("acme"))
	}
}

// A process that begins again gives no second lease for a token that had one, and ends the one that
// was cut as soon as the token has ended, whatever the ledger says of the call by then.
func TestALeaseOutlivesTheProcessInTheTableAlone(t *testing.T) {
	s := newSite(t)
	issuer := &issuer{live: map[string]string{}}
	s.serves(issuer)
	_, token := s.token("acme")
	l, err := s.leases.Write(s.as("acme"), token)
	if err != nil {
		t.Fatal(err)
	}
	s.boot()
	if again, err := s.leases.Write(s.as("acme"), token); !errors.Is(err, credentials.ErrLeased) || again.Valid(time.Now()) {
		t.Errorf("Write after a restart = %v, %v; want credentials.ErrLeased", again, err)
	}
	s.clock.skip(4 * time.Minute)
	s.runDue()
	if !issuer.holds(l) {
		t.Error("the sweep ends the lease of a call that may still run")
	}
	s.clock.skip(2 * time.Minute)
	s.runDue()
	if issuer.holds(l) {
		t.Error("a minute after the end of its token the credential still holds")
	}
}

func TestTheSweepSnoozesOnNoTree(t *testing.T) {
	s := newSite(t)
	trees, tp := treesfake.New()
	kerneltest.Mount(s.root, tp)
	issuer := &issuer{live: map[string]string{}}
	s.serves(issuer)
	_, token := s.token("acme")
	l, err := s.leases.Write(s.as("acme"), token)
	if err != nil {
		t.Fatal(err)
	}
	trees.Set("acme", false)
	s.clock.skip(10 * time.Minute)
	s.runDue()
	held := s.jobs.Held()
	if len(held) != 1 || held[0].Job.Kind != "sweep" {
		t.Fatal("want one sweep job")
	}
	if j := held[0]; j.State != jobsfake.Waiting || j.Attempts != 0 {
		t.Fatalf("the sweep is %s with %d attempts, want waiting with none", j.State, j.Attempts)
	}
	if !issuer.holds(l) {
		t.Fatal("the sweep ended the lease while the tree was away")
	}
	trees.Set("acme", true)
	s.clock.skip(6 * time.Second)
	s.runDue()
	if issuer.holds(l) || s.rows("acme") != "" {
		t.Error("with the tree back the sweep left the credential or its row behind")
	}
}

// flaky is a mechanism of the test whose End fails until well is set.
type flaky struct{ ends, fails int }

func (*flaky) Write(context.Context, changes.Claims) (credentials.Lease, error) {
	return credentials.Bare([]byte("x"), time.Now().Add(time.Minute)), nil
}

func (f *flaky) End(context.Context, changes.Claims) error {
	if f.ends++; f.ends <= f.fails {
		return errors.New("the far end is away")
	}
	return nil
}

// slow is a mechanism of the test whose first End waits for the end of its context.
type slow struct{ flaky }

func (f *slow) End(ctx context.Context, c changes.Claims) error {
	if f.ends == 0 {
		f.ends++
		<-ctx.Done()
		return ctx.Err()
	}
	return f.flaky.End(ctx, c)
}

// An End that the caller cuts, whose time is shorter than that of a mechanism, is made again as soon.
func TestAnEndThatItsCallerCutIsMadeAgainSoon(t *testing.T) {
	s := newSite(t)
	f := &slow{}
	s.serves(f)
	_, token := s.token("acme")
	if _, err := s.leases.Write(s.as("acme"), token); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(s.as("acme"), 200*time.Millisecond)
	defer cancel()
	if err := s.leases.End(short, token); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("End through a mechanism that hangs = %v", err)
	}
	s.clock.skip(6 * time.Second)
	s.runDue()
	if f.ends != 2 {
		t.Errorf("six seconds after an End that was cut the mechanism was asked %d times", f.ends)
	}
}

// An End that failed is made again within seconds, and not at the end of the token.
func TestAnEndThatFailedIsMadeAgainSoon(t *testing.T) {
	s := newSite(t)
	f := &flaky{fails: 1}
	s.serves(f)
	_, token := s.token("acme")
	if _, err := s.leases.Write(s.as("acme"), token); err != nil {
		t.Fatal(err)
	}
	if err := s.leases.End(s.as("acme"), token); err == nil {
		t.Fatal("End through a mechanism that fails gives no error")
	}
	s.clock.skip(6 * time.Second)
	s.runDue()
	if f.ends != 2 {
		t.Errorf("six seconds after an End that failed the mechanism was asked %d times", f.ends)
	}
	s.clock.skip(10 * time.Minute)
	s.runDue()
	if f.ends != 2 || s.rows("acme") != "" {
		t.Errorf("at the end of the token the mechanism was asked %d times, and the table holds %q", f.ends, s.rows("acme"))
	}
}

// A directory that cannot say whether the row of the mechanism is enabled says nothing of the kind of
// the target, for which there is a mechanism.
func TestADirectoryThatCannotReadIsNoMissingMechanism(t *testing.T) {
	s := newSite(t)
	s.serves(&issuer{live: map[string]string{}})
	_, token := s.token("acme")
	s.tenants.Break()
	if l, err := s.leases.Write(s.as("acme"), token); err == nil || errors.Is(err, credentials.ErrNoMechanism) || l.Valid(time.Now()) {
		t.Errorf("Write = %v, %v; want the error of the directory", l, err)
	}
}
