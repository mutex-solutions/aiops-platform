// SPDX-License-Identifier: Apache-2.0

package updatecheck_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	updatecheck "github.com/mutex-solutions/aiops-platform/plugins/update-check"
	clockfake "github.com/mutex-solutions/aiops-platform/sdk/def/clock/v0/fake"
	dialerfake "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0/fake"
	jobsfake "github.com/mutex-solutions/aiops-platform/sdk/def/jobs/v0/fake"
	launchfake "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0/fake"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/sqlfake"
)

const (
	receiver = "updates.mutex.solutions"
	releases = "https://github.com/mutex-solutions/aiops-platform/releases/tag/v"
	zeros    = "00000000-0000-0000-0000-000000000000"
	step     = 10 * time.Minute // between two looks
	day      = 144              // looks
)

var certificate tls.Certificate

// The row trusts the authorities of the system, so the certificate of the receiver of the tests is made
// one of them for this process.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "update-check")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			panic(err)
		}
		own := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{receiver}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, own, own, &key.PublicKey, key)
		if err != nil {
			panic(err)
		}
		certificate = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
		file := filepath.Join(dir, "ca.pem")
		if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			panic(err)
		}
		os.Setenv("SSL_CERT_FILE", file)
		os.Setenv("SSL_CERT_DIR", dir)
		return m.Run()
	}())
}

// testKey stands for the key of a release.
func testKey() []byte { return bytes.Repeat([]byte{0xc1}, sha256.Size) }

// lines is a log.
type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// world is one database and one clock, which the processes of a site share.
type world struct {
	*testing.T
	db    *sqlfake.Bundle
	clock *clockfake.Clock
	tick  kernel.Plugin
	sites []*site
}

// site is one process with the row in it, with jobs of its own and a home.
type site struct {
	*world
	file string // of the state
	root *kernel.Root
	jobs *jobsfake.Fake
	dial *dialerfake.Fake
	log  *lines
	row  *kernel.Fiber
}

// newWorld is of a server with the version 0.1.1 and a key.
func newWorld(t *testing.T) *world {
	t.Helper()
	updatecheck.Release("0.1.1", testKey)
	t.Cleanup(func() { updatecheck.Release("", nil) })
	w := &world{T: t, db: sqlfake.For(t, updatecheck.Plugin)}
	w.clock, w.tick = clockfake.New()
	return w
}

// process starts one more process of the site with the switch as the launcher has it. A file that a killed
// server left is in its home.
func (w *world) process(flag string) *site {
	w.Helper()
	home := w.TempDir()
	s := &site{world: w, file: filepath.Join(home, "run", "update-check.json"), log: &lines{}}
	if err := errors.Join(os.Mkdir(filepath.Dir(s.file), 0o700), os.WriteFile(s.file, []byte(`{"version":"0.1.0","latest":"0.1.1"}`), 0o600)); err != nil {
		w.Fatal(err)
	}
	s.root = kerneltest.New(w, kerneltest.WithConfig(func(c *kernel.Config) { c.LogHandler = slog.NewTextHandler(s.log, nil) }))
	launcher, launch := launchfake.New()
	launcher.Flags = map[string]string{"home": home, "install-method": "compose"}
	if flag != "" {
		launcher.Flags["update-check"] = flag
	}
	var queue, dial kernel.Plugin
	s.jobs, queue = jobsfake.NewWith(w.clock.Now)
	s.dial, dial = dialerfake.New()
	kerneltest.Mount(s.root, w.tick, launch, queue, dial, w.db.Plugin)
	w.sites = append(w.sites, s)
	s.start()
	return s
}

func (s *site) start() {
	s.Helper()
	s.row = s.root.Plugin(updatecheck.Plugin, nil)
	if err := s.row.Await(s.Context()); err != nil {
		s.Fatal(err)
	}
	if _, err := os.Stat(s.file); !errors.Is(err, fs.ErrNotExist) {
		s.Errorf("the state of another process is in the home behind a start: %v", err)
	}
}

