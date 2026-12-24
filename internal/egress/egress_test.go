// SPDX-License-Identifier: Apache-2.0

package egress_test

import (
	"bufio"
	"bytes"
	"context"
	wire "encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/internal/egress"
)

// The allow-list of a remote plugin (ADR-047, addition of 2026-12-23) on the binary of
// the release: aiops egress runs as the unit runs it, and a client of this test is the
// plugin.

func binary(t testing.TB) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "aiops")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/aiops").CombinedOutput(); err != nil {
		t.Fatalf("go build of cmd/aiops: %v\n%s", err, out)
	}
	return bin
}

// proxy starts bin egress on a free port of the loopback interface and returns its address
// and the function that ends it and returns what it wrote and its exit code.
func proxy(t testing.TB, bin string, args ...string) (string, func() (string, int)) {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	log := &strings.Builder{}
	cmd := exec.Command(bin, append([]string{"egress", "--listen", addr}, args...)...)
	cmd.Env, cmd.Stdout, cmd.Stderr = []string{}, log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	stop := func() (string, int) {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-ended
		}
		return log.String(), cmd.ProcessState.ExitCode()
	}
	t.Cleanup(func() { stop() })
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return addr, stop
		}
		select {
		case <-ended:
			t.Fatalf("aiops egress ended with %d: %s", cmd.ProcessState.ExitCode(), log)
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("aiops egress does not listen on %s", addr)
		}
	}
}

// ask writes the raw request to the proxy and returns the status code and the connection.
func ask(t testing.TB, addr, request string) (int, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	res, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("%q: %v", request, err)
	}
	return res.StatusCode, c, r
}

func connect(target string) string {
	return "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
}

// The proxy admits CONNECT to a listed host and port, by name in any case, and carries both
// directions with their half-close; it refuses a host and a port that the list lacks, a
// name before it looks it up, every other method, a GET of a listed host among them, and a
// listed host whose address lies in a refused range once it is resolved.
func TestEgress(t *testing.T) {
	bin := binary(t)
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	accepted := make(chan struct{}, 16)
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			accepted <- struct{}{}
			go func() { // answers once the client has closed its side
				defer c.Close()
				b, _ := io.ReadAll(c)
				fmt.Fprintf(c, "got %s", b)
			}()
		}
	}()
	_, port, _ := net.SplitHostPort(target.Addr().String())
	addr, stop := proxy(t, bin, "--allow", "localhost:"+port, "--allow", "127.0.0.1:"+port, "--allow", "[::1]:1", "--refuse", "169.254.0.0/16", "--refuse", "fe80::/10")

	for _, host := range []string{"localhost:" + port, "LocalHost.:" + port, "127.0.0.1:" + port} {
		// Bytes that follow the request at once are the client's first bytes in the tunnel.
		code, c, r := ask(t, addr, connect(host)+"first ")
		if code != http.StatusOK {
			t.Fatalf("CONNECT %s = %d; want it admitted", host, code)
		}
		if _, err := io.WriteString(c, "second"); err != nil {
			t.Fatal(err)
		}
		_ = c.(*net.TCPConn).CloseWrite()
		if b, err := io.ReadAll(r); err != nil || string(b) != "got first second" {
			t.Errorf("the tunnel to %s carried %q, %v; want both directions and the half-close", host, b, err)
		}
		<-accepted
	}
	other := "1"
	for name, c := range map[string]struct {
		request string
		code    int
	}{
		"a host that the list lacks":         {connect("other.invalid:" + port), 403},
		"a port that the list lacks":         {connect("localhost:" + other), 403},
		"a host with no port":                {"CONNECT localhost HTTP/1.1\r\nHost: localhost:" + port + "\r\n\r\n", 403},
		"a path with a listed Host":          {"CONNECT /x HTTP/1.1\r\nHost: localhost:" + port + "\r\n\r\n", 403},
		"a plain GET of a listed host":       {"GET http://localhost:" + port + "/ HTTP/1.1\r\nHost: localhost:" + port + "\r\n\r\n", 405},
		"a POST of a listed host":            {"POST http://localhost:" + port + "/ HTTP/1.1\r\nHost: localhost:" + port + "\r\nContent-Length: 0\r\n\r\n", 405},
		"a GET of the proxy itself":          {"GET / HTTP/1.1\r\nHost: " + addr + "\r\n\r\n", 405},
		"a listed host that does not answer": {connect("[::1]:1"), 502},
	} {
		if code, _, _ := ask(t, addr, c.request); code != c.code {
			t.Errorf("%s = %d; want %d", name, code, c.code)
		}
	}
	if len(accepted) != 0 {
		t.Errorf("%d refused requests reached the target", len(accepted))
	}
	// A client of the standard library that reads HTTPS_PROXY, as a plugin has it.
	u, _ := url.Parse("http://" + addr)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 20 * time.Second}
	if _, err := client.Get("https://other.invalid/"); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("GET of an https URL of a refused host: %v; want Forbidden", err)
	}
	if out, code := stop(); code != 0 || !strings.Contains(out, `refused "other.invalid:`+port+`"`) {
		t.Errorf("aiops egress ended with %d and wrote\n%s\nwant 0 and a line for each refusal", code, out)
	}

	// The address is checked after the name is resolved, on a literal too.
	addr, _ = proxy(t, bin, "--allow", "localhost:"+port, "--allow", "127.0.0.1:"+port, "--allow", "[::ffff:127.0.0.1]:"+port, "--refuse", "127.0.0.0/8", "--refuse", "::1/128")
	for _, host := range []string{"localhost:" + port, "127.0.0.1:" + port, "[::ffff:127.0.0.1]:" + port} {
		if code, _, _ := ask(t, addr, connect(host)); code != http.StatusForbidden {
			t.Errorf("CONNECT %s in a refused range = %d; want 403", host, code)
		}
	}
	if len(accepted) != 0 {
		t.Error("a refused address was dialled")
	}

	// With no --allow every host is refused.
	addr, _ = proxy(t, bin)
	if code, _, _ := ask(t, addr, connect("localhost:"+port)); code != http.StatusForbidden {
		t.Errorf("CONNECT with an empty list = %d; want 403", code)
	}
}

