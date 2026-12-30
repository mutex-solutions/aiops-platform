// SPDX-License-Identifier: Apache-2.0

// Package gatewayrenderer is the row gateway-renderer of aiops-stack, the provider of gateway
// on the worker role (04-c3-agent-fleet-gateway.md section 3.2 gwr; ADR-068 decisions 9 to 19).
// One unique job renders the routes, the key sets and the denylist as they are when it runs,
// and replaces the files that the tenant gateway proxy reads. The row reads back over the
// internal listener which render each ready replica serves. internal/render makes the
// files, internal/files keeps them in the directory or in the ConfigMap that the proxy mounts, and
// internal/readback is the client.
package gatewayrenderer

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer/internal/files"
	"github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer/internal/readback"
	"github.com/mutex-solutions/aiops-platform/plugins/gateway-renderer/internal/render"
	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	events "github.com/mutex-solutions/aiops-platform/sdk/def/events/v0"
	gateway "github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0"
	jobs "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	sql "github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/gateway-renderer"

// object is a name in a cluster.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var object = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// released is the version of a release, and neither that of a commit nor (devel).
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var released = regexp.MustCompile(`^v([0-9]+\.[0-9]+\.[0-9]+)$`)

// release returns the version of the project in this binary, empty where the build is of no release.
func release(info *debug.BuildInfo, ok bool) string {
	if !ok {
		return ""
	}
	for _, m := range append(info.Deps, &info.Main) {
		if v := released.FindStringSubmatch(m.Version); m.Path == "github.com/mutex-solutions/aiops-platform" && v != nil {
			return v[1]
		}
	}
	return ""
}

// kind is the one job of the row, and its unique key.
const kind = "render"

const (
	// attempt bounds one render, whose work is three reads and three small files.
	attempt = time.Minute
	// every is how often the row reads back what the replicas serve, and soon how long it
	// waits where the job could not be asked for.
	every, soon = time.Minute, 5 * time.Second
	// late is when a render that no replica serves is reported (00-decisions.md section 5.5).
	late = 5 * time.Minute
)

// Config is the row config. Its defaults are the names and the paths of the dev compose file.
type Config struct {
	// Dir is the directory of the files. The row and the proxy see it at one path.
	Dir string `json:"dir" default:"/etc/gateway"`
	// ConfigMap takes the files in place of the directory where it has a name: the proxy mounts it
	// at Dir. Server is the API server and Account the directory of the service account, each empty
	// for that of the pod that the row runs in.
	ConfigMap struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Server    string `json:"server"`
		Account   string `json:"account" title:"Service account directory" description:"Absolute directory containing the token and certificate for ConfigMap access; leave blank to use the pod's account." aiops:"secret"`
	} `json:"configMap"`
	// Node is the id of the proxy, and Admin the port of its administration interface on the
	// loopback address of its host, 0 for none.
	Node  string `json:"node" default:"gateway"`
	Admin int    `json:"admin" default:"9901"`
	// Listen is where the proxy listens, each an address with a port. ProxyProtocol is set
	// where the load balancer in front of the public listener sends the PROXY protocol.
	Listen struct {
		Public        string `json:"public" default:"0.0.0.0:8443"`
		Internal      string `json:"internal" default:"0.0.0.0:8444"`
		ProxyProtocol bool   `json:"proxyProtocol"`
	} `json:"listen"`
	// TLS names files as the proxy sees them: the certificate of both listeners with its key,
	// and the authorities of the certificate of kernel-edge (ADR-068 decision 18). Watch has the
	// proxy read the certificate again when a controller of the site renews it (decision 19).
	TLS struct {
		Cert          string `json:"cert" default:"/etc/gateway-tls/cert.pem"`
		Key           string `json:"key" default:"/etc/gateway-tls/key.pem" title:"TLS private key file" description:"Path to the private key file as seen by the gateway; defaults to /etc/gateway-tls/key.pem." aiops:"secret"`
		Watch         bool   `json:"watch"`
		EdgeAuthority string `json:"edgeAuthority" default:"/etc/gateway-tls/edge-ca.pem"`
	} `json:"tls"`
	// Upstreams maps kernel-edge and each store, or one component of it as in
	// traces-store.distributor, to its host:port. A map that is given replaces the whole
	// default.
	Upstreams map[string]string `json:"upstreams"`
	// CacheSize is how many verified tokens a replica remembers: five for each host agent and
	// four for each collector pod (04-c3-agent-fleet-gateway.md section 2.2).
	CacheSize int `json:"cacheSize" default:"10000"`
	// MaxConnections is how many connections a replica holds at once, by its memory (ADR-068
	// decision 17); 0 is no limit.
	MaxConnections int `json:"maxConnections"`
	// AuthRate is how many requests a second a replica lets through to each of the enrolment
	// and the token endpoint.
	AuthRate int `json:"authRate" default:"500"`
	// Replicas are the internal listeners of the gateway as the row dials them, each a
	// host:port. Every address of a host is a replica. Without it: gateway:8444.
	Replicas []string `json:"replicas"`
	// CA is the PEM text of the authorities of the certificate of the internal listener,
	// normally a ${file:} reference. Empty takes those of the system.
	CA string `json:"ca"`
}