func (s *site) stop() {
	s.Helper()
	if err := errors.Join(s.row.Dispose(s.Context()), s.row.Await(s.Context())); err != nil {
		s.Fatal(err)
	}
}

// run lets every process do what is due. The clock goes on for a look that waits before it asks.
func (w *world) run() {
	var all sync.WaitGroup
	for _, s := range w.sites {
		all.Go(func() {
			if _, err := s.jobs.RunDue(w.Context()); err != nil {
				w.Error(err)
			}
		})
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	for {
		select {
		case <-done:
			return
		case <-time.After(time.Millisecond):
			if w.clock.Pending() > 0 {
				w.clock.Advance(time.Minute)
			}
		}
	}
}

// pass lets the time of n looks go by.
func (w *world) pass(n int) {
	w.Helper()
	for range n {
		w.clock.Advance(step)
		w.run()
	}
}

// calls is how often a process of the site dialled, and holds each to the one address.
func (w *world) calls() (n int) {
	w.Helper()
	for _, s := range w.sites {
		for _, c := range s.dial.Calls() {
			n++
			if c.Host != receiver+":443" {
				w.Errorf("a call to %s", c.Host)
			}
		}
	}
	return n
}

type state struct{ Version, Latest, ID, NextAt, LastAt, LastResult string }

func (s *site) state() (st state) {
	s.Helper()
	b, err := os.ReadFile(s.file)
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil {
		s.Fatal(err)
	}
	return st
}

func (s *site) logged(text string) int { return strings.Count(s.log.String(), text) }

// serve has the calls of s reach h, which speaks TLS under the name of the receiver.
func (s *site) serve(h2 bool, h http.HandlerFunc) {
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2, srv.TLS = h2, &tls.Config{Certificates: []tls.Certificate{certificate}}
	srv.StartTLS()
	s.Cleanup(srv.Close)
	s.dial.Route(receiver+":443", srv.Listener.Addr().String())
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
}

func release(version string) string {
	return fmt.Sprintf(`{"version":%q,"url":%q}`, version, releases+version)
}

// The page says what is sent, to the last header. This holds the request that arrives to a closed list, and
// each name of it to the table of the page.
func TestTheWholeRequestIsWhatThePageLists(t *testing.T) {
	page, err := os.ReadFile("../../docs/update-check.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(page), "\n## What is sent\n")
	table, _, _ = strings.Cut(table, "\nHTTP itself adds `Host`")
	var listed []string
	for _, row := range regexp.MustCompile("(?m)^\\| (`[^|]+) \\|").FindAllStringSubmatch(table, -1) {
		for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(row[1], -1) {
			listed = append(listed, name[1])
		}
	}
	slices.Sort(listed)

	w := newWorld(t)
	s := w.process("on")
	w.pass(1)
	numbers := map[string]bool{}
	for _, h2 := range []bool{false, true} {
		type arrived struct {
			line, host, body string
			header           http.Header
		}
		got := make(chan arrived, 8)
		s.serve(h2, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			got <- arrived{r.Proto + " " + r.Method + " " + r.RequestURI, r.Host, string(body), r.Header.Clone()}
			w.WriteHeader(http.StatusNoContent)
		})
		w.pass(day)
		if len(got) != 1 {
			t.Fatalf("HTTP/2 %v: %d requests in a day, want one\n%s", h2, len(got), s.log)
		}
		r, st := <-got, s.state()
		if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(st.ID) {
			t.Errorf("the id %q is no random UUID", st.ID)
		}
		at, err := time.Parse(time.RFC3339, st.LastAt)
		if err != nil {
			t.Fatal(err)
		}
		number, unix := r.header.Get("X-Request-Id"), strconv.FormatInt(at.Unix(), 10)
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(number) || numbers[number] {
			t.Errorf("the random number %q", number)
		}
		numbers[number] = true
		m := hmac.New(sha256.New, testKey())
		m.Write([]byte(st.ID + ":" + unix + ":" + number))
		want := http.Header{"X-Client-Session": {st.ID}, "X-Client-Version": {"0.1.1"}, "X-Request-Time": {unix}, "X-Request-Id": {number},
			"X-Request-Token": {hex.EncodeToString(m.Sum(nil))}, "User-Agent": {"aiops-platform"}, "Accept": {"application/json"}, "Accept-Encoding": {"identity"}}
		if names := slices.Sorted(maps.Keys(want)); !slices.Equal(slices.Sorted(slices.Values(append(names, "method"))), listed) {
			t.Errorf("the page lists %q, and the request has method and %q", listed, names)
		}
		line := "HTTP/2.0 GET /v1/aiops-platform/check?method=compose"
		if !h2 {
			line = "HTTP/1.1 GET /v1/aiops-platform/check?method=compose"
			want["Connection"] = []string{"close"}
		}
		if r.line != line || r.host != receiver || r.body != "" {
			t.Errorf("%q to %q with the body %q", r.line, r.host, r.body)
		}
		if !maps.EqualFunc(r.header, want, slices.Equal[[]string]) {
			t.Errorf("the headers\n%v, want\n%v", r.header, want)
		}
	}
	for end := time.Now().Add(20 * time.Second); len(s.dial.Inventory()) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("a connection stays open: %q", s.dial.Inventory())
		}
	}
}

