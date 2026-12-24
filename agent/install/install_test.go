// SPDX-License-Identifier: Apache-2.0

// Package install_test runs the host installer, the facts hook and the watchdog under
// every POSIX shell of the machine, in a temporary root, against a fake edge that
// speaks the enrol format and stubs of the programs that change a host
// (04-c3-agent-fleet-gateway.md §2.1, §2.2 and §3.1).
package install_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	version   = "1.21.3"
	bootstrap = "aiops-bt.default.boot-0123456789012345678901234567890123456"
	machineID = "0123456789abcdef0123456789abcdef"
)

// tools are the programs that the scripts may run: the PATH of a test holds these alone,
// each behind a wrapper that writes down its arguments, and the stubs of newHost.
var tools = []string{"awk", "cat", "chmod", "cmp", "curl", "cut", "grep", "head", "mkdir",
	"mktemp", "mv", "rm", "rmdir", "sed", "sha256sum", "sync", "tr"}

// eachShell runs body once for each shell of the machine that is a POSIX sh.
func eachShell(t *testing.T, body func(t *testing.T, shell []string)) {
	for _, s := range [][]string{{"sh"}, {"dash"}, {"busybox", "sh"}} {
		p, err := exec.LookPath(s[0])
		if err != nil {
			if s[0] == "sh" {
				t.Fatal(err)
			}
			continue
		}
		t.Run(strings.Join(s, " "), func(t *testing.T) {
			t.Parallel()
			body(t, append([]string{p}, s[1:]...))
		})
	}
}

// edge is the auth routes of the kernel and the package source, over TLS.
type edge struct {
	*httptest.Server
	mu       sync.Mutex
	requests []request
	secrets  []string // each client secret that it issued, in order
	sum      string   // the sum of the answer where it is not that of the package
	version  string
	format   string
	status   int // the answer to an enrol where not 0
	fetched  int
}

type request struct {
	auth string
	body map[string]any
}

func (e *edge) pack() []byte { return []byte("agent package " + e.version + "\n") }

func newEdge(t *testing.T) *edge { return newEdgeOf(t, nil) }

// newEdgeOf returns an edge that shows the certificate cert, or one of its own.
func newEdgeOf(t *testing.T, cert *tls.Certificate) *edge {
	e := &edge{version: version, format: "deb"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/enrol", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		q := request{auth: r.Header.Get("Authorization")}
		if err := json.NewDecoder(r.Body).Decode(&q.body); err != nil {
			t.Errorf("the enrol body is no JSON: %v", err)
		}
		e.requests = append(e.requests, q)
		if e.status != 0 {
			w.WriteHeader(e.status)
			return
		}
		// The machine id and the name of one host match one agent (04 §3.1).
		id := sha256.Sum256(fmt.Append(nil, q.body["machineId"], q.body["hostname"]))
		secret := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("client-secret-number-%011d", len(e.secrets)+1)))
		e.secrets = append(e.secrets, secret)
		sum := e.sum
		if sum == "" {
			s := sha256.Sum256(e.pack())
			sum = hex.EncodeToString(s[:])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"agentId": "default." + hex.EncodeToString(id[:8]), "clientSecret": secret, "edgeUrl": e.URL,
			"package": map[string]string{"version": e.version, "format": e.format, "url": e.URL + "/upstream/agent." + e.format + "?a=1&b=2", "sha256": sum}})
	})
	mux.HandleFunc("GET /upstream/", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if r.URL.RawQuery != "a=1&b=2" {
			t.Errorf("the package was fetched with the query %q", r.URL.RawQuery)
		}
		e.fetched++
		_, _ = w.Write(e.pack())
	})
	e.Server = httptest.NewUnstartedServer(mux)
	if cert != nil {
		e.TLS = &tls.Config{Certificates: []tls.Certificate{*cert}}
	}
	e.StartTLS()
	t.Cleanup(e.Close)
	return e
}

// host is a machine: a root directory, the programs of its PATH and what they were told.
type host struct {
	t               *testing.T
	edge            *edge
	shell           []string
	dir, root, bin  string
	env             []string
	output, argvLog string
}

// certificate is one for host that ends after life, and its own authority.
func certificate(t *testing.T, host string, life time.Duration) *tls.Certificate {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "edge"}, IPAddresses: []net.IP{net.ParseIP(host)},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(life), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

const systemctlStub = `exit "${SYSTEMCTL_STATUS:-0}"`

// The package of the test holds its version; an installed one leaves it, and the default
// configuration of the upstream package, where dpkg and rpm would.
const installStub = `for f; do :; done
v=$(cat "$f") && printf %s "${v#agent package }" > "$AIOPS_ROOT.installed"
[ -e "$AIOPS_ROOT/etc/alloy/config.alloy" ] || { mkdir -p "$AIOPS_ROOT/etc/alloy"; printf 'logging { }\n' > "$AIOPS_ROOT/etc/alloy/config.alloy"; }`

