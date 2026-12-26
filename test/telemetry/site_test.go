// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/dist"
	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
	"github.com/mutex-solutions/aiops-platform/sdk/def/gateway/v0/conformance"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
)

const (
	repo    = "../.."
	compose = repo + "/deploy/compose"
)

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	if released.dir != "" {
		_ = os.RemoveAll(released.dir)
	}
	os.Exit(code)
}

// released holds the two commands of the release, cmd/aiops and cmd/aiopsctl, built once.
var released struct {
	sync.Once
	dir string
	err error
}

func command(t testing.TB, name string) string {
	t.Helper()
	released.Do(func() {
		if released.dir, released.err = os.MkdirTemp("", "aiops-release-"); released.err != nil {
			return
		}
		out, err := exec.Command("go", slices.Concat([]string{"build"}, plugingen.BuildFlags, []string{"-o", released.dir + "/",
			"github.com/mutex-solutions/aiops-platform/cmd/aiops", "github.com/mutex-solutions/aiops-platform/cmd/aiopsctl"})...).CombinedOutput()
		if err != nil {
			released.err = fmt.Errorf("go build of the release: %w\n%s", err, out)
		}
	})
	if released.err != nil {
		t.Fatal(released.err)
	}
	return filepath.Join(released.dir, name)
}

// pinned is a program that the Makefile fetches by its SHA-256 and names in variable.
func pinned(t testing.TB, variable string) string {
	t.Helper()
	p := os.Getenv(variable)
	if p == "" {
		t.Skipf("%s is unset; make s7-exit-host and make token-load set it to the pinned program", variable)
	}
	return p
}

// site is the site of the dev compose on one host with no container runtime: the release on the
// profile dev, with the files that prepare.sh writes and the patch of the compose file, behind the
// pinned gateway proxy. Four recording servers stand in for the stores. The addresses are of the
// loopback interface, since the names of the compose file resolve in its networks alone.
type site struct {
	testing.TB
	p      *harness.Proc
	db     *sqlfake.Bundle
	stores *recorder
	o      *harness.Operators
	state  string // the state directory of prepare.sh
	edge   string // the address that agents have
	api    string // that of the public listener
	client *http.Client
	began  time.Time
	proxy  *supervised
}

