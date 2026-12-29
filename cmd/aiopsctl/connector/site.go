// SPDX-License-Identifier: Apache-2.0

package connector

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/boot"
	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	"github.com/mutex-solutions/aiops-platform/internal/serve"
	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	incidents "github.com/mutex-solutions/aiops-platform/sdk/def/incidents/v0"
	tools "github.com/mutex-solutions/aiops-platform/sdk/def/tools/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

// loopback is what the dialer of the site refuses: every address that is none of this host, so that a
// replay reaches nothing else whatever a pack names (08-profiles-roadmap-adrs.md section 5, "Fixtures
// replay by default").
var loopback = []string{"0.0.0.0/2", "64.0.0.0/3", "96.0.0.0/4", "112.0.0.0/5", "120.0.0.0/6", "124.0.0.0/7", "126.0.0.0/8", "128.0.0.0/1",
	"2000::/3", "4000::/2", "8000::/1"}

// defaults are the rows of the default pack that read a store.
var defaults = []string{"metrics-query-http", "logs-query-http", "tool-metrics-query", "tool-logs-query", "tool-traces-query"}

// site is a server of this binary on a home, a database and an issuer of its own.
type site struct {
	dir    string
	db     *sqlfake.Bundle
	far    *far
	key    *rsa.PrivateKey // of the issuer
	local  *http.Server    // the issuer and the far end
	client *http.Client
	out    *output
	stop   chan os.Signal
	ended  chan int
	tools  atomic.Pointer[tools.Registry]

	patience  time.Duration // of until
	published bool
}

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *output) String() string              { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

func (s *site) home() string { return filepath.Join(s.dir, "home") }

// person is who asks the site as its one user, and issuer who vouches for him.
const person = "scenario"

func (s *site) issuer() string { return s.far.url + "/issuer" }

// start boots the profile with the pack p. What it made is removed where it fails.
func start(ctx context.Context, q Request, p *pack) (s *site, err error) {
	server := q.Site
	// A replay is a new boot, not a restart of the command's rows or of another replay.
	if fresh := server.Registry.NewModules; fresh != nil {
		if server.Registry.Modules, err = fresh(); err != nil {
			return nil, fmt.Errorf("connector scenario: module table: %w", err)
		}
	}
	s = &site{patience: bound, far: &far{p: p}, out: &output{}, stop: make(chan os.Signal, 1), ended: make(chan int, 1), client: &http.Client{Timeout: 30 * time.Second}}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.clean())
		}
	}()
	if s.dir, err = os.MkdirTemp("", "aiopsctl-scenario-"); err != nil {
		return s, err
	}
	if err = s.preparePack(ctx, &server, p); err != nil {
		return s, err
	}
	if s.key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		return s, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return s, err
	}
	s.far.url = "http://" + l.Addr().String()
	s.local = &http.Server{Handler: s.routes(), ReadHeaderTimeout: time.Minute}
	go func() { _ = s.local.Serve(l) }()
	if s.db, err = sqlfake.Open(ctx, sqlfake.WithEnv(func(string) string { return q.DSN })); err != nil {
		return s, fmt.Errorf("connector scenario: PostgreSQL test store: %w", err)
	}
	if err = smokeboot.ApplyBootstrap(ctx, s.db.DSN, s.db.RolePrefix); err != nil {
		return s, err
	}
	if err = s.configure(p); err != nil {
		return s, err
	}
	server.Kernel = s.probe
	go func() {
		// The server gets no variable of the environment: a pack is replayed the same everywhere.
		s.ended <- serve.Run(context.WithoutCancel(ctx), "aiops", serve.Env{Args: []string{"--profile", Profile, "--home", s.home(), "--refs-dir", filepath.Join(s.dir, "refs")},
			Getenv: func(string) string { return "" }, Stdin: strings.NewReader(""), Stdout: s.out, Stderr: s.out, Signals: s.stop}, server)
	}()
	return s, nil
}

// probe looks at the registry of the tools from within, since no route says which are there.
func (s *site) probe(root *kernel.Root, _ string) func() {
	f := root.Plugin(kernel.Define(kernel.Plugin{ID: "aiopsctl/scenario", Inject: []kernel.Dep{kernel.Need(tools.Key)}, Apply: func(c *kernel.Context, _ any) error {
		reg := tools.Key.Of(c)
		s.tools.Store(&reg)
		c.Defer("the registry of the tools", func(context.Context) error { s.tools.CompareAndSwap(&reg, nil); return nil })
		return nil
	}}), nil)
	_ = f
	return nil
}

