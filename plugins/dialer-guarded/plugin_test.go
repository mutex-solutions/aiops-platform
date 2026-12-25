// SPDX-License-Identifier: Apache-2.0

package dialerguarded_test

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dialerguarded "github.com/mutex-solutions/aiops-platform/plugins/dialer-guarded"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/kerneltest"
)

// view mounts the row with cfg and a consumer of it.
func view(t *testing.T, cfg map[string]any) dialer.Dialer {
	t.Helper()
	root := kerneltest.New(t)
	f := root.Plugin(dialerguarded.Plugin, cfg)
	if err := f.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	var d dialer.Dialer
	kerneltest.Mount(root, kernel.Define(kernel.Plugin{ID: "aiops/consumer", Inject: []kernel.Dep{kernel.Need(dialer.Key)},
		Apply: func(c *kernel.Context, _ any) error { d = dialer.Key.Of(c); return nil }}))
	return d
}

func refusing(ranges ...any) map[string]any { return map[string]any{"refuse": ranges} }

// dns has the resolver of the process ask answer for each lookup instead of a server. A name
// is given with its last dot, so no search list of the machine applies.
func dns(t *testing.T, answer func(name string) []net.IP) {
	t.Helper()
	old := net.DefaultResolver
	t.Cleanup(func() { net.DefaultResolver = old })
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		near, far := net.Pipe()
		go func() {
			defer far.Close()
			var n [2]byte
			if _, err := io.ReadFull(far, n[:]); err != nil {
				return
			}
			q := make([]byte, binary.BigEndian.Uint16(n[:]))
			if _, err := io.ReadFull(far, q); err != nil {
				return
			}
			r := reply(q, answer)
			_, _ = far.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(r))), r...))
		}()
		return near, nil
	}}
}

// reply answers the one question of the DNS query q with the A or the AAAA records.
func reply(q []byte, answer func(name string) []net.IP) []byte {
	var name strings.Builder
	i := 12
	for q[i] != 0 {
		name.Write(q[i+1 : i+1+int(q[i])])
		name.WriteByte('.')
		i += 1 + int(q[i])
	}
	i++
	typ := binary.BigEndian.Uint16(q[i:])
	var records []byte
	var count uint16
	for _, ip := range answer(name.String()) {
		// A mapped address of 16 bytes is answered as an AAAA record.
		if (typ == 1) != (len(ip) == net.IPv4len) {
			continue
		}
		count++
		records = append(records, 0xc0, 12, 0, byte(typ), 0, 1, 0, 0, 0, 0, 0, byte(len(ip)))
		records = append(records, ip...)
	}
	head := []byte{q[0], q[1], 0x81, 0x80, 0, 1, byte(count >> 8), byte(count), 0, 0, 0, 0}
	return append(append(head, q[12:i+4]...), records...)
}

// resolve has each name of names resolve to its addresses, IPv4 ones as A records.
func resolve(t *testing.T, names map[string][]net.IP) {
	t.Helper()
	dns(t, func(name string) []net.IP {
		var out []net.IP
		for _, ip := range names[name] {
			if v4 := ip.To4(); v4 != nil {
				ip = v4
			}
			out = append(out, ip)
		}
		return out
	})
}

// pair listens on one port of 127.0.0.1, which a case may reach, and of 127.0.0.2, which it
// refuses.
func pair(t *testing.T) (outer, inner *net.TCPListener, port string) {
	t.Helper()
	for range 20 {
		o, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = strconv.Itoa(o.Addr().(*net.TCPAddr).Port)
		i, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", port))
		if err != nil {
			o.Close()
			continue
		}
		t.Cleanup(func() { o.Close(); i.Close() })
		return o.(*net.TCPListener), i.(*net.TCPListener), port
	}
	t.Fatal("no port is free on both addresses")
	return nil, nil, ""
}

// untouched fails when a connection waits on l.
func untouched(t *testing.T, l *net.TCPListener) {
	t.Helper()
	_ = l.SetDeadline(time.Now().Add(50 * time.Millisecond))
	if c, err := l.Accept(); !errors.Is(err, os.ErrDeadlineExceeded) {
		if c != nil {
			c.Close()
		}
		t.Errorf("the refused address was reached: %v", err)
	}
}

func refused(t *testing.T, d dialer.Dialer, address string) {
	t.Helper()
	c, err := d.DialContext(t.Context(), "tcp", address)
	if c != nil {
		c.Close()
	}
	if !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("a dial of %s: %v, want ErrRefused", address, err)
	}
}

func reached(t *testing.T, d dialer.Dialer, address, want string) {
	t.Helper()
	c, err := d.DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Errorf("a dial of %s: %v", address, err)
		return
	}
	defer c.Close()
	if got := c.RemoteAddr().String(); got != want {
		t.Errorf("a dial of %s reached %s, want %s", address, got, want)
	}
}

func TestLinkLocalIsRefusedByDefault(t *testing.T) {
	outer, _, _ := pair(t)
	d := view(t, nil)
	refused(t, d, "169.254.169.254:80")
	refused(t, d, "[fe80::1]:80")
	reached(t, d, outer.Addr().String(), outer.Addr().String()) // a store of the operator's own
}