func TestNothingIsSentBeforeADayOfLooking(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	s.serve(true, answer(http.StatusOK, release("0.1.1")))
	w.pass(1)
	first := s.state()
	if next := w.clock.Now().Add(24 * time.Hour).Format(time.RFC3339); first.NextAt != next || first.LastAt != "" || !strings.Contains(s.log.String(), next) ||
		s.logged("turn it off with: aiopsctl plugin disable update-check") != 1 {
		t.Errorf("the first look left %+v, want a request at %s, and a line that says it\n%s", first, next, s.log)
	}
	w.pass(day - 1)
	if n := w.calls(); n != 0 {
		t.Errorf("%d calls in the first day", n)
	}
	w.pass(1)
	if st := s.state(); w.calls() != 1 || st.LastResult != "ok" || st.ID != first.ID {
		t.Errorf("%d calls after 24 hours, and the state %+v", w.calls(), st)
	}
	if s.logged("is out") != 0 {
		t.Errorf("its own version is said as a newer one\n%s", s.log)
	}
}

// Off, in log mode and without a key there is no schedule, so nothing is left that could send.
func TestNothingIsEverSentWithTheCheckOff(t *testing.T) {
	for name, c := range map[string]struct {
		flag, says string
		key        func() []byte
	}{
		"a variable":  {"off: DO_NOT_TRACK", "by=DO_NOT_TRACK", testKey},
		"off":         {"off", "the update check is off", testKey},
		"no switch":   {"", "the update check is off", testKey},
		"a new word":  {"ON", "the update check is off", testKey},
		"log mode":    {"log", "X-Client-Session: " + zeros, testKey},
		"without key": {"on", "this build has no key", nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			updatecheck.Release("0.1.1", c.key)
			s := w.process(c.flag)
			for end := time.Now().Add(20 * time.Second); s.logged(c.says) == 0 && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond) // log mode reads the id first
			}
			if n := s.logged("update check"); s.logged(c.says) != 1 || n != 1 {
				t.Errorf("%d lines of the log, want one with %q\n%s", n, c.says, s.log)
			}
			if held := s.jobs.Inventory(); len(held) > 0 {
				t.Errorf("registered: %q", held)
			}
			w.pass(2 * day)
			if _, err := os.Stat(s.file); w.calls() != 0 || !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%d calls, and the state: %v", w.calls(), err)
			}
		})
	}
}