// input is what a render has of the row alone.
func (c *Config) input() render.Input {
	up := c.Upstreams
	if up == nil {
		up = map[string]string{"metrics-store": "metrics-store:8080", "logs-store": "logs-store:3100", "traces-store": "traces-store:3200",
			"traces-store.distributor": "traces-store:4318", "profiles-store": "profiles-store:4040", render.Edge: "kernel:8082"}
	}
	return render.Input{Routes: render.Table(), Upstreams: up, EdgeAuthority: c.TLS.EdgeAuthority, CacheSize: c.CacheSize, AuthRate: c.AuthRate, Dir: c.Dir, Node: c.Node, Admin: c.Admin, MaxConnections: c.MaxConnections, Release: release(debug.ReadBuildInfo()),
		Listeners: render.Listeners{Public: c.Listen.Public, Internal: c.Listen.Internal, Cert: c.TLS.Cert, Key: c.TLS.Key, Watch: c.TLS.Watch, ProxyProtocol: c.Listen.ProxyProtocol}}
}

func (c *Config) replicas() []string {
	if c.Replicas == nil {
		return []string{"gateway:8444"}
	}
	return c.Replicas
}

// store is where the files go.
func (c *Config) store(d dialer.Dialer) (files.Store, error) {
	m := c.ConfigMap
	if m.Name == "" {
		return files.Dir(c.Dir), nil
	}
	m.Server, m.Account = cmp.Or(m.Server, files.Server), cmp.Or(m.Account, files.Account)
	u, err := url.Parse(m.Server)
	if err != nil || u.Scheme != "https" || u.Host == "" || !object.MatchString(m.Namespace) || !object.MatchString(m.Name) || !filepath.IsAbs(m.Account) {
		return nil, errors.New("configMap names no object, no https address of the API server or no absolute directory of the account")
	}
	return files.ConfigMap{Dialer: d, URL: u.JoinPath("api/v1/namespaces", m.Namespace, "configmaps", m.Name).String(), Account: m.Account}, nil
}

// roots returns the authorities of CA, nil for those of the system. An error holds no text of it.
func (c *Config) roots() (*x509.CertPool, error) {
	if c.CA == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(c.CA)) {
		return nil, errors.New("ca holds no certificate in PEM")
	}
	return pool, nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(jobs.Key), kernel.Need(events.Key), kernel.Need(sql.PlatformKey), kernel.Need(dialer.Key), kernel.Need(clock.Key),
		kernel.Need(kernel.LoggerKey), kernel.Want(metrics.Key)},
	Provides: []kernel.AnyKey{gateway.Key},
	Durable:  durable.Spec{JobKinds: []durable.JobKind{{Name: kind, Class: durable.QueueReconcile}}},
	Validate: validate,
	Apply:    apply,
})

func validate(cfg *Config) error {
	in := cfg.input()
	in.Issuer, in.AdminIssuer = "edge", "admin" // those of auth are read at each render
	if err := render.Check(in); err != nil {
		return err
	}
	for name := range in.Upstreams {
		if !slices.ContainsFunc(in.Routes, func(r render.Route) bool { return r.Upstream == name || strings.HasPrefix(r.Upstream, name+".") }) {
			return fmt.Errorf("upstreams names %q, to which no route goes", name)
		}
	}
	if len(cfg.replicas()) == 0 {
		return errors.New("replicas is empty: without a read-back no key is ever published")
	}
	for _, r := range cfg.replicas() {
		if host, port, err := net.SplitHostPort(r); err != nil || host == "" || port == "" {
			return fmt.Errorf("replicas: %q is no host:port", r)
		}
	}
	_, err := cfg.roots()
	_, where := cfg.store(nil)
	return errors.Join(err, where)
}

