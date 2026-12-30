// SPDX-License-Identifier: Apache-2.0

package contrib

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/runfile"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	pluginmanager "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
	"github.com/mutex-solutions/aiops-platform/test/dist/harness"
	"github.com/mutex-solutions/aiops-platform/test/internal/exitenv"
)

// row is a row of aiops-base that no other row waits for, which the operator switches.
const row = "notifier-webhook"

// listens is the address of the public listener, as the layer of a site names it.
var listens = regexp.MustCompile(`public: "[^"]*"`)

// operates holds decisions 9 to 12 of ADR-067 on a site that names no identity issuer, on the
// process of the release: the outcomes of ADR-062 decision 11 that a real process gives, whom the
// kernel takes for the site operator and what that caller may do, and that aiopsctl takes nobody
// else for the kernel. A rejected generation is a step of swapsBlob. The outcomes that need a lost
// connection, a full queue or an operation without end are those of a scripted process
// (plugins/operations/internal/operations, TestARefusalBeforeAnIDIsFinal and what follows it).
func (s *site) operates(t *testing.T, img image) {
	in := func(p string) string { return filepath.Join(s.home, filepath.FromSlash(p)) }
	read := func(p string) string { return string(file(t, s.home, p)) }
	plugin := func(code int, says, verb, row string, more ...string) exitenv.Result {
		t.Helper()
		r := s.ctl(t, img, code, append([]string{"plugin", verb, row, "--profile", profile}, more...)...)
		if !strings.Contains(r.ErrOut, says) {
			t.Errorf("plugin %s %s says %q, want %q", verb, row, r.ErrOut, says)
		}
		return r
	}
	const passed = "result passed, generation "
	runs := func(rows []string) bool { return slices.Contains(rows, row) }
	rests := func(rows []string) bool { return !runs(rows) }
	layer, before := "profiles/"+profile+"/aiops.patch.yml", s.chain(t)

	if out := s.ctl(t, img, 0, "profile", "render", "--profile", profile, "--dump").Out; !strings.Contains(out, "row identity-oidc plugin=aiops/identity-oidc enabled=false ") {
		t.Fatalf("the site has an identity issuer:\n%s", out)
	}

	// passed, and shown.
	plugin(0, passed, "disable", row)
	s.until(t, rests)
	unchanged := func(what string, f func(), rows ...string) {
		t.Helper()
		home, want := exitenv.HomeTree(t, s.home), append(s.chain(t), rows...)
		f()
		if d := exitenv.Changed(home, exitenv.HomeTree(t, s.home)); len(d) > 0 {
			t.Errorf("%s changes %q of the home", what, d)
		}
		if got := s.chain(t); !slices.Equal(got, want) {
			t.Errorf("after %s the audit chain holds %q, want %q", what, got, want)
		}
	}
	// A later layer refuses the switch before any write or submission (ADR-073 decision 21).
	write(t, in("aiops.patch.yml"), []byte("- {id: "+row+", enabled: false}\n"))
	unchanged("a switch the site layer overrides", func() {
		r := plugin(1, "a later layer controls the row", "enable", row, "--connect-wait", "30s")
		if strings.Contains(r.ErrOut, "result ") || runs(s.rows(t)) {
			t.Error("a refused switch submitted a generation or activated the row")
		}
	}, "plugin.enable "+row+" refused")
	if err := os.Remove(in("aiops.patch.yml")); err != nil {
		t.Fatal(err)
	}
	plugin(0, passed, "enable", row)
	s.until(t, runs)
	// rolled back, of the row that carries the request: an address of nobody's machine for a listener.
	kept := read(layer)
	moved := listens.ReplaceAllString(kept, `public: "192.0.2.1:8080"`)
	if moved == kept {
		t.Fatalf("the layer names no public listener:\n%s", kept)
	}
	write(t, in(layer), []byte(moved))
	plugin(1, "result rolled back, generation ", "enable", "http-server")
	write(t, in(layer), []byte(kept))
	s.until(t, runs)
	// refused before there is an id, by the rules of the manager and by the verifier of the kernel,
	// which has the public half of another pair: nothing is written. What the manager refuses is on
	// the audit chain, and what no manager heard is not.
	refused := "plugin.disable identity-site-operator refused"
	unchanged("a disable of the row that lets the operator in", func() { plugin(1, "", "disable", "identity-site-operator") }, refused)
	pub := read("operator/" + wire.SitePubFile)
	_, other, err := wire.NewSiteKey()
	if err != nil {
		t.Fatal(err)
	}
	write(t, in("operator/"+wire.SitePubFile), other)
	unchanged("a request with the key of another site", func() { plugin(1, "401", "disable", row) })
	write(t, in("operator/"+wire.SitePubFile), []byte(pub))

	s.takesNoOtherToken(t, unchanged)

	// operator/ goes, and the next command makes another pair; the pair before is nobody's.
	old := harness.SiteKey(t, s.home)
	if err := os.RemoveAll(in("operator")); err != nil {
		t.Fatal(err)
	}
	if plugin(0, passed, "disable", row); read("operator/"+wire.SitePubFile) == pub {
		t.Error("the pair of the site operator is the one that was removed")
	}
	base, client, audience := harness.Internal(t, s.home)
	if code := s.sends(t, client, base, token(t, old, audience, time.Now()), "/disable"); code != http.StatusUnauthorized {
		t.Errorf("the pair before the removal of operator/ = %d, want 401", code)
	}
	plugin(0, passed, "enable", row)

	// Another process listens on the port that the kernel named, with a certificate of its own: it
	// is not taken for the kernel, hears no request, and the outcome is that of a process that does
	// not answer.
	heard := s.impostor(t)
	plugin(1, "restart-required", "disable", row, "--connect-wait", "2s")
	if got := heard(); got == 0 {
		t.Error("aiopsctl did not dial the port that run/" + httpdef.AdminFile + " names")
	}
	plugin(0, passed, "enable", row)
	s.until(t, runs)

	// A purge needs somebody who approves it, and such a site has nobody (decision 12).
	if r := s.ctl(t, img, 1, "plugin", "purge", "acme/runbooks", "--profile", profile, "--confirm"); !strings.Contains(r.ErrOut, "identity-oidc") {
		t.Errorf("a purge on a site with no issuer says %q", r.ErrOut)
	}

	if l := s.unixListeners(t); len(l) > 0 {
		t.Errorf("the server listens on the Unix sockets %q", l)
	}

	want := append(before, "plugin.disable "+row+" passed", "plugin.enable "+row+" refused", "plugin.enable "+row+" passed", "plugin.enable http-server rolled back", refused,
		"plugin.disable "+row+" passed", "plugin.enable "+row+" passed", "plugin.enable "+row+" passed", "plugin.purge acme/runbooks not-approved")
	if got := s.chain(t); !slices.Equal(got, want) {
		t.Errorf("the audit chain holds the operations\n%q, want\n%q", got, want)
	}

	// not-running: aiopsctl writes the files itself, and the next process runs them.
	s.stop(t)
	if r := plugin(0, "not-running", "disable", row); strings.Contains(r.ErrOut, "result ") {
		t.Errorf("disable with no process: %q", r.ErrOut)
	}
	if s.start(t, img.server); !rests(s.rows(t)) {
		t.Errorf("the next process runs %s", row)
	}
}