// Log mode shows the id that a site has, and the day begins again behind it.
func TestLogModeShowsTheRequestOfTheSite(t *testing.T) {
	w := newWorld(t)
	on := w.process("on")
	w.pass(1)
	id := on.state().ID
	on.stop()
	s := w.process("log")
	for end := time.Now().Add(20 * time.Second); s.logged("level=WARN") == 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	for _, want := range []string{"level=WARN", "request: GET https://" + receiver + "/v1/aiops-platform/check?method=compose; ", "X-Client-Session: " + id, "X-Request-Token: "} {
		if s.logged(want) != 1 {
			t.Errorf("the log lacks %q\n%s", want, s.log)
		}
	}
	w.pass(7)
	on.start()
	w.pass(1)
	if st := on.state(); st.ID != id || st.NextAt != w.clock.Now().Add(24*time.Hour).Format(time.RFC3339) {
		t.Errorf("behind the log mode the state is %+v, want the id %s and a new day", st, id)
	}
}

func TestTheDayBeginsAgainAfterAPause(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	w.pass(day / 2)
	id := s.state().ID
	for _, c := range []struct {
		gap time.Duration
		new bool
	}{{50 * time.Minute, false}, {61 * time.Minute, true}, {48 * time.Hour, true}} {
		next := s.state().NextAt
		if c.new {
			next = w.clock.Now().Add(c.gap + 24*time.Hour).Format(time.RFC3339)
		}
		w.clock.Advance(c.gap)
		w.run()
		if st := s.state(); st.NextAt != next || st.ID != id {
			t.Errorf("after %s without a look the state is %+v, want the next request at %s", c.gap, st, next)
		}
	}
	// A stop of some minutes, as for an upgrade.
	next := s.state().NextAt
	s.stop()
	w.clock.Advance(30 * time.Minute)
	s.start()
	w.pass(1)
	if st := s.state(); st.NextAt != next {
		t.Errorf("after a restart the next request is at %s, want %s", st.NextAt, next)
	}
	// The clock of the machine is set back.
	s.stop()
	w.sites = nil
	w.clock, w.tick = clockfake.NewAt(w.clock.Now().Add(-3 * time.Hour))
	back := w.process("on")
	w.pass(1)
	if st, next := back.state(), w.clock.Now().Add(24*time.Hour).Format(time.RFC3339); st.NextAt != next || st.ID != id {
		t.Errorf("after the clock was set back the state is %+v, want the next request at %s", st, next)
	}
	if n := w.calls() + len(s.dial.Calls()); n != 0 {
		t.Errorf("%d calls", n)
	}
}

func TestReplicasSendOneRequestADay(t *testing.T) {
	w := newWorld(t)
	for range 2 { // each has jobs of its own, so both look at the same minute
		w.process("on").serve(true, answer(http.StatusNoContent, ""))
	}
	for d, looks := range []int{1 + day, day - 1, 1} {
		w.pass(looks)
		if n, want := w.calls(), []int{1, 1, 2}[d]; n != want {
			t.Fatalf("%d calls, want %d\n%s\n%s", n, want, w.sites[0].log, w.sites[1].log)
		}
	}
	if a, b := w.sites[0].state().ID, w.sites[1].state().ID; a != b {
		t.Errorf("one site has the ids %s and %s", a, b)
	}
}

// What was claimed is not sent again, and an unload ends the request that is on its way.
func TestARequestIsClaimedBeforeItLeaves(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	arrived := make(chan struct{}, 8)
	s.serve(true, func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	})
	w.pass(day)
	w.clock.Advance(step)
	done := make(chan struct{})
	go func() { defer close(done); w.run() }()
	select {
	case <-arrived:
	case <-time.After(time.Minute):
		t.Fatalf("no request after a day\n%s", s.log)
	}
	claimed := s.state()
	if claimed.LastAt == "" || claimed.LastResult != "" {
		t.Errorf("while the request is on its way the state is %+v", claimed)
	}
	s.stop()
	<-done
	if _, err := os.Stat(s.file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the state outlives the row: %v", err)
	}
	s.serve(true, answer(http.StatusNoContent, ""))
	s.start()
	w.pass(1)
	if st := s.state(); st != claimed {
		t.Errorf("after the start the state is %+v, want %+v", st, claimed)
	}
	w.pass(day - 2)
	if n := w.calls(); n != 1 {
		t.Errorf("%d calls within a day", n)
	}
	w.pass(2)
	if n := w.calls(); n != 2 {
		t.Errorf("%d calls after two days", n)
	}
}