type row struct {
	act    *kernel.Context
	in     render.Input
	files  files.Store
	log    *slog.Logger
	tokens tokens.Tokens
	jobs   jobs.Jobs
	cell   sql.Platform
	clk    clock.Clock
	read   readback.Client
	size   metrics.Instrument
	behind metrics.Instrument

	mu    sync.Mutex
	made  []string          // the versions, each at its first render
	first map[string]string // the id of a signing key to the version that first carried it
	last  string            // the version of the files; empty before the first render
	good  bool              // the last render did what there was to do
	since time.Time         // since when the replicas do not serve the last render, zero where they do
	told  bool              // that is in the log
}

func apply(c *kernel.Context, cfg *Config) error {
	roots, err := cfg.roots()
	if err != nil {
		return err
	}
	where, err := cfg.store(dialer.Key.Of(c))
	if err != nil {
		return err
	}
	r := &row{act: c, in: cfg.input(), files: where, log: kernel.LoggerKey.Of(c).For(c), tokens: tokens.Key.Of(c), jobs: jobs.Key.Of(c), cell: sql.PlatformKey.Of(c), clk: clock.Key.Of(c),
		read: readback.Client{Dialer: dialer.Key.Of(c), Replicas: cfg.replicas(), Roots: roots, Lookup: net.DefaultResolver.LookupHost}, first: map[string]string{},
		size:   metrics.For(c).Gauge("aiops_gateway_listener_bytes", "The size of the listener file of the gateway, which is refused above 1048576."),
		behind: metrics.For(c).Gauge("aiops_gateway_render_unserved_seconds", "How long the last render has not been served by every ready replica of the gateway, 0 while it is.")}
	if err := r.jobs.Handle(c, kind, r.render); err != nil {
		return err
	}
	v := view{r}
	if err := events.Key.Of(c).Subscribe(c, tokens.DenylistTopic, func(ctx context.Context, _ events.Event) error { return v.Render(ctx) }); err != nil {
		return err
	}
	c.Go("read-back", func(ctx context.Context) error { r.follow(ctx); return nil })
	return gateway.Key.Provide(c, v)
}