func (s *site) routes() http.Handler {
	say := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /issuer/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		say(w, map[string]any{"issuer": s.issuer(), "jwks_uri": s.issuer() + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /issuer/keys", func(w http.ResponseWriter, _ *http.Request) {
		say(w, map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": person, "use": "sig", "alg": "RS256",
			"n": segment(s.key.N.Bytes()), "e": segment(big.NewInt(int64(s.key.E)).Bytes())}}})
	})
	mux.Handle("/", s.far)
	return mux
}

func segment(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// token is what the issuer gives the person.
func (s *site) token() (string, error) {
	now := time.Now()
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": person, "typ": "JWT"})
	body, _ := json.Marshal(map[string]any{"iss": s.issuer(), "sub": person, "aud": "aiops", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	text := segment(head) + "." + segment(body)
	sum := sha256.Sum256([]byte(text))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	return text + "." + segment(sig), err
}

// preparePack sets up the replay home before starting any store or listener.
func (s *site) preparePack(ctx context.Context, d *serve.Distribution, p *pack) error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return err
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	sum := sha256.Sum256(der)
	id := base64.StdEncoding.EncodeToString(sum[:])
	// As plugin smoke does: boot takes the word of dist use, which this home never ran (ADR-020 decisions
	// 10 and 12).
	trust := "distributions:\n  - key: |\n      " + strings.ReplaceAll(strings.TrimSpace(string(pub)), "\n", "\n      ") + "\n"
	signed := digest(d.Signed)
	out := map[string][]byte{
		"home/verified/current": []byte(signed + "\n"),
		"home/verified/" + strings.Replace(signed, ":", "-", 1) + "/record.yaml": fmt.Appendf(nil, "kind: distribution\ndigest: %s\nsigner: %s\n", signed, id),
	}
	owner, _, _ := strings.Cut(p.id, "/")
	reserved := owner == "aiops" || owner == "contrib"
	if p.id != "" && !reserved {
		trust += "allowUnsigned: [" + p.id + "]\n"
	}
	out["home/trust.yaml"] = []byte(trust)
	if p.id == "" {
		return s.write(out)
	}
	var profile struct{ Bundles []string }
	b, err := fs.ReadFile(d.Shipped, "profiles/"+Profile+"/profile.yaml")
	if err == nil {
		err = yaml.Unmarshal(b, &profile)
	}
	if err != nil {
		return fmt.Errorf("this binary ships no profile %s: %w", Profile, err)
	}
	out["home/profiles/"+Profile+"/profile.yaml"] = fmt.Appendf(nil, "bundles: %s\n", shown(append(profile.Bundles, p.id)))
	if err := s.write(out); err != nil {
		return err
	}
	s.published, err = operations.KeepReplay(ctx, s.home(), Profile)
	if err != nil || s.published {
		return err
	}
	if owner != "contrib" {
		return s.keepDraft(ctx, *d, p, nil)
	}
	// A draft has no release signature yet. This key belongs to this home alone.
	d.Release = &boot.Release{Key: pub, KeyID: id}
	return s.keepDraft(ctx, *d, p, k)
}

func digest(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// keepDraft gives boot a statement for the suites of this binary and the scenario about to run.
func (s *site) keepDraft(ctx context.Context, d serve.Distribution, p *pack, key *ecdsa.PrivateKey) error {
	var m struct {
		Version  string
		Requires struct{ Definitions map[string][]string }
	}
	if err := yaml.Unmarshal(p.manifest, &m); err != nil {
		return err
	}
	dist, err := boot.ReadDistribution("the signed manifest of this binary", d.Signed)
	if err != nil {
		return err
	}
	defs := map[string]any{}
	for name, versions := range m.Requires.Definitions {
		if len(versions) == 0 {
			continue
		}
		of := map[string]any{"version": versions[len(versions)-1]}
		for _, served := range dist.Serves.Definitions[name] {
			of["suite"], of["halves"] = served.Suite, []string{"obligations"}
		}
		defs[name] = of
	}
	return operations.KeepReplayDraft(ctx, s.home(), Profile, p.dir, p.id, m.Version, func(hex string) []byte {
		return []byte(shown(map[string]any{"_type": "https://in-toto.io/Statement/v1",
			"subject":       []any{map[string]any{"name": p.id + "@" + m.Version, "digest": map[string]string{"sha256": hex}}},
			"predicateType": boot.AttestationType,
			"predicate":     map[string]any{"definitions": defs, "scenario": map[string]any{"name": Name, "version": 1, "halves": []string{Half}}}}))
	}, key)
}

func (s *site) configure(p *pack) error {
	refs, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, "http://scenario:scenario@127.0.0.1:9/scenario") // no step needs an object
	if err != nil {
		return err
	}
	layer, err := s.layer(p)
	if err != nil {
		return err
	}
	out := map[string][]byte{"home/profiles/" + Profile + "/aiops.patch.yml": layer}
	for name, data := range refs {
		out["refs/"+name] = data
	}
	return s.write(out)
}

func (s *site) write(files map[string][]byte) error {
	for name, data := range files {
		f := filepath.Join(s.dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o700), os.WriteFile(f, data, 0o600)); err != nil {
			return err
		}
	}
	return nil
}

// layer is what the operator of the site writes (07-c4-plugin-sdk.md section 7.1): the stores, one issuer
// and one person, the replaying model, and either the rows of the pack, each with what it reaches in
// place of the default pack, or the rows of that one with a recorded store behind them.
func (s *site) layer(p *pack) ([]byte, error) {
	type item = map[string]any
	set := func(id string, config any) item { return item{"id": id, "config": config} }
	prefix := s.db.RolePrefix
	items := []item{
		set("sql-postgres", item{"dsn": "${file:sql-runtime-dsn}", "rolePrefix": prefix}),
		set("sql-platform", item{"platformDsn": "${file:sql-platform-dsn}", "migrationDsn": "${file:sql-migration-dsn}", "roleAdminDsn": "${file:sql-role-admin-dsn}", "rolePrefix": prefix}),
		set("durable", item{"rolePrefix": prefix}),
		set("http-server", item{"listen": item{"public": "127.0.0.1:0", "internal": "127.0.0.1:0", "edge": "127.0.0.1:0"}}),
		set("dialer-guarded", item{"refuse": loopback}),
		set("tenant-directory", item{"admins": []item{{"subject": s.issuer() + "#" + person, "role": "tenant-admin"}, {"subject": s.issuer() + "#" + person, "role": "operator"}}}),
		set("notifier-webhook", item{"receives": []string{"incidents", "approvals", "digests", "pages"}, "url": s.far.url + "/notices"}),
		set("llm-gateway", item{"models": []item{{"alias": "default", "provider": "replay", "model": "recorded", "contextTokens": 32768, "outputTokens": 4096,
			"price": item{"inputPerMillion": "0", "cachedInputPerMillion": "0", "outputPerMillion": "0"}}}}),
		{"insert": []item{
			{"id": "scenario-operators", "plugin": "aiops/identity-oidc", "roles": []string{"edge", "api", "worker"}, "config": item{"issuer": s.issuer(), "audience": "aiops", "tenant": "default"}},
			{"id": "scenario-model", "plugin": "aiops/llm-provider-replay", "roles": []string{"api", "worker"}, "config": item{"name": "replay", "cassettes": []string{filepath.Join(p.fixtures, CassetteFile)}}},
		}},
	}
	if p.id == "" {
		items = append(items, set("metrics-query-http", item{"endpoint": s.far.url}), set("logs-query-http", item{"endpoint": s.far.url}))
		for _, id := range defaults[2:] {
			if !slices.Contains(p.offered(), id) {
				items = append(items, item{"id": id, "enabled": false})
			}
		}
	} else {
		for _, id := range defaults {
			items = append(items, item{"id": id, "enabled": false})
		}
	}
	for _, r := range p.rows {
		items = append(items, item{"id": p.name + ":" + r.ID, "enabled": true, "config": p.repointed(r, s.far.url)})
	}
	b, err := json.MarshalIndent(items, "", " ") // JSON is YAML
	return b, err
}

// final is an error that no later try mends.
type final struct{ error }

// until tries ok again until it returns nil or a final error, the server ends, or the bound is over, and
// returns the last error of ok.
func (s *site) until(ctx context.Context, ok func() error) error {
	for end := time.Now().Add(s.patience); ; {
		err := ok()
		if err == nil || errors.As(err, new(final)) {
			return err
		}
		select {
		case code := <-s.ended:
			s.ended <- code
			return fmt.Errorf("%w; the server ended with %d", err, code)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(end) {
			return fmt.Errorf("not within %s: %w", s.patience, err)
		}
	}
}

// ready waits until the site is, with the rows of the pack ACTIVE and its tools in the registry, for
// which it keeps the secrets that they name.
func (s *site) ready(ctx context.Context, p *pack) error {
	need := []string{"signal-core", "casefile", "paging", "context-pack", "rca-contract", "agent-runs", "harness-native", "llm-gateway", "scenario-model", "scenario-operators", "admin-api", "tools"}
	for _, r := range p.rows {
		need = append(need, p.name+":"+r.ID)
	}
	if p.id == "" {
		need = append(need, p.offered()...)
	}
	if err := s.until(ctx, func() error { return s.active(p, need) }); err != nil {
		return err
	}
	for _, r := range p.rows {
		auth, _ := r.Config["auth"].(map[string]any)
		if name, _ := auth["secret"].(string); name != "" && r.Plugin == toolPlugin {
			if err := s.until(ctx, func() error {
				return s.ask(ctx, "PUT /v1/admin/secrets/"+url.PathEscape(p.id)+"/"+url.PathEscape(name), []byte(Credential), http.StatusNoContent, nil)
			}); err != nil {
				return err
			}
		}
	}
	return s.until(ctx, func() error {
		reg := s.tools.Load()
		if why := s.said(`msg="tracked goroutine failed"`); strings.Contains(why, "plugin="+toolPlugin+" ") {
			return final{errors.New("a row of the pack fails: " + why)} // its server gave it another list
		}
		if reg == nil {
			return errors.New("the registry of the tools is not there")
		}
		var not []string
		for _, name := range p.offered() {
			if !slices.ContainsFunc((*reg).Inventory(), func(r tools.Registration) bool { return r.Name == name }) {
				not = append(not, name)
			}
		}
		if len(not) > 0 {
			return fmt.Errorf("the pack does not register the tools %q", not)
		}
		return nil
	})
}

// active returns nil once the profile runs, is ready and has each row of need ACTIVE. A row of the pack that is
// FAILED, or that the gate took out, ends the wait.
func (s *site) active(p *pack, need []string) error {
	var st serve.Status
	b, err := os.ReadFile(filepath.Join(runfile.Dir(s.home()), serve.StatusFile))
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil || st.Phase != string(boot.PhaseRunning) || !st.Ready {
		return fmt.Errorf("the profile %s is not ready: %s %s", Profile, st.Phase, st.Detail)
	}
	var not []string
	for _, id := range need {
		i := slices.IndexFunc(st.Rows, func(r serve.StatusRow) bool { return r.ID == id })
		if i < 0 {
			return final{fmt.Errorf("the site has no row %s: %s", id, s.said(id))}
		} else if r := st.Rows[i]; r.State == string(kernel.Failed) && strings.HasPrefix(id, p.name+":") {
			return final{fmt.Errorf("the row %s is %s: %s", id, r.State, s.said(id, toolPlugin))}
		} else if r := st.Rows[i]; r.State != string(kernel.Active) {
			not = append(not, strings.TrimSpace(fmt.Sprintf("the row %s is %s %s", id, r.State, strings.Join(r.WaitsFor, ", "))))
		}
	}
	if len(not) > 0 {
		return errors.New(strings.Join(not, "; "))
	}
	return nil
}

// said is the last line of the server that says what is wrong with one of the names.
func (s *site) said(names ...string) string {
	last := ""
	for line := range strings.Lines(s.out.String()) {
		if (strings.Contains(line, "warning:") || strings.Contains(line, "level=WARN") || strings.Contains(line, "level=ERROR")) &&
			slices.ContainsFunc(names, func(name string) bool { return strings.Contains(line, name) }) {
			last = strings.TrimSpace(line)
		}
	}
	return last
}

// open finds the address of the public listener, the last one that opened.
var open = regexp.MustCompile(`http listener open.*listener=public.*?(127\.0\.0\.1:\d+)`)

// ask makes the request "METHOD /path" as the person of the site, which has to be answered with code, and
// reads the answer into to.
func (s *site) ask(ctx context.Context, route string, body []byte, code int, to any) error {
	token, err := s.token()
	if err != nil {
		return err
	}
	return s.request(ctx, route, token, body, code, to)
}

func (s *site) request(ctx context.Context, route, token string, body []byte, code int, to any) error {
	method, at, _ := strings.Cut(route, " ")
	base, client := "", s.client
	if strings.HasPrefix(at, "/v1/admin/") {
		var admin httpdef.Admin
		b, err := os.ReadFile(filepath.Join(runfile.Dir(s.home()), httpdef.AdminFile))
		if err == nil {
			err = json.Unmarshal(b, &admin)
		}
		if err != nil {
			return fmt.Errorf("the site has no internal listener: %w", err)
		}
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(admin.Certificate))
		base = "https://127.0.0.1:" + strconv.Itoa(admin.Port)
		client = &http.Client{Timeout: s.client.Timeout, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots}}}
	} else if m := open.FindAllStringSubmatch(s.out.String(), -1); m != nil {
		base = "http://" + m[len(m)-1][1]
	} else {
		return errors.New("the site has no public listener")
	}
	q, err := http.NewRequestWithContext(ctx, method, base+at, bytes.NewReader(body))
	if err != nil {
		return err
	}
	q.Header.Set("Authorization", "Bearer "+token)
	q.Header.Set("Content-Type", "application/json")
	res, err := client.Do(q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode != code {
		err = fmt.Errorf("%s is answered %d %s", route, res.StatusCode, bytes.TrimSpace(b))
	}
	if err == nil && to != nil {
		err = json.Unmarshal(b, to)
	}
	return err
}

