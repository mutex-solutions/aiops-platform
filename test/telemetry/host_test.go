// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// secretFile is where the configuration of an agent, the served one included, has its secret.
const secretFile = "/etc/aiops-agent/client_secret"

// host is a machine that install.sh made one of the fleet: a directory for its root, stubs of the
// programs that change a host, and the pinned agent out of the package that the edge pins, run as
// its unit runs it. A test may write no file below /etc, so what names secretFile names another
// path of the same length, in the local configuration by an edit and in the served one by relay.
type host struct {
	*site
	root, stubs, secret string
	id                  string
	relay               *httptest.Server
	agent               *supervised

	mu    sync.Mutex
	polls []poll
}

// poll is one call of the collector API.
type poll struct {
	at     time.Time
	method string
	code   int
}

const stubID = "#!/bin/sh\necho 0\n"

const stubPackage = `#!/bin/sh
case ${0##*/} in
dpkg-query) [ ! -x "$AIOPS_ROOT/usr/bin/alloy" ] || printf 'install ok installed 1.21.3-1' ;;
dpkg) dpkg-deb -x "$3" "$AIOPS_ROOT" ;;
systemctl) printf '%s\n' "$*" >> "$AIOPS_ROOT/systemctl.log" ;;
esac
`

// newHost makes a machine that no fleet knows yet.
func (s *site) newHost() *host {
	s.Helper()
	pkg := pinned(s, "AIOPS_AGENT_PACKAGE")
	for _, port := range []string{"12345", "4317", "4318"} { // the ports that the templates name
		l, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			s.Fatalf("another process has a port of the agent: %v", err)
		}
		l.Close()
	}
	dir, err := os.MkdirTemp("", "aiops-host-")
	s.must(err)
	s.Cleanup(func() { _ = os.RemoveAll(dir) })
	var random [16]byte
	_, _ = rand.Read(random[:]) // it never fails
	name := hex.EncodeToString(random[:])
	h := &host{site: s, root: filepath.Join(dir, "root"), stubs: filepath.Join(dir, "bin"), secret: ("/dev/shm/aiops-exit-" + name)[:len(secretFile)]}
	release, err := os.ReadFile("/etc/os-release")
	s.must(err)
	for name, text := range map[string]string{"etc/machine-id": name + "\n", "etc/os-release": string(release), "var/log/app/exit.log": "", "var/lib/alloy/data/none": ""} {
		p := filepath.Join(h.root, name)
		s.must(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644))
	}
	for path, there := range map[string]string{"sys": "/sys"} { // the facts of the kernel are those of this machine
		s.must(os.Symlink(there, filepath.Join(h.root, path)))
	}
	s.must(os.MkdirAll(h.stubs, 0o755), os.MkdirAll(filepath.Join(dir, "packages"), 0o755),
		os.Symlink(pkg, filepath.Join(dir, "packages", "alloy-1.21.3-1.amd64.deb")),
		os.Symlink(h.root+secretFile, h.secret))
	s.Cleanup(func() { _ = os.Remove(h.secret) })
	s.must(os.WriteFile(filepath.Join(h.stubs, "id"), []byte(stubID), 0o755))
	for _, name := range []string{"dpkg", "dpkg-query", "systemctl"} {
		s.must(os.WriteFile(filepath.Join(h.stubs, name), []byte(stubPackage), 0o755))
	}
	h.relay = httptest.NewServer(http.HandlerFunc(h.pass))
	s.Cleanup(h.relay.Close)
	return h
}

// pass hands a call of the collector API to the gateway as the agent made it, and the answer back
// with the path of the secret on this machine.
func (h *host) pass(w http.ResponseWriter, q *http.Request) {
	out, err := http.NewRequestWithContext(q.Context(), q.Method, h.edge+q.URL.Path, q.Body)
	if err != nil {
		h.Error(err)
		return
	}
	out.Header, out.ContentLength = q.Header.Clone(), q.ContentLength
	out.Header.Set("Accept-Encoding", "identity") // or the path could not be found in the answer
	res, err := h.client.Do(out)
	if err != nil {
		http.Error(w, "no gateway", http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		http.Error(w, "no gateway", http.StatusBadGateway)
		return
	}
	h.mu.Lock()
	h.polls = append(h.polls, poll{time.Now(), filepath.Base(q.URL.Path), res.StatusCode})
	h.mu.Unlock()
	for name, values := range res.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(bytes.ReplaceAll(body, []byte(secretFile), []byte(h.secret)))
}

// install runs install.sh with args as root does, starts the agent where none runs, and returns
// what the script asked of systemd. An agent that runs is left alone, whatever that is.
func (h *host) install(t testing.TB, args ...string) string {
	t.Helper()
	asked := filepath.Join(h.root, "systemctl.log")
	_ = os.Remove(asked)
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{repo + "/agent/install/install.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "AIOPS_ROOT="+h.root, "PATH="+h.stubs+":"+os.Getenv("PATH"), "CURL_CA_BUNDLE="+h.state+"/tls/ca.pem")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh %s: %v\n%s", args[0], err, out)
	}
	b, _ := os.ReadFile(asked)
	h.id = h.env("etc/aiops-agent/agent.env")["AIOPS_AGENT_ID"]
	if h.agent == nil {
		h.agent = supervise(h.TB, "agent", h.unit)
	}
	return string(b)
}