// Every case is one request of the same site, in this order.
func TestAHostileAnswer(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	w.pass(1)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") }))
	defer other.Close()
	good := release("0.1.3")
	for n, c := range []struct {
		name           string
		answers        http.HandlerFunc
		result, latest string
	}{
		{"a release", answer(200, release("0.1.2")), "ok", "0.1.2"},
		{"too large", answer(200, good+strings.Repeat(" ", 4096)), "bad_answer", "0.1.2"},
		{"the page of a network", answer(200, "<html>"), "bad_answer", "0.1.2"},
		{"another host", answer(200, strings.Replace(good, "github.com", "github.example", 1)), "bad_answer", "0.1.2"},
		{"a redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }, "http_302", "0.1.2"},
		{"a redirect on the same scheme", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://"+receiver+"/other", http.StatusTemporaryRedirect)
		}, "http_307", "0.1.2"},
		{"refused", answer(401, ""), "http_401", "0.1.2"},
		{"an error with a good body", answer(500, good), "http_500", "0.1.2"},
		{"the project went back", answer(200, release("0.1.0")), "ok", "0.1.0"},
		{"nothing is published", answer(204, ""), "ok", ""},
	} {
		s.serve(n%2 == 0, c.answers)
		w.pass(day)
		if st := s.state(); w.calls() != n+1 || st.LastResult != c.result || st.Latest != c.latest {
			t.Errorf("%s: %d calls and the state %+v, want %d, %q and %q", c.name, w.calls(), st, n+1, c.result, c.latest)
		}
	}
}

func TestASiteWithNoWayOutNoticesNothing(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	s.dial.Refuse(receiver + ":443")
	w.pass(1 + 2*day)
	if at, err := s.row.State(t.Context()); err != nil || at != kernel.Active {
		t.Errorf("the row is %v, %v", at, err)
	}
	if st := s.state(); w.calls() != 2 || st.LastResult != "unreachable" || s.logged("result=") != 1 || s.logged("level=WARN")+s.logged("level=ERROR") != 0 {
		t.Errorf("%d calls, the state %+v, and the log, which has to have one line with a result\n%s", w.calls(), st, s.log)
	}
	s.serve(true, answer(http.StatusNoContent, ""))
	w.pass(day)
	if s.logged("result=ok") != 1 {
		t.Errorf("the log does not say that the way is there\n%s", s.log)
	}
}

func TestANewerVersionIsSaidOnceInEachProcess(t *testing.T) {
	w := newWorld(t)
	s := w.process("on")
	s.serve(true, answer(http.StatusOK, release("0.1.2")))
	const line = "aiops 0.1.2 is out, and this site runs 0.1.1: " + releases + "0.1.2"
	w.pass(4 + day)
	if fi, err := os.Stat(s.file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the state in the home: %v, %v", fi, err)
	}
	if st := s.state(); s.logged(line) != 1 || st.Version != "0.1.1" || st.Latest != "0.1.2" {
		t.Errorf("the state is %+v, and the log has to have one line %q\n%s", st, line, s.log)
	}
	s.stop()
	s = w.process("on")
	w.sites = w.sites[1:]
	w.pass(3)
	if s.logged(line) != 1 {
		t.Errorf("after a start the log has to have one line %q\n%s", line, s.log)
	}
}

func TestFlags(t *testing.T) {
	for _, c := range []struct{ check, track, method, want string }{
		{"", "", "", "on unknown "},
		{"on", "0", "compose", "on compose "},
		{"true", "false", "helm", "on helm "},
		{"1", "", "a name of the site", "on unknown "},
		{"log", "", "helm", "log helm "},
		{"off", "", "compose", "off compose AIOPS_UPDATE_CHECK"},
		{"false", "", "", "off unknown AIOPS_UPDATE_CHECK"},
		{"nonsense", "", "", "off unknown AIOPS_UPDATE_CHECK"},
		{"on", "1", "helm", "off helm DO_NOT_TRACK"},
		{"log", "true", "", "off unknown DO_NOT_TRACK"},
		{"off", "1", "", "off unknown DO_NOT_TRACK"},
	} {
		env := map[string]string{"AIOPS_UPDATE_CHECK": c.check, "DO_NOT_TRACK": c.track, "AIOPS_INSTALL_METHOD": c.method}
		mode, method, why := updatecheck.Flags(func(name string) string { return env[name] })
		if got := mode + " " + method + " " + why; got != c.want {
			t.Errorf("%q: %q, want %q", env, got, c.want)
		}
	}
}

