// SPDX-License-Identifier: Apache-2.0

// Package authendpoints is the row auth-endpoints of aiops-stack: the three routes by which a host
// or a cluster gets its identity, on the edge listener behind the gateway
// (04-c3-agent-fleet-gateway.md section 3.1 enrol, token and jwks; ADR-068 decisions 2, 4 and 5).
// POST /v1/enrol turns a bootstrap token into an agent with a secret of its own, or the secret of
// an agent into its next one. POST /oauth2/token turns that secret into an access token. GET
// /.well-known/jwks.json gives the keys that such a token is checked with.
//
// The row keeps nothing and is no mint point. It registers the one verifier of both credentials
// with identities, each of which names its tenant and is proven by its hash in auth, so
// http-server mints the handle of that tenant for the handler as it does for every route. What the
// credential permits is these two routes and nothing else.
package authendpoints

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	clock "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0"
	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/auth-endpoints"

const (
	// The issuers of the subjects: names of this row's own, which no identity provider can have,
	// since that of one is a URL.
	bootstrapIssuer = "aiops-bootstrap"
	agentIssuer     = "aiops-agent"
	maxBody         = 64 << 10 // of a request, as the gateway has it (04 section 4.1)
	retryAfter      = 30       // seconds, on a 503, as the gateway says on its own (ADR-068 decision 17)
	keysFor         = 10 * time.Second
)

// Config is the row config.
type Config struct {
	// EdgeURL is where agents reach the gateway, which an enrolment answers: every later request
	// of the agent goes there.
	EdgeURL string `json:"edgeUrl"`
}

func validate(cfg *Config) error {
	u, err := url.Parse(cfg.EdgeURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.String() != cfg.EdgeURL {
		return errors.New("edgeUrl is no https address of the gateway, such as https://edge.example.com")
	}
	return nil
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(tokens.Key), kernel.Need(fleet.Key), kernel.Need(identities.Key), kernel.Need(httpdef.Key), kernel.Need(clock.Key),
		kernel.Need(kernel.LoggerKey)},
	Registers: []kernel.AnyKey{identities.Key},
	Validate:  validate,
	Apply: func(c *kernel.Context, cfg *Config) error {
		r := &row{act: c, edge: strings.TrimSuffix(cfg.EdgeURL, "/"), tokens: tokens.Key.Of(c), fleet: fleet.Key.Of(c), clock: clock.Key.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
		err := identities.Key.Of(c).Register(c, "auth-endpoints", r)
		for _, route := range []httpdef.Route{
			{Pattern: "POST /v1/enrol", Permission: tenants.AgentConnect, Handler: http.HandlerFunc(r.enrol)},
			{Pattern: "POST /oauth2/token", Permission: tenants.AgentConnect, Handler: http.HandlerFunc(r.token)},
			{Pattern: httpdef.KeySet, Handler: http.HandlerFunc(r.keys)},
		} {
			route.Listener = httpdef.Edge
			err = errors.Join(err, httpdef.Key.Of(c).Handle(c, route))
		}
		return err
	},
})

type row struct {
	act    *kernel.Context
	edge   string
	tokens tokens.Tokens
	fleet  fleet.Fleet
	clock  clock.Clock
	log    *slog.Logger

	mu   sync.Mutex
	set  []byte // the public keys, as they were at read
	read time.Time
}

// credential is what a request to this row has in its Authorization header: a bootstrap token, or
// the client id and the secret of an agent. The tenant is the one that it names.
type credential struct{ tenant, agent, secret string }

// credentialOf returns the credential of r, unproven, and false for one of another kind.
func credentialOf(r *http.Request) (c credential, ok bool) {
	if id, secret, basic := r.BasicAuth(); basic {
		c.tenant, ok = tokens.ParseClientID(id)
		c.agent, c.secret = id, secret
		return c, ok
	}
	scheme, raw, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	c.secret = strings.TrimSpace(raw)
	c.tenant, _, ok = tokens.ParseBootstrap(c.secret)
	return c, ok && strings.EqualFold(scheme, "Bearer")
}