// takesNoOtherToken sends the kernel tokens that are not those of its site operator, each 401, and
// those of its site operator where that caller has nothing to ask for.
func (s *site) takesNoOtherToken(t *testing.T, unchanged func(string, func(), ...string)) {
	t.Helper()
	base, client, audience := harness.Internal(t, s.home)
	key := harness.SiteKey(t, s.home)
	other, _, err := wire.NewSiteKey()
	if err != nil {
		t.Fatal(err)
	}
	good := token(t, key, audience, time.Now())
	parts := strings.Split(good, ".")
	for what, tok := range map[string]string{
		"no token":                        "",
		"a token of another key":          token(t, other, audience, time.Now()),
		"a token of another audience":     token(t, key, wire.SiteAudience([]byte("another certificate")), time.Now()),
		"a token past its time":           token(t, key, audience, time.Now().Add(-2*time.Minute)),
		"a token with the algorithm none": base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"aiops-site+jwt"}`)) + "." + parts[1] + ".",
	} {
		unchanged(what, func() {
			if code := s.sends(t, client, base, tok, "/disable"); code != http.StatusUnauthorized {
				t.Errorf("%s = %d, want 401", what, code)
			}
		})
	}
	unchanged("the site operator beyond the plugins", func() {
		for _, route := range []string{"GET /v1/admin/bindings", "GET /v1/admin/platform-users"} {
			if code, text := harness.AskAsSite(t, s.home, route, ""); code != http.StatusForbidden {
				t.Errorf("the site operator asks %s: %d %s, want 403", route, code, text)
			}
		}
		// The approvals are on the public listener.
		for _, route := range []string{"GET /v1/approvals", "POST /v1/approvals/x:decide"} {
			method, path, _ := strings.Cut(route, " ")
			if code := asked(t, http.DefaultClient, method, "http://"+s.public(t)+path, good, `{"vote":"approve","digest":"x"}`); code != http.StatusUnauthorized && code != http.StatusForbidden {
				t.Errorf("the site operator asks %s: %d, want a refusal", route, code)
			}
		}
	})
	if got := s.column(t, "SELECT count(*)::text FROM approval.approval_decision"); !slices.Equal(got, []string{"0"}) {
		t.Errorf("the approvals hold %v decisions", got)
	}
}

func token(t *testing.T, key []byte, audience string, at time.Time) string {
	t.Helper()
	tok, err := wire.SiteToken(key, audience, at)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// sends asks the plugin manager to switch row off, and returns the status.
func (s *site) sends(t *testing.T, client *http.Client, base, tok, route string) int {
	t.Helper()
	return asked(t, client, http.MethodPost, base+pluginmanager.Root+route, tok, `{"row":"`+row+`"}`)
}

func asked(t *testing.T, client *http.Client, method, url, tok, body string) int {
	t.Helper()
	q, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if tok != "" {
		q.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := client.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res.StatusCode
}

// opened finds the address of the public listener in what the server printed.
var opened = regexp.MustCompile(`http listener open.*listener=public.*?127\.0\.0\.1:(\d+)`)

// public is the address of the public listener on this host.
func (s *site) public(t *testing.T) string {
	t.Helper()
	port := s.box.public
	if s.on == nil {
		at := opened.FindAllStringSubmatch(string(file(t, filepath.Dir(s.log), filepath.Base(s.log))), -1)
		if at == nil {
			t.Fatal("the server has not said where its public listener is")
		}
		port = at[len(at)-1][1]
	}
	return "127.0.0.1:" + port
}

// impostor listens on a port with a certificate of its own, and has run/admin.json name that port
// with the certificate of the kernel, as it reads once another process took the port of the kernel.
// What it returns puts the file back and says how many connections came; one that finished its
// handshake fails the test, since a client that goes on may send its token.
func (s *site) impostor(t *testing.T) func() int {
	t.Helper()
	dir := runfile.Dir(s.home)
	kernel := file(t, dir, httpdef.AdminFile)
	var at httpdef.Admin
	if err := json.Unmarshal(kernel, &at); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conf := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	came, read := 0, []byte(nil)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			came++
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			b, _ := io.ReadAll(tls.Server(conn, conf)) // nothing, of a client that knows its kernel
			read = append(read, b...)
			_ = conn.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	at.Port, _ = strconv.Atoi(port)
	b, err := json.Marshal(at)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, httpdef.AdminFile), b)
	return func() int {
		t.Helper()
		write(t, filepath.Join(dir, httpdef.AdminFile), kernel)
		_ = l.Close()
		<-ended
		if len(bytes.TrimSpace(read)) > 0 {
			t.Errorf("aiopsctl sent %d bytes to another process on the port", len(read))
		}
		return came
	}
}

var forwards = regexp.MustCompile(`^/run/user/[0-9]+/libpod/tmp/rootlessport[0-9]+/\.bp\.sock$`)

// unixListeners are the names of the Unix sockets that the server listens on, "" for one without a
// name. A container has a network of its own, whose sockets are all its own but for the one of the
// process that rootless Podman puts there to forward the ports, at a path that no container has; on
// the host they are those that the process holds.
func (s *site) unixListeners(t *testing.T) (names []string) {
	t.Helper()
	proc := "/proc/" + s.pid(t)
	own := map[string]bool{}
	if s.on == nil {
		fds, err := os.ReadDir(proc + "/fd")
		if err != nil {
			t.Fatal(err)
		}
		for _, fd := range fds {
			to, err := os.Readlink(proc + "/fd/" + fd.Name())
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			own[to] = true
		}
	}
	lines := strings.Split(strings.TrimSpace(string(file(t, proc, "net/unix"))), "\n")
	if !strings.HasPrefix(lines[0], "Num") {
		t.Fatalf("%s/net/unix begins with %q", proc, lines[0])
	}
	for _, l := range lines[1:] {
		f := append(strings.Fields(l), "") // Num RefCount Protocol Flags Type St Inode [Path]
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		const accepts = 1 << 16 // __SO_ACCEPTCON
		if flags&accepts != 0 && (s.on != nil && !forwards.MatchString(f[7]) || own["socket:["+f[6]+"]"]) {
			names = append(names, f[7])
		}
	}
	return names
}

// chain are the operations on the audit chain of the platform, each "<action> <object> <outcome>",
// in their order. One that somebody other than the site operator made fails t.
func (s *site) chain(t *testing.T) []string {
	t.Helper()
	const rows = ` FROM audit_chain.audit_event WHERE tenant_id = 'platform' AND action LIKE 'plugin.%'`
	if others := s.column(t, `SELECT DISTINCT actor`+rows+` AND actor NOT LIKE 'aiops-site:%#site-operator'`); len(others) > 0 {
		t.Errorf("%q made operations too", others)
	}
	return s.column(t, `SELECT concat_ws(' ', action, object, detail::jsonb->>'outcome')`+rows+` ORDER BY seq`)
}

func (s *site) column(t *testing.T, sql string) []string {
	t.Helper()
	got, err := smokeboot.Column(t.Context(), s.db, sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return got
}