func newHost(t *testing.T, shell []string, e *edge) *host {
	dir := t.TempDir()
	h := &host{t: t, edge: e, shell: shell, dir: dir, root: filepath.Join(dir, "root"), bin: filepath.Join(dir, "bin"), argvLog: filepath.Join(dir, "argv")}
	// The go command keys a cached result on the files that the test itself reads.
	for _, f := range []string{"install.sh", "facts.sh", "watchdog.sh"} {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{h.bin, filepath.Join(dir, "tmp"), filepath.Join(h.root, "etc")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range tools {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		// With the PATH of the test, since what it finds may itself be a wrapper that looks
		// for the program behind it.
		h.program(name, `PATH=$REAL_PATH exec `+p+` "$@"`)
	}
	h.program("systemctl", systemctlStub)
	h.program("id", "echo 0")
	h.program("uname", `case $1 in -s) echo Linux ;; -r) echo 6.8.0-45-generic ;; -m) echo x86_64 ;; -n) echo web-1 ;; esac`)
	h.program("dpkg", installStub)
	h.program("dpkg-query", `[ -e "$AIOPS_ROOT.installed" ] && printf 'install ok installed %s-1' "$(cat "$AIOPS_ROOT.installed")"`)
	h.write("etc/machine-id", machineID+"\n")
	h.write("etc/os-release", "NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n")
	h.write("sys/kernel/btf/vmlinux", "")
	h.write("sys/fs/cgroup/cgroup.controllers", "cpu\n")
	ca := ""
	if e != nil {
		ca = filepath.Join(dir, "ca.pem")
		b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: e.Certificate().Raw})
		if err := os.WriteFile(ca, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.env = []string{"PATH=" + h.bin, "AIOPS_ROOT=" + h.root, "CURL_CA_BUNDLE=" + ca, "TMPDIR=" + filepath.Join(dir, "tmp"), "ARGV=" + h.argvLog, "REAL_PATH=" + os.Getenv("PATH")}
	return h
}

// program puts a program on the PATH of h that writes down its arguments and runs body.
func (h *host) program(name, body string) {
	h.t.Helper()
	p := filepath.Join(h.bin, name)
	_ = os.Remove(p)
	script := "#!/bin/sh\nprintf '%s\\n' \"" + name + " $*\" >> \"$ARGV\"\n" + body + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) write(name, text string) {
	h.t.Helper()
	p := filepath.Join(h.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.root, name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

// run runs a script of this directory and returns its exit code; its output joins h.output.
func (h *host) run(stdin, script string, args ...string) int {
	h.t.Helper()
	p, err := filepath.Abs(script)
	if err != nil {
		h.t.Fatal(err)
	}
	argv := append(append(slices.Clone(h.shell), p), args...)
	if len(h.shell) > 1 {
		// busybox runs an applet of its own before a program of the PATH, so a function of
		// each name leads it to the program that newHost made.
		programs, err := os.ReadDir(h.bin)
		if err != nil {
			h.t.Fatal(err)
		}
		var b strings.Builder
		for _, f := range programs {
			if !strings.Contains(f.Name(), "-") {
				fmt.Fprintf(&b, "%s() { %q \"$@\"; }\n", f.Name(), filepath.Join(h.bin, f.Name()))
			}
		}
		argv = append(append(slices.Clone(h.shell), "-c", b.String()+`. "$0"`, p), args...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin = h.dir, h.env, strings.NewReader(stdin)
	h.sync()
	out, err := cmd.CombinedOutput()
	h.sync()
	h.output += string(out)
	if err != nil && cmd.ProcessState == nil {
		h.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode()
}

// sync orders what the test and the edge do to the fields of the edge, which the start and
// the end of a process do not order for the race detector.
func (h *host) sync() {
	if h.edge != nil {
		h.edge.mu.Lock()
		defer h.edge.mu.Unlock()
	}
}

// must is run for a script that has to succeed.
func (h *host) must(stdin, script string, args ...string) {
	h.t.Helper()
	if code := h.run(stdin, script, args...); code != 0 {
		h.t.Fatalf("%s %q ended with %d:\n%s", script, args, code, h.output)
	}
}

func (h *host) install(e *edge, args ...string) {
	h.t.Helper()
	h.must(bootstrap+"\n", "install.sh", append([]string{"--token", "-", "--edge-url", e.URL}, args...)...)
}

// calls returns the runs of program since the last call of forget.
func (h *host) calls(program string) []string {
	b, _ := os.ReadFile(h.argvLog)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if a, ok := strings.CutPrefix(l, program+" "); ok {
			out = append(out, a)
		}
	}
	return out
}

func (h *host) forget() { _ = os.Remove(h.argvLog) }

// tree returns every file of the root with its mode and its text.
func (h *host) tree() map[string]string {
	h.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(h.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(h.root, p)
		out[rel] = fi.Mode().String() + "\n" + string(b)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	for _, m := range []map[string]string{got, want} {
		for name := range m {
			if got[name] != want[name] {
				t.Errorf("%s:\n got %q\nwant %q", name, got[name], want[name])
			}
		}
	}
}

func (h *host) installed() bool {
	_, err := os.Stat(h.root + ".installed")
	return err == nil
}

const secretFile = "etc/aiops-agent/client_secret"

// The files of 04 §2.1, the enrol request of the host and the start of its units.
func TestInstallWritesTheHost(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e, "--attr", "env=prod", "--attr", `rack=a "b" \c`)

		q := e.requests[0]
		if q.auth != "Bearer "+bootstrap {
			t.Errorf("the enrolment is authorised with %q", q.auth)
		}
		want := map[string]any{"hostname": "web-1", "machineId": machineID, "os": "linux", "arch": "amd64", "distro": "ubuntu-24.04",
			"kernel": "6.8.0-45-generic", "kind": "host", "attributes": map[string]any{"env": "prod", "rack": `a "b" \c`}}
		if g, w := asJSON(q.body), asJSON(want); g != w {
			t.Errorf("the enrol request is\n %s\nwant\n %s", g, w)
		}

		tree := h.tree()
		if g := tree[secretFile]; g != "-rw-------\n"+e.secrets[0] {
			t.Errorf("client_secret is %q", g)
		}
		if g, w := h.read("etc/aiops-agent/agent.env"), "AIOPS_AGENT_ID="+agentID(q)+"\nAIOPS_EDGE_URL="+e.URL+"\n"; g != w {
			t.Errorf("agent.env is %q, want %q", g, w)
		}
		if g, w := h.read("etc/alloy/config.alloy"), config; !strings.HasSuffix(g, w) {
			t.Errorf("config.alloy is\n%s\nwant it to end with\n%s", g, w)
		}
		drop := h.read("etc/systemd/system/alloy.service.d/aiops.conf")
		for _, l := range []string{"User=root", "EnvironmentFile=/etc/aiops-agent/agent.env", "EnvironmentFile=-/run/aiops-agent/facts.env",
			"ExecStartPre=/bin/sh /usr/local/libexec/aiops-agent/facts.sh", "StartLimitIntervalSec=0", "RestartSec=10"} {
			if !slices.Contains(strings.Split(drop, "\n"), l) {
				t.Errorf("the drop-in holds no line %q:\n%s", l, drop)
			}
		}
		for _, f := range []string{"etc/systemd/system/aiops-agent-watchdog.service", "etc/systemd/system/aiops-agent-watchdog.timer",
			"usr/local/libexec/aiops-agent/facts.sh", "usr/local/libexec/aiops-agent/watchdog.sh"} {
			if tree[f] == "" {
				t.Errorf("no %s", f)
			}
		}
		if g := h.calls("systemctl"); !slices.Equal(g, []string{"daemon-reload", "enable alloy.service aiops-agent-watchdog.timer", "restart alloy.service", "start aiops-agent-watchdog.timer"}) {
			t.Errorf("systemctl ran %q", g)
		}
		if left, _ := os.ReadDir(filepath.Join(h.dir, "tmp")); len(left) > 0 {
			t.Errorf("the scratch directory still holds %v", left)
		}
	})
}

// config is the block of 04 §2.1 for the attributes of TestInstallWritesTheHost.
const config = `remotecfg {
  url            = sys.env("AIOPS_EDGE_URL") + "/fleet"
  id             = sys.env("AIOPS_AGENT_ID")
  name           = constants.hostname
  poll_frequency = "1m"
  attributes = {
    "env" = "prod",
    "rack" = "a \"b\" \\c",
    "host.kernel" = sys.env("AIOPS_KERNEL"),
    "host.btf"    = sys.env("AIOPS_BTF"),
    "host.distro" = sys.env("AIOPS_DISTRO"),
    "host.arch"   = sys.env("AIOPS_ARCH"),
    "host.cgroup" = sys.env("AIOPS_CGROUP"),
  }
  oauth2 {
    client_id          = sys.env("AIOPS_AGENT_ID")
    client_secret_file = "/etc/aiops-agent/client_secret"
    token_url          = sys.env("AIOPS_EDGE_URL") + "/oauth2/token"
    scopes             = ["fleet"]
  }
}
`

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func agentID(q request) string {
	id := sha256.Sum256(fmt.Append(nil, q.body["machineId"], q.body["hostname"]))
	return "default." + hex.EncodeToString(id[:8])
}

func TestAWrongSumInstallsNothing(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		e.sum = strings.Repeat("ab", 32)
		h := newHost(t, shell, e)
		before := h.tree()
		if code := h.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code == 0 {
			t.Error("the install succeeds")
		}
		if e.fetched != 1 || !strings.Contains(h.output, "sha256") {
			t.Errorf("the package was fetched %d times and the output is:\n%s", e.fetched, h.output)
		}
		if h.installed() || len(h.calls("dpkg")) > 0 || len(h.calls("systemctl")) > 0 {
			t.Error("a package manager or systemctl ran")
		}
		same(t, h.tree(), before)
	})
}

func TestADeathBeforeTheRenameLeavesTheOldSecret(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e)
		old := e.secrets[0]

		mv, _ := exec.LookPath("mv")
		h.program("mv", `case "$*" in *client_secret) kill -9 "$PPID"; exit 1 ;; esac; exec `+mv+` "$@"`)
		if code := h.run("", "install.sh", "--re-enrol"); code == 0 {
			t.Error("the killed run succeeds")
		}
		if len(e.secrets) != 2 || h.read(secretFile) != old {
			t.Fatalf("%d secrets were issued and the host holds %q, want the first", len(e.secrets), h.read(secretFile))
		}

		h.program("mv", `exec `+mv+` "$@"`)
		h.must("", "install.sh", "--re-enrol")
		if g := h.read(secretFile); g != e.secrets[2] {
			t.Errorf("after a rerun the host holds %q, want %q", g, e.secrets[2])
		}
		if left, _ := os.ReadDir(filepath.Join(h.root, "etc/aiops-agent")); len(left) != 2 {
			t.Errorf("the directory holds %v", left)
		}
	})
}