// from is the address that the gateway saw. It appends that to X-Forwarded-For, so every entry
// before the last is one that the client may have written, and none of them is read.
func from(r *http.Request) netip.Addr {
	var last string
	if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 {
		last = all[len(all)-1]
	}
	a, _ := netip.ParseAddr(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:]))
	return a.Unmap()
}

// Mine is identities.Verifier.Mine.
func (*row) Mine(_ context.Context, r *http.Request) bool { _, ok := credentialOf(r); return ok }

// Verify is identities.Verifier.Verify. The holder of a bootstrap token that is spent, or that is
// used from an address outside its CIDR, is known all the same: the handler refuses it, and says
// why, which nobody else is told.
func (r *row) Verify(ctx context.Context, req *http.Request) (identities.Claim, error) {
	leave, ok := r.act.Enter()
	if !ok {
		return identities.Claim{}, kernel.ErrInactive
	}
	defer leave()
	c, ok := credentialOf(req)
	if !ok {
		return identities.Claim{}, identities.ErrNotMine
	}
	claim, err := identities.Claim{Tenant: c.tenant, Permission: tenants.AgentConnect}, error(nil)
	if c.agent != "" {
		claim.Issuer, claim.Subject, err = agentIssuer, c.agent, r.tokens.CheckClient(ctx, c.agent, c.secret)
	} else {
		var grant tokens.Grant
		grant, err = r.tokens.CheckBootstrap(ctx, c.secret, from(req))
		claim.Issuer, claim.Subject = bootstrapIssuer, cmp.Or(grant.ID, "of no use")
		if errors.Is(err, tokens.ErrAddress) || errors.Is(err, tokens.ErrSpent) {
			err = nil
		}
	}
	switch {
	case err == nil:
		return claim, nil
	case errors.Is(err, tokens.ErrRefused):
		return identities.Claim{}, err
	}
	return identities.Claim{}, fmt.Errorf("%w: %w", identities.ErrUnavailable, err)
}

// enrolment is the answer of enrol, which agent/install/install.sh reads.
type enrolment struct {
	AgentID      string   `json:"agentId"`
	ClientSecret string   `json:"clientSecret"`
	EdgeURL      string   `json:"edgeUrl"`
	Package      *release `json:"package,omitempty"` // of a host
}

// enrol gives a host or a cluster an agent id with a secret of its own, or the holder of a secret
// the next one. What is wrong with the request is found before anything is written.
func (r *row) enrol(w http.ResponseWriter, req *http.Request) {
	var facts fleet.EnrolFacts
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, maxBody)).Decode(&facts); err != nil {
		r.refuse(w, req, unread(err))
		return
	}
	out := enrolment{EdgeURL: r.edge}
	agent, err := tokens.Agent{Kind: tokens.Kind(facts.Kind), Pods: facts.PodCount}, facts.Check()
	if err == nil && facts.Kind == fleet.Host {
		if agent.Pods != 0 {
			err = fmt.Errorf("%w: a host has no pods", fleet.ErrInvalid)
		} else {
			out.Package, err = releaseFor(facts)
		}
	}
	if err = errors.Join(err, tokens.CheckPods(agent.Pods)); err == nil {
		c, _ := credentialOf(req) // http-server let it in
		if c.agent != "" {
			out.AgentID = c.agent
			out.ClientSecret, err = r.tokens.Reissue(req.Context(), c.agent, c.secret, agent.Pods)
		} else {
			out.AgentID, out.ClientSecret, err = r.issue(req.Context(), c.secret, from(req), facts, agent)
		}
	}
	if err != nil {
		r.refuse(w, req, err)
		return
	}
	answer(w, http.StatusOK, out)
}