// sender makes the token of the sender.
func (s *site) sender(ctx context.Context) (string, error) {
	var made struct{ Token string }
	err := s.until(ctx, func() error {
		return s.ask(ctx, "POST /v1/admin/signals/tokens", []byte(`{"name":"scenario"}`), http.StatusCreated, &made)
	})
	return made.Token, err
}

// post sends a payload as its sender does.
func (s *site) post(ctx context.Context, at, token string, payload []byte) error {
	return s.request(ctx, "POST "+at, token, payload, http.StatusOK, nil)
}

func (s *site) incidents(ctx context.Context) ([]incidents.Record, error) {
	var page struct{ Incidents []incidents.Record }
	err := s.ask(ctx, "GET /v1/incidents", nil, http.StatusOK, &page)
	return page.Incidents, err
}

func (s *site) timeline(ctx context.Context, id string) ([]incidents.Entry, error) {
	var page struct{ Entries []incidents.Entry }
	err := s.ask(ctx, "GET /v1/incidents/"+id+"/timeline", nil, http.StatusOK, &page)
	return page.Entries, err
}

func (s *site) column(ctx context.Context, query string) ([]string, error) {
	return smokeboot.Column(ctx, s.db, query)
}

// refused is what the site says of a payload that it did not take, for a step that waited in vain.
func (s *site) refused(ctx context.Context) string {
	why, err := s.column(context.WithoutCancel(ctx), "SELECT row_id || ' ' || status || ' ' || reason FROM signal_core.raw_group ORDER BY received_at")
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("the payloads are %q", why)
}

// end stops the server, which has to end well, and removes what the site made.
func (s *site) end() error {
	var err error
	s.stop <- syscall.SIGTERM
	select {
	case code := <-s.ended:
		if code != boot.ExitOK {
			err = fmt.Errorf("site: the server ends with %d", code)
		}
	case <-time.After(bound):
		// Its home stays: the server still writes there.
		return fmt.Errorf("site: the server does not end within %s", bound)
	}
	return errors.Join(err, s.clean())
}

func (s *site) clean() error {
	var err error
	if s.local != nil {
		err = s.local.Close()
	}
	if s.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err = errors.Join(err, s.db.Close(ctx))
	}
	if s.dir != "" {
		err = errors.Join(err, os.RemoveAll(s.dir))
	}
	return err
}