// env reads an environment file of the unit.
func (h *host) env(name string) map[string]string {
	b, err := os.ReadFile(filepath.Join(h.root, name))
	if err != nil {
		h.Error(err)
	}
	out := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(l, "=")
		out[k] = v
	}
	return out
}

// unit is a start of alloy.service with the drop-in of the installer: the facts, the two
// environment files and the command of the drop-in, which the wrapper of the package turns into the
// arguments of the agent. Its two fixed paths become those of the host.
func (h *host) unit() *exec.Cmd {
	facts := exec.Command("sh", filepath.Join(h.root, "usr/local/libexec/aiops-agent/facts.sh"))
	facts.Env = append(os.Environ(), "AIOPS_ROOT="+h.root)
	if out, err := facts.CombinedOutput(); err != nil {
		h.Errorf("facts.sh: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(h.root, "etc/alloy/config.alloy"))
	text := string(b)
	for old, now := range map[string]string{secretFile: h.secret, `sys.env("AIOPS_EDGE_URL") + "/fleet"`: fmt.Sprintf("%q", h.relay.URL+"/fleet"), `"1m"`: `"10s"`} {
		if strings.Count(text, old) != 1 {
			h.Errorf("the configuration of the host has %d times %q, want one: %v", strings.Count(text, old), old, err)
		}
		text = strings.Replace(text, old, now, 1)
	}
	at := filepath.Join(h.root, "config.alloy")
	if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
		h.Error(err)
	}
	drop, err := os.ReadFile(filepath.Join(h.root, "etc/systemd/system/alloy.service.d/aiops.conf"))
	_, command, _ := strings.Cut(string(drop), "\nExecStart=\nExecStart=")
	command, _, _ = strings.Cut(command, "\n")
	wrapped := exec.Command("sh", "-c", strings.Replace(command, " /usr/lib/", " "+h.root+"/usr/lib/", 1))
	wrapped.Env = []string{"PATH=" + os.Getenv("PATH"), "ALLOY_BIN=echo"}
	said, failed := wrapped.Output()
	args := strings.Fields(strings.NewReplacer("/var/lib/alloy/data", filepath.Join(h.root, "var/lib/alloy/data"), "/etc/alloy/config.alloy", at).Replace(string(said)))
	if err != nil || failed != nil || len(args) != 4 || args[1] != "--disable-reporting" || args[3] != at {
		h.Errorf("the unit starts the agent with %q, %v, %v; want it to send no usage reports and to read %s", args, err, failed, at)
	}
	cmd := exec.Command(filepath.Join(h.root, "usr/bin/alloy"), args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SSL_CERT_FILE=" + h.state + "/tls/ca.pem"}
	for _, name := range []string{"etc/aiops-agent/agent.env", "run/aiops-agent/facts.env"} {
		for k, v := range h.env(name) {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	return cmd
}

// secretOf is the client secret of the host.
func (h *host) secretOf(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile(h.root + secretFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// called returns the calls of the collector API so far.
func (h *host) called() []poll {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]poll(nil), h.polls...)
}

// enrolment is what POST /v1/enrol answers.
type enrolment struct {
	AgentID, ClientSecret, EdgeURL string
}

// enrols takes a bootstrap token to the edge as a host of the name does.
func (s *site) enrols(token, name string) (out enrolment, err error) {
	facts, _ := json.Marshal(map[string]any{"hostname": name, "machineId": "machine-of-" + name, "os": "linux", "arch": "amd64", "distro": "debian-13", "kernel": "6.12.0", "kind": "host"})
	req, err := http.NewRequestWithContext(s.Context(), http.MethodPost, s.edge+"/v1/enrol", bytes.NewReader(facts))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("the enrolment of %s: %d %s", name, res.StatusCode, b)
	}
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	return out, err
}

// every calls do with 0, 1, 2 and so on, one each period, until the returned function is called,
// which returns the last number.
func every(t testing.TB, period time.Duration, do func(n int)) (stop func() int) {
	quit, done, last := make(chan struct{}), make(chan struct{}), -1
	go func() {
		defer close(done)
		for tick := time.NewTicker(period); ; {
			last++
			do(last)
			select {
			case <-tick.C:
			case <-quit:
				tick.Stop()
				return
			}
		}
	}()
	var once sync.Once
	stop = func() int { once.Do(func() { close(quit) }); <-done; return last }
	t.Cleanup(func() { stop() })
	return stop
}