// issue is an enrolment with a bootstrap token: the token is checked and no use of it counted, the
// fleet matches or creates the agent, and auth counts the use together with the secret, which are
// two transactions (ADR-068 decision 5). A run that ends between them leaves an agent with no
// secret, and the next run of the same host completes that one. An agent that was there runs on
// another machine, maybe, so nothing of it changes before auth has a secret for this one.
func (r *row) issue(ctx context.Context, raw string, at netip.Addr, facts fleet.EnrolFacts, agent tokens.Agent) (id, secret string, err error) {
	grant, err := r.tokens.CheckBootstrap(ctx, raw, at)
	if err != nil {
		return "", "", err
	}
	facts.Attributes, facts.Token = grant.Attributes, grant.ID
	if at.IsValid() {
		facts.Address = at.String()
	}
	for {
		made, err := r.fleet.Enrol(ctx, facts)
		if err != nil {
			return "", "", err
		}
		agent.ID = made.AgentID
		secret, err := r.tokens.Issue(ctx, grant, agent)
		if errors.Is(err, tokens.ErrTwoLines) && !facts.New {
			facts.New = true // two machines hold the id already (ADR-001 decision 5)
			continue
		}
		if err == nil && made.Matched {
			err = r.confirms(ctx, agent.ID, facts)
		}
		return agent.ID, secret, err
	}
}

// confirms has the fleet complete a match, for a client who may have left: its secret is issued, so it
// is tried for a while, and where it does not come about the client gets no secret and enrols again.
func (r *row) confirms(ctx context.Context, id string, facts fleet.EnrolFacts) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for {
		err := r.fleet.Confirm(ctx, id, facts)
		if err == nil || errors.Is(err, fleet.ErrNotFound) || errors.Is(err, fleet.ErrRevoked) || errors.Is(err, kernel.ErrInactive) {
			return err
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return err
		}
	}
}

// token is the client-credentials grant of RFC 6749 section 4.4, whose client says who it is in the
// Authorization header (section 2.3.1).
func (r *row) token(w http.ResponseWriter, req *http.Request) {
	req.Body = http.MaxBytesReader(w, req.Body, maxBody)
	c, _ := credentialOf(req)
	err, form := req.ParseForm(), req.PostForm
	says := func(code int, what string) { answer(w, code, map[string]string{"error": what}) }
	switch {
	case err != nil, len(form["grant_type"]) != 1, len(form["scope"]) > 1, form.Has("client_secret"), form.Has("client_id") && form.Get("client_id") != c.agent:
		says(http.StatusBadRequest, "invalid_request")
		return
	case form.Get("grant_type") != "client_credentials":
		says(http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	raw := ""
	if err = tokens.ErrRefused; c.agent != "" { // a bootstrap token is no client
		raw, err = r.tokens.Token(req.Context(), c.agent, c.secret, strings.Fields(form.Get("scope")))
	}
	switch {
	case err == nil:
		answer(w, http.StatusOK, struct {
			Token   string `json:"access_token"`
			Type    string `json:"token_type"`
			Expires int    `json:"expires_in"`
		}{raw, "Bearer", int(tokens.TTL / time.Second)})
	case errors.Is(err, tokens.ErrRefused):
		w.Header().Set("WWW-Authenticate", `Basic realm="aiops"`)
		says(http.StatusUnauthorized, "invalid_client")
	case errors.Is(err, tokens.ErrScope):
		says(http.StatusBadRequest, "invalid_scope")
	default:
		r.refuse(w, req, err)
	}
}

// keys answers the public keys of the edge issuer (RFC 7517). Anybody may ask, so the set is read
// once in keysFor, and no two requests read it at once. A key signs five minutes after its
// publication at the earliest, so a set that is a little old lacks none that is in use.
func (r *row) keys(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := r.clock.Now(); r.set == nil || now.Sub(r.read) >= keysFor {
		set, err := r.tokens.JWKS(tenants.With(req.Context(), tenants.Handle{})) // which is everybody's
		if err != nil {
			r.refuse(w, req, err)
			return
		}
		r.set, r.read = set, now
	}
	w.Header().Set("Content-Type", "application/jwk-set+json")
	_, _ = w.Write(r.set)
}

// answer writes v, which may hold a secret, so nothing on the way keeps it.
func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

var errBody = errors.New("the body is no enrolment in JSON")

// unread is why a body could not be read.
func unread(err error) error {
	if large := (*http.MaxBytesError)(nil); errors.As(err, &large) {
		return large
	}
	return errBody
}

// refuse answers err. The client is told what it can act on, and the log what it cannot.
func (r *row) refuse(w http.ResponseWriter, req *http.Request, err error) {
	code, says := http.StatusServiceUnavailable, "the request cannot be answered now"
	var rotating *tokens.RotatingError
	var large *http.MaxBytesError
	switch {
	case errors.Is(err, tokens.ErrRefused):
		w.Header().Set("WWW-Authenticate", "Bearer")
		code, says = http.StatusUnauthorized, "the credential is refused"
	case errors.Is(err, tokens.ErrAddress):
		code, says = http.StatusForbidden, "the token may not be used from this address"
	case errors.Is(err, tokens.ErrSpent):
		code, says = http.StatusConflict, "the token has no use left"
	case errors.As(err, &rotating):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rotating.RetryAfter.Seconds()))))
		code, says = http.StatusConflict, "a rotation of this agent is under way: both of its secrets are in use"
	case errors.As(err, &large):
		code, says = http.StatusRequestEntityTooLarge, "the body is too large"
	case errors.Is(err, fleet.ErrInvalid), errors.Is(err, tokens.ErrInvalid), errors.Is(err, errBody), errors.Is(err, errNoRelease):
		code, says = http.StatusBadRequest, err.Error() // of the facts that the caller sent
	default:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		if req.Context().Err() == nil { // or the client left
			r.log.WarnContext(req.Context(), "a request of an agent cannot be answered now", "path", req.URL.Path, "error", err)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, says, code)
}