// The proxy reads its ranges as dialer-guarded does: it dials no unspecified address, which
// the system takes for its own loopback address, and takes no range in the IPv4-mapped form,
// which would match nothing. An IPv4 range holds the NAT64 and the 6to4 form of its addresses.
func TestEgressReadsTheRangesOfTheDialer(t *testing.T) {
	bin := binary(t)
	target, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	_, port, _ := net.SplitHostPort(target.Addr().String())
	addr, _ := proxy(t, bin, "--allow", "0.0.0.0:"+port, "--allow", "[::]:"+port,
		"--allow", "[64:ff9b::a9fe:a9fe]:"+port, "--allow", "[2002:a9fe:a9fe::1]:"+port, "--refuse", "169.254.0.0/16")
	for _, host := range []string{"0.0.0.0:" + port, "[::]:" + port, "[64:ff9b::a9fe:a9fe]:" + port, "[2002:a9fe:a9fe::1]:" + port} {
		if code, _, _ := ask(t, addr, connect(host)); code != http.StatusForbidden {
			t.Errorf("CONNECT %s = %d; want 403", host, code)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "egress", "--listen", "127.0.0.1:0", "--refuse", "::ffff:198.51.100.0/120")
	cmd.Env = []string{}
	if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 2 {
		t.Errorf("a range in the mapped form: exit code %d\n%s\nwant 2", cmd.ProcessState.ExitCode(), out)
	}
}

// A command line that is not the unit's ends the program with the exit code of usage.
func TestEgressUsage(t *testing.T) {
	bin := binary(t)
	for _, args := range [][]string{
		{"--allow", "host.example"}, {"--allow", ":443"}, {"--allow", "host.example:0"}, {"--allow", "host.example:https"},
		{"--refuse", "169.254.0.0"}, {"--listen", "nowhere"}, {"host.example:443"}, {"--deny", "x"},
	} {
		cmd := exec.Command(bin, append([]string{"egress"}, args...)...)
		cmd.Env = []string{}
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 2 || !strings.Contains(string(out), "usage: aiops egress") {
			t.Errorf("aiops egress %q: %v\n%s\nwant exit code 2 and the usage of egress", args, err, out)
		}
	}
}

// Run holds under many tunnels at once, refuses the one past its bound with 503, admits one
// again once another ends, and returns 0 when its context ends, open tunnels or not.
func TestRunBoundsItsTunnels(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	to := target.Addr().String()
	addr, cancel, ended := inProcess(t, "--allow", to)
	const bound = 512
	open := make([]net.Conn, bound)
	var wg sync.WaitGroup
	for part := range 8 {
		wg.Go(func() {
			for i := part; i < bound; i += 8 {
				code, c, r := ask(t, addr, connect(to)+"ping")
				b := make([]byte, 4)
				if _, err := io.ReadFull(r, b); code != http.StatusOK || err != nil || string(b) != "ping" {
					t.Errorf("tunnel %d = %d, %q, %v", i, code, b, err)
				}
				open[i] = c
			}
		})
	}
	wg.Wait()
	if code, _, _ := ask(t, addr, connect(to)); code != http.StatusServiceUnavailable {
		t.Errorf("tunnel %d = %d; want 503", bound+1, code)
	}
	open[0].Close()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if code, _, _ := ask(t, addr, connect(to)); code == http.StatusOK {
			break
		} else if time.Now().After(end) {
			t.Fatalf("a tunnel after another ended = %d; want it admitted", code)
		}
	}
	cancel()
	select {
	case code := <-ended:
		if code != 0 {
			t.Errorf("Run = %d at the end of its context; want 0", code)
		}
	case <-time.After(20 * time.Second):
		t.Error("Run does not return at the end of its context")
	}
}

