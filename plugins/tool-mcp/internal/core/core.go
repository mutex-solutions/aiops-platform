// SPDX-License-Identifier: Apache-2.0

// Package core is the row of aiops/tool-mcp (ADR-047 decisions 76 and 96). This file has its config
// and its start, session.go its sessions with the server, tool.go the contribution, and list.go what
// is read from a tool list.
package core

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	composition "github.com/mutex-solutions/aiops-platform/sdk/def/composition/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	loader "github.com/mutex-solutions/aiops-platform/sdk/def/loader/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// maxCap is the highest byte cap, that of the query rows.
const maxCap = 256 << 20

// Config is the row config (ADR-047 decision 76).
type Config struct {
	// Endpoint is the Streamable HTTP URL of the server. A pack leaves it to the site.
	Endpoint string `json:"endpoint" title:"Server endpoint" description:"Required Streamable HTTP URL of the MCP server, with no user, query or fragment."`
	Auth     Auth   `json:"auth" title:"Server authentication" description:"Set the secret name and authentication scheme, or leave blank for unauthenticated requests."`
	// CA is the PEM text of the authorities to trust in place of those of the system.
	CA string `json:"ca" title:"Trusted certificates" description:"PEM certificate authorities for HTTPS; leave blank to use the system trust store."`
	// Timeout bounds one call, a session that is opened for it included.
	Timeout time.Duration `json:"timeout" default:"30s" title:"Call timeout" description:"Maximum time for one call, including opening its session; defaults to 30s."`
	// MaxBytes is the size of the largest answer.
	MaxBytes int64 `json:"maxBytes" default:"8388608" title:"Response size limit" description:"Maximum response size in bytes; defaults to 8388608 (8 MiB)."`
	// Signal, Dialect, ScopeNote and Runbook are what each tool of the row says of itself, and
	// Pillars are those whose runs get the tools.
	Signal    string   `json:"signal" title:"Signal type" description:"Kind of signal the tools return."`
	Dialect   string   `json:"dialect" title:"Query dialect" description:"Query language or dialect the tools expect."`
	ScopeNote string   `json:"scopeNote" title:"Tool scope" description:"Explain what data the tools can read and any limits on that access."`
	Runbook   string   `json:"runbook" title:"Runbook" description:"Runbook reference to show with each tool."`
	Pillars   []string `json:"pillars" title:"Pillars" description:"Pillars whose runs can use these tools."`
	// Allow are the tools that are offered, by the names that the server gives them. None other is.
	Allow []string `json:"allow" title:"Allowed tools" description:"List at least one exact server tool name; only the listed tools are offered."`
	// Describe is a description of the publisher's own for a name of Allow, which the model sees in
	// place of the server's.
	Describe map[string]string `json:"describe" title:"Tool descriptions" description:"Replacement descriptions keyed by server tool name; leave empty to use the server's wording."`
	// Reads are the names of Allow that only read, by the word of the publisher, though their name or
	// their annotations say that they write.
	Reads []string `json:"reads" title:"Read-only overrides" description:"Allowed tools asserted to be read-only despite their names or annotations."`
	// ToolListDigest is the digest of the whole recorded list, and ToolDigests that of each tool in
	// it, by which a row that is FAILED names the tools that differ. The row writes both of a list
	// that it refuses to its log.
	ToolListDigest string            `json:"toolListDigest" title:"Tool list digest" description:"Required digest of the recorded tool list, written as sha256: followed by 64 lowercase hex digits."`
	ToolDigests    map[string]string `json:"toolDigests" title:"Individual tool digests" description:"Optional sha256 digests keyed by tool name, used to identify which tools changed."`
	// Effects is read, the one value: by it the pack asserts that no tool of Allow writes.
	Effects string `json:"effects" title:"Tool effects" description:"Set to read to assert that none of the allowed tools writes; no other value is accepted."`
}

// Auth is the credential for the server.
type Auth struct {
	// Secret is the name of the secret that holds it: that of the tenant of the call in the scope of
	// the pack, read for each request. With none a request carries no credential, and the row serves
	// the tenant of a site with one and no other (ADR-028 decision 5).
	Secret string `json:"secret" title:"Credential secret name" description:"Name of the secret to read for each tenant, not its value or a reference expression. Leave blank for unauthenticated requests."`
	// Scheme is bearer, or basic for a secret that is user:password.
	Scheme string `json:"scheme" default:"bearer" title:"Authentication scheme" description:"Bearer token authentication, or basic authentication with a username and password in the named secret."`
}

func isDigest(s string) bool {
	hex, ok := strings.CutPrefix(s, "sha256:")
	return ok && len(hex) == 64 && strings.Trim(hex, "0123456789abcdef") == ""
}