// A second run of the same command enrols nothing, writes nothing and restarts nothing,
// and one after a run that died enrols the same agent and finishes it.
func TestRerunIsIdempotent(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e, "--attr", "env=prod")
		before := h.tree()
		h.forget()
		h.install(e, "--attr", "env=prod")
		same(t, h.tree(), before)
		if len(e.requests) != 1 || e.fetched != 1 {
			t.Errorf("%d enrolments and %d packages, want one of each", len(e.requests), e.fetched)
		}
		if g := h.calls("systemctl"); slices.ContainsFunc(g, func(s string) bool { return strings.HasPrefix(s, "restart") }) {
			t.Errorf("the second run restarts: %q", g)
		}

		// The change of an attribute alone is written, and takes a restart.
		h.forget()
		h.install(e, "--attr", "env=stage")
		if c := h.read("etc/alloy/config.alloy"); !strings.Contains(c, `"env" = "stage",`) || strings.Contains(c, "prod") {
			t.Errorf("the attribute did not change:\n%s", c)
		}
		if g := h.calls("systemctl"); !slices.Contains(g, "restart alloy.service") || len(e.requests) != 1 {
			t.Errorf("systemctl ran %q after %d enrolments", g, len(e.requests))
		}

		// A run that dies in the package manager, after which a rerun ends the install.
		d := newHost(t, shell, e)
		d.program("dpkg", installStub+"\nkill -9 \"$PPID\"")
		if code := d.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code == 0 {
			t.Error("the killed run succeeds")
		}
		d.program("dpkg", installStub)
		d.install(e)
		if n := len(e.requests); n != 3 || agentID(e.requests[1]) != agentID(e.requests[2]) || d.read(secretFile) != e.secrets[2] {
			t.Errorf("%d enrolments, and the host holds %q", n, d.read(secretFile))
		}

		// A package manager that fails leaves no secret, so the next run enrols again.
		f := newHost(t, shell, e)
		f.program("dpkg", "exit 1")
		if code := f.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code == 0 || f.tree()[secretFile] != "" || len(f.calls("systemctl")) > 0 {
			t.Errorf("a package that is not installed is taken for one:\n%s", f.output)
		}

		// A run that dies between its files and the restart leaves the restart to the next.
		h.program("systemctl", `[ "$1" != restart ] || kill -9 "$PPID"`)
		if code := h.run("", "install.sh", "--re-enrol", "--attr", "env=test"); code == 0 {
			t.Error("the killed run succeeds")
		}
		h.program("systemctl", systemctlStub)
		h.forget()
		h.install(e, "--attr", "env=test")
		if g := h.calls("systemctl"); !slices.Contains(g, "restart alloy.service") {
			t.Errorf("the rerun does not restart: %q", g)
		}
	})
}