// inProcess serves egress in this process, and returns its address, its end and its code.
func inProcess(t *testing.T, args ...string) (addr string, cancel func(), ended chan int) {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = free.Addr().String()
	free.Close()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ended = make(chan int, 1)
	go func() { ended <- egress.Run(ctx, append([]string{"--listen", addr}, args...), io.Discard) }()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return addr, cancel, ended
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// The resolver answers an address that is admitted once, and a refused one from then on. One
// CONNECT makes one look-up and reaches the address that it checked: a proxy that looked the
// name up, compared the answer and then dialled the name would reach the refused one.
func TestAReboundNameIsRefused(t *testing.T) {
	outer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	_, port, _ := net.SplitHostPort(outer.Addr().String())
	inner, err := net.Listen("tcp", "127.0.0.2:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	reached := make(chan string, 8)
	for _, l := range []net.Listener{outer, inner} {
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				reached <- l.Addr().String()
				c.Close()
			}
		}()
	}
	var lookups atomic.Int32
	old := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = old })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		near, far := net.Pipe()
		go func() { // one question over TCP, as a connection that is no packet one has it
			defer far.Close()
			q := make([]byte, 2)
			if _, err := io.ReadFull(far, q); err != nil {
				return
			}
			q = make([]byte, wire.BigEndian.Uint16(q))
			if _, err := io.ReadFull(far, q); err != nil {
				return
			}
			end := 12 + bytes.IndexByte(q[12:], 0) + 5 // of the question: the name, its type and its class
			head, records := []byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, []byte(nil)
			if q[end-3] == 1 { // an A record; no answer for AAAA
				last := min(byte(lookups.Add(1)), 2)
				head[7], records = 1, []byte{0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4, 127, 0, 0, last}
			}
			r := slices.Concat(head, q[12:end], records)
			_, _ = far.Write(append(wire.BigEndian.AppendUint16(nil, uint16(len(r))), r...))
		}()
		return near, nil
	}}
	name := "rebind.test:" + port
	addr, _, _ := inProcess(t, "--allow", name, "--refuse", "127.0.0.2/32")
	if code, _, _ := ask(t, addr, connect(name)); code != http.StatusOK || lookups.Load() != 1 {
		t.Errorf("CONNECT of the first answer = %d after %d look-ups; want 200 after one", code, lookups.Load())
	}
	if got := <-reached; got != outer.Addr().String() {
		t.Errorf("the tunnel reached %s, want %s", got, outer.Addr())
	}
	if code, _, _ := ask(t, addr, connect(name)); code != http.StatusForbidden || lookups.Load() != 2 {
		t.Errorf("CONNECT of the second answer = %d after %d look-ups; want 403 after two", code, lookups.Load())
	}
	select {
	case got := <-reached:
		t.Errorf("the refused name reached %s", got)
	case <-time.After(50 * time.Millisecond):
	}
}