// The check of a release reads these lines (scripts/release/update_check_key.py).
func TestDescribe(t *testing.T) {
	env := map[string]string{}
	describe := func() (string, map[string]string) {
		t.Helper()
		var out bytes.Buffer
		if err := updatecheck.Describe(&out, func(name string) string { return env[name] }); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for line := range strings.Lines(out.String()) {
			name, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
			if _, twice := got[name]; !ok || twice {
				t.Errorf("the line %q", line)
			}
			got[name] = value
		}
		if strings.Contains(out.String(), hex.EncodeToString(testKey())) {
			t.Error("the key is printed")
		}
		return out.String(), got
	}
	t.Cleanup(func() { updatecheck.Release("", nil) })
	if out, got := describe(); got["signing key"] != "absent" || got["version"] == "" || got["X-Client-Version"] != got["version"] || !strings.HasPrefix(got["X-Request-Token"], "none: ") {
		t.Errorf("without a key:\n%s", out)
	}
	updatecheck.Release("0.2.0-rc.1", testKey)
	signed := func(got map[string]string) bool {
		m := hmac.New(sha256.New, testKey())
		m.Write([]byte(got["X-Client-Session"] + ":" + got["X-Request-Time"] + ":" + got["X-Request-Id"]))
		return got["X-Request-Token"] == hex.EncodeToString(m.Sum(nil))
	}
	home := t.TempDir()
	env["AIOPS_HOME"], env["AIOPS_INSTALL_METHOD"], env["DO_NOT_TRACK"] = home, "helm", "1"
	if out, got := describe(); got["signing key"] != "present" || got["version"] != "0.2.0-rc.1" || got["update check"] != "off, by DO_NOT_TRACK" || !signed(got) ||
		got["X-Client-Session"] != zeros || !strings.HasPrefix(got["state"], "none") || got["request"] != "GET https://"+receiver+"/v1/aiops-platform/check?method=helm" || len(got) != 13 {
		t.Errorf("an example:\n%s", out)
	}
	const id = "3f2b8c1e-9d47-4a6b-8e21-5c0d7f9a1b34"
	env["DO_NOT_TRACK"] = ""
	// A row that is off left no file, and the command must not read as if the check were on.
	if out, got := describe(); got["update check"] != "on in the environment" || !strings.Contains(got["state"], "The check is off (aiopsctl plugin disable") {
		t.Errorf("with the row off:\n%s", out)
	}
	if err := errors.Join(os.Mkdir(filepath.Join(home, "run"), 0o700), os.WriteFile(filepath.Join(home, "run", "update-check.json"),
		[]byte(`{"version":"0.2.0-rc.1","latest":"0.1.2","id":"`+id+`","nextAt":"2027-01-02T00:10:00Z","lastAt":"","lastResult":""}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	if out, got := describe(); got["update check"] != "on in the environment" || got["X-Client-Session"] != id || !signed(got) || got["next request"] != "2027-01-02T00:10:00Z" ||
		got["last request"] != "none" || got["last result"] != "none" || got["newest version"] != "0.1.2" {
		t.Errorf("of a site:\n%s", out)
	}
}

// The check of a release searches the server for the address. With another one it would find out at the release alone.
func TestTheReleaseCheckSearchesForTheAddress(t *testing.T) {
	script, err := os.ReadFile("../../scripts/release/update_check_key.py")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `b"https://`+receiver+`/v1/aiops-platform/check"`) {
		t.Error("update_check_key.py searches for another address")
	}
}