func TestReEnrolUsesTheClientSecret(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e, "--attr", "env=prod")
		before := h.tree()
		h.forget()
		h.must("", "install.sh", "--re-enrol")

		id := agentID(e.requests[0])
		if want := "Basic " + base64.StdEncoding.EncodeToString([]byte(id+":"+e.secrets[0])); e.requests[1].auth != want {
			t.Errorf("the re-enrolment is authorised with %q, want %q", e.requests[1].auth, want)
		}
		if g := asJSON(e.requests[1].body["attributes"]); g != `{"env":"prod"}` {
			t.Errorf("the re-enrolment carries the attributes %s", g)
		}
		after := h.tree()
		if g := after[secretFile]; g != "-rw-------\n"+e.secrets[1] {
			t.Errorf("client_secret is %q, want the second secret", g)
		}
		delete(before, secretFile)
		delete(after, secretFile)
		same(t, after, before)
		if e.fetched != 1 || len(h.calls("dpkg")) > 0 {
			t.Errorf("%d packages; dpkg ran %q", e.fetched, h.calls("dpkg"))
		}

		// Another agent id is another agent: the host keeps what it has.
		h.program("uname", `case $1 in -s) echo Linux ;; -r) echo 6.8.0 ;; -m) echo x86_64 ;; -n) echo web-2 ;; esac`)
		if code := h.run("", "install.sh", "--re-enrol"); code == 0 || h.read(secretFile) != e.secrets[1] {
			t.Errorf("a re-enrolment that answers another agent id is taken:\n%s", h.output)
		}
		if code := newHost(t, shell, e).run("", "install.sh", "--re-enrol"); code == 0 {
			t.Error("a host that never enrolled re-enrols")
		}
	})
}

// A new secret alone restarts nothing, since the agent reads the file again by itself (ADR-001
// decision 4). A run that writes something else beside it does.
func TestReEnrolRestartsNothing(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e)
		h.forget()
		h.must("", "install.sh", "--re-enrol")
		ran := h.calls("systemctl")
		if h.read(secretFile) != e.secrets[1] {
			t.Error("the host keeps its old secret")
		}
		if slices.Contains(ran, "restart alloy.service") {
			t.Errorf("a new secret alone: systemctl ran %q", ran)
		}
		h.forget()
		h.must("", "install.sh", "--re-enrol", "--attr", "env=prod")
		if g := h.calls("systemctl"); !slices.Contains(g, "restart alloy.service") {
			t.Errorf("a new secret with a new attribute: systemctl ran %q", g)
		}
	})
}

func TestUpgradeInstallsThePinnedPackage(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e, "--attr", "env=prod")
		configBefore := h.read("etc/alloy/config.alloy")
		e.version = "1.21.4"
		h.must("", "install.sh", "--upgrade")
		if b, _ := os.ReadFile(h.root + ".installed"); string(b) != "1.21.4" {
			t.Errorf("the host runs %q", b)
		}
		if h.read(secretFile) != e.secrets[1] || h.read("etc/alloy/config.alloy") != configBefore {
			t.Error("the upgrade did not write the rotated secret, or changed the configuration")
		}
		if !strings.HasPrefix(e.requests[1].auth, "Basic ") {
			t.Errorf("the upgrade is authorised with %q", e.requests[1].auth)
		}
		h.must("", "install.sh", "--upgrade")
		if e.fetched != 2 {
			t.Errorf("an upgrade to the version that runs fetched a package: %d", e.fetched)
		}
		e.version, e.sum = "1.21.5", strings.Repeat("ab", 32)
		if code := h.run("", "install.sh", "--upgrade"); code == 0 || h.read(secretFile) != e.secrets[2] {
			t.Error("an upgrade with a wrong sum changed the host")
		}
	})
}