// port is a free one. The system may give it away before it is used, which fails the boot.
func port(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

// newSite starts one. more is a patch behind that of the compose file, and the gateway starts late
// behind the kernel.
func newSite(t testing.TB, more string, late time.Duration) *site {
	t.Helper()
	proxy := pinned(t, "AIOPS_GATEWAY_BIN")
	dsn, s3 := os.Getenv("AIOPS_TEST_DSN"), os.Getenv("AIOPS_TEST_S3")
	if dsn == "" || s3 == "" {
		t.Skip("AIOPS_TEST_DSN or AIOPS_TEST_S3 is unset: the exit runs on the real stores of the kernel")
	}
	dir, err := os.MkdirTemp("", "aiops-exit-") // t.TempDir may hold a sign that prepare.sh refuses
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	public, internal, api, edge := port(t), port(t), port(t), port(t)
	s := &site{TB: t, db: sqlfake.New(t), stores: newRecorder(t), o: harness.NewOperators(t), state: filepath.Join(dir, "state"),
		edge: "https://127.0.0.1:" + public, api: "http://127.0.0.1:" + api}
	if err := smokeboot.ApplyBootstrap(t.Context(), s.db.DSN, s.db.RolePrefix); err != nil {
		t.Fatal(err)
	}

	// The state directory is that of prepare.sh. The logins of the database are of this run, and
	// the kernel has a certificate for the loopback address, where that of the script names kernel.
	home, bootstrap := filepath.Join(dir, "home"), filepath.Join(dir, "bootstrap.sql")
	s.must(os.Mkdir(home, 0o700), os.WriteFile(bootstrap, nil, 0o600))
	prepare := exec.CommandContext(t.Context(), "sh", compose+"/prepare.sh", "--home", home, "--state", s.state, "--bootstrap", bootstrap,
		"--image", "registry.invalid/aiops@sha256:"+strings.Repeat("0", 64), "--edge-host", "127.0.0.1")
	prepare.Env = append(os.Environ(), "AIOPS_EDGE_PORT="+public)
	if out, err := prepare.CombinedOutput(); err != nil {
		t.Fatalf("prepare.sh: %v\n%s", err, out)
	}
	files, err := smokeboot.Refs(s.db.DSN, s.db.RolePrefix, s3)
	s.must(err)
	for _, store := range []string{"metrics-query-url", "logs-query-url", "traces-query-url"} {
		delete(files, store) // prepare.sh wrote them, for the gateway
	}
	authority := conformance.NewAuthority(t)
	pair := authority.Issue(t, "127.0.0.1", 24*time.Hour)
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	s.must(err)
	files["edge-cert"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	files["edge-key"] = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	for name, data := range files {
		s.must(os.WriteFile(filepath.Join(s.state, "refs", name), data, 0o600))
	}
	s.must(os.WriteFile(filepath.Join(s.state, "tls", "edge-ca.pem"), authority.PEM(), 0o600))
	s.trust(filepath.Join(s.state, "tls", "ca.pem"))

	// The patch is that of the compose file, with the addresses of this host in place of its own.
	b, err := os.ReadFile(filepath.Join(s.state, "patch", "aiops.patch.yml"))
	s.must(err)
	host := strings.TrimPrefix
	renderer, err := json.Marshal(map[string]any{"ca": "${file:gateway-ca}", "dir": filepath.Join(s.state, "gateway"), "admin": 0,
		"listen":   map[string]any{"public": "127.0.0.1:" + public, "internal": "127.0.0.1:" + internal},
		"tls":      map[string]any{"cert": s.state + "/tls/cert.pem", "key": s.state + "/tls/key.pem", "edgeAuthority": s.state + "/tls/edge-ca.pem"},
		"replicas": []string{"127.0.0.1:" + internal},
		"upstreams": map[string]string{"kernel-edge": "127.0.0.1:" + edge, "metrics-store": host(s.stores.srv["metrics-store"].URL, "http://"),
			"logs-store": host(s.stores.srv["logs-store"].URL, "http://"), "traces-store": host(s.stores.srv["traces-store"].URL, "http://"),
			"traces-store.distributor": host(s.stores.srv["traces-store.distributor"].URL, "http://"), "profiles-store": host(s.stores.srv["profiles-store"].URL, "http://")}})
	s.must(err)
	patch := string(b)
	for old, now := range map[string]string{
		"0.0.0.0:8080": "127.0.0.1:" + api, "kernel-admin:8081": "127.0.0.1:0", "0.0.0.0:8082": "127.0.0.1:" + edge,
		"https://gateway:8444": "https://127.0.0.1:" + internal,
		`{id: gateway-renderer, config: {ca: "${file:gateway-ca}"}}`: "{id: gateway-renderer, config: " + string(renderer) + "}",
	} {
		if strings.Count(patch, old) != 1 {
			t.Fatalf("the patch of the compose file has %d times %q, want one", strings.Count(patch, old), old)
		}
		patch = strings.Replace(patch, old, now, 1)
	}
	patch += fmt.Sprintf(`- {id: sql-postgres, config: {dsn: "${file:sql-runtime-dsn}", rolePrefix: %[1]s}}
- {id: sql-platform, config: {platformDsn: "${file:sql-platform-dsn}", migrationDsn: "${file:sql-migration-dsn}", roleAdminDsn: "${file:sql-role-admin-dsn}", rolePrefix: %[1]s}}
- {id: durable, config: {rolePrefix: %[1]s}}
- {id: tenant-directory, config: {admins: [{subject: %[2]q, role: tenant-admin}]}}
- insert:
    - {id: operators, plugin: aiops/identity-oidc, roles: [api], config: {issuer: %[3]q, audience: aiops, tenant: default}}
`, s.db.RolePrefix, s.o.Subject("default", "ann"), strings.TrimSuffix(s.o.Subject("default", ""), "#")) + more
	at := filepath.Join(dir, "aiops.patch.yml")
	s.must(os.WriteFile(at, []byte(patch), 0o600))

	_, signed, _, err := dist.Load()
	s.must(err)
	bin := command(t, "aiops")
	s.began = time.Now()
	s.p, err = harness.Start(t, bin, harness.Options{Profile: "dev", Signed: signed, Context: t.Context(), Limits: harness.ReleaseLimits,
		RefsDir: filepath.Join(s.state, "refs"), Patches: []string{at},
		Install: func(home string) error { // aiopsctl runs on the same home, with the commands of a site that has aiops-stack
			p := filepath.Join(home, "profiles", "cli")
			if err := os.MkdirAll(p, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(p, "profile.yaml"), []byte("bundles: [aiops-core, aiops-cli, aiops-stack-cli]\n"), 0o600)
		}})
	s.must(err)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the output of the kernel:\n%s", tail(s.p.Output(), 40000))
		}
		s.p.Release()
	})
	s.proxy = supervise(t, "gateway", func() *exec.Cmd {
		time.Sleep(late - time.Since(s.began))
		return exec.Command(proxy, "-c", filepath.Join(s.state, "gateway", "bootstrap.json"), "--drain-strategy", "immediate", "--drain-time-s", "300",
			"--reject-unknown-dynamic-fields", "--concurrency", "2", "--disable-hot-restart", "--log-level", "warning")
	})
	return s
}

func (s *site) must(errs ...error) {
	s.Helper()
	for _, err := range errs {
		if err != nil {
			s.Fatal(err)
		}
	}
}