// render is the job. No two attempts of it run at once, since the job is unique, and each reads
// its own snapshot, so an older one never lands after a newer one.
func (r *row) render(ctx context.Context, _ jobs.Job) error {
	ctx, end := context.WithTimeout(ctx, attempt)
	defer end()
	out, kids, err := r.land(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.good = err == nil; r.since.IsZero() && (err != nil || out.Version != r.last) {
		r.since = r.clk.Now()
	}
	switch {
	case err != nil:
		r.log.WarnContext(ctx, "the gateway keeps the render that it has", "error", err)
		return err
	case out.Version == "":
		r.log.InfoContext(ctx, "the gateway is rendered with the first signing keys, and there are none")
		return nil
	case out.Version != r.last && out.Warning != "":
		r.log.WarnContext(ctx, "the next signing key needs room in the listener file of the gateway", "warning", out.Warning)
	}
	if !slices.Contains(r.made, out.Version) {
		r.made = append(r.made, out.Version)
	}
	for _, kid := range kids {
		if r.first[kid] == "" {
			r.first[kid] = out.Version
		}
	}
	r.last = out.Version
	r.size.Record(r.act.Std(), float64(len(out.Listener)))
	return nil
}

// land renders the snapshot and replaces each file that differs. It returns the render with the
// ids of its keys, and none while there is no key and no file.
func (r *row) land(ctx context.Context) (out render.Files, kids []string, err error) {
	in := r.in
	in.Issuer, in.AdminIssuer = r.tokens.Issuers()
	if in.JWKS, err = r.tokens.JWKS(ctx); err != nil {
		return out, nil, err
	}
	if in.AdminJWKS, err = r.tokens.AdminJWKS(ctx); err != nil {
		return out, nil, err
	}
	if in.Denylist, err = r.tokens.Denylist(ctx); err != nil {
		return out, nil, err
	}
	for _, set := range [][]byte{in.JWKS, in.AdminJWKS} {
		var keys struct {
			Keys []struct{ Kid string }
		}
		if err := json.Unmarshal(set, &keys); err != nil {
			return out, nil, err
		}
		if len(keys.Keys) == 0 {
			// A site before its first rotation. Where a listener file is there, the keys that it
			// holds were dropped, and the gateway goes on to take their tokens.
			if has, err := r.files.Has(ctx, render.ListenerFile); err != nil || !has {
				return out, nil, err
			}
			return out, nil, errors.New("a key set is empty, and the gateway still takes the tokens of its last key")
		}
		for _, k := range keys.Keys {
			kids = append(kids, k.Kid)
		}
	}
	if out, err = render.Render(in); err != nil {
		return out, nil, err
	}
	// The clusters come first, since the routes name them, and the file that the proxy starts
	// with last, so it starts with all three.
	names := []string{render.ClusterFile, render.ListenerFile, render.BootstrapFile}
	if out.Secret != nil {
		names = append([]string{render.SecretFile}, names...)
	}
	if err := r.files.Put(ctx, names, map[string][]byte{render.SecretFile: out.Secret, render.ClusterFile: out.Cluster, render.ListenerFile: out.Listener,
		render.BootstrapFile: out.Bootstrap}); err != nil {
		return render.Files{}, nil, err
	}
	return out, kids, nil
}

// follow asks for a render at the start, since the routes are those of this release, and then
// looks each minute whether the replicas serve the last one.
func (r *row) follow(ctx context.Context) {
	for {
		wait := every
		if r.look(ctx) {
			if err := (view{r}).Render(ctx); err != nil && ctx.Err() == nil {
				r.log.WarnContext(ctx, "no render of the gateway was asked for", "again", soon, "error", err)
				wait = soon
			}
		}
		t, err := r.clk.After(r.act, wait)
		if err != nil {
			return // the row unloads
		}
		select {
		case <-t.C():
		case <-ctx.Done():
			return
		}
	}
}

// look records how long the last render has not been served, and says whether to ask for one
// more: it writes a file that was lost, and is nothing where the files are as they should be.
func (r *row) look(ctx context.Context) (again bool) {
	r.mu.Lock()
	last, good := r.last, r.good
	r.mu.Unlock()
	why := ""
	if !good {
		why = "the last render is not made"
	} else if last != "" {
		served, err := r.read.Serving(ctx)
		switch {
		case err != nil:
			why = err.Error()
		case len(served) == 0:
			why = "no replica is ready"
		case slices.ContainsFunc(served, func(v string) bool { return v != last }):
			why = "a ready replica serves another render"
		}
	}
	if ctx.Err() != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clk.Now()
	switch {
	case why == "":
		r.since, r.told = time.Time{}, false
	case r.since.IsZero():
		r.since = now
	}
	behind := time.Duration(0)
	if why != "" {
		behind = now.Sub(r.since)
	}
	r.behind.Record(ctx, behind.Seconds())
	if behind >= late && !r.told {
		r.told = true
		r.log.ErrorContext(ctx, "the gateway does not serve the last render, and no new signing key is used until it does", "for", behind, "reason", why)
	}
	return why != ""
}

type view struct{ r *row }

// enter takes the lease of a call.
func (v view) enter(ctx context.Context) (leave func(), err error) {
	leave, ok := v.r.act.Enter()
	if !ok {
		return nil, fmt.Errorf("gateway-renderer after release: %w", kernel.ErrInactive)
	}
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// Render enqueues the one job, which is of the platform whoever asks. A job that is there may
// have read its snapshot before this call, so it is told to run once more.
func (v view) Render(ctx context.Context) error {
	leave, err := v.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	ctx = tenants.With(ctx, tenants.Handle{})
	for {
		var id string
		if err := v.r.cell.PlatformTx(ctx, func(tx sql.Tx) (err error) {
			id, err = v.r.jobs.EnqueueTx(tx, jobs.Job{Kind: kind, Unique: kind})
			return err
		}); err != nil {
			return err
		}
		err := v.r.jobs.Snooze(ctx, id, time.Unix(0, 0)) // past by every clock
		if !errors.Is(err, jobs.ErrNotFound) && !errors.Is(err, jobs.ErrRunning) {
			return err
		}
		// It ended meanwhile, or another process runs it, and the next one is enqueued then.
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		case <-v.r.act.Std().Done():
			return fmt.Errorf("gateway-renderer unloads: %w", kernel.ErrInactive)
		}
	}
}

func (v view) Published(ctx context.Context, version string) (bool, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return false, err
	}
	defer leave()
	if v.r.place(version) < 0 {
		return false, nil
	}
	served, err := v.r.read.Serving(ctx)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// A replica that does not answer as it should may take tokens all the same, by the keys that
	// it had. look has the reason in the log.
	return err == nil && len(served) > 0 && !slices.ContainsFunc(served, func(s string) bool { return v.r.place(s) < v.r.place(version) }), nil
}

// place is that of a version in the order of the renders, or -1.
func (r *row) place(version string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Index(r.made, version)
}

func (v view) Version(ctx context.Context, kid string) (string, bool, error) {
	leave, err := v.enter(ctx)
	if err != nil {
		return "", false, err
	}
	defer leave()
	v.r.mu.Lock()
	defer v.r.mu.Unlock()
	version, ok := v.r.first[kid]
	return version, ok, nil
}