// A host with no route out takes the package from a mirror, and rpm installs it where the
// answer names that format.
func TestAMirrorAndAnRPM(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		e.format = "rpm"
		h := newHost(t, shell, e)
		for _, p := range []string{"dpkg", "dpkg-query"} {
			_ = os.Remove(filepath.Join(h.bin, p))
		}
		h.program("rpm", `case $1 in -q) [ -e "$AIOPS_ROOT.installed" ] && cat "$AIOPS_ROOT.installed" ;; *) `+installStub+` ;; esac`)
		mirror := filepath.Join(h.dir, "mirror")
		if err := os.MkdirAll(mirror, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mirror, "agent.rpm"), e.pack(), 0o644); err != nil {
			t.Fatal(err)
		}
		h.install(e, "--package-source", "file://"+mirror)
		if e.fetched != 0 || !h.installed() {
			t.Errorf("the package came from upstream %d times", e.fetched)
		}
		if len(shell) > 1 {
			return // busybox has a dpkg of its own
		}
		e.format = "deb"
		h2 := newHost(t, shell, e)
		_ = os.Remove(filepath.Join(h2.bin, "dpkg"))
		if code := h2.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code == 0 || e.fetched != 0 {
			t.Errorf("a package of a format with no program for it was fetched:\n%s", h2.output)
		}
	})
}

// The token goes to no edge whose certificate does not verify, and to none that has no TLS, and
// the host stays as it was. A configuration of curl on the host that turns the check off changes
// nothing (ADR-068 decisions 18 and 26).
func TestAnEdgeThatDoesNotVerifyGetsNoToken(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		const here = "127.0.0.1"
		stranger := newEdgeOf(t, certificate(t, here, time.Hour))
		for name, cert := range map[string]*tls.Certificate{
			"expired": certificate(t, here, -time.Hour), "of another host": certificate(t, "192.0.2.7", time.Hour), "of another authority": certificate(t, here, time.Hour), "plain": nil,
		} {
			for _, curlrc := range []string{"", "insecure\n"} {
				e := newEdgeOf(t, cert)
				trusts, url := e, e.URL
				switch name {
				case "of another authority":
					trusts = stranger
				case "plain":
					plain := httptest.NewServer(e.Config.Handler)
					t.Cleanup(plain.Close)
					url = "https" + strings.TrimPrefix(plain.URL, "http")
				}
				h := newHost(t, shell, trusts)
				if err := os.WriteFile(filepath.Join(h.dir, ".curlrc"), []byte(curlrc), 0o600); err != nil {
					t.Fatal(err)
				}
				h.env = append(h.env, "HOME="+h.dir)
				before := h.tree()
				if code := h.run(bootstrap, "install.sh", "--token", "-", "--edge-url", url); code == 0 || !strings.Contains(h.output, "does not answer") {
					t.Errorf("an edge whose certificate is %s, with the curlrc %q: exit %d:\n%s", name, curlrc, code, h.output)
				}
				e.mu.Lock()
				if len(e.requests) != 0 || !maps.Equal(h.tree(), before) {
					t.Errorf("an edge whose certificate is %s, with the curlrc %q, saw %d requests, or the host changed", name, curlrc, len(e.requests))
				}
				e.mu.Unlock()
			}
		}
	})
}

// No secret reaches an argument of a program or the output, by each way to give a token
// that keeps it out of the arguments of the script itself.
func TestTheSecretIsNeverInArgvOrLog(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		file := filepath.Join(h.dir, "token")
		if err := os.WriteFile(file, []byte(bootstrap+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.must("", "install.sh", "--token-file", file, "--edge-url", e.URL)
		h.must("", "install.sh", "--re-enrol")
		h.must("", "install.sh", "--upgrade")
		e.status = http.StatusUnauthorized
		if code := h.run("", "install.sh", "--re-enrol"); code == 0 {
			t.Error("a refused secret re-enrols")
		}
		e.status = 0
		h.must("", "install.sh", "--uninstall")
		h.must("", "install.sh", "--token-file", file, "--edge-url", e.URL)
		h.must(bootstrap+"\n", "install.sh", "--uninstall")
		h.install(e)
		argv, err := os.ReadFile(h.argvLog)
		if err != nil || len(h.calls("curl")) < 6 {
			t.Fatalf("the programs wrote down no arguments: %v", err)
		}
		for i, s := range append([]string{bootstrap}, e.secrets...) {
			for _, form := range []string{s, base64.StdEncoding.EncodeToString([]byte(agentID(e.requests[0]) + ":" + s))} {
				if strings.Contains(string(argv), form) {
					t.Errorf("secret %d is in an argument", i)
				}
				if strings.Contains(h.output, form) {
					t.Errorf("secret %d is in the output", i)
				}
			}
		}
	})
}