// trust makes the client of an application on a host that trusts the authority of the site.
func (s *site) trust(file string) {
	s.Helper()
	b, err := os.ReadFile(file)
	s.must(err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(b) {
		s.Fatalf("%s holds no certificate", file)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, MaxIdleConnsPerHost: 64}
	s.Cleanup(transport.CloseIdleConnections)
	s.client = &http.Client{Transport: transport, Timeout: 30 * time.Second}
}

func tail(s string, n int) string {
	if len(s) > n {
		return "...\n" + s[len(s)-n:]
	}
	return s
}

// supervised is a program that is started again each time it ends, as a container with
// restart: unless-stopped is: after 100 ms, and twice as long each time up to a minute, from the
// beginning again once it has run for ten seconds.
type supervised struct {
	mu     sync.Mutex
	starts []time.Time
	log    bytes.Buffer
	pid    int
}

func (p *supervised) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.log.Write(b)
}

func (p *supervised) output() string { p.mu.Lock(); defer p.mu.Unlock(); return p.log.String() }

// state returns how often the program was started and the id of the process that runs.
func (p *supervised) state() (starts, pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.starts), p.pid
}

// supervise runs the command that next returns until the test ends. The first start waits for it.
func supervise(t testing.TB, name string, next func() *exec.Cmd) *supervised {
	t.Helper()
	p := &supervised{}
	ctx, end := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		pause := 100 * time.Millisecond
		for ctx.Err() == nil {
			cmd := next()
			cmd.Stdout, cmd.Stderr = p, p
			cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
			runtime.LockOSThread() // the signal is for the end of the thread that starts it
			began := time.Now()
			if err := cmd.Start(); err != nil {
				t.Errorf("start of %s: %v", name, err)
				return
			}
			p.mu.Lock()
			p.starts, p.pid = append(p.starts, began), cmd.Process.Pid
			p.mu.Unlock()
			ended := make(chan struct{})
			go func() { _ = cmd.Wait(); close(ended) }()
			select {
			case <-ended:
			case <-ctx.Done():
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-ended:
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				<-ended
			}
			if time.Since(began) >= 10*time.Second {
				pause = 100 * time.Millisecond
			}
			select {
			case <-time.After(pause):
			case <-ctx.Done():
			}
			pause = min(2*pause, time.Minute)
		}
	}()
	t.Cleanup(func() {
		end()
		<-done
		if t.Failed() {
			t.Logf("the log of %s:\n%s", name, tail(p.output(), 20000))
		}
	})
	return p
}

// until waits until query gives want, and returns when it did.
func (s *site) until(bound time.Duration, what, query string, want ...string) time.Duration {
	s.Helper()
	var got []string
	var err error
	for end := time.Now().Add(bound); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if got, err = smokeboot.Column(s.Context(), s.db, query); err == nil && slices.Equal(got, want) {
			return time.Since(s.began)
		}
		select {
		case <-s.p.Exited():
			s.Fatalf("%s: the kernel ended with %d", what, s.p.Code())
		default:
		}
	}
	s.Fatalf("%s: the database holds %q, %v after %s; want %q", what, got, err, bound, want)
	return 0
}

func (s *site) column(query string) []string {
	s.Helper()
	got, err := smokeboot.Column(s.Context(), s.db, query)
	s.must(err)
	return got
}

// ctl runs aiopsctl of the release as the operator ann, for t, and returns what it prints.
func (s *site) ctl(t testing.TB, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), command(t, "aiopsctl"), args...)
	cmd.Env = append(os.Environ(), "AIOPS_HOME="+s.p.Home, "AIOPS_API_URL="+s.api, "AIOPS_API_TOKEN="+s.o.Token("default", "ann"))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("aiopsctl %s: %v\n%s", strings.Join(args, " "), err, errOut.String())
	}
	return strings.TrimSpace(out.String())
}

// token asks the token endpoint behind the gateway as the client id.
func (s *site) token(id, secret, scope string) (string, int, error) {
	req, err := http.NewRequestWithContext(s.Context(), http.MethodPost, s.edge+"/oauth2/token",
		strings.NewReader(url.Values{"grant_type": {"client_credentials"}, "scope": {scope}}.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer res.Body.Close()
	var answer struct {
		Token string `json:"access_token"`
	}
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode == http.StatusOK {
		err = json.Unmarshal(b, &answer)
	}
	return answer.Token, res.StatusCode, err
}

// waiting returns the rows of the site that are not ACTIVE, each with what it waits for.
func (s *site) waiting() map[string][]string {
	out := map[string][]string{}
	for _, r := range s.p.Snap().Status.Rows {
		if r.State != "ACTIVE" {
			out[r.ID+" "+r.State] = r.WaitsFor
		}
	}
	return out
}