// version is the pin of the register entry agent, whose evidence has the four sums below. A move
// changes both, and with them the pin of the parser (ADR-068 decision 24).
const version = "1.21.3"

// release is the package of the agent that a host installs. The host checks what it fetched, from
// upstream or from a mirror of its operator, against the sum (04-c3-agent-fleet-gateway.md section
// 2.2 pkg).
type release struct {
	Version string `json:"version"`
	Format  string `json:"format"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

var errNoRelease = errors.New("no package of the agent is pinned for this host")

// releaseFor returns the package for a host with the facts, whose distro is <ID>-<VERSION_ID> of its
// os-release (ADR-068 decision 21). An id that is on no list is taken for one of the deb family,
// the larger of the two; the installer says so where the host has no dpkg.
func releaseFor(f fleet.EnrolFacts) (*release, error) {
	format := "deb"
	if id, _, _ := strings.Cut(f.Distro, "-"); slices.Contains([]string{"almalinux", "amzn", "azurelinux", "centos", "fedora", "mariner", "ol", "opensuse", "rhel", "rocky", "sled", "sles"}, id) {
		format = "rpm"
	}
	sum := ""
	switch f.OS + " " + f.Arch + " " + format {
	case "linux amd64 deb":
		sum = "dbbd705de8ab37dec0cbd6361a3fc7e754d6b2854b57ce672a83e6366199ba73"
	case "linux arm64 deb":
		sum = "5e33ee3e0a62dd23564bf98fb8620ef537f870b1750e76866af5c98c0f5229e3"
	case "linux amd64 rpm":
		sum = "6c22d473950c5fdfb4b0b5df3a9d06107eb1022324ebcbd358c2d08c5981881c"
	case "linux arm64 rpm":
		sum = "e63282e694c75ab72ed1af62239787c1b5502975488fbc33ddf4fb0cb0ea30d3"
	default:
		return nil, fmt.Errorf("%w: %.40q on %.40q", errNoRelease, f.OS, f.Arch)
	}
	return &release{version, format, fmt.Sprintf("https://github.com/grafana/alloy/releases/download/v%s/alloy-%[1]s-1.%s.%s", version, f.Arch, format), sum}, nil
}