func TestUninstallRemovesOnlyWhatTheScriptWrote(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.write("etc/systemd/system/alloy.service.d/site.conf", "[Service]\n")
		h.write("var/lib/alloy/data/remotecfg/abc", "served")
		before := h.tree()
		h.install(e)
		h.must("", "facts.sh") // as the units would
		h.write("run/aiops-agent/watchdog", "")
		h.forget()
		h.must("", "install.sh", "--uninstall")
		same(t, h.tree(), before)
		for _, d := range []string{"etc/aiops-agent", "usr/local/libexec/aiops-agent", "run/aiops-agent"} {
			if _, err := os.Stat(filepath.Join(h.root, d)); err == nil {
				t.Errorf("the directory %s stays", d)
			}
		}
		if g := h.calls("systemctl"); !slices.Equal(g, []string{"disable --now aiops-agent-watchdog.timer", "disable --now alloy.service", "daemon-reload"}) {
			t.Errorf("systemctl ran %q", g)
		}
		h.must("", "install.sh", "--uninstall") // of nothing
		same(t, h.tree(), before)

		// A configuration that replaced the one of the script is the site's.
		h.install(e)
		h.write("etc/alloy/config.alloy", "logging { }\n")
		h.must("", "install.sh", "--uninstall")
		if g := h.read("etc/alloy/config.alloy"); g != "logging { }\n" {
			t.Errorf("the configuration of the site is %q", g)
		}
	})
}

// A host where systemd does not run, as an image that is mounted, loses its secret too.
func TestUninstallWithNoSystemd(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		before := h.tree()
		h.install(e)
		h.env = append(h.env, "SYSTEMCTL_STATUS=1")
		h.must("", "install.sh", "--uninstall")
		same(t, h.tree(), before)
		for _, unit := range []string{"aiops-agent-watchdog.timer", "alloy.service"} {
			if !strings.Contains(h.output, unit+" did not stop") {
				t.Errorf("the output does not say that %s did not stop:\n%s", unit, h.output)
			}
		}
	})
}

// A token given to --token-file by mistake is not repeated either.
func TestAnUnreadableTokenFileIsNotNamed(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHost(t, shell, newEdge(t))
		if code := h.run("", "install.sh", "--edge-url", h.edge.URL, "--token-file", bootstrap); code == 0 ||
			strings.Contains(h.output, bootstrap) || !strings.Contains(h.output, "--token-file") {
			t.Errorf("exit %d, and a token given for the file is repeated (%t)", code, strings.Contains(h.output, bootstrap))
		}
	})
}

// A token in an argument that the script does not know is not repeated in its refusal.
func TestARefusalRepeatsNoToken(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		for _, args := range [][]string{{"--token=" + bootstrap}, {bootstrap}, {"--tokn=" + bootstrap}, {"--token", "-", bootstrap},
			{"--token " + bootstrap}, {"--token:" + bootstrap}, {"--token" + bootstrap}, {"-t" + bootstrap},
			{"--attr", "--token=" + bootstrap}, {"--attr", bootstrap}} {
			h := newHost(t, shell, nil)
			if code := h.run("", "install.sh", args...); code != 2 || strings.Contains(h.output, bootstrap) || !strings.Contains(h.output, "usage: install.sh") {
				t.Errorf("%d arguments: exit %d, want 2, the usage and no token (%t)", len(args), code, strings.Contains(h.output, bootstrap))
			}
		}
	})
}

// A configuration that the script did not write is the site's: it is not overwritten, and
// no token use is spent on finding that out.
func TestAForeignConfigurationStays(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.write("etc/alloy/config.alloy", "logging { level = \"warn\" }\n")
		before := h.tree()
		if code := h.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code == 0 || len(e.requests) != 0 {
			t.Errorf("the install ends with %d after %d enrolments", code, len(e.requests))
		}
		same(t, h.tree(), before)
		h.must("", "install.sh", "--uninstall")
		same(t, h.tree(), before)
	})
}

func TestBadInputIsRefused(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		good := []string{"--token", "-", "--edge-url", e.URL}
		for name, args := range map[string][]string{
			"no edge":                {"--token", "-"},
			"no token":               {"--edge-url", e.URL},
			"plain http":             {"--token", "-", "--edge-url", "http://edge.example"},
			"a shell in the edge":    {"--token", "-", "--edge-url", "https://edge.example/$(id)"},
			"an unknown flag":        append(slices.Clone(good), "--force"),
			"a flag with no value":   append(slices.Clone(good), "--attr"),
			"an attribute, no value": append(slices.Clone(good), "--attr", "env"),
			"a reserved attribute":   append(slices.Clone(good), "--attr", "collector.os=x"),
			"a fact as attribute":    append(slices.Clone(good), "--attr", "host.kernel=6.1"),
			"an attribute twice":     append(slices.Clone(good), "--attr", "env=a", "--attr", "env=b"),
			"a name with a quote":    append(slices.Clone(good), "--attr", `e"v=a`),
			"a value of two lines":   append(slices.Clone(good), "--attr", "env=a\nb"),
			"a source by ftp":        append(slices.Clone(good), "--package-source", "ftp://x"),
			"a token to re-enrol":    {"--re-enrol", "--token", "-"},
			"two actions":            {"--upgrade", "--uninstall"},
		} {
			h := newHost(t, shell, e)
			before := h.tree()
			if code := h.run(bootstrap, "install.sh", args...); code != 2 || !strings.Contains(h.output, "usage: install.sh") {
				t.Errorf("%s: exit %d, want 2 and the usage:\n%s", name, code, h.output)
			}
			same(t, h.tree(), before)
		}
		if len(e.requests) > 0 {
			t.Errorf("%d enrolments", len(e.requests))
		}
		for name, answer := range map[string]string{
			"an id with a line of its own": `{"agentId":"a\nUser=x","clientSecret":"` + strings.Repeat("s", 43) + `"}`,
			"an edge over http":            strings.ReplaceAll(goodAnswer, "https://edge", "http://edge"),
			"no secret":                    strings.ReplaceAll(goodAnswer, "clientSecret", "x"),
			"a short secret":               strings.ReplaceAll(goodAnswer, strings.Repeat("s", 43), "s"),
			"no sum":                       strings.ReplaceAll(goodAnswer, "sha256", "md5"),
			"an unknown format":            strings.ReplaceAll(goodAnswer, `"deb"`, `"apk"`),
			"no JSON":                      "<html>",
		} {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
			h := newHost(t, shell, &edge{Server: s})
			if code := h.run(bootstrap, "install.sh", "--token", "-", "--edge-url", s.URL); code == 0 || h.installed() {
				t.Errorf("%s: the answer is taken:\n%s", name, h.output)
			}
			s.Close()
		}
	})
}

