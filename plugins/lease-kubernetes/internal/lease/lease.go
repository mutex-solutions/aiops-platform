// SPDX-License-Identifier: Apache-2.0

// Package lease is the mechanism behind plugins/lease-kubernetes. This file holds the row and the life
// of a lease, form.go the one write that a lease lets through, and api.go the requests.
package lease

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Config is the row config.
type Config struct {
	// Clusters are the clusters that the row makes leases for, by the name that the reference of a
	// target has.
	Clusters map[string]Cluster `json:"clusters" title:"Clusters" description:"Clusters that can issue leases, keyed by the cluster name used in target references."`
}

// Cluster is one cluster, with its lease issuer: the token of an account that may ask for tokens of
// the accounts of the catalogue, and create and delete Secrets beside them (ADR-019 decision 5).
type Cluster struct {
	// Address is the https URL of the API server. With an account it may be left out: then it is the
	// cluster that the kernel runs in.
	Address string `json:"address" title:"API address" description:"HTTPS address of the API server. With a mounted service account, leave blank to use the local cluster."`
	// Authority is the certificate of the authority of the server, in PEM. With none it is the ca.crt
	// of the account, or else an authority of the system.
	Authority string `json:"authority" title:"Trusted certificates" description:"PEM certificate of the API server's certificate authority. Leave blank to use the service account CA or the system trust store."`
	// Issuer is the name of the secret that holds the token of the issuer: that of the tenant of the
	// call in the scope of this row, read for each lease.
	Issuer string `json:"issuer" title:"Issuer secret name" description:"Name of the tenant secret that holds the lease issuer's token, not its value or a reference expression."`
	// Account is, in place of issuer, the directory where the Secret of the issuer is mounted, with
	// token and ca.crt. It serves the tenant of a site with one and no other.
	Account string `json:"account" title:"Service account directory" description:"Absolute directory containing the lease issuer's token and certificate; leave blank when using a named secret." aiops:"secret"`
}

// inCluster is the address of the API server for a pod, whose certificate every cluster has.
const inCluster = "https://kubernetes.default.svc"

// siteTenant is the tenant of a site with one. Tenant create refuses its id (00-decisions.md section 5.1).
const siteTenant = "default"

// Validate refuses a cluster that no lease can be made for. No error repeats a value.
func Validate(cfg *Config) error {
	for _, name := range slices.Sorted(maps.Keys(cfg.Clusters)) {
		bad := func(what string) error { return fmt.Errorf("clusters.%s: %s", name, what) }
		c := cfg.Clusters[name]
		u, err := url.Parse(c.at())
		switch {
		case name == "":
			return errors.New("clusters holds a cluster with no name")
		case (c.Issuer == "") == (c.Account == ""):
			return bad("it needs the name of a secret in issuer, or a directory in account, and not both")
		case c.Issuer != "" && secrets.CheckName(c.Issuer) != nil:
			return bad("issuer must be the name of a secret, and not a token")
		case c.Account != "" && !filepath.IsAbs(c.Account):
			return bad("account must be the absolute path of a directory")
		case c.Issuer != "" && c.Address == "":
			return bad("it needs an address")
		case err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "":
			return bad("address must be an https URL with a host and nothing behind it")
		case c.Authority != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.Authority)):
			return bad("authority must be a certificate in PEM")
		}
	}
	return nil
}

func (c Cluster) at() string { return strings.TrimRight(cmp.Or(c.Address, inCluster), "/") }

type row struct {
	act     *kernel.Context
	cfg     *Config
	ledger  changes.Changes
	secrets secrets.Secrets
	dialer  dialer.Dialer
	clock   clock.Clock

	running sync.Map // the cancel functions of the calls under way

	mu   sync.Mutex
	live map[string]*held // the clients of the leases that this process gave, by their Secrets
}

// Apply registers the mechanism for the two kinds of target that a cluster holds, or for none where the
// config names no cluster.
func Apply(c *kernel.Context, cfg *Config) error {
	if len(cfg.Clusters) == 0 {
		return nil
	}
	r := &row{act: c, cfg: cfg, ledger: changes.Key.Of(c), secrets: secrets.Key.Of(c), dialer: dialer.Key.Of(c), clock: clock.Key.Of(c), live: map[string]*held{}}
	c.Go("calls and leases that end with the row", func(std context.Context) error {
		<-std.Done()
		r.running.Range(func(_, cancel any) bool { cancel.(context.CancelFunc)(); return true })
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, h := range r.live {
			h.end()
		}
		return nil
	})
	for _, kind := range []changes.TargetKind{changes.TargetKind(entity.Workload), "host:k8s"} {
		if err := credentials.MechanismKey.Of(c).Register(c, kind, mechanism{r}); err != nil {
			return err
		}
	}
	return nil
}

// errNoIssuer reports a cluster for which the tenant has no lease issuer, so there is no lease of it.
var errNoIssuer = errors.New("lease-kubernetes: the tenant has no lease issuer for this cluster")