// Validate refuses a config that no server serves, or by which nobody knows what it lists.
func Validate(c *Config) error {
	u, err := url.Parse(c.Endpoint)
	switch {
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return errors.New("endpoint must be the http or https URL of the MCP server, with no user, query or fragment")
	case c.Auth.Secret != "" && secrets.CheckName(c.Auth.Secret) != nil:
		return errors.New("auth.secret must be the name of a secret")
	case c.Auth.Scheme != "bearer" && (c.Auth.Scheme != "basic" || c.Auth.Secret == ""):
		return errors.New("auth.scheme must be bearer, or basic beside an auth.secret")
	case c.CA != "" && (u.Scheme != "https" || !x509.NewCertPool().AppendCertsFromPEM([]byte(c.CA))):
		return errors.New("ca must hold a certificate in PEM, for an https endpoint")
	case c.Timeout <= 0:
		return errors.New("timeout must be more than 0")
	case c.MaxBytes < 1 || c.MaxBytes > maxCap:
		return fmt.Errorf("maxBytes must be from 1 to %d", maxCap)
	case c.Effects != string(tools.Read):
		return errors.New("effects must be read: the publisher of the row says by it that no tool of allow writes")
	case !isDigest(c.ToolListDigest):
		return errors.New("toolListDigest must be sha256: and the 64 hex digits of the digest of the recorded tool list")
	case len(c.Allow) == 0 || slices.Contains(c.Allow, ""):
		return errors.New("allow must name the tools that are offered")
	}
	for i, name := range c.Allow {
		if slices.Contains(c.Allow[:i], name) {
			return fmt.Errorf("allow has %q twice", name)
		}
	}
	for name := range c.Describe {
		if !slices.Contains(c.Allow, name) {
			return fmt.Errorf("describe has %q, which allow does not", name)
		}
	}
	for _, name := range c.Reads {
		if !slices.Contains(c.Allow, name) {
			return fmt.Errorf("reads has %q, which allow does not", name)
		}
	}
	for name, d := range c.ToolDigests {
		if !isDigest(d) {
			return fmt.Errorf("toolDigests of %q must be a digest as toolListDigest is", name)
		}
	}
	// What the row says of each tool has the rules of the definition.
	probe := tools.ToolSpec{Name: "probe", Description: "probe", Params: []byte(`{"type":"object"}`), Effects: tools.Read,
		Signal: tools.Signal(c.Signal), Dialect: c.Dialect, ScopeNote: c.ScopeNote, Runbook: c.Runbook}
	return errors.Join(probe.Check(), tools.Options{Pillars: c.Pillars}.Check())
}

const (
	// firstLook bounds the first try to connect, which the activation of the row waits for: the row
	// is then offered with the others, and a server that is away does not hold up a boot.
	firstLook = 4 * time.Second
	// minWait and maxWait bound the pause before the next try to reach a server that is away.
	minWait, maxWait = time.Second, time.Minute
)

// MaxAge is how long a session is kept: a server that tells nobody of a change is compared again after
// it.
const MaxAge = 10 * time.Minute

// Apply registers the tools of the server on c, now or once it is reached.
func Apply(c *kernel.Context, cfg *Config) error { return ApplyAged(c, cfg, MaxAge) }

// ApplyAged is Apply with another age of a session, for a test.
func ApplyAged(c *kernel.Context, cfg *Config, age time.Duration) error {
	lines := &conns{Dialer: dialer.Key.Of(c), open: map[*conn]bool{}}
	hc := dialer.Client(lines, 0) // a stream of the server outlives a call, which has its own bound
	if cfg.CA != "" {
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(cfg.CA)) // Validate read it
		dialer.Trust(hc, roots)
	}
	entry, _ := composition.RowOf(c)
	r := &row{Config: *cfg, act: c, log: kernel.LoggerKey.Of(c).For(c), http: hc, conns: lines, id: tenants.RowID(entry), maxAge: age,
		tools: tools.Key.Of(c), secrets: secrets.Key.Of(c), dir: tenants.Key.Of(c), mint: tenants.MintKey.Of(c),
		slots: map[string]*slot{}, calls: map[*call]bool{}, wake: make(chan struct{}, 1), over: make(chan struct{}, 1), begins: make(chan beginning)}
	if pack, _ := loader.OriginScope.From(c); pack != "" && r.Runbook != "" && !strings.HasPrefix(r.Runbook, pack+"/") {
		r.Runbook = pack + "/" + r.Runbook // content has the files of a pack under its plugin id
	}
	host, _, _ := strings.Cut(strings.SplitN(cfg.Endpoint, "://", 2)[1], "/")
	// 00-decisions.md section 6.2: boot says so of each such row.
	r.log.Warn("a row of tool-mcp is enabled: that its tools only read is asserted by its publisher and not proven, and what a model writes as their arguments leaves the kernel",
		"server", host, "tools", cfg.Allow, "effects", cfg.Effects, "reads", cfg.Reads)
	c.Defer("sessions with the MCP server", r.close)
	c.Go("tool-mcp calls", r.cancelCalls)
	c.Go("tool-mcp ended sessions", r.closeEnded)
	c.Go("tool-mcp streams", r.await)
	ctx, cancel := context.WithTimeout(c.Std(), min(cfg.Timeout, firstLook))
	defer cancel()
	err := r.look(ctx)
	if unfit(err) {
		return err
	}
	if err != nil {
		r.log.Warn("the MCP server is not reached, and its tools are offered once it is", "error", err)
	}
	c.Go("tool-mcp list", func(ctx context.Context) error { return r.watch(ctx, err) })
	return nil
}