const goodAnswer = `{"agentId":"default.1","clientSecret":"sssssssssssssssssssssssssssssssssssssssssss","edgeUrl":"https://edge.example",
"package":{"version":"1.21.3","format":"deb","url":"https://127.0.0.1:1/a.deb","sha256":"abababababababababababababababababababababababababababababababab"}}`

func TestEachRefusalIsNamed(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		for status, want := range map[int]string{401: "token", 403: "address", 409: "use", 429: "later", 503: "503"} {
			e := newEdge(t)
			e.status = status
			h := newHost(t, shell, e)
			if code := h.run(bootstrap, "install.sh", "--token", "-", "--edge-url", e.URL); code != 1 || !strings.Contains(h.output, want) {
				t.Errorf("%d: exit %d, and the output does not say %q:\n%s", status, code, want, h.output)
			}
		}
	})
}

// A host that shows its client secret has no token whose uses could end: its 409 says that both
// secrets of the agent are in use (ADR-001 decision 5; ADR-068 decision 25).
func TestARotationUnderWayIsNamed(t *testing.T) {
	eachShell(t, func(t *testing.T, shell []string) {
		e := newEdge(t)
		h := newHost(t, shell, e)
		h.install(e)
		e.status = 409
		if code := h.run("", "install.sh", "--re-enrol"); code != 1 || !strings.Contains(h.output, "rotation") || strings.Contains(h.output, "bootstrap") ||
			h.read(secretFile) != e.secrets[0] {
			t.Errorf("exit %d, and the output does not name the rotation:\n%s", code, h.output)
		}
	})
}

func TestFacts(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		h := newHost(t, shell, nil)
		h.must("", "facts.sh")
		if g, w := h.read("run/aiops-agent/facts.env"), "AIOPS_KERNEL=6.8.0-45-generic\nAIOPS_BTF=true\nAIOPS_DISTRO=ubuntu-24.04\nAIOPS_ARCH=amd64\nAIOPS_CGROUP=v2\n"; g != w {
			t.Errorf("facts.env is %q, want %q", g, w)
		}
		h.program("uname", `case $1 in -r) echo 4.18.0-553.el8_10.aarch64 ;; -m) echo aarch64 ;; esac`)
		h.write("etc/os-release", "ID=\"rocky\"\nVERSION_ID=\"8.10\"\nX='$(touch pwned)'\n")
		_ = os.Remove(filepath.Join(h.root, "sys/kernel/btf/vmlinux"))
		_ = os.Remove(filepath.Join(h.root, "sys/fs/cgroup/cgroup.controllers"))
		h.must("", "facts.sh")
		if g, w := h.read("run/aiops-agent/facts.env"), "AIOPS_KERNEL=4.18.0-553.el8_10.aarch64\nAIOPS_BTF=false\nAIOPS_DISTRO=rocky-8.10\nAIOPS_ARCH=arm64\nAIOPS_CGROUP=v1\n"; g != w {
			t.Errorf("facts.env is %q, want %q", g, w)
		}
		// A distribution that states no version, and none at all.
		for text, want := range map[string]string{"ID=arch\n": "arch", "": "unknown"} {
			h.write("etc/os-release", text)
			h.must("", "facts.sh")
			if g := h.read("run/aiops-agent/facts.env"); !strings.Contains(g, "\nAIOPS_DISTRO="+want+"\n") {
				t.Errorf("os-release %q gives %q", text, g)
			}
		}
	})
}

// agentMetrics is the local metrics endpoint of an agent process.
type agentMetrics struct {
	*httptest.Server
	mu   sync.Mutex
	text string
}

func (m *agentMetrics) set(prefix, count, start string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.text = "# HELP " + prefix + "remotecfg_load_attempts_total Attempts to load remote configuration\n" +
		"# TYPE " + prefix + "remotecfg_load_attempts_total counter\n" + prefix + "remotecfg_load_attempts_total " + count + "\n" +
		"remotecfg_load_failures_total 0\nprocess_start_time_seconds " + start + "\n"
}