// reach returns the way to the cluster of target with the credential of the issuer.
func (r *row) reach(ctx context.Context, target entity.Ref) (*api, error) {
	parts := target.Parts()
	if target.Kind() == entity.Host && len(parts) > 0 {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return nil, errNoIssuer
	}
	c, ok := r.cfg.Clusters[parts[0]]
	if !ok {
		return nil, errNoIssuer
	}
	authority := []byte(c.Authority)
	var token []byte
	var err error
	if c.Account == "" {
		if token, err = r.secrets.Get(ctx, c.Issuer); errors.Is(err, secrets.ErrNotFound) {
			return nil, errNoIssuer
		}
	} else {
		if h, _ := tenants.FromContext(ctx); h.Tenant() != siteTenant {
			return nil, errNoIssuer
		}
		if token, err = os.ReadFile(filepath.Join(c.Account, "token")); errors.Is(err, os.ErrNotExist) {
			return nil, errNoIssuer
		}
		if err == nil && len(authority) == 0 {
			authority, err = os.ReadFile(filepath.Join(c.Account, "ca.crt"))
		}
	}
	if err != nil {
		return nil, err
	}
	bearer := strings.TrimSpace(string(token))
	if bearer == "" {
		return nil, errNoIssuer
	}
	var roots *x509.CertPool
	if len(authority) > 0 {
		if roots = x509.NewCertPool(); !roots.AppendCertsFromPEM(authority) {
			return nil, errors.New("lease-kubernetes: the authority of the cluster is no certificate in PEM")
		}
	}
	return r.open(c.at(), bearer, roots), nil
}

// Of decision 4: the life that is asked for, which is the shortest that the server gives.
const life = 10 * time.Minute

// mechanism is what the row registers.
type mechanism struct{ r *row }

// enter is the start of a call, which ends with the row too.
func (m mechanism) enter(ctx context.Context) (within context.Context, leave func(), err error) {
	done, ok := m.r.act.Enter()
	if !ok {
		return ctx, func() {}, fmt.Errorf("lease-kubernetes after release: %w", kernel.ErrInactive)
	}
	within, cancel := context.WithCancel(ctx)
	m.r.running.Store(&cancel, cancel)
	leave = func() { m.r.running.Delete(&cancel); cancel(); done() }
	if m.r.act.Std().Err() != nil { // the row unloads, and may have ended the calls before this one was there
		return within, leave, kernel.ErrInactive
	}
	return within, leave, ctx.Err()
}

// ends returns the error of ctx or that of the row in place of one that either made.
func (m mechanism) ends(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case m.r.act.Std().Err() != nil:
		return kernel.ErrInactive
	}
	return err
}

// name is the Secret of a call: whoever knows the change knows it, so nothing is stored (ADR-019
// decision 4). The tenant is in it, since two may have leases in one cluster.
func name(ctx context.Context, c changes.Claims) string {
	h, _ := tenants.FromContext(ctx)
	call := "apply"
	if c.Rollback {
		call = "rollback"
	}
	return c.ChangeID + "." + call + "." + h.Tenant()
}

func (m mechanism) Write(ctx context.Context, c changes.Claims) (credentials.Lease, error) {
	within, leave, err := m.enter(ctx)
	defer leave()
	if err != nil {
		return credentials.Lease{}, err
	}
	l, err := m.r.write(within, c)
	return l, m.ends(ctx, err)
}

func (r *row) write(ctx context.Context, c changes.Claims) (none credentials.Lease, err error) {
	// The plan says which object and which write, and the token which plan. So what the lease lets
	// through is what was approved.
	change, err := r.ledger.Get(ctx, c.ChangeID)
	if err != nil {
		return none, err
	}
	if change.Plan.Digest() != c.Digest || change.Plan.Action != c.Action || change.Plan.Target != c.Target {
		return none, errors.New("lease-kubernetes: the plan of the change is not the one that the token is for")
	}
	f, err := formOf(change.Plan, c.Rollback)
	if err != nil {
		return none, err
	}
	if !c.Expires.IsZero() && !r.clock.Now().Before(c.Expires) {
		return none, changes.ErrToken
	}
	a, err := r.reach(ctx, c.Target)
	if err != nil {
		return none, err
	}
	defer a.close()
	of := name(ctx, c)
	uid, err := a.holds(ctx, of)
	if err != nil {
		return none, err
	}
	began := r.clock.Now()
	token, lasts, err := a.mints(ctx, f.account, of, uid)
	if err != nil {
		return none, err
	}
	expires := began.Add(min(lasts, life))
	if !c.Expires.IsZero() && c.Expires.Before(expires) { // the lease ends with the token at the latest
		expires = c.Expires
	}
	return credentials.Through(r.client(ctx, r.open(a.at, token, a.roots), f, of, expires), expires), nil
}

func (m mechanism) End(ctx context.Context, c changes.Claims) error {
	within, leave, err := m.enter(ctx)
	defer leave()
	if err != nil {
		return err
	}
	of := name(ctx, c)
	m.r.keeps(of, nil)
	a, err := m.r.reach(within, c.Target)
	if errors.Is(err, errNoIssuer) { // it made none, or was taken away, and what it made ends by itself
		return nil
	}
	if err == nil {
		defer a.close()
		err = a.drops(within, of)
	}
	return m.ends(ctx, err)
}