func TestLiteralIsRefused(t *testing.T) {
	outer, inner, port := pair(t)
	d := view(t, refusing("127.0.0.2/32", "198.51.100.0/24", "fd00::/8"))
	refused(t, d, "127.0.0.2:"+port)
	refused(t, d, "198.51.100.1:443")
	refused(t, d, "[fd00::1]:443")
	reached(t, d, outer.Addr().String(), outer.Addr().String())
	untouched(t, inner)
}

func TestNameIsRefusedAfterItResolved(t *testing.T) {
	outer, inner, port := pair(t)
	resolve(t, map[string][]net.IP{"inner.test.": {net.IPv4(127, 0, 0, 2)}, "outer.test.": {net.IPv4(127, 0, 0, 1)},
		"both.test.": {net.IPv4(127, 0, 0, 2), net.IPv4(127, 0, 0, 1)}})
	d := view(t, refusing("127.0.0.2/32"))
	refused(t, d, "inner.test.:"+port)
	reached(t, d, "outer.test.:"+port, outer.Addr().String())
	reached(t, d, "both.test.:"+port, outer.Addr().String())
	untouched(t, inner)
}

// The first answer is an address that is admitted and each later one is not. A guard that
// resolved the name, checked the answer and then dialled the name would reach the second.
func TestAReboundNameIsRefused(t *testing.T) {
	outer, inner, port := pair(t)
	var mu sync.Mutex
	lookups := 0
	dns(t, func(string) []net.IP {
		mu.Lock()
		defer mu.Unlock()
		lookups++
		if lookups <= 2 { // the A and the AAAA question of one lookup
			return []net.IP{{127, 0, 0, 1}}
		}
		return []net.IP{{127, 0, 0, 2}}
	})
	d := view(t, refusing("127.0.0.2/32"))
	reached(t, d, "rebind.test.:"+port, outer.Addr().String())
	refused(t, d, "rebind.test.:"+port)
	untouched(t, inner)
	mu.Lock()
	defer mu.Unlock()
	if lookups != 4 {
		t.Errorf("%d questions for two dials, want 4", lookups)
	}
}

func TestMappedAddressIsRefused(t *testing.T) {
	_, inner, port := pair(t)
	dns(t, func(string) []net.IP { return []net.IP{net.IPv4(127, 0, 0, 2)} }) // 16 bytes: an AAAA record
	d := view(t, refusing("127.0.0.2/32"))
	refused(t, d, "[::ffff:127.0.0.2]:"+port)
	refused(t, d, "[::ffff:7f00:2]:"+port)
	refused(t, d, "mapped.test.:"+port)
	untouched(t, inner)
}

// A prefix contains no address with a zone, so the zone is taken off first.
func TestZoneIsRefused(t *testing.T) {
	refused(t, view(t, nil), "[fe80::1%1]:80")
}

// The system takes an unspecified address for its loopback address, so a range that holds
// the loopback address would not refuse it.
func TestUnspecifiedAddressIsRefused(t *testing.T) {
	outer, _, port := pair(t)
	d := view(t, refusing())
	for _, host := range []string{"0.0.0.0", "[::]", "", "[::ffff:0.0.0.0]"} {
		refused(t, d, host+":"+port)
	}
	reached(t, d, outer.Addr().String(), outer.Addr().String()) // an empty list refuses nothing else
}

func TestRedirectToARefusedAddress(t *testing.T) {
	_, inner, port := pair(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.2:"+port+"/", http.StatusFound)
	}))
	defer srv.Close()
	c := dialer.Client(view(t, refusing("127.0.0.2/32")), time.Minute)
	defer c.CloseIdleConnections()
	res, err := c.Get(srv.URL)
	if res != nil {
		res.Body.Close()
	}
	if !errors.Is(err, dialer.ErrRefused) {
		t.Errorf("err = %v, want ErrRefused", err)
	}
	untouched(t, inner)
}

// The timeout of the row bounds the resolution of the name too.
func TestTimeoutBoundsTheResolution(t *testing.T) {
	hold := make(chan struct{})
	dns(t, func(string) []net.IP { <-hold; return nil })
	defer close(hold)
	d := view(t, map[string]any{"timeout": "50ms"})
	start := time.Now()
	c, err := d.DialContext(t.Context(), "tcp", "slow.test.:80")
	if took := time.Since(start); took > 4*time.Second { // the resolver gives up by itself after 5 s or more
		t.Errorf("the dial ended after %s, want 50ms", took)
	}
	if c != nil {
		c.Close()
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("err = %v, want a timeout", err)
	}
}

func TestConfigIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  map[string]any
		want string
	}{
		{"no prefix", refusing("198.51.100.0/24", "198.51.100.1"), "refuse[1]"},
		{"a name", refusing("cluster.local"), "refuse[0]"},
		{"a mapped prefix", refusing("::ffff:198.51.100.0/120"), "write the IPv4 range itself"},
		{"no timeout", map[string]any{"timeout": "0s"}, "timeout must be more than 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := kerneltest.New(t).Plugin(dialerguarded.Plugin, tc.cfg)
			if err := f.Await(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