// watched is a host whose watchdog reads m, at the time of clock.
func watched(t *testing.T, shell []string) (*host, *agentMetrics, func(minutes int)) {
	m := &agentMetrics{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.text == "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(m.text))
	}))
	t.Cleanup(m.Close)
	h := newHost(t, shell, nil)
	h.env = append(h.env, "AIOPS_METRICS_URL="+m.URL+"/metrics")
	clock := filepath.Join(h.dir, "clock")
	h.program("date", `cat "`+clock+`"`)
	check := func(minutes int) {
		t.Helper()
		if err := os.WriteFile(clock, fmt.Appendf(nil, "%d\n", 1_800_000_000+60*minutes), 0o644); err != nil {
			t.Fatal(err)
		}
		h.must("", "watchdog.sh")
	}
	return h, m, check
}

func (h *host) restarts() int {
	n := 0
	for _, c := range h.calls("systemctl") {
		if c == "restart alloy.service" {
			n++
		} else {
			h.t.Errorf("the watchdog ran systemctl %s", c)
		}
	}
	return n
}

func TestFlatCounterOverTwoChecksRestartsOnce(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		h, m, check := watched(t, shell)
		for i, count := range []string{"5", "10", "15"} {
			m.set("", count, "1.8e+09")
			check(5 * i)
		}
		if n := h.restarts(); n != 0 {
			t.Fatalf("a counter that grows restarts the agent %d times", n)
		}
		check(15)
		if n := h.restarts(); n != 1 {
			t.Fatalf("a flat counter over two checks restarts the agent %d times, want once", n)
		}
		m.set("", "5", "1.80001e+09") // the agent that the restart started, whose polls go on
		check(20)
		m.set("", "10", "1.80001e+09")
		check(25)
		check(26) // a check that comes early, inside the 30 minutes
		if n := h.restarts(); n != 1 {
			t.Errorf("%d restarts, want the one", n)
		}
	})
}

func TestThirtyMinuteCap(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		h, m, check := watched(t, shell)
		m.set("", "1", "1.8e+09")
		var at []int
		for minute := 0; minute <= 80; minute += 5 {
			before := h.restarts()
			check(minute)
			if h.restarts() > before {
				at = append(at, minute)
			}
		}
		if !slices.Equal(at, []int{5, 35, 65}) {
			t.Errorf("an outage of 80 minutes restarts the agent at the minutes %v, want 5, 35 and 65", at)
		}
	})
}

func TestTheCounterIsReadWithAndWithoutThePrefix(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		for _, prefix := range []string{"", "alloy_"} {
			h, m, check := watched(t, shell)
			m.set(prefix, "1.2e+06", "1.8e+09")
			check(0)
			check(5)
			if n := h.restarts(); n != 1 {
				t.Errorf("with the prefix %q a flat counter restarts the agent %d times, want once", prefix, n)
			}
		}
	})
}

// A process that answers nothing, or has no counter, is no flat counter: systemd restarts
// a dead unit itself, and a unit that an operator stopped stays so. One that was restarted
// between two checks starts its count again.
func TestTheWatchdogLeavesOtherStatesAlone(t *testing.T) {
	t.Parallel()
	eachShell(t, func(t *testing.T, shell []string) {
		h, m, check := watched(t, shell)
		check(0)
		check(5)
		m.mu.Lock()
		m.text = "other 1\n"
		m.mu.Unlock()
		check(10)
		check(15)
		m.set("", "3", "1.8e+09")
		check(20)
		m.set("", "3", "1.80002e+09")
		check(25)
		if n := h.restarts(); n != 0 {
			t.Errorf("%d restarts", n)
		}
	})
}

// The units run the scripts at the paths where the installer puts them.
func TestTheUnitsNameTheInstalledScripts(t *testing.T) {
	for file, script := range map[string]string{"units/aiops.conf": "facts.sh", "units/aiops-agent-watchdog.service": "watchdog.sh"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`(?m)^ExecStart(Pre)?=/bin/sh /usr/local/libexec/aiops-agent/` + regexp.QuoteMeta(script) + `$`).Match(b) {
			t.Errorf("%s does not run %s:\n%s", file, script, b)
		}
	}
	b, err := os.ReadFile("units/aiops-agent-watchdog.timer")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"OnBootSec=5min", "OnUnitActiveSec=5min", "WantedBy=timers.target"} {
		if !slices.Contains(strings.Split(string(b), "\n"), l) {
			t.Errorf("the timer holds no line %q", l)
		}
	}
}

// The agent sends no usage report to its vendor, and starts with every argument that the settings
// of its package have, which come later and so have the last word (ADR-068 decision 40). systemd
// splits and expands this command line as the shell does.
func TestTheAgentSendsNoUsageReports(t *testing.T) {
	b, err := os.ReadFile("units/aiops.conf")
	if err != nil {
		t.Fatal(err)
	}
	_, command, found := strings.Cut(string(b), "\nExecStart=\nExecStart=")
	command, _, _ = strings.Cut(command, "\n")
	start, wrapped := strings.CutSuffix(command, " /usr/lib/alloy/alloy-wrapper")
	if !found || !wrapped {
		t.Fatalf("the drop-in does not start the wrapper of the package in place of its command:\n%s", b)
	}
	for site, want := range map[string]string{"": "--disable-reporting ", "--disable-reporting=false --server.http.listen-addr=a:1": "--disable-reporting --disable-reporting=false --server.http.listen-addr=a:1"} {
		cmd := exec.Command("sh", "-c", start+" printenv CUSTOM_ARGS")
		cmd.Env = append(os.Environ(), "CUSTOM_ARGS="+site)
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want+"\n" {
			t.Errorf("with %q in the settings the agent gets %q, %v; want %q", site, out, err, want)
		}
	}
}
